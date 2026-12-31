package main

import (
	"fmt"
	"golang.org/x/sys/windows"
	"os"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
	"wcdog/internal/appicon"
	"wcdog/internal/ipc"
)

var user = windows.NewLazySystemDLL("user32.dll")
var gdi = windows.NewLazySystemDLL("gdi32.dll")
var shell = windows.NewLazySystemDLL("shell32.dll")
var calls = map[string]*windows.LazyProc{}

// All window calls and the procedure cache are confined to the message thread.
//
//go:uintptrescapes
func api(name string, a ...uintptr) uintptr {
	f := calls[name]
	if f == nil {
		dll := user
		switch name {
		case "SetBkColor", "CreateFontW", "SelectObject", "DeleteObject", "CreateSolidBrush", "SetTextColor", "SetBkMode", "CreateCompatibleDC", "CreateCompatibleBitmap", "BitBlt", "DeleteDC":
			dll = gdi
		case "Shell_NotifyIconW", "DragAcceptFiles", "DragFinish", "DragQueryFileW":
			dll = shell
		default:
			if strings.HasPrefix(name, "Gdip") {
				dll = gdiplus
			}
		}
		f = dll.NewProc(name)
		calls[name] = f
	}
	r, _, _ := f.Call(a...)
	return r
}
func ptr[T any](v *T) uintptr { return uintptr(unsafe.Pointer(v)) }
func utf(s string) *uint16    { v, _ := syscall.UTF16PtrFromString(s); return v }
func tell(s string, confirm bool) bool {
	flags := uintptr(0x40)
	if confirm {
		flags = 0x134
	}
	v, t := utf(s), utf("WCDog")
	ok := api("MessageBoxW", win, ptr(v), ptr(t), flags)
	runtime.KeepAlive(v)
	runtime.KeepAlive(t)
	return ok == 6
}
func send(h, m, w, l uintptr) uintptr { return api("SendMessageW", h, m, w, l) }
func setText(h uintptr, s string) {
	v := utf(s)
	api("SetWindowTextW", h, ptr(v))
	runtime.KeepAlive(v)
}
func textOf(h uintptr) string {
	buf := make([]uint16, api("GetWindowTextLengthW", h)+1)
	api("GetWindowTextW", h, ptr(&buf[0]), uintptr(len(buf)))
	return syscall.UTF16ToString(buf)
}

type rect struct{ left, top, right, bottom int32 }
type msg struct {
	hwnd    uintptr
	message uint32
	w, l    uintptr
	time    uint32
	x, y    int32
	private uint32
}
type class struct {
	style                               uint32
	proc                                uintptr
	extra, winExtra                     int32
	instance, icon, cursor, brush, menu uintptr
	name                                *uint16
}
type paintInfo struct {
	dc            uintptr
	erase         int32
	area          rect
	restore, more int32
	reserved      [32]byte
}
type drawItem struct {
	kind, id, item, action, state uint32
	hwnd, dc                      uintptr
	r                             rect
	data                          uintptr
}
type trayIcon struct {
	size                uint32
	hwnd                uintptr
	id, flags, callback uint32
	icon                uintptr
	tip                 [128]uint16
	state, mask         uint32
	info                [256]uint16
	version             uint32
	title               [64]uint16
	infoFlags           uint32
	guid                [16]byte
	balloon             uintptr
}

var tray trayIcon
var largeIcon, smallIcon uintptr
var win, instance, taskbar uintptr
var hasTray bool
var engine ipc.Client
var dpi = 96

func px(i int) int      { return (i*dpi + 48) / 96 }
func dim(i int) uintptr { return uintptr(px(i)) }

// Load each size independently. LR_SHARED can return the first cached size.
func loadAppIcons() (uintptr, uintptr) {
	load := func(cx, cy uintptr) uintptr {
		return api("LoadImageW", instance, appicon.ID, 1, api("GetSystemMetricsForDpi", cx, uintptr(dpi)), api("GetSystemMetricsForDpi", cy, uintptr(dpi)), 0)
	}
	return load(11, 12), load(49, 50) // SM_CXICON / SM_CXSMICON and corresponding heights
}

