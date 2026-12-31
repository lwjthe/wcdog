package guard

import "time"

type Mode int

const (
	Force Mode = iota
	Abnormal
	Monitor
)

func (m Mode) String() string {
	switch m {
	case Force:
		return "强制守护"
	case Abnormal:
		return "异常守护"
	}
	return "仅监控"
}

// State is persisted so that relaunching the manager cannot bypass a cooldown.
type State struct {
	Mode     Mode
	Paused   bool
	Retry    bool
	Attempts int
	Next     time.Time
}

func (s State) Due(now time.Time) bool {
	return !s.Paused && s.Retry && s.Mode != Monitor && !now.Before(s.Next)
}
func (s *State) Exited(now time.Time, abnormal bool) {
	s.Retry = !s.Paused && (s.Mode == Force || s.Mode == Abnormal && abnormal)
	delays := [...]time.Duration{0, 10, 30, 60, 900}
	s.Next = now.Add(time.Second * delays[min(s.Attempts, 4)])
}
func (s *State) Attempt(now time.Time) {
	s.Attempts = min(s.Attempts+1, 4)
	s.Retry = false
	s.Next = now
}
func (s *State) Stable() { s.Attempts = 0; s.Next = time.Time{}; s.Retry = false }
