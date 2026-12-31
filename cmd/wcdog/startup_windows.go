package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"wcdog/internal/ipc"
)

func serviceCommand(exe string) string { return syscall.EscapeArg(exe) + " --service" }
func ownedCore(c mgr.Config, exe string) bool {
	return strings.EqualFold(c.BinaryPathName, serviceCommand(exe)) && strings.EqualFold(c.ServiceStartName, serviceConfig().ServiceStartName)
}

func copyNewProgram(src, dst string) error {
	in, x := os.Open(src)
	if x != nil {
		return x
	}
	defer in.Close()
	out, x := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0755)
	if x != nil {
		return x
	}
	_, x = io.Copy(out, in)
	if err := out.Close(); x == nil {
		x = err
	}
	if x != nil {
		os.Remove(dst)
	}
	return x
}
func identicalProgram(a, b string) bool {
	digest := func(path string) []byte {
		f, x := os.Open(path)
		if x != nil {
			return nil
		}
		defer f.Close()
		h := sha256.New()
		if _, x = io.Copy(h, f); x != nil {
			return nil
		}
		return h.Sum(nil)
	}
	one := digest(a)
	return one != nil && bytes.Equal(one, digest(b))
}
func deployProgram() (string, error) {
	dst, x := installLocation()
	if x != nil {
		return "", x
	}
	src, x := os.Executable()
	if x != nil {
		return "", x
	}
	dir := filepath.Dir(dst)
	if x = os.Mkdir(dir, 0755); x != nil && !os.IsExist(x) {
		return "", x
	}
	real, x := filepath.EvalSymlinks(dir)
	if x != nil || !strings.EqualFold(real, dir) {
		return "", errors.New("程序目录不可重定向")
	}
	if _, x = os.Lstat(dst); os.IsNotExist(x) {
		if x = copyNewProgram(src, dst); x != nil {
			return "", x
		}
	}
	real, x = filepath.EvalSymlinks(dst)
	if x != nil || !strings.EqualFold(real, dst) || !identicalProgram(src, dst) {
		return "", fmt.Errorf("安装位置已有不同版本或不可验证，请先核对 %s", dst)
	}
	return dst, nil
}

