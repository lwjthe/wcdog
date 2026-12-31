package guard

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestPausedManualStart(t *testing.T) {
	e := create(t, filepath.Join(t.TempDir(), "local.db"))
	id, err := e.Add(Config{Path: testBinary(t), Args: "-test.run=^TestChild$", Mode: Monitor})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Pause(id, true); err != nil {
		t.Fatal(err)
	}
	if err = e.Start(id); err == nil {
		t.Error("paused target was launched")
		await(t, func() bool { return e.Snapshot()[0].PID == 0 })
	}
}
func TestConflictAfterFirstCheck(t *testing.T) {
	path := testBinary(t)
	c := Config{Path: path, Dir: filepath.Dir(path), Args: "-test.run=^TestChild$ -- --child"}
	if err := checkVacant(path); err != nil {
		t.Fatal(err)
	}
	start := func() error {
		p, err := launch(c)
		if err == nil {
			t.Cleanup(func() { syscall.TerminateProcess(p.handle, 0); syscall.WaitForSingleObject(p.handle, 3000); p.close() })
		}
		return err
	}
	if err := start(); err != nil {
		t.Fatal(err)
	}
	if err := start(); err == nil {
		t.Fatal("another instance ran after preflight")
	}
}
func TestUnsavedPausePriority(t *testing.T) {
	e := create(t, filepath.Join(t.TempDir(), "local.db"))
	id := dormant(t, e)
	e.db.Close()
	if e.Pause(id, true) == nil {
		t.Fatal("unexpected success")
	}
	e.mu.Lock()
	e.rec.until = time.Now().Add(time.Minute)
	e.recordSample(e.rec.latest)
	e.mu.Unlock()
	if !strings.Contains(e.Warning(), "未保存") {
		t.Fatal(e.Warning())
	}
}
func TestFreshHealthAfterReopen(t *testing.T) {
	db := filepath.Join(t.TempDir(), "local.db")
	e := create(t, db)
	id := dormant(t, e)
	e.mu.Lock()
	v := e.entries[0]
	v.Health = "正常"
	v.PID = os.Getpid()
	v.Created = 1
	e.mu.Unlock()
	if err := e.Pause(id, true); err != nil {
		t.Fatal(err)
	}
	e.Close()
	e = create(t, db)
	if row := e.Snapshot()[0]; row.Health != "" || row.PID != 0 {
		t.Fatal("stale verification", row.Health, row.PID)
	}
}
