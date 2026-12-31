package main

import (
	"context"
	"runtime"
	"slices"
)

type toolRun struct {
	cancel       context.CancelFunc
	opened       chan struct{}
	done         chan error
	reset, local bool
}

var startupUI struct {
	account autoLoginState
	delay   lockDelay
	message string
	problem bool
	pending *toolRun
}

func bootRowHeight() int { return min(126, (height-226)/3) }
func bootRow(i int) int  { return 113 + i*bootRowHeight() }

func initStartupUI() {
	y := func(i int) int { return bootRow(i) + (bootRowHeight()-36)/2 }
	button(601, "管理开机启动", width-166, y(0), 138)
	combo := control(602, "COMBOBOX", "", width-374, y(1)+2, 137, 160, 0x200003)
	for _, v := range lockOptions {
		s := utf(v.String())
		send(combo, 0x143, 0, ptr(s))
		runtime.KeepAlive(s)
	}
	hint := utf("待核对")
	send(combo, 0x1703, 0, ptr(hint)) // CB_SETCUEBANNER
	runtime.KeepAlive(hint)
	button(603, "保存锁屏", width-225, y(1), 96)
	button(604, "测试锁屏", width-119, y(1), 91)
	button(605, "配置自动登录", width-177, y(2), 149)
	button(606, "恢复登录默认设置", 28, height-50, 158)
	button(607, "刷新状态", width-123, 72, 95)
	button(608, "返回程序守护", width-157, height-50, 129)
}

func startupMessage(text string, problem bool) {
	startupUI.message, startupUI.problem = text, problem
	if page == 8 {
		api("InvalidateRect", win, 0, 0)
	}
}
func openStartup() {
	u := &startupUI
	u.message, u.problem = "", false
	u.account = readAutoLogin()
	u.delay = lockUnknown
	btn := "管理开机启动"
	if engine.Combined {
		if err := readStartup(); err != nil {
			startupMismatch = true
			startupMessage(err.Error(), true)
		}
		btn = startupText()
		if startupMismatch {
			btn = "核对守护自启"
		}
	} else if !isInstalled() {
		btn = "开启守护自启"
	}
	var err error
	u.delay, err = readLockTask()
	if err != nil && engine.Combined {
		startupMessage(err.Error(), true)
	}
	if u.account.err != nil {
		startupMessage("无法读取 Windows 自动登录状态。"+u.account.err.Error(), true)
	}
	setText(controls[601], btn)
	setText(controls[8], startupText())
	send(controls[602], 0x14e, uintptr(slices.Index(lockOptions, u.delay)), 0)
	updateStartupButtons()
}

func updateStartupButtons() {
	u := &startupUI
	busy := u.pending != nil
	title := "配置自动登录"
	if u.account.enabled {
		title = "管理自动登录"
	}
	if busy {
		title = "正在打开…"
		if u.pending.opened == nil {
			title = "等待工具关闭"
		}
	}
	setText(controls[605], title)
	for _, id := range []int{601, 602, 603, 604, 605, 606, 607} {
		ok := !busy
		switch id {
		case 602, 603:
			ok = ok && engine.Combined && u.delay != lockUnknown
		case 605:
			ok = ok && engine.Combined && u.account.err == nil
		case 606:
			ok = ok && engine.Combined && u.account.err == nil && u.delay != lockUnknown
		}
		enabled := uintptr(0)
		if ok {
			enabled = 1
		}
		api("EnableWindow", controls[id], enabled)
		api("InvalidateRect", controls[id], 0, 1)
	}
	api("InvalidateRect", controls[8], 0, 1)
	api("InvalidateRect", win, 0, 0)
}

