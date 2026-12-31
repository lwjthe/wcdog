package center

import (
	"github.com/pquerna/otp/totp"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
	"wcdog/internal/fleet"
)

func TestOTP(t *testing.T) {
	b := start(t)
	path := filepath.Join(t.TempDir(), "admin.totp")
	if err := InitOTP(path, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := InitOTP(path, io.Discard); !os.IsExist(err) {
		t.Fatal("secret overwritten")
	}
	if err := b.LoadOTP(path); err != nil {
		t.Fatal(err)
	}
	base := time.Now()
	b.now = func() time.Time { return base }
	in := input{Password: "temporary-only-login"}
	b.post("setup", in, 401, nil)
	in.OTP, _ = totp.GenerateCode(b.otpSecret, base)
	b.post("setup", in, 200, nil)
	b.post("login", in, 401, nil)
	in.OTP, _ = totp.GenerateCode(b.otpSecret, base.Add(30*time.Second))
	b.post("login", in, 200, nil)
}
func TestObservationChanges(t *testing.T) {
	b := start(t)
	b.init()
	c, e := fleet.Bind(b.url, b.code(), "工作站")
	if e != nil {
		t.Fatal(e)
	}
	f := fleet.Frame{Snapshot: (&dummy{}).View()}
	f.Metrics.Memory = 98
	f.Metrics.FreeMB = 500
	for i := 0; i < 3; i++ {
		if i == 1 {
			f.Targets[0].Restarts = 3
			f.Targets[0].Health = "检测告警"
		}
		b.mu.Lock()
		_, e = b.sync(c.Device, "a", f, i == 0)
		b.mu.Unlock()
		if e != nil {
			t.Fatal(e)
		}
	}
	if d := b.read(); len(d.Alerts) != 4 {
		t.Fatalf("%+v", d.Alerts)
	}
}
