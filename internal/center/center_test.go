package center

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
	"wcdog/internal/fleet"
)

type browser struct {
	*testing.T
	*Center
	client     *http.Client
	url, token string
}

func start(t *testing.T) *browser {
	s, e := Open(filepath.Join(t.TempDir(), "test.db"), true)
	if e != nil {
		t.Fatal(e)
	}
	server := httptest.NewServer(s.Handler(http.NotFoundHandler()))
	t.Cleanup(func() { server.Close(); s.Close() })
	jar, _ := cookiejar.New(nil)
	return &browser{t, s, &http.Client{Jar: jar, Timeout: 5 * time.Second}, server.URL, ""}
}
func (b *browser) post(op string, in any, want int, out any) {
	b.Helper()
	raw, _ := json.Marshal(in)
	r, _ := http.NewRequest("POST", b.url+"/api/"+op, bytes.NewReader(raw))
	r.Header.Set("Origin", b.url)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-WCDog", b.token)
	resp, e := b.client.Do(r)
	if e != nil {
		b.Fatal(e)
	}
	defer resp.Body.Close()
	if resp.StatusCode != want {
		body, _ := io.ReadAll(resp.Body)
		b.Fatalf("%s got %d want %d: %s", op, resp.StatusCode, want, body)
	}
	if out != nil {
		if e = json.NewDecoder(resp.Body).Decode(out); e != nil {
			b.Fatal(e)
		}
	}
}
func (b *browser) init() {
	var s session
	b.post("setup", input{Password: "temporary-test-only"}, 200, &s)
	b.token = s.Token
}
func (b *browser) code() string    { var p fleet.Pair; b.post("code", input{}, 200, &p); return p.Code }
func (b *browser) read() Dashboard { var d Dashboard; b.post("dashboard", input{}, 200, &d); return d }
func (b *browser) await(fn func(Dashboard) bool) {
	b.Helper()
	end := time.Now().Add(4 * time.Second)
	for time.Now().Before(end) {
		if fn(b.read()) {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	b.Fatalf("timeout %+v", b.read())
}
func TestSessionAndCode(t *testing.T) {
	b := start(t)
	b.post("dashboard", input{}, 401, nil)
	b.init()
	b.post("setup", input{Password: "another-test-only"}, 403, nil)
	saved := b.token
	b.token = ""
	b.post("code", input{}, 401, nil)
	b.token = saved
	code := b.code()
	if _, e := fleet.Bind(b.url, code, "测试一"); e != nil {
		t.Fatal(e)
	}
	if _, e := fleet.Bind(b.url, code, "测试二"); e != nil {
		t.Fatal("permanent code could not be reused", e)
	}
	b.mu.Lock()
	base := time.Now()
	b.now = func() time.Time { return base.Add(365 * 24 * time.Hour) }
	b.mu.Unlock()
	if _, e := fleet.Bind(b.url, code, "延迟"); e != nil {
		t.Fatal("permanent code expired", e)
	}
	b.mu.Lock()
	b.now = time.Now
	b.mu.Unlock()
	b.post("logout", input{}, 401, nil)
	b.post("dashboard", input{}, 401, nil)
	b.post("login", input{Password: "incorrect-example"}, 401, nil)
	var s session
	b.post("login", input{Password: "temporary-test-only"}, 200, &s)
	b.token = s.Token
	if len(b.read().Devices) != 3 {
		t.Fatal("missing device")
	}
	var codes []map[string]any
	b.post("codes", input{}, 200, &codes)
	if len(codes) != 1 || codes[0]["Uses"] != float64(3) {
		t.Fatal("code list", codes)
	}
	b.post("revoke-code", input{Target: codes[0]["ID"].(string)}, 200, nil)
	if _, e := fleet.Bind(b.url, code, "撤销后"); e == nil {
		t.Fatal("revoked code accepted")
	}
	if len(b.read().Devices) != 3 {
		t.Fatal("revocation removed devices")
	}
	b.post("logout", input{}, 200, nil)
	b.post("dashboard", input{}, 401, nil)
	b.post("login", input{Password: "temporary-test-only"}, 200, &s)
	b.token = s.Token
	b.mu.Lock()
	b.now = func() time.Time { return base.Add(9 * time.Hour) }
	b.mu.Unlock()
	b.post("dashboard", input{}, 401, nil)
}

type dummy struct {
	hits     atomic.Int32
	writable bool
}

func (a *dummy) View() fleet.Snapshot {
	return fleet.Snapshot{Targets: []fleet.Target{{ID: "app", Version: "v1", Name: "作业", Writable: a.writable, Available: true, Paused: a.hits.Load() > 0}}, Metrics: fleet.Metrics{CPU: 22}}
}
func (a *dummy) Apply(c fleet.Command) fleet.Result {
	a.hits.Add(1)
	return fleet.Result{ID: c.ID, State: "已执行"}
}
func TestTwoClientsAndRevocation(t *testing.T) {
	b := start(t)
	b.init()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	one, two := &dummy{writable: true}, &dummy{}
	connect := func(name string, a *dummy) (fleet.Credentials, chan error) {
		c, e := fleet.Bind(b.url, b.code(), name)
		if e != nil {
			t.Fatal(e)
		}
		done := make(chan error, 1)
		go func() { done <- c.Connect(ctx, a, 30*time.Millisecond, func() {}) }()
		return c, done
	}
	c, done := connect("A", one)
	other, done2 := connect("B", two)
	b.await(func(d Dashboard) bool { return len(d.Devices) == 2 && d.Devices[0].Online && d.Devices[1].Online })
	in := input{Device: other.Device, Target: "app", Version: "v1", Action: "pause"}
	b.post("command", in, 409, nil)
	in.Device = c.Device
	in.Version = "old"
	b.post("command", in, 409, nil)
	in.Version = "v1"
	in.Action = "shell"
	b.post("command", in, 409, nil)
	in.Action = "pause"
	b.post("command", in, 200, nil)
	b.await(func(d Dashboard) bool { return d.Audit[0].State == "已执行" && d.Devices[0].Targets[0].Paused })
	if one.hits.Load() != 1 || two.hits.Load() != 0 {
		t.Fatal("wrong device or duplicate")
	}
	b.post("group", input{Device: c.Device, Group: "工作站"}, 200, nil)
	b.post("revoke", in, 200, nil)
	select {
	case e := <-done:
		if !errors.Is(e, fleet.ErrRevoked) {
			t.Fatal(e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("unbinding")
	}
	if e := c.Connect(ctx, one, time.Second, func() {}); !errors.Is(e, fleet.ErrRevoked) {
		t.Fatal(e)
	}
	cancel()
	<-done2
	b.await(func(d Dashboard) bool {
		return len(d.Devices) == 1 && !d.Devices[0].Online && len(d.Devices[0].Targets) == 1
	})
}
func TestNoReplayOrStaleCommand(t *testing.T) {
	b := start(t)
	b.init()
	c, e := fleet.Bind(b.url, b.code(), "A")
	if e != nil {
		t.Fatal(e)
	}
	f := fleet.Frame{Snapshot: (&dummy{writable: true}).View()}
	step := func(epoch string, first bool) *fleet.Command {
		b.mu.Lock()
		defer b.mu.Unlock()
		r, e := b.sync(c.Device, epoch, f, first)
		if e != nil {
			t.Fatal(e)
		}
		return r.Command
	}
	in := input{Device: c.Device, Target: "app", Version: "v1", Action: "pause"}
	b.post("command", in, 409, nil)
	step("one", true)
	b.post("command", in, 200, nil)
	if step("two", true) != nil || b.read().Audit[0].State != "已过期" {
		t.Fatal("replayed")
	}
	b.post("command", in, 200, nil)
	f.Targets[0].Version = "v2"
	if step("two", false) != nil || b.read().Audit[0].State != "已拒绝" {
		t.Fatal("stale")
	}
	in.Version = "v2"
	b.post("command", in, 200, nil)
	if step("two", false) == nil || step("two", false) != nil {
		t.Fatal("duplicate delivery")
	}
	step("three", true)
	if b.read().Audit[0].State != "结果未知" {
		t.Fatal("lost ack")
	}
	b.mu.Lock()
	base := time.Now()
	b.now = func() time.Time { return base.Add(61 * time.Second) }
	b.mu.Unlock()
	b.post("command", in, 409, nil)
}
func TestAddress(t *testing.T) {
	for _, u := range []string{"http://example.org", "http://localhost", "https://user:pass@example.org", "https://example.org/path"} {
		if _, e := fleet.Address(u); e == nil {
			t.Fatal(u)
		}
	}
	for _, u := range []string{"http://127.0.0.1:8787", "https://example.org:443/"} {
		if _, e := fleet.Address(u); e != nil {
			t.Fatal(e)
		}
	}
}