func coreServiceHandle(access uint32) (*mgr.Service, error) {
	scm, x := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if x != nil {
		return nil, x
	}
	defer windows.CloseServiceHandle(scm)
	h, x := windows.OpenService(scm, utf(ipc.ServiceName), access)
	if x != nil {
		return nil, x
	}
	return &mgr.Service{Name: ipc.ServiceName, Handle: h}, nil
}
func isInstalled() bool {
	s, x := coreServiceHandle(windows.SERVICE_QUERY_STATUS)
	if x != nil {
		return false
	}
	s.Close()
	return true
}
func coreInfo(s *mgr.Service, exe string) (mgr.Config, error) {
	cfg, x := s.Config()
	if x != nil {
		return cfg, x
	}
	if !ownedCore(cfg, exe) {
		return cfg, errors.New("同名服务不属于此安装，未更改")
	}
	return cfg, nil
}
func ensureRunning(s *mgr.Service) error {
	q, x := s.Query()
	if x != nil {
		return x
	}
	if q.State == svc.Stopped {
		if x = s.Start(); x != nil && !errors.Is(x, windows.ERROR_SERVICE_ALREADY_RUNNING) {
			return x
		}
	}
	for range 60 {
		q, x = s.Query()
		if x != nil {
			return x
		}
		if q.State == svc.Running {
			return nil
		}
		if q.State != svc.StartPending {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errors.New("未能确认核心服务已启动")
}
func changeStartup(enabled, old bool, service, task func(bool) error) error {
	if old != enabled {
		if err := service(enabled); err != nil {
			return err
		}
	}
	if x := task(enabled); x != nil {
		if old != enabled {
			return errors.Join(x, service(old))
		}
		return x
	}
	return nil
}
func setCoreStart(s *mgr.Service, auto bool) error {
	start := uint32(mgr.StartManual)
	if auto {
		start = mgr.StartAutomatic
	}
	return windows.ChangeServiceConfig(s.Handle, windows.SERVICE_NO_CHANGE, start, windows.SERVICE_NO_CHANGE, nil, nil, nil, nil, nil, nil, nil)
}

// Task Scheduler COM. The executable is a fixed Program Files path, not shell
// text. InteractiveToken (3) and least privilege keep the desktop unelevated.
const schedulerSession = `
$ErrorActionPreference='Stop'
$sch=[Activator]::CreateInstance([type]::GetTypeFromProgID('Schedule.Service'))
$sch.Connect()
$root=$sch.GetFolder('\')
$identity=[Security.Principal.WindowsIdentity]::GetCurrent()
$sid=$identity.User.Value
$exe=$env:WCDOG_FIXED_PROGRAM
$op=$env:WCDOG_LOGIN_ACTION

# Task Scheduler may expose a short or unresolvable COM display name even
# when the registration still contains the account's exact SID.
function Assert-TaskUser([string]$value,[string]$field) {
 if([string]::IsNullOrWhiteSpace($value)){throw ('missing-'+$field)}
 $comparison=[StringComparison]::OrdinalIgnoreCase
 if([string]::Equals($value,$sid,$comparison)){return}
 if($value -match '^S-\d+(-\d+)+$'){throw ('foreign-'+$field)}
 $current=$null
 try{$current=$identity.Name}catch{}
 $local=[Environment]::MachineName+'\'
 $qualified=$value
 if($value.StartsWith('.\')){$qualified=$local+$value.Substring(2)}
 elseif(!$value.Contains('\') -and [string]::Equals($current,($local+$value),$comparison)){return}
 if([string]::Equals($current,$qualified,$comparison)){return}
 try{$resolved=([Security.Principal.NTAccount]::new($qualified)).Translate([Security.Principal.SecurityIdentifier]).Value}
 catch{throw ('unmapped-'+$field)}
 if($resolved -ne $sid){throw ('foreign-'+$field)}
}
function Assert-TaskAccounts([string]$registration) {
 $xml=[Xml.XmlDocument]::new()
 $xml.XmlResolver=$null
 $xml.LoadXml($registration)
 $ns=[Xml.XmlNamespaceManager]::new($xml.NameTable)
 $ns.AddNamespace('t','http://schemas.microsoft.com/windows/2004/02/mit/task')
 $principal=$xml.SelectNodes('/t:Task/t:Principals/t:Principal/t:UserId',$ns)
 $trigger=$xml.SelectNodes('/t:Task/t:Triggers/t:LogonTrigger/t:UserId',$ns)
 if($principal.Count -ne 1){throw 'missing-principal'}
 if($trigger.Count -ne 1){throw 'missing-trigger'}
 Assert-TaskUser $principal.Item(0).InnerText 'principal'
 Assert-TaskUser $trigger.Item(0).InnerText 'trigger'
}
`

const findTask = `
$t=$null
try{$t=$root.GetTask($name)}catch{
 $e=$_.Exception
 while($null -ne $e.InnerException){$e=$e.InnerException}
 if($e.HResult -ne -2147024894){throw}
}
`

const taskScript = schedulerSession + `
$name='WCDog-Login-'+$sid
` + findTask + `
function Assert-LoginTask($def,[string]$registration) {
 if($def.Triggers.Count -ne 1 -or $def.Triggers.Item(1).Type -ne 9){throw 'Unexpected WCDog trigger'}
 if($def.RegistrationInfo.Description -ne 'WCDog desktop recovery v1' -or $def.Principal.LogonType -ne 3 -or $def.Principal.RunLevel -ne 0 -or $def.Actions.Count -ne 1 -or $def.Actions.Item(1).Type -ne 0 -or $def.Actions.Item(1).Path -ne $exe -or $def.Actions.Item(1).Arguments -cne '--login' -or !$def.Triggers.Item(1).Enabled){throw 'Unrecognized WCDog task'}
 Assert-TaskAccounts $registration
}
if($null -ne $t){Assert-LoginTask $t.Definition $t.Xml}
if($op -eq 'status'){
 if($null -ne $t -and $t.Enabled){'on'}else{'off'}
 exit 0
}
if($op -eq 'resume'){
 if($null -ne $t -and $t.Enabled -and $t.State -ne 4){$null=$t.Run($null)}
 exit 0
}
if($op -eq 'remove'){
 if($null -ne $t){$root.DeleteTask($name,0)}
 exit 0
}
if($op -eq 'on' -or $op -eq 'preview'){
 if($null -eq $t -or $op -eq 'preview'){
 $d=$sch.NewTask(0)
 $d.RegistrationInfo.Description='WCDog desktop recovery v1'
 $d.Principal.UserId=$sid
 $d.Principal.LogonType=3
 $d.Principal.RunLevel=0
 $tr=$d.Triggers.Create(9)
 $tr.UserId=$sid
 $tr.Enabled=$true
 $a=$d.Actions.Create(0)
 $a.Path=$exe
 $a.Arguments='--login'
 $d.Settings.MultipleInstances=2
 $d.Settings.ExecutionTimeLimit='PT0S'
 $d.Settings.DisallowStartIfOnBatteries=$false
 $d.Settings.StopIfGoingOnBatteries=$false
 $d.Settings.RestartInterval='PT1M'
 $d.Settings.RestartCount=3
 Assert-LoginTask $d $d.XmlText
 if($op -eq 'preview'){
  'valid'
  exit 0
 }
 $t=$root.RegisterTaskDefinition($name,$d,2,$sid,$null,3)
 Assert-LoginTask $t.Definition $t.Xml
 }else{$t.Enabled=$true}
 if(!$t.Enabled){throw 'Logon task not enabled'}
 if($t.State -ne 4){try{$null=$t.Run($null)}catch{'next-login';exit 0}}
 'on'
}elseif($op -eq 'off'){
 if($null -ne $t){$t.Enabled=$false;if($t.Enabled){throw 'Logon task not disabled'}}
 'off'
}else{throw 'Unknown operation'}
`

func loginTask(action string) (string, error) {
	return runTaskScript(taskScript, action)
}

func runTaskScript(script, action string) (string, error) {
	if action != "status" && action != "preview" && !windows.GetCurrentProcessToken().IsElevated() {
		return "", os.ErrPermission
	}
	exe, x := installLocation()
	if x != nil {
		return "", x
	}
	sys, x := windows.GetSystemDirectory()
	if x != nil {
		return "", x
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// Windows PowerShell may use the OEM code page for redirected errors.
	// Send only the exception message in an ASCII envelope, never the script.
	script = "try {\n" + script + `
} catch {
 $message=[Text.Encoding]::UTF8.GetBytes($_.Exception.Message)
 Write-Output ('WCDOG_ERROR='+[Convert]::ToBase64String($message))
 exit 1
}`
	cmd := exec.CommandContext(ctx, filepath.Join(sys, "WindowsPowerShell", "v1.0", "powershell.exe"), "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Dir = sys
	cmd.Env = append(os.Environ(), "WCDOG_LOGIN_ACTION="+action, "WCDOG_FIXED_PROGRAM="+exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	b, x := cmd.CombinedOutput()
	if x != nil {
		if ctx.Err() != nil {
			return "", errors.New("任务计划程序响应超时，请检查服务状态后刷新")
		}
		return "", taskFailure(b, x)
	}
	return strings.TrimSpace(string(b)), nil
}

func taskFailure(output []byte, cause error) error {
	_, encoded, found := strings.Cut(string(output), "WCDOG_ERROR=")
	if !found {
		return fmt.Errorf("无法执行 Windows 计划任务操作，请检查 PowerShell 和任务计划程序。%w", cause)
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil || len(data) == 0 {
		return fmt.Errorf("无法读取 Windows 计划任务错误。%w", cause)
	}
	msg := string(data)
	switch msg {
	case "missing-principal", "missing-trigger":
		return errors.New("计划任务缺少唯一的运行账号或登录触发账号。请核对当前账号的 WCDog 任务。")
	case "foreign-principal", "foreign-trigger":
		return errors.New("计划任务的账号与当前 Windows 账号不一致。请用设置守护的账号登录，勿覆盖其他账号的任务。")
	case "unmapped-principal", "unmapped-trigger":
		return errors.New("Windows 无法识别计划任务中的账号。请核对生产机本地账号及计算机名，勿直接复制其他电脑的计划任务。")
	}
	return fmt.Errorf("Windows 计划任务操作失败。%.400s", msg)
}

var startupEnabled, startupMismatch bool

func readStartup() error {
	exe, x := installLocation()
	if x != nil {
		return x
	}
	s, x := coreServiceHandle(windows.SERVICE_QUERY_CONFIG)
	if x != nil {
		return x
	}
	defer s.Close()
	cfg, x := coreInfo(s, exe)
	if x != nil {
		return x
	}
	state, x := loginTask("status")
	if x != nil {
		return x
	}
	if state != "on" && state != "off" {
		return errors.New("无法确认登录任务状态")
	}
	auto := cfg.StartType == mgr.StartAutomatic
	startupEnabled = auto && state == "on"
	startupMismatch = auto != (state == "on")
	return nil
}
func setStartup(on bool) error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return os.ErrPermission
	}
	exe, x := installLocation()
	if x != nil {
		return x
	}
	s, x := coreServiceHandle(windows.SERVICE_QUERY_CONFIG | windows.SERVICE_CHANGE_CONFIG | windows.SERVICE_START | windows.SERVICE_QUERY_STATUS)
	if x != nil {
		return x
	}
	defer s.Close()
	cfg, x := coreInfo(s, exe)
	if x != nil {
		return x
	}
	if on {
		if x = ensureRunning(s); x != nil {
			return x
		}
	}
	var result string
	x = changeStartup(on, cfg.StartType == mgr.StartAutomatic, func(v bool) error { return setCoreStart(s, v) }, func(v bool) error {
		op := "off"
		if v {
			op = "on"
		}
		var err error
		result, err = loginTask(op)
		return err
	})
	startupMismatch = true
	err := readStartup()
	if x != nil || err != nil {
		return errors.Join(x, err)
	}
	if startupMismatch || startupEnabled != on {
		return errors.New("开机服务与登录任务状态不一致，请重新核对")
	}
	if result == "next-login" {
		tell("登录任务已配置，下次登录后开始监测助手。", false)
	}
	return nil
}
