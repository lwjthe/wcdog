package probe

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestProbeOnly(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer s.Close()
	p := Probe{Kind: "HTTP", Endpoint: s.URL}
	for i := 0; i < 3; i++ {
		r := p.Check(context.Background())
		if r.Restart || r.Alert != (i == 2) {
			t.Fatal(r)
		}
	}
}
func TestHeartbeatIsDirectory(t *testing.T) {
	p := Probe{Kind: "文件", Endpoint: t.TempDir(), MaxAge: time.Minute}
	for range 4 {
		r := p.Check(context.Background())
		if r.Alert || !r.Unavailable {
			t.Fatal(r)
		}
	}
}
func TestFreshFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "heartbeat")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	p := Probe{Kind: "文件", Endpoint: path, MaxAge: time.Minute}
	if r := p.Check(context.Background()); !r.OK {
		t.Fatal(r)
	}
}
