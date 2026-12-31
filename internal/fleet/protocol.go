package fleet

import "time"

// Only this allowlisted view crosses the network. Never marshal guard.Target.
type Target struct {
	ID, Name, Scope, Version, Health, Status string
	PID, Restarts, Mode                      int
	Paused, Writable, Available              bool
}
type Metrics struct {
	At          int64
	CPU, Memory int
	FreeMB      int64
}
type Snapshot struct {
	Targets []Target
	Metrics Metrics
}
type Result struct{ ID, State, Note string }
type Frame struct {
	Snapshot
	Result Result
}
type Command struct {
	ID, Device, Target, Version, Action, Actor string
	Expires                                    int64
}
type Reply struct {
	Command *Command
	Revoked bool
}
type Pair struct{ Name, Code, Key string }
type Identity struct{ Device string }

func (t Target) Allows(action string) bool {
	if !t.Available || !t.Writable {
		return false
	}
	switch action {
	case "pause":
		return !t.Paused
	case "resume":
		return t.Paused
	case "start":
		return !t.Paused && t.PID == 0 && t.Status == "已停止"
	}
	return false
}

// A new connection never inherits pending commands from the old connection.
func (c Command) Validate(device string, current Target, now time.Time) bool {
	return c.ID != "" && c.Actor == "admin" && c.Device == device && c.Target == current.ID && current.Version != "" && c.Version == current.Version && now.Unix() < c.Expires && c.Expires <= now.Add(45*time.Second).Unix() && current.Allows(c.Action)
}
