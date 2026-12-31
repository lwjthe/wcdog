// Upgrade only a pinned WCDogCore build, without changing service settings.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
	"wcdog/internal/ipc"
)

const previous = "46d47590f9625892494895230758e17317ddbbda4b2963ac12e75c26d79ee136"
const startupFixed = "4af3f2c21b44bd58996132c2541731f7096e604d760e3efc19758ed5be9a6e0d"
const webBeforeLogin = "44df3939d718d75ee9dd7c1771af7222a2431eca6fba3130a8ccb1c1f131b203"
const webBeforeSmoothing = "791538e02bd50fffb7a28deda98ca7ce0f33dc7d8a9bb06e95e08777bbca45f0"
const webBeforeTaskIdentity = "2275110f952f15f3b826b170edf41f910a463aa4fd08a4d4d392e8cc5581fda0"

// Set exactly one digest at build time. Never accept a path or hash from
// an unelevated caller or overwrite a backup from the earlier repair.
var fixed, webBuild string

type updatePlan struct {
	source, backup, digest string
	current                bool
}

func selectUpdate(installed, fix, web string) (updatePlan, error) {
	var p updatePlan
	var from string
	switch {
	case fix != "" && web == "":
		from = previous
		p = updatePlan{source: "WCDog-fixed.exe", backup: "WCDog.before-fix.exe", digest: fix}
	case web != "" && fix == "":
		from = startupFixed
		p = updatePlan{source: "WCDog-Web.exe", backup: "WCDog.before-web.exe", digest: web}
		switch installed {
		case webBeforeLogin:
			from = webBeforeLogin
			p.backup = "WCDog.before-login.exe"
		case webBeforeSmoothing:
			from = webBeforeSmoothing
			p.backup = "WCDog.before-smoothing.exe"
		case webBeforeTaskIdentity:
			from = webBeforeTaskIdentity
			p.backup = "WCDog.before-task-identity.exe"
		}
	default:
		return p, errors.New("升级包需要且只能指定一个目标版本")
	}
	if b, err := hex.DecodeString(p.digest); err != nil || len(b) != sha256.Size {
		return p, errors.New("升级包校验值无效")
	}
	p.current = installed == p.digest
	if !p.current && installed != from {
		return p, errors.New("已安装版本与此升级包不匹配，未更改程序")
	}
	return p, nil
}

