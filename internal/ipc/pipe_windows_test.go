package ipc

import (
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
	"testing"
	"wcdog/internal/guard"
)

func TestMachinePipeAdmission(t *testing.T) {
	if interactiveSession(0) || interactiveSession(^uint32(0)) || !interactiveSession(1) {
		t.Fatal("invalid interactive session policy")
	}
	// Use the machine admission path on a private test pipe. No live SCM or
	// application database is involved. The client still checks the test PID.
	client, err := New(filepath.Join(t.TempDir(), "machine.db"), false)
	if err != nil {
		t.Fatal(err)
	}
	machine := client
	machine.Machine = true
	s, err := Listen(machine)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.allowClient(windows.InvalidHandle) {
		t.Fatal("invalid pipe allowed")
	}
	if !interactiveSession(client.session) {
		t.Skip("requires an interactive client")
	}
	go s.Serve()
	if _, err = client.Status(); err != nil {
		t.Fatal(err)
	}
	if err = client.Shutdown(); err == nil {
		t.Fatal("machine shutdown accepted")
	}
	path := filepath.Join(filepath.Dir(client.db), "worker.cmd")
	if err = os.WriteFile(path, []byte("@exit /b 0"), 0600); err != nil {
		t.Fatal(err)
	}
	c := guard.Config{Path: path, Mode: guard.Monitor}
	review, err := guard.Resolve(c)
	if err != nil {
		t.Fatal(err)
	}
	id, err := client.AddReviewed(c, review)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = client.AddReviewed(c, review); err == nil {
		t.Fatal("accepted duplicate")
	}
	a, err := client.Status()
	if err != nil || len(a.Rows) != 1 || a.Rows[0].ID != id || a.Rows[0].PID != 0 {
		t.Fatal("lost monitored row", err)
	}
	if err = client.Remove(id); err != nil {
		t.Fatal(err)
	}
}

func TestSessionACL(t *testing.T) {
	db := filepath.Join(t.TempDir(), "db")
	c, err := New(db, false)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Listen(c)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	go s.Serve()
	if _, err = c.Status(); err != nil {
		t.Fatal(err)
	}
	if _, err = c.call(request{Op: "unknown"}); err == nil {
		t.Fatal("unknown operation accepted")
	}
	if peerOK(uint32(os.Getpid()), "S-1-5-18", c.session) || peerOK(uint32(os.Getpid()), c.sid, c.session+1) {
		t.Fatal("wrong identity")
	}
	path := filepath.Join(filepath.Dir(db), "worker.cmd")
	os.WriteFile(path, []byte("@exit /b 0"), 0600)
	raw := guard.Config{Path: path, Mode: guard.Monitor}
	cfg, err := guard.Resolve(raw)
	if err != nil {
		t.Fatal(err)
	}
	id, err := c.AddReviewed(raw, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Pause(id, true); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s2, err := Listen(c)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	go s2.Serve()
	v, err := c.Status()
	if err != nil || len(v.Rows) != 1 || !v.Rows[0].Paused {
		t.Fatal(err, v)
	}
	if err = c.Start(id); err == nil {
		t.Fatal("started while paused")
	}
}