func drawStartup(dc uintptr) {
	u := &startupUI
	text := func(x, y, w, h int, s string, size, c int) { label(dc, box(x, y, w, h), s, size, c, false) }
	text(28, 69, 114, 41, "开机自启", 21, ink)
	text(144, 73, width-277, 35, "当前账号  ·  "+u.account.current, 14, muted)
	fill(dc, box(28, 112, width-56, 1), line)
	row := func(i int, title, state, desc string, color int) {
		mid := bootRow(i) + bootRowHeight()/2
		left := 44
		titleWidth := 119
		if i != 0 {
			titleWidth = 184
		}
		text(left, mid-29, titleWidth, 29, title, 17, ink)
		tint := mint
		if color == muted {
			tint = fog
		} else if color == warn {
			tint = 0xfff2e3
		}
		pill := box(left+titleWidth, mid-27, 101, 24)
		rounded(dc, pill, 18, tint)
		label(dc, pill, state, 13, color, true)
		right := width - 190
		if i == 1 {
			right = width - 384
		}
		text(left, mid+4, right-left, 24, desc, 14, muted)
		fill(dc, box(28, bootRow(i+1)-1, width-56, 1), line)
	}
	state, c := "已关闭", muted
	desc := "后台服务随系统启动，桌面守护在当前账号登录后运行。"
	if !engine.Combined {
		state = "待授权"
		desc = "先用当前账号确认管理员权限，再设置自动登录和锁屏。"
	} else if startupMismatch {
		state, c = "待核对", warn
	} else if startupEnabled {
		state, c = "已开启", teal
	}
	row(0, "WCDog 守护", state, desc, c)
	state, c = u.delay.String(), muted
	if u.delay >= 0 {
		c = teal
	} else if u.delay == lockUnknown && engine.Combined {
		c = warn
	}
	row(1, "登录后自动锁屏", state, "每次本机登录时执行，解锁时不会重复触发。", c)
	state, c = "未开启", muted
	desc = "在微软 Autologon 窗口输入密码，WCDog 不接收密码。"
	if u.account.err != nil {
		state, c = "无法读取", warn
	} else if u.account.enabled {
		state, c = "已配置", teal
		desc = "目标账号  ·  " + u.account.account
		if !u.account.matches() {
			state, c = "需核对账号", warn
			desc = "请确认自动登录使用当前账号，否则锁屏任务可能不会触发。"
		}
	}
	row(2, "Windows 自动登录", state, desc, c)
	y := bootRow(3) + 7
	notice, sub, color, bg := "建议先保存并测试锁屏，再启用自动登录。", "从登录到锁屏之间，桌面可能短暂可见或可操作。管理员可读取系统保存的密码。", warn, 0xfff6e9
	if u.account.enabled && u.delay < 0 {
		notice = "自动登录已开启，当前账号的锁屏任务尚未确认。请核对后再重启。"
		sub = "没有可用的锁屏任务时，自动登录后桌面会保持解锁。"
		color = red
	}
	if u.pending != nil {
		notice, sub, color, bg = "正在准备微软 Autologon…", "首次使用将从微软官网下载并校验文件。", teal, mint
		if u.pending.opened == nil {
			notice, sub = "请在微软 Autologon 中完成设置，再关闭工具。", "启用请选择 Enable，关闭请选择 Disable。"
		}
	} else if u.message != "" {
		notice = u.message
		if !u.problem {
			color, bg = teal, mint
		} else {
			color = red
		}
	}
	h := min(74, height-y-60)
	rounded(dc, box(28, y, width-56, h), 15, bg)
	text(43, y+(h-43)/2, width-88, 22, notice, 14, color)
	text(43, y+(h-43)/2+22, width-88, 21, sub, 13, muted)
}

