//go:build windows

package guard

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func testBinary(t *testing.T) string {
	t.Helper()
	exe, _ := os.Executable()
	b, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "试验 程序.exe")
	if err := os.WriteFile(path, b, 0700); err != nil {
		t.Fatal(err)
	}
	return path
}
func TestChild(t *testing.T) {
	if len(os.Args) < 2 || os.Args[len(os.Args)-1] != "--child" {
		return
	}
	file := strconv.Itoa(os.Getpid())
	if os.WriteFile(file, []byte("ready"), 0600) != nil {
		os.Exit(3)
	}
	for i := 0; i < 500; i++ {
		if _, err := os.Stat(file); os.IsNotExist(err) {
			os.Exit(0)
		}
		time.Sleep(20 * time.Millisecond)
	}
	os.Exit(4)
}
func await(t *testing.T, f func() bool) {
	t.Helper()
	until := time.Now().Add(5 * time.Second)
	for time.Now().Before(until) {
		if f() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("timeout")
}
func TestRealExit(t *testing.T) {
	path := testBinary(t)
	dir := filepath.Dir(path)
	db := filepath.Join(dir, "local.db")
	e := create(t, db)
	id, err := e.Add(Config{Path: path, Args: "-test.run=^TestChild$ -- --child"})
	if err != nil {
		t.Fatal(err)
	}
	ready := func(pid int) bool { _, err := os.Stat(filepath.Join(dir, strconv.Itoa(pid))); return err == nil }
	pid := func() int { return e.Snapshot()[0].PID }
	release := func(n int) {
		if err := os.Remove(filepath.Join(dir, strconv.Itoa(n))); err != nil {
			t.Fatal(err)
		}
	}
	await(t, func() bool { return ready(pid()) })
	p := pid()
	e.Close()
	e = create(t, db)
	await(t, func() bool { return pid() == p })
	e.mu.Lock()
	attached := e.entries[0].proc != nil
	e.mu.Unlock()
	if !attached {
		t.Error("Open exposed a stale PID before attaching to its handle")
	}
	t.Log(e.Events())
	release(p)
	await(t, func() bool { return pid() != p && ready(pid()) })
	if report := e.Report(); !strings.Contains(report, "试验 程序.exe") || !strings.Contains(report, "CPU") || !strings.Contains(report, "退出码为 0") {
		t.Errorf("missing incident %q", report)
	}
	if e.Snapshot()[0].Restarts != 1 {
		t.Fatal(e.Snapshot())
	}
	if err = e.Pause(id, true); err != nil {
		t.Fatal(err)
	}
	release(pid())
	await(t, func() bool { return pid() == 0 })
	time.Sleep(400 * time.Millisecond)
	if pid() != 0 {
		t.Fatal("unexpected restart")
	}
	if !strings.Contains(strings.Join(e.Events(), " "), "0x00000000") {
		t.Fatal(e.Events())
	}
}
func TestIdentityMismatch(t *testing.T) {
	exe, _ := os.Executable()
	p, err := observe(os.Getpid(), exe, 1)
	if p != nil || err == nil {
		t.Fatal("PID reuse not detected")
	}
}
