package main

import (
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
	"os"
	"path/filepath"
	"testing"
	"time"
	"wcdog/internal/ipc"
)

func TestCoreLifecycle(t *testing.T) {
	cfg := serviceConfig()
	if cfg.StartType != mgr.StartAutomatic || cfg.ServiceStartName != "NT SERVICE\\"+ipc.ServiceName {
		t.Fatal(cfg)
	}
	c, x := ipc.New(filepath.Join(t.TempDir(), "watch.db"), false)
	if x != nil {
		t.Fatal(x)
	}
	for _, cmd := range []svc.Cmd{svc.Stop, svc.Shutdown} {
		in := make(chan svc.ChangeRequest, 2)
		out := make(chan svc.Status, 4)
		done := make(chan uint32, 1)
		go func() { _, code := (coreService{c}).Execute(nil, in, out); done <- code }()
		expect := func(state svc.State) {
			select {
			case s := <-out:
				if s.State != state {
					t.Fatal(s)
				}
			case code := <-done:
				t.Fatalf("unexpected exit %d", code)
			case <-time.After(5 * time.Second):
				t.Fatal("timeout")
			}
		}
		expect(svc.StartPending)
		expect(svc.Running)
		in <- svc.ChangeRequest{Cmd: svc.Interrogate}
		expect(svc.Running)
		if _, x = c.Status(); x != nil {
			t.Fatal(x)
		}
		path, x := c.ExportReport()
		if x != nil {
			t.Fatal(x)
		}
		if b, x := os.ReadFile(path); x != nil || len(b) < 4 {
			t.Fatal(x)
		}
		in <- svc.ChangeRequest{Cmd: cmd}
		select {
		case code := <-done:
			if code != 0 {
				t.Fatal(code)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("stop timeout")
		}
		if (<-out).State != svc.StopPending {
			t.Fatal("missing stop pending")
		}
	}
}
