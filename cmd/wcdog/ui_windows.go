package main

import (
	"golang.org/x/sys/windows"
	"os"
	"reflect"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
	"wcdog/internal/guard"
)

var width, height int
var controls = map[int]uintptr{}
var fonts = map[int]uintptr{}
var panelBrush uintptr
var page int
var targets []guard.Target
var lastLog []string
var lastWarning string

const (
	ink   = 0x172520
	muted = 0x586c65
	teal  = 0x087868
	mint  = 0xe1f3ed
	white = 0xffffff
	fog   = 0xf5f8f7
	line  = 0xe0e9e5
	warn  = 0xa75112
	red   = 0xb5332f
)

func rgb(c int) uintptr { return uintptr((c&255)<<16 | c&0xff00 | c>>16) }
func box(x, y, w, h int) rect {
	return rect{int32(px(x)), int32(px(y)), int32(px(x + w)), int32(px(y + h))}
}
func fill(dc uintptr, r rect, c int) {
	b := api("CreateSolidBrush", rgb(c))
	api("FillRect", dc, ptr(&r), b)
	api("DeleteObject", b)
}
func label(dc uintptr, r rect, s string, size, color int, center bool) {
	if s == "" || drawLabel(dc, r, s, size, color, center) {
		return
	}
	v := utf(s)
	opt := uintptr(0x8824)
	if center {
		opt |= 1
	}
	old := api("SelectObject", dc, fonts[size])
	api("SetBkMode", dc, 1)
	api("SetTextColor", dc, rgb(color))
	api("DrawTextW", dc, ptr(v), ^uintptr(0), ptr(&r), opt)
	api("SelectObject", dc, old)
	runtime.KeepAlive(v)
}
func control(id int, kind, name string, x, y, w, h int, style uintptr) uintptr {
	p := placement{x, y, w, h, kind, kind == "EDIT" && style&4 != 0}
	layout[id] = p
	r := p.client(id)
	if kind == "EDIT" {
		style &^= 0x800000 // WS_BORDER is replaced by the frame in drawFields.
	}
	k, t := utf(kind), utf(name)
	hwnd := api("CreateWindowExW", 0, ptr(k), ptr(t), style|0x40010000, uintptr(r.left), uintptr(r.top), uintptr(r.right-r.left), uintptr(r.bottom-r.top), win, uintptr(id), instance, 0)
	runtime.KeepAlive(k)
	runtime.KeepAlive(t)
	controls[id] = hwnd
	send(hwnd, 0x30, fonts[15], 1)
	if kind == "COMBOBOX" && graphicsToken != 0 {
		if ok, _, _ := setSubclass.Call(hwnd, comboCallback, 1, 0); ok != 0 {
			sizeCombo(hwnd)
		}
	}
	return hwnd
}
func button(id int, name string, x, y, w int) { control(id, "BUTTON", name, x, y, w, 36, 0xb) }
func resetFonts() {
	old := fonts
	fonts = map[int]uintptr{}
	deleteLabelFonts()
	for _, size := range []int{12, 13, 14, 15, 16, 17, 21, 25} {
		family := utf("Microsoft YaHei UI")
		weight := uintptr(400)
		if size >= 16 {
			weight = 700
		}
		fonts[size] = api("CreateFontW", uintptr(-px(size)), 0, 0, 0, weight, 0, 0, 0, 1, 0, 0, 5, 0, ptr(family))
		runtime.KeepAlive(family)
	}
	createLabelFonts()
	for _, hwnd := range controls {
		send(hwnd, 0x30, fonts[15], 0)
	}
	for _, font := range old {
		api("DeleteObject", font)
	}
}
func initUI() {
	panelBrush = api("CreateSolidBrush", rgb(fog))
	resetFonts()
	initWorkspace()
	initAdd()
	combo := control(204, "COMBOBOX", "", 128, height-106, 164, 150, 0x200003)
	for _, m := range []guard.Mode{guard.Force, guard.Abnormal, guard.Monitor} {
		s := utf(m.String())
		send(combo, 0x143, 0, ptr(s))
		runtime.KeepAlive(s)
	}
	button(205, "添加到本机", 28, height-58, 140)
	button(207, "取消", width-124, height-58, 96)
	button(302, "导出诊断", width-148, 76, 120)
	control(301, "EDIT", "", 30, 156, width-60, height-219, 0x200000|0x100000|0x804|0xc0)
	for i, labels := range [][]string{{"强制守护", "异常守护", "仅监控"}, {"只检查进程", "HTTP 接口", "TCP 端口", "文件更新时间", "窗口响应"}} {
		h := control(401+i, "COMBOBOX", "", 176, settingY(i), width-204, 155, 0x200003)
		for _, t := range labels {
			s := utf(t)
			send(h, 0x143, 0, ptr(s))
			runtime.KeepAlive(s)
		}
	}
	control(403, "EDIT", "", 176, settingY(2), width-204, 30, 0x800080)
	actions := control(406, "COMBOBOX", "", 176, settingY(3), width-204, 154, 0x200003)
	for _, name := range []string{"仅告警（默认）", "请求正常关闭并重启", "正常关闭失败后允许强制结束"} {
		p := utf(name)
		send(actions, 0x143, 0, ptr(p))
		runtime.KeepAlive(p)
	}
	control(407, "EDIT", "", 176, settingY(4), width-204, 30, 0x800080)
	control(408, "EDIT", "", 176, settingY(5), width-204, 30, 0x800080)
	if engine.Combined {
		button(409, "切换运行环境", width-180, height-58, 151)
	}
	button(404, "保存设置", 28, height-58, 128)
	button(405, "取消", 169, height-58, 100)
	if engine.Combined && len(os.Args) == 4 {
		change(8)
	} else {
		change(1)
	}
}
func freeUI() {
	cancelStartupTool()
	closeLocalWeb()
	api("DeleteObject", panelBrush)
	deleteLabelFonts()
	for _, font := range fonts {
		api("DeleteObject", font)
	}
}
func change(p int) {
	if page == 9 && p != 9 {
		setText(controls[502], "")
	}
	if page == 4 {
		resetAdd()
	}
	page = p
	for id, h := range controls {
		visible := (id < 100 && ((id != 4 && id != 7) || hasFooter(p))) || p == 1 && id >= 100 && id < 200 || p == 4 && id >= 200 && id < 300 || (p == 2 || p == 5 || p == 6) && id == 301 || p == 6 && id == 302 || p == 7 && id >= 401 && id < 500 || p == 9 && id >= 501 && id <= 510 || p == 8 && id >= 601 && id <= 608
		var show uintptr
		if visible {
			show = 5
		}
		api("ShowWindow", h, show)
		api("InvalidateRect", h, 0, 1)
	}
	if p == 2 || p == 5 || p == 6 {
		y := 156
		if p == 5 {
			y = min(316, height-146)
		}
		p := layout[301]
		p.y, p.h = y, height-y-64
		layout[301] = p
		place(301)
	}
	if p == 4 {
		send(controls[204], 0x14e, 0, 0)
		openTab(208)
	}
	refresh(true)
	if p == 9 {
		openWeb()
	}
	if p == 8 {
		openStartup()
	}
}
func selected() int {
	return targetIndex(int(int32(send(controls[110], 0x188, 0, 0))))
}
func selection() {
	i := selected()
	ok := i >= 0 && i < len(targets)
	for _, id := range []int{102, 103, 104, 106, 107} {
		if controls[id] == 0 {
			continue
		}
		yes := uintptr(0)
		if ok && (id != 102 || (targets[i].PID == 0 && !targets[i].Paused)) {
			yes = 1
		}
		api("EnableWindow", controls[id], yes)
	}
	s := "暂停守护"
	if ok && targets[i].Paused {
		s = "恢复守护"
	}
	if controls[103] == 0 {
		return
	}
	setText(controls[103], s)
	api("InvalidateRect", controls[103], 0, 1)
	if page == 1 {
		api("InvalidateRect", win, 0, 0)
	}
}

