//go:build windows

package guard

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	_ "modernc.org/sqlite"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

func Open(path string) (*Engine, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("数据库路径必须为绝对路径")
	}
	name, err := syscall.UTF16PtrFromString(path + ".lock")
	if err != nil {
		return nil, err
	}
	lock, err := syscall.CreateFile(name, syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, fmt.Errorf("无法独占数据目录，请检查是否已有看门狗在运行：%w", err)
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		if _, backup := os.Stat(path + ".settings.json"); !os.IsNotExist(backup) || checkSidecars(path) != nil {
			syscall.CloseHandle(lock)
			return nil, errors.New("数据库缺失，检测到备份或旧日志，请先核对并恢复")
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		syscall.CloseHandle(lock)
		return nil, err
	}
	db.SetMaxOpenConns(1)
	e := &Engine{store: pressureStore{path: path}, enrich: make(chan struct{}, 3), db: db, lock: lock, stop: make(chan struct{}), done: make(chan struct{})}
	if err = e.load(); err != nil {
		db.Close()
		syscall.CloseHandle(lock)
		return nil, err
	}
	if _, x := os.Stat(path + ".settings.json"); os.IsNotExist(x) && len(e.entries) > 0 {
		e.store.pending = true
	}
	e.recordSample(e.rec.sampler.Sample())
	// Reacquire saved handles before the first snapshot. Otherwise a quick exit
	// between Open and the first tick loses both the exit code and its evidence.
	for _, v := range e.entries {
		if v.PID != 0 || v.Service != "" {
			e.step(v, time.Now())
		}
	}
	go e.run()
	return e, nil
}
func (t Target) validRule() error {
	if err := validateEndpoint(t.Kind, t.Endpoint); err != nil {
		return err
	}
	return t.Rule.validate(t.Kind, t.Endpoint, t.Mode, t.Service != "")
}
func (e *Engine) load() error {
	_, err := e.db.Exec(`PRAGMA busy_timeout=1000; PRAGMA max_page_count=51200; CREATE TABLE IF NOT EXISTS incidents(id INTEGER PRIMARY KEY, stamp INTEGER NOT NULL,body TEXT NOT NULL); CREATE TABLE IF NOT EXISTS samples(stamp INTEGER PRIMARY KEY,body BLOB NOT NULL); CREATE TABLE IF NOT EXISTS targets(id TEXT PRIMARY KEY,body TEXT NOT NULL);CREATE TABLE IF NOT EXISTS events(id INTEGER PRIMARY KEY,stamp INTEGER NOT NULL,body TEXT NOT NULL);`)
	if err != nil {
		return err
	}
	rows, err := e.db.Query("SELECT id,body FROM targets ORDER BY rowid")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var body []byte
		if err = rows.Scan(&id, &body); err != nil {
			return err
		}
		v := &entry{}
		if err = json.Unmarshal(body, &v.Target); err != nil {
			return err
		}
		if err := v.validRule(); err != nil {
			return err
		}
		if id == "" || v.Recovery.Attempts > 4 || id != v.ID || v.Mode < Force || v.Mode > Monitor || v.Recovery.Mode != v.Mode || v.Recovery.Paused != v.Paused || v.Recovery.Attempts < 0 || v.PID < 0 || (v.Service == "" && (!filepath.IsAbs(v.Path) || !filepath.IsAbs(v.Dir) || v.PID != 0 && v.Created == 0)) || (v.Service != "" && (v.Path != "" || v.Dir != "")) {
			return errors.New("无效守护记录，请恢复备份")
		}
		e.entries = append(e.entries, v)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	rows.Close()
	logs, err := e.db.Query("SELECT body FROM events ORDER BY id DESC LIMIT 200")
	if err != nil {
		return err
	}
	defer logs.Close()
	for logs.Next() {
		var s string
		if err = logs.Scan(&s); err != nil {
			return err
		}
		e.events = append(e.events, s)
	}
	return logs.Err()
}
func (e *Engine) save(v *entry, msg string) error {
	body, err := json.Marshal(v.Target)
	if err == nil {
		_, err = e.db.Exec("INSERT INTO targets(id,body) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET body=excluded.body", v.ID, string(body))
	}
	v.dirty = err != nil
	if err != nil {
		return err
	}
	e.store.pending = true
	if msg != "" {
		e.log(v, msg)
	}
	return nil
}
func (e *Engine) log(v *entry, msg string) {
	now := time.Now()
	v.Recent = [3]string{now.Format("01-02 15:04:05") + " " + msg, v.Recent[0], v.Recent[1]}
	line := now.Format("2006-01-02 15:04:05") + "   " + v.Name() + "   " + msg
	e.events = append([]string{line}, e.events...)
	if len(e.events) > 200 {
		e.events = e.events[:200]
	}
	if e.reduced() {
		return
	}
	_, err := e.db.Exec("INSERT INTO events(stamp,body) VALUES(?,?)", now.Unix(), line)
	if err == nil {
		_, err = e.db.Exec("DELETE FROM events WHERE stamp < ? OR id <= (SELECT max(id)-5000 FROM events)", now.AddDate(0, 0, -30).Unix())
	}
	if err != nil {
		e.warning = "日志写入失败，请检查磁盘可用空间"
	}
}
