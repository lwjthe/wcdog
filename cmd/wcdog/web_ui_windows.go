package main

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"wcdog/internal/fleet"
	"wcdog/internal/ipc"
)

type webChoice struct {
	permission
	level int
}
type webResult struct {
	c   config
	err error
}

var webUI struct {
	local           *webWorker
	legacy, loaded  bool
	status, warning string
	pending         chan webResult
	config          config
	choices         []webChoice
}

func initWebUI() {
	if engine.Machine {
		return
	}
	navButton(9, "Web 管理", 4)
	control(501, "EDIT", "", 150, 118, width-178, 33, 0x800080)
	control(502, "EDIT", "", 150, 160, width-178, 33, 0x8000a0)
	control(503, "EDIT", "", 150, 202, width-178, 33, 0x800080)
	send(controls[503], 0xc5, 50, 0)
	choiceList(504, 28, 273, width-206, height-367)
	for i, s := range []string{"不上传", "仅查看", "允许控制"} {
		button(505+i, s, width-164, 273+i*37, 132)
	}
	button(508, "绑定并连接", 28, height-58, 136)
	button(509, "解除本机绑定", width-164, height-58, 132)
	button(510, "重新读取", 176, height-58, 109)
}
func closeLocalWeb() {
	if webUI.local != nil {
		webUI.local.close()
		webUI.local = nil
	}
}
func desktopWeb(approved string) {
	closeLocalWeb()
	if !webUI.legacy && approved == "" {
		return
	}
	peers := map[string]ipc.Client{"桌面": engine}
	if engine.Combined && approved != "" {
		peers["后台"] = background
	}
	webUI.local = startWeb(webPath(), peers, true, approved)
}
func updateWeb(s ipc.Response, ok bool) {
	if engine.Machine {
		return
	}
	if ok {
		legacy := s.WebStatus == ""
		if legacy != webUI.legacy {
			webUI.legacy = legacy
			desktopWeb("")
		}
	}
	status := s.WebStatus
	if webUI.local != nil {
		status = webUI.local.status()
	}
	if status == "" {
		status = "守护助手未连接"
	}
	if status != webUI.status {
		webUI.status = status
		if page == 9 {
			api("InvalidateRect", win, 0, 0)
		}
	}
	select {
	case result := <-webUI.pending:
		webUI.pending = nil
		if result.err != nil {
			webUI.warning = result.err.Error()
			if page != 9 {
				tell(webUI.warning, false)
			}
		} else {
			applyWeb(result.c)
			if page == 9 {
				openWeb()
			}
		}
		webButtons()
		api("InvalidateRect", win, 0, 0)
	default:
	}
}
func webButtons() {
	bound := webUI.config.Device != ""
	busy := webUI.pending != nil
	if page == 9 {
		if bound {
			api("ShowWindow", controls[502], 0)
		} else {
			api("ShowWindow", controls[502], 5)
		}
	}
	for id := 501; id <= 510; id++ {
		enabled := !busy
		if id <= 503 {
			enabled = enabled && !bound && webUI.loaded
		}
		if id == 509 {
			enabled = enabled && (bound || !webUI.loaded)
		}
		if id == 508 {
			enabled = enabled && webUI.loaded
		}
		on := uintptr(0)
		if enabled {
			on = 1
		}
		api("EnableWindow", controls[id], on)
	}
	label := "绑定并连接"
	if bound {
		label = "保存授权"
	}
	if busy {
		label = "正在连接…"
	}
	setText(controls[508], label)
}
func openWeb() {
	if webUI.pending != nil {
		return
	}
	c, e := readWeb(webPath())
	webUI.loaded = e == nil && webPath() != ""
	webUI.config = c
	webUI.warning = ""
	if !webUI.loaded {
		webUI.warning = "无法读取凭证，请先清除本机绑定。"
	}
	addr, name := c.Address, c.Name
	if addr == "" {
		addr = "http://127.0.0.1:8787"
	}
	if name == "" {
		name, _ = os.Hostname()
	}
	setText(controls[501], addr)
	setText(controls[502], "")
	setText(controls[503], name)
	webUI.choices = nil
	for _, t := range targets {
		g := grant(runWhere(t), t)
		choice := webChoice{permission: g}
		if c.Device == "" {
			choice.level = 1
		}
		for _, p := range c.Grants {
			if p.ID == g.ID && p.Scope == g.Scope && p.Pin == g.Pin {
				choice.level = 1
				if p.Writable {
					choice.level = 2
				}
			}
		}
		webUI.choices = append(webUI.choices, choice)
	}
	if c.Device != "" && webUI.local == nil && engine.Combined {
		for _, p := range c.Grants {
			if p.Scope == "后台" {
				webUI.warning = "后台目标需要本次管理员确认，请核对后保存授权。"
				break
			}
		}
	}
	redrawWebList(0)
	webButtons()
	api("InvalidateRect", win, 0, 0)
}
func redrawWebList(index int) {
	list := controls[504]
	send(list, 0xb, 0, 0)
	send(list, 0x184, 0, 0)
	for _, c := range webUI.choices {
		name := fmt.Sprintf("  %-4s   %s   %s  ·  %s", []string{"不上传", "仅查看", "可控制"}[c.level], c.Scope, c.Name, c.ID[:min(len(c.ID), 6)])
		p := utf(name)
		send(list, 0x180, 0, ptr(p))
		runtime.KeepAlive(p)
	}
	send(list, 0x186, uintptr(index), 0)
	send(list, 0xb, 1, 0)
	api("InvalidateRect", list, 0, 1)
}
func applyWeb(c config) {
	approved := ""
	for _, g := range c.Grants {
		if g.Scope == "后台" && engine.Combined {
			approved = fingerprint("ui", c)
			break
		}
	}
	desktopWeb(approved)
	webUI.status = "正在连接"
}
func webCommand(id int) {
	if page != 9 || webUI.pending != nil {
		return
	}
	switch id {
	case 505, 506, 507:
		i := int(int32(send(controls[504], 0x188, 0, 0)))
		if i >= 0 && i < len(webUI.choices) {
			webUI.choices[i].level = id - 505
			redrawWebList(i)
		}
	case 510:
		refresh(true)
		openWeb()
	case 509:
		if !tell("解除这台电脑与中心的连接并清除本机凭证？本地守护不变。请在中心另行解绑以移除设备记录。", true) {
			return
		}
		if e := os.Remove(webPath()); e != nil && !os.IsNotExist(e) {
			tell("无法清除本机凭证。", false)
			return
		}
		desktopWeb("")
		webUI.status = "未绑定"
		openWeb()
	case 508:
		if e := submitWeb(); e != nil {
			webUI.warning = e.Error()
			api("InvalidateRect", win, 0, 0)
		}
	}
}
func submitWeb() error {
	path := webPath()
	if !webUI.loaded || path == "" {
		return errors.New("无法读取本机绑定凭证")
	}
	c := webUI.config
	latest, e := readWeb(path)
	if e != nil || fingerprint("check", c) != fingerprint("check", latest) {
		return errors.New("绑定状态已改变，请重新读取")
	}
	addr, e := fleet.Address(textOf(controls[501]))
	if e != nil {
		return e
	}
	name := strings.TrimSpace(textOf(controls[503]))
	code := strings.TrimSpace(textOf(controls[502]))
	if name == "" || len([]rune(name)) > 50 {
		return errors.New("请输入 1 至 50 个字符的设备名称")
	}
	if c.Device == "" && code == "" {
		return errors.New("请在 Web 中心生成绑定码后粘贴到此处")
	}
	state, e := combinedStatus()
	if e != nil || state.Warning != "" && len(state.Rows) == 0 {
		return errors.New("无法核对本机程序，请检查守护助手")
	}
	c.Grants = nil
	writable := 0
	for _, choice := range webUI.choices {
		if choice.level == 0 {
			continue
		}
		g := choice.permission
		valid := false
		for _, t := range state.Rows {
			if grant(runWhere(t), t).Pin == g.Pin {
				valid = true
				break
			}
		}
		if !valid {
			return errors.New("程序配置已变化，请重新读取后核对授权")
		}
		g.Writable = choice.level == 2
		if g.Writable {
			writable++
		}
		c.Grants = append(c.Grants, g)
	}
	if !engine.Combined {
		for _, p := range webUI.config.Grants {
			if p.Scope == "后台" {
				c.Grants = append(c.Grants, p)
			}
		}
	}
	if writable > 0 && !tell(fmt.Sprintf("允许 %s 对选中的 %d 项暂停守护、恢复守护和启动程序？\n未授权的程序不受影响。", addr, writable), true) {
		return nil
	}
	webUI.warning = ""
	if c.Device != "" {
		if e = save(path, c); e != nil {
			return errors.New("授权保存失败，请检查目录权限和剩余空间")
		}
		applyWeb(c)
		openWeb()
		return nil
	}
	c.Name = name
	pending := make(chan webResult, 1)
	webUI.pending = pending
	webButtons()
	go func() {
		cred, err := fleet.Bind(addr, code, name)
		if err == nil {
			c.Credentials = cred
			if err = save(path, c); err != nil {
				err = errors.New("保存凭证失败，请在中心移除新增的设备记录后重试")
			}
		}
		pending <- webResult{c, err}
	}()
	return nil
}
func drawWeb(dc uintptr) {
	txt := func(x, y, w, h int, s string, size, color int) { label(dc, box(x, y, w, h), s, size, color, false) }
	txt(28, 70, 138, 40, "Web 管理", 21, ink)
	tint := muted
	if webUI.status == "已连接" {
		tint = teal
	}
	txt(172, 72, width-200, 36, webUI.status, 15, tint)
	for i, s := range []string{"服务器地址", "永久绑定码", "设备名称"} {
		txt(28, 118+i*42, 110, 33, s, 15, ink)
	}
	if webUI.config.Device != "" {
		txt(150, 160, width-178, 33, "已保存设备凭证，无需再次输入绑定码", 14, muted)
	}
	txt(28, 236, width-56, 36, "程序授权    首次绑定默认仅查看。同步资源和已选程序，不上传启动参数。", 14, ink)
	s := "同一码可绑定多台设备。外部服务器请填写 HTTPS 地址。"
	color := muted
	if webUI.legacy {
		s = "旧版助手兼容模式，关闭到托盘后保持连接。"
		color = muted
	}
	if len(webUI.choices) == 0 {
		s = "当前没有可选程序，绑定后仅上报资源，可稍后添加授权。"
	}
	if webUI.warning != "" {
		s = webUI.warning
		color = warn
	}
	txt(28, height-90, width-195, 28, s, 14, color)
}
