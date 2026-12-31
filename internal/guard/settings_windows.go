package guard

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"wcdog/internal/probe"
)

type checks struct {
	alerted                       bool
	nextCheck                     time.Time
	testing                       bool
	check                         probe.Probe
	revision                      uint64
	requested, sentClose, closing bool
	deadline, readyUntil          time.Time
}

func (e *Engine) Configure(id string, m Mode, kind, endpoint string) error {
	return e.ConfigureRule(id, m, kind, endpoint, Rule{})
}
func (e *Engine) ConfigureRule(id string, m Mode, kind, endpoint string, rule Rule) error {
	if m < Force || m > Monitor {
		return errors.New("请选择守护策略")
	}
	endpoint = strings.TrimSpace(endpoint)
	if kind == "" || kind == "窗口" {
		endpoint = ""
	}
	if err := validateEndpoint(kind, endpoint); err != nil {
		return err
	}
	if rule.LogPath != "" && (!filepath.IsAbs(rule.LogPath) || strings.HasPrefix(rule.LogPath, `\\`) || !regular(rule.LogPath)) {
		return errors.New("请选择已有的本地应用日志文件")
	}
	return e.setRule(id, m, kind, endpoint, rule)
}
func validateEndpoint(kind, endpoint string) error {
	switch kind {
	case "", "窗口":
		if endpoint != "" {
			return errors.New("该探针不需要地址")
		}
	case "HTTP":
		u, err := url.Parse(endpoint)
		if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return errors.New("请输入完整 HTTP 或 HTTPS 地址，不要携带账号密码")
		}
	case "TCP":
		h, port, err := net.SplitHostPort(endpoint)
		num, x := strconv.Atoi(port)
		if h == "" || err != nil || x != nil || num < 1 || num > 65535 {
			return errors.New("请输入主机和端口，例如 127.0.0.1:8080")
		}
	case "文件":
		if !filepath.IsAbs(endpoint) || strings.HasPrefix(endpoint, `\\`) {
			return errors.New("请输入本地心跳文件的完整路径")
		}
	default:
		return errors.New("检测方式不受支持")
	}
	return nil
}
func (e *Engine) setRule(id string, m Mode, kind, endpoint string, rule Rule) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	v := e.find(id)
	if v == nil || e.closed {
		return os.ErrNotExist
	}
	if err := rule.validate(kind, endpoint, m, v.Service != ""); err != nil {
		return err
	}
	old := v.Target
	v.Rule = rule
	v.Mode = m
	v.Recovery.Mode = m
	v.Kind = kind
	v.Endpoint = endpoint
	v.Health = ""
	if old.Mode != m {
		v.Recovery.Retry = m == Force && v.PID == 0
	}
	if err := e.save(v, "已保存策略，"+m.String()); err != nil {
		v.Target = old
		return err
	}
	v.checks = checks{revision: v.revision + 1}
	return nil
}

// I/O runs outside the scheduler. A late result cannot affect a replaced instance or rule.
func (e *Engine) scheduleProbe(v *entry, now time.Time) {
	if v.Kind == "" || v.testing || v.PID == 0 || now.Sub(v.Started) < 30*time.Second || now.Before(v.nextCheck) {
		return
	}
	if v.check.Kind == "" {
		v.check = probe.Probe{PID: v.PID, Kind: v.Kind, Endpoint: v.Endpoint, MaxAge: time.Minute}
	}
	v.testing = true
	v.nextCheck = now.Add(5 * time.Second)
	check, rev, dep := v.check, v.revision, v.Rule.Dependency
	go func() {
		result := check.Check(context.Background())
		blocked := !result.OK && !reachable(dep)
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.closed || e.find(v.ID) != v || rev != v.revision {
			return
		}
		v.testing = false
		if blocked {
			v.alerted = false
			v.Health = "上游不可达，暂缓恢复"
			v.check = probe.Probe{}
			v.requested = false
			return
		}
		v.check = check
		e.applyResult(v, result)
	}()
}
func (e *Engine) applyResult(v *entry, r probe.Result) {
	bad := v.Kind + " 检测异常"
	if !r.Alert {
		v.alerted = false
	}
	switch {
	case r.Unavailable:
		v.requested = false
		v.Health = v.Kind + " 检测不可用"
	case r.OK:
		v.requested = false
		if v.Health == "" {
			e.log(v, v.Kind+" 首次健康验证通过")
		} else if v.Health != "正常" {
			e.log(v, v.Kind+" 检测恢复")
		}
		v.Health = "正常"
	case r.Alert:
		if !v.alerted {
			v.alerted = true
			e.log(v, bad+"，连续三次未通过")
			if !v.Paused {
				e.captureAlert(v, time.Now())
			}
		}
		v.Health = bad
		e.recoverHealth(v, time.Now())
	default:
		v.Health = "复检中"
	}
}
