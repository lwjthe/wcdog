package guard

import (
	"path/filepath"
	"testing"
)

func TestSafeMove(t *testing.T) {
	a := create(t, filepath.Join(t.TempDir(), "a.db"))
	b := create(t, filepath.Join(t.TempDir(), "b.db"))
	id := dormant(t, a)
	v := a.Snapshot()[0]
	if _, err := b.ImportPaused(v); err == nil {
		t.Fatal("not paused")
	}
	if err := a.Pause(id, true); err != nil {
		t.Fatal(err)
	}
	if err := a.ConfigureRule(id, Monitor, "TCP", "127.0.0.1:1111", Rule{}); err != nil {
		t.Fatal(err)
	}
	v = a.Snapshot()[0]
	bad := v
	bad.PID = 500
	if _, err := b.ImportPaused(bad); err == nil {
		t.Fatal("moved live PID")
	}
	newID, err := b.ImportPaused(v)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.ImportPaused(v); err == nil {
		t.Fatal("duplicate")
	}
	if err = a.Pause(id, false); err != nil {
		t.Fatal(err)
	}
	if a.RemoveTransferred(v) == nil {
		t.Fatal("dropped changed configuration")
	}
	r := b.Snapshot()[0]
	if !r.Paused || r.ID != newID || r.Kind != "TCP" || r.Endpoint != v.Endpoint || r.PID != 0 {
		t.Fatal(r)
	}
}
