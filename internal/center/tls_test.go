package center

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"wcdog/internal/fleet"
)

func TestTrustedHTTPSAndWSS(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	init, e := Open(path, true)
	if e != nil {
		t.Fatal(e)
	}
	srv := httptest.NewServer(init.Handler(http.NotFoundHandler()))
	b := browser{T: t, Center: init, client: srv.Client(), url: srv.URL}
	b.init()
	srv.Close()
	init.Close()
	s, e := Open(path, false)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	h := s.Handler(http.NotFoundHandler())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "http://example.test/", nil))
	if w.Code != 403 {
		t.Fatal("plaintext accepted")
	}
	ts := httptest.NewTLSServer(h)
	defer ts.Close()
	tc := ts.Client()
	pair := fleet.Pair{Name: "安全测试设备", Code: rand.Text(), Key: rand.Text()}
	if _, e = s.db.Exec("INSERT INTO codes VALUES (?,?)", hash(pair.Code), time.Now().Unix()+600); e != nil {
		t.Fatal(e)
	}
	data, _ := json.Marshal(pair)
	resp, e := tc.Post(ts.URL+"/api/pair", "application/json", bytes.NewReader(data))
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
	d := websocket.Dialer{TLSClientConfig: tc.Transport.(*http.Transport).TLSClientConfig.Clone()}
	if d.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("expected verified TLS")
	}
	ws, _, e := d.Dial("wss"+strings.TrimPrefix(ts.URL, "https")+"/device/ws", http.Header{"Authorization": {"Bearer " + pair.Key}})
	if e != nil {
		t.Fatal(e)
	}
	defer ws.Close()
	ws.SetReadDeadline(time.Now().Add(3 * time.Second))
	if e = ws.WriteJSON(fleet.Frame{}); e != nil {
		t.Fatal(e)
	}
	var r fleet.Reply
	if e = ws.ReadJSON(&r); e != nil || r.Revoked {
		t.Fatal(e)
	}
}
