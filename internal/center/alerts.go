package center

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"wcdog/internal/fleet"
)

type Alert struct {
	At                   int64
	Device, Name, Reason string
}

// Report observations, never infer a crash from a missing heartbeat.
func changes(tx *sql.Tx, now int64, id string, f fleet.Snapshot) error {
	var name string
	var last int64
	var body []byte
	err := tx.QueryRow("SELECT name,last,body FROM devices WHERE id=?", id).Scan(&name, &last, &body)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	var before fleet.Snapshot
	if err = json.Unmarshal(body, &before); err != nil {
		return err
	}
	record := func(target, reason string) {
		if err == nil {
			_, err = tx.Exec("INSERT INTO alerts VALUES (?,?,?,?,?)", now, id, name+" · "+id[:min(len(id), 6)], target, reason)
		}
	}
	lowDisk := func(m fleet.Metrics) bool { return m.FreeMB >= 0 && m.FreeMB < 1024 }
	if lowDisk(f.Metrics) && (last == 0 || !lowDisk(before.Metrics)) {
		record("磁盘", fmt.Sprintf("固定磁盘最低剩余 %d MB", f.Metrics.FreeMB))
	}
	if f.Metrics.Memory >= 95 && before.Metrics.Memory < 95 {
		record("内存", fmt.Sprintf("物理内存使用率 %d%%", f.Metrics.Memory))
	}
	old := map[string]fleet.Target{}
	for _, t := range before.Targets {
		old[t.ID] = t
	}
	for _, t := range f.Targets {
		prev, known := old[t.ID]
		target := t.Name + " · " + t.ID[:min(len(t.ID), 6)]
		if known && prev.Available && t.Available && t.Restarts > prev.Restarts {
			record(target, fmt.Sprintf("自动重启次数增加 %d 次", t.Restarts-prev.Restarts))
		}
		if !t.Available && (!known || prev.Available || prev.Status != t.Status) {
			record(target, "无法确认程序状态，请检查助手或本机授权")
		}
		if t.Health == "检测告警" && prev.Health != t.Health {
			record(target, "本机健康检测告警")
		}
		if t.Status == "需检查" && prev.Status != t.Status {
			record(target, "本机报告异常，请查看本机诊断")
		}
		if t.Available && !t.Paused && t.Mode == 0 && t.Status == "已停止" && (!known || prev.Status != t.Status || prev.Paused) {
			record(target, "强制守护目标处于停止状态")
		}
	}
	return err
}
func (s *Center) alerts(d *Dashboard) error {
	rows, e := s.db.Query("SELECT ts,label,name,reason FROM alerts ORDER BY ts DESC,rowid DESC LIMIT 100")
	if e != nil {
		return e
	}
	defer rows.Close()
	for rows.Next() {
		var a Alert
		if e = rows.Scan(&a.At, &a.Device, &a.Name, &a.Reason); e != nil {
			return e
		}
		d.Alerts = append(d.Alerts, a)
	}
	return rows.Err()
}
