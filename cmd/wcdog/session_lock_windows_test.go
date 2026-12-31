package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"
)

func TestLockConsoleSession(t *testing.T) {
	for _, tc := range []struct {
		session, console uint32
		failures, calls  int
		failed           bool
	}{{0, 0, 0, 0, false}, {3, 2, 0, 0, false}, {1, 1, 0, 1, false}, {1, 1, 2, 3, false}, {1, 1, 5, 5, true}, {1, ^uint32(0), 0, 0, true}} {
		calls := 0
		err := lockConsole(tc.session, func() uint32 { return tc.console }, func() error {
			calls++
			if calls <= tc.failures {
				return errors.New("desktop not ready")
			}
			return nil
		}, func(time.Duration) {})
		if calls != tc.calls || (err != nil) != tc.failed {
			t.Fatal(tc, calls, err)
		}
	}
}

func TestLockTaskPreview(t *testing.T) {
	if strings.Contains(lockTaskScript, ".Run(") || strings.Contains(lockTaskScript, "--login'") || !strings.Contains(lockTaskScript, "'--lock-on-login'") || !strings.Contains(lockTaskScript, "$tr.UserId=$sid") {
		t.Fatal("lock must only run at sign-in")
	}
	actual, err := runTaskScript(lockTaskScript, "preview")
	if err != nil || actual != "valid" {
		t.Fatal(actual, err)
	}
	if _, err = readLockTask(); err != nil {
		t.Fatal(err)
	}
}

func TestLockSettingsSafety(t *testing.T) {
	if err := saveLockTask(12); err == nil {
		t.Fatal("invalid delay")
	}
	for _, s := range []autoLoginState{{enabled: true}, {err: errors.New("unknown")}, {enabled: true, account: "another"}} {
		if canRemoveLock(s) == nil {
			t.Fatal("would remove login protection")
		}
	}
	if canRemoveLock(autoLoginState{}) != nil {
		t.Fatal("off")
	}
	if !(autoLoginState{enabled: true, current: `PC\Alice`, account: `pc\alice`}).matches() {
		t.Fatal("case insensitive")
	}
	if (autoLoginState{enabled: true, current: `PC\Alice`, account: `DOMAIN\Alice`}).matches() {
		t.Fatal("wrong account")
	}
	if (autoLoginState{enabled: true}).matches() {
		t.Fatal("unknown user")
	}
	for _, d := range lockOptions {
		if d.String() == lockUnknown.String() {
			t.Fatal("invalid lock option", d)
		}
	}
	if s := readAutoLogin(); s.err != nil && !errors.Is(s.err, registry.ErrUnexpectedType) {
		t.Fatal(s.err)
	}
}

func TestStartupForm(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	oldWin, oldControls, oldPage, oldEngine, oldUI := win, controls, page, engine, startupUI
	oldW, oldH, oldDPI := width, height, dpi
	defer func() {
		win, controls, page, engine, startupUI = oldWin, oldControls, oldPage, oldEngine, oldUI
		width, height, dpi = oldW, oldH, oldDPI
	}()
	for _, dimens := range [][3]int{{820, 475, 96}, {820, 475, 144}, {1086, 686, 96}} {
		width, height, dpi = dimens[0], dimens[1], dimens[2]
		page = 8
		controls = map[int]uintptr{}
		kind := utf("STATIC")
		win = api("CreateWindowExW", 0, ptr(kind), 0, 0x80000000, 0, 0, dim(width), dim(height), 0, 0, 0, 0)
		runtime.KeepAlive(kind)
		if win == 0 {
			t.Fatal("hidden form")
		}
		defer api("DestroyWindow", win)
		button(8, "开机自启", width-151, 12, 138)
		initStartupUI()
		for i := 601; i <= 608; i++ {
			if controls[i] == 0 {
				t.Fatal("missing button", i)
			}
		}
		if bootRow(3)+7+43 > height-60 {
			t.Fatal("safety message clipped", dimens)
		}
		if send(controls[602], 0x146, 0, 0) != uintptr(len(lockOptions)) {
			t.Fatal("lock options")
		}
		engine.Combined = true
		startupUI.delay = 0
		startupUI.account = autoLoginState{current: "PC\\test"}
		startupUI.pending = nil
		updateStartupButtons()
		for _, id := range []int{602, 603, 604, 605, 606} {
			if api("IsWindowEnabled", controls[id]) == 0 {
				t.Fatal("missing access", id)
			}
		}
		startupUI.pending = &toolRun{}
		updateStartupButtons()
		for _, id := range []int{601, 602, 603, 604, 605, 606, 607} {
			if api("IsWindowEnabled", controls[id]) != 0 {
				t.Fatal("concurrent edits", id)
			}
		}
	}
}
func TestRejectUntrustedTool(t *testing.T) {
	for _, name := range []string{"Autologon64.exe", "Autologon.exe", "../Autologon64.exe"} {
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		f.Write([]byte("untrusted"))
		if err = w.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err = unpackTool(buf.Bytes()); err == nil {
			t.Fatal("accepted untrusted tool", name)
		}
	}
	if _, err := readTool(strings.NewReader(strings.Repeat("X", autologonMax+1))); err == nil {
		t.Fatal("unbounded file")
	}
}
func TestMicrosoftToolFixture(t *testing.T) {
	dir := os.Getenv("WCDOG_AUTOLOGON_FIXTURE")
	if dir == "" {
		t.Skip("optional signed Microsoft archive, never executed")
	}
	b, err := os.ReadFile(filepath.Join(dir, "Autologon.zip"))
	if err != nil {
		t.Fatal(err)
	}
	checked, err := unpackTool(b)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "Autologon64.exe")
	if err = os.WriteFile(file, checked, 0600); err != nil {
		t.Fatal(err)
	}
	if err = verifyTool(file); err != nil {
		t.Fatal(err)
	}
	checked[len(checked)/2] ^= 1
	if err = os.WriteFile(file, checked, 0600); err != nil {
		t.Fatal(err)
	}
	if err = verifyTool(file); err == nil {
		t.Fatal("tamper check")
	}
}
