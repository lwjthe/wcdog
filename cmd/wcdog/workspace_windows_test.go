package main

import (
	"testing"
	"wcdog/internal/guard"
)

func TestWorkspaceStates(t *testing.T) {
	v := guard.Target{ID: "instance", Config: guard.Config{Source: "Worker.py", Mode: guard.Monitor}, PID: 8124, Health: "进程稳定"}
	if label, _ := stateText(v); label != "运行中" || !matchesTarget(v, "worker", 2) || !matchesTarget(v, "8124", 0) || matchesTarget(v, "", 1) {
		t.Fatal("stable process incorrectly shown in warnings")
	}
	if report := describe(grant("桌面", v), v, "test"); report.Health != "进程稳定" {
		t.Fatal("healthy process incorrectly reported to center", report.Health)
	}
	v.Paused = true
	if !matchesTarget(v, "", 5) || !matchesTarget(v, "", 2) {
		t.Fatal("paused protection must preserve running state")
	}
	v.Paused = false
	v.PID = 0
	v.Health = ""
	v.Status = "等待手动启动"
	if !matchesTarget(v, "", 3) || matchesTarget(v, "", 4) {
		t.Fatal("manual start")
	}
	v.Status = "已退出 0x00000001"
	if matchesTarget(v, "", 3) || !matchesTarget(v, "", 4) {
		t.Fatal("exit")
	}
}
