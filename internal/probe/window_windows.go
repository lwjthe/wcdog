package probe

import (
	"golang.org/x/sys/windows"
	"time"
	"unsafe"
)

type windowSearch struct {
	pid  uint32
	hwnd windows.HWND
}

var enumVisible = windows.NewCallback(func(h windows.HWND, s *windowSearch) uintptr {
	var pid uint32
	if _, err := windows.GetWindowThreadProcessId(h, &pid); err == nil && pid == s.pid && windows.IsWindowVisible(h) {
		s.hwnd = h
		return 0
	}
	return 1
})

// CloseWindow requests a normal close only for a visible window of the verified process.
func CloseWindow(pid int) bool {
	s := windowSearch{pid: uint32(pid)}
	_ = windows.EnumWindows(enumVisible, unsafe.Pointer(&s))
	var owner uint32
	if s.hwnd == 0 {
		return false
	}
	windows.GetWindowThreadProcessId(s.hwnd, &owner)
	if owner != s.pid {
		return false
	}
	r, _, _ := windows.NewLazySystemDLL("user32.dll").NewProc("PostMessageW").Call(uintptr(s.hwnd), 0x10, 0, 0)
	return r != 0
}

var ping = windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")

func windowResponse(pid int) (ok, available bool) {
	s := windowSearch{pid: uint32(pid)}
	_ = windows.EnumWindows(enumVisible, unsafe.Pointer(&s))
	if s.hwnd == 0 {
		return false, false
	}
	start := time.Now()
	var result uintptr
	// WM_NULL never changes the target. Bound the check and treat access failures as unknown.
	reply, _, err := ping.Call(uintptr(s.hwnd), 0, 0, 0, 0x22, 600, uintptr(unsafe.Pointer(&result)))
	var current uint32
	windows.GetWindowThreadProcessId(s.hwnd, &current)
	if current != s.pid {
		return false, false
	}
	if reply != 0 {
		return true, true
	}
	return false, err == windows.ERROR_TIMEOUT || time.Since(start) >= 590*time.Millisecond
}
