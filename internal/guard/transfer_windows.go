package guard

import (
	"crypto/rand"
	"errors"
	"os"
	"time"
)

func (v Target) Transferable() bool {
	return v.Paused && v.Recovery.Paused && v.JobName == "" && v.WorkerPath == "" && (v.PID == 0 || v.Service != "") && v.Created == 0
}
func sameTransfer(a, b Target) bool {
	return a.Transferable() && b.Transferable() && a.ID == b.ID && a.Config == b.Config && a.Rule == b.Rule && a.Kind == b.Kind && a.Endpoint == b.Endpoint && a.Restarts == b.Restarts && a.Recovery.Attempts == b.Recovery.Attempts && a.Recovery.Next.Equal(b.Recovery.Next)
}
func (e *Engine) RemoveTransferred(v Target) error { return e.remove(v.ID, &v) }
func (e *Engine) ImportPaused(t Target) (string, error) {
	if !t.Transferable() || t.ID == "" || t.Mode < Force || t.Mode > Monitor || t.validRule() != nil || t.Recovery.Mode != t.Mode || t.Recovery.Attempts < 0 || t.Recovery.Attempts > 4 {
		return "", errors.New("须先暂停守护并确认目标已停止")
	}
	if t.Service != "" {
		if t.Path != "" || t.Dir != "" {
			return "", errors.New("服务配置无效")
		}
		state, err := serviceStatus(t.Service)
		if err != nil {
			return "", err
		}
		// SCM owns the process. Re-read its identity rather than copying the old PID.
		t.PID = int(state.ProcessId)
	} else {
		checked, err := normalized(t.Config)
		if err != nil {
			return "", err
		}
		if checked != t.Config {
			return "", errors.New("实际路径已改变，请重新添加")
		}
		if err = checkExcept(t.Config, 0); err != nil {
			return "", err
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return "", os.ErrClosed
	}
	for _, v := range e.entries {
		if sameCommand(v.Config, t.Config) {
			return "", errors.New("目标已在此环境中")
		}
	}
	t.ID = rand.Text()
	t.Status = "已切换环境，等待手动恢复"
	t.Health = ""
	t.Started = time.Time{}
	t.Recovery.Retry = false
	v := &entry{Target: t}
	if err := e.save(v, t.Status); err != nil {
		return "", err
	}
	e.entries = append(e.entries, v)
	return t.ID, nil
}
