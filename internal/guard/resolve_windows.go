package guard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/sys/windows"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Source is the selected file. Path and Args are the pinned, effective command.
// Existing configurations already contain an executable and need no migration.
func (c Config) Name() string {
	if c.Service != "" {
		return c.Service
	}
	if c.Source != "" {
		return filepath.Base(c.Source)
	}
	return filepath.Base(c.Path)
}
func (c Config) Description() string {
	if c.Service != "" {
		return "Windows 服务  ·  " + c.Service
	}
	return c.Name() + "  →  " + c.Path
}
func regular(path string) bool { fi, err := os.Stat(path); return err == nil && fi.Mode().IsRegular() }
func runtimePath(name string) (string, error) {
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return "", err
	}
	var candidates []string
	switch name {
	case "cmd.exe":
		candidates = []string{filepath.Join(sys, name)}
	case "powershell.exe":
		candidates = []string{filepath.Join(sys, "WindowsPowerShell", "v1.0", name)}
	default:
		if name == "java.exe" && os.Getenv("JAVA_HOME") != "" {
			candidates = append(candidates, filepath.Join(os.Getenv("JAVA_HOME"), "bin", name))
		}
		if name == "python.exe" && os.Getenv("VIRTUAL_ENV") != "" {
			candidates = append(candidates, filepath.Join(os.Getenv("VIRTUAL_ENV"), "Scripts", name))
		}
		if path, x := exec.LookPath(name); x == nil {
			candidates = append(candidates, path)
		}
		var patterns []string
		switch name {
		case "python.exe":
			patterns = []string{filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Python", "Python*", name)}
		case "java.exe":
			for _, vendor := range []string{"Java", "Eclipse Adoptium", "Microsoft", "Zulu"} {
				patterns = append(patterns, filepath.Join(os.Getenv("ProgramFiles"), vendor, "*", "bin", name))
			}
		case "node.exe":
			candidates = append(candidates, filepath.Join(os.Getenv("ProgramFiles"), "nodejs", name))
		}
		for _, pat := range patterns {
			matches, _ := filepath.Glob(pat)
			slices.Reverse(matches)
			candidates = append(candidates, matches...)
		}
	}
	for _, p := range candidates {
		if filepath.IsAbs(p) && !strings.Contains(strings.ToLower(p), `\microsoft\windowsapps\`) && regular(p) {
			return p, nil
		}
	}
	return "", fmt.Errorf("找不到 %s，请安装相应运行环境、配置 PATH 或在运行程序栏指定解释器", name)
}

type shortcut struct{ TargetPath, WorkingDirectory, Arguments string }

func readShortcut(path string) (shortcut, error) {
	var link shortcut
	ps, err := runtimePath("powershell.exe")
	if err != nil {
		return link, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// Keep the path as data. Read link metadata only; never invoke ShellExecute on the link.
	const read = `$ErrorActionPreference='Stop'; [Console]::OutputEncoding=[Text.Encoding]::UTF8; $s=(New-Object -ComObject WScript.Shell).CreateShortcut($env:WCDOG_LINK); [pscustomobject]@{TargetPath=$s.TargetPath; WorkingDirectory=$s.WorkingDirectory; Arguments=$s.Arguments} | ConvertTo-Json -Compress`
	cmd := exec.CommandContext(ctx, ps, "-NoProfile", "-NonInteractive", "-Command", read)
	cmd.Env = append(os.Environ(), "WCDOG_LINK="+path)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	b, err := cmd.Output()
	if err != nil || json.Unmarshal(b, &link) != nil || !filepath.IsAbs(link.TargetPath) {
		return link, errors.New("快捷方式无法解析，请选择实际的本地程序或脚本")
	}
	return link, nil
}

var secretFlag = regexp.MustCompile(`(?i)(?:^|[\s"?&])(?:--?|/)?(?:pass(?:word|wd)?|pwd|(?:access[-_]?)?token|secret|api[-_]?key|authorization|client[-_]?secret)(?:[=:\s"]|$)|://[^/\s]+:[^/\s]+@`)

func validateArgs(s string) error {
	if strings.ContainsAny(s, "\r\n\x00") {
		return errors.New("启动参数不能包含换行或空字符")
	}
	if secretFlag.MatchString(s) {
		return errors.New("参数中疑似含有密码或令牌，请改用程序自己的凭据存储后再添加")
	}
	return nil
}

const policyQuery = `Import-Module ($PSHOME + '\Modules\Microsoft.PowerShell.Security\Microsoft.PowerShell.Security.psd1') -ErrorAction Stop; Get-ExecutionPolicy`

// Query only the system host. Never run a user-selected executable for preview.
func (c Config) CheckPolicy() error {
	if !strings.EqualFold(filepath.Base(c.Path), "powershell.exe") || !strings.Contains(strings.ToLower(c.Args), ".ps1") {
		return nil
	}
	ps, err := runtimePath("powershell.exe")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ps, "-NoProfile", "-NonInteractive", "-Command", policyQuery)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	b, err := cmd.Output()
	if err != nil || len(strings.TrimSpace(string(b))) == 0 {
		return errors.New("无法核对 PowerShell 执行策略，暂缓启动")
	}
	if strings.EqualFold(strings.TrimSpace(string(b)), "Restricted") {
		return errors.New("本机 PowerShell 策略为 Restricted，不能启动 PS1，可选仅监控保存")
	}
	return nil
}
func Resolve(c Config) (Config, error) {
	if c.Service != "" {
		return Config{}, errors.New("请从系统服务列表添加")
	}
	c.Args = strings.TrimSpace(c.Args)
	if strings.HasPrefix(filepath.Clean(c.Path), `\\`) || !filepath.IsAbs(c.Path) || !regular(c.Path) {
		return c, errors.New("请选择存在的程序、脚本或快捷方式")
	}
	c.Path = filepath.Clean(c.Path)
	c.Source = c.Path
	if strings.EqualFold(filepath.Ext(c.Path), ".lnk") {
		link, err := readShortcut(c.Path)
		if err != nil {
			return c, err
		}
		c.Path = filepath.Clean(link.TargetPath)
		if strings.HasPrefix(c.Path, `\\`) || !regular(c.Path) {
			return c, errors.New("快捷方式目标不存在")
		}
		if c.Dir == "" {
			c.Dir = link.WorkingDirectory
		}
		c.Args = strings.TrimSpace(link.Arguments + " " + c.Args)
	}
	if err := validateArgs(c.Args); err != nil {
		return c, err
	}
	if (c.Runtime != "" && strings.HasPrefix(filepath.Clean(c.Runtime), `\\`)) || strings.HasPrefix(filepath.Clean(c.Dir), `\\`) {
		return c, errors.New("请选择本地运行程序和工作目录")
	}
	source := c.Path
	if c.Dir == "" {
		c.Dir = filepath.Dir(source)
	}
	var name, prefix string
	ext := strings.ToLower(filepath.Ext(source))
	switch ext {
	case ".exe":
		return normalized(c)
	case ".bat", ".cmd":
		name = "cmd.exe"
	case ".py":
		name = "python.exe"
	case ".js":
		name = "node.exe"
	case ".jar":
		name = "java.exe"
		prefix = "-jar "
	case ".ps1":
		name = "powershell.exe"
		prefix = "-NoProfile -NonInteractive -File "
	default:
		return c, errors.New("仅支持 EXE、BAT、CMD、PY、JAR、PS1、JS 和本地 LNK")
	}
	if c.Runtime != "" && name != "cmd.exe" {
		c.Path = c.Runtime
	} else {
		host, err := runtimePath(name)
		if err != nil {
			return c, err
		}
		c.Path = host
	}
	if name == "cmd.exe" {
		if strings.ContainsAny(source, "%\r\n") || strings.ContainsAny(c.Args, "&|<>^%!\r\n") || strings.Count(c.Args, `"`)%2 != 0 {
			return c, errors.New("批处理路径不能包含 %，参数不能包含命令操作符或未配对的引号")
		}
		c.Args = `/d /v:off /s /c "` + strings.TrimSpace(`"`+source+`" `+c.Args) + `"`
	} else {
		c.Args = strings.TrimSpace(prefix + syscall.EscapeArg(source) + " " + c.Args)
	}
	return normalized(c)
}
func arguments(args string) []string {
	a, err := windows.DecomposeCommandLine("program " + args)
	if err != nil || len(a) == 0 {
		return []string{args}
	}
	return a[1:]
}
func SameCommand(a, b Config) bool { return sameCommand(a, b) }
func sameCommand(a, b Config) bool {
	if a.Service != "" || b.Service != "" {
		return a.Service != "" && strings.EqualFold(a.Service, b.Service)
	}
	if !strings.EqualFold(a.Path, b.Path) {
		return false
	}
	if strings.EqualFold(filepath.Base(a.Path), "cmd.exe") {
		return strings.TrimSpace(a.Args) == strings.TrimSpace(b.Args)
	}
	x, y := arguments(a.Args), arguments(b.Args)
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		if x[i] != y[i] && !(filepath.IsAbs(x[i]) && strings.EqualFold(x[i], y[i])) {
			return false
		}
	}
	return true
}
