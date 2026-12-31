package probe

import (
	"context"
	"golang.org/x/sys/windows"
	"os"
	"runtime"
	"testing"
	"unsafe"
)

func TestWindowMissing(t *testing.T) {
	p := Probe{Kind: "窗口", PID: -1}
	for i := 0; i < 4; i++ {
		if r := p.Check(context.Background()); !r.Unavailable || r.Alert {
			t.Fatalf("absent window reported as hung: %+v", r)
		}
	}
}
func TestHungWindow(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	lib := windows.NewLazySystemDLL("user32.dll")
	class, _ := windows.UTF16PtrFromString("STATIC")
	h, _, err := lib.NewProc("CreateWindowExW").Call(0x80, uintptr(unsafe.Pointer(class)), 0, 0x90000000, 32000, 32000, 1, 1, 0, 0, 0, 0)
	if h == 0 {
		t.Fatal(err)
	}
	defer lib.NewProc("DestroyWindow").Call(h)
	// Do not pump messages on this thread. Probe the test-owned window from another thread.
	results := make(chan Result, 3)
	go func() {
		p := Probe{Kind: "窗口", PID: os.Getpid()}
		for i := 0; i < 3; i++ {
			results <- p.Check(context.Background())
		}
	}()
	for i := 0; i < 3; i++ {
		r := <-results
		if r.Unavailable || r.OK || r.Alert != (i == 2) || r.Restart {
			t.Fatal(i, r)
		}
	}
}
