package guard

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"golang.org/x/sys/windows"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
)

func logEvidence(path string, at time.Time) string {
	if path == "" {
		return "未指定应用日志"
	}
	f, err := os.Open(path)
	if err != nil {
		return "应用日志不可读"
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.ModTime().Before(at.Add(-2*time.Minute)) {
		return "未找到近期更新的应用日志"
	}
	b := make([]byte, min(fi.Size(), 65536))
	n, err := f.ReadAt(b, fi.Size()-int64(len(b)))
	if err != nil && err != io.EOF {
		return "日志读取失败"
	}
	lower := strings.ToLower(string(b[:n]))
	groups := [][]string{{"磁盘空间不足", "no space left", "disk full", "enospc", "磁盘已满"}, {"内存不足", "out of memory", "outofmemory", "enomem"}, {"连接中断", "connection reset", "connection refused", "断开连接"}, {"未处理异常", "unhandled exception", "fatal error", "traceback ("}}
	var hits []string
	for _, g := range groups {
		for _, word := range g {
			if strings.Contains(lower, word) {
				hits = append(hits, g[0])
				break
			}
		}
	}
	if len(hits) == 0 {
		return "应用日志尾部无已知错误关键词"
	}
	return "近期修改的应用日志末尾 64 KiB 含「" + strings.Join(hits, "、") + "」，行时间未核实，仅供排查"
}

type eventXML struct {
	Time struct {
		At string `xml:"SystemTime,attr"`
	} `xml:"System>TimeCreated"`
	ID       int `xml:"System>EventID"`
	Provider struct {
		Name string `xml:"Name,attr"`
	} `xml:"System>Provider"`
	Data []struct {
		Name  string `xml:"Name,attr"`
		Value string `xml:",chardata"`
	} `xml:"EventData>Data"`
}

func matchEvents(b []byte, at time.Time, exe string, pid int) string {
	d := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(b, []byte{239, 187, 191})))
	var hits []string
	for {
		t, err := d.Token()
		if err != nil {
			break
		}
		start, ok := t.(xml.StartElement)
		if !ok || start.Name.Local != "Event" {
			continue
		}
		var ev eventXML
		if d.DecodeElement(&ev, &start) != nil {
			break
		}
		stamp, err := time.Parse(time.RFC3339Nano, ev.Time.At)
		if err != nil || stamp.Before(at.Add(-90*time.Second)) || stamp.After(at.Add(10*time.Second)) {
			continue
		}
		m := map[string]string{}
		for _, p := range ev.Data {
			m[p.Name] = p.Value
		}
		p, _ := strconv.ParseUint(m["ProcessId"], 0, 32)
		if ev.ID == 1000 && ev.Provider.Name == "Application Error" && pid > 0 && int(p) == pid && strings.EqualFold(m["AppPath"], exe) {
			hits = append(hits, fmt.Sprintf("Windows 应用程序错误 1000 与路径和 PID 匹配，异常码 %.16s", m["ExceptionCode"]))
		}
		if ev.ID == 2004 && ev.Provider.Name == "Microsoft-Windows-Resource-Exhaustion-Detector" {
			hits = append(hits, "系统事件 2004 提示资源耗尽，不能单独证明程序退出原因")
		}
		if (ev.ID == 7 || ev.ID == 51 || ev.ID == 153) && strings.EqualFold(ev.Provider.Name, "disk") {
			hits = append(hits, fmt.Sprintf("同期磁盘事件 %d，需核实是否为目标卷", ev.ID))
		}
		if len(hits) >= 4 {
			break
		}
	}
	return strings.Join(hits, "；")
}
func eventEvidence(at time.Time, exe string, pid int) string {
	sys, x := windows.GetSystemDirectory()
	if x != nil {
		return "事件工具不可用"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	var hits []string
	for _, channel := range []string{"Application", "System"} {
		q := "EventID=1000"
		if channel == "System" {
			q = "EventID=2004 or EventID=51 or EventID=7 or EventID=153"
		}
		cmd := exec.CommandContext(ctx, filepath.Join(sys, "wevtutil.exe"), "qe", channel, "/q:*[System[("+q+") and TimeCreated[timediff(@SystemTime) <= 120000]]]", "/c:16", "/rd:true", "/f:xml", "/e:Events", "/uni:true")
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		b, err := cmd.Output()
		if err != nil {
			hits = append(hits, channel+" 事件不可读")
			continue
		}
		if len(b) >= 2 && (b[1] == 0 || b[0] == 255 && b[1] == 254) {
			u := make([]uint16, len(b)/2)
			for i := range u {
				u[i] = binary.LittleEndian.Uint16(b[2*i:])
			}
			b = []byte(string(utf16.Decode(u)))
		}
		if s := matchEvents(b, at, exe, pid); s != "" {
			hits = append(hits, s)
		}
	}
	if len(hits) == 0 {
		return "查询时未发现匹配的 Windows 事件"
	}
	return strings.Join(hits, "；")
}
func (e *Engine) captureAlert(v *entry, now time.Time) {
	body := fmt.Sprintf("%s    %s    %s 连续检查失败，现场记录\r\n%s", now.Format("2006-01-02 15:04:05"), v.Name(), v.Kind, e.rec.latest.String())
	e.incident(v, now, body, 0)
}
func (e *Engine) incident(v *entry, now time.Time, body string, pid int) {
	if u := v.usageText(); u != "" {
		body += "\r\n" + u
	}
	e.rec.until = now.Add(2 * time.Minute)
	if e.reduced() {
		e.remember(now, body)
		return
	}
	var id int64
	if err := e.writeIncident(now, body, &id); err != nil {
		e.remember(now, body)
		e.warning = "现场写入失败，暂存内存"
		return
	}
	if v.ID == "" {
		return
	}
	exe, path := v.Path, v.Rule.LogPath
	if v.WorkerPath != "" {
		exe = v.WorkerPath
	}
	select {
	case e.enrich <- struct{}{}:
	default:
		return
	}
	go func() {
		defer func() { <-e.enrich }()
		note := logEvidence(path, now)
		select {
		case <-e.stop:
			return
		case <-time.After(2 * time.Second):
		}
		note += "\r\n" + eventEvidence(now, exe, pid)
		e.mu.Lock()
		defer e.mu.Unlock()
		if !e.closed && !e.reduced() {
			if _, err := e.db.Exec("UPDATE incidents SET body=? WHERE id=? AND stamp=?", body+"\r\n"+note, id, now.UnixNano()); err != nil {
				e.warning = "事件关联保存失败"
			}
		}
	}()
}