func hashFile(path string) string {
	f, e := os.Open(path)
	if e != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, e = io.Copy(h, f); e != nil {
		return ""
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}
func move(src, dst string) error {
	a, e := windows.UTF16PtrFromString(src)
	if e != nil {
		return e
	}
	b, e := windows.UTF16PtrFromString(dst)
	if e != nil {
		return e
	}
	// MoveFile never overwrites another file.
	return windows.MoveFile(a, b)
}

func stage(dir, src, want string) (string, error) {
	f, x := os.Open(src)
	if x != nil {
		return "", x
	}
	defer f.Close()
	tmp, x := os.CreateTemp(dir, "WCDog-stage-*.tmp")
	if x != nil {
		return "", x
	}
	path := tmp.Name()
	_, x = io.Copy(tmp, f)
	if x == nil {
		x = tmp.Sync()
	}
	if e := tmp.Close(); x == nil {
		x = e
	}
	if x == nil && (len(want) != 64 || hashFile(path) != want) {
		x = errors.New("修复版文件校验失败")
	}
	if x != nil {
		os.Remove(path)
		return "", x
	}
	return path, nil
}

type core struct {
	s *mgr.Service
	c ipc.Client
}

func (h core) wait(state svc.State) error {
	for range 100 {
		q, x := h.s.Query()
		if x != nil {
			return x
		}
		if q.State == state {
			return nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return errors.New("服务状态切换超时")
}
func (h core) stop() error {
	q, x := h.s.Query()
	if x != nil {
		return x
	}
	if q.State == svc.Stopped {
		return nil
	}
	if q.State != svc.StopPending {
		if _, x = h.s.Control(svc.Stop); x != nil {
			return x
		}
	}
	return h.wait(svc.Stopped)
}
func (h core) start() error {
	if x := h.s.Start(); x != nil && !errors.Is(x, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return x
	}
	return h.wait(svc.Running)
}
func (h core) verify() error {
	var x error
	for range 5 {
		if _, x = h.c.Status(); x == nil {
			return nil
		}
		time.Sleep(400 * time.Millisecond)
	}
	return fmt.Errorf("未通过后台守护列表读取验证 %w", x)
}

type service interface {
	stop() error
	start() error
	verify() error
}

func replace(s service, dst, staged, backup string) error {
	if _, x := os.Lstat(backup); !os.IsNotExist(x) {
		return errors.New("旧版备份已存在，未覆盖")
	}
	if x := s.stop(); x != nil {
		return fmt.Errorf("无法停止 WCDogCore，未替换程序 %w", x)
	}
	if x := move(dst, backup); x != nil {
		return errors.Join(x, s.start())
	}
	if x := move(staged, dst); x != nil {
		if r := move(backup, dst); r != nil {
			return errors.Join(x, r)
		}
		return errors.Join(x, s.start())
	}
	x := s.start()
	if x == nil {
		x = s.verify()
	}
	if x == nil {
		return nil
	}
	if e := s.stop(); e != nil {
		return errors.Join(x, e)
	}
	if e := move(dst, staged); e != nil {
		return errors.Join(x, e, s.start())
	}
	if e := move(backup, dst); e != nil {
		return errors.Join(x, e)
	}
	return errors.Join(x, s.start())
}

func run() error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errors.New("请右键选择“以管理员身份运行”")
	}
	root, x := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if x != nil {
		return x
	}
	dir := filepath.Join(root, "WCDog")
	dst := filepath.Join(dir, "WCDog.exe")
	real, x := filepath.EvalSymlinks(dst)
	if x != nil || !strings.EqualFold(real, dst) {
		return errors.New("安装路径不匹配")
	}
	m, x := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if x != nil {
		return x
	}
	defer windows.CloseServiceHandle(m)
	n, _ := windows.UTF16PtrFromString(ipc.ServiceName)
	sh, x := windows.OpenService(m, n, windows.SERVICE_QUERY_CONFIG|windows.SERVICE_QUERY_STATUS|windows.SERVICE_START|windows.SERVICE_STOP)
	if x != nil {
		return x
	}
	s := &mgr.Service{Name: ipc.ServiceName, Handle: sh}
	defer s.Close()
	cfg, x := s.Config()
	if x != nil {
		return x
	}
	if !strings.EqualFold(cfg.BinaryPathName, syscall.EscapeArg(dst)+" --service") || !strings.EqualFold(cfg.ServiceStartName, "NT SERVICE\\"+ipc.ServiceName) {
		return errors.New("已安装服务的路径或账号不匹配")
	}
	q, x := s.Query()
	if x != nil || q.State != svc.Running {
		return errors.New("服务未在运行，未执行更新")
	}
	c, x := ipc.New("", true)
	if x != nil {
		return x
	}
	h := core{s, c}
	plan, x := selectUpdate(hashFile(dst), fixed, webBuild)
	if x != nil {
		return x
	}
	if plan.current {
		return h.verify()
	}
	self, x := os.Executable()
	if x != nil {
		return x
	}
	tmp, x := stage(dir, filepath.Join(filepath.Dir(self), plan.source), plan.digest)
	if x != nil {
		return x
	}
	defer os.Remove(tmp)
	return replace(h, dst, tmp, filepath.Join(dir, plan.backup))
}
func main() {
	err := run()
	msg := "WCDogCore 已更新，后台守护列表读取成功。"
	if webBuild != "" {
		msg += "请退出旧管理窗口，用普通权限打开同包的 WCDog-Web.exe。在“开机自启”中刷新状态。如守护自启已开启，无需再次点击开关。"
	}
	if err != nil {
		msg = "修复未完成。" + err.Error()
	}
	if len(os.Args) == 1 {
		title, _ := windows.UTF16PtrFromString("WCDog 后台服务升级")
		body, _ := windows.UTF16PtrFromString(msg)
		windows.MessageBox(0, body, title, windows.MB_OK)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
