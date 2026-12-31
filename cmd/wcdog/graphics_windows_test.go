package main

import (
	"runtime"
	"testing"
)

func TestSmoothGeometry(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if !startGraphics() {
		t.Fatal("GDI+ unavailable")
	}
	defer stopGraphics()
	old := dpi
	defer func() { dpi = old }()
	screen := api("GetDC", 0)
	defer api("ReleaseDC", 0, screen)
	dc := api("CreateCompatibleDC", screen)
	defer api("DeleteDC", dc)
	bitmap := api("CreateCompatibleBitmap", screen, 160, 64)
	defer api("DeleteObject", bitmap)
	previous := api("SelectObject", dc, bitmap)
	defer api("SelectObject", dc, previous)
	getPixel := gdi.NewProc("GetPixel")
	pixel := func(x, y int32) uintptr {
		c, _, _ := getPixel.Call(dc, uintptr(x), uintptr(y))
		return c
	}
	for _, dpi = range []int{96, 120, 144, 168, 192} {
		fill(dc, box(0, 0, 80, 32), white)
		dot, button := box(2, 2, 8, 8), box(15, 2, 30, 20)
		rounded(dc, dot, 8, teal)
		rounded(dc, button, 16, teal)
		stroke(dc, []point{{scaled(50), scaled(20)}, {scaled(75), scaled(4)}}, 2, teal)
		// A hard-edged GDI primitive has only the foreground and background.
		for _, r := range []rect{dot, button, box(48, 2, 30, 22)} {
			mixed, solid := 0, 0
			for y := r.top; y < r.bottom; y++ {
				for x := r.left; x < r.right; x++ {
					switch pixel(x, y) {
					case rgb(teal):
						solid++
					case rgb(white):
					default:
						mixed++
					}
				}
			}
			if solid == 0 || mixed < 4 {
				t.Errorf("DPI %d: missing coverage in %v: %d solid, %d mixed", dpi, r, solid, mixed)
			}
		}
		if pixel(button.right, button.top+int32(px(10))) != rgb(white) ||
			pixel(button.right-1, button.top+int32(px(10))) != rgb(teal) {
			t.Errorf("DPI %d: right edge no longer pixel aligned", dpi)
		}
	}
}

func TestRescaleNativeControls(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if !startGraphics() {
		t.Fatal("GDI+ unavailable")
	}
	defer stopGraphics()
	oldWindow, oldLayout, oldControls, oldFonts := win, layout, controls, fonts
	w, h, oldDPI, large, small := width, height, dpi, largeIcon, smallIcon
	defer func() {
		win, layout, controls, fonts = oldWindow, oldLayout, oldControls, oldFonts
		width, height, dpi, largeIcon, smallIcon = w, h, oldDPI, large, small
	}()
	dpi, width, height = 96, 820, 475
	largeIcon, smallIcon = 0, 0
	layout, controls, fonts = map[int]placement{}, map[int]uintptr{}, map[int]uintptr{}
	kind := utf("STATIC")
	win = api("CreateWindowExW", 0, ptr(kind), 0, 0x80000000, 0, 0, dim(width), dim(height), 0, 0, 0, 0)
	runtime.KeepAlive(kind)
	if win == 0 {
		t.Fatal("hidden test form")
	}
	defer func() {
		api("DestroyWindow", win)
		freeIcons(largeIcon, smallIcon)
		deleteLabelFonts()
		for _, f := range fonts {
			api("DeleteObject", f)
		}
	}()
	resetFonts()
	edit := control(111, "EDIT", "测试搜索", 16, 130, 180, 32, 0x80)
	combo := control(112, "COMBOBOX", "", 210, 130, 112, 210, 0x200003)
	for _, text := range []string{"全部状态", "运行中"} {
		p := utf(text)
		send(combo, 0x143, 0, ptr(p))
		runtime.KeepAlive(p)
	}
	send(combo, 0x14e, 0, 0)
	send(combo, 0x100, 0x28, 0) // WM_KEYDOWN, VK_DOWN
	choiceList(215, 28, 210, 600, 110)
	for _, next := range []int{120, 144, 168, 192, 96} {
		rescale(next, rect{})
		if textOf(edit) != "测试搜索" || textOf(combo) != "运行中" {
			t.Fatalf("DPI %d: field data or selection lost", next)
		}
		var r rect
		api("GetClientRect", combo, ptr(&r))
		if int(r.bottom) != px(32) || int(r.right) != px(322)-px(210) {
			t.Errorf("DPI %d: unexpected combo bounds %v", next, r)
		}
		if send(controls[215], 0x1a1, 0, 0) != dim(35) {
			t.Errorf("DPI %d: list height not scaled", next)
		}
		if send(edit, 0x31, 0, 0) != fonts[15] || fonts[15] == 0 {
			t.Errorf("DPI %d: control font not updated", next)
		}
	}
}