var lastSample time.Time

func refresh(force bool) {
	state, x := combinedStatus()
	updateWeb(state, x == nil)
	if x != nil {
		lastWarning = "守护连接已中断，请重新打开管理窗口并核实后台状态"
		if len(targets) > 0 {
			targets = nil
			visibleTargets = nil
			send(controls[110], 0x184, 0, 0)
			selection()
		}
		if page == 2 || page == 5 || page == 6 {
			setText(controls[301], lastWarning)
			lastSample = time.Time{}
			history = nil
		}
		api("InvalidateRect", win, 0, 1)
		return
	}
	if page == 5 || page == 6 {
		sample := state.Stamp
		if force || !lastSample.Equal(sample) {
			lastSample = sample
			ctrl := controls[301]
			top := send(ctrl, 0xce, 0, 0)
			if page == 5 {
				body, samples := engine.ResourceView()
				if engine.Combined {
					other, bg := background.ResourceView()
					if len(samples) == 0 {
						samples = bg
					}
					body = "后台服务\r\n" + other + "\r\n\r\n桌面助手\r\n" + body
				}
				history = samples
				setText(ctrl, body)
				api("InvalidateRect", win, 0, 0)
			} else {
				setText(ctrl, diagnosticText())
			}
			if !force {
				send(ctrl, 0xb6, 0, top)
			}
		}
	}
	rows := state.Rows
	var logs []string
	if page == 2 {
		logs = combinedEvents()
	}
	warning := state.Warning
	if !force && reflect.DeepEqual(rows, targets) && reflect.DeepEqual(logs, lastLog) && warning == lastWarning {
		return
	}
	old := selectedTarget()
	targets = rows
	lastLog = logs
	lastWarning = warning
	if page == 1 {
		rebuildList(old)
	}
	if page == 2 {
		log := strings.Join(logs, "\r\n\r\n")
		if log == "" {
			log = "尚无守护记录"
		}
		setText(controls[301], log)
	}
	api("InvalidateRect", win, 0, 0)
}

