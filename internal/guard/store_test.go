package guard

import (
	"os"
	"path/filepath"
	"testing"
)

func create(t *testing.T, path string) *Engine {
	t.Helper()
	e, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	return e
}
func dormant(t *testing.T, e *Engine) string {
	t.Helper()
	path := testBinary(t)
	id, err := e.Add(Config{Path: path, Mode: Monitor})
	if err != nil {
		t.Fatal(err)
	}
	return id
}
func TestReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "本地.db")
	e := create(t, path)
	id := dormant(t, e)
	if err := e.Pause(id, true); err != nil {
		t.Fatal(err)
	}
	e.Close()
	e = create(t, path)
	rows := e.Snapshot()
	if len(rows) != 1 || rows[0].ID != id || !rows[0].Paused || rows[0].PID != 0 || len(e.Events()) < 2 {
		t.Fatal(rows)
	}
	if err := e.Remove(id); err != nil || len(e.Snapshot()) > 0 {
		t.Fatal(err)
	}
}
func TestPauseWriteFailure(t *testing.T) {
	e := create(t, filepath.Join(t.TempDir(), "local.db"))
	id := dormant(t, e)
	e.db.Close()
	if e.Pause(id, true) == nil || !e.Snapshot()[0].Paused {
		t.Fatal("pause must survive in memory")
	}
}
func TestRejectDuplicateAndSelf(t *testing.T) {
	e := create(t, filepath.Join(t.TempDir(), "local.db"))
	dormant(t, e)
	if _, err := e.Add(e.Snapshot()[0].Config); err == nil {
		t.Fatal("duplicate")
	}
	exe, _ := os.Executable()
	if _, err := e.Add(Config{Path: exe}); err == nil {
		t.Fatal("recursive guard")
	}
}
