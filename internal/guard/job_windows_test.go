package guard

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMultipleWorkers(t *testing.T) {
	bat := fixture(t, "start.cmd", "@echo off\r\nstart \"\" /b python.exe worker.py a\r\nstart \"\" /b python.exe worker.py b\r\n")
	dir := filepath.Dir(bat)
	if err := os.WriteFile(filepath.Join(dir, "worker.py"), []byte(`import sys,time,pathlib
import os
f=pathlib.Path(sys.argv[1]);f.write_text(str(os.getpid()))
for i in range(200):
 if not f.exists(): break
 time.sleep(.04)
`), 0600); err != nil {
		t.Fatal(err)
	}
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	e := create(t, filepath.Join(dir, "test.db"))
	id, err := e.Add(Config{Path: bat})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		e.Pause(id, true)
		os.Remove(a)
		os.Remove(b)
		await(t, func() bool { return e.Snapshot()[0].PID == 0 && e.Snapshot()[0].JobName == "" })
	}()
	await(t, func() bool { return regular(a) && regular(b) && e.Snapshot()[0].Status != "运行中" })
	v := e.Snapshot()[0]
	if v.PID != 0 || v.WorkerPath != "" || v.Restarts != 0 {
		t.Fatal("picked an arbitrary worker", v)
	}
	if err := e.Start(id); err == nil {
		t.Fatal("allowed duplicate launch")
	}
	pid, err := os.ReadFile(b)
	if err != nil {
		t.Fatal(err)
	}
	all, err := Processes()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range all {
		if fmt.Sprint(p.PID) == string(pid) {
			found = true
			c, err := Inspect(p)
			if err != nil {
				t.Fatal(err)
			}
			c.Mode = Monitor
			if _, err = e.Attach(p, c); err == nil {
				t.Fatal("attached a worker owned by a job")
			}
		}
	}
	if !found {
		t.Fatal("worker missing")
	}
	os.Remove(a)
	await(t, func() bool { return filepath.Base(e.Snapshot()[0].WorkerPath) == "python.exe" })
	if e.Snapshot()[0].Restarts != 0 {
		t.Fatal("unexpected restart")
	}
}
func TestBatchFollowsWorker(t *testing.T) {
	bat := fixture(t, "start.cmd", "@echo off\r\nstart \"\" /b python.exe worker.py\r\n")
	dir := filepath.Dir(bat)
	db := filepath.Join(dir, "job.db")
	if err := os.WriteFile(filepath.Join(dir, "worker.py"), []byte(`import time, pathlib
f=pathlib.Path('working');f.write_text('1')
for i in range(150):
 if not f.exists(): break
 time.sleep(.05)
`), 0600); err != nil {
		t.Fatal(err)
	}
	e := create(t, db)
	id, err := e.Add(Config{Path: bat})
	if err != nil {
		t.Fatal(err)
	}
	await(t, func() bool {
		v := e.Snapshot()[0]
		return v.PID != 0 && v.WorkerPath != "" && regular(filepath.Join(dir, "working"))
	})
	v := e.Snapshot()[0]
	if v.Restarts != 0 || filepath.Base(v.WorkerPath) != "python.exe" {
		t.Error(v)
	}
	e.Close()
	e = create(t, db)
	if e.Snapshot()[0].PID != v.PID {
		t.Error("lost worker")
	}
	if err = e.Pause(id, true); err != nil {
		t.Fatal(err)
	}
	os.Remove(filepath.Join(dir, "working"))
	await(t, func() bool { return e.Snapshot()[0].PID == 0 })
	time.Sleep(time.Millisecond * 50)
}
