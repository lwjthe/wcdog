package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"golang.org/x/sys/windows"
)

// Use a separate logon trigger. The desktop supervisor can also start on
// demand or after a crash, neither of which should lock a working session.
const lockTaskScript = schedulerSession + `
$name='WCDog-Lock-'+$sid
$description='WCDog interactive logon lock v1'
` + findTask + `
function Resolve-SidValue($value) {
 if($value -eq $sid){return $sid}
 return ([Security.Principal.NTAccount]::new($value)).Translate([Security.Principal.SecurityIdentifier]).Value
}
function Read-LockDelay($d) {
 if($d.RegistrationInfo.Description -cne $description -or $d.Actions.Count -ne 1 -or $d.Triggers.Count -ne 1){throw 'Unrecognized WCDog lock task'}
 $a=$d.Actions.Item(1)
 $tr=$d.Triggers.Item(1)
 if($a.Type -ne 0 -or $a.Path -ne $exe -or $a.Arguments -cne '--lock-on-login' -or $a.WorkingDirectory){throw 'Unexpected lock action'}
 if($tr.Type -ne 9 -or !$tr.Enabled -or $tr.Repetition.Interval -or $tr.StartBoundary -or $tr.EndBoundary){throw 'Unexpected lock trigger'}
 if($d.Principal.LogonType -ne 3 -or $d.Principal.RunLevel -ne 0 -or (Resolve-SidValue $d.Principal.UserId) -ne $sid -or (Resolve-SidValue $tr.UserId) -ne $sid){throw 'Unexpected lock account'}
 if($d.Settings.AllowDemandStart -or $d.Settings.RestartCount -ne 0 -or $d.Settings.StartWhenAvailable -or $d.Settings.RunOnlyIfIdle -or $d.Settings.RunOnlyIfNetworkAvailable -or $d.Settings.DisallowStartIfOnBatteries -or $d.Settings.StopIfGoingOnBatteries){throw 'Unexpected lock conditions'}
 switch ([string]$tr.Delay) {
  '' {return '0'}
  'PT0S' {return '0'}
  'PT5S' {return '5'}
  'PT10S' {return '10'}
  default {throw 'Unexpected lock delay'}
 }
}
function New-LockDefinition($seconds) {
 $d=$sch.NewTask(0)
 $d.RegistrationInfo.Description=$description
 $d.Principal.UserId=$sid
 $d.Principal.LogonType=3
 $d.Principal.RunLevel=0
 $tr=$d.Triggers.Create(9)
 $tr.UserId=$sid
 $tr.Enabled=$true
 if($seconds -ne '0'){$tr.Delay='PT'+$seconds+'S'}
 $a=$d.Actions.Create(0)
 $a.Path=$exe
 $a.Arguments='--lock-on-login'
 $d.Settings.ExecutionTimeLimit='PT1M'
 $d.Settings.DisallowStartIfOnBatteries=$false
 $d.Settings.StopIfGoingOnBatteries=$false
 $d.Settings.AllowDemandStart=$false
 $d.Settings.StartWhenAvailable=$false
 return $d
}
if($op -eq 'preview'){
 foreach($seconds in '0','5','10'){
  $d=New-LockDefinition $seconds
  $copy=$sch.NewTask(0)
  $copy.XmlText=$d.XmlText
  if((Read-LockDelay $copy) -ne $seconds){throw 'Bad lock definition'}
  $copy.Actions.Item(1).Arguments='--unexpected'
  $rejected=$false
  try{$null=Read-LockDelay $copy}catch{$rejected=$true}
  if(!$rejected){throw 'Accepted a foreign action'}
 }
 'valid'
 exit 0
}
$state='off'
if($null -ne $t){
 $state=Read-LockDelay $t.Definition
 if(!$t.Enabled){$state='disabled'}
}
if($op -eq 'status'){$state; exit 0}
if($op -eq 'off'){
 if($null -ne $t){$root.DeleteTask($name,0)}
 'off'
 exit 0
}
if($op -notin '0','5','10'){throw 'Unsupported lock delay'}
$d=New-LockDefinition $op
if((Read-LockDelay $d) -ne $op){throw 'Invalid lock task'}
$mode=2
if($null -ne $t){$mode=4}
$result=$root.RegisterTaskDefinition($name,$d,$mode,$sid,$null,3)
if(!$result.Enabled -or (Read-LockDelay $result.Definition) -ne $op){throw 'Could not verify saved task'}
$op
`

