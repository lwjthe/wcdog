package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Only inspect the enabled flag and account. Microsoft Autologon owns the
// password prompt, credential storage and disabling automatic logon.
type autoLoginState struct {
	enabled bool
	account string
	current string
	err     error
}

func (s autoLoginState) matches() bool {
	return s.err == nil && s.enabled && s.current != "" && strings.EqualFold(s.current, s.account)
}
func readAutoLogin() (s autoLoginState) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		s.err = err
		return
	}
	name, domain, _, err := u.User.Sid.LookupAccount("")
	if err != nil {
		s.err = err
		return
	}
	s.current = domain + "\\" + name
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon`, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		s.err = err
		return
	}
	defer k.Close()
	flag, _, err := k.GetStringValue("AutoAdminLogon")
	switch {
	case errors.Is(err, registry.ErrNotExist):
		return
	case err != nil:
		s.err = err
		return
	case flag == "0":
		return
	case flag != "1":
		s.err = errors.New("Windows 自动登录标记无法识别")
		return
	}
	s.enabled = true
	user, _, err := k.GetStringValue("DefaultUserName")
	if err != nil || user == "" {
		return
	}
	d, _, _ := k.GetStringValue("DefaultDomainName")
	s.account = user
	if d != "" && !strings.ContainsAny(user, "\\@") {
		s.account = d + "\\" + user
	}
	return
}

// This is the x64 file from Microsoft's AutoLogon.zip, version 3.11. Pin
// the reviewed executable as well as requiring a valid Authenticode signature.
const autologonURL = "https://download.sysinternals.com/files/AutoLogon.zip"
const autologonDigest = "1da6e3271f14c2ec4dc824e0dac2d7ad9b967247f7f17ff0aefe4ce28e1f1b89"
const autologonMax = 2 << 20

func readTool(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, autologonMax+1))
	if err != nil {
		return nil, err
	}
	if len(b) > autologonMax || fmt.Sprintf("%x", sha256.Sum256(b)) != autologonDigest {
		return nil, errors.New("文件与已核验的微软 Autologon 3.11 x64 不匹配，已取消打开")
	}
	return b, nil
}
func readToolFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readTool(f)
}
func unpackTool(data []byte) ([]byte, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	for _, entry := range z.File {
		if entry.Name != "Autologon64.exe" || !entry.Mode().IsRegular() {
			continue
		}
		r, err := entry.Open()
		if err != nil {
			return nil, err
		}
		defer r.Close()
		return readTool(r)
	}
	return nil, errors.New("微软压缩包中没有 Autologon64.exe")
}
func downloadTool(ctx context.Context) ([]byte, error) {
	client := &http.Client{Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, autologonURL, nil)
	if err != nil {
		return nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("无法下载 Autologon（HTTP %d）", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, autologonMax+1))
	if err != nil {
		return nil, err
	}
	if len(data) > autologonMax {
		return nil, errors.New("Autologon 下载包过大")
	}
	return unpackTool(data)
}

func verifyTool(path string) error {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	if !strings.EqualFold(real, path) {
		return errors.New("Autologon 路径不可重定向")
	}
	if _, err = readToolFile(path); err != nil {
		return err
	}
	file := windows.WinTrustFileInfo{Size: uint32(unsafe.Sizeof(windows.WinTrustFileInfo{})), FilePath: utf(path)}
	trust := windows.WinTrustData{
		Size: uint32(unsafe.Sizeof(windows.WinTrustData{})), UIChoice: windows.WTD_UI_NONE,
		UnionChoice: windows.WTD_CHOICE_FILE, StateAction: windows.WTD_STATEACTION_VERIFY,
		FileOrCatalogOrBlobOrSgnrOrCert: unsafe.Pointer(&file),
	}
	verify := func() error {
		return windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &trust)
	}
	err = verify()
	trust.StateAction = windows.WTD_STATEACTION_CLOSE
	_ = verify()
	if err != nil {
		return fmt.Errorf("Autologon 数字签名未通过验证。%w", err)
	}
	return nil
}

func prepareTool(ctx context.Context, local string) (string, error) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return "", os.ErrPermission
	}
	exe, err := installLocation()
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(exe)
	if real, err := filepath.EvalSymlinks(dir); err != nil || !strings.EqualFold(dir, real) {
		return "", errors.New("请核对 WCDog 安装目录")
	}
	path := filepath.Join(dir, "Autologon64-3.11.exe")
	if _, err = os.Lstat(path); err == nil {
		return path, verifyTool(path)
	} else if !os.IsNotExist(err) {
		return "", err
	}
	var data []byte
	if local == "" {
		data, err = downloadTool(ctx)
	} else {
		if !filepath.IsAbs(local) || strings.HasPrefix(local, `\\`) || !strings.EqualFold(filepath.Base(local), "Autologon64.exe") {
			return "", errors.New("请从本机选择解压后的 Autologon64.exe")
		}
		data, err = readToolFile(local)
	}
	if err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0755)
	if err != nil {
		return "", err
	}
	_, err = f.Write(data)
	if x := f.Close(); err == nil {
		err = x
	}
	if err == nil {
		err = verifyTool(path)
	}
	if err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

// No secrets, user-supplied command lines or silent license acceptance.
// The user completes or cancels the operation in Microsoft's own dialog.
func runAutologon(ctx context.Context, local string, opened chan<- struct{}) error {
	path, err := prepareTool(ctx, local)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	cmd := exec.Command(path)
	cmd.Dir = filepath.Dir(path)
	if err = cmd.Start(); err != nil {
		return err
	}
	close(opened)
	return cmd.Wait()
}
