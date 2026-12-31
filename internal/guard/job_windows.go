package guard

import (
	"crypto/rand"
	"errors"
	"golang.org/x/sys/windows"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// A private, non-killing job follows launches such as `start /b` without
// guessing from image names. Closing WCDog never terminates job members.
func (p *process) track() error {
	p.jobName = `Local\WCDog-` + rand.Text()
	n, _ := windows.UTF16PtrFromString(p.jobName)
	h, err := windows.CreateJobObject(nil, n)
	if err != nil {
		return err
	}
	p.job = h
	return windows.AssignProcessToJobObject(h, windows.Handle(p.handle))
}
func openJob(name string) windows.Handle {
	if name == "" {
		return 0
	}
	n, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0
	}
	h, _, _ := kernel.NewProc("OpenJobObjectW").Call(4, 0, uintptr(unsafe.Pointer(n)))
	return windows.Handle(h)
}
func members(h windows.Handle) ([]uintptr, error) {
	for count := 16; count <= 65536; count *= 2 {
		buf := make([]uintptr, count+1)
		err := windows.QueryInformationJobObject(h, 3, uintptr(unsafe.Pointer(&buf[0])), uint32(len(buf)*8), nil)
		if errors.Is(err, windows.ERROR_MORE_DATA) {
			continue
		}
		if err != nil {
			return nil, err
		}
		n := int(buf[0] >> 32)
		if n <= count {
			return buf[1 : 1+n], nil
		}
	}
	return nil, errors.New("子进程数量超出上限")
}
func (v *entry) ownsWorker(p *process) bool {
	if v.JobName == "" {
		return false
	}
	var h windows.Handle
	if v.proc != nil {
		h = v.proc.job
	}
	if h == 0 {
		h = openJob(v.JobName)
		if h == 0 {
			return true
		}
		defer windows.CloseHandle(h)
	}
	var inside int32
	ok, _, _ := kernel.NewProc("IsProcessInJob").Call(uintptr(p.handle), uintptr(h), uintptr(unsafe.Pointer(&inside)))
	return ok == 0 || inside != 0
}
func (e *Engine) followChild(v *entry) bool {
	v.waitingChildren = false
	if v.JobName == "" {
		return false
	}
	h := windows.Handle(0)
	if v.proc != nil {
		h = v.proc.job
	}
	if h == 0 {
		h = openJob(v.JobName)
		if h == 0 {
			return false
		}
		defer windows.CloseHandle(h)
	}
	ids, err := members(h)
	if err != nil {
		v.waitingChildren = true
		v.Status = "无法核对子进程，暂缓重启"
		return true
	}
	var worker *process
	var workerPath string
	pending := false
	system, _ := windows.GetSystemDirectory()
	for _, id := range ids {
		if int(id) == v.PID {
			continue
		}
		ph, err := syscall.OpenProcess(0x1000|0x100000, false, uint32(id))
		if err != nil {
			if !errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
				pending = true
			}
			continue
		}
		path, x := image(ph)
		if strings.EqualFold(path, filepath.Join(system, "conhost.exe")) {
			syscall.CloseHandle(ph)
			continue
		}
		created, y := birth(ph)
		p := &process{handle: ph, pid: int(id), created: created}
		gone, _, z := p.poll()
		if gone {
			p.close()
			continue
		}
		if x != nil || y != nil || z != nil || !owned(ph, int(id)) {
			pending = true
			p.close()
			continue
		}
		// Re-check membership after opening the handle to rule out a recycled PID.
		var inside int32
		ok, _, _ := kernel.NewProc("IsProcessInJob").Call(uintptr(ph), uintptr(h), uintptr(unsafe.Pointer(&inside)))
		if ok == 0 || inside == 0 {
			if ok == 0 {
				pending = true
			}
			p.close()
			continue
		}
		if worker != nil {
			worker.close()
			p.close()
			v.waitingChildren = true
			v.Status = "多个子进程，暂缓重启"
			return true
		}
		worker, workerPath = p, path
	}
	if pending {
		worker.close()
		v.waitingChildren = true
		v.Status = "存在未核实子进程，暂缓重启"
		return true
	}
	if worker == nil {
		return false
	}
	for _, other := range e.entries {
		if other != v && other.PID == worker.pid && other.Created == worker.created {
			worker.close()
			v.waitingChildren = true
			v.Status = "子进程已被接管，暂缓重启"
			return true
		}
	}
	worker.jobName = v.JobName
	worker.job = openJob(v.JobName)
	v.proc.close()
	v.proc = worker
	v.PID = worker.pid
	v.Created = worker.created
	v.WorkerPath = workerPath
	v.Status = "子进程运行中"
	v.Started = time.Now()
	v.checks = checks{revision: v.revision + 1}
	v.Health = ""
	e.save(v, "启动器已退出，继续跟踪子进程")
	return true
}
