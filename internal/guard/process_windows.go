package guard

import (
	"errors"
	"fmt"
	"golang.org/x/sys/windows"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var kernel = syscall.NewLazyDLL("kernel32.dll")
var queryImage = kernel.NewProc("QueryFullProcessImageNameW")
var errIdentity = errors.New("进程身份不匹配")
var errGone = errors.New("目标已退出")

type process struct {
	handle  syscall.Handle
	pid     int
	created int64
	job     windows.Handle
	jobName string
}

func (p *process) close() {
	if p != nil {
		if p.job != 0 {
			windows.CloseHandle(p.job)
		}
		syscall.CloseHandle(p.handle)
	}
}
func birth(h syscall.Handle) (int64, error) {
	var c, x, k, u syscall.Filetime
	err := syscall.GetProcessTimes(h, &c, &x, &k, &u)
	return c.Nanoseconds(), err
}
func image(h syscall.Handle) (string, error) {
	var buf [32768]uint16
	size := uint32(len(buf))
	ok, _, err := queryImage.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if ok == 0 {
		return "", err
	}
	return syscall.UTF16ToString(buf[:size]), nil
}

// Keep the verified handle open for the lifetime of the observation. A PID alone can be reused.
func observe(pid int, path string, expected int64) (*process, error) {
	h, err := syscall.OpenProcess(0x100000|0x1000, false, uint32(pid))
	if err != nil {
		if err == syscall.Errno(87) {
			return nil, errGone
		}
		return nil, err
	}
	actual, err := image(h)
	if err != nil {
		syscall.CloseHandle(h)
		return nil, err
	}
	c, err := birth(h)
	if err != nil {
		syscall.CloseHandle(h)
		return nil, err
	}
	if !strings.EqualFold(filepath.Clean(actual), path) || (expected != 0 && expected != c) {
		syscall.CloseHandle(h)
		return nil, errIdentity
	}
	return &process{handle: h, pid: pid, created: c}, nil
}
func (p *process) poll() (bool, uint32, error) {
	r, err := syscall.WaitForSingleObject(p.handle, 0)
	if err != nil {
		return false, 0, err
	}
	if r == syscall.WAIT_TIMEOUT {
		return false, 0, nil
	}
	var code uint32
	err = syscall.GetExitCodeProcess(p.handle, &code)
	return true, code, err
}

// Never attach to an unknown instance just because its basename is the same.
func checkVacant(path string) error { return checkExcept(Config{Path: path}, 0) }
func checkExcept(c Config, ownPID uint32) error {
	path := c.Path
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(snap)
	var ent syscall.ProcessEntry32
	ent.Size = uint32(unsafe.Sizeof(ent))
	base := filepath.Base(path)
	var here uint32
	sessionKnown := windows.ProcessIdToSessionId(uint32(syscall.Getpid()), &here) == nil
	for err = syscall.Process32First(snap, &ent); err == nil; err = syscall.Process32Next(snap, &ent) {
		if ent.ProcessID == ownPID || !strings.EqualFold(syscall.UTF16ToString(ent.ExeFile[:]), base) {
			continue
		}
		var session uint32
		if sessionKnown && windows.ProcessIdToSessionId(ent.ProcessID, &session) == nil && session != here {
			continue
		}
		p, x := observe(int(ent.ProcessID), path, 0)
		if x == errIdentity || x == errGone {
			continue
		}
		if x != nil {
			return fmt.Errorf("无法核实同名进程 %d，暂缓启动：%w", ent.ProcessID, x)
		}
		exited, _, pollErr := p.poll()
		if pollErr != nil || exited {
			p.close()
			if pollErr != nil {
				return pollErr
			}
			continue
		}
		if !owned(p.handle, p.pid) {
			p.close()
			continue
		}
		args, readErr := readArgs(p)
		p.close()
		if readErr != nil {
			return fmt.Errorf("无法确认 PID %d 的启动参数，暂缓启动", ent.ProcessID)
		}
		if sameCommand(c, Config{Path: path, Args: args}) {
			return fmt.Errorf("相同启动配置已运行，PID %d。请通过运行中进程接管", ent.ProcessID)
		}
	}
	if err != syscall.ERROR_NO_MORE_FILES {
		return err
	}
	return nil
}
func launch(c Config) (*process, error) {
	path, err := syscall.UTF16PtrFromString(c.Path)
	if err != nil {
		return nil, err
	}
	dir, err := syscall.UTF16PtrFromString(c.Dir)
	if err != nil {
		return nil, err
	}
	// Pass the executable separately. The arguments never go through a shell.
	line, err := syscall.UTF16PtrFromString(syscall.EscapeArg(c.Path) + " " + c.Args)
	if err != nil {
		return nil, err
	}
	var si syscall.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi syscall.ProcessInformation
	// Verify again while the new child has not yet run application code. Only
	// the child created by this call can be discarded on a conflict.
	if err = syscall.CreateProcess(path, line, nil, nil, false, windows.CREATE_NEW_CONSOLE|windows.CREATE_SUSPENDED, nil, dir, &si, &pi); err != nil {
		return nil, err
	}
	defer syscall.CloseHandle(pi.Thread)
	ctime, err := birth(pi.Process)
	if err == nil {
		err = checkExcept(c, pi.ProcessId)
	}
	p := &process{handle: pi.Process, pid: int(pi.ProcessId), created: ctime}
	if err == nil {
		err = p.track()
	}
	if err == nil {
		_, err = windows.ResumeThread(windows.Handle(pi.Thread))
	}
	if err != nil {
		cleanupErr := syscall.TerminateProcess(pi.Process, 1)
		p.close()
		return nil, errors.Join(err, cleanupErr)
	}
	return p, nil
}
