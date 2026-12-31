package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/sys/windows"
	"wcdog/internal/fleet"
	"wcdog/internal/guard"
	"wcdog/internal/ipc"
)

func webWait(t *testing.T, fn func() bool) {
	t.Helper()
	until := time.Now().Add(7 * time.Second)
	for time.Now().Before(until) {
		if fn() {
			return
		}
		time.Sleep(45 * time.Millisecond)
	}
	t.Fatal("timed out waiting for integrated Web connection")
}
func demoWeb(t *testing.T) (string, chan fleet.Frame) {
	t.Helper()
	frames := make(chan fleet.Frame, 32)
	m := http.NewServeMux()
	m.HandleFunc("/api/pair", func(w http.ResponseWriter, r *http.Request) {
		var p fleet.Pair
		if json.NewDecoder(r.Body).Decode(&p) != nil || p.Code != "fixture-code" || p.Name != "工作电脑" || p.Key == "" {
			w.WriteHeader(403)
			return
		}
		json.NewEncoder(w).Encode(fleet.Identity{Device: "fixture-device"})
	})
	m.HandleFunc("/device/ws", func(w http.ResponseWriter, r *http.Request) {
		var u websocket.Upgrader
		ws, err := u.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		for {
			var f fleet.Frame
			if ws.ReadJSON(&f) != nil {
				return
			}
			frames <- f
			if ws.WriteJSON(fleet.Reply{}) != nil {
				return
			}
		}
	})
	s := httptest.NewServer(m)
	t.Cleanup(s.Close)
	return s.URL, frames
}
func TestWebWorkerHandoff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "web-link.dat")
	url, _ := demoWeb(t)
	c := config{Credentials: fleet.Credentials{Address: url, Device: "demo", Key: "fixture"}, Name: "工作电脑"}
	w := startWeb(path, nil, false, "")
	defer w.close()
	webWait(t, func() bool { return w.status() == "未绑定" })
	if e := save(path, c); e != nil {
		t.Fatal(e)
	}
	webWait(t, func() bool { return w.status() == "已连接" })
	ui := startWeb(path, nil, true, "")
	webWait(t, func() bool { return ui.status() == "已连接" && w.status() == "由管理窗口连接" })
	ui.close()
	webWait(t, func() bool { return w.status() == "已连接" })
	if e := os.Remove(path); e != nil {
		t.Fatal(e)
	}
	webWait(t, func() bool { return w.status() == "未绑定" })
}
func TestWebDesktopForm(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LOCALAPPDATA", dir)
	path := filepath.Join(dir, "WCDog", "web-link.dat")
	if webPath() != path {
		t.Skip("requires a standard desktop account")
	}
	if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	url, frames := demoWeb(t)
	c, e := ipc.New(filepath.Join(dir, "test.db"), false)
	if e != nil {
		t.Fatal(e)
	}
	s, e := ipc.Listen(c)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	worker := startWeb(path, map[string]ipc.Client{"桌面": c}, false, "")
	defer worker.close()
	s.WebStatus = worker.status
	go s.Serve()
	original, oldWindow, oldControls, oldPage, oldTargets, oldUI := engine, win, controls, page, targets, webUI
	oldDPI, oldW, oldH := dpi, width, height
	oldWatch := agentWatch
	defer func() {
		if agentWatch.handle != 0 && agentWatch.handle != oldWatch.handle {
			windows.CloseHandle(agentWatch.handle)
		}
		agentWatch = oldWatch
		engine, win, controls, page, targets, webUI = original, oldWindow, oldControls, oldPage, oldTargets, oldUI
		dpi, width, height = oldDPI, oldW, oldH
	}()
	// A bare cmd.exe can already be running in the test session.
	raw := guard.Config{Path: filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), Args: "/d /c echo wcdog-form-test", Mode: guard.Monitor}
	review, e := guard.Resolve(raw)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = c.AddReviewed(raw, review); e != nil {
		t.Fatal(e)
	}
	engine = c
	dpi = 96
	width = 820
	height = 475
	controls = map[int]uintptr{}
	kind := utf("STATIC")
	win = api("CreateWindowExW", 0, ptr(kind), 0, 0x80000000, 0, 0, 820, 475, 0, 0, 0, 0)
	runtime.KeepAlive(kind)
	if win == 0 {
		t.Fatal("hidden form")
	}
	defer api("DestroyWindow", win)
	initWebUI()
	if controls[9] == 0 || controls[502] == 0 {
		t.Fatal("missing controls")
	}
	command(9, 0)
	if page != 9 || len(webUI.choices) != 1 || webUI.choices[0].level != 1 {
		t.Fatal("unexpected initial authorization")
	}
	setText(controls[501], url)
	setText(controls[502], "fixture-code")
	setText(controls[503], "工作电脑")
	command(508, 0)
	webWait(t, func() bool { refresh(false); return webUI.status == "已连接" && webUI.pending == nil })
	if textOf(controls[502]) != "" || textOf(controls[508]) != "保存授权" {
		t.Fatal("did not clear enrollment secret")
	}
	saved, e := os.ReadFile(path)
	if e != nil || strings.Contains(string(saved), "fixture-code") {
		t.Fatal("credential storage")
	}
	receive := func() fleet.Frame {
		select {
		case f := <-frames:
			return f
		case <-time.After(5 * time.Second):
			t.Fatal("no frame")
		}
		return fleet.Frame{}
	}
	if f := receive(); len(f.Targets) != 1 || f.Targets[0].Writable {
		t.Fatal("initial snapshot")
	}
	command(505, 0)
	command(508, 0)
	if f := receive(); len(f.Targets) != 0 {
		t.Fatal("hidden target uploaded")
	}
	change(1)
	if worker.status() != "已连接" || webUI.local != nil {
		t.Fatal("connection depends on window")
	}
	if e = os.Remove(path); e != nil {
		t.Fatal(e)
	}
	webWait(t, func() bool { return worker.status() == "未绑定" })
}