func freeIcons(large, small uintptr) {
	if large != 0 {
		api("DestroyIcon", large)
	}
	if small != 0 && small != large {
		api("DestroyIcon", small)
	}
}

const windowStyle = 0x2ca0000

func rescale(next int, suggested rect) {
	if dpi == next || next < 96 || win == 0 {
		return
	}
	dpi = next
	// Keep logical client dimensions fixed. Repeatedly scaling a previous
	// non-client frame drifts by a pixel on moves between 125% and 150%.
	bounds := box(0, 0, width, height)
	api("AdjustWindowRectExForDpi", ptr(&bounds), windowStyle, 0, 0, uintptr(dpi))
	api("SetWindowPos", win, 0, uintptr(suggested.left), uintptr(suggested.top),
		uintptr(bounds.right-bounds.left), uintptr(bounds.bottom-bounds.top), 0x14)
	resetFonts()
	for id, hwnd := range controls {
		place(id)
		switch layout[id].kind {
		case "COMBOBOX":
			sizeCombo(hwnd)
		case "LISTBOX":
			send(hwnd, 0x1a0, 0, dim(listRowHeight(id)))
		}
	}
	large, small := loadAppIcons()
	if large != 0 && small != 0 {
		oldLarge, oldSmall := largeIcon, smallIcon
		largeIcon, smallIcon = large, small
		send(win, 0x80, 1, large)
		send(win, 0x80, 0, small)
		if hasTray {
			tray.icon = small
			api("Shell_NotifyIconW", 1, ptr(&tray))
		}
		freeIcons(oldLarge, oldSmall)
	} else {
		freeIcons(large, small)
	}
	api("RedrawWindow", win, 0, 0, 0x81)
}

