package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"wcdog/internal/diagnostic"
	"wcdog/internal/fleet"
	"wcdog/internal/guard"
	"wcdog/internal/ipc"
)

type permission struct {
	ID, Name, Scope, Pin string
	Writable             bool
}
type config struct {
	fleet.Credentials
	Name   string
	Grants []permission
}
type agent struct {
	config
	stillAuthorized func() bool
	sampler         diagnostic.Sampler
	peers           map[string]ipc.Client
}

func fingerprint(key string, v ...any) string {
	h := hmac.New(sha256.New, []byte(key))
	json.NewEncoder(h).Encode(v)
	return fmt.Sprintf("%x", h.Sum(nil))
}
func grant(scope string, t guard.Target) permission {
	return permission{ID: t.ID, Name: t.Name(), Scope: scope, Pin: fingerprint("local", scope, t.ID, t.Config, t.Kind, t.Endpoint, t.Rule)}
}
func describe(g permission, t guard.Target, secret string) fleet.Target {
	r := fleet.Target{ID: g.ID, Name: g.Name, Scope: g.Scope, Status: "本机助手不可用"}
	if t.ID == "" {
		return r
	}
	if grant(g.Scope, t).Pin != g.Pin {
		r.Status = "配置变更，需重新授权"
		return r
	}
	r.Writable = g.Writable
	r.Available = true
	r.Mode = int(t.Mode)
	r.PID = t.PID
	r.Paused = t.Paused
	r.Restarts = t.Restarts
	r.Status = "已停止"
	switch {
	case strings.Contains(t.Status, "失败") || strings.Contains(t.Status, "无法") || strings.Contains(t.Status, "暂缓"):
		r.Status = "需检查"
	case t.PID != 0:
		r.Status = "运行中"
	case t.Service != "" && !strings.HasPrefix(t.Status, "服务已停止"):
		r.Status = "服务状态待确认"
	}
	switch t.Health {
	case "":
		if t.Kind != "" {
			r.Health = "待检测"
		}
	case "正常", "复检中", "进程稳定":
		r.Health = t.Health
	default:
		r.Health = "检测告警"
	}
	r.Version = fingerprint(secret, g, t.PID, t.Created, t.Paused, t.Restarts, t.Status)
	return r
}
func (a *agent) View() fleet.Snapshot {
	s := a.sampler.Sample()
	m := fleet.Metrics{CPU: s.CPU, Memory: -1, FreeMB: -1}
	if s.Physical > 0 {
		m.Memory = int(100 * (s.Physical - s.Available) / s.Physical)
	}
	for _, free := range s.Free {
		mb := int64(free >> 20)
		if m.FreeMB < 0 || mb < m.FreeMB {
			m.FreeMB = mb
		}
	}
	f := fleet.Snapshot{Metrics: m, Targets: []fleet.Target{}}
	inventory := map[string]map[string]guard.Target{}
	for _, g := range a.Grants {
		if _, ok := inventory[g.Scope]; !ok {
			if c, ok := a.peers[g.Scope]; ok {
				if status, e := c.Status(); e == nil {
					inventory[g.Scope] = map[string]guard.Target{}
					for _, t := range status.Rows {
						inventory[g.Scope][t.ID] = t
					}
				}
			}
		}
		r := describe(g, inventory[g.Scope][g.ID], a.Key)
		if inventory[g.Scope] != nil && !r.Available && inventory[g.Scope][g.ID].ID == "" {
			r.Status = "本机目标已移除"
		}
		f.Targets = append(f.Targets, r)
	}
	return f
}
func (a *agent) Apply(cmd fleet.Command) fleet.Result {
	for _, g := range a.Grants {
		if g.ID != cmd.Target || !g.Writable {
			continue
		}
		c, ok := a.peers[g.Scope]
		if !ok {
			break
		}
		rows, e := c.Status()
		if e != nil {
			break
		}
		for _, t := range rows.Rows {
			if t.ID != g.ID || !cmd.Validate(a.Device, describe(g, t, a.Key), time.Now()) || a.stillAuthorized != nil && !a.stillAuthorized() {
				continue
			}
			switch cmd.Action {
			case "start":
				e = c.Start(t.ID)
			case "pause", "resume":
				e = c.Pause(t.ID, cmd.Action == "pause")
			default:
				return fleet.Result{ID: cmd.ID, State: "已拒绝"}
			}
			if e != nil {
				return fleet.Result{ID: cmd.ID, State: "结果未知", Note: "本机操作未确认，请检查本机日志"}
			}
			return fleet.Result{ID: cmd.ID, State: "已执行"}
		}
	}
	return fleet.Result{ID: cmd.ID, State: "已拒绝", Note: "本机授权或状态已变化"}
}
