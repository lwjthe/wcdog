package guard

import (
	"golang.org/x/sys/windows/svc"
	"path/filepath"
	"testing"
	"time"
)

func TestServiceReadOnly(t *testing.T) {
	names, err := Services()
	if err != nil || len(names) == 0 {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "test.db")
	e := create(t, path)
	var name string
	for _, n := range names {
		if s, x := serviceStatus(n); x == nil && s.State == svc.Running {
			name = n
			break
		}
	}
	if name == "" {
		t.Fatal("no readable services")
	}
	id, err := e.AddService(name, Monitor)
	if err != nil {
		t.Fatal(err)
	}
	if e.Snapshot()[0].Service != name || e.Snapshot()[0].PID == 0 {
		t.Fatal("missing service identity")
	}
	if _, err = e.AddService(name, Monitor); err == nil {
		t.Fatal("duplicate")
	}
	if err = e.Pause(id, true); err != nil {
		t.Fatal(err)
	}
	e.Close()
	e = create(t, path)
	if !e.Snapshot()[0].Paused || e.Snapshot()[0].Service != name {
		t.Fatal("lost service state")
	}
	dst := create(t, filepath.Join(t.TempDir(), "dst.db"))
	old := e.Snapshot()[0]
	if _, err = dst.ImportPaused(old); err != nil {
		t.Fatal(err)
	}
	if err = e.RemoveTransferred(old); err != nil {
		t.Fatal(err)
	}
	if v := dst.Snapshot()[0]; !v.Paused || v.Service != name || v.PID == 0 || v.Restarts != 0 {
		t.Fatal(v)
	}
}
func TestServiceManualStartIsNotRestart(t *testing.T) {
	v := &entry{pendingStart: true}
	v.serviceTransition(svc.Status{State: svc.Running, ProcessId: 45}, time.Now(), 0)
	if v.Restarts != 0 {
		t.Fatal("manual service start counted as recovery")
	}
}
func TestServiceStopWithoutPID(t *testing.T) {
	now := time.Now()
	v := &entry{Target: Target{Config: Config{Service: "test", Mode: Force}, Recovery: State{Mode: Force}}}
	v.serviceTransition(svc.Status{State: svc.StopPending}, now, 0)
	v.serviceTransition(svc.Status{State: svc.Stopped}, now, 30*time.Second)
	v.serviceTransition(svc.Status{State: svc.Stopped}, now.Add(time.Second), 30*time.Second)
	if v.Recovery.Due(now.Add(29*time.Second)) || !v.Recovery.Due(now.Add(30*time.Second)) {
		t.Fatal("missing or sliding recovery", v.Recovery)
	}
}
func TestServiceDecisions(t *testing.T) {
	n := time.Now()
	v := &entry{Target: Target{Recovery: State{Mode: Force}, Config: Config{Service: "test"}, PID: 123}}
	v.serviceTransition(svc.Status{State: svc.Stopped, Win32ExitCode: 1067}, n, 30*time.Second)
	if v.Recovery.Due(n.Add(29*time.Second)) || !v.Recovery.Due(n.Add(31*time.Second)) {
		t.Fatal("SCM grace ignored")
	}
	v.serviceTransition(svc.Status{State: svc.Running, ProcessId: 456}, n.Add(20*time.Second), 0)
	if v.PID != 456 || v.Recovery.Due(n.Add(time.Minute)) {
		t.Fatal("duplicate restart")
	}
	v.Recovery.Paused = true
	v.Paused = true
	v.serviceTransition(svc.Status{State: svc.Stopped}, n.Add(time.Minute), 0)
	if v.Recovery.Due(n.Add(time.Hour)) {
		t.Fatal("paused service")
	}
}
