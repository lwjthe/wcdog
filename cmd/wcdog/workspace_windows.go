package main

import (
	"fmt"
	"math"
	"runtime"
	"strings"
	"syscall"
	"time"
	"wcdog/internal/diagnostic"
	"wcdog/internal/guard"
)

// Keep the full inventory for Web authorization, including filtered-out rows.
var visibleTargets []int
var history []diagnostic.Sample

func splitX() int          { return width * 38 / 100 }
func settingY(i int) int   { return 120 + i*min(59, (height-274)/5) }
func hasFooter(p int) bool { return p != 4 && p != 7 && p != 8 && p != 9 }
func navButton(id int, name string, n int) {
	step := min(116, (width-312)/6)
	button(id, name, 148+step*n, 12, step-4)
}
func initWorkspace() {
	navButton(1, "程序守护", 0)
	navButton(5, "资源监控", 1)
	navButton(6, "故障诊断", 2)
	navButton(2, "操作日志", 3)
	initWebUI()
	if !engine.Machine {
		button(7, "停止会话守护", width-254, height-42, 119)
		button(8, startupText(), width-151, 12, 138)
		initStartupUI()
		navButton(3, "使用说明", 5)
	} else {
		navButton(3, "使用说明", 4)
	}
	button(4, "退出管理窗口", width-129, height-42, 115)
	button(101, "添加守护", width-145, 74, 120)
	x := splitX()
	control(111, "EDIT", "", 16, 130, x-154, 32, 0x80)
	combo := control(112, "COMBOBOX", "", x-128, 130, 112, 210, 0x200003)
	for _, option := range []string{"全部状态", "需检查", "运行中", "待启动", "已退出", "已暂停"} {
		p := utf(option)
		send(combo, 0x143, 0, ptr(p))
		runtime.KeepAlive(p)
	}
	send(combo, 0x14e, 0, 0)
	list := control(110, "LISTBOX", "", 12, 176, x-24, height-236, 0x200000|0x10|0x40|0x100|1)
	send(list, 0x1a0, 0, dim(listRowHeight(110)))
	control(107, "BUTTON", "程序详情", width-113, 139, 88, 30, 0xb)
	w := (width - x - 72) / 4
	for i, name := range []string{"启动程序", "暂停守护", "守护设置", "移除守护"} {
		button([]int{102, 103, 106, 104}[i], name, x+24+i*(w+8), height-107, w)
	}
	control(105, "BUTTON", "查看记录", width-113, detailY()-3, 88, 30, 0xb)
}
func targetIndex(row int) int {
	if row < 0 || row >= len(visibleTargets) {
		return -1
	}
	return visibleTargets[row]
}
func selectedTarget() guard.Target {
	if i := selected(); i >= 0 && i < len(targets) {
		return targets[i]
	}
	return guard.Target{}
}
func stateText(v guard.Target) (string, int) {
	switch {
	case v.Paused:
		return "已暂停", muted
	case v.Health != "" && v.Health != "正常" && v.Health != "复检中" && v.Health != "进程稳定":
		return "检测告警", red
	case strings.Contains(v.Status, "暂缓") || strings.Contains(v.Status, "无法") || strings.Contains(v.Status, "失败"):
		return "需检查", red
	case v.PID > 0:
		return "运行中", teal
	case v.Recovery.Retry:
		return "待重试", warn
	case strings.Contains(v.Status, "等待手动启动") || v.Status == "等待启动":
		return "待启动", muted
	case strings.Contains(v.Status, "退出") || strings.Contains(v.Status, "已停止"):
		return "已退出", warn
	default:
		return "需检查", warn
	}
}
func matchesTarget(v guard.Target, query string, filter int) bool {
	status, color := stateText(v)
	if query != "" && !strings.Contains(strings.ToLower(v.Name()+" "+v.ID+" "+runWhere(v)+" "+fmt.Sprint(v.PID)), query) {
		return false
	}
	switch filter {
	case 1:
		return color == red || status == "需检查" || status == "待重试"
	case 2:
		return v.PID > 0
	case 3:
		return status == "待启动"
	case 4:
		return status == "已退出"
	case 5:
		return v.Paused
	}
	return true
}
func rebuildList(old guard.Target) {
	list := controls[110]
	if list == 0 {
		return
	}
	query := strings.ToLower(strings.TrimSpace(textOf(controls[111])))
	filter := int(send(controls[112], 0x147, 0, 0))
	top := int(send(list, 0x18e, 0, 0))
	send(list, 0xb, 0, 0)
	send(list, 0x184, 0, 0)
	visibleTargets = nil
	chosen := 0
	for i, t := range targets {
		if !matchesTarget(t, query, filter) {
			continue
		}
		if t.ID == old.ID && t.Background == old.Background {
			chosen = len(visibleTargets)
		}
		visibleTargets = append(visibleTargets, i)
		s := utf(targetLabel(t))
		send(list, 0x180, 0, ptr(s))
		runtime.KeepAlive(s)
	}
	if len(visibleTargets) > 0 {
		send(list, 0x197, uintptr(min(top, chosen)), 0)
		send(list, 0x186, uintptr(chosen), 0)
	}
	send(list, 0xb, 1, 0)
	api("InvalidateRect", list, 0, 1)
	selection()
}

