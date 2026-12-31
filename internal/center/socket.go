package center

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"github.com/gorilla/websocket"
	"net/http"
	"strings"
	"time"
	"wcdog/internal/fleet"
)

func (s *Center) socket(w http.ResponseWriter, r *http.Request) {
	key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	var id string
	if !ok || r.Header.Get("Origin") != "" {
		fail(w, 401, "设备未绑定")
		return
	}
	if e := s.db.QueryRow("SELECT id FROM devices WHERE credential=?", hash(key)).Scan(&id); e != nil {
		if e != sql.ErrNoRows {
			fail(w, 503, "设备查询暂时不可用")
			return
		}
		fail(w, 401, "设备未绑定")
		return
	}
	u := websocket.Upgrader{}
	ws, err := u.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	ws.SetReadLimit(256 << 10)
	epoch := rand.Text()
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.links[id] == epoch {
			delete(s.links, id)
		}
		s.db.Exec("UPDATE audit SET state=CASE state WHEN '待发送' THEN '已过期' ELSE '结果未知' END WHERE epoch=? AND state IN ('待发送','已送达')", epoch)
	}()
	first := true
	for {
		var f fleet.Frame
		ws.SetReadDeadline(time.Now().Add(time.Minute))
		if ws.ReadJSON(&f) != nil {
			return
		}
		s.mu.Lock()
		reply, err := s.sync(id, epoch, f, first)
		s.mu.Unlock()
		if err != nil {
			return
		}
		first = false
		ws.SetWriteDeadline(time.Now().Add(8 * time.Second))
		if ws.WriteJSON(reply) != nil || reply.Revoked {
			return
		}
	}
}

func (s *Center) sync(id, epoch string, f fleet.Frame, first bool) (fleet.Reply, error) {
	var out fleet.Reply
	if !first && s.links[id] != epoch {
		return fleet.Reply{Revoked: true}, nil
	}
	now := s.now().Unix()
	tx, e := s.db.Begin()
	if e != nil {
		return out, e
	}
	defer tx.Rollback()
	if e = changes(tx, now, id, f.Snapshot); e != nil {
		return out, e
	}
	f.Metrics.At = now
	if f.Targets == nil {
		f.Targets = []fleet.Target{}
	}
	b, _ := json.Marshal(f.Snapshot)
	res, e := tx.Exec("UPDATE devices SET last=?,body=? WHERE id=?", now, b, id)
	if e != nil {
		return out, e
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fleet.Reply{Revoked: true}, nil
	}
	m, _ := json.Marshal(f.Metrics)
	res, e = tx.Exec("INSERT OR IGNORE INTO samples VALUES (?,?,?)", id, now/60, m)
	if e != nil {
		return out, e
	}
	if n, _ := res.RowsAffected(); n > 0 {
		if _, e = tx.Exec("DELETE FROM samples WHERE device=? AND ts<?", id, now/60-43200); e != nil {
			return out, e
		}
		if _, e = tx.Exec("DELETE FROM audit WHERE ts<?", now-90*86400); e != nil {
			return out, e
		}
		if _, e = tx.Exec("DELETE FROM alerts WHERE ts<?", now-90*86400); e != nil {
			return out, e
		}
	}
	a := f.Result
	if a.ID != "" && (a.State == "已执行" || a.State == "已拒绝" || a.State == "结果未知") {
		_, e = tx.Exec("UPDATE audit SET state=?,note=? WHERE device=? AND id=? AND epoch=? AND state='已送达'", a.State, a.Note, id, a.ID, epoch)
		if e != nil {
			return out, e
		}
	}
	_, e = tx.Exec("UPDATE audit SET state=CASE state WHEN '待发送' THEN '已过期' ELSE '结果未知' END WHERE device=? AND state IN ('待发送','已送达') AND (expires<=? OR epoch<>?)", id, now, epoch)
	if e != nil {
		return out, e
	}
	c := fleet.Command{Device: id, Actor: "admin"}
	e = tx.QueryRow("SELECT id,target,version,action,expires FROM audit WHERE device=? AND epoch=? AND state='待发送' LIMIT 1", id, epoch).Scan(&c.ID, &c.Target, &c.Version, &c.Action, &c.Expires)
	if e == nil {
		state := "已拒绝"
		for _, t := range f.Targets {
			if c.Validate(id, t, s.now()) {
				state = "已送达"
				out.Command = &c
				break
			}
		}
		_, e = tx.Exec("UPDATE audit SET state=? WHERE id=?", state, c.ID)
	}
	if e != nil && e != sql.ErrNoRows {
		return out, e
	}
	if e = tx.Commit(); e == nil {
		s.links[id] = epoch
	}
	return out, e
}
