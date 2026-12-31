package center

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	_ "modernc.org/sqlite"
	"net/http"
	"sync"
	"time"
	"wcdog/internal/fleet"
)

type Center struct {
	db        *sql.DB
	local     bool
	mu        sync.Mutex
	sessions  map[string]session
	limits    map[string]limit
	links     map[string]string
	now       func() time.Time
	otpSecret string
}
type session struct {
	Token string
	Until int64
}
type limit struct {
	N     int
	Until int64
}
type Device struct {
	ID, Name, Group string
	Last            int64
	Online          bool
	fleet.Snapshot
	Trend []fleet.Metrics
}
type Audit struct {
	At                                int64
	Device, Name, Action, State, Note string
}
type Dashboard struct {
	Devices []Device
	Audit   []Audit
	Alerts  []Alert
	Now     int64
}

func hash(x string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(x))) }
func Open(path string, local bool) (*Center, error) {
	db, e := sql.Open("sqlite", path)
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	_, e = db.Exec(`PRAGMA busy_timeout=3000;
 PRAGMA locking_mode=EXCLUSIVE;
 CREATE TABLE IF NOT EXISTS admin(id INTEGER PRIMARY KEY CHECK(id=1),salt TEXT,pass BLOB);
 CREATE TABLE IF NOT EXISTS authstep(id INTEGER PRIMARY KEY CHECK(id=1),step INTEGER);
 CREATE TABLE IF NOT EXISTS alerts(ts INTEGER,device TEXT,label TEXT,name TEXT,reason TEXT);
 CREATE INDEX IF NOT EXISTS alerts_by_time ON alerts(ts);
 CREATE TABLE IF NOT EXISTS codes(digest TEXT PRIMARY KEY,expires INTEGER);
 CREATE TABLE IF NOT EXISTS enrollment(id TEXT PRIMARY KEY,digest TEXT UNIQUE NOT NULL,prefix TEXT,issued INTEGER,uses INTEGER DEFAULT 0);
 CREATE TABLE IF NOT EXISTS devices(id TEXT PRIMARY KEY,name TEXT,grp TEXT,credential TEXT UNIQUE,last INTEGER,body BLOB);
 CREATE TABLE IF NOT EXISTS samples(device TEXT,ts INTEGER,body BLOB,PRIMARY KEY(device,ts));
 CREATE TABLE IF NOT EXISTS audit(id TEXT PRIMARY KEY,ts INTEGER,device TEXT,label TEXT,name TEXT,action TEXT,state TEXT,note TEXT,version TEXT,target TEXT,epoch TEXT,expires INTEGER);
 CREATE INDEX IF NOT EXISTS history ON audit(ts);
 CREATE INDEX IF NOT EXISTS pending ON audit(device,state);
 UPDATE audit SET state='已过期' WHERE state='待发送';
 UPDATE audit SET state='结果未知' WHERE state='已送达';`)
	if e != nil {
		db.Close()
		return nil, e
	}
	return &Center{db: db, local: local, sessions: map[string]session{}, limits: map[string]limit{}, links: map[string]string{}, now: time.Now}, nil
}
func (s *Center) Close() error                           { return s.db.Close() }
func (s *Center) online(id string, last, now int64) bool { return s.links[id] != "" && now-last < 60 }
func (s *Center) dashboard() (Dashboard, error) {
	d := Dashboard{Now: s.now().Unix(), Devices: []Device{}, Audit: []Audit{}, Alerts: []Alert{}}
	if err := s.alerts(&d); err != nil {
		return d, err
	}
	rows, e := s.db.Query("SELECT id,name,grp,last,body FROM devices ORDER BY grp,name,id")
	if e != nil {
		return d, e
	}
	defer rows.Close()
	for rows.Next() {
		var v Device
		var data []byte
		if e = rows.Scan(&v.ID, &v.Name, &v.Group, &v.Last, &data); e != nil {
			return d, e
		}
		if e = json.Unmarshal(data, &v.Snapshot); e != nil {
			return d, e
		}
		v.Online = s.online(v.ID, v.Last, d.Now)
		v.Trend = []fleet.Metrics{}
		d.Devices = append(d.Devices, v)
	}
	if e = rows.Err(); e != nil {
		return d, e
	}
	for i, v := range d.Devices {
		r, e := s.db.Query("SELECT body FROM samples WHERE device=? AND ts>=? ORDER BY ts DESC LIMIT 60", v.ID, v.Last/60-59)
		if e != nil {
			return d, e
		}
		for r.Next() {
			var m fleet.Metrics
			var b []byte
			if e = r.Scan(&b); e != nil {
				r.Close()
				return d, e
			}
			if json.Unmarshal(b, &m) == nil {
				d.Devices[i].Trend = append(d.Devices[i].Trend, m)
			}
		}
		r.Close()
		if r.Err() != nil {
			return d, r.Err()
		}
	}
	r, e := s.db.Query("SELECT ts,label,name,action,state,note FROM audit ORDER BY ts DESC,rowid DESC LIMIT 100")
	if e != nil {
		return d, e
	}
	defer r.Close()
	for r.Next() {
		var a Audit
		if e = r.Scan(&a.At, &a.Device, &a.Name, &a.Action, &a.State, &a.Note); e != nil {
			return d, e
		}
		d.Audit = append(d.Audit, a)
	}
	return d, r.Err()
}

