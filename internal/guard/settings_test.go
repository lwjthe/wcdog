//go:build windows

package guard

import (
	"os"
	"path/filepath"
	"testing"
	"time"
	"wcdog/internal/probe"
)

func TestProbeConfiguration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "watch.db")
	e := create(t, path)
	id := dormant(t, e)
	if e.Configure(id, Force, "HTTP", "file:///a") == nil {
		t.Fatal("bad URL")
	}
	if err := e.Pause(id, true); err != nil {
		t.Fatal(err)
	}
	if err := e.Configure(id, Abnormal, "TCP", "127.0.0.1:8765"); err != nil {
		t.Fatal(err)
	}
	e.Close()
	e = create(t, path)
	v := e.Snapshot()[0]
	if !v.Paused || v.Kind != "TCP" || v.Mode != Abnormal || v.PID != 0 {
		t.Fatal(v)
	}
}
func TestProbeLoop(t *testing.T) {
	e := create(t, filepath.Join(t.TempDir(), "test.db"))
	id := dormant(t, e)
	if err := e.Configure(id, Monitor, "文件", filepath.Join(t.TempDir(), "missing")); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	v := e.entries[0]
	// Use the test's own real process handle. A slow scheduler tick must not
	// discard a synthetic PID or inspect an unrelated process.
	exe, err := os.Executable()
	if err != nil {
		e.mu.Unlock()
		t.Fatal(err)
	}
	v.proc, err = observe(os.Getpid(), exe, 0)
	if err != nil {
		e.mu.Unlock()
		t.Fatal(err)
	}
	v.Started = time.Now().Add(-time.Minute)
	v.PID = os.Getpid()
	e.mu.Unlock()
	for i := 0; i < 3; i++ {
		e.mu.Lock()
		e.scheduleProbe(v, time.Now().Add(time.Duration(i)*6*time.Second))
		e.mu.Unlock()
		await(t, func() bool { e.mu.Lock(); defer e.mu.Unlock(); return !v.testing })
	}
	if r := e.Snapshot()[0]; r.Health == "" || r.Restarts != 0 || r.Health == "正常" {
		t.Fatal(r)
	}
	e.mu.Lock()
	e.applyResult(v, probe.Result{OK: true})
	e.mu.Unlock()
	if e.Snapshot()[0].Health != "正常" {
		t.Fatal("missing recovery")
	}
}
