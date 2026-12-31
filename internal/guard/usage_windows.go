package guard

import (
	"fmt"
	"golang.org/x/sys/windows"
	"time"
	"unsafe"
)

type usagePoint struct {
	at               time.Time
	created          int64
	private, working uintptr
	handles, threads uint32
}

var getHandles = kernel.NewProc("GetProcessHandleCount")
var getMemory = kernel.NewProc("K32GetProcessMemoryInfo")

func (e *Engine) collectUsage(at time.Time) {
	active := false
	for _, v := range e.entries {
		if v.proc != nil {
			active = true
			break
		}
	}
	if !active {
		return
	}
	counts := map[int]uint32{}
	if snap, x := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0); x == nil {
		defer windows.CloseHandle(snap)
		var row windows.ProcessEntry32
		row.Size = uint32(unsafe.Sizeof(row))
		for err := windows.Process32First(snap, &row); err == nil; err = windows.Process32Next(snap, &row) {
			counts[int(row.ProcessID)] = row.Threads
		}
	}
	for _, v := range e.entries {
		if v.proc != nil && !v.waitingChildren {
			v.sampleUsage(at, counts[v.PID])
		}
	}
}

func (v *entry) sampleUsage(at time.Time, threads uint32) {
	p := v.proc
	if p == nil || v.Created != p.created || v.PID != p.pid {
		return
	}
	if gone, _, err := p.poll(); err != nil || gone {
		return
	}
	var m struct {
		Size, Faults                                                                             uint32
		Peak, Working, PeakPaged, Paged, PeakNonPaged, NonPaged, Pagefile, PeakPagefile, Private uintptr
	}
	m.Size = uint32(unsafe.Sizeof(m))
	u := usagePoint{at: at, created: p.created, threads: threads}
	if ok, _, _ := getMemory.Call(uintptr(p.handle), uintptr(unsafe.Pointer(&m)), uintptr(m.Size)); ok == 0 {
		return
	}
	if ok, _, _ := getHandles.Call(uintptr(p.handle), uintptr(unsafe.Pointer(&u.handles))); ok == 0 {
		return
	}
	u.private, u.working = m.Private, m.Working
	if len(v.usage) > 0 && v.usage[0].created != p.created {
		v.usage = nil
	}
	if len(v.usage) >= 61 {
		v.usage = v.usage[1:]
	}
	v.usage = append(v.usage, u)
}
func (v *entry) usageText() string {
	a := v.usage
	if len(a) == 0 || a[0].created != v.Created {
		return ""
	}
	f, z := a[0], a[len(a)-1]
	s := fmt.Sprintf("进程 %.0f 秒变化    私有内存 %d → %d MiB    工作集 %d → %d MiB    句柄 %d → %d", z.at.Sub(f.at).Seconds(), f.private>>20, z.private>>20, f.working>>20, z.working>>20, f.handles, z.handles)
	if f.threads > 0 && z.threads > 0 {
		s += fmt.Sprintf("    线程 %d → %d", f.threads, z.threads)
	}
	if len(a) >= 13 {
		mem := z.private > f.private+(64<<20)
		handles := z.handles > f.handles+100
		for i := 1; i < len(a); i++ {
			mem = mem && a[i].private >= a[i-1].private
			handles = handles && a[i].handles >= a[i-1].handles
		}
		if mem || handles {
			s += "    资源持续增加，请排查负载变化或泄漏"
		}
	}
	return s
}
