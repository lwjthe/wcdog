package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"wcdog/internal/guard"
)

// All controls and selection state belong to the window thread. Slow shortcut
// and policy lookups only return data, never touching HWNDs from a goroutine.
var addTab int
var candidates []guard.Candidate
var services []string
var filtered []int
var chosen guard.Candidate
var serviceName string
var previewAt time.Time
var previewCh chan previewResult

type previewResult struct {
	raw, effective guard.Config
	err, policy    error
}

var shown previewResult

func targetLabel(v guard.Target) string {
	if engine.Combined {
		return runWhere(v) + " · " + shortName(v)
	}
	return shortName(v)
}
func shortName(v guard.Target) string {
	if v.Service != "" {
		return "服务 · " + v.Name()
	}
	for _, other := range targets {
		if v.ID != other.ID && strings.EqualFold(other.Name(), v.Name()) {
			return fmt.Sprintf("%.5s   %s", v.ID, v.Name())
		}
	}
	return v.Name()
}
func details(v guard.Target) string {
	s := runWhere(v) + " · " + v.Description()
	if v.Source != "" && !strings.EqualFold(v.Path, v.Source) {
		s += "\n来源文件　" + v.Source
	}
	if v.Dir != "" {
		s += "\n工作目录　" + v.Dir
	}
	if v.WorkerPath != "" {
		s += "\n子进程　" + v.WorkerPath
	}
	if v.Paused {
		s += "\n已暂停守护"
	}
	return s + fmt.Sprintf("\n实例　%.5s\n状态　%s\n策略　%s", v.ID, v.Status, v.Mode.String())
}
func rowY(n int) int { return 146 + n*min(60, (height-320)/4) }
func initAdd() {
	if engine.Combined {
		routeCombo()
	}
	for i, name := range []string{"文件或脚本", "运行中进程", "Windows 服务"} {
		button(208+i, name, width-462+148*i, 71, 140)
	}
	for n, id := range []int{201, 202, 203, 211} {
		w := width - 156
		if n == 0 || n == 3 {
			w -= 106
		}
		control(id, "EDIT", "", 128, rowY(n), w, 31, 0x800080)
	}
	button(206, "选择文件", width-124, rowY(0)-2, 96)
	button(212, "指定解释器", width-124, rowY(3)-2, 96)
	control(213, "EDIT", "", 28, rowY(4), width-56, height-118-rowY(4), 0x200000|0x804|0x40)
	control(214, "EDIT", "", 128, rowY(0), width-268, 31, 0x800080)
	button(217, "刷新列表", width-124, rowY(0)-2, 96)
	choiceList(215, 28, rowY(1), width-168, rowY(4)-rowY(1)-10)
	button(216, "核对所选", width-124, rowY(1), 96)
	button(218, "仅监控并试运行", 180, height-58, 158)
}
func resetAdd() {
	addTab = 0
	chosen = guard.Candidate{}
	serviceName = ""
	services = nil
	candidates = nil
	filtered = nil
	api("KillTimer", win, 2)
	previewCh = nil
	shown = previewResult{}
	for _, id := range []int{201, 202, 203, 211, 213, 214} {
		setText(controls[id], "")
	}
	send(controls[215], 0x184, 0, 0)
}
func addLayout() {
	if engine.Combined {
		send(controls[219], 0x14e, 0, 0)
		if addTab == 209 {
			api("ShowWindow", controls[219], 0)
		} else {
			api("ShowWindow", controls[219], 5)
		}
	}
	file := addTab == 208
	review := chosen.PID != 0
	for _, id := range []int{201, 202, 203, 206, 211, 212, 214, 215, 216, 217, 218} {
		visible := file
		switch id {
		case 201, 202, 203:
			visible = file || review
		case 214, 215, 216, 217:
			visible = !file && !review
		}
		if visible {
			api("ShowWindow", controls[id], 5)
		} else {
			api("ShowWindow", controls[id], 0)
		}
	}
	for _, id := range []int{201, 202} {
		var ro uintptr
		if review {
			ro = 1
		}
		send(controls[id], 0xcf, ro, 0)
	}
	title := "添加到本机"
	if addTab == 209 {
		title = "接管进程"
	} else if addTab == 210 {
		title = "添加服务"
	}
	setText(controls[205], title)
	for _, id := range []int{205, 208, 209, 210} {
		api("InvalidateRect", controls[id], 0, 1)
	}
	api("InvalidateRect", win, 0, 1)
}
func openTab(tab int) {
	resetAdd()
	addTab = tab
	addLayout()
	var err error
	switch tab {
	case 208:
		setText(controls[213], "选择或拖入一个文件，自动识别运行程序和工作目录。\r\n参数保存在本机，请勿填写密码、令牌等凭据。 ")
		api("SetFocus", controls[201])
		return
	case 209:
		if engine.Machine {
			setText(controls[213], "开机后台模式无法接管桌面进程。请在用户会话中打开 WCDog。")
			return
		}
		candidates, err = guard.Processes()
	case 210:
		services, err = guard.Services()
	}
	if err != nil {
		setText(controls[213], err.Error())
		return
	}
	filterChoices()
	api("SetFocus", controls[214])
}
func filterChoices() {
	query := strings.ToLower(textOf(controls[214]))
	list := controls[215]
	filtered = nil
	serviceName = ""
	send(list, 0xb, 0, 0)
	send(list, 0x184, 0, 0)
	for i := 0; i < len(candidates)+len(services); i++ {
		var item string
		if addTab == 209 {
			item = candidates[i].Label()
		} else {
			item = services[i]
		}
		if !strings.Contains(strings.ToLower(item), query) {
			continue
		}
		s := utf(item)
		idx := int32(send(list, 0x180, 0, ptr(s)))
		runtime.KeepAlive(s)
		if idx >= 0 {
			filtered = append(filtered, i)
		}
	}
	send(list, 0xb, 1, 0)
	api("InvalidateRect", list, 0, 1)
	setText(controls[213], fmt.Sprintf("找到 %d 项。选中后点击“核对所选”，也可双击。", len(filtered)))
}
func inspectChoice() {
	pos := int(int32(send(controls[215], 0x188, 0, 0)))
	if pos < 0 || pos >= len(filtered) {
		setText(controls[213], "请先从列表中选择一项。")
		return
	}
	i := filtered[pos]
	if addTab == 210 {
		serviceName = ""
		status, err := guard.ServiceDescription(services[i])
		if err != nil {
			setText(controls[213], err.Error())
			return
		}
		serviceName = services[i]
		setText(controls[213], routePreview(guard.Config{Service: serviceName})+"\r\n"+status+"\r\n强制守护会尝试启动已停止的服务，需要相应权限。暂停只影响 WCDog。 ")
		return
	}
	c, err := guard.Inspect(candidates[i])
	if err != nil {
		setText(controls[213], err.Error())
		return
	}
	chosen = candidates[i]
	addLayout()
	setText(controls[201], c.Path)
	setText(controls[202], c.Args)
	setText(controls[203], c.Dir)
	setText(controls[213], fmt.Sprintf("接管现有 PID %d，不会重复启动。请核对重启目录和参数。\r\n参数会明文保存在本机，如含凭据请取消。点击“运行中进程”可重新选择。", chosen.PID))
}
func addCommand(id, notification int) {
	if page != 4 || addTab == 0 {
		return
	}
	switch id {
	case 208, 209, 210:
		openTab(id)
	case 206, 212:
		if path := chooseFile(id == 212); path != "" {
			if id == 206 {
				setText(controls[211], "")
				setText(controls[201], path)
			} else {
				setText(controls[211], path)
			}
		}
	case 201, 202, 203, 211:
		if addTab == 208 && notification == 0x300 {
			previewAt = time.Now().Add(220 * time.Millisecond)
			previewCh = nil
			shown = previewResult{}
			setText(controls[213], "正在识别…")
			api("SetTimer", win, 2, 80, 0)
		}
	case 214:
		if notification == 0x300 && addTab != 208 {
			filterChoices()
		}
	case 215:
		if notification == 2 {
			inspectChoice()
		} else if notification == 1 {
			serviceName = ""
			setText(controls[213], "点击“核对所选”查看详情。")
		}
	case 216:
		inspectChoice()
	case 217:
		openTab(addTab)
	}
}
func fileInput() guard.Config {
	path := func(id int) string { return strings.Trim(textOf(controls[id]), " \"") }
	return guard.Config{Path: path(201), Args: textOf(controls[202]), Dir: path(203), Runtime: path(211)}
}
func resolvePreview(raw guard.Config) previewResult {
	c, err := guard.Resolve(raw)
	r := previewResult{raw: raw, effective: c, err: err}
	if err == nil {
		r.policy = c.CheckPolicy()
	}
	return r
}
func checkPreview() {
	if page != 4 || addTab != 208 || time.Now().Before(previewAt) {
		return
	}
	if previewCh == nil {
		ch := make(chan previewResult, 1)
		previewCh = ch
		raw := fileInput()
		go func() { ch <- resolvePreview(raw) }()
		return
	}
	select {
	case r := <-previewCh:
		api("KillTimer", win, 2)
		previewCh = nil
		shown = r
		if r.err != nil {
			setText(controls[213], r.err.Error())
			return
		}
		c := r.effective
		line := routePreview(c) + "\r\n" + c.Description() + "\r\n工作目录　" + c.Dir
		if r.policy != nil {
			line = r.policy.Error() + "\r\n" + line
		}
		if strings.EqualFold(filepath.Ext(c.Source), ".lnk") {
			line += "\r\n实际参数　" + c.Args
		}
		setText(controls[213], line)
	default:
	}
}
func saveAdd(trial bool) (string, error) {
	m := guard.Mode(send(controls[204], 0x147, 0, 0))
	switch addTab {
	case 209:
		if chosen.PID == 0 {
			return "", errors.New("请先核对要接管的进程")
		}
		c := fileInput()
		c.Mode = m
		if _, x := routeConfig(c); x != nil {
			return "", x
		}
		for _, v := range engine.Snapshot() {
			if v.CanReattach(c) {
				state := v.Mode.String()
				if v.Paused {
					state += "（已暂停）"
				}
				if !tell("与已有配置匹配，接管到原守护项？\n将沿用原策略、暂停状态、工作目录和检查设置。\n\n"+v.Name()+"　"+state+"\n"+v.Dir, true) {
					return "", nil
				}
				break
			}
		}
		return engine.Attach(chosen, c)
	case 210:
		if serviceName == "" {
			return "", errors.New("请先核对所选服务")
		}
		dst, x := routeConfig(guard.Config{Service: serviceName})
		if x != nil {
			return "", x
		}
		name := "桌面"
		if dst.Machine {
			name = "后台"
		}
		if (m != guard.Monitor || engine.Combined) && !tell("添加服务到"+name+"守护 "+serviceName+" 并启用"+m.String()+"？\n策略生效后可能启动已停止的服务。", true) {
			return "", nil
		}
		return dst.AddService(serviceName, m)
	case 208:
		raw := fileInput()
		r := shown
		if raw != r.raw || r.effective.Path == "" {
			r = resolvePreview(raw)
		}
		if r.err != nil {
			return "", r.err
		}
		if trial {
			m = guard.Monitor
		}
		if r.policy != nil && (m != guard.Monitor || trial) {
			return "", r.policy
		}
		c := r.effective
		raw.Mode = m
		c.Mode = m
		dst, x := routeConfig(c)
		if x != nil {
			return "", x
		}
		if dst.Machine || trial || strings.EqualFold(filepath.Ext(c.Source), ".lnk") || c.Runtime != "" {
			action := "保存并启动"
			if trial {
				action = "保存为仅监控，实际启动一次，退出后不重启"
			} else if m == guard.Monitor {
				action = "保存为仅监控"
			}
			if dst.Machine {
				action = "使用后台服务账号" + action + "（无交互桌面，请确认程序及目录权限）"
			}
			if !tell(action+"？请确认来源可信。\n\n运行程序　"+c.Path+"\n实际参数　"+c.Args+"\n工作目录　"+c.Dir, true) {
				return "", nil
			}
		}
		id, err := dst.AddReviewed(raw, c)
		if err == nil && trial {
			err = dst.Start(id)
		}
		return id, err
	}
	return "", nil
}
func dropFile(h uintptr) {
	defer api("DragFinish", h)
	if api("DragQueryFileW", h, 0xffffffff, 0, 0) != 1 {
		tell("请一次拖入一个文件，逐项核对启动设置。", false)
		return
	}
	n := api("DragQueryFileW", h, 0, 0, 0)
	if n == 0 || n >= 32768 {
		return
	}
	buf := make([]uint16, n+1)
	if api("DragQueryFileW", h, 0, ptr(&buf[0]), n+1) != n {
		return
	}
	change(4)
	setText(controls[201], syscall.UTF16ToString(buf))
	show()
}
func drawAdd(dc uintptr) {
	label(dc, box(28, 69, 240, 40), "添加守护", 21, ink, false)
	info := "可拖入 EXE、BAT、CMD、PY、JAR、PS1、JS 或 LNK。解释器和目录留空自动识别。"
	hint := "强制或异常守护会在添加后启动。"
	if addTab == 209 {
		info = "只列出当前用户和会话的进程。核对时读取所选进程的启动参数。"
		hint = "接管后按所选策略处理退出。"
	}
	if addTab == 210 {
		info = "按 Windows 服务名搜索。不会修改系统的恢复设置或停止服务。"
		hint = "强制守护会启动已停止的服务。"
	}
	label(dc, box(28, 111, width-56, 29), info, 13, muted, false)
	fields := []string{"搜索"}
	if addTab == 208 || chosen.PID != 0 {
		fields = []string{"文件路径", "启动参数", "工作目录"}
		if addTab == 208 {
			fields = append(fields, "运行程序")
		} else {
			label(dc, box(28, rowY(3), width-56, 30), "工作目录默认使用 EXE 所在目录。如原程序从其他目录启动，请在上方更正。", 14, warn, false)
		}
	}
	for i, s := range fields {
		label(dc, box(28, rowY(i), 92, 31), s, 15, ink, false)
	}
	label(dc, box(28, height-106, 92, 27), "守护策略", 15, ink, false)
	if engine.Combined && addTab != 209 {
		label(dc, box(320, height-106, width-535, 28), "运行环境", 14, ink, false)
	} else {
		label(dc, box(320, height-106, width-348, 28), hint, 14, muted, false)
	}
}
