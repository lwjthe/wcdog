package guard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMissingDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	e := create(t, path)
	dormant(t, e)
	e.Close()
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if reset, err := Open(path); err == nil {
		reset.Close()
		t.Fatal("silently initialized empty database")
	}
	if err := os.WriteFile(path+"-wal", []byte("old WAL"), 0600); err != nil {
		t.Fatal(err)
	}
	if Restore(path) == nil {
		t.Fatal("restored over stale WAL")
	}
}
func TestRealStorageFailure(t *testing.T) {
	e := create(t, filepath.Join(t.TempDir(), "watch.db"))
	id := dormant(t, e)
	e.mu.Lock()
	v := e.entries[0]
	_, err := e.db.Exec("PRAGMA max_page_count=1")
	if err != nil {
		e.mu.Unlock()
		t.Fatal(err)
	}
	e.incident(v, time.Now(), strings.Repeat("x", 128*1024), 0)
	if len(e.store.memory) != 1 {
		e.mu.Unlock()
		t.Fatal("missing fallback")
	}
	if _, err = e.db.Exec("PRAGMA max_page_count=51200"); err != nil {
		e.mu.Unlock()
		t.Fatal(err)
	}
	e.pressure(e.rec.latest)
	n := len(e.store.memory)
	e.mu.Unlock()
	if n != 0 || !strings.Contains(e.Report(), "xxxxx") {
		t.Fatal("missing backfill")
	}
	if err = e.Pause(id, true); err != nil {
		t.Fatal(err)
	}
}
func TestProcessTrend(t *testing.T) {
	path, _ := os.Executable()
	p, err := observe(os.Getpid(), path, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	v := entry{proc: p}
	v.PID = p.pid
	v.Created = p.created
	for i := range 13 {
		v.sampleUsage(time.Now().Add(time.Duration(i)*5*time.Second), 1)
	}
	if !strings.Contains(v.usageText(), "句柄") {
		t.Fatal(v.usageText())
	}
	v.Created++
	if v.usageText() != "" {
		t.Fatal("reused identity")
	}
}
