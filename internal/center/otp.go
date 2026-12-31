package center

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"github.com/pquerna/otp/totp"
	"io"
	"os"
	"strings"
	"time"
)

func InitOTP(path string, out io.Writer) error {
	k, e := totp.Generate(totp.GenerateOpts{Issuer: "WCDog", AccountName: "admin"})
	if e != nil {
		return e
	}
	file, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	_, e = file.WriteString(k.Secret())
	cerr := file.Close()
	if e != nil {
		return e
	}
	if cerr != nil {
		return cerr
	}
	_, e = fmt.Fprintln(out, "请将以下密钥手动录入身份验证器，选择基于时间的 6 位验证码，妥善保管备份。重新启动中心后生效。", k.Secret())
	return e
}
func (s *Center) LoadOTP(path string) error {
	b, e := os.ReadFile(path)
	if errors.Is(e, os.ErrNotExist) {
		return nil
	}
	if e != nil {
		return e
	}
	secret := strings.TrimSpace(string(b))
	if len(secret) < 26 {
		return errors.New("动态验证码密钥无效")
	}
	if _, e = totp.GenerateCode(secret, s.now()); e != nil {
		return errors.New("动态验证码密钥格式错误")
	}
	s.otpSecret = secret
	return nil
}
func (s *Center) verifyOTP(code string) bool {
	if s.otpSecret == "" {
		return true
	}
	if len(code) != 6 {
		return false
	}
	now := s.now().Unix() / 30
	for _, step := range []int64{now, now - 1, now + 1} {
		expected, e := totp.GenerateCode(s.otpSecret, time.Unix(step*30, 0))
		if e == nil && subtle.ConstantTimeCompare([]byte(code), []byte(expected)) == 1 {
			res, e := s.db.Exec("INSERT INTO authstep VALUES(1,?) ON CONFLICT(id) DO UPDATE SET step=excluded.step WHERE step<excluded.step", step)
			if e != nil {
				return false
			}
			n, e := res.RowsAffected()
			return e == nil && n == 1
		}
	}
	return false
}
