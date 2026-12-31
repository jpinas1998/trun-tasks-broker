package e2e

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
)

// Several machines in one: each with its TRUN_HOME, its port and a fake Tailscale. 127.0.0.1
// acts as Tailscale and [::1], as the Wi-Fi, through a step that can be cut.
type homeDir struct {
	t  *testing.T
	eq map[string]*pc
}

type pc struct {
	*bench
	name string
	port int
	ts   string // folder of its Tailscale
	wifi *step

	ownVersion bool // it does not run the same program as the rest
	marked     int  // the marks of the others that it knew of, after its last job
}

// step forwards a "Wi-Fi" address to a machine's port.
type step struct {
	mu     sync.Mutex
	dir, a string
	l      net.Listener
	cs     []net.Conn
	ice    atomic.Bool
}

// freeze leaves the connections open with nothing going through, as when a Wi-Fi is switched
// off.
func (p *step) freeze(yes bool) { p.ice.Store(yes) }

// passes forwards as long as it is not frozen.
func (p *step) passes(a, from net.Conn) {
	b := make([]byte, 32<<10)
	for {
		n, err := from.Read(b)
		for p.ice.Load() {
			time.Sleep(50 * time.Millisecond)
		}
		if n > 0 {
			if _, err := a.Write(b[:n]); err != nil {
				break
			}
		}
		if err != nil {
			break
		}
	}
	a.Close()
	from.Close()
}

func (p *step) open(t *testing.T) {
	p.mu.Lock()
	defer p.mu.Unlock()
	dir := p.dir
	if dir == "" {
		dir = "[::1]:0"
	}
	l, err := net.Listen("tcp", dir)
	if err != nil {
		t.Fatal(err)
	}
	p.dir, p.l = l.Addr().String(), l
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			o, err := net.Dial("tcp", p.a)
			if err != nil {
				c.Close()
				continue
			}
			p.mu.Lock()
			p.cs = append(p.cs, c, o)
			p.mu.Unlock()
			for _, x := range [][2]net.Conn{{c, o}, {o, c}} {
				go p.passes(x[0], x[1])
			}
		}
	}()
}

func (p *step) cut() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.l != nil {
		p.l.Close()
	}
	for _, c := range p.cs {
		c.Close()
	}
	p.cs = nil
}

var lastPort atomic.Int32

// portRange is a stretch of ports for this process alone: the groups of e2e run at once.
var portRange = sync.OnceValue(func() int {
	for n := range 24 {
		f, err := os.OpenFile(filepath.Join(os.TempDir(), fmt.Sprintf("trun-e2e-ports-%d", n)), os.O_CREATE|os.O_RDWR, 0o600)
		if err == nil && syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
			portFile = f // held until the process ends
			return n
		}
		f.Close()
	}
	return os.Getpid() % 24
})

var portFile *os.File

func freePort(t *testing.T) int {
	// Outside the range the system hands out: otherwise a connection from another test may take
	// it between choosing it and trund opening it.
	for range 2000 {
		p := 20000 + (portRange()*500+int(lastPort.Add(1)))%12000
		free := true
		for _, a := range []string{"", "127.0.0.1", "[::1]"} { // a Mac gives the first one even if a trund left by a run that was cut has the second
			l, err := net.Listen("tcp", fmt.Sprintf("%s:%d", a, p))
			if free = err == nil; !free {
				break
			}
			l.Close()
		}
		if free {
			return p
		}
	}
	t.Fatal("there are no free ports")
	return 0
}

