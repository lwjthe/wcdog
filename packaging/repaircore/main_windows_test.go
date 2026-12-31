package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPinnedUpgrade(t *testing.T) {
	web := strings.Repeat("b", 64)
	p, err := selectUpdate(startupFixed, "", web)
	if err != nil || p.source != "WCDog-Web.exe" || p.backup != "WCDog.before-web.exe" || p.digest != web || p.current {
		t.Fatal(p, err)
	}
	if p, err = selectUpdate(web, "", web); err != nil || !p.current {
		t.Fatal("already upgraded", p, err)
	}
	if p, err = selectUpdate(webBeforeLogin, "", web); err != nil || p.current || p.backup != "WCDog.before-login.exe" || p.digest != web {
		t.Fatal("upgrade must preserve both older backups", p, err)
	}
	if p, err = selectUpdate(webBeforeSmoothing, "", web); err != nil || p.current || p.backup != "WCDog.before-smoothing.exe" || p.digest != web {
		t.Fatal("UI upgrade must use a separate backup", p, err)
	}
	if p, err = selectUpdate(webBeforeTaskIdentity, "", web); err != nil || p.current || p.backup != "WCDog.before-task-identity.exe" || p.source != "WCDog-Web.exe" || p.digest != web {
		t.Fatal("task identity hotfix", p, err)
	}
	for _, bad := range [][3]string{
		{previous, "", web}, {strings.Repeat("a", 64), "", web},
		{"", "", web}, {startupFixed, "", ""}, {startupFixed, "", "short"},
		{startupFixed, startupFixed, web}, {startupFixed, "", strings.Repeat("x", 64)},
	} {
		if _, err := selectUpdate(bad[0], bad[1], bad[2]); err == nil {
			t.Fatal("accepted unexpected build", bad)
		}
	}
	p, err = selectUpdate(previous, startupFixed, "")
	if err != nil || p.source != "WCDog-fixed.exe" || p.backup != "WCDog.before-fix.exe" || p.digest != startupFixed || p.current {
		t.Fatal("original repair path", p, err)
	}
}

type fakeCore struct {
	running, fail bool
	stops         int
}

func (f *fakeCore) start() error { f.running = true; return nil }
func (f *fakeCore) stop() error  { f.running = false; f.stops++; return nil }
func (f *fakeCore) verify() error {
	if f.fail {
		return errors.New("failed read")
	}
	return nil
}
func TestReplace(t *testing.T) {
	for _, fail := range []bool{false, true} {
		dir := t.TempDir()
		dst, src, bak := filepath.Join(dir, "installed"), filepath.Join(dir, "fixed"), filepath.Join(dir, "backup")
		for p, body := range map[string]string{dst: "old", src: "new"} {
			if err := os.WriteFile(p, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
		}
		old := hashFile(dst)
		fresh := hashFile(src)
		if _, err := stage(dir, src, old); err == nil {
			t.Fatal("wrong hash accepted")
		}
		tmp, err := stage(dir, src, fresh)
		if err != nil {
			t.Fatal(err)
		}
		s := &fakeCore{running: true, fail: fail}
		if err = replace(s, dst, tmp, bak); (err != nil) != fail || !s.running {
			t.Fatal(err)
		}
		if fail {
			if hashFile(dst) != old || s.stops != 2 {
				t.Fatal("rollback")
			}
		} else {
			if hashFile(dst) != fresh || hashFile(bak) != old {
				t.Fatal("replacement")
			}
			if replace(s, dst, tmp, bak) == nil || s.stops != 1 {
				t.Fatal("damaged backup")
			}
		}
	}
}