type input struct{ Password, OTP, Device, Target, Version, Action, Group string }

func (s *Center) change(w http.ResponseWriter, op string, in input) {
	now := s.now().Unix()
	tx, e := s.db.Begin()
	if e != nil {
		fail(w, 500, "数据库不可用")
		return
	}
	defer tx.Rollback()
	var name string
	var last int64
	var b []byte
	if tx.QueryRow("SELECT name,last,body FROM devices WHERE id=?", in.Device).Scan(&name, &last, &b) != nil {
		fail(w, 404, "设备不存在")
		return
	}
	var snap fleet.Snapshot
	if json.Unmarshal(b, &snap) != nil {
		fail(w, 500, "设备数据不可读")
		return
	}
	state, label, note := "已执行", "", ""
	switch op {
	case "group":
		if len([]rune(in.Group)) > 30 {
			fail(w, 400, "分组名过长")
			return
		}
		note = in.Group
		_, e = tx.Exec("UPDATE devices SET grp=? WHERE id=?", in.Group, in.Device)
	case "revoke":
		_, e = tx.Exec("DELETE FROM devices WHERE id=?", in.Device)
		if e == nil {
			_, e = tx.Exec("DELETE FROM samples WHERE device=?", in.Device)
		}
		if e == nil {
			_, e = tx.Exec("UPDATE audit SET state=CASE state WHEN '待发送' THEN '已过期' ELSE '结果未知' END WHERE device=? AND state IN ('待发送','已送达')", in.Device)
		}
	case "command":
		if !s.online(in.Device, last, now) {
			fail(w, 409, "设备离线，禁止发送操作")
			return
		}
		for _, t := range snap.Targets {
			if t.ID == in.Target && t.Version == in.Version && t.Allows(in.Action) {
				label = t.Name + " · " + t.ID[:min(len(t.ID), 6)]
			}
		}
		if label == "" {
			fail(w, 409, "目标已变化或本机未授权，请刷新")
			return
		}
		var n int
		if tx.QueryRow("SELECT count(*) FROM audit WHERE device=? AND state IN ('待发送','已送达')", in.Device).Scan(&n) != nil || n != 0 {
			fail(w, 409, "请等待该设备上一次操作完成")
			return
		}
		state = "待发送"
		op = in.Action
	default:
		fail(w, 404, "未知操作")
		return
	}
	id := rand.Text()
	if e == nil {
		_, e = tx.Exec("INSERT INTO audit VALUES (?,?,?,?,?,?,?,?,?,?,?,?)", id, now, in.Device, name+" · "+in.Device[:min(len(in.Device), 6)], label, op, state, note, in.Version, in.Target, s.links[in.Device], now+30)
	}
	if e != nil || tx.Commit() != nil {
		fail(w, 500, "操作未保存")
		return
	}
	if op == "revoke" {
		delete(s.links, in.Device)
	}
	send(w, map[string]string{"ID": id})
}