func inset(r rect, x, y int) rect {
	r.left += int32(px(x))
	r.top += int32(px(y))
	r.right -= int32(px(x))
	r.bottom -= int32(px(y))
	return r
}
func drawLogo(dc uintptr) {
	// The large window icon already contains the antialiased artwork from dog.svg.
	api("DrawIconEx", dc, dim(19), dim(14), largeIcon, dim(32), dim(32), 0, 0, 3)
}

func drawSurface(d *drawItem, r rect, diameter, bg int) {
	if d.state&16 != 0 && d.state&0x200 == 0 { // ODS_FOCUS without ODS_NOFOCUSRECT
		rounded(d.dc, r, diameter, teal)
		rounded(d.dc, inset(r, 1, 1), diameter-2, white)
		r, diameter = inset(r, 2, 2), diameter-4
	}
	rounded(d.dc, r, diameter, bg)
}

func listRowHeight(id int) int {
	if id == 110 {
		return 60
	}
	return 35
}

// Retain the native list box selection, accessibility text and keyboard handling.
func choiceList(id, x, y, w, h int) {
	list := control(id, "LISTBOX", "", x, y, w, h, 0x200000|0x10|0x40|0x100|1)
	send(list, 0x1a0, 0, dim(listRowHeight(id)))
}
func drawChoice(d *drawItem) {
	dc, r := d.dc, d.r
	fill(dc, r, white)
	n := int(int32(send(d.hwnd, 0x18a, uintptr(d.item), 0)))
	if n < 0 {
		return
	}
	buf := make([]uint16, n+1)
	send(d.hwnd, 0x189, uintptr(d.item), ptr(&buf[0]))
	fg, bg := ink, white
	if d.state&1 != 0 {
		fg, bg = teal, mint
	}
	drawSurface(d, inset(r, 1, 1), 12, bg)
	label(dc, inset(r, 10, 1), syscall.UTF16ToString(buf), 14, fg, false)
}
func draw(d *drawItem) {
	id := int(d.id)
	r, dc := d.r, d.dc
	if id == 504 || id == 215 {
		drawChoice(d)
		return
	}
	if id == 110 {
		fill(dc, r, white)
		i := targetIndex(int(d.item))
		if i < 0 || i >= len(targets) {
			return
		}
		v := targets[i]
		s, c := stateText(v)
		if d.state&1 != 0 {
			drawSurface(d, inset(r, 1, 2), 16, mint)
			rounded(dc, rect{r.left + int32(px(3)), r.top + int32(px(12)), r.left + int32(px(6)), r.bottom - int32(px(12))}, 3, teal)
		}
		x := (int(r.right-r.left) * 96 / dpi)
		part := func(left, y, w, h int) rect {
			a := box(left, y, w, h)
			a.left += r.left
			a.right += r.left
			a.top += r.top
			a.bottom += r.top
			return a
		}
		label(dc, part(15, 7, x-112, 24), shortName(v), 16, ink, false)
		desc := runWhere(v) + "   ·   " + v.Mode.String()
		if v.PID > 0 {
			desc += fmt.Sprintf("   ·   PID %d", v.PID)
		}
		label(dc, part(15, 31, x-22, 22), desc, 13, muted, false)
		rounded(dc, part(x-88, 17, 8, 8), 8, c)
		label(dc, part(x-74, 9, 70, 23), s, 13, c, false)
		return
	}
	if id == 601 && engine.Combined && !startupMismatch {
		drawSwitch(d)
		return
	}
	bg, fg, base := fog, ink, white
	if id < 100 {
		bg, fg = white, muted
		if id == 4 || id == 7 {
			base = fog
			bg = fog
		}
		if (page == id && id != 4 && id != 7) || (id == 1 && (page == 4 || page == 7)) {
			bg, fg = mint, teal
		}
	}
	if id == 104 || id == 509 {
		fg = red
	}
	if id == addTab && page == 4 {
		bg, fg = mint, teal
	}
	if id == 101 || id == 205 || id == 508 || id == 404 || id == 103 || id == 603 || id == 601 || id == 605 {
		bg, fg = teal, white
	}
	if id == 105 || id == 107 || id == 607 || id == 608 {
		bg, fg = white, teal
	}
	if d.state&1 != 0 {
		bg, fg = 0xb8e3d6, ink
	}
	if d.state&4 != 0 {
		bg, fg = fog, 0x84938c
	}
	fill(dc, r, base)
	drawSurface(d, r, 16, bg)
	size := 14
	if id == 105 || id == 107 || id == 4 || id == 7 {
		size = 13
	}
	switch id {
	case 1, 5, 6, 2, 9, 3, 101:
		// On narrow screens preserve the full navigation label.
		if r.right-r.left >= int32(px(100)) {
			symbol(dc, id, float32(r.right-r.left)/2-scaled(41), float32(r.bottom-r.top)/2-scaled(9), fg)
			r.left += int32(px(24))
		}
	}
	label(dc, r, textOf(d.hwnd), size, fg, true)
}
func drawShell(dc uintptr) {
	fill(dc, box(0, 0, width+2, height+2), white)
	drawLogo(dc)
	label(dc, box(59, 9, 81, 42), "WCDog", 17, ink, false)
	fill(dc, box(0, 59, width, 1), line)
	if hasFooter(page) {
		fill(dc, box(0, height-48, width, 50), fog)
		fill(dc, box(0, height-48, width, 1), line)
		msg, c := scope()+"    ·    守护运行中    ·    关闭窗口收至托盘", muted
		dot := teal
		if lastWarning != "" {
			msg = lastWarning
			c = warn
			dot = warn
		}
		rounded(dc, box(22, height-28, 8, 8), 8, dot)
		label(dc, box(40, height-46, width-303, 44), msg, 13, c, false)
	}
}
func detailY() int { return min(350, height-165) }
func drawWorkspace(dc uintptr) {
	x := splitX()
	text := func(x, y, w, h int, s string, size, c int) { label(dc, box(x, y, w, h), s, size, c, false) }
	text(23, 70, 120, 42, "程序守护", 21, ink)
	count := fmt.Sprintf("%d 个程序", len(targets))
	if len(visibleTargets) != len(targets) {
		count = fmt.Sprintf("%d / %d 个程序", len(visibleTargets), len(targets))
	}
	text(137, 75, 170, 34, count, 14, muted)
	fill(dc, box(0, 121, width, 1), line)
	fill(dc, box(x, 122, 1, height-170), line)
	v := selectedTarget()
	left, w := x+25, width-x-50
	if v.ID == "" {
		title, hint := "还没有守护程序", "拖入程序或脚本，或点击右上角“添加守护”。"
		if len(targets) > 0 {
			title, hint = "没有匹配的程序", "请更换搜索词或状态筛选。"
		}
		if lastWarning != "" && len(targets) == 0 {
			title, hint = "守护状态待确认", lastWarning
		}
		text(left, 193, w, 38, title, 21, ink)
		text(left, 239, w, 40, hint, 14, muted)
		return
	}
	text(left, 134, w-95, 38, v.Name(), 21, ink)
	source := v.Source
	if source == "" {
		source = v.Path
	}
	if v.Service != "" {
		source = "Windows 服务 · " + v.Service
	}
	text(left, 173, w, 23, runWhere(v)+"   /   "+source, 13, muted)
	gap := min(30, (height-466)/3)
	y := 201 + gap/2
	desc := v.Status
	_, c := stateText(v)
	if v.Kind != "" && v.PID > 0 {
		h := v.Health
		if h == "" {
			h = "待检测"
		}
		desc += "   ·   " + v.Kind + " 检查 " + h
	}
	if v.Paused {
		desc = "守护已暂停   ·   " + desc
	} else if v.PID == 0 && v.Recovery.Retry && time.Now().Before(v.Recovery.Next) {
		desc += "   ·   " + v.Recovery.Next.Local().Format("15:04:05") + " 重试"
	} else if v.Mode == guard.Monitor && v.PID == 0 && strings.Contains(desc, "退出") {
		desc += "   ·   仅监控，不会自动重启"
	}
	tint := mint
	if c == muted {
		tint = fog
	}
	if c == warn || c == red {
		tint = 0xfff1e7
	}
	rounded(dc, box(left, y, w, 36), 12, tint)
	rounded(dc, box(left+14, y+14, 8, 8), 8, c)
	text(left+31, y, w-41, 36, desc, 14, c)
	pid := "—"
	if v.PID > 0 {
		pid = fmt.Sprint(v.PID)
	}
	cell := w / 4
	for i, t := range []string{"守护策略", "进程 PID", "自动重启", "实例编号"} {
		text(left+i*cell, y+42, cell, 20, t, 13, muted)
		text(left+i*cell, y+63, cell, 24, []string{v.Mode.String(), pid, fmt.Sprintf("%d 次", v.Restarts), fmt.Sprintf("%.6s", v.ID)}[i], 15, ink)
	}
	dy := detailY()
	fill(dc, box(left, dy-9, w, 1), line)
	text(left, dy-2, w-100, 27, "最近动态", 16, ink)
	step := min(43, (height-112-dy-30)/3)
	for i, e := range v.Recent {
		if i > 0 && step < 24 {
			break
		}
		if e == "" {
			if i == 0 {
				text(left, dy+29, w, 24, "本次会话暂无动态，可查看操作日志。", 14, muted)
			}
			break
		}
		at, msg, _ := strings.Cut(e, " ")
		clock, body, _ := strings.Cut(msg, " ")
		ry := dy + 29 + i*step
		col := muted
		if i == 0 {
			col = teal
		}
		if i < 2 && v.Recent[i+1] != "" && step >= 24 {
			fill(dc, box(left+4, ry+13, 1, step), line)
		}
		rounded(dc, box(left, ry+8, 9, 9), 9, col)
		text(left+18, ry, 119, 24, at+" "+clock, 13, muted)
		text(left+145, ry, w-145, 24, body, 14, ink)
	}
}
func drawHistory(dc uintptr) {
	y := min(316, height-146)
	rounded(dc, box(28, 147, width-56, y-165), 16, fog)
	if len(history) == 0 {
		label(dc, box(45, 148, width-90, y-165), "暂时没有资源曲线，请等待新版守护助手采样。", 14, muted, false)
		return
	}
	for k, title := range []string{"CPU", "物理内存"} {
		x := 48 + k*(width-66)/2
		w := (width - 156) / 2
		h := y - 236
		clr := []int{teal, 0x486eab}[k]
		var points []point
		last := "—"
		start := history[0].At
		span := max(1.0, history[len(history)-1].At.Sub(start).Seconds())
		flush := func() {
			if len(points) == 1 {
				cx, cy := int32(math.Round(float64(points[0].X))), int32(math.Round(float64(points[0].Y)))
				d := int32(px(6))
				l, t := cx-d/2, cy-d/2
				rounded(dc, rect{l, t, l + d, t + d}, 6, clr)
			} else {
				stroke(dc, points, 2, clr)
			}
			points = points[:0]
		}
		fill(dc, box(x, 198+h, w, 1), line)
		for i, s := range history {
			v := s.CPU
			if k == 1 {
				v = -1
				if s.Physical > 0 {
					v = int(100*(1-float64(s.Available)/float64(s.Physical)) + 0.5)
				}
			}
			if i > 0 && s.At.Sub(history[i-1].At) > 15*time.Second {
				flush()
			}
			if v < 0 {
				last = "—"
				flush()
				continue
			}
			last = fmt.Sprintf("%d%%", v)
			fraction := float32(s.At.Sub(start).Seconds() / span)
			points = append(points, point{
				scaled(float32(x) + fraction*float32(w)),
				scaled(float32(198+h) - float32(min(v, 100)*h)/100),
			})
		}
		flush()
		label(dc, box(x, 155, w, 31), title+"   "+last, 17, clr, false)
		label(dc, box(x, 198+h, w, 24), start.Local().Format("15:04:05")+"   —   "+history[len(history)-1].At.Local().Format("15:04:05"), 12, muted, false)
	}
}