func startupCommand(id int) {
	if id == 608 {
		change(1)
		return
	}
	u := &startupUI
	if u.pending != nil {
		return
	}
	switch id {
	case 601:
		toggleStartup()
		if engine.Combined {
			openStartup()
		}
		return
	case 604:
		if tell("立即锁定当前 Windows 会话？\n请先确认可以使用密码或 PIN 解锁。测试不改变自动锁屏设置。", true) {
			if err := requestLock(); err != nil {
				tell(err.Error(), false)
			}
		}
		return
	case 607:
		openStartup()
		return
	}
	if !engine.Combined {
		return
	}
	switch id {
	case 603:
		index := int(send(controls[602], 0x147, 0, 0))
		if index < 0 || index >= len(lockOptions) {
			return
		}
		d := lockOptions[index]
		msg := "保存登录锁屏设置？\n\n" + u.account.current + " 每次在本机登录时将" + d.String() + "。普通手动登录也会触发，解锁不会重复执行。"
		if d == lockOff {
			msg = "确认移除当前账号的 WCDog 登录锁屏任务？"
		} else if d > 0 {
			msg += "\n延迟期间桌面可被操作。"
		}
		if !tell(msg, true) {
			return
		}
		applyLockSetting(d)
	case 605, 606:
		reset := id == 606
		s := readAutoLogin()
		if s.err != nil {
			tell(s.err.Error(), false)
			return
		}
		if reset {
			msg := "恢复登录默认设置？\n\n移除当前账号的 WCDog 登录锁屏任务。守护自启和程序配置保持不变。"
			if s.enabled {
				msg += "\n\n请在微软 Autologon 中选择 Disable 并关闭工具。确认自动登录已关闭后才会移除锁屏任务。首次使用会从微软官网下载并校验工具。"
				if !s.matches() {
					msg += "\n\nWindows 自动登录可能属于其他账号，请先核对账号及影响。"
				}
			}
			if !tell(msg, true) {
				return
			}
			if !s.enabled {
				applyLockSetting(lockOff)
				return
			}
		} else {
			msg := "打开微软 Autologon 配置系统自动登录？\n\n请核对登录账号为 " + s.current + "，在微软窗口输入 Windows 密码并点 Enable，关闭时点 Disable。WCDog 不接收密码。\n\n自动登录后桌面可能短暂可见，管理员可读取系统保存的密码。首次打开将从微软官网下载并校验工具。"
			if s.enabled && !s.matches() {
				msg += "\n\n现有自动登录账号与当前账号不匹配或无法核对。请勿覆盖其他账号的配置。"
			}
			d, err := readLockTask()
			if !s.enabled && (err != nil || d < 0) {
				msg += "\n\n当前没有确认可用的锁屏任务。启用自动登录后桌面可能一直处于解锁状态，建议取消并先配置锁屏。"
			}
			if !tell(msg, true) {
				return
			}
		}
		startTool(reset, "")
	}
}

func applyLockSetting(d lockDelay) {
	err := saveLockTask(d)
	openStartup()
	if err != nil {
		tell("未能完成锁屏设置。"+err.Error(), false)
		return
	}
	startupMessage("登录锁屏设置已保存  ·  "+d.String(), false)
}

func startTool(reset bool, local string) {
	ctx, cancel := context.WithCancel(context.Background())
	r := &toolRun{cancel: cancel, opened: make(chan struct{}), done: make(chan error, 1), reset: reset, local: local != ""}
	startupUI.pending = r
	updateStartupButtons()
	opened := r.opened
	go func() { r.done <- runAutologon(ctx, local, opened) }()
}
func cancelStartupTool() {
	if p := startupUI.pending; p != nil {
		p.cancel()
	}
}

func pollStartupTool() {
	r := startupUI.pending
	if r == nil {
		return
	}
	select {
	case <-r.opened:
		r.opened = nil
		if page == 8 {
			updateStartupButtons()
		}
	default:
	}
	select {
	case err := <-r.done:
		r.cancel()
		startupUI.pending = nil
		if page == 8 {
			openStartup()
		}
		if err != nil {
			msg := "Autologon 操作未完成。" + err.Error()
			if !r.local && r.opened != nil && page == 8 {
				if tell(msg+"\n\n是否从本机选择微软官方 Autologon64.exe（3.11）？", true) {
					if path := chooseFile(true); path != "" {
						startTool(r.reset, path)
					}
				}
			} else {
				tell(msg, false)
			}
			return
		}
		s := readAutoLogin()
		if r.reset {
			if err := canRemoveLock(s); err != nil {
				tell(err.Error(), false)
				return
			}
			if err := saveLockTask(lockOff); err != nil {
				tell("自动登录已关闭，锁屏任务移除失败。"+err.Error(), false)
				return
			}
			if page == 8 {
				openStartup()
				startupMessage("已恢复登录默认设置，守护自启保持不变。", false)
			}
			return
		}
		if s.err != nil {
			tell(s.err.Error(), false)
			return
		}
		if s.enabled && !s.matches() {
			tell("自动登录账号与当前账号不同或无法确认。当前账号的登录锁屏及桌面守护可能不会触发，请核对。", false)
			return
		}
		if page == 8 {
			if !s.enabled {
				startupMessage("Windows 自动登录当前未开启。", false)
			} else if startupUI.delay >= 0 {
				startupMessage("已检测到自动登录配置。请在有人值守时重启，核对登录和锁屏结果。", false)
			}
		}
	default:
	}
}
