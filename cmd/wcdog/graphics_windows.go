package main

import (
	"math"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Keep GDI+ on the UI thread. A Graphics object only lives for the duration
// of a vector operation so native controls and GDI can reuse the same HDC.
var gdiplus = windows.NewLazySystemDLL("gdiplus.dll")
var graphicsToken uintptr

func startGraphics() bool {
	if gdiplus.Load() != nil {
		return false
	}
	input := struct {
		version            uint32
		callback           uintptr
		noThread, noCodecs int32
	}{version: 1, noCodecs: 1}
	return api("GdiplusStartup", uintptr(unsafe.Pointer(&graphicsToken)), uintptr(unsafe.Pointer(&input)), 0) == 0
}

func stopGraphics() {
	if graphicsToken != 0 {
		api("GdiplusShutdown", graphicsToken)
		graphicsToken = 0
	}
}

func realArg(n float32) uintptr { return uintptr(math.Float32bits(n)) }
func argb(c int) uintptr        { return 0xff000000 | uintptr(c) }

func vectorDC(dc uintptr) uintptr {
	var g uintptr
	if graphicsToken == 0 || api("GdipCreateFromHDC", dc, uintptr(unsafe.Pointer(&g))) != 0 {
		return 0
	}
	api("GdipSetSmoothingMode", g, 4)   // AntiAlias
	api("GdipSetPixelOffsetMode", g, 4) // half-pixel centers, like FillRect
	return g
}

// Bounds are already in device pixels, including those from WM_DRAWITEM.
// Clamp the diameter to keep small status dots circular at fractional DPI.
func rounded(dc uintptr, r rect, diameter, color int) {
	w, h := r.right-r.left, r.bottom-r.top
	d := min(int32(px(diameter)), w, h)
	if d <= 0 {
		return
	}
	g := vectorDC(dc)
	if g == 0 {
		fill(dc, r, color)
		return
	}
	defer api("GdipDeleteGraphics", g)
	var b uintptr
	if api("GdipCreateSolidFill", argb(color), uintptr(unsafe.Pointer(&b))) != 0 {
		return
	}
	defer api("GdipDeleteBrush", b)
	if d == w && d == h {
		api("GdipFillEllipseI", g, b, uintptr(r.left), uintptr(r.top), uintptr(w), uintptr(h))
		return
	}
	var path uintptr
	if api("GdipCreatePath", 0, uintptr(unsafe.Pointer(&path))) != 0 {
		return
	}
	defer api("GdipDeletePath", path)
	arc := func(x, y int32, start float32) {
		api("GdipAddPathArcI", path, uintptr(x), uintptr(y), uintptr(d), uintptr(d), realArg(start), realArg(90))
	}
	arc(r.left, r.top, 180)
	arc(r.right-d, r.top, 270)
	arc(r.right-d, r.bottom-d, 0)
	arc(r.left, r.bottom-d, 90)
	api("GdipClosePathFigure", path)
	api("GdipFillPath", g, b, path)
}

type point struct{ X, Y float32 }

func scaled(v float32) float32 { return v * float32(dpi) / 96 }

var labelFonts = map[int]uintptr{}

func createLabelFonts() {
	if graphicsToken == 0 {
		return
	}
	var family uintptr
	if api("GdipCreateFontFamilyFromName", uintptr(unsafe.Pointer(utf("Microsoft YaHei UI"))), 0, uintptr(unsafe.Pointer(&family))) != 0 {
		return
	}
	defer api("GdipDeleteFontFamily", family)
	for size := range fonts {
		var font, style uintptr
		if size >= 16 {
			style = 1
		}
		if api("GdipCreateFont", family, realArg(scaled(float32(size))), style, 2, uintptr(unsafe.Pointer(&font))) == 0 {
			labelFonts[size] = font
		}
	}
}

func deleteLabelFonts() {
	for _, f := range labelFonts {
		api("GdipDeleteFont", f)
	}
	clear(labelFonts)
}

func drawLabel(dc uintptr, r rect, s string, size, color int, center bool) bool {
	font := labelFonts[size]
	if font == 0 {
		return false
	}
	g := vectorDC(dc)
	if g == 0 {
		return false
	}
	defer api("GdipDeleteGraphics", g)
	// Grayscale glyph coverage keeps small Chinese text free of RGB fringes
	// on both the back buffer and the owner-drawn child controls.
	api("GdipSetTextRenderingHint", g, 4) // TextRenderingHintAntiAlias
	var format, brush uintptr
	if api("GdipCreateStringFormat", 0x1000, 0, uintptr(unsafe.Pointer(&format))) != 0 {
		return false
	}
	defer api("GdipDeleteStringFormat", format)
	api("GdipSetStringFormatTrimming", format, 3)
	api("GdipSetStringFormatLineAlign", format, 1)
	if center {
		api("GdipSetStringFormatAlign", format, 1)
	}
	if api("GdipCreateSolidFill", argb(color), uintptr(unsafe.Pointer(&brush))) != 0 {
		return false
	}
	defer api("GdipDeleteBrush", brush)
	bounds := [4]float32{float32(r.left), float32(r.top) + scaled(0.75), float32(r.right - r.left), float32(r.bottom - r.top)}
	return api("GdipDrawString", g, uintptr(unsafe.Pointer(utf(s))), ^uintptr(0), font, uintptr(unsafe.Pointer(&bounds)), format, brush) == 0
}

func withPen(dc uintptr, thickness float32, color int, draw func(g, pen uintptr)) {
	g := vectorDC(dc)
	if g == 0 {
		return
	}
	defer api("GdipDeleteGraphics", g)
	var pen uintptr
	if api("GdipCreatePen1", argb(color), realArg(scaled(thickness)), 2, uintptr(unsafe.Pointer(&pen))) != 0 {
		return
	}
	defer api("GdipDeletePen", pen)
	api("GdipSetPenLineJoin", pen, 2) // round joins and caps
	api("GdipSetPenLineCap197819", pen, 2, 2, 0)
	draw(g, pen)
}

func drawLines(g, pen uintptr, points []point) {
	api("GdipDrawLines", g, pen, uintptr(unsafe.Pointer(&points[0])), uintptr(len(points)))
}

func stroke(dc uintptr, points []point, thickness float32, color int) {
	if len(points) >= 2 {
		withPen(dc, thickness, color, func(g, pen uintptr) { drawLines(g, pen, points) })
	}
}

// Each symbol uses an 18-DIP square and shares the caption's foreground.
func symbol(dc uintptr, id int, x, y float32, color int) {
	withPen(dc, 1.5, color, func(g, pen uintptr) {
		path := func(xy ...float32) {
			points := make([]point, len(xy)/2)
			for i := range points {
				points[i] = point{x + scaled(xy[2*i]), y + scaled(xy[2*i+1])}
			}
			drawLines(g, pen, points)
		}
		oval := func(left, top, w, h float32) {
			api("GdipDrawEllipse", g, pen, realArg(x+scaled(left)), realArg(y+scaled(top)), realArg(scaled(w)), realArg(scaled(h)))
		}
		switch id {
		case 1: // desktop
			path(2.5, 3, 15.5, 3, 16.5, 4, 16.5, 12, 15.5, 13, 2.5, 13, 1.5, 12, 1.5, 4, 2.5, 3)
			path(9, 13, 9, 16)
			path(6, 16, 12, 16)
		case 5: // resource usage
			path(1.5, 9.5, 5, 9.5, 8, 2.5, 11, 15.5, 13.5, 9.5, 16.5, 9.5)
		case 6: // diagnostics
			path(8, 3, 9, 2.5, 10, 3, 16.5, 14.5, 16, 15.5, 2, 15.5, 1.5, 14.5, 8, 3)
			path(9, 7, 9, 10)
			path(9, 12.5, 9, 12.6)
		case 2: // log
			path(4, 2, 12, 2, 15, 5, 15, 16, 3, 16, 3, 2, 4, 2)
			path(6, 7, 12, 7)
			path(6, 10, 12, 10)
			path(6, 13, 9, 13)
		case 9: // web
			oval(2, 2, 14, 14)
			oval(6, 2, 6, 14)
			path(2, 9, 16, 9)
		case 3: // information
			oval(2, 2, 14, 14)
			path(9, 5.5, 9, 5.6)
			path(9, 8.5, 9, 12.5)
		case 101: // add
			path(3, 9, 15, 9)
			path(9, 3, 9, 15)
		case 111: // search
			oval(2, 2, 11, 11)
			path(11.5, 11.5, 16, 16)
		}
	})
}
