package center

import (
	"crypto/rand"
	"net/http"
)

type codeInfo struct {
	ID, Prefix string
	Issued     int64
	Uses       int
}

// Only the issuing response contains the full code. The public identifier
// used for revocation cannot be used to enroll a device.
func (s *Center) manageCodes(w http.ResponseWriter, op, id string) {
	if op == "codes" {
		rows, e := s.db.Query("SELECT id,prefix,issued,uses FROM enrollment ORDER BY issued DESC,rowid DESC")
		if e != nil {
			fail(w, 500, "无法查询绑定码")
			return
		}
		defer rows.Close()
		list := []codeInfo{}
		for rows.Next() {
			var c codeInfo
			if rows.Scan(&c.ID, &c.Prefix, &c.Issued, &c.Uses) != nil {
				fail(w, 500, "读取绑定码失败")
				return
			}
			list = append(list, c)
		}
		if rows.Err() != nil {
			fail(w, 500, "无法读取绑定码")
			return
		}
		send(w, list)
		return
	}
	tx, e := s.db.Begin()
	if e != nil {
		fail(w, 500, "数据库不可用")
		return
	}
	defer tx.Rollback()
	now := s.now().Unix()
	var code, prefix string
	if op == "code" {
		id = rand.Text()
		code = rand.Text() + rand.Text()[:6]
		prefix = code[:6]
		_, e = tx.Exec("INSERT INTO enrollment(id,digest,prefix,issued) VALUES(?,?,?,?)", id, hash(code), prefix, now)
	} else {
		if e = tx.QueryRow("SELECT prefix FROM enrollment WHERE id=?", id).Scan(&prefix); e != nil {
			fail(w, 404, "绑定码已撤销或不存在")
			return
		}
		_, e = tx.Exec("DELETE FROM enrollment WHERE id=?", id)
	}
	if e == nil {
		_, e = tx.Exec("INSERT INTO audit VALUES (?,?,?,'管理中心',?,?,'已执行','','','','',0)", rand.Text(), now, id, prefix+"…", op)
	}
	if e != nil || tx.Commit() != nil {
		fail(w, 500, "绑定码变更失败")
		return
	}
	send(w, map[string]string{"Code": code, "ID": id})
}
