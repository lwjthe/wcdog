package center

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"golang.org/x/crypto/argon2"
	"io"
	"net"
	"net/http"
	"strings"
	"wcdog/internal/fleet"
)

func send(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, status int, msg string) { http.Error(w, msg, status) }
func (s *Center) Handler(ui http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/", s.api)
	mux.HandleFunc("GET /device/ws", s.socket)
	mux.Handle("/", ui)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:")
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = strings.Trim(r.Host, "[]")
		}
		if s.local && host != "localhost" && !net.ParseIP(host).IsLoopback() {
			fail(w, 403, "请使用本机地址")
			return
		}
		if !s.local && r.TLS == nil {
			fail(w, 403, "需要 HTTPS")
			return
		}
		mux.ServeHTTP(w, r)
	})
}
func (s *Center) limited(key string, now int64) bool {
	l := s.limits[key]
	if l.Until <= now {
		l = limit{Until: now + 60}
	}
	l.N++
	s.limits[key] = l
	return l.N > 10
}
func (s *Center) api(w http.ResponseWriter, r *http.Request) {
	op := strings.TrimPrefix(r.URL.Path, "/api/")
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" || (op != "pair" && r.Header.Get("Origin") != scheme+"://"+r.Host) {
		fail(w, 403, "请求来源无效")
		return
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	dec.DisallowUnknownFields()
	var in input
	var pair fleet.Pair
	var dst any = &in
	if op == "pair" {
		dst = &pair
	}
	if dec.Decode(dst) != nil || dec.Decode(new(any)) != io.EOF {
		fail(w, 400, "请求格式错误")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().Unix()
	for k, v := range s.limits {
		if v.Until <= now {
			delete(s.limits, k)
		}
	}
	for k, v := range s.sessions {
		if v.Until <= now {
			delete(s.sessions, k)
		}
	}
	addr, _, _ := net.SplitHostPort(r.RemoteAddr)
	if op == "pair" || op == "login" || op == "setup" {
		if s.limited(op+addr, now) {
			fail(w, 429, "尝试次数过多，请稍后重试")
			return
		}
	}
	if op == "pair" {
		s.pair(w, pair)
		return
	}
	var count int
	if s.db.QueryRow("SELECT count(*) FROM admin").Scan(&count) != nil {
		fail(w, 500, "数据库不可用")
		return
	}
	sid := ""
	if c, err := r.Cookie("wcdog"); err == nil {
		sid = c.Value
	}
	sess, ok := s.sessions[sid]
	switch op {
	case "session":
		send(w, map[string]any{"Setup": count == 0, "Local": s.local, "Token": sess.Token, "OTP": s.otpSecret != ""})
		return
	case "setup", "login":
		if op == "setup" && (count != 0 || !s.local) {
			fail(w, 403, "请先在中心主机本地初始化")
			return
		}
		if len(in.Password) > 256 || len([]rune(in.Password)) < 12 {
			fail(w, 400, "密码需至少 12 个字符，最多 256 字节")
			return
		}
		salt := rand.Text()
		var pass []byte
		if op == "login" && s.db.QueryRow("SELECT salt,pass FROM admin WHERE id=1").Scan(&salt, &pass) != nil {
			fail(w, 401, "管理员尚未初始化")
			return
		}
		key := argon2.IDKey([]byte(in.Password), []byte(salt), 3, 64*1024, 2, 32)
		if (op == "login" && subtle.ConstantTimeCompare(pass, key) != 1) || !s.verifyOTP(in.OTP) {
			fail(w, 401, "密码或动态验证码有误，已用过的验证码不能重复使用")
			return
		}
		if op == "setup" {
			if _, e := s.db.Exec("INSERT INTO admin VALUES (1,?,?)", salt, key); e != nil {
				fail(w, 500, "初始化失败")
				return
			}
		}
		delete(s.sessions, sid)
		sid = rand.Text()
		sess = session{rand.Text(), now + 8*3600}
		s.sessions[sid] = sess
		http.SetCookie(w, &http.Cookie{Name: "wcdog", Value: sid, Path: "/", HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode, MaxAge: 8 * 3600})
		send(w, sess)
		return
	}
	if !ok || r.Header.Get("X-WCDog") != sess.Token {
		fail(w, 401, "登录已失效，请重新登录")
		return
	}
	switch op {
	case "logout":
		delete(s.sessions, sid)
		http.SetCookie(w, &http.Cookie{Name: "wcdog", Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: r.TLS != nil})
		send(w, true)
	case "dashboard":
		if _, e := s.db.Exec("UPDATE audit SET state=CASE state WHEN '待发送' THEN '已过期' ELSE '结果未知' END WHERE state IN ('待发送','已送达') AND expires<=?", now); e != nil {
			fail(w, 500, "状态查询失败")
			return
		}
		d, e := s.dashboard()
		if e != nil {
			fail(w, 500, "读取数据失败")
			return
		}
		send(w, d)
	case "code", "codes", "revoke-code":
		s.manageCodes(w, op, in.Target)
	default:
		s.change(w, op, in)
	}
}
func (s *Center) pair(w http.ResponseWriter, p fleet.Pair) {
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" || len([]rune(p.Name)) > 50 || len(p.Key) < 26 || len(p.Key) > 100 {
		fail(w, 400, "请核对设备名称和密钥")
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "数据库不可用")
		return
	}
	defer tx.Rollback()
	result, err := tx.Exec("UPDATE enrollment SET uses=uses+1 WHERE digest=?", hash(p.Code))
	if err == nil {
		if n, _ := result.RowsAffected(); n == 0 {
			// Legacy codes retain their original single-use deadline.
			result, err = tx.Exec("DELETE FROM codes WHERE digest=? AND expires>?", hash(p.Code), s.now().Unix())
		}
	}
	if err != nil {
		fail(w, 500, "校验失败")
		return
	}
	if n, _ := result.RowsAffected(); n != 1 {
		fail(w, 403, "绑定码无效或已撤销")
		return
	}
	id := rand.Text()
	_, err = tx.Exec("INSERT INTO devices VALUES (?,?,'',?,0,?)", id, p.Name, hash(p.Key), []byte(`{"Targets":[]}`))
	if err == nil {
		_, err = tx.Exec("INSERT INTO audit VALUES (?,?,?,?,'','pair','已执行','','','','',0)", rand.Text(), s.now().Unix(), id, p.Name+" · "+id[:6])
	}
	if err != nil || tx.Commit() != nil {
		fail(w, 409, "绑定失败")
		return
	}
	send(w, fleet.Identity{Device: id})
}
