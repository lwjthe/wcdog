package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"golang.org/x/sys/windows"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"
	"wcdog/internal/fleet"
	"wcdog/internal/ipc"
)

func webPath() string {
	root := os.Getenv("LOCALAPPDATA")
	if windows.GetCurrentProcessToken().IsElevated() {
		dir, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
		if err != nil {
			return ""
		}
		root = dir
	}
	if !filepath.IsAbs(root) {
		return ""
	}
	return filepath.Join(root, "WCDog", "web-link.dat")
}
func decodeConfig(b []byte) (config, error) {
	var c config
	plain, e := protect(b, false)
	if e != nil {
		return c, e
	}
	if e = json.Unmarshal(plain, &c); e != nil {
		return c, e
	}
	if _, e = fleet.Address(c.Address); e != nil || c.Device == "" || c.Key == "" {
		return c, errors.New("绑定信息无效")
	}
	return c, nil
}
func readWeb(path string) (config, error) {
	b, e := os.ReadFile(path)
	if os.IsNotExist(e) {
		return config{}, nil
	}
	if e != nil {
		return config{}, e
	}
	return decodeConfig(b)
}
func webLock(path string) (windows.Handle, error) {
	h, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return 0, e
	}
	return windows.CreateFile(h, windows.GENERIC_WRITE, 0, nil, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
}

// The session agent normally owns the WebSocket. A confirmed administrator
// window can take over while the privileged background pipe is required.
// Exclusive handles also prevent a legacy connector from double-reporting.
type webWorker struct {
	path       string
	peers      map[string]ipc.Client
	foreground bool
	approved   string
	state      atomic.Value
	stop       context.CancelFunc
	done       chan struct{}
}

func (w *webWorker) status() string { return w.state.Load().(string) }
func (w *webWorker) close()         { w.stop(); <-w.done }
func startWeb(path string, peers map[string]ipc.Client, foreground bool, approved string) *webWorker {
	ctx, cancel := context.WithCancel(context.Background())
	w := &webWorker{path: path, peers: peers, foreground: foreground, approved: approved, stop: cancel, done: make(chan struct{})}
	w.state.Store("正在检查绑定")
	go w.run(ctx)
	return w
}
func (w *webWorker) run(ctx context.Context) {
	defer close(w.done)
	if w.path == "" {
		w.state.Store("无法定位本机配置")
		return
	}
	var foreground, lock windows.Handle
	var cancel context.CancelFunc
	var ended chan struct{}
	var loaded []byte
	release := func() {
		if cancel != nil {
			cancel()
			<-ended
			cancel = nil
		}
		if lock != 0 {
			windows.CloseHandle(lock)
			lock = 0
		}
		loaded = nil
	}
	defer func() {
		release()
		if foreground != 0 {
			windows.CloseHandle(foreground)
		}
	}()
	tick := time.NewTicker(800 * time.Millisecond)
	defer tick.Stop()
	poll := func() {
		data, err := os.ReadFile(w.path)
		if err != nil {
			release()
			if os.IsNotExist(err) {
				w.state.Store("未绑定")
			} else {
				w.state.Store("无法读取绑定信息")
			}
			return
		}
		if foreground == 0 {
			h, e := webLock(w.path + ".ui")
			if e != nil {
				release()
				w.state.Store("由管理窗口连接")
				return
			}
			if w.foreground {
				foreground = h
			} else {
				windows.CloseHandle(h)
			}
		}
		if lock != 0 && bytes.Equal(data, loaded) {
			return
		}
		release()
		c, e := decodeConfig(data)
		if e != nil {
			w.state.Store("凭证不可用，请解除本机绑定后重试")
			return
		}
		h, e := webLock(w.path + ".lock")
		if e != nil {
			w.state.Store("等待连接通道，请关闭旧连接器")
			return
		}
		lock = h
		loaded = data
		peers := map[string]ipc.Client{}
		for scope, p := range w.peers {
			if scope != "后台" || w.approved == fingerprint("ui", c) {
				peers[scope] = p
			}
		}
		a := &agent{config: c, peers: peers, stillAuthorized: func() bool {
			current, e := os.ReadFile(w.path)
			return e == nil && bytes.Equal(current, data)
		}}
		var sub context.Context
		sub, cancel = context.WithCancel(ctx)
		ended = make(chan struct{})
		w.state.Store("正在连接")
		go func(done chan struct{}) { defer close(done); w.connect(sub, a) }(ended)
	}
	poll()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			poll()
		}
	}
}
func (w *webWorker) connect(ctx context.Context, a *agent) {
	delay := time.Second
	for ctx.Err() == nil {
		err := a.Connect(ctx, a, 5*time.Second, func() { w.state.Store("已连接"); delay = time.Second })
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, fleet.ErrRevoked) {
			w.state.Store("设备已解绑，请清除本机绑定")
			return
		}
		w.state.Store("连接中断，正在自动重试")
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay + rand.N(delay/2)):
		}
		delay = min(delay*2, time.Minute)
	}
}
