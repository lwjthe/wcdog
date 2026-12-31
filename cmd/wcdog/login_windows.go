package main

import (
	"crypto/rand"
	"errors"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
	"os"
	"path/filepath"
	"strings"
	"time"
	"wcdog/internal/ipc"
)

var background ipc.Client

func mySID() (string, error) {
	u, x := windows.GetCurrentProcessToken().GetTokenUser()
	if x != nil {
		return "", x
	}
	return u.User.Sid.String(), nil
}
func elevateManagement(enable bool) error {
	sid, x := mySID()
	if x != nil {
		return x
	}
	exe, x := os.Executable()
	if x != nil {
		return x
	}
	op := "--combined"
	if enable {
		op = "--enable-startup"
	} else {
		dst, err := installLocation()
		if err != nil {
			return err
		}
		real, err := filepath.EvalSymlinks(dst)
		if err != nil || !strings.EqualFold(real, dst) || !identicalProgram(exe, dst) {
			return errors.New("桌面端与安装版本不一致或无法验证。请核对安装路径，使用配套的 WCDog-Upgrade.exe 升级后重新打开新版客户端。")
		}
		exe = dst
	}
	args := op + " " + sid
	var ready windows.Handle
	if win != 0 {
		key := rand.Text()
		ready, x = windows.CreateEvent(nil, 1, 0, utf("Local\\WCDog-Ready-"+key))
		if x != nil {
			return x
		}
		args += " " + key
	}
	x = windows.ShellExecute(windows.Handle(win), utf("runas"), utf(exe), utf(args), utf(filepath.Dir(exe)), windows.SW_SHOWNORMAL)
	if ready != 0 {
		if x != nil {
			windows.CloseHandle(ready)
		} else {
			// Keep the old window if the user cancels setup or the new client fails.
			go func(hwnd uintptr) {
				defer windows.CloseHandle(ready)
				if r, err := windows.WaitForSingleObject(ready, 180000); err == nil && r == windows.WAIT_OBJECT_0 {
					user.NewProc("PostMessageW").Call(hwnd, 0x8002, 0, 0)
				}
			}(win)
		}
	}
	return x
}
func openVisible(machine bool) (bool, error) {
	if !machine && isInstalled() {
		// A side-by-side portable build can use the current session pipe.
		// Only launch the installed admin window when it is the same build.
		dst, dstErr := installLocation()
		exe, exeErr := os.Executable()
		if dstErr == nil && exeErr == nil && !identicalProgram(exe, dst) {
			return true, nil
		}
		if x := elevateManagement(false); x == nil {
			return false, nil
		} else {
			tell("本次只显示桌面守护。"+x.Error(), false)
		}
	}
	return true, nil
}

func notifyReady() {
	if !engine.Combined || len(os.Args) != 4 || len(os.Args[3]) != 26 {
		return
	}
	h, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, utf("Local\\WCDog-Ready-"+os.Args[3]))
	if err == nil {
		windows.SetEvent(h)
		windows.CloseHandle(h)
	}
}
func openCombined(enable bool) (bool, error) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return false, os.ErrPermission
	}
	sid, x := mySID()
	if x != nil || (len(os.Args) != 3 && len(os.Args) != 4) || os.Args[2] != sid {
		return false, errors.New("请用当前登录账户确认管理员权限，不能代用其他账户")
	}
	local, x := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if x != nil {
		return false, x
	}
	engine, x = ipc.New(filepath.Join(local, "WCDog", "watch.db"), false)
	if x != nil {
		return false, x
	}
	engine.Combined = true
	if _, x = engine.Status(); x != nil {
		return false, errors.New("无法连接当前账号的普通权限助手，请先退出旧版守护并重新打开新版")
	}
	data, x := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if x != nil {
		return false, x
	}
	dir := filepath.Join(data, "WCDogCore")
	background, x = ipc.New(filepath.Join(dir, "watch.db"), true)
	if x != nil {
		return false, x
	}
	if enable {
		if !tell("确认开启开机自动启动？\n\n复制本程序到 Program Files，配置 WCDogCore 后台服务和当前账号的普通权限登录任务。登录时静默运行，不保存密码。\n已有程序保留原运行环境。", true) {
			return false, nil
		}
		exe, err := deployProgram()
		if err != nil {
			return false, err
		}
		if !isInstalled() {
			m, err := mgr.Connect()
			if err != nil {
				return false, err
			}
			defer m.Disconnect()
			cfg := serviceConfig()
			cfg.StartType = mgr.StartManual
			if err = createCore(m, dir, exe, cfg); err != nil {
				return false, err
			}
		}
		if x = setStartup(true); x != nil {
			tell(x.Error(), false)
		}
	} else {
		exe, err := installLocation()
		if err != nil {
			return false, err
		}
		s, err := coreServiceHandle(windows.SERVICE_QUERY_CONFIG | windows.SERVICE_QUERY_STATUS | windows.SERVICE_START)
		if err != nil {
			return false, err
		}
		defer s.Close()
		if _, err = coreInfo(s, exe); err != nil {
			return false, err
		}
		if err = ensureRunning(s); err != nil {
			tell(err.Error(), false)
		}
		if err = readStartup(); err != nil {
			startupMismatch = true
			tell(err.Error(), false)
		} else if startupEnabled {
			if _, x = loginTask("resume"); x != nil {
				tell(x.Error(), false)
			}
		}
	}
	return true, nil
}

// An interactive, limited task follows this session's agent handle. A clean
// stop is final for the login. A connection timeout alone never authorizes a kill.
func supervise(c ipc.Client) error {
	for {
		a, x := c.Status()
		if x != nil {
			if x = startAgent(); x != nil {
				return x
			}
			for range 50 {
				time.Sleep(200 * time.Millisecond)
				if a, x = c.Status(); x == nil {
					break
				}
			}
			if x != nil {
				return x
			}
		}
		h, x := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, a.ServerPID)
		if x != nil {
			return x
		}
		if check, err := c.Status(); err != nil || check.ServerPID != a.ServerPID {
			windows.CloseHandle(h)
			return errors.New("无法核实助手")
		}
		start := time.Now()
		_, x = windows.WaitForSingleObject(h, windows.INFINITE)
		var code uint32
		if x == nil {
			x = windows.GetExitCodeProcess(h, &code)
		}
		windows.CloseHandle(h)
		if x != nil {
			return x
		}
		if code == 0 {
			return nil
		}
		if time.Since(start) < 10*time.Second {
			time.Sleep(25 * time.Second)
		}
		time.Sleep(5 * time.Second)
	}
}
