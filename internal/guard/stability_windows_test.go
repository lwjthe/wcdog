package guard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"wcdog/internal/probe"
)

func TestPressureKeepsMaintenance(t *testing.T) {
	db := filepath.Join(t.TempDir(), "watch.db")
	e := create(t, db)
	id := dormant(t, e)
	e.mu.Lock()
	before := e.rec.latest
	before.Free = map[string]uint64{filepath.VolumeName(db): 1}
	e.recordSample(before)
	e.capture(e.entries[0], time.Now(), 7)
	e.mu.Unlock()
	if err := e.Pause(id, true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(e.Warning(), "空间") || !strings.Contains(e.Report(), "00000007") {
		t.Fatal("missing in-memory evidence or disk warning")
	}
	var n int
	if err := e.db.QueryRow("select count(*) from incidents").Scan(&n); err != nil || n != 0 {
		t.Fatal("incident persisted under pressure")
	}
	e.Close()
	e = create(t, db)
	if !e.Snapshot()[0].Paused {
		t.Fatal("lost pause")
	}
}
func TestRecoveryOnAuthorizedFailure(t *testing.T) {
	e := create(t, filepath.Join(t.TempDir(), "watch.db"))
	path := testBinary(t)
	id, err := e.Add(Config{Path: path, Args: "-test.run=^TestChild$ -- --child"})
	if err != nil {
		t.Fatal(err)
	}
	await(t, func() bool { return e.Snapshot()[0].PID != 0 })
	pid := e.Snapshot()[0].PID
	t.Cleanup(func() {
		e.Pause(id, true)
		e.mu.Lock()
		defer e.mu.Unlock()
		if p := e.entries[0].proc; p != nil {
			if child, x := os.FindProcess(p.pid); x == nil {
				child.Kill()
				child.Wait()
			}
		}
	})
	for _, action := range []int{0, 2} {
		if err = e.ConfigureRule(id, Force, "TCP", "127.0.0.1:1", Rule{Action: action}); err != nil {
			t.Fatal(err)
		}
		e.mu.Lock()
		v := e.entries[0]
		v.Started = time.Now().Add(-time.Minute)
		e.applyResult(v, probe.Result{Alert: true})
		if action == 2 {
			v.deadline = time.Now().Add(-time.Second)
			e.applyResult(v, probe.Result{Alert: true})
		}
		e.mu.Unlock()
		if action == 0 {
			time.Sleep(300 * time.Millisecond)
			if e.Snapshot()[0].PID != pid {
				t.Fatal("default killed target")
			}
		}
	}
	await(t, func() bool { x := e.Snapshot()[0]; return x.PID != 0 && x.PID != pid })
	if e.Snapshot()[0].Restarts != 1 {
		t.Fatal("missing restart")
	}
}
func TestPressureThreshold(t *testing.T) {
	if diskLevel(1024*1024*1024) != 0 || diskLevel(500*1024*1024) != 1 || diskLevel(0) != 2 {
		t.Fatal("wrong thresholds")
	}

}
