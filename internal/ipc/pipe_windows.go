package ipc

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
	"hash/fnv"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"
	"wcdog/internal/diagnostic"
	"wcdog/internal/guard"
)

const ServiceName = "WCDogCore"

type Client struct {
	db, name, sid string
	session       uint32
	Machine       bool
	Combined      bool
}

func New(db string, machine bool) (Client, error) {
	c := Client{db: db, Machine: machine, name: `\\.\pipe\WCDog.Core.v1`}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return c, err
	}
	c.sid = user.User.Sid.String()
	if err = windows.ProcessIdToSessionId(uint32(os.Getpid()), &c.session); err != nil {
		return c, err
	}
	if !machine {
		h := fnv.New64a()
		h.Write([]byte(strings.ToLower(db)))
		c.name = fmt.Sprintf(`\\.\pipe\WCDog.Agent.v1.%s.%d.%x`, c.sid, c.session, h.Sum64())
	}
	return c, nil
}
func peerOK(pid uint32, sid string, session uint32) bool {
	return peerLevel(pid, sid, session, windows.GetCurrentProcessToken().IsElevated())
}
func peerLevel(pid uint32, sid string, session uint32, elevated bool) bool {
	var s uint32
	if windows.ProcessIdToSessionId(pid, &s) != nil || session != s {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var token windows.Token
	if windows.OpenProcessToken(h, windows.TOKEN_QUERY, &token) != nil {
		return false
	}
	defer token.Close()
	u, err := token.GetTokenUser()
	return err == nil && u.User.Sid.String() == sid && token.IsElevated() == elevated
}
func servicePID(pid uint32) bool {
	m, x := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if x != nil {
		return false
	}
	defer windows.CloseServiceHandle(m)
	n, _ := windows.UTF16PtrFromString(ServiceName)
	h, x := windows.OpenService(m, n, windows.SERVICE_QUERY_STATUS)
	if x != nil {
		return false
	}
	defer windows.CloseServiceHandle(h)
	status, x := (&mgr.Service{Handle: h}).Query()
	return x == nil && status.ProcessId == pid && pid != 0
}

type request struct {
	Op, ID, Kind, Endpoint string
	Paused                 bool
	Mode                   guard.Mode
	Rule                   guard.Rule
	Raw, Resolved          guard.Config
	Candidate              guard.Candidate
	Transfer               *guard.Target
}
type Response struct {
	WebStatus                string
	ServerPID                uint32 `json:"-"`
	ID, Error, Body, Warning string
	Rows                     []guard.Target
	Health                   []string
	Recent                   [][3]string         `json:",omitempty"`
	History                  []diagnostic.Sample `json:",omitempty"`
	Events                   []string
	Stamp                    time.Time
}
type Server struct {
	WebStatus func() string
	c         Client
	l         net.Listener
	e         *guard.Engine
	once      sync.Once
	Done      chan struct{}
}

func Listen(c Client) (*Server, error) {
	// go-winio rejects network clients. Session pipes allow only the local owner.
	acl := "D:P(A;;GA;;;" + c.sid + ")"
	if c.Machine {
		acl += "(A;;GA;;;BA)(A;;GA;;;SY)"
	}
	l, err := winio.ListenPipe(c.name, &winio.PipeConfig{SecurityDescriptor: acl, InputBufferSize: 8192, OutputBufferSize: 8192})
	if err != nil {
		return nil, err
	}
	e, err := guard.Open(c.db)
	if err != nil {
		l.Close()
		return nil, err
	}
	return &Server{c: c, l: l, e: e, Done: make(chan struct{})}, nil
}
func (s *Server) Close() { s.once.Do(func() { close(s.Done); s.l.Close(); s.e.Close() }) }
func (s *Server) Serve() error {
	capacity := make(chan struct{}, 12)
	for {
		conn, err := s.l.Accept()
		if err != nil {
			select {
			case <-s.Done:
				return nil
			default:
				return err
			}
		}
		select {
		case capacity <- struct{}{}:
			go func() { defer func() { <-capacity }(); s.serveOne(conn) }()
		default:
			conn.Close()
		}
	}
}

var pipeSession = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetNamedPipeClientSessionId")

func interactiveSession(session uint32) bool {
	return session != 0 && session != ^uint32(0)
}

func (s *Server) allowClient(h windows.Handle) bool {
	// The machine pipe ACL already restricts access to administrators,
	// SYSTEM and the service identity. Ask the kernel about this connection:
	// the service account cannot necessarily query an elevated GUI process.
	if s.c.Machine {
		var session uint32
		ok, _, _ := pipeSession.Call(uintptr(h), uintptr(unsafe.Pointer(&session)))
		return ok != 0 && interactiveSession(session)
	}
	var pid uint32
	if windows.GetNamedPipeClientProcessId(h, &pid) != nil {
		return false
	}
	return peerOK(pid, s.c.sid, s.c.session) || peerLevel(pid, s.c.sid, s.c.session, true)
}
func (s *Server) serveOne(conn net.Conn) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(12 * time.Second))
	if !s.allowClient(windows.Handle(conn.(interface{ Fd() uintptr }).Fd())) {
		return
	}
	var q request
	if json.NewDecoder(io.LimitReader(conn, 512<<10)).Decode(&q) != nil {
		return
	}
	a, err := s.dispatch(q)
	if err != nil {
		a.Error = err.Error()
	}
	json.NewEncoder(conn).Encode(a)
	if q.Op == "shutdown" && !s.c.Machine {
		s.Close()
	}
}
func (s *Server) dispatch(q request) (a Response, err error) {
	e := s.e
	switch q.Op {
	case "status":
		if s.WebStatus != nil {
			a.WebStatus = s.WebStatus()
		}
		a.Rows = e.Snapshot()
		a.Warning = e.Warning()
		a.Stamp = e.SampleTime()
		for _, t := range a.Rows {
			a.Health = append(a.Health, t.Health)
			a.Recent = append(a.Recent, t.Recent)
		}
	case "events":
		a.Events = e.Events()
	case "resources":
		a.Body, a.History = e.ResourceView()
	case "report":
		a.Body = e.Report()
	case "file":
		if s.c.Machine {
			// Use the explicitly reviewed runtime in the service environment.
			q.Raw.Runtime = q.Resolved.Path
			q.Resolved.Runtime = q.Resolved.Path
		}
		a.ID, err = e.AddReviewed(q.Raw, q.Resolved)
	case "import", "retire":
		t := q.Transfer
		if t == nil || strings.EqualFold(t.Service, ServiceName) {
			return a, errors.New("无效迁移目标")
		}
		if q.Op == "retire" {
			err = e.RemoveTransferred(*t)
		} else if s.c.Machine && t.Kind == "窗口" {
			err = errors.New("请先取消窗口检查，后台环境不支持交互窗口")
		} else {
			a.ID, err = e.ImportPaused(*t)
		}
	case "attach":
		if s.c.Machine {
			return a, errors.New("请在用户桌面模式接管进程")
		}
		a.ID, err = e.Attach(q.Candidate, q.Raw)
	case "service":
		if strings.EqualFold(q.ID, ServiceName) {
			return a, errors.New("不能守护自身服务")
		}
		a.ID, err = e.AddService(q.ID, q.Mode)
	case "start":
		err = e.Start(q.ID)
	case "remove":
		err = e.Remove(q.ID)
	case "pause":
		err = e.Pause(q.ID, q.Paused)
	case "configure":
		if s.c.Machine && q.Kind == "窗口" {
			return a, errors.New("后台服务无法检测交互窗口")
		}
		err = e.ConfigureRule(q.ID, q.Mode, q.Kind, q.Endpoint, q.Rule)
	case "shutdown":
		if s.c.Machine {
			err = errors.New("服务只能通过 SCM 停止")
		}
	default:
		err = errors.New("未知操作")
	}
	return
}
func (c Client) call(q request) (a Response, err error) {
	timeout := 800 * time.Millisecond
	conn, err := winio.DialPipe(c.name, &timeout)
	if err != nil {
		return a, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(12 * time.Second))
	var pid uint32
	if err = windows.GetNamedPipeServerProcessId(windows.Handle(conn.(interface{ Fd() uintptr }).Fd()), &pid); err != nil {
		return
	}
	if (c.Machine && !servicePID(pid)) || (!c.Machine && !peerLevel(pid, c.sid, c.session, !c.Combined && windows.GetCurrentProcessToken().IsElevated())) {
		return a, errors.New("无法核实守护进程身份")
	}
	if err = json.NewEncoder(conn).Encode(q); err != nil {
		return
	}
	if err = json.NewDecoder(io.LimitReader(conn, 8<<20)).Decode(&a); err != nil {
		return
	}
	a.ServerPID = pid
	for i, events := range a.Recent {
		if i < len(a.Rows) {
			a.Rows[i].Recent = events
		}
	}
	if a.Error != "" {
		err = errors.New(a.Error)
	}
	for i, h := range a.Health {
		if i < len(a.Rows) {
			a.Rows[i].Health = h
		}
	}
	return
}
func (c Client) Status() (Response, error) { return c.call(request{Op: "status"}) }
func (c Client) Snapshot() []guard.Target  { a, _ := c.Status(); return a.Rows }
func (c Client) Events() []string {
	a, e := c.call(request{Op: "events"})
	if e != nil {
		return []string{e.Error()}
	}
	return a.Events
}
func (c Client) body(op string) string {
	a, e := c.call(request{Op: op})
	if e != nil {
		return e.Error()
	}
	return a.Body
}
func (c Client) Resources() string { return c.body("resources") }
func (c Client) ResourceView() (string, []diagnostic.Sample) {
	a, err := c.call(request{Op: "resources"})
	if err != nil {
		return err.Error(), nil
	}
	return a.Body, a.History
}
func (c Client) ExportReport() (string, error) {
	a, x := c.call(request{Op: "report"})
	if x != nil {
		return "", x
	}
	f, x := os.CreateTemp(filepath.Dir(c.db), "WCDog-"+time.Now().Format("20060102-150405")+"-*.txt")
	if x != nil {
		return "", x
	}
	_, x = f.WriteString("\ufeff" + a.Body)
	if err := f.Close(); x == nil {
		x = err
	}
	if x != nil {
		os.Remove(f.Name())
		return "", x
	}
	return f.Name(), nil
}
func (c Client) Report() string { return c.body("report") }
func (c Client) AddReviewed(raw, review guard.Config) (string, error) {
	a, e := c.call(request{Op: "file", Raw: raw, Resolved: review})
	return a.ID, e
}
func (c Client) Attach(p guard.Candidate, v guard.Config) (string, error) {
	a, e := c.call(request{Op: "attach", Candidate: p, Raw: v})
	return a.ID, e
}
func (c Client) AddService(name string, m guard.Mode) (string, error) {
	a, e := c.call(request{Op: "service", ID: name, Mode: m})
	return a.ID, e
}
func (c Client) Pause(id string, p bool) error {
	_, e := c.call(request{Op: "pause", ID: id, Paused: p})
	return e
}
func (c Client) Remove(id string) error { _, e := c.call(request{Op: "remove", ID: id}); return e }
func (c Client) Start(id string) error  { _, e := c.call(request{Op: "start", ID: id}); return e }
func (c Client) ConfigureRule(id string, m guard.Mode, k, addr string, r guard.Rule) error {
	_, e := c.call(request{Op: "configure", ID: id, Mode: m, Kind: k, Endpoint: addr, Rule: r})
	return e
}
func (c Client) ImportPaused(t guard.Target) (string, error) {
	a, x := c.call(request{Op: "import", Transfer: &t})
	return a.ID, x
}
func (c Client) RemoveTransferred(t guard.Target) error {
	_, x := c.call(request{Op: "retire", Transfer: &t})
	return x
}
func (c Client) Shutdown() error { _, e := c.call(request{Op: "shutdown"}); return e }