type lockDelay int

const (
	lockUnknown lockDelay = -2
	lockOff     lockDelay = -1
)

var lockOptions = []lockDelay{lockOff, 0, 5, 10}

func (d lockDelay) String() string {
	switch d {
	case lockOff:
		return "关闭"
	case 0:
		return "立即锁屏"
	case 5, 10:
		return fmt.Sprintf("%d 秒后锁屏", int(d))
	default:
		return "待核对"
	}
}

func readLockTask() (lockDelay, error) {
	v, err := runTaskScript(lockTaskScript, "status")
	if err != nil {
		return lockUnknown, err
	}
	switch v {
	case "off", "disabled":
		return lockOff, nil
	case "0", "5", "10":
		n, _ := strconv.Atoi(v)
		return lockDelay(n), nil
	default:
		return lockUnknown, errors.New("无法确认登录锁屏任务")
	}
}

func saveLockTask(d lockDelay) error {
	op := strconv.Itoa(int(d))
	switch d {
	case lockOff:
		if err := canRemoveLock(readAutoLogin()); err != nil {
			return err
		}
		op = "off"
	case 0, 5, 10:
		dst, err := installLocation()
		if err != nil {
			return err
		}
		src, err := os.Executable()
		if err != nil {
			return err
		}
		if !identicalProgram(src, dst) {
			return errors.New("请先更新安装目录中的 WCDog 再设置锁屏")
		}
	default:
		return errors.New("请选择有效的锁屏延迟")
	}
	if _, err := runTaskScript(lockTaskScript, op); err != nil {
		return err
	}
	got, err := readLockTask()
	if err != nil {
		return err
	}
	if got != d {
		return errors.New("未能核实锁屏计划，请刷新状态")
	}
	return nil
}

// Never silently remove the lock while Windows may still be signing in.
func canRemoveLock(s autoLoginState) error {
	if s.err != nil {
		return fmt.Errorf("无法确定自动登录状态，已保留锁屏任务。%w", s.err)
	}
	if s.enabled {
		return errors.New("Windows 自动登录仍处于开启状态。请先在 Autologon 中点 Disable，再关闭登录锁屏。")
	}
	return nil
}

func removeLockAtUninstall() error {
	v, err := runTaskScript(lockTaskScript, "status")
	if err != nil || v == "off" {
		return err
	}
	return saveLockTask(lockOff)
}

func requestLock() error {
	ok, _, err := user.NewProc("LockWorkStation").Call()
	if ok == 0 {
		return fmt.Errorf("Windows 未接受锁屏请求。%w", err)
	}
	return nil
}

func lockAtLogin() error {
	if len(os.Args) != 2 || windows.GetCurrentProcessToken().IsElevated() {
		return os.ErrPermission
	}
	var session uint32
	if err := windows.ProcessIdToSessionId(uint32(os.Getpid()), &session); err != nil {
		return err
	}
	return lockConsole(session, windows.WTSGetActiveConsoleSessionId, requestLock, time.Sleep)
}

func lockConsole(session uint32, active func() uint32, lock func() error, sleep func(time.Duration)) error {
	// Only the interactive console is in scope. An RDP sign-in must not
	// disrupt a remote operator, and service sessions have no desktop.
	if session == 0 {
		return nil
	}
	var err error
	for i := 0; i < 5; i++ {
		switch active() {
		case ^uint32(0):
			err = errors.New("本机桌面会话尚未就绪")
		case session:
			if err = lock(); err == nil {
				return nil
			}
		default:
			return nil
		}
		if i < 4 {
			sleep(300 * time.Millisecond)
		}
	}
	return err
}
