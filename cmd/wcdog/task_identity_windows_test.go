package main

import (
	"errors"
	"strings"
	"testing"
)

func TestTaskAccountForms(t *testing.T) {
	// Use a synthetic local account, including non-ASCII letters. No account
	// with this name needs to exist, and no task is registered.
	script := schedulerSession + `
$short='WCDog-'+[char]0x5de5+[char]0x4f5c
$identity=[pscustomobject]@{Name=([Environment]::MachineName+'\'+$short)}
foreach ($value in @($sid,$short,('.\'+$short),$identity.Name,$identity.Name.ToUpperInvariant())){
 Assert-TaskUser $value 'principal'
 Assert-TaskUser $value 'trigger'
}
function Check-Rejected($principal,$trigger,$expect){
 $xml='<Task xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task"><Principals><Principal><UserId>'+$principal+'</UserId></Principal></Principals><Triggers><LogonTrigger><UserId>'+$trigger+'</UserId></LogonTrigger></Triggers></Task>'
 try{Assert-TaskAccounts $xml}catch{if($_.Exception.Message -eq $expect){return};throw}
 throw 'accepted a different account'
}
Check-Rejected 'S-1-5-19' $sid 'foreign-principal'
Check-Rejected $sid 'S-1-5-19' 'foreign-trigger'
Check-Rejected $sid '' 'missing-trigger'
Check-Rejected '' $sid 'missing-principal'
Check-Rejected ($sid+'</UserId><UserId>'+$sid) $sid 'missing-principal'
Check-Rejected '.\WCDog_unmapped_9481' $sid 'unmapped-principal'
'valid'
`
	if got, err := runTaskScript(script, "preview"); err != nil || got != "valid" {
		t.Fatal(got, err)
	}
}

func TestTaskFailureEncoding(t *testing.T) {
	for _, tc := range []struct{ code, want string }{
		{"unmapped-trigger", "无法识别"},
		{"foreign-principal", "账号不一致"},
		{"missing-trigger", "缺少唯一"},
		{"磁盘写入失败", "磁盘写入失败"},
	} {
		_, err := runTaskScript("throw '"+tc.code+"'", "preview")
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "exit status") {
			t.Fatalf("%s: %v", tc.code, err)
		}
	}
	if err := taskFailure([]byte{0x81, 0x82}, errors.New("exit status 1")); strings.Contains(err.Error(), "\ufffd") {
		t.Fatal("printed raw OEM error", err)
	}
}

// Give the production status scripts a task with a valid registration and an
// unresolvable COM display name. No task is registered or executed.
func TestRegisteredIdentityBeforeDisplayName(t *testing.T) {
	for _, tc := range []struct{ label, script, description, arg, want string }{
		{"login", taskScript, "WCDog desktop recovery v1", "--login", "on"},
		{"lock", lockTaskScript, "WCDog interactive logon lock v1", "--lock-on-login", "0"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			fixture := `
$d=$sch.NewTask(0)
$d.RegistrationInfo.Description='` + tc.description + `'
$d.Principal.UserId=$sid
$d.Principal.LogonType=3
$d.Principal.RunLevel=0
$tr=$d.Triggers.Create(9)
$tr.UserId=$sid
$tr.Enabled=$true
$a=$d.Actions.Create(0)
$a.Path=$exe
$a.Arguments='` + tc.arg + `'
$d.Settings.AllowDemandStart=$false
$d.Settings.StopIfGoingOnBatteries=$false
$d.Settings.DisallowStartIfOnBatteries=$false
$display=[pscustomobject]@{UserId='WCDog_unmapped_9481';LogonType=3;RunLevel=0}
$def=[pscustomobject]@{Principal=$display;RegistrationInfo=$d.RegistrationInfo;Triggers=$d.Triggers;Actions=$d.Actions;Settings=$d.Settings}
$t=[pscustomobject]@{Enabled=$true;Definition=$def;Xml=$d.XmlText}
`
			script := strings.Replace(tc.script, findTask, fixture, 1)
			if script == tc.script {
				t.Fatal("missing fixture hook")
			}
			got, err := runTaskScript(script, "status")
			if err != nil || got != tc.want {
				t.Fatal(got, err)
			}
		})
	}
}
