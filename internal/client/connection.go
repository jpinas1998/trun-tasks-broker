package client

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"trun/internal/config"
	"trun/internal/daemon"
	"trun/internal/legacy"
	"trun/internal/system"
)

const patience = 3 * time.Second // RF-11

type Connection struct {
	net.Conn
	s     *bufio.Scanner
	noted chan bool // trund has stored the end of the job; false if it left before
	old   bool      // the trund that is running is from before RNF-18: it has not been updated yet
}

func (c *Connection) Send(m daemon.Msg) error {
	if m.V = daemon.Words; c.old {
		m.V = 0
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if c.old {
		b = legacy.Old(b)
	}
	_, err = c.Write(append(b, '\n'))
	return err
}

func (c *Connection) Receive() (daemon.Msg, error) {
	var m daemon.Msg
	if !c.s.Scan() {
		c.sayNoted(false)
		if err := c.s.Err(); err != nil {
			return m, err
		}
		return m, errors.New("trund closed the connection")
	}
	b := c.s.Bytes()
	if c.old {
		b = legacy.Modern(b)
	}
	err := json.Unmarshal(b, &m)
	if m.T == "noted" {
		c.sayNoted(m.Error == "")
	}
	return m, err
}

func (c *Connection) sayNoted(yes bool) {
	select {
	case c.noted <- yes:
	default:
	}
}

// Terminate tells the end of a job and says whether trund has stored it: one that is closing
// still accepts the message, and no longer reads it. Someone else reads from the connection in
// the meantime.
func (c *Connection) Terminate(end daemon.Msg) bool {
	_ = c.SetWriteDeadline(time.Now().Add(time.Second))
	if c.Send(end) != nil {
		return false
	}
	select {
	case yes := <-c.noted:
		return yes
	case <-time.After(time.Second):
		return true // it is slow, but it is there
	}
}

func dial() (*Connection, error) {
	n, err := net.DialTimeout("unix", daemon.Socket(), patience)
	if err != nil {
		return nil, err
	}
	s := bufio.NewScanner(n)
	s.Buffer(make([]byte, 64<<10), 32<<20)
	return &Connection{Conn: n, s: s, noted: make(chan bool, 1)}, nil
}

// query sends the first message and demands an answer in 3 s: a hung daemon accepts connections
// but does not answer.
// The one of an earlier version, still running when this one is installed, is asked again with its names.
func query(m daemon.Msg) (*Connection, daemon.Msg, error) {
	c, r, err := ask(m, false)
	if err == nil && (strings.HasPrefix(r.Error, legacy.Unknown) || m.T == "status" && r.All == nil) { // "status" was already called that
		c.Close()
		return ask(m, true)
	}
	return c, r, err
}

func ask(m daemon.Msg, old bool) (*Connection, daemon.Msg, error) {
	c, err := dial()
	if err != nil {
		return nil, m, err
	}
	c.old = old
	_ = c.SetDeadline(time.Now().Add(patience))
	if err = c.Send(m); err == nil {
		var r daemon.Msg
		if r, err = c.Receive(); err == nil {
			_ = c.SetDeadline(time.Time{})
			return c, r, nil
		}
	}
	c.Close()
	return nil, m, err
}

// AskFor talks to trund and starts it if needed (RF-11).
func AskFor(m daemon.Msg) (*Connection, daemon.Msg, error) {
	c, r, err := query(m)
	if err == nil {
		return c, r, nil
	}
	if e := start(); e != nil {
		return nil, r, e
	}
	limit := time.Now().Add(patience)
	for time.Now().Before(limit) {
		time.Sleep(20 * time.Millisecond)
		if c, r, err = query(m); err == nil {
			return c, r, nil
		}
		var network net.Error
		if errors.As(err, &network) && network.Timeout() {
			break
		}
	}
	return nil, r, err
}

// Ask makes a single request.
func Ask(m daemon.Msg) (daemon.Msg, error) {
	c, r, err := AskFor(m)
	if err != nil {
		return r, err
	}
	c.Close()
	if r.T == "error" {
		return r, errors.New(r.Error)
	}
	return r, nil
}

// forTrund are the variables trund is started with.
var forTrund = []string{"HOME", "PATH", "USER", "TMPDIR", "XDG_RUNTIME_DIR", "TRUN_HOME", "TRUN_TAILSCALE", "TRUN_TEST_NETWORK", system.TestClone, "TRUN_NO_SERVICE", "TRUN_SIN_SERVICIO", "GOCOVERDIR"}

const Service = "com.trun.trund"

func ServicePath() string {
	h, _ := os.UserHomeDir()
	if runtime.GOOS == "darwin" {
		return filepath.Join(h, "Library", "LaunchAgents", Service+".plist")
	}
	return filepath.Join(h, ".config", "systemd", "user", "trund.service")
}

func start() error {
	if os.Getenv("TRUN_HOME") == "" {
		if _, err := os.Stat(ServicePath()); err == nil {
			c := exec.Command("systemctl", "--user", "start", "trund")
			if runtime.GOOS == "darwin" {
				c = exec.Command("launchctl", "kickstart", "gui/"+strconv.Itoa(os.Getuid())+"/"+Service)
			}
			if c.Run() == nil {
				return nil
			}
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(config.Dir(), 0o700); err != nil {
		return err
	}
	c := exec.Command(exe, "daemon")
	c.Dir = "/"
	// The daemon does not need the agent's environment, which may hold secrets.
	for _, k := range forTrund {
		if v, ok := os.LookupEnv(k); ok {
			c.Env = append(c.Env, k+"="+v)
		}
	}
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		return err
	}
	return c.Process.Release()
}
