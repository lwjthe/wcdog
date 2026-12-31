//go:build windows

package guard

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

type Config struct {
	Path, Args, Dir          string
	Source, Runtime, Service string
	Mode                     Mode
}
type Target struct {
	ID                  string
	JobName, WorkerPath string
	Config              // Mode is copied into State only when evaluating recovery.
	Paused              bool
	PID                 int
	Created             int64
	Restarts            int
	Status              string
	Started             time.Time
	Recovery            State
	Rule                Rule
	Kind, Endpoint      string
	Background          bool      `json:"-"`
	Health              string    `json:"-"`
	Recent              [3]string `json:"-"` // Session activity, scoped to this instance even for duplicate names.
}
type entry struct {
	Target
	checks
	usage           []usagePoint
	proc            *process
	dirty           bool
	waitingChildren bool
	serviceNext     time.Time
	pendingStart    bool
	pendingRestart  bool
}
type Engine struct {
	mu      sync.Mutex
	db      *sql.DB
	lock    syscall.Handle
	entries []*entry
	events  []string
	stop    chan struct{}
	done    chan struct{}
	closed  bool
	warning string
	rec     recorder
	store   pressureStore
	enrich  chan struct{}
}

func (e *Engine) Close() {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	e.closed = true
	close(e.stop)
	e.mu.Unlock()
	<-e.done
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, v := range e.entries {
		v.proc.close()
	}
	if e.store.pending {
		e.backup()
	}
	e.db.Close()
	syscall.CloseHandle(e.lock)
}
func (e *Engine) run() {
	defer close(e.done)
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	sampling := time.NewTicker(5 * time.Second)
	defer sampling.Stop()
	for {
		select {
		case <-sampling.C:
			s := e.rec.sampler.Sample()
			e.mu.Lock()
			e.recordSample(s)
			e.mu.Unlock()
		case <-e.stop:
			return
		case now := <-ticker.C:
			e.mu.Lock()
			if !e.closed {
				for _, v := range e.entries {
					e.step(v, now)
				}
			}
			e.mu.Unlock()
		}
	}
}
func (e *Engine) Snapshot() []Target {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]Target, 0, len(e.entries))
	for _, v := range e.entries {
		row := v.Target
		// Keep the last verified identity internally for recovery on reopen.
		if v.waitingChildren {
			row.PID = 0
			row.Created = 0
			row.WorkerPath = ""
			row.Health = ""
		}
		out = append(out, row)
	}
	return out
}
func (e *Engine) Events() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.events...)
}
func (e *Engine) Warning() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, v := range e.entries {
		if v.dirty {
			return "未保存的守护状态，重开后可能失效。请检查磁盘和权限。  " + v.Name()
		}
	}
	if m := e.diskWarning(); m != "" {
		return m
	}
	return e.warning
}
func (e *Engine) find(id string) *entry {
	for _, v := range e.entries {
		if v.ID == id {
			return v
		}
	}
	return nil
}
func normalized(c Config) (Config, error) {
	if c.Mode < Force || c.Mode > Monitor || !filepath.IsAbs(c.Path) || !strings.EqualFold(filepath.Ext(c.Path), ".exe") || strings.ContainsRune(c.Args, 0) {
		return c, errors.New("请选择完整的 EXE 路径并检查参数和策略")
	}
	path, err := filepath.EvalSymlinks(c.Path)
	if err != nil {
		return c, err
	}
	c.Path = filepath.Clean(path)
	info, err := os.Stat(c.Path)
	if err != nil || !info.Mode().IsRegular() {
		return c, errors.New("目标文件不存在")
	}
	self, _ := os.Executable()
	own, err := os.Stat(self)
	if err != nil || os.SameFile(own, info) {
		return c, errors.New("不能守护看门狗自身")
	}
	if c.Dir == "" {
		c.Dir = filepath.Dir(c.Path)
	}
	dir, err := os.Stat(c.Dir)
	if err != nil || !dir.IsDir() || !filepath.IsAbs(c.Dir) {
		return c, errors.New("工作目录无效")
	}
	return c, nil
}
func (e *Engine) Add(c Config) (string, error) {
	return e.addFile(c, nil)
}

