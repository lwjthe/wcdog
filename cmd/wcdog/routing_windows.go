package main

import (
	"debug/pe"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"wcdog/internal/guard"
	"wcdog/internal/ipc"
)

// Inspect the resolved executable, including the interpreter behind a
// script or shortcut. An unknown subsystem always stays in the user session.
func backgroundHint(c guard.Config) bool {
	if c.Service != "" {
		return true
	}
	f, x := pe.Open(c.Path)
	if x != nil {
		return false
	}
	defer f.Close()
	switch h := f.OptionalHeader.(type) {
	case *pe.OptionalHeader32:
		return h.Subsystem == pe.IMAGE_SUBSYSTEM_WINDOWS_CUI
	case *pe.OptionalHeader64:
		return h.Subsystem == pe.IMAGE_SUBSYSTEM_WINDOWS_CUI
	}
	return false
}
func wantBackground(c guard.Config, choice int, available bool) bool {
	return available && (choice == 2 || choice == 0 && backgroundHint(c))
}
func startupText() string {
	if !engine.Combined && isInstalled() {
		return "开机自启  ›"
	}
	if startupMismatch {
		return "开机自启 · 核对  ›"
	}
	if startupEnabled {
		return "开机自启 · 开  ›"
	}
	return "开机自启 · 关  ›"
}
func drawSwitch(d *drawItem) {
	dc := d.dc
	fill(dc, d.r, white)
	drawSurface(d, d.r, 16, white)
	label(dc, box(10, 0, 80, 36), "守护自启", 15, ink, false)
	color := 0x879ca3
	offset := 0
	if startupEnabled {
		color = teal
		offset = 17
	}
	if d.state&1 != 0 {
		color = muted
	}
	rounded(dc, box(91, 7, 40, 23), 23, color)
	rounded(dc, box(94+offset, 10, 17, 17), 17, white)
}
func toggleStartup() {
	if !engine.Combined {
		if x := elevateManagement(!isInstalled()); x != nil {
			tell("未切换到后台管理。"+x.Error(), false)
			return
		}
		return
	}
	if x := readStartup(); x != nil {
		tell(x.Error(), false)
		return
	}
	enable := !startupEnabled
	msg := "开启开机自动启动？\n后台服务随 Windows 启动，桌面助手在当前账号登录后静默启动。已有程序保留原运行环境。"
	if !enable {
		msg = "关闭守护自启？\n核心服务改为手动启动，桌面守护登录任务停用。当前守护和业务进程继续运行。\n\nWindows 自动登录与登录锁屏保持原设置。如需取消，请单独恢复登录默认设置。"
	}
	if startupMismatch {
		msg = "开机服务和登录任务状态不一致。确认同时启用两项？"
	}
	if tell(msg, true) {
		if err := setStartup(enable); err != nil {
			tell(err.Error(), false)
		}
	}
	setText(controls[8], startupText())
	api("InvalidateRect", controls[8], 0, 1)
}
func runWhere(t guard.Target) string {
	if t.Background || engine.Machine {
		return "后台"
	}
	return "桌面"
}
func controller(t guard.Target) ipc.Client {
	if engine.Combined && t.Background {
		return background
	}
	return engine
}
func routeConfig(c guard.Config) (ipc.Client, error) {
	if !engine.Combined {
		return engine, nil
	}
	choice := int(int32(send(controls[219], 0x147, 0, 0)))
	if choice < 0 || choice > 2 {
		return engine, errors.New("请选择运行环境")
	}
	return chooseController(c, choice, addTab == 209)
}
func chooseController(c guard.Config, choice int, attaching bool) (ipc.Client, error) {
	dst, other := engine, background
	peer := "后台服务 WCDogCore"
	if !attaching && wantBackground(c, choice, true) {
		dst, other = other, dst
		peer = "桌面守护助手"
	}
	rows, x := other.Status()
	if x != nil {
		return dst, fmt.Errorf("无法读取%s的守护列表。为避免重复启动，暂缓添加。\n%w", peer, x)
	}
	for _, t := range rows.Rows {
		if guard.SameCommand(c, t.Config) {
			return dst, errors.New("另一运行环境已有该配置，请在守护设置中切换环境")
		}
	}
	return dst, nil
}
func routeCombo() {
	h := control(219, "COMBOBOX", "", width-200, height-106, 172, 150, 0x200003)
	for _, name := range []string{"自动识别环境", "桌面 · 登录后", "后台 · 无需登录"} {
		p := utf(name)
		send(h, 0x143, 0, ptr(p))
		runtime.KeepAlive(p)
	}
	send(h, 0x14e, 0, 0)
}
func routePreview(c guard.Config) string {
	if engine.Machine {
		return "后台 · 服务账号"
	}
	if !engine.Combined {
		return "桌面 · 登录后"
	}
	switch int(int32(send(controls[219], 0x147, 0, 0))) {
	case 1:
		return "手动选择桌面 · 当前账号登录后"
	case 2:
		return "手动选择后台 · 无交互桌面"
	}
	if backgroundHint(c) {
		return "自动识别为后台 · 需要界面时请选择桌面"
	}
	return "自动识别为桌面 · 当前账号登录后"
}
func moveTarget(t guard.Target) error {
	if !engine.Combined {
		return errors.New("请先开启开机自动启动")
	}
	if t.Service != "" && !t.Paused {
		return errors.New("请先暂停此服务的守护，Windows 服务可以继续运行")
	}
	if !t.Transferable() {
		return errors.New("请先暂停守护，并确认原实例已停止。切换不会结束程序。")
	}
	dst := background
	msg := "后台服务账号运行，无需用户登录。请确认无需交互且服务有权访问程序和目录。"
	if t.Background {
		dst = engine
		msg = "桌面助手运行，需要当前账号登录。"
	}
	if t.Service != "" {
		msg = "仅更换负责守护的组件，Windows 服务本身保持原有账号和运行状态。"
	}
	if !tell("切换 "+t.Name()+" 的运行环境？\n"+msg+"\n切换后保持暂停，请核对后手动恢复。未保存的表单修改不随配置迁移。\n\n"+t.Description()+"\n"+t.Args+"\n"+t.Dir, true) {
		return nil
	}
	id, x := dst.ImportPaused(t)
	if x != nil {
		return x
	}
	if x = controller(t).RemoveTransferred(t); x != nil {
		return fmt.Errorf("新环境已保存暂停副本 %.5s，原记录未确认移除。请核对两边记录，避免重复恢复。%w", id, x)
	}
	change(1)
	return nil
}
func combinedStatus() (ipc.Response, error) {
	a, x := engine.Status()
	if !engine.Combined {
		if x == nil {
			watchAgent(a.ServerPID)
		} else {
			watchAgent(0)
		}
		return a, x
	}
	b, y := background.Status()
	if x != nil && y != nil {
		return a, x
	}
	if x != nil {
		a = ipc.Response{Warning: "桌面助手未连接，仅显示后台目标。" + x.Error()}
	}
	if y != nil {
		a.Warning += "  后台服务未连接，仅显示桌面目标。" + y.Error()
		return a, nil
	}
	for i := range b.Rows {
		b.Rows[i].Background = true
	}
	a.Rows = append(a.Rows, b.Rows...)
	if b.Warning != "" {
		a.Warning += "  后台 · " + b.Warning
	}
	if b.Stamp.After(a.Stamp) {
		a.Stamp = b.Stamp
	}
	return a, nil
}
func combinedEvents() []string {
	a := engine.Events()
	if !engine.Combined {
		return a
	}
	a = append(a, background.Events()...)
	slices.SortFunc(a, func(l, r string) int { return strings.Compare(r, l) })
	return a[:min(200, len(a))]
}
func diagnosticText() string {
	if !engine.Combined {
		return engine.Report()
	}
	return "后台服务\r\n" + background.Report() + "\r\n\r\n桌面助手\r\n" + engine.Report()
}