func freshHome(t *testing.T, names ...string) *homeDir {
	c := &homeDir{t, map[string]*pc{}}
	for _, n := range names {
		e := &pc{name: n, port: freePort(t), ts: t.TempDir()}
		e.bench = newOne(t, fmt.Sprintf("budget = 3\n[network]\nport = %d\n", e.port))
		e.wifi = &step{a: fmt.Sprintf("[::1]:%d", e.port)}
		e.wifi.open(t)
		t.Cleanup(e.wifi.cut)
		b, _ := json.Marshal(map[string]any{"addresses": []string{e.wifi.dir}, "ranges": []string{"::1/128"}, "router": "aa:bb"})
		e.write(filepath.Join(e.ts, "network.json"), string(b))
		e.write(filepath.Join(e.ts, "tailscale"), "#!/bin/sh\ncase $1 in status) cat "+e.ts+"/state;; whois) cat "+e.ts+"/who;; esac\n")
		e.write(filepath.Join(e.ts, "who"), `{"Node":{"StableID":"x","Name":"someone.x.","User":1},"UserProfile":{"ID":1}}`)
		e.env = append(e.env, "TRUN_TAILSCALE="+filepath.Join(e.ts, "tailscale"), "TRUN_TEST_NETWORK="+filepath.Join(e.ts, "network.json"), "TRUN_NO_SERVICE=1")
		c.eq[n] = e
	}
	peerNode := func(n string) map[string]any {
		return map[string]any{"ID": "id-" + n, "DNSName": n + ".x.ts.net.", "OS": "linux", "UserID": 1, "TailscaleIPs": []string{"127.0.0.1"}, "Online": true,
			"TrunPort": c.eq[n].port, "TrunPuerto": c.eq[n].port} // the second, for the earlier version of TestOldVersion
	}
	for _, n := range names {
		others := map[string]any{}
		for _, o := range names {
			if o != n {
				others[o] = peerNode(o)
			}
		}
		b, _ := json.Marshal(map[string]any{"BackendState": "Running", "Self": peerNode(n), "Peer": others})
		c.eq[n].write(filepath.Join(c.eq[n].ts, "state"), string(b))
	}
	return c
}

type machine struct {
	Use     bool   `json:"use"`
	State   string `json:"state"`
	Network string `json:"network"`
	Version string
	Key     string `json:"key"`
	Name    string `json:"name"`
	Notice  string `json:"notice"`
	Self    bool   `json:"self"`
	Since   int64  `json:"since"`

	Capabilities []string      `json:"capabilities"`
	Recipes      []recipeThere `json:"recipes"`
	RunningJobs  []struct {
		ID    json.Number `json:"id"`
		Trial bool        `json:"trial"`
	} `json:"running_jobs"`
}

func (e *pc) machines() (ms []machine) {
	e.t.Helper()
	r := e.trun("status", "--json")
	var x struct {
		Machines []machine `json:"machines"`
	}
	if err := json.Unmarshal([]byte(r.out), &x); err != nil {
		e.t.Fatalf("status of %s: %v\n%s%s", e.name, err, r.out, r.err)
	}
	return x.Machines
}

func (e *pc) ve() string {
	var ns []string
	for _, m := range e.machines() {
		ns = append(ns, m.Name)
	}
	return strings.Join(ns, " ")
}

func (e *pc) relaunched(n string) machine {
	for _, m := range e.machines() {
		if m.Name == n {
			return m
		}
	}
	return machine{}
}

// terminal runs trun on a real terminal: it waits for each text and types.
type terminal struct {
	t  *testing.T
	c  *exec.Cmd
	p  *os.File
	mu sync.Mutex
	o  strings.Builder
	n  int // how far it has been looked at
	f  chan struct{}
}

func (e *pc) terminal(args ...string) *terminal {
	e.t.Helper()
	return e.onTerminal(e.cmd(args...))
}

