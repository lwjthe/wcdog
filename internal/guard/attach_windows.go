package guard

import (
	"crypto/rand"
	"errors"
	"fmt"
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

type Candidate struct {
	Path    string
	PID     int
	Created int64
}

func (c Candidate) Label() string {
	return fmt.Sprintf("%s     PID %d     %s", filepath.Base(c.Path), c.PID, c.Path)
}
func owned(h syscall.Handle, pid int) bool {
	var session, here uint32
	if pid == os.Getpid() || windows.ProcessIdToSessionId(uint32(pid), &session) != nil || windows.ProcessIdToSessionId(uint32(os.Getpid()), &here) != nil || session != here {
		return false
	}
	var token windows.Token
	if windows.OpenProcessToken(windows.Handle(h), windows.TOKEN_QUERY, &token) != nil {
		return false
	}
	defer token.Close()
	who, err := token.GetTokenUser()
	if err != nil {
		return false
	}
	me, err := windows.GetCurrentProcessToken().GetTokenUser()
	return err == nil && who.User.Sid.Equals(me.User.Sid)
}

// Enumerate names only. Arguments are requested for the selected process, not the whole desktop.
func Processes() ([]Candidate, error) {
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer syscall.CloseHandle(snap)
	var ent syscall.ProcessEntry32
	ent.Size = uint32(unsafe.Sizeof(ent))
	var out []Candidate
	for err = syscall.Process32First(snap, &ent); err == nil; err = syscall.Process32Next(snap, &ent) {
		h, x := syscall.OpenProcess(0x1000, false, ent.ProcessID)
		if x != nil {
			continue
		}
		if owned(h, int(ent.ProcessID)) {
			path, x := image(h)
			created, y := birth(h)
			if x == nil && y == nil && strings.EqualFold(filepath.Ext(path), ".exe") {
				out = append(out, Candidate{path, int(ent.ProcessID), created})
			}
		}
		syscall.CloseHandle(h)
	}
	if err != syscall.ERROR_NO_MORE_FILES {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Label()) < strings.ToLower(out[j].Label()) })
	return out, nil
}
func readArgs(p *process) (string, error) {
	// Query the process's own command line by handle, without opening process memory.
	buf := make([]uint16, 32768+16)
	var size uint32
	if err := windows.NtQueryInformationProcess(windows.Handle(p.handle), windows.ProcessCommandLineInformation, unsafe.Pointer(&buf[0]), uint32(len(buf)*2), &size); err != nil {
		return "", err
	}
	offset := int(unsafe.Sizeof(windows.NTUnicodeString{})) / 2
	length := int(buf[0]) / 2
	if length == 0 || offset+length > len(buf) || uint32(2*(offset+length)) > size {
		return "", errIdentity
	}
	line := strings.TrimSpace(syscall.UTF16ToString(buf[offset : offset+length]))
	if line == "" {
		return "", errIdentity
	}
	// Keep the original escaping of arguments (notably cmd /s /c).
	i := strings.IndexAny(line, " \t")
	if line[0] == '"' {
		end := strings.IndexByte(line[1:], '"')
		if end < 0 {
			return "", errIdentity
		}
		i = end + 2
	}
	if i < 0 {
		return "", nil
	}
	return strings.TrimSpace(line[i:]), nil
}
func Inspect(c Candidate) (Config, error) {
	p, err := observe(c.PID, c.Path, c.Created)
	if err != nil {
		return Config{}, err
	}
	defer p.close()
	if !owned(p.handle, p.pid) {
		return Config{}, os.ErrPermission
	}
	args, err := readArgs(p)
	if err != nil {
		return Config{}, errors.New("无法安全获取启动参数，请改用文件方式")
	}
	if err = validateArgs(args); err != nil {
		return Config{}, err
	}
	return normalized(Config{Path: c.Path, Args: args})
}
func (v Target) CanReattach(c Config) bool {
	return v.Service == "" && v.PID == 0 && v.JobName == "" && sameCommand(v.Config, c)
}
func (e *Engine) Attach(candidate Candidate, c Config) (string, error) {
	live, err := Inspect(candidate)
	if err != nil {
		return "", err
	}
	c, err = normalized(c)
	if err != nil {
		return "", err
	}
	if !sameCommand(live, c) || c.Service != "" {
		return "", errors.New("启动参数或路径不匹配，请重新选择进程")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return "", os.ErrClosed
	}
	p, err := observe(candidate.PID, c.Path, candidate.Created)
	if err != nil {
		return "", err
	}
	if gone, _, err := p.poll(); err != nil || gone {
		p.close()
		return "", errGone
	}
	var idle *entry
	for _, v := range e.entries {
		if (v.PID == p.pid && v.Created == p.created) || v.ownsWorker(p) {
			p.close()
			return "", errors.New("该进程已由现有守护项管理")
		}
		if sameCommand(v.Config, c) {
			if !v.CanReattach(c) {
				p.close()
				return "", errors.New("该实例已被守护")
			}
			idle = v
		}
	}
	if idle != nil {
		next := *idle
		next.proc = p
		next.PID = p.pid
		next.Created = p.created
		next.Started = time.Now()
		next.Health = ""
		next.Status = "运行中"
		next.Recovery.Retry = false
		next.checks = checks{revision: idle.revision + 1}
		if err = e.save(&next, fmt.Sprintf("原配置接管 PID %d，沿用守护设置", p.pid)); err != nil {
			p.close()
			return "", err
		}
		*idle = next
		return idle.ID, nil
	}
	v := &entry{proc: p, Target: Target{ID: rand.Text(), Config: c, PID: p.pid, Created: p.created, Status: "运行中", Started: time.Now(), Recovery: State{Mode: c.Mode}}}
	if err = e.save(v, fmt.Sprintf("已接管 PID %d", p.pid)); err != nil {
		p.close()
		return "", err
	}
	e.entries = append(e.entries, v)
	return v.ID, nil
}
