package main

import (
	"errors"
	"fmt"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"os"
	"os/exec"
	"path/filepath"
	"time"
	"wcdog/internal/guard"
	"wcdog/internal/ipc"
)

type coreService struct{ c ipc.Client }

func (h coreService) Execute(_ []string, r <-chan svc.ChangeRequest, out chan<- svc.Status) (bool, uint32) {
	out <- svc.Status{State: svc.StartPending, WaitHint: 20000}
	s, err := ipc.Listen(h.c)
	if err != nil {
		return true, 1
	}
	defer s.Close()
	finished := make(chan error, 1)
	go func() { finished <- s.Serve() }()
	state := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	out <- state
	for {
		select {
		case err := <-finished:
			if err != nil {
				return true, 2
			}
			return false, 0
		case ch := <-r:
			switch ch.Cmd {
			case svc.Stop, svc.Shutdown:
				out <- svc.Status{State: svc.StopPending, WaitHint: 15000}
				return false, 0
			case svc.Interrogate:
				out <- state
			}
		}
	}
}
func startAgent() error {
	exe, x := os.Executable()
	if x != nil {
		return x
	}
	cmd := exec.Command(exe, "--agent")
	cmd.Dir = filepath.Dir(exe)
	if x = cmd.Start(); x != nil {
		return x
	}
	return cmd.Process.Release()
}

// UI thread only. Observe the authenticated peer, never infer a crash from
// a slow response. Intentional shutdown exits with status zero.
var agentWatch struct {
	pid    uint32
	handle windows.Handle
	next   time.Time
}

func watchAgent(pid uint32) {
	if engine.Machine || engine.Combined {
		return
	}
	w := &agentWatch
	if pid != 0 {
		if w.pid == pid && w.handle != 0 {
			return
		}
		if w.handle != 0 {
			windows.CloseHandle(w.handle)
		}
		w.pid = pid
		w.handle, _ = windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
		return
	}
	if w.handle == 0 || time.Now().Before(w.next) {
		return
	}
	result, err := windows.WaitForSingleObject(w.handle, 0)
	if err != nil || result != windows.WAIT_OBJECT_0 {
		return
	}
	var code uint32
	err = windows.GetExitCodeProcess(w.handle, &code)
	windows.CloseHandle(w.handle)
	w.handle = 0
	if err == nil && code != 0 {
		w.next = time.Now().Add(30 * time.Second)
		_ = startAgent()
	}
}
func scope() string {
	if engine.Combined {
		return "桌面与后台"
	}
	if engine.Machine {
		return "开机后台服务"
	}
	return "当前用户会话"
}
func connect() (bool, error) {
	arg := ""
	if len(os.Args) > 1 {
		arg = os.Args[1]
	}
	if arg == "--lock-on-login" {
		return false, lockAtLogin()
	}
	if arg == "--enable-startup" || arg == "--combined" {
		return openCombined(arg == "--enable-startup")
	}
	machine := arg == "--service" || arg == "--machine" || arg == "--restore-machine" || arg == "--install-service" || arg == "--remove-service"
	if !machine && windows.GetCurrentProcessToken().IsElevated() {
		return false, errors.New("请使用普通权限运行桌面守护，后台管理请使用 --machine")
	}
	if (arg == "--machine" || arg == "--restore-machine") && !windows.GetCurrentProcessToken().IsElevated() {
		return false, errors.New("后台管理需要管理员权限")
	}
	dir := filepath.Join(os.Getenv("LOCALAPPDATA"), "WCDog")
	if machine {
		root, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
		if err != nil {
			return false, err
		}
		dir = filepath.Join(root, "WCDogCore")
	} else if err := os.MkdirAll(dir, 0700); err != nil {
		return false, err
	}
	db := filepath.Join(dir, "watch.db")
	c, err := ipc.New(db, machine)
	if err != nil {
		return false, err
	}
	engine = c
	switch arg {
	case "--install-service", "--remove-service":
		remove := arg == "--remove-service"
		msg := "将注册开机自动启动的 WCDogCore 服务，并启用失败后重启。后台使用独立数据目录，现有桌面目标保持不变。确认安装？"
		if remove {
			msg = "停止并移除 WCDogCore 服务及当前账号的登录、锁屏任务？已启动的目标及数据会保留。"
		}
		if !tell(msg, true) {
			return false, nil
		}
		if x := installService(dir, remove); x != nil {
			tell(x.Error(), false)
			return false, x
		}
		if remove {
			tell("服务已移除，历史和配置仍保留。", false)
		} else {
			tell("后台服务已启动。使用 --machine 打开后台管理。", false)
		}
		return false, nil
	case "--service":
		if is, x := svc.IsWindowsService(); x != nil || !is {
			return false, errors.New("只允许由 Windows 服务管理器启动")
		}
		return false, svc.Run(ipc.ServiceName, coreService{c})
	case "--restore", "--restore-machine":
		return false, guard.Restore(db)
	case "--login":
		return false, supervise(c)
	case "--stop-agent":
		return false, c.Shutdown()
	case "--agent":
		s, x := ipc.Listen(c)
		if x != nil {
			if _, e := c.Status(); e == nil {
				return false, nil
			}
			return false, x
		}
		defer s.Close()
		worker := startWeb(webPath(), map[string]ipc.Client{"桌面": c}, false, "")
		defer worker.close()
		s.WebStatus = worker.status
		return false, s.Serve()
	case "--machine", "":
	default:
		return false, fmt.Errorf("不支持的启动选项 %s", arg)
	}
	if _, err = c.Status(); err == nil {
		return openVisible(machine)
	}
	if machine {
		return false, fmt.Errorf("无法连接后台服务，请确认 WCDogCore 正在运行并以管理员打开后台管理。%w", err)
	}
	if x := startAgent(); x != nil {
		return false, x
	}
	for i := 0; i < 60; i++ {
		time.Sleep(100 * time.Millisecond)
		if _, err = c.Status(); err == nil {
			return openVisible(machine)
		}
	}
	return false, fmt.Errorf("无法连接桌面守护助手。请确认旧版本已经完全退出，并检查数据目录或备份。%w", err)
}
