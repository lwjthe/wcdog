package main

import (
	"errors"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"wcdog/internal/guard"
)

func TestAutoRouting(t *testing.T) {
	sys, x := windows.GetSystemDirectory()
	if x != nil {
		t.Fatal(x)
	}
	for _, tc := range []struct {
		c  guard.Config
		bg bool
	}{
		{guard.Config{Path: filepath.Join(sys, "cmd.exe")}, true},
		{guard.Config{Path: filepath.Join(sys, "notepad.exe")}, false},
		{guard.Config{Path: "missing.exe"}, false},
		{guard.Config{Service: "EventLog"}, true},
		{guard.Config{Path: filepath.Join(sys, "cmd.exe"), Source: "run.lnk"}, true},
	} {
		if backgroundHint(tc.c) != tc.bg {
			t.Error(tc.c)
		}
		if wantBackground(tc.c, 0, false) || !wantBackground(tc.c, 2, true) || wantBackground(tc.c, 1, true) {
			t.Fatal("routing override")
		}
	}
}
func TestStartupTransaction(t *testing.T) {
	fail := errors.New("task not writable")
	for _, enable := range []bool{true, false} {
		state := !enable
		set := func(on bool) error { state = on; return nil }
		err := changeStartup(enable, !enable, set, func(bool) error { return fail })
		if !errors.Is(err, fail) || state == enable {
			t.Fatal("did not restore service", err, state)
		}
		if err = changeStartup(enable, !enable, set, func(on bool) error {
			if on != enable {
				t.Fatal("wrong login state")
			}
			return nil
		}); err != nil || state != enable {
			t.Fatal(err)
		}
	}
}
func TestStartupIdentity(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "WCDog.exe")
	cfg := serviceConfig()
	cfg.BinaryPathName = serviceCommand(exe)
	if !ownedCore(cfg, exe) || ownedCore(mgr.Config{BinaryPathName: cfg.BinaryPathName}, exe) || ownedCore(cfg, exe+"x") {
		t.Fatal("foreign service")
	}
	if !strings.Contains(taskScript, "--login") || !strings.Contains(taskScript, "$d.Principal.LogonType=3") || !strings.Contains(taskScript, "$d.Principal.RunLevel=0") || strings.Contains(taskScript, "Bypass") {
		t.Fatal("task not limited")
	}
}
func TestTaskReadOnly(t *testing.T) {
	state, x := loginTask("status")
	if x != nil {
		t.Fatal(x)
	}
	if state != "off" && state != "on" {
		t.Fatalf("invalid state %q", state)
	}
	out, x := loginTask("preview")
	if x != nil || out != "valid" {
		t.Fatal(out, x)
	}
}
func TestCopyProgram(t *testing.T) {
	d := t.TempDir()
	src := filepath.Join(d, "portable.exe")
	dest := filepath.Join(d, "WCDog.exe")
	if err := os.WriteFile(src, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := copyNewProgram(src, dest); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(src, []byte("other"), 0600)
	if copyNewProgram(src, dest) == nil {
		t.Fatal("overwrote installed program")
	}
	if b, _ := os.ReadFile(dest); string(b) != "new" {
		t.Fatal("program changed")
	}
}