func trayAdd() {
	tray = trayIcon{hwnd: win, id: 1, flags: 7, callback: 0x8001, icon: smallIcon}
	tray.size = uint32(unsafe.Sizeof(tray))
	copy(tray.tip[:], syscall.StringToUTF16("WCDog 本机守护，双击显示窗口"))
	hasTray = api("Shell_NotifyIconW", 0, ptr(&tray)) != 0
}
func show() { api("ShowWindow", win, 9); api("SetForegroundWindow", win) }
func procedure(h, m, w uintptr, l *drawItem) uintptr {
	code := uintptr(unsafe.Pointer(l))
	switch m {
	case 0x2e0: // WM_DPICHANGED
		if l != nil {
			rescale(int(w&0xffff), *(*rect)(unsafe.Pointer(l)))
		}
		return 0
	case 0x201: // WM_LBUTTONDOWN on the padding of an edit field
		focusField(int32(int16(code)), int32(int16(code>>16)))
		return 0
	case 0x133, 0x138: // WM_CTLCOLOREDIT / WM_CTLCOLORSTATIC (read-only or disabled)
		if code != 0 {
			if p := layout[int(api("GetDlgCtrlID", code))]; p.kind == "EDIT" {
				api("SetTextColor", w, rgb(ink))
				if p.panel || api("IsWindowEnabled", code) == 0 {
					api("SetBkColor", w, rgb(fog))
					return panelBrush
				}
				api("SetBkColor", w, rgb(white))
				return api("GetSysColorBrush", 5)
			}
		}
	case 0xf:
		if win != 0 {
			paint()
			return 0
		}
	case 0x14:
		return 1
	case 0x2b:
		if l != nil {
			draw(l)
			return 1
		}
	case 0x111:
		if p := layout[int(w&65535)]; p.kind == "EDIT" && (w>>16 == 0x100 || w>>16 == 0x200) {
			r := p.frame()
			api("InvalidateRect", h, ptr(&r), 0)
		}
		command(int(w&65535), int(w>>16))
		return 0
	case 0x233:
		dropFile(w)
		return 0
	case 0x113:
		if w == 2 {
			checkPreview()
			return 0
		}
		pollStartupTool()
		refresh(false)
		return 0
	case 0x10:
		if hasTray {
			api("ShowWindow", h, 0)
		} else {
			api("ShowWindow", h, 6)
		}
		return 0
	case 0x8002:
		if !engine.Combined && !engine.Machine {
			api("DestroyWindow", win)
		}
		return 0
	case 0x8001:
		if code == 0x203 || code == 0x205 || code == 0x400 {
			show()
		}
		return 0
	case 2:
		api("KillTimer", h, 1)
		api("Shell_NotifyIconW", 2, ptr(&tray))
		api("PostQuitMessage", 0)
		return 0
	}
	if taskbar != 0 && m == taskbar {
		trayAdd()
		return 0
	}
	return api("DefWindowProcW", h, m, w, code)
}
func main() {
	runtime.LockOSThread()
	// Per-monitor V2, with the original system-aware behavior on older hosts.
	aware := user.NewProc("SetProcessDpiAwarenessContext")
	if aware.Find() != nil || api("SetProcessDpiAwarenessContext", ^uintptr(3)) == 0 {
		api("SetProcessDPIAware")
	}
	dpi = int(api("GetDpiForSystem"))
	if dpi < 96 {
		dpi = 96
	}
	ui, err := connect()
	if err != nil {
		if len(os.Args) > 1 && os.Args[1] != "--machine" && os.Args[1] != "--combined" && os.Args[1] != "--enable-startup" {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		tell(err.Error(), false)
		return
	}
	if !ui {
		return
	}
	if !startGraphics() {
		tell("无法初始化 Windows GDI+ 图形组件。", false)
		return
	}
	defer stopGraphics()
	instance, _, _ = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW").Call(0)
	largeIcon, smallIcon = loadAppIcons()
	defer func() { freeIcons(largeIcon, smallIcon) }()
	if smallIcon == 0 {
		smallIcon = largeIcon
	}
	if largeIcon == 0 {
		largeIcon = smallIcon
	}
	cls := class{proc: syscall.NewCallback(procedure), instance: instance, cursor: api("LoadCursorW", 0, 32512), name: utf("WCDog.Native")}
	if api("RegisterClassW", ptr(&cls)) == 0 {
		tell("窗口注册失败", false)
		return
	}
	screenW, screenH := int(api("GetSystemMetrics", 0)), int(api("GetSystemMetrics", 1))
	width = min(1100, screenW*96/dpi-40)
	height = min(725, screenH*96/dpi-80)
	width = max(820, width)
	height = max(515, height)
	title := utf("WCDog   本机守护   |   " + scope())
	win = api("CreateWindowExW", 0, ptr(cls.name), ptr(title), windowStyle, uintptr(max(0, (screenW-px(width))/2)), uintptr(max(0, (screenH-px(height))/2)), dim(width), dim(height), 0, 0, instance, 0)
	runtime.KeepAlive(cls)
	runtime.KeepAlive(title)
	if win == 0 {
		tell("创建窗口失败", false)
		return
	}
	// WM_SETICON supplies the task switcher and title bar before the first show.
	send(win, 0x80, 1, largeIcon)
	send(win, 0x80, 0, smallIcon)
	var r rect
	api("GetClientRect", win, ptr(&r))
	width = int(r.right) * 96 / dpi
	height = int(r.bottom) * 96 / dpi
	initUI()
	api("DragAcceptFiles", win, 1)
	defer freeUI()
	trayAdd()
	t := utf("TaskbarCreated")
	taskbar = api("RegisterWindowMessageW", ptr(t))
	runtime.KeepAlive(t)
	api("SetTimer", win, 1, 600, 0)
	show()
	api("UpdateWindow", win)
	notifyReady()
	var message msg
	for {
		r := int32(api("GetMessageW", ptr(&message), 0, 0, 0))
		if r <= 0 {
			if r < 0 {
				tell(fmt.Sprint("消息循环异常 ", r), false)
			}
			break
		}
		if api("IsDialogMessageW", win, ptr(&message)) == 0 {
			api("TranslateMessage", ptr(&message))
			api("DispatchMessageW", ptr(&message))
		}
	}
}
