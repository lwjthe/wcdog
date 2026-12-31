package guard

import (
	"crypto/rand"
	"errors"
	"fmt"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
	"os"
	"sort"
	"strings"
	"time"
)

// Never request configuration changes or stop rights. Access to start a service
// is requested only at the moment the user or the recovery policy requires it.
func Services() ([]string, error) {
	h, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_ENUMERATE_SERVICE)
	if err != nil {
		return nil, err
	}
	m := mgr.Mgr{Handle: h}
	defer m.Disconnect()
	names, err := m.ListServices()
	sort.Strings(names)
	return names, err
}
func openService(name string, access uint32) (*mgr.Service, error) {
	n, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return nil, err
	}
	defer windows.CloseServiceHandle(scm)
	h, err := windows.OpenService(scm, n, access)
	if err != nil {
		return nil, err
	}
	return &mgr.Service{Name: name, Handle: h}, nil
}
func serviceStatus(name string) (svc.Status, error) {
	s, err := openService(name, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return svc.Status{}, err
	}
	defer s.Close()
	return s.Query()
}
func ServiceDescription(name string) (string, error) {
	s, err := serviceStatus(name)
	if err != nil {
		return "", err
	}
	v := entry{}
	v.serviceTransition(s, time.Now(), 0)
	return name + "    " + v.Status, nil
}
func recoveryDelay(name string) time.Duration {
	s, err := openService(name, windows.SERVICE_QUERY_CONFIG)
	if err != nil {
		return 30 * time.Second
	}
	defer s.Close()
	actions, err := s.RecoveryActions()
	if err != nil {
		return 30 * time.Second
	}
	var delay time.Duration
	for _, a := range actions {
		if a.Type == mgr.ServiceRestart {
			delay = max(delay, a.Delay+2*time.Second)
		}
	}
	return delay
}
func (e *Engine) AddService(name string, m Mode) (string, error) {
	if name == "" || m < Force || m > Monitor {
		return "", errors.New("服务或策略无效")
	}
	state, err := serviceStatus(name)
	if err != nil {
		return "", err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return "", os.ErrClosed
	}
	for _, v := range e.entries {
		if strings.EqualFold(name, v.Service) {
			return "", errors.New("该服务已添加")
		}
	}
	v := &entry{Target: Target{ID: rand.Text(), Config: Config{Mode: m, Service: name}, Recovery: State{Mode: m}}}
	v.serviceTransition(state, time.Now(), 0)
	if state.State == svc.Stopped && m == Force {
		v.Recovery.Retry = true
		v.Recovery.Next = time.Now().Add(recoveryDelay(name))
	}
	if err = e.save(v, "已添加 Windows 服务，"+m.String()); err != nil {
		return "", err
	}
	e.entries = append(e.entries, v)
	return v.ID, nil
}
func (v *entry) needsServiceRecovery() bool {
	return v.PID != 0 || v.pendingStart || (v.Mode == Force && !v.Paused && !v.Recovery.Retry)
}
func (v *entry) serviceTransition(s svc.Status, now time.Time, grace time.Duration) {
	switch s.State {
	case svc.Running:
		if v.PID != int(s.ProcessId) || v.Started.IsZero() {
			v.Started = now
			v.Health = ""
			v.checks = checks{revision: v.revision + 1}
		}
		if v.pendingStart && v.pendingRestart {
			v.Restarts++
		}
		v.pendingStart = false
		v.pendingRestart = false
		v.PID = int(s.ProcessId)
		v.Status = "服务运行中"
		v.Recovery.Retry = false
		if now.Sub(v.Started) >= 10*time.Minute {
			v.Recovery.Stable()
		}
	case svc.Stopped:
		if v.needsServiceRecovery() {
			v.pendingStart = false
			v.Recovery.Exited(now, s.Win32ExitCode == 1067 || s.Win32ExitCode == 1066)
			if v.Recovery.Next.Before(now.Add(grace)) {
				v.Recovery.Next = now.Add(grace)
			}
			v.Health = ""
			v.checks = checks{revision: v.revision + 1}
		}
		v.PID = 0
		v.Status = fmt.Sprintf("服务已停止 (%d)", s.Win32ExitCode)
	case svc.Paused:
		v.Status = "服务由系统暂停"
	default:
		v.Status = "服务正在切换状态"
	}
}
func (e *Engine) startService(v *entry, now time.Time, auto bool) error {
	if v.Paused {
		return errors.New("请先恢复守护")
	}
	s, err := openService(v.Service, windows.SERVICE_START|windows.SERVICE_QUERY_STATUS)
	if err == nil {
		defer s.Close()
		var status svc.Status
		status, err = s.Query()
		if err == nil && status.State != svc.Stopped {
			v.serviceTransition(status, now, 0)
			return nil
		}
		if err == nil {
			err = s.Start()
		}
	}
	v.Recovery.Attempt(now)
	if err != nil {
		v.Recovery.Exited(now, true)
		v.Status = "服务启动失败，" + err.Error()
		e.save(v, v.Status)
		return err
	}
	v.pendingStart = true
	v.pendingRestart = auto && !v.Started.IsZero()
	v.Status = "已提交启动请求"
	v.serviceNext = now.Add(time.Second)
	return e.save(v, v.Status)
}
func (e *Engine) serviceStep(v *entry, now time.Time) {
	if now.Before(v.serviceNext) {
		return
	}
	v.serviceNext = now.Add(time.Second)
	s, err := serviceStatus(v.Service)
	if err != nil {
		v.Status = "无法查询服务，" + err.Error()
		return
	}
	old := v.Target
	var grace time.Duration
	stopped := s.State == svc.Stopped && (v.PID != 0 || v.pendingStart)
	if s.State == svc.Stopped && v.needsServiceRecovery() {
		grace = recoveryDelay(v.Service)
	}
	v.serviceTransition(s, now, grace)
	if stopped && !v.Paused {
		e.capture(v, now, s.Win32ExitCode)
	}
	if old.PID != v.PID || old.Status != v.Status || old.Recovery != v.Recovery {
		e.save(v, v.Status)
	}
	if s.State == svc.Running {
		e.scheduleProbe(v, now)
	} else if s.State == svc.Stopped && v.Recovery.Due(now) && !shuttingDown() && e.readyToStart(v, now) {
		_ = e.startService(v, now, true)
	}
}
