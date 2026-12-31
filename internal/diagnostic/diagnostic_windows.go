package diagnostic

import (
	"fmt"
	"golang.org/x/sys/windows"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const GB = 1 << 30

type Sample struct {
	At                                       time.Time
	CPU                                      int
	Physical, Available, Commit, CommitLimit uint64
	Free                                     map[string]uint64
}
type Ring struct {
	data        [360]Sample
	next, count int
}

func (r *Ring) Push(s Sample) {
	r.data[r.next] = s
	r.next = (r.next + 1) % len(r.data)
	r.count = min(r.count+1, len(r.data))
}
func (r *Ring) Before() []Sample {
	out := make([]Sample, r.count)
	for i := range out {
		out[i] = r.data[(len(r.data)+r.next-r.count+i)%len(r.data)]
	}
	return out
}

type Sampler struct{ total, idle uint64 }

var kernel = windows.NewLazySystemDLL("kernel32.dll")
var times = kernel.NewProc("GetSystemTimes")
var perf = windows.NewLazySystemDLL("psapi.dll").NewProc("GetPerformanceInfo")
var drive = kernel.NewProc("GetDriveTypeW")

type performance struct {
	Size                                                                               uint32
	Commit, Limit, Peak, Physical, Available, Cache, Kernel, Paged, NonPaged, PageSize uintptr
	Handles, Processes, Threads                                                        uint32
}

func (s *Sampler) Sample() Sample {
	out := Sample{At: time.Now(), CPU: -1, Free: map[string]uint64{}}
	var idle, k, u uint64
	if ok, _, _ := times.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&k)), uintptr(unsafe.Pointer(&u))); ok != 0 {
		total := k + u
		if s.total > 0 && total > s.total && idle >= s.idle {
			out.CPU = max(0, 100-int(100*(idle-s.idle)/(total-s.total)))
		}
		s.idle = idle
		s.total = total
	}
	var p performance
	p.Size = uint32(unsafe.Sizeof(p))
	if ok, _, _ := perf.Call(uintptr(unsafe.Pointer(&p)), uintptr(p.Size)); ok != 0 {
		out.Physical = uint64(p.Physical * p.PageSize)
		out.Available = uint64(p.Available * p.PageSize)
		out.Commit = uint64(p.Commit * p.PageSize)
		out.CommitLimit = uint64(p.Limit * p.PageSize)
	}
	mask, _ := windows.GetLogicalDrives()
	for i := 0; i < 26; i++ {
		if mask&(1<<i) == 0 {
			continue
		}
		vol := string(rune('A'+i)) + ":"
		root, _ := syscall.UTF16PtrFromString(vol + `\`)
		if kind, _, _ := drive.Call(uintptr(unsafe.Pointer(root))); kind != 3 {
			continue
		}
		var free uint64
		if windows.GetDiskFreeSpaceEx(root, &free, nil, nil) == nil {
			out.Free[vol] = free
		}
	}
	return out
}
func (s Sample) String() string {
	if s.At.IsZero() {
		return "等待采样"
	}
	cpu, mem := "—", "—"
	if s.CPU >= 0 {
		cpu = fmt.Sprintf("%d%%", s.CPU)
	}
	if s.Physical > 0 {
		mem = fmt.Sprintf("%.0f%%", 100*(1-float64(s.Available)/float64(s.Physical)))
	}
	parts := []string{}
	for k, v := range s.Free {
		parts = append(parts, fmt.Sprintf("%s %.2f GB", k, float64(v)/GB))
	}
	sort.Strings(parts)
	return fmt.Sprintf("%s    CPU %s    内存 %s    剩余空间  %s", s.At.Format("15:04:05"), cpu, mem, strings.Join(parts, "   "))
}
func Diagnose(s Sample, path string, code uint32) string {
	result := map[uint32]string{0: "退出码为 0，无法区分手动关闭和自行退出", 0xc0000005: "访问冲突，建议检查应用崩溃日志", 0xc0000409: "快速失败，建议检查崩溃转储", 0xc000001d: "非法指令", 0xc0000094: "整数除零"}[code]
	if result == "" {
		result = "原因未知"
	}
	vol := strings.ToUpper(filepath.VolumeName(path))
	if free, ok := s.Free[vol]; ok && free < GB {
		result += fmt.Sprintf("。工作目录所在卷 %s 空间紧张，剩余 %d MB，请核对实际写入位置", vol, free>>20)
	}
	if s.CommitLimit != 0 && s.Commit*100 >= s.CommitLimit*95 {
		result += "。系统提交内存已达上限的 95% 或以上，请检查内存压力"
	}
	return result
}
