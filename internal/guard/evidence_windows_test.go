package guard

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"wcdog/internal/probe"
)

func TestEvidenceIsolation(t *testing.T) {
	now := time.Now()
	b := []byte(`<Events><Event><System><EventID>1000</EventID><Provider Name="Application Error"/><TimeCreated SystemTime="` + now.Format(time.RFC3339Nano) + `"/></System><EventData><Data Name="AppPath">a.exe</Data><Data Name="ProcessId">0x20</Data><Data Name="ExceptionCode">c0000005</Data></EventData></Event></Events>`)
	if !strings.Contains(matchEvents(b, now, "a.exe", 32), "c0000005") || matchEvents(b, now, "b.exe", 32) != "" || matchEvents(b, now, "a.exe", 33) != "" || matchEvents(b, now.Add(time.Hour), "a.exe", 32) != "" {
		t.Fatal("misattributed crash")
	}
	p := fixture(t, "error.log", "secret=hidden ENOSPC")
	hit := logEvidence(p, now)
	if strings.Contains(hit, "hidden") || !strings.Contains(hit, "磁盘") {
		t.Fatal(hit)
	}
}
func TestEventQuery(t *testing.T) {
	if msg := eventEvidence(time.Now(), "no.exe", 42); strings.Contains(msg, "不可读") {
		t.Fatal(msg)
	}
}
func TestRestorePaused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	e := create(t, path)
	id := dormant(t, e)
	if err := e.ConfigureRule(id, Force, "TCP", "example.org:80", Rule{Action: 2}); err == nil {
		t.Fatal("remote probe allowed to kill")
	}
	if err := e.ConfigureRule(id, Monitor, "TCP", "127.0.0.1:80", Rule{}); err != nil {
		t.Fatal(err)
	}
	e.Close()
	if Restore(path) == nil {
		t.Fatal("overwrote db")
	}
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := Restore(path); err != nil {
		t.Fatal(err)
	}
	e = create(t, path)
	if v := e.Snapshot()[0]; !v.Paused || v.ID != id || v.PID != 0 || v.Kind != "TCP" {
		t.Fatal(v)
	}
}
func TestPauseCancelsClose(t *testing.T) {
	e := create(t, filepath.Join(t.TempDir(), "db"))
	id := dormant(t, e)
	e.mu.Lock()
	v := e.entries[0]
	v.requested = true
	v.testing = true
	rev := v.revision
	e.mu.Unlock()
	if err := e.Pause(id, true); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.applyResult(v, probe.Result{Alert: true})
	if v.requested || v.testing || v.revision == rev {
		t.Fatal("stale intervention")
	}
}
func TestDependencyGate(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := l.Addr().String()
	l.Close()
	e := create(t, filepath.Join(t.TempDir(), "db"))
	path := testBinary(t)
	id, err := e.Add(Config{Path: path, Args: "-test.run=^TestChild$ -- --child", Mode: Monitor})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.ConfigureRule(id, Force, "", "", Rule{Dependency: address}); err != nil {
		t.Fatal(err)
	}
	await(t, func() bool { return e.Snapshot()[0].Status == "等待上游恢复" })
	if e.Snapshot()[0].PID != 0 {
		t.Fatal("launched during outage")
	}
	l, err = net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	e.mu.Lock()
	e.entries[0].nextCheck = time.Time{}
	e.mu.Unlock()
	await(t, func() bool { return e.Snapshot()[0].PID != 0 })
	if err = e.Pause(id, true); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	p := e.entries[0].proc
	e.mu.Unlock()
	defer func() {
		if p != nil {
			child, _ := os.FindProcess(p.pid)
			if child != nil {
				child.Kill()
				child.Wait()
			}
		}
	}()
}