func (e *pc) onTerminal(c *exec.Cmd) *terminal {
	e.t.Helper()
	x := &terminal{t: e.t, c: c, f: make(chan struct{})}
	x.c.Env = append(x.c.Env, "NO_COLOR=1", "TERM=xterm")
	p, err := pty.StartWithSize(x.c, &pty.Winsize{Rows: 40, Cols: 160})
	if err != nil {
		e.t.Fatal(err)
	}
	x.p = p
	go func() {
		defer close(x.f)
		b := make([]byte, 4096)
		for {
			n, err := p.Read(b)
			x.mu.Lock()
			x.o.Write(b[:n])
			x.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	e.t.Cleanup(func() { x.c.Process.Kill(); p.Close() })
	return x
}

func (x *terminal) everything() string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.o.String()
}

// waits for a new text and types the answer.
func (x *terminal) waits(text, keystrokes string) *terminal {
	x.t.Helper()
	for t0 := time.Now(); ; time.Sleep(10 * time.Millisecond) {
		s := x.everything()
		if i := strings.Index(s[x.n:], text); i >= 0 {
			x.n += i + len(text)
			break
		}
		if time.Since(t0) > 20*time.Second {
			x.t.Fatalf("%q does not come out in:\n%s", text, s)
		}
	}
	if keystrokes != "" {
		time.Sleep(50 * time.Millisecond)
		x.p.Write([]byte(keystrokes))
	}
	return x
}

func (x *terminal) end() (int, string) {
	x.t.Helper()
	ready := make(chan struct{})
	go func() { x.c.Wait(); close(ready) }()
	select {
	case <-ready:
	case <-time.After(20 * time.Second):
		x.t.Fatalf("it does not end:\n%s", x.everything())
	}
	<-x.f
	return x.c.ProcessState.ExitCode(), x.everything()
}

// linkTo links all the ones that come up in a's list, and accepts on them.
func (c *homeDir) linkTo(a string, others ...string) string {
	c.t.Helper()
	for _, o := range others {
		e := c.eq[o]
		e.trun("status")
		e.until(o+" listens", 10*time.Second, func() bool {
			c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", e.port))
			if err == nil {
				c.Close()
			}
			return err == nil
		})
	}
	c.t.Helper()
	x := c.eq[a].terminal("link").waits("Enter to continue", "\r").waits("Link them?", "y\n")
	for _, o := range others {
		c.eq[o].until("the request arrives", 10*time.Second, func() bool { return strings.Contains(c.eq[o].trun("status").out, "wants to link") })
		c.eq[o].terminal().waits("Do you accept it?", "y\n").waits("Leave", "q").end()
	}
	code, s := x.end()
	if code != 0 {
		c.t.Fatalf("link ended with %d:\n%s", code, s)
	}
	for _, o := range append(others, a) { // it stores its program on starting, and until then it updates nobody
		if e := c.eq[o]; e.ownVersion {
			e.until(o+" has its program for the others", 10*time.Second, func() bool {
				_, err := os.Stat(filepath.Join(e.home, "bin", "versions.json"))
				return err == nil
			})
		}
	}
	return s
}

// CA-6, CA-18 and CA-19: it is linked once, they all know each other and it says over which
// network.
func TestLink(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b", "c")
	c.eq["b"].trun("status")
	opened := func(e *pc, dir string) bool {
		x, err := net.DialTimeout("tcp", dir, time.Second)
		if err == nil {
			x.Close()
		}
		return err == nil
	}
	b := c.eq["b"]
	b.until("it listens on Tailscale", 5*time.Second, func() bool { return opened(b, fmt.Sprintf("127.0.0.1:%d", b.port)) })
	if opened(b, fmt.Sprintf("[::1]:%d", b.port)) {
		t.Error("with nothing linked, it also listens outside Tailscale")
	}
	s := c.linkTo("a", "b", "c")
	contains(t, s, "These will be together: a, b and c", "will be those of \"a\"", "run jobs and copy code", "✓ b", "✓ c", "local Wi-Fi", "9 cores across your 3 machines")
	for _, e := range c.eq {
		e.until(e.name+" sees them all over the Wi-Fi", 10*time.Second, func() bool {
			ms := e.machines()
			for _, m := range ms {
				if !m.Self && (m.State != "online" || m.Network != "local Wi-Fi") {
					return false
				}
			}
			return len(ms) == 3 && e.ve() == "a b c"
		})
	}
	contains(t, c.eq["b"].trun("status").out, "local Wi-Fi, ", "\"a\" linked this machine")
	// Repeating it does nothing odd: they are already there.
	code, s := c.eq["a"].terminal("link").end()
	if code != 1 || strings.Count(s, "already linked") != 2 {
		t.Errorf("%d\n%s", code, s)
	}
	// "It wasn't me", from the terminal: a and b stay together.
	contains(t, func() string {
		_, s := c.eq["c"].terminal().waits("type \"no\" and it is undone.", "no\n").waits("Leave", "q").end()
		return s
	}(), "Undone.")
	if c.eq["c"].ve() != "c" {
		t.Errorf("c ve %s", c.eq["c"].ve())
	}
	for _, n := range []string{"a", "b"} {
		c.eq[n].until(n+" without c", 5*time.Second, func() bool { return c.eq[n].ve() == "a b" })
	}
}

// CA-3, CA-19 and CA-23: without Wi-Fi it switches to Tailscale on its own, and back; without
// anything, it says so.
func TestWithoutWifi(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b")
	c.linkTo("a", "b")
	a, b := c.eq["a"], c.eq["b"]
	a.until("over the Wi-Fi", 5*time.Second, func() bool { return a.relaunched("b").Network == "local Wi-Fi" })
	a.wifi.cut()
	b.wifi.cut()
	a.until("it moves to Tailscale", 10*time.Second, func() bool { m := a.relaunched("b"); return m.Network == "Tailscale" && m.State == "online" })
	contains(t, a.trun("status").out, "Tailscale, ", "same Wi-Fi and it still goes over Tailscale")
	contains(t, a.trun("doctor").out, "Tailscale, ")
	b.wifi.open(t)
	d := a.until("back to the Wi-Fi", 40*time.Second, func() bool { return a.relaunched("b").Network == "local Wi-Fi" })
	t.Logf("back on the Wi-Fi in %s", d)
}

// CA-3 and R-23: b disappears without a goodbye, as if the power had gone.
func TestPowerCut(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b")
	c.linkTo("a", "b")
	a, b := c.eq["a"], c.eq["b"]
	a.until("connected", 5*time.Second, func() bool { return a.relaunched("b").State == "online" })
	pid := regexp.MustCompile(`"pid": (\d+)`).FindStringSubmatch(b.trun("status", "--json").out)[1]
	exec.Command("kill", "-STOP", pid).Run()
	d := a.until("it is noticed", 20*time.Second, func() bool { m := a.relaunched("b"); return m.State == "down" && m.Since > 0 })
	contains(t, a.trun("status").out, "offline since ")
	exec.Command("kill", "-CONT", pid).Run()
	a.until("it comes back on its own", 15*time.Second, func() bool { return a.relaunched("b").State == "online" })
	if d < 10*time.Second {
		t.Errorf("it was given up in %s: too soon", d)
	}
}

// CA-10: without a person in front it neither links nor opens the menu.
func TestOnlyAPerson(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b")
	a := c.eq["a"]
	for _, args := range [][]string{nil, {"link"}, {"unlink", "b"}} {
		if r := a.trun(args...); r.code != 2 {
			t.Errorf("%v without a terminal: %+v", args, r)
		}
		a.env = append(a.env, "CLAUDECODE=1")
		if code, s := a.terminal(args...).end(); code != 2 || strings.Contains(s, "Looking") {
			t.Errorf("%v with an agent: %d %s", args, code, s)
		}
		a.env = a.env[:len(a.env)-1]
	}
	contains(t, a.trun().out, "Usage:")
	a.until("still alone", 5*time.Second, func() bool { return a.ve() == "a" })
	code, s := a.terminal().waits("› Watch live", "\x1b[B").waits("› Link machines", "\x1b[B").waits("› Change the order", "\x1b[B").
		waits("› Pause", "\r").waits("› Resume", "\r").waits("› Pause", "q").end()
	if code != 0 {
		t.Errorf("menu: %d\n%s", code, s)
	}
	contains(t, s, "Nothing running", "The queue is paused")
}

// CA-22 and CA-14: removing one from the terminal; it is said and cut off.
func TestUnlink(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b", "c")
	c.linkTo("a", "b", "c")
	a, b := c.eq["a"], c.eq["b"]
	b.until("the three", 10*time.Second, func() bool { return b.ve() == "a b c" })
	code, s := a.terminal("unlink", "B").waits("copies of your code", "n\n").waits("Continue?", "y\n").end()
	if code != 0 {
		t.Fatalf("%d\n%s", code, s)
	}
	contains(t, s, "\"b\" is removed from all", "Unlinked.")
	b.until("it stays on its own", 5*time.Second, func() bool { return b.ve() == "b" })
	contains(t, b.trun("status").out, "This machine was unlinked from another of yours")
	c.eq["c"].until("c finds out", 5*time.Second, func() bool { return c.eq["c"].ve() == "a c" })
	_, s = c.eq["c"].terminal("unlink", "c").waits("Continue?", "y\n").end()
	contains(t, s, "it will leave the group", "is no longer in the group")
	a.until("a stays on its own", 5*time.Second, func() bool { return a.ve() == "a" })
	if code, s = a.terminal("unlink", "zzz").end(); code != 1 || !strings.Contains(s, "there is no machine called") {
		t.Errorf("%d %s", code, s)
	}
}

// CA-24: with the port taken it says by whom, and what is local goes on working.
func TestPortTaken(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a")
	a := c.eq["a"]
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", a.port))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if r := a.trun("sh", "-c", "exit 5"); r.code != 5 {
		t.Errorf("%+v", r)
	}
	pid := fmt.Sprintf("(PID %d)", os.Getpid())
	a.until("it is known who it is", 10*time.Second, func() bool { return strings.Contains(a.trun("status").out, pid) })
	contains(t, a.trun("doctor").out, pid)
}

