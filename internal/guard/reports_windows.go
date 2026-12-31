package guard

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"wcdog/internal/diagnostic"
)

type recorder struct {
	sampler diagnostic.Sampler
	recent  diagnostic.Ring
	latest  diagnostic.Sample
	until   time.Time
}

func (e *Engine) recordSample(s diagnostic.Sample) {
	e.pressure(s)
	e.rec.latest = s
	e.collectUsage(s.At)
	e.rec.recent.Push(s)
	if !e.reduced() && e.store.level == 0 && !e.rec.until.Before(s.At) {
		data, _ := json.Marshal(s)
		if _, err := e.db.Exec("INSERT INTO samples(stamp,body) VALUES(?,?)", s.At.UnixNano(), data); err != nil {
			e.warning = "恢复期采样保存失败"
		}
	}
}
func (e *Engine) capture(v *entry, now time.Time, code uint32) {
	e.capturePID(v, now, code, v.PID)
}
func (e *Engine) capturePID(v *entry, now time.Time, code uint32, pid int) {
	cause := diagnostic.Diagnose(e.rec.latest, v.Dir, code)
	if v.closing {
		cause = "健康检查持续失败，WCDog 已按授权结束进程"
	} else if v.requested && v.sentClose {
		cause = "WCDog 请求正常关闭后进程退出。" + cause
	}
	desc := fmt.Sprintf("%s    %s\r\n退出码 0x%08X    %s\r\n最近采样    %s", now.Format("2006-01-02 15:04:05"), v.Name(), code, cause, e.rec.latest.String())
	e.incident(v, now, desc, pid)
}
func (e *Engine) persistIncident(now time.Time, desc string) error {
	return e.writeIncident(now, desc, new(int64))
}
func (e *Engine) writeIncident(now time.Time, desc string, id *int64) error {
	tx, err := e.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec("INSERT INTO incidents(stamp,body) VALUES(?,?)", now.UnixNano(), desc)
	if err != nil {
		return err
	}
	*id, err = result.LastInsertId()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare("INSERT OR IGNORE INTO samples(stamp,body) VALUES(?,?)")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, s := range e.rec.recent.Before() {
		if e.store.level > 0 || now.Sub(s.At) > 30*time.Minute {
			continue
		}
		data, x := json.Marshal(s)
		if x != nil {
			return x
		}
		if _, err = stmt.Exec(s.At.UnixNano(), data); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("DELETE FROM incidents WHERE stamp<? OR rowid IN (SELECT rowid FROM incidents ORDER BY stamp DESC, rowid DESC LIMIT -1 OFFSET 100)", now.AddDate(0, 0, -30).UnixNano()); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM samples WHERE stamp < (SELECT min(stamp) FROM incidents)-?", int64(30*time.Minute)); err != nil {
		return err
	}
	return tx.Commit()
}
func (e *Engine) Resources() string {
	body, _ := e.ResourceView()
	return body
}
func (e *Engine) ResourceView() (string, []diagnostic.Sample) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out strings.Builder
	s := e.rec.latest
	if s.CommitLimit != 0 {
		fmt.Fprintf(&out, "已提交内存 %.2f / %.2f GB    可用物理内存 %.2f GB\r\n\r\n", float64(s.Commit)/diagnostic.GB, float64(s.CommitLimit)/diagnostic.GB, float64(s.Available)/diagnostic.GB)
	}
	for _, v := range e.entries {
		if summary := v.usageText(); summary != "" {
			fmt.Fprintf(&out, "%s    %s\r\n\r\n", v.Name(), summary)
		}
	}
	r := e.rec.recent.Before()
	for i := len(r) - 1; i >= 0; i-- {
		out.WriteString(r[i].String() + "\r\n")
	}
	return out.String(), r
}
func (e *Engine) SampleTime() time.Time { e.mu.Lock(); defer e.mu.Unlock(); return e.rec.latest.At }
func (e *Engine) Report() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	rows, err := e.db.Query("SELECT stamp,body FROM incidents ORDER BY stamp DESC LIMIT 20")
	if err != nil {
		return err.Error()
	}
	defer rows.Close()
	var out strings.Builder
	if len(e.store.memory) > 0 {
		out.WriteString("未持久化的现场\r\n" + strings.Join(e.unwritten(), "\r\n") + "\r\n")
	}
	var latest int64
	for rows.Next() {
		var stamp int64
		var body string
		if err = rows.Scan(&stamp, &body); err != nil {
			return err.Error()
		}
		if latest == 0 {
			latest = stamp
		}
		out.WriteString(body + "\r\n\r\n")
	}
	if err = rows.Err(); err != nil {
		return err.Error()
	}
	rows.Close()
	if latest == 0 {
		if out.Len() > 0 {
			return out.String()
		}
		return "暂无故障现场。非维护期间的退出会在这里保留记录。"
	}
	out.WriteString("最近一次退出前后的资源记录\r\n")
	samples, err := e.db.Query("SELECT body FROM samples WHERE stamp BETWEEN ? AND ? ORDER BY stamp DESC", latest-int64(30*time.Minute), latest+int64(2*time.Minute))
	if err != nil {
		return err.Error()
	}
	defer samples.Close()
	for samples.Next() {
		var b []byte
		var s diagnostic.Sample
		if samples.Scan(&b) == nil && json.Unmarshal(b, &s) == nil {
			out.WriteString(s.String() + "\r\n")
		}
	}
	return out.String()
}