var editing guard.Target
var kinds = []string{"", "HTTP", "TCP", "文件", "窗口"}

func command(id, notification int) {
	var err error
	switch id {
	case 9:
		if !engine.Machine && page != 9 {
			change(9)
		}
		return
	case 505, 506, 507, 508, 509, 510:
		if notification == 0 {
			webCommand(id)
		}
		return
	case 8:
		if !engine.Machine && page != 8 {
			change(8)
		}
		return
	case 601, 602, 603, 604, 605, 606, 607, 608:
		if page == 8 && !engine.Machine && notification == 0 {
			startupCommand(id)
		}
		return
	case 409:
		if page == 7 {
			err = moveTarget(editing)
		}
	case 302:
		if page == 6 {
			path, x := engine.ExportReport()
			if engine.Combined && x == nil {
				other, y := background.ExportReport()
				if y != nil {
					tell("桌面报告已保存到 "+path+"，后台报告导出失败。"+y.Error(), false)
					return
				}
				path += "\n" + other
			}
			if x != nil {
				tell(x.Error(), false)
			} else {
				tell("诊断已保存至本机，含目标名称和系统指标，请核对后再分享。\n"+path, false)
			}
		}
		return
	case 1, 2, 3, 5, 6:
		change(id)
		return
	case 7:
		if !engine.Machine && tell("停止当前用户的桌面守护并关闭管理窗口？桌面目标继续运行，本次会话不再自动拉起。后台服务不受影响。", true) {
			if x := engine.Shutdown(); x != nil {
				tell(x.Error(), false)
			} else {
				api("DestroyWindow", win)
			}
		}
		return
	case 4:
		if webUI.pending != nil {
			tell("正在绑定，请等待连接结果。", false)
			return
		}
		if webUI.local != nil && webUI.status != "未绑定" {
			if tell("当前 Web 连接由管理窗口维护。退出会断开此连接，保留本机守护。若要保持连接，请用右上角关闭按钮隐藏到托盘。\n确认退出？", true) {
				api("DestroyWindow", win)
			}
			return
		}
		if tell("管理窗口退出后，守护仍会继续。需要维护时请先暂停目标。\n退出管理窗口？", true) {
			api("DestroyWindow", win)
		}
		return
	case 101:
		change(4)
		return
	case 105:
		change(2)
		return
	case 111, 112:
		if page == 1 && (id == 111 && notification == 0x300 || id == 112 && notification == 1) {
			rebuildList(selectedTarget())
		}
		return
	case 110, 107:
		if page != 1 {
			return
		}
		selection()
		if notification == 2 || id == 107 {
			if i := selected(); i >= 0 && i < len(targets) {
				v := targets[i]
				tell(details(v), false)
			}
		}
		return
	case 102, 103, 104:
		i := selected()
		if i < 0 || i >= len(targets) {
			return
		}
		v := targets[i]
		switch id {
		case 102:
			err = controller(v).Start(v.ID)
		case 103:
			err = controller(v).Pause(v.ID, !v.Paused)
		case 104:
			if tell("移除 "+targetLabel(v)+" 的守护配置？\n正在运行的程序不会被关闭。", true) {
				err = controller(v).Remove(v.ID)
			}
		}
	case 219:
		if notification == 1 && page == 4 && engine.Combined {
			if addTab == 208 {
				addCommand(201, 0x300)
			} else if addTab == 210 && serviceName != "" {
				inspectChoice()
			}
		}
		return
	case 201, 202, 203, 206, 208, 209, 210, 211, 212, 214, 215, 216, 217:
		addCommand(id, notification)
		return
	case 106:
		i := selected()
		if i < 0 || i >= len(targets) {
			return
		}
		editing = targets[i]
		change(7)
		send(controls[401], 0x14e, uintptr(editing.Mode), 0)
		for j, k := range kinds {
			if k == editing.Kind {
				send(controls[402], 0x14e, uintptr(j), 0)
			}
		}
		setText(controls[403], editing.Endpoint)
		send(controls[406], 0x14e, uintptr(editing.Rule.Action), 0)
		setText(controls[407], editing.Rule.Dependency)
		setText(controls[408], editing.Rule.LogPath)
		return
	case 404:
		j := send(controls[402], 0x147, 0, 0)
		if j >= uintptr(len(kinds)) {
			return
		}
		rule := guard.Rule{Action: int(int32(send(controls[406], 0x147, 0, 0))), Dependency: strings.TrimSpace(textOf(controls[407])), LogPath: strings.Trim(textOf(controls[408]), " \"")}
		if rule.Action != 0 && !tell("仅在检查能准确反映本程序健康时开启。连续三次失败会请求关闭程序。选择强制结束时，10 秒后复检仍失败可能丢失未保存数据。确认授权 "+editing.Name()+"？", true) {
			return
		}
		err = controller(editing).ConfigureRule(editing.ID, guard.Mode(send(controls[401], 0x147, 0, 0)), kinds[j], textOf(controls[403]), rule)
		if err == nil {
			change(1)
			return
		}
	case 207, 405:
		change(1)
		return
	case 205, 218:
		if page != 4 {
			return
		}
		var added string
		added, err = saveAdd(id == 218)
		if added != "" {
			if err != nil {
				tell("已添加为仅监控，测试启动失败。\n"+err.Error(), false)
			}
			setText(controls[111], "")
			send(controls[112], 0x14e, 0, 0)
			change(1)
			for i, v := range targets {
				if v.ID == added {
					send(controls[110], 0x186, uintptr(i), 0)
					break
				}
			}
			selection()
			return
		}
	default:
		return
	}
	if err != nil {
		tell(err.Error(), false)
	}
	refresh(true)
}
func paint() {
	var ps paintInfo
	dc := api("BeginPaint", win, ptr(&ps))
	defer api("EndPaint", win, ptr(&ps))
	layer := api("CreateCompatibleDC", dc)
	bmp := api("CreateCompatibleBitmap", dc, dim(width+2), dim(height+2))
	old := api("SelectObject", layer, bmp)
	drawPage(layer)
	api("BitBlt", dc, 0, 0, dim(width+2), dim(height+2), layer, 0, 0, 0xcc0020)
	api("SelectObject", layer, old)
	api("DeleteObject", bmp)
	api("DeleteDC", layer)
}
func drawPage(dc uintptr) {
	drawShell(dc)
	drawFields(dc)
	text := func(x, y, w, h int, s string, size, c int) { label(dc, box(x, y, w, h), s, size, c, false) }
	switch page {
	case 8:
		drawStartup(dc)
	case 9:
		drawWeb(dc)
	case 1:
		drawWorkspace(dc)
	case 5:
		text(28, 73, width-60, 38, "资源监控", 21, ink)
		text(28, 111, width-60, 25, "每 5 秒采样，保留最近 30 分钟。CPU 使用率需要两个采样点。", 14, muted)
		drawHistory(dc)
	case 6:
		text(28, 73, width-206, 38, "故障诊断", 21, ink)
		text(28, 111, width-60, 25, "最近 20 次退出。结合资源采样和操作日志确认原因与恢复情况。", 14, muted)
	case 2:
		text(28, 73, width-60, 38, "操作日志", 21, ink)
		text(28, 111, width-60, 25, "最近 200 条记录，按本机时间倒序排列。退出码不能单独证明崩溃原因。", 14, muted)
	case 3:
		text(28, 73, width-60, 38, "本机守护使用说明", 21, ink)
		for i, s := range []string{"强制守护　程序退出后自动启动，维护前请先暂停。", "异常守护　仅对可识别的异常退出码自动恢复。", "仅监控　　可手动启动或接管正在运行的进程，退出时仅记录。", "拖入文件会先预览。相同程序可用不同参数区分实例。", "退出管理窗口不影响守护。用户会话目标在注销时停止守护。", "暂停服务守护只影响 WCDog，Windows 仍可自行恢复服务。", "开机自启　可设置登录后锁屏，再通过微软 Autologon 配置自动登录。"} {
			text(44, 124+i*min(51, (height-172)/7), width-80, 38, s, 15, ink)
			rounded(dc, box(28, 140+i*min(51, (height-172)/7), 6, 6), 6, teal)
		}
	case 7:
		text(28, 70, width-56, 40, "守护设置    "+targetLabel(editing), 21, ink)
		for i, s := range []string{"退出策略", "健康检查", "检查地址 / 文件", "检查失败动作", "上游主机:端口", "应用日志路径"} {
			text(28, settingY(i), 139, 30, s, 15, ink)
		}
		text(28, settingY(5)+36, width-56, 23, "上游和日志可留空。启动 30 秒后每 5 秒检查，连续 3 次失败才触发。", 13, muted)
		text(28, settingY(5)+58, width-56, 23, "网络自动恢复只接受本机回环地址。上游不可达时暂缓重启。", 13, muted)
	case 4:
		drawAdd(dc)
	}
}

