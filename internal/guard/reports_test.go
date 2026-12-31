//go:build windows

package guard

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConcurrentIncidents(t *testing.T) {
	e := create(t, filepath.Join(t.TempDir(), "reports.db"))
	now := time.Now()
	e.mu.Lock()
	for _, id := range []string{"first.exe", "second.exe", "third.exe"} {
		v := entry{Target: Target{Config: Config{Path: id}}}
		e.capture(&v, now, 1)
		if id == "second.exe" {
			now = now.Add(2 * time.Second)
		}
	}
	e.mu.Unlock()
	if s := e.Report(); !strings.Contains(s, "first.exe") || !strings.Contains(s, "second.exe") || !strings.Contains(s, "third.exe") {
		t.Fatal(s)
	}
}
func TestRetention(t *testing.T) {
	e := create(t, filepath.Join(t.TempDir(), "retention.db"))
	now := time.Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := 0; i < 102; i++ {
		if err := e.persistIncident(now.Add(time.Duration(i)*time.Second), "event"); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := e.db.QueryRow("select count(*) from incidents").Scan(&n); err != nil || n != 100 {
		t.Fatal(n, err)
	}
}
