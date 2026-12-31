package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"wcdog/internal/fleet"
	"wcdog/internal/guard"
	"wcdog/internal/ipc"
)

func TestWebLocalIPC(t *testing.T) {
	dir := t.TempDir()
	client, err := ipc.New(filepath.Join(dir, "test.db"), false)
	if err != nil {
		t.Fatal(err)
	}
	server, err := ipc.Listen(client)
	if err != nil {
		t.Fatal(err)
	}
	go server.Serve()
	defer server.Close()
	raw := guard.Config{Path: filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), Mode: guard.Monitor, Args: "/d /c echo private-test-value"}
	resolved, err := guard.Resolve(raw)
	if err != nil {
		t.Fatal(err)
	}
	id, err := client.AddReviewed(raw, resolved)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := client.Status()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows.Rows) != 1 || !strings.Contains(rows.Rows[0].Recent[0], "已添加") || rows.Rows[0].Recent[1] != "" {
		t.Fatal("missing or duplicate instance activity")
	}
	g := grant("桌面", rows.Rows[0])
	g.Writable = true
	a := agent{config: config{Credentials: fleet.Credentials{Device: "dev", Key: "testkey"}, Grants: []permission{g}}, peers: map[string]ipc.Client{"桌面": client}}
	view := a.View()
	b, _ := json.Marshal(view)
	if strings.Contains(string(b), "private-test") || strings.Contains(string(b), "System32") || strings.Contains(string(b), "已添加") {
		t.Fatal("sensitive data")
	}
	cmd := fleet.Command{Device: "dev", ID: "a", Target: id, Action: "pause", Actor: "admin", Expires: time.Now().Unix() + 15, Version: view.Targets[0].Version}
	if a.Apply(cmd).State != "已执行" || !client.Snapshot()[0].Paused {
		t.Fatal("pause")
	}
	if a.Apply(cmd).State != "已拒绝" {
		t.Fatal("stale command executed")
	}
	cmd.Action = "resume"
	cmd.Version = a.View().Targets[0].Version
	if a.Apply(cmd).State != "已执行" || client.Snapshot()[0].Paused {
		t.Fatal("resume")
	}
	a.Grants[0].Pin = "obsolete"
	if a.View().Targets[0].Available {
		t.Fatal("authorization invalidation")
	}
	a.peers = nil
	if a.View().Targets[0].Available {
		t.Fatal("unavailable reported as live")
	}
}
func TestCredentialStorage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "link")
	c := config{Credentials: fleet.Credentials{Key: "credential-test-value"}}
	if err := save(path, c); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(b), c.Key) {
		t.Fatal("plaintext")
	}
	raw, err := protect(b, false)
	if err != nil || !strings.Contains(string(raw), c.Key) {
		t.Fatal(err)
	}
}