type openFile struct {
	size                           uint32
	owner, inst                    uintptr
	filter, custom                 *uint16
	maxCustom, index               uint32
	file                           *uint16
	maxFile                        uint32
	fileTitle                      *uint16
	maxFileTitle                   uint32
	initial, title                 *uint16
	flags                          uint32
	offset, ext                    uint16
	def                            *uint16
	data, hook, template, reserved uintptr
	reserved2, flagsEx             uint32
}

func chooseFile(runtimeOnly bool) string {
	var buf [32768]uint16
	var filter []uint16
	if !runtimeOnly {
		for _, part := range []string{"所有支持的程序、脚本与快捷方式", "*.exe;*.bat;*.cmd;*.py;*.jar;*.ps1;*.js;*.lnk", "脚本与 JAR", "*.bat;*.cmd;*.py;*.jar;*.ps1;*.js", "快捷方式", "*.lnk"} {
			filter = append(filter, syscall.StringToUTF16(part)...)
		}
	}
	filter = append(filter, syscall.StringToUTF16("可执行程序 (*.exe)")...)
	filter = append(filter, syscall.StringToUTF16("*.exe")...)
	filter = append(filter, 0)
	f := openFile{owner: win, file: &buf[0], maxFile: uint32(len(buf)), filter: &filter[0], index: 1, flags: 0x10180c}
	f.size = uint32(unsafe.Sizeof(f))
	r, _, _ := windows.NewLazySystemDLL("comdlg32.dll").NewProc("GetOpenFileNameW").Call(ptr(&f))
	runtime.KeepAlive(f)
	if r == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:])
}
