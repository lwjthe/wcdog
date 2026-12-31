package probe

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"time"
)

type Probe struct {
	Kind, Endpoint string
	MaxAge         time.Duration
	failures       int
	PID            int
}
type Result struct{ OK, Alert, Restart, Unavailable bool }

// Probe failures are observations only. The client must not stop a running process based on a single signal.
func (p *Probe) Check(ctx context.Context) Result {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ok := false
	switch p.Kind {
	case "窗口":
		var available bool
		ok, available = windowResponse(p.PID)
		if !available {
			p.failures = 0
			return Result{Unavailable: true}
		}
	case "HTTP":
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.Endpoint, nil)
		if err == nil {
			client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			res, err := client.Do(req)
			if err == nil {
				res.Body.Close()
				ok = res.StatusCode >= 200 && res.StatusCode < 300
			}
		}
	case "TCP":
		var d net.Dialer
		c, err := d.DialContext(ctx, "tcp", p.Endpoint)
		if err == nil {
			c.Close()
			ok = true
		}
	case "文件":
		info, err := os.Stat(p.Endpoint)
		if err != nil && !errors.Is(err, os.ErrNotExist) || err == nil && (!info.Mode().IsRegular() || time.Until(info.ModTime()) > time.Second) {
			p.failures = 0
			return Result{Unavailable: true}
		}
		ok = err == nil && time.Since(info.ModTime()) <= p.MaxAge
	}
	if ok {
		p.failures = 0
	} else {
		p.failures++
	}
	return Result{OK: ok, Alert: p.failures >= 3}
}
