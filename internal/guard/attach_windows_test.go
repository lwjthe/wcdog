package guard

import (
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestReattachIdle(t *testing.T) {
	path := testBinary(t)
	e := create(t, filepath.Join(t.TempDir(), "test.db"))
	id, err := e.Add(Config{Path: path, Args: "-test.run=^TestChild$ -- --child", Mode: Monitor})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Pause(id, true); err != nil {
		t.Fatal(err)
	}
	if err = e.Configure(id, Force, "窗口", ""); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(path, "-test.run=^TestChild$", "--", "--child")
	cmd.Dir = filepath.Dir(path)
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	all, err := Processes()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range all {
		if p.PID == cmd.Process.Pid {
			c, err := Inspect(p)
			if err != nil {
				t.Fatal(err)
			}
			c.Mode = Monitor
			got, err := e.Attach(p, c)
			if err != nil || got != id {
				t.Fatal("idle entry not reused", err)
			}
			rows := e.Snapshot()
			v := rows[0]
			if len(rows) != 1 || v.PID != p.PID || !v.Paused || v.Mode != Force || v.Kind != "窗口" || v.Recovery.Retry {
				t.Fatal(rows)
			}
			return
		}
	}
	t.Fatal("missing test child")
}
func TestAttachRunning(t *testing.T) {
	path := testBinary(t)
	cmd := exec.Command(path, "-test.run=^TestChild$", "--", "--child")
	cmd.Dir = filepath.Dir(path)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	var p Candidate
	all, err := Processes()
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range all {
		if x.PID == cmd.Process.Pid {
			p = x
		}
	}
	if p.PID == 0 {
		t.Fatal("target missing")
	}
	c, err := Inspect(p)
	if err != nil || len(arguments(c.Args)) != 3 {
		t.Fatal(c, err)
	}
	e := create(t, filepath.Join(t.TempDir(), "state.db"))
	p.Created++
	if _, err = e.Attach(p, c); err == nil {
		t.Fatal("accepted stale PID")
	}
	p.Created--
	if _, err = e.Add(c); err == nil || len(e.Snapshot()) != 0 {
		t.Fatal("file add occupied live instance before attachment")
	}
	id, err := e.Attach(p, c)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.Attach(p, c); err == nil {
		t.Fatal("duplicate")
	}
	time.Sleep(300 * time.Millisecond)
	if v := e.Snapshot()[0]; v.ID != id || v.PID != p.PID || v.Restarts != 0 {
		t.Fatal(v)
	}
}
