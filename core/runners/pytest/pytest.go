// Package pytest adds to a pytest with workers what lets another machine run some of its files
// (docs/specs/0015-share-a-suite.md): a plugin that asks whose each file is and tells how each test
// ended, and the socket it does it over.
package pytest

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"trun/core/proc"
	"trun/core/process"
	"trun/core/share"
)

//go:embed trun_suite.py
var plugin []byte

const (
	module   = "trun_suite"
	variable = "TRUN_SUITE"
	prefix   = "trun-suite-"
	loadTime = 20 * time.Second // to see whether an interpreter loads the plugin
)

// Suite is what listens to the plugin of one run.
type Suite struct {
	Hooks bool // the ones of the project do not matter: it says so

	dir string
	l   net.Listener
	mu  sync.Mutex
	cs  map[net.Conn]bool
	end bool
	all sync.WaitGroup
}

// OfHook starts each reason that a hook of the project gives and that the project can say that does not
// matter (0015, R-17).
const OfHook = "hook "

// Listener is told what the plugin says. Its functions may be called from several places at once.
type Listener interface {
	// Hello comes from the process that gathers the results, before collecting. why are the options,
	// settings and plugins that do not let the suite be shared.
	Hello(workers int, why []string)
	// Collected comes from each worker, with what is loaded that does not let it be shared.
	Collected(files map[string]share.File, why []string)
	// Claim is asked before the first test of a file: whether this run has to run it.
	Claim(file string) bool
	Done(share.Test)
	// Torn: something failed on tearing down what a test left to the other run did not need.
	Torn()
	// Finish says that all the results have been told.
	Finish(code int)
}

