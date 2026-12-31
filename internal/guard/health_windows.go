package guard

import (
	"context"
	"errors"
	"fmt"
	"golang.org/x/sys/windows"
	"net"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"wcdog/internal/probe"
)

// Action 0 only observes, 1 requests a normal close, 2 also permits
// terminating this exact process after a failed graceful close.
type Rule struct {
	Action     int
	LogPath    string
	Dependency string
}

func (r Rule) validate(kind, endpoint string, mode Mode, service bool) error {
	if r.LogPath != "" && (!filepath.IsAbs(r.LogPath) || strings.HasPrefix(r.LogPath, "\\\\")) {
		return errors.New("请选择已有的本地应用日志文件")
	}
	if r.Dependency != "" {
		host, port, err := net.SplitHostPort(r.Dependency)
		num, x := strconv.Atoi(port)
		if err != nil || host == "" || x != nil || num <= 0 || num > 65535 {
			return errors.New("上游检查需填写主机和端口")
		}
	}
	if r.Action == 0 {
		return nil
	}
	if r.Action < 0 || r.Action > 2 || mode == Monitor || kind == "" || service {
		return errors.New("请为普通程序选择健康检查和恢复策略。系统服务只按 SCM 状态恢复")
	}
	var h string
	switch kind {
	case "TCP":
		h, _, _ = net.SplitHostPort(endpoint)
	case "HTTP":
		u, _ := url.Parse(endpoint)
		h = u.Hostname()
	}
	if h != "" && !net.ParseIP(h).IsLoopback() && !strings.EqualFold(h, "localhost") {
		return errors.New("自动重启需检查本机回环地址，远端断线请设为上游依赖")
	}
	return nil
}
func (v *entry) invalidate() {
	v.checks = checks{revision: v.revision + 1}
	v.Health = ""
}

var metrics = windows.NewLazySystemDLL("user32.dll").NewProc("GetSystemMetrics")

func shuttingDown() bool { r, _, _ := metrics.Call(0x2000); return r != 0 }
func (e *Engine) recoverHealth(v *entry, now time.Time) {
	if shuttingDown() {
		return
	}
	if v.Rule.Action < 1 || v.Rule.Action > 2 || v.Mode == Monitor || v.Paused || v.Service != "" || v.proc == nil || v.waitingChildren || v.WorkerPath != "" || v.PID != v.proc.pid || v.Created != v.proc.created || v.closing {
		return
	}
	if v.Recovery.Attempts >= 4 && now.Before(v.Recovery.Next.Add(15*time.Minute)) {
		v.Health = "恢复冷却中"
		return
	}
	if gone, _, x := v.proc.poll(); gone || x != nil || !owned(v.proc.handle, v.PID) {
		return
	}
	if v.JobName != "" && !singleProcess(v.proc) {
		v.Health = "多进程或身份不明，仅告警"
		return
	}
	if !v.requested {
		v.requested = true
		v.deadline = now.Add(10 * time.Second)
		sent := probe.CloseWindow(v.PID)
		v.sentClose = sent
		e.log(v, fmt.Sprintf("%s 连续失败，已记录现场。已请求窗口关闭=%t", v.Kind, sent))
		v.Health = "等待正常关闭"
		return
	}
	if now.Before(v.deadline) {
		v.Health = "等待正常关闭"
		return
	}
	if v.Rule.Action != 2 {
		v.Health = "正常关闭未完成，仅告警"
		return
	}
	// Hold both handles through the final check. Never terminate by image name.
	h, err := syscall.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(v.PID))
	if err == nil {
		defer syscall.CloseHandle(h)
		born, x := birth(h)
		path, y := image(h)
		if x != nil || y != nil || born != v.Created || !strings.EqualFold(path, v.Path) || !owned(h, v.PID) {
			v.Health = "身份核实失败"
			return
		}
		err = syscall.TerminateProcess(h, 1)
	}
	if err != nil {
		v.Health = "自动关闭失败"
		v.deadline = now.Add(time.Minute)
		e.log(v, v.Health+" "+err.Error())
		return
	}
	v.closing = true
	v.Health = "等待退出"
	e.log(v, "正常关闭超时，按该程序授权结束实例")
}
func singleProcess(p *process) bool {
	if p.job == 0 {
		return false
	}
	ids, err := members(p.job)
	if err != nil {
		return false
	}
	sys, _ := windows.GetSystemDirectory()
	for _, pid := range ids {
		if int(pid) == p.pid {
			continue
		}
		h, err := syscall.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
		if err != nil {
			return false
		}
		path, err := image(h)
		syscall.CloseHandle(h)
		if err != nil || !strings.EqualFold(path, filepath.Join(sys, "conhost.exe")) {
			return false
		}
	}
	return true
}
func reachable(address string) bool {
	if address == "" {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return false
	}
	c.Close()
	return true
}
func (e *Engine) readyToStart(v *entry, now time.Time) bool {
	if v.Rule.Dependency == "" {
		return true
	}
	if now.Before(v.readyUntil) {
		return true
	}
	if v.testing || now.Before(v.nextCheck) {
		return false
	}
	address, rev := v.Rule.Dependency, v.revision
	v.testing = true
	go func() {
		ok := reachable(address)
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.closed || e.find(v.ID) != v || rev != v.revision {
			return
		}
		v.testing = false
		if ok {
			v.readyUntil = time.Now().Add(4 * time.Second)
		} else {
			v.Status = "等待上游恢复"
			v.nextCheck = time.Now().Add(5 * time.Second)
		}
	}()
	return false
}
