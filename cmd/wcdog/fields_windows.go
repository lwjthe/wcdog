package main

import (
	"syscall"

	"golang.org/x/sys/windows"
)

// Keep logical bounds, including the padding around a native edit. Reusing
// them on DPI changes avoids rounding a control's position more than once.
type placement struct {
	x, y, w, h int
	kind       string
	panel      bool
}

var layout = map[int]placement{}

func (p placement) frame() rect { return box(p.x, p.y, p.w, p.h) }

func (p placement) client(id int) rect {
	r := p.frame()
	if p.kind != "EDIT" {
		return r
	}
	if p.panel {
		return inset(r, 10, 8)
	}
	r = inset(r, 9, 0)
	if id == 111 {
		r.left += int32(px(56))
	}
	// A single-line EDIT positions its text at the top of its client area.
	r.top += (r.bottom - r.top - int32(px(21))) / 2
	r.bottom -= int32(px(2))
	return r
}

func place(id int) {
	r := layout[id].client(id)
	api("MoveWindow", controls[id], uintptr(r.left), uintptr(r.top), uintptr(r.right-r.left), uintptr(r.bottom-r.top), 1)
}

func fieldFrame(dc, hwnd uintptr, r rect) {
	border, bg := 0xcbdcd5, white
	if api("IsWindowEnabled", hwnd) == 0 {
		border, bg = line, fog
	} else if api("GetFocus") == hwnd {
		border = teal
	}
	rounded(dc, r, 14, border)
	rounded(dc, inset(r, 1, 1), 12, bg)
}

func drawFields(dc uintptr) {
	for id, p := range layout {
		hwnd := controls[id]
		if p.kind != "EDIT" || api("IsWindowVisible", hwnd) == 0 {
			continue
		}
		if p.panel {
			rounded(dc, p.frame(), 16, fog)
			continue
		}
		fieldFrame(dc, hwnd, p.frame())
		if id == 111 {
			symbol(dc, id, scaled(float32(p.x+9)), scaled(float32(p.y+7)), muted)
			label(dc, box(p.x+30, p.y, 38, p.h), "搜索", 14, muted, false)
		}
	}
}

func focusField(x, y int32) {
	for id, p := range layout {
		hwnd := controls[id]
		if p.kind != "EDIT" || p.panel || api("IsWindowVisible", hwnd) == 0 || api("IsWindowEnabled", hwnd) == 0 {
			continue
		}
		r := p.frame()
		if x >= r.left && x < r.right && y >= r.top && y < r.bottom {
			api("SetFocus", hwnd)
			return
		}
	}
}

var commonControls = windows.NewLazySystemDLL("comctl32.dll")
var setSubclass = commonControls.NewProc("SetWindowSubclass")
var defaultSubclass = commonControls.NewProc("DefSubclassProc")
var comboCallback = syscall.NewCallback(comboProcedure)

// Only paint the closed face. The native combo still owns the popup, focus,
// keyboard navigation, UI Automation and all selection notifications.
func comboProcedure(hwnd, msg, w, l, id, data uintptr) uintptr {
	switch msg {
	case 0x0f: // WM_PAINT
		var ps paintInfo
		dc := api("BeginPaint", hwnd, ptr(&ps))
		drawCombo(dc, hwnd)
		api("EndPaint", hwnd, ptr(&ps))
		return 0
	case 0x318: // WM_PRINTCLIENT
		drawCombo(w, hwnd)
		return 0
	case 0x14: // WM_ERASEBKGND
		return 1
	}
	result, _, _ := defaultSubclass.Call(hwnd, msg, w, l)
	switch msg {
	case 7, 8, 10, 0x14e, 0x100, 0x201, 0x202, 0x20a: // focus, enable, selection and popup interaction
		api("InvalidateRect", hwnd, 0, 0)
	}
	return result
}

func drawCombo(dc, hwnd uintptr) {
	var r rect
	api("GetClientRect", hwnd, ptr(&r))
	fill(dc, r, white)
	fieldFrame(dc, hwnd, r)
	fg := ink
	if api("IsWindowEnabled", hwnd) == 0 {
		fg = muted
	}
	caption := textOf(hwnd)
	if caption == "" && hwnd == controls[602] {
		caption = "待核对"
	}
	text := inset(r, 9, 0)
	text.right -= int32(px(17))
	label(dc, text, caption, 14, fg, false)
	x, y := float32(r.right)-scaled(16), float32(r.bottom)/2
	w, h := scaled(4), scaled(2)
	stroke(dc, []point{{x - w, y - h}, {x, y + h}, {x + w, y - h}}, 1.6, muted)
}

func sizeCombo(hwnd uintptr) {
	// CB_SETITEMHEIGHT(-1) sets the text area, excluding the OS border.
	var r rect
	api("GetClientRect", hwnd, ptr(&r))
	current := int(send(hwnd, 0x154, ^uintptr(0), 0))
	send(hwnd, 0x153, ^uintptr(0), uintptr(current+px(32)-int(r.bottom)))
}
