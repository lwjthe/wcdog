package center

import (
	"crypto/rand"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
	"wcdog/internal/fleet"
)

func TestCodeSurvivesCenterRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "center.db")
	startCenter := func() (*browser, func()) {
		s, e := Open(path, true)
		if e != nil {
			t.Fatal(e)
		}
		ts := httptest.NewServer(s.Handler(http.NotFoundHandler()))
		jar, _ := cookiejar.New(nil)
		return &browser{t, s, &http.Client{Jar: jar, Timeout: 4 * time.Second}, ts.URL, ""}, func() { ts.Close(); s.Close() }
	}
	b, stop := startCenter()
	b.init()
	code := b.code()
	old := rand.Text()
	if _, e := b.db.Exec("INSERT INTO codes VALUES (?,?)", hash(old), time.Now().Unix()+600); e != nil {
		t.Fatal(e)
	}
	first, e := fleet.Bind(b.url, code, "A")
	if e != nil {
		t.Fatal(e)
	}
	stop()
	second, end := startCenter()
	defer end()
	another, e := fleet.Bind(second.url, code, "B")
	if e != nil || another.Device == first.Device {
		t.Fatal("permanent code after restart", e)
	}
	if _, e = fleet.Bind(second.url, old, "旧码"); e != nil {
		t.Fatal(e)
	}
	if _, e = fleet.Bind(second.url, old, "旧码重复"); e == nil {
		t.Fatal("old single use code became permanent")
	}
}