// CA-13: with different versions there is a notice, and the old one updates without cutting
// anything off.
func TestUpdate(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b")
	a, b := c.eq["a"], c.eq["b"]
	a.version("200")
	b.version("100")
	contains(t, c.linkTo("a", "b"), "do not have the same version")
	a.until("it is said", 5*time.Second, func() bool { return a.relaunched("b").State == "other_version" })
	contains(t, a.trun("status").out, "another version of trun")
	contains(t, a.trun("doctor").out, "VERSION_MISMATCH")
	for _, cmd := range []string{"status", "doctor"} { // CA-24 of 0013
		a.asAgent(cmd).es(t, cmd+" for an agent", a.trun(cmd).code, "a person")
	}
	long := b.cmd("--cores", "1", "sh", "-c", "sleep 4; exit 9")
	long.Start()
	b.until("running", 5*time.Second, func() bool { return len(b.state().Running) == 1 })
	code, s := a.terminal("link").waits("Continue?", "y\n").waits("They all have the same version", "").end()
	if code != 0 {
		t.Errorf("%d\n%s", code, s)
	}
	long.Wait()
	if long.ProcessState.ExitCode() != 9 {
		t.Errorf("what was running ended with %d", long.ProcessState.ExitCode())
	}
	if v := strings.TrimSpace(b.trun("--version", "--full").out); !strings.HasSuffix(v, "+200") {
		t.Errorf("b has %s", v)
	}
	if a.relaunched("b").State != "online" || a.ve() != "a b" {
		t.Errorf("%+v", a.machines())
	}
}

