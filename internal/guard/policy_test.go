package guard

import (
	"testing"
	"time"
)

func TestPolicy(t *testing.T) {
	now := time.Now()
	for _, tt := range []struct {
		mode        Mode
		crash, want bool
	}{{Force, false, true}, {Force, true, true}, {Abnormal, false, false}, {Abnormal, true, true}, {Monitor, true, false}} {
		s := State{Mode: tt.mode}
		s.Exited(now, tt.crash)
		if s.Due(now) != tt.want {
			t.Errorf("%+v", tt)
		}
	}
}
func TestPauseDuringBackoff(t *testing.T) {
	n := time.Now()
	s := State{}
	s.Attempt(n)
	s.Exited(n, false)
	s.Paused = true
	if s.Due(n.Add(time.Hour)) {
		t.Fatal("paused retry")
	}
	s.Paused = false
	if !s.Due(n.Add(time.Hour)) {
		t.Fatal("no resume")
	}
}
func TestRetryBudget(t *testing.T) {
	n := time.Now()
	s := State{}
	s.Exited(n, false)
	for _, sec := range []int{0, 10, 40, 100, 1000, 1900} {
		now := n.Add(time.Duration(sec) * time.Second)
		if s.Due(now.Add(-time.Millisecond)) || !s.Due(now) {
			t.Fatalf("expected retry at %d, got %+v", sec, s)
		}
		s.Attempt(now)
		s.Exited(now, false)
	}
	s.Stable()
	s.Exited(n, false)
	if !s.Due(n) {
		t.Fatal("stable process keeps old cooldown")
	}
}
