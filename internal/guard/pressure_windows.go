package guard

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"wcdog/internal/diagnostic"
)

type pressureStore struct {
	path      string
	level     int
	capped    bool
	nextPrune time.Time
	pending   bool
	memory    []pendingIncident
}

func diskLevel(free uint64) int {
	if free < 256<<20 {
		return 2
	}
	if free < 1<<30 {
		return 1
	}
	return 0
}
func (e *Engine) diskWarning() string {
	switch e.store.level {
	case 2:
		return "磁盘空间不足 256 MiB，故障和日志暂存内存，请尽快释放空间"
	case 1:
		return "磁盘空间不足 1 GiB，已减少历史采样写入"
	}
	if e.store.capped {
		return "数据库接近容量上限，暂缓写入诊断历史"
	}
	return ""
}
func (e *Engine) pressure(s diagnostic.Sample) {
	for vol, free := range s.Free {
		if strings.EqualFold(vol, filepath.VolumeName(e.store.path)) {
			e.store.level = diskLevel(free)
		}
	}
	if f, err := os.Stat(e.store.path); err == nil {
		e.store.capped = f.Size() >= 192<<20
		if e.store.capped && e.store.level == 0 {
			var pages int64
			if time.Now().After(e.store.nextPrune) {
				e.store.nextPrune = time.Now().Add(time.Minute)
				// Leave room for live configuration. Only discard oldest diagnostic samples in bounded batches.
				if e.db.QueryRow("PRAGMA freelist_count").Scan(&pages) == nil && pages <= 4096 {
					_, _ = e.db.Exec("DELETE FROM samples WHERE stamp IN (SELECT stamp FROM samples ORDER BY stamp LIMIT 4096)")
				}
			}
			if e.db.QueryRow("PRAGMA freelist_count").Scan(&pages) == nil && pages > 4096 {
				e.store.capped = false
			}
		}
	}
	if !e.reduced() && len(e.store.memory) > 0 {
		// Bound backfill work per scheduler pass. Do not duplicate the current resource window.
		p := e.store.memory[0]
		if _, err := e.db.Exec("INSERT INTO incidents(stamp,body) VALUES(?,?)", p.at.UnixNano(), p.body+"\r\n恢复写入后补记，部分采样缺失"); err == nil {
			e.store.memory = e.store.memory[1:]
			if len(e.store.memory) == 0 && e.warning == "现场写入失败，暂存内存" {
				e.warning = ""
			}
		}
	}
	if e.store.pending && e.store.level < 2 {
		e.backup()
	}
}
func (e *Engine) reduced() bool { return e.store.capped || e.store.level == 2 }

type pendingIncident struct {
	at   time.Time
	body string
}

func (e *Engine) unwritten() []string {
	var lines []string
	for i := len(e.store.memory) - 1; i >= 0; i-- {
		lines = append(lines, e.store.memory[i].body)
	}
	return lines
}
func (e *Engine) remember(at time.Time, body string) {
	e.store.memory = append(e.store.memory, pendingIncident{at, body})
	if len(e.store.memory) > 20 {
		e.store.memory = e.store.memory[1:]
	}
}

// Save configuration only. Never restore active process identities from a backup.
func (e *Engine) backup() {
	e.store.pending = true
	if e.store.level == 2 || e.store.path == "" {
		return
	}
	rows := make([]Target, 0, len(e.entries))
	for _, v := range e.entries {
		t := v.Target
		t.JobName = ""
		t.WorkerPath = ""
		t.PID = 0
		t.Created = 0
		t.Started = time.Time{}
		t.Paused = true
		t.Status = "备份恢复，已暂停"
		t.Recovery = State{Mode: t.Mode, Paused: true}
		rows = append(rows, t)
	}
	data, x := json.Marshal(rows)
	if x == nil {
		x = replaceFile(e.store.path+".settings.json", data)
	}
	if x != nil {
		e.warning = "配置备份失败，请核实磁盘空间和权限"
		return
	}
	e.store.pending = false
}
func replaceFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "backup-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if x := f.Close(); err == nil {
		err = x
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func checkSidecars(path string) error {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); !os.IsNotExist(err) {
			return errors.New("存在旧数据库附属文件，请将完整数据库归档后再恢复")
		}
	}
	return nil
}

// Restore is explicit. Refuse to overwrite a live or existing database.
func Restore(path string) error {
	if !filepath.IsAbs(path) {
		return errors.New("恢复路径无效")
	}
	if err := checkSidecars(path); err != nil {
		return err
	}
	data, x := os.ReadFile(path + ".settings.json")
	if x != nil {
		return x
	}
	var rows []Target
	if err := json.Unmarshal(data, &rows); err != nil {
		return err
	}
	if rows == nil {
		return errors.New("备份缺少配置列表")
	}
	for _, r := range rows {
		if r.validRule() != nil || r.WorkerPath != "" || r.JobName != "" || r.Created != 0 || r.Recovery.Retry || !r.Paused || !r.Recovery.Paused || r.ID == "" || r.PID != 0 || r.Recovery.Mode != r.Mode || r.Mode < Force || r.Mode > Monitor || r.Service == "" && (!filepath.IsAbs(r.Path) || !filepath.IsAbs(r.Dir)) {
			return errors.New("备份校验失败")
		}
	}
	tmp, x := os.CreateTemp(filepath.Dir(path), "restore-*.db")
	if x != nil {
		return x
	}
	tmp.Close()
	defer os.Remove(tmp.Name())
	db, x := sql.Open("sqlite", tmp.Name())
	if x != nil {
		return x
	}
	defer db.Close()
	if _, x = db.Exec("CREATE TABLE targets(id TEXT PRIMARY KEY,body TEXT NOT NULL)"); x != nil {
		return x
	}
	for _, r := range rows {
		b, _ := json.Marshal(r)
		if _, x = db.Exec("INSERT INTO targets VALUES(?,?)", r.ID, string(b)); x != nil {
			return x
		}
	}
	if x = db.Close(); x != nil {
		return x
	}
	if x = os.Link(tmp.Name(), path); x != nil {
		return fmt.Errorf("请先保留原数据库并将其移出数据目录，恢复不会覆盖已有文件。%w", x)
	}
	return nil
}
