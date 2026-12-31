package guard

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func fixture(t *testing.T, name, body string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "测试 space")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}
func TestResolveTypes(t *testing.T) {
	for _, tt := range []struct{ ext, exe, flag string }{{".BAT", "cmd.exe", "/c"}, {".cmd", "cmd.exe", "/c"}, {".py", "python.exe", ""}, {".jar", "java.exe", "-jar"}, {".js", "node.exe", ""}, {".ps1", "powershell.exe", "-File"}} {
		t.Run(tt.ext, func(t *testing.T) {
			src := fixture(t, "服务 程序"+tt.ext, "")
			bin := filepath.Join(t.TempDir(), tt.exe)
			if err := os.WriteFile(bin, []byte("stub"), 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", filepath.Dir(bin))
			t.Setenv("JAVA_HOME", "")
			t.Setenv("VIRTUAL_ENV", "")
			c, err := Resolve(Config{Path: src, Args: `"extra arg"`})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.EqualFold(filepath.Base(c.Path), tt.exe) || !strings.Contains(c.Args, tt.flag) || !strings.Contains(c.Args, src) || !strings.Contains(c.Args, `"extra arg"`) || c.Dir != filepath.Dir(src) || c.Name() != filepath.Base(src) {
				t.Fatal(c)
			}
		})
	}
}
func TestUnsafeBatchArguments(t *testing.T) {
	src := fixture(t, "test.cmd", "")
	for _, s := range []string{"ok & echo wrong", "%COMSPEC%", "x\r\ny"} {
		if _, err := Resolve(Config{Path: src, Args: s}); err == nil {
			t.Fatal(s)
		}
	}
}
func TestShortcut(t *testing.T) {
	path := fixture(t, "start.py", "pass")
	lnk := filepath.Join(filepath.Dir(path), "test.lnk")
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", `$s=(New-Object -ComObject WScript.Shell).CreateShortcut($env:TEST_LINK); $s.TargetPath=$env:TEST_TARGET; $s.WorkingDirectory=$env:TEST_DIR; $s.Arguments='--from-link'; $s.Save()`)
	cmd.Env = append(os.Environ(), "TEST_LINK="+lnk, "TEST_TARGET="+path, "TEST_DIR="+filepath.Dir(path))
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(b))
	}
	c, err := Resolve(Config{Path: lnk, Args: "foo"})
	if err != nil || !strings.Contains(c.Args, "--from-link foo") || !strings.Contains(c.Args, path) || c.Name() != "test.lnk" {
		t.Fatal(c, err)
	}
}
func TestSiblingScripts(t *testing.T) {
	e := create(t, filepath.Join(t.TempDir(), "guard.db"))
	src := fixture(t, "worker.py", `import sys,time,pathlib
f=pathlib.Path(sys.argv[1]); f.write_text('ready');
for _ in range(400):
 if not f.exists(): break
 time.sleep(.02)
`)
	other := filepath.Join(filepath.Dir(src), "other.py")
	body, _ := os.ReadFile(src)
	os.WriteFile(other, body, 0600)
	ids := []string{}
	for i, n := range []string{"one", "two", "three"} {
		file := src
		if i == 2 {
			file = other
		}
		id, err := e.Add(Config{Path: file, Args: n})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if _, err := e.Add(Config{Path: src, Args: `"one"`}); err == nil {
		t.Fatal("duplicate command")
	}
	for _, n := range []string{"one", "two", "three"} {
		await(t, func() bool { _, err := os.Stat(filepath.Join(filepath.Dir(src), n)); return err == nil })
	}
	for _, id := range ids {
		if err := e.Pause(id, true); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{"one", "two", "three"} {
		os.Remove(filepath.Join(filepath.Dir(src), n))
	}
	await(t, func() bool {
		for _, v := range e.Snapshot() {
			if v.PID != 0 {
				return false
			}
		}
		return true
	})
}
func TestActualScriptLaunch(t *testing.T) {
	for _, tt := range []struct{ file, content string }{{"a.bat", "@echo %~1>result.txt\r\n"}, {"b.cmd", "@echo %~1>result.txt\r\n"}, {"c.js", `require('fs').writeFileSync('result.txt',process.argv[2])`}, {"d.ps1", `[IO.File]::WriteAllText((Join-Path $PWD 'result.txt'), $args[0])`}} {
		t.Run(tt.file, func(t *testing.T) {
			if strings.HasSuffix(tt.file, "ps1") {
				ps, err := runtimePath("powershell.exe")
				if err != nil {
					t.Fatal(err)
				}
				policy, err := exec.Command(ps, "-NoProfile", "-NonInteractive", "-Command", policyQuery).Output()
				if err != nil {
					t.Fatal(err)
				}
				if strings.TrimSpace(string(policy)) == "Restricted" {
					if (Config{Path: ps, Args: "-File test.ps1"}).CheckPolicy() == nil {
						t.Fatal("expected Restricted policy to prevent launch")
					}
					t.Skip("local PowerShell policy blocks scripts")
				}
			}
			src := fixture(t, tt.file, tt.content)
			c, err := Resolve(Config{Path: src, Args: `"a b"`})
			if err != nil {
				t.Fatal(err)
			}
			p, err := launch(c)
			if err != nil {
				t.Fatal(err)
			}
			defer p.close()
			if r, _ := syscall.WaitForSingleObject(p.handle, 6000); r != 0 {
				t.Fatal("timeout")
			}
			b, err := os.ReadFile(filepath.Join(c.Dir, "result.txt"))
			if err != nil || strings.TrimSpace(string(b)) != "a b" {
				t.Fatal(string(b), err)
			}
		})
	}
}
func TestJavaLaunch(t *testing.T) {
	if _, err := exec.LookPath("javac.exe"); err != nil {
		t.Skip("no JDK")
	}
	src := fixture(t, "Sample.java", `class Sample {public static void main(String[] args) throws Exception { java.nio.file.Files.writeString(java.nio.file.Path.of("result.txt"),args[0]); }}`)
	dir := filepath.Dir(src)
	for _, args := range [][]string{{"javac.exe", "Sample.java"}, {"jar.exe", "cfe", "worker file.jar", "Sample", "Sample.class"}} {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(err, string(b))
		}
	}
	c, err := Resolve(Config{Path: filepath.Join(dir, "worker file.jar"), Args: `"ok jar"`})
	if err != nil {
		t.Fatal(err)
	}
	p, err := launch(c)
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	syscall.WaitForSingleObject(p.handle, 5000)
	b, err := os.ReadFile(filepath.Join(dir, "result.txt"))
	if err != nil || string(b) != "ok jar" {
		t.Fatal(err, string(b))
	}
}

func TestRestrictedScript(t *testing.T) {
	ps, err := runtimePath("powershell.exe")
	if err != nil {
		t.Fatal(err)
	}
	policy, err := exec.Command(ps, "-NoProfile", "-NonInteractive", "-Command", policyQuery).Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(policy)) != "Restricted" {
		t.Skip("requires Restricted policy")
	}
	src := fixture(t, "blocked.ps1", "exit 0")
	e := create(t, filepath.Join(t.TempDir(), "guard.db"))
	if _, err := e.Add(Config{Path: src}); err == nil || !strings.Contains(err.Error(), "Restricted") {
		t.Fatal("automatic launch accepted", err)
	}
	id, err := e.Add(Config{Path: src, Mode: Monitor})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Start(id); err == nil || e.Snapshot()[0].PID != 0 {
		t.Fatal("manual launch accepted")
	}
}
func TestSecretArguments(t *testing.T) {
	src := fixture(t, "test.cmd", "")
	for _, a := range []string{"--token=sample", `--password "sample"`, "--api-key test"} {
		if _, err := Resolve(Config{Path: src, Args: a}); err == nil || strings.Contains(err.Error(), "sample") {
			t.Fatal("unsafe arguments accepted or echoed")
		}
	}
}