// Editing config.toml by hand reaches the other machines; with a typo, nothing changes.
func TestSettingsShared(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b")
	c.linkTo("a", "b")
	a, b := c.eq["a"], c.eq["b"]
	path := filepath.Join(a.home, "config.toml")
	before, _ := os.ReadFile(path)
	os.WriteFile(path, []byte(strings.Replace(string(before), "admit_spacing_s = 0", "admit_spacing_s = 1.5", 1)), 0o600)
	value := func(e *pc) string { return strings.TrimSpace(e.trun("config", "get", "admission.admit_spacing_s").out) }
	b.until("it reaches b", 8*time.Second, func() bool { return value(b) == "1.5" })
	os.WriteFile(path, []byte("[admission\nadmit_spacing_s = 9"), 0o600)
	a.until("it is said", 5*time.Second, func() bool { return strings.Contains(a.trun("status").out, "config.toml has an error") })
	if value(b) != "1.5" {
		t.Errorf("the typo reached b: %s", value(b))
	}
	if len(a.machines()) != 2 {
		t.Error("the group was lost")
	}
}

// CA-17 and CA-18 of 0013: the jobs of a project, in all its folders and from all the machines, and
// what is done with one of another machine.
func TestJobsOfAProject(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b", "c")
	b := c.eq["b"]
	waits := map[string]string{"waits.sh": "while [ ! -f go ]; do sleep 0.1; done\n", ".trun.toml": "[project]\nname = \"shop\"\n[uses]\nscript = [\"common\"]\n"}
	for _, e := range []*pc{a, b} {
		e.git(e.project("shop", waits), "worktree", "add", "-q", filepath.Join(e.dir, "shop-two"))
		e.project("other", map[string]string{"waits.sh": waits["waits.sh"]})
	}
	a.launches("shop", "--local", "--reason", "x", "sh", "-c", "exit 3").es(t, "one that finished", 3)
	a.launches("other", "--local", "--reason", "x", "true").es(t, "one of the other project", 0)
	for range 5 { // a folder without git that is called the same does not hide it
		x := a.en("loose/shop", "--local", "--reason", "x", "true")
		runCmd(x).es(t, "one of a loose folder", 0)
	}
	for _, x := range []struct {
		e   *pc
		dir string
	}{{a, "shop"}, {a, "shop-two"}, {a, "other"}, {b, "shop"}, {b, "other"}} {
		x.e.en(x.dir, "--local", "--reason", "x", "--cores", "1", "sh", "waits.sh").Start()
	}
	type job struct {
		ID, From, Machine, Worktree, State, Reason string
		Exit                                       *int `json:"exit_code"`
	}
	var now struct {
		Project                string
		Running, Queue, Recent []job
		Unseen                 []string
	}
	see := func() string {
		r := runCmd(a.en("shop-two", "status", "--here", "--json"))
		now.Running, now.Queue, now.Recent, now.Unseen = nil, nil, nil, nil
		if err := json.Unmarshal([]byte(r.out), &now); err != nil {
			t.Fatalf("%v: %+v", err, r)
		}
		return r.out
	}
	// The two of a wait for each other: the project says that its scripts use something in common.
	a.until("the three of the project", 15*time.Second, func() bool { see(); return len(now.Running) == 2 && len(now.Queue) == 1 })
	raw := see()
	var where []string
	from := map[string]job{}
	for _, j := range append(now.Running, now.Queue...) {
		where = append(where, j.From+" "+j.Worktree)
		from[j.From+" "+j.State] = j
	}
	slices.Sort(where)
	if fmt.Sprint(where) != "[a main a shop-two b main]" || now.Project != "shop" || now.Queue[0].Reason == "" || now.Unseen == nil {
		t.Errorf("%v\n%s", where, raw)
	}
	if len(now.Recent) != 1 || now.Recent[0].Exit == nil || *now.Recent[0].Exit != 3 || now.Recent[0].Machine != "a" {
		t.Errorf("what finished: %s", raw)
	}
	var fields struct{ Running, Queue, Recent []map[string]any }
	json.Unmarshal([]byte(raw), &fields)
	for _, j := range slices.Concat(fields.Running, fields.Queue, fields.Recent) {
		for _, k := range []string{"id", "from", "machine", "worktree", "runner", "command", "state", "cores", "position", "reason", "queued_at", "started_at", "ended_at", "exit_code", "tests"} {
			if _, ok := j[k]; !ok {
				t.Errorf("%s is missing in %v", k, j)
			}
		}
	}
	runCmd(a.en("shop", "status", "--here")).es(t, "as text", 0, "shop", "RUNNING", from["b running"].ID, "exit 3", "position 1", from["a queued"].Reason, "!other")
	contains(t, a.asAgent("unlink", "b").err, "only a person can unlink machines: ask them to run `trun unlink b`")

	// One of another machine is only cancelled from here; its own name is the same as nothing.
	there, own := from["b running"].ID, from["a running"].ID
	if there != "b/"+strings.TrimPrefix(there, "b/") || strings.Contains(own, "/") {
		t.Fatalf("%q and %q", there, own)
	}
	for _, cmd := range []string{"logs", "bump"} {
		a.trun(cmd, there).es(t, cmd+" of another", 1, `was launched on "b"`, "trun "+cmd+" "+strings.TrimPrefix(there, "b/")+"` there")
		a.trun(cmd, "zzz/1").es(t, cmd+" of nobody", 1, `no machine called "zzz"; there are: `)
	}
	a.trun("logs", "a/"+own).es(t, "logs with its name", 0)
	a.trun("cancel", there).es(t, "cancel", 0, "b/#")
	a.until("it is cancelled", 10*time.Second, func() bool { see(); return len(now.Running) == 1 })

	b.shutDown()
	a.until("b is not seen", 25*time.Second, func() bool { see(); return slices.Contains(now.Unseen, "b") })
	contains(t, runCmd(a.en("shop", "status", "--here")).out, "b does not answer")
	for _, d := range []string{"shop", "shop-two", "other"} {
		a.write(filepath.Join(a.dir, d, "go"), "")
	}
}
