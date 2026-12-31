package fleet

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"github.com/gorilla/websocket"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Credentials struct{ Address, Device, Key string }

func Address(raw string) (string, error) {
	u, e := url.Parse(strings.TrimSpace(raw))
	if e != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") ||
		(u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback())) {
		return "", errors.New("请输入 HTTPS 中心地址，仅本机可用 http://127.0.0.1:8787")
	}
	return u.Scheme + "://" + u.Host, nil
}
func Bind(raw, code, name string) (Credentials, error) {
	var c Credentials
	addr, e := Address(raw)
	if e != nil {
		return c, e
	}
	c.Address = addr
	c.Key = rand.Text() + rand.Text()
	b, _ := json.Marshal(Pair{Code: strings.TrimSpace(code), Name: name, Key: c.Key})
	client := http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Post(addr+"/api/pair", "application/json", bytes.NewReader(b))
	if e != nil {
		return c, e
	}
	defer resp.Body.Close()
	var a Identity
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&a) != nil || a.Device == "" {
		if resp.StatusCode == 429 {
			return c, errors.New("绑定过于频繁，请稍后再试")
		}
		return c, errors.New("绑定失败，请检查服务器地址、设备名及绑定码是否有效")
	}
	c.Device = a.Device
	return c, nil
}

type Agent interface {
	View() Snapshot
	Apply(Command) Result
}

var ErrRevoked = errors.New("设备已解绑或凭证失效")

func (c Credentials) Connect(ctx context.Context, a Agent, interval time.Duration, online func()) error {
	addr, err := Address(c.Address)
	if err != nil {
		return err
	}
	dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	ws, resp, e := dialer.DialContext(ctx, "ws"+strings.TrimPrefix(addr, "http")+"/device/ws", http.Header{"Authorization": {"Bearer " + c.Key}})
	if e != nil {
		if resp != nil && resp.StatusCode == 401 {
			return ErrRevoked
		}
		return e
	}
	defer ws.Close()
	stop := context.AfterFunc(ctx, func() { ws.Close() })
	defer stop()
	ws.SetReadLimit(8192)
	seen := map[string]int64{}
	var result Result
	for {
		f := Frame{Snapshot: a.View(), Result: result}
		ws.SetWriteDeadline(time.Now().Add(8 * time.Second))
		if e = ws.WriteJSON(f); e != nil {
			return e
		}
		ws.SetReadDeadline(time.Now().Add(12 * time.Second))
		var r Reply
		if e = ws.ReadJSON(&r); e != nil {
			return e
		}
		if r.Revoked {
			return ErrRevoked
		}
		online()
		result = Result{}
		if r.Command != nil {
			cmd := *r.Command
			now := time.Now()
			for id, until := range seen {
				if until <= now.Unix() {
					delete(seen, id)
				}
			}
			result = Result{cmd.ID, "已拒绝", "本机授权或状态已变化"}
			for _, t := range f.Targets {
				if cmd.Validate(c.Device, t, now) && seen[cmd.ID] == 0 && ctx.Err() == nil {
					seen[cmd.ID] = cmd.Expires
					result = a.Apply(cmd)
					break
				}
			}
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
}
