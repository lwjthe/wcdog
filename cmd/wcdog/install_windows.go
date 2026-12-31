package main

import (
	"errors"
	"fmt"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
	"wcdog/internal/ipc"
)

func installLocation() (string, error) {
	root, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "WCDog", "WCDog.exe"), nil
}
func serviceConfig() mgr.Config {
	return mgr.Config{
		DisplayName: "WCDog 本机后台守护",
		Description: "监测管理员在后台模式中配置的目标。可通过 Windows 服务管理器停止。",
		StartType:   mgr.StartAutomatic, ErrorControl: mgr.ErrorNormal,
		ServiceStartName: `NT SERVICE\` + ipc.ServiceName,
		SidType:          windows.SERVICE_SID_TYPE_UNRESTRICTED,
	}
}

// A new protected directory is required. Never adopt a pre-existing
// user-writable ProgramData directory as trusted service configuration.
func createStore(dir string) error {
	sid, _, _, err := windows.LookupSID("", serviceConfig().ServiceStartName)
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;" + sid.String() + ")")
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	n, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	if err = windows.CreateDirectory(n, &sa); err != nil {
		return fmt.Errorf("无法新建受保护的目录 %s。若曾安装请先归档旧目录。%w", dir, err)
	}
	return nil
}
func installService(dir string, remove bool) error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errors.New("请以管理员身份执行此操作")
	}
	exe, err := installLocation()
	if err != nil {
		return err
	}
	actual, err := os.Executable()
	if err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(actual)
	if err != nil || !strings.EqualFold(exe, resolved) {
		return fmt.Errorf("请先将程序复制到受保护的位置 %s，再从该位置运行", exe)
	}
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	if remove {
		s, err := m.OpenService(ipc.ServiceName)
		if err != nil {
			return err
		}
		defer s.Close()
		cfg, err := s.Config()
		if err != nil {
			return err
		}
		if !strings.EqualFold(cfg.BinaryPathName, syscall.EscapeArg(exe)+" --service") || !strings.EqualFold(cfg.ServiceStartName, serviceConfig().ServiceStartName) {
			return errors.New("服务配置不匹配，未进行操作")
		}
		if err = removeLockAtUninstall(); err != nil {
			return err
		}
		if _, err = loginTask("remove"); err != nil {
			return err
		}
		state, err := s.Query()
		if err != nil {
			return err
		}
		if state.State != svc.Stopped {
			if _, err = s.Control(svc.Stop); err != nil {
				return err
			}
		}
		return s.Delete()
	}
	return createCore(m, dir, exe, serviceConfig())
}
func createCore(m *mgr.Mgr, dir, exe string, cfg mgr.Config) error {
	s, err := m.CreateService(ipc.ServiceName, exe, cfg, "--service")
	if err != nil {
		return err
	}
	defer s.Close()
	installed := false
	defer func() {
		if !installed {
			s.Delete()
		}
	}()
	if err = createStore(dir); err != nil {
		return err
	}
	if err = s.SetRecoveryActions([]mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 2 * time.Minute},
	}, 86400); err != nil {
		return err
	}
	if err = s.SetRecoveryActionsOnNonCrashFailures(true); err != nil {
		return err
	}
	if err = s.Start(); err != nil {
		return err
	}
	installed = true
	for i := 0; i < 50; i++ {
		state, x := s.Query()
		if x != nil {
			return x
		}
		if state.State == svc.Running {
			return nil
		}
		if state.State == svc.Stopped {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errors.New("已注册服务，未确认运行。请在服务管理器检查 WCDogCore")
}