// Listen prepares the plugin and the socket for one run.
func Listen(to Listener) (*Suite, error) {
	dir, err := os.MkdirTemp("", prefix) // short: the path of a socket has to fit in 104 bytes
	if err != nil {
		return nil, err
	}
	sweep(filepath.Dir(dir))
	s := &Suite{dir: dir, cs: map[net.Conn]bool{}}
	if err = os.WriteFile(filepath.Join(dir, module+".py"), plugin, 0o600); err == nil {
		s.l, err = net.Listen("unix", filepath.Join(dir, "s"))
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	go func() {
		for {
			c, err := s.l.Accept()
			if err != nil {
				return
			}
			s.mu.Lock()
			if s.end {
				c.Close()
			} else {
				s.cs[c] = true
				s.all.Add(1)
				go s.serve(c, to)
			}
			s.mu.Unlock()
		}
	}()
	return s, nil
}

// sweep removes what a trun that was killed left behind, if nobody has listened there for a day.
func sweep(tmp string) {
	ds, _ := filepath.Glob(filepath.Join(tmp, prefix+"*"))
	for _, d := range ds {
		if st, err := os.Lstat(d); err != nil || !st.IsDir() || time.Since(st.ModTime()) < 24*time.Hour {
			continue
		}
		if c, err := net.DialTimeout("unix", filepath.Join(d, "s"), time.Second); err == nil {
			c.Close()
			continue
		}
		_ = os.RemoveAll(d)
	}
}

type message struct {
	T       string            `json:"t"`
	Why     []string          `json:"why"`
	Workers int               `json:"workers"`
	Files   map[string][2]any `json:"files"`
	File    string            `json:"file"`
	Name    string            `json:"name"`
	How     share.How         `json:"how"`
	MS      int64             `json:"ms"`
	Code    int               `json:"code"`
}

func (s *Suite) serve(c net.Conn, to Listener) {
	defer s.all.Done()
	defer func() {
		c.Close()
		s.mu.Lock()
		delete(s.cs, c)
		s.mu.Unlock()
	}()
	r := bufio.NewReaderSize(c, 64<<10)
	for {
		b, err := r.ReadBytes('\n')
		if err != nil {
			return
		}
		var m message
		if json.Unmarshal(b, &m) != nil {
			return
		}
		switch m.T {
		case "hello":
			to.Hello(m.Workers, m.Why)
		case "collected":
			files := make(map[string]share.File, len(m.Files))
			for f, x := range m.Files {
				n, _ := x[0].(float64)
				d, _ := x[1].(string)
				files[f] = share.File{Tests: int(n), Digest: d}
			}
			to.Collected(files, m.Why)
		case "claim":
			answer := "no\n"
			if to.Claim(m.File) {
				answer = "yes\n"
			}
			if _, err := c.Write([]byte(answer)); err != nil {
				return
			}
		case "done":
			to.Done(share.Test{Name: m.Name, How: m.How, Lasts: time.Duration(m.MS) * time.Millisecond})
		case "torn":
			to.Torn()
		case "finish":
			to.Finish(m.Code)
		}
	}
}

// Settle waits for what a run that has ended had told and is still to be read.
func (s *Suite) Settle() {
	for limit := time.Now().Add(2 * time.Second); time.Now().Before(limit); time.Sleep(5 * time.Millisecond) {
		s.mu.Lock()
		n := len(s.cs)
		s.mu.Unlock()
		if n == 0 {
			return
		}
	}
}

// Close waits a moment for what is still being told and removes everything.
func (s *Suite) Close() {
	s.l.Close()
	s.mu.Lock()
	s.end = true
	for c := range s.cs { // whoever wrote is gone: what it left is read, and nothing more is waited for
		_ = c.SetReadDeadline(time.Now().Add(time.Second))
	}
	s.mu.Unlock()
	s.all.Wait()
	_ = os.RemoveAll(s.dir)
}

// Environ is the environment of the command with the plugin in it. What the person had in
// PYTEST_ADDOPTS and PYTHONPATH still holds (R-16).
func (s *Suite) Environ(env []string, helper bool) []string {
	return environ(env, s.dir, map[string]any{"socket": filepath.Join(s.dir, "s"), "helper": helper, "hooks": s.Hooks})
}

func environ(env []string, dir string, told map[string]any) []string {
	r := slices.DeleteFunc(slices.Clone(env), func(v string) bool { return strings.HasPrefix(v, variable+"=") })
	set := func(name, ours, sep string) {
		old := process.ValueOf(env, name)
		if has(env, name) {
			told[name] = old
		}
		if old != "" {
			ours += sep + old
		}
		r = append(slices.DeleteFunc(r, func(v string) bool { return strings.HasPrefix(v, name+"=") }), name+"="+ours)
	}
	set("PYTEST_ADDOPTS", "-p "+module, " ")
	set("PYTHONPATH", dir, string(os.PathListSeparator))
	b, _ := json.Marshal(told)
	return append(r, variable+"="+string(b))
}

func has(env []string, name string) bool {
	return slices.ContainsFunc(env, func(v string) bool { return strings.HasPrefix(v, name+"=") })
}

// Loads says whether that pytest, launched in that way, loads the plugin (R-16). runner is the
// command up to pytest itself.
func Loads(ctx context.Context, runner, env []string, dir string) bool {
	seen := make(chan struct{})
	s, err := Listen(&greeter{seen: seen})
	if err != nil {
		return false
	}
	defer s.Close()
	ctx, stop := context.WithTimeout(ctx, loadTime)
	defer stop()
	c := exec.Command(runner[0], append(slices.Clone(runner[1:]), "--noconftest", "--version", "--version")...) // those of the project cost what they cost once
	c.Env, c.Dir, c.SysProcAttr = environ(env, s.dir, map[string]any{"socket": filepath.Join(s.dir, "s"), "tries": true}), dir, &syscall.SysProcAttr{Setsid: true}
	if p := process.Find(runner[0], dir, env); p != "" {
		c.Path, c.Err = p, nil
	}
	if c.Start() != nil {
		return false
	}
	ended := make(chan error, 1)
	go func() { ended <- c.Wait() }()
	select {
	case <-ended: // its code says nothing: without the conftests, an option of theirs is one too many
	case <-ctx.Done():
		proc.Terminate(c.Process.Pid, 0)
		<-ended
		return false
	}
	select {
	case <-seen:
		return true
	case <-time.After(200 * time.Millisecond): // it said it before ending
		return false
	}
}

// greeter only waits for the plugin to say that it is there.
type greeter struct {
	seen chan struct{}
	once sync.Once
}

func (g *greeter) Hello(int, []string)                       { g.once.Do(func() { close(g.seen) }) }
func (g *greeter) Collected(map[string]share.File, []string) {}
func (g *greeter) Claim(string) bool                         { return true }
func (g *greeter) Done(share.Test)                           {}
func (g *greeter) Torn()                                     {}
func (g *greeter) Finish(int)                                {}
