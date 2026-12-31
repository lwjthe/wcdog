package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"wcdog/internal/guard"
	"wcdog/internal/ipc"
)

func TestCombinedTargetLifecycle(t *testing.T) {
	dir := t.TempDir()
	original, other := engine, background
	defer func() { engine, background = original, other }()
	// Both test endpoints use session ACLs and isolated stores. No SCM writes.
	start := func(name string) (ipc.Client, *ipc.Server) {
		c, x := ipc.New(filepath.Join(dir, name), false)
		if x != nil {
			t.Fatal(x)
		}
		s, x := ipc.Listen(c)
		if x != nil {
			t.Fatal(x)
		}
		t.Cleanup(s.Close)
		go s.Serve()
		return c, s
	}
	var s *ipc.Server
	engine, _ = start("desktop.db")
	engine.Combined = true
	background, s = start("background.db")
	path := filepath.Join(dir, "test.cmd")
	if x := os.WriteFile(path, []byte("@exit /b 0"), 0600); x != nil {
		t.Fatal(x)
	}
	raw := guard.Config{Path: path, Mode: guard.Monitor}
	c, x := guard.Resolve(raw)
	if x != nil {
		t.Fatal(x)
	}
	for _, tc := range []struct {
		choice int
		attach bool
		want   ipc.Client
	}{{0, false, background}, {1, false, engine}, {2, false, background}, {0, true, engine}} {
		result, x := chooseController(c, tc.choice, tc.attach)
		if x != nil || result != tc.want {
			t.Fatal(tc, x)
		}
	}
	id, x := background.AddReviewed(raw, c)
	if x != nil {
		t.Fatal(x)
	}
	if _, x := chooseController(c, 1, false); x == nil {
		t.Fatal("cross-store duplicate")
	}
	if x = background.Pause(id, true); x != nil {
		t.Fatal(x)
	}
	a, x := combinedStatus()
	if x != nil || len(a.Rows) != 1 || controller(a.Rows[0]) != background {
		t.Fatal(a, x)
	}
	v := a.Rows[0]
	if _, x = engine.ImportPaused(v); x != nil {
		t.Fatal(x)
	}
	if x = background.RemoveTransferred(v); x != nil {
		t.Fatal(x)
	}
	a, x = combinedStatus()
	if x != nil || len(a.Rows) != 1 || !a.Rows[0].Paused || controller(a.Rows[0]) != engine {
		t.Fatal(a, x)
	}
	s.Close()
	if _, err := chooseController(c, 1, false); err == nil || !strings.Contains(err.Error(), "后台服务") {
		t.Fatalf("expected the failed peer to be named, got %v", err)
	}
	a, x = combinedStatus()
	if x != nil || len(a.Rows) != 1 || a.Warning == "" {
		t.Fatal("lost session on service outage", x)
	}
}