// AddReviewed refuses to run a shortcut or interpreter that changed after preview.
func (e *Engine) AddReviewed(raw, preview Config) (string, error) {
	return e.addFile(raw, &preview)
}
func (e *Engine) addFile(c Config, preview *Config) (string, error) {
	c, err := Resolve(c)
	if err != nil {
		return "", err
	}
	if preview != nil && c != *preview {
		return "", errors.New("实际启动配置已变化，请重新核对")
	}
	if c.Mode != Monitor {
		if err = c.CheckPolicy(); err != nil {
			return "", err
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return "", os.ErrClosed
	}
	for _, v := range e.entries {
		if sameCommand(v.Config, c) {
			return "", errors.New("该程序已在守护列表中")
		}
	}
	if err = checkExcept(c, 0); err != nil {
		return "", err
	}
	v := &entry{Target: Target{ID: rand.Text(), Config: c, Status: "等待启动"}}
	v.Recovery.Mode = c.Mode
	if c.Mode != Monitor {
		v.Recovery.Retry = true
	} else {
		v.Status = "等待手动启动"
	}
	if err = e.save(v, "已添加，"+c.Mode.String()); err != nil {
		return "", err
	}
	e.entries = append(e.entries, v)
	return v.ID, nil
}
func (e *Engine) Pause(id string, paused bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	v := e.find(id)
	if v == nil || e.closed {
		return os.ErrNotExist
	}
	old := v.Target
	v.Paused = paused
	v.Recovery.Paused = paused
	v.invalidate()
	action := "已暂停守护"
	if !paused {
		action = "已恢复守护"
		if v.PID == 0 && v.Mode == Force {
			v.Recovery.Retry = true
		}
	}
	if err := e.save(v, action); err != nil {
		if !paused {
			v.Target = old
		}
		return err
	}
	return nil
}
func (e *Engine) Remove(id string) error { return e.remove(id, nil) }
func (e *Engine) remove(id string, expected *Target) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i, v := range e.entries {
		if v.ID == id && !e.closed {
			if expected != nil && !sameTransfer(v.Target, *expected) {
				return errors.New("原配置已变化，保留原记录")
			}
			if _, err := e.db.Exec("DELETE FROM targets WHERE id=?", id); err != nil {
				return err
			}
			v.proc.close()
			e.entries = append(e.entries[:i], e.entries[i+1:]...)
			e.log(v, "已移除守护，未结束进程")
			e.backup()
			return nil
		}
	}
	return os.ErrNotExist
}
func (e *Engine) Start(id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	v := e.find(id)
	if v == nil || e.closed {
		return os.ErrNotExist
	}
	if v.PID != 0 {
		return errors.New("已有进程，不能重复启动")
	}
	if v.Service != "" {
		return e.startService(v, time.Now(), false)
	}
	return e.start(v, time.Now(), false)
}
func (e *Engine) start(v *entry, now time.Time, auto bool) error {
	if v.Paused {
		return errors.New("请先恢复守护，再启动程序")
	}
	if err := v.CheckPolicy(); err != nil {
		v.Status = err.Error()
		v.Recovery.Retry = false
		e.save(v, v.Status)
		return err
	}
	if err := checkExcept(v.Config, 0); err != nil {
		v.Status = err.Error()
		if auto {
			v.Recovery.Next = now.Add(10 * time.Second)
		}
		return err
	}
	retry := auto && !v.Started.IsZero()
	if retry {
		v.Recovery.Attempt(now)
	}
	v.Recovery.Retry = false
	p, err := launch(v.Config)
	if err != nil {
		if !retry {
			v.Recovery.Attempt(now)
		}
		v.Status = "启动失败，" + err.Error()
		v.Recovery.Exited(now, true)
		e.save(v, v.Status)
		return err
	}
	v.proc = p
	v.usage = nil
	v.JobName = p.jobName
	v.WorkerPath = ""
	v.Health = ""
	v.checks = checks{revision: v.revision + 1}
	v.PID = p.pid
	v.Created = p.created
	v.Started = now
	v.Status = "运行中"
	msg := "已创建进程，待核验"
	if retry {
		msg = "自动重启已创建进程，待核验"
		v.Restarts++
	}
	return e.save(v, fmt.Sprintf("%s，PID %d", msg, p.pid))
}
func (e *Engine) step(v *entry, now time.Time) {
	if v.dirty && now.Second()%5 == 0 {
		e.save(v, "")
	}
	if v.Service != "" {
		e.serviceStep(v, now)
		return
	}
	if v.proc == nil && v.PID != 0 {
		path := v.Path
		if v.WorkerPath != "" {
			path = v.WorkerPath
		}
		p, err := observe(v.PID, path, v.Created)
		switch {
		case err == nil:
			if !owned(p.handle, p.pid) {
				p.close()
				v.Status = "目标用户或会话不匹配，暂缓接管"
				return
			}
			v.proc = p
			p.job = openJob(v.JobName)
			p.jobName = v.JobName
			v.Status = "运行中"
			if v.WorkerPath != "" {
				v.Status = "子进程运行中"
			}
		case err == errIdentity || err == errGone:
			if e.followChild(v) {
				return
			}
			v.WorkerPath = ""
			v.JobName = ""
			v.PID = 0
			v.Created = 0
			v.Status = "上次实例已退出"
			v.Recovery.Exited(now, false)
			e.save(v, v.Status+"，原因未知")
		default:
			v.Status = "无法验证目标，暂缓启动"
			return
		}
	}
	if v.proc != nil {
		ended, code, err := v.proc.poll()
		if err != nil {
			v.Status = "无法读取进程状态"
			return
		}
		if !ended {
			e.scheduleProbe(v, now)
			if v.Kind == "" && now.Sub(v.Started) >= 5*time.Second && v.Health == "" {
				v.Health = "进程稳定"
				e.log(v, "进程稳定运行 5 秒，未配置业务验证")
			}
			if now.Sub(v.Started) >= 10*time.Minute && v.Recovery.Attempts > 0 && (v.Kind == "" || v.Health == "正常") {
				v.Recovery.Stable()
				e.save(v, "")
			}
			return
		}
		if e.followChild(v) {
			return
		}
		v.JobName = ""
		v.proc.close()
		v.proc = nil
		planned := v.requested && v.sentClose || v.closing
		oldPID := v.PID
		// Only explicit exception codes count as evidence. Other nonzero exits remain unknown.
		crash := code == 0xc0000005 || code == 0xc0000409 || code == 0xc000001d || code == 0xc0000094
		v.Status = fmt.Sprintf("已退出 0x%08X", code)
		v.Recovery.Exited(now, crash || planned)
		if !v.Paused {
			e.capturePID(v, now, code, oldPID)
		}
		v.invalidate()
		v.PID = 0
		v.Created = 0
		v.usage = nil
		v.WorkerPath = ""
		msg := v.Status
		if v.Paused {
			msg = "维护期间" + msg
		} else if planned {
			msg += "，健康检查触发的恢复"
		} else if crash {
			msg += "，异常代码"
		} else if code != 0 {
			msg += "，原因未知"
		}
		e.save(v, msg)
	}
	if v.Recovery.Due(now) && !shuttingDown() && e.readyToStart(v, now) {
		e.start(v, now, true)
	}
}
