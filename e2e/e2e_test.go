// Package e2e checks the acceptance criteria of milestone H1 with the real binary and one daemon
// per test, isolated with TRUN_HOME.
package e2e

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
)

var binary string

func TestMain(m *testing.M) {
	if p := os.Getenv("E2E_LISTEN"); p != "" { // it is the server of ports_test.go
		listen(p)
		return
	}
	// On a machine without Go: scripts/test-on.sh compiles here and takes it there ready made.
	if d := os.Getenv("TRUN_E2E_BIN"); d != "" {
		binary = filepath.Join(d, "trun")
		os.Exit(m.Run())
	}
	d, err := os.MkdirTemp("", "trun-e2e")
	if err != nil {
		panic(err)
	}
	binary = filepath.Join(d, "trun")
	build := []string{"build", "-o", binary}
	if os.Getenv("TRUN_E2E_COVER") != "" { // scripts/coverage.sh: what the program goes through counts too
		build = append(build, "-cover")
	}
	if o, err := exec.Command("go", append(build, "..")...).CombinedOutput(); err != nil {
		fmt.Printf("%s", o)
		os.Exit(1)
	}
	c := m.Run()
	os.RemoveAll(d)
	os.Exit(c)
}

type bench struct {
	t    *testing.T
	home string
	dir  string
	env  []string
	bin  string
}

// newOne prepares a TRUN_HOME of its own. The CPU does not hold anything back, so that the
// result does not depend on how busy the machine is.
func newOne(t *testing.T, cfg string) *bench {
	t.Helper()
	h, err := os.MkdirTemp(cmp.Or(os.Getenv("TRUN_E2E_TMP"), "/tmp"), "trun") // the path of a Unix socket cannot be long
	if err != nil {
		t.Fatal(err)
	}
	b := &bench{t: t, home: h, dir: t.TempDir(), bin: binary}
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "TRUN_") && !strings.HasPrefix(e, "CLAUDE") && !strings.HasPrefix(e, "CODEX") && !strings.HasPrefix(e, "HOME=") {
			b.env = append(b.env, e)
		}
	}
	// Without Tailscale: the tests of a single machine open no port. With their own home folder:
	// none touches the Claude Code of whoever runs them.
	homeDir := filepath.Join(h, "home")
	if err := os.Mkdir(homeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	b.env = append(b.env, "TRUN_HOME="+h, "HOME="+homeDir, "TRUN_TAILSCALE=/not/there")
	if runtime.GOOS != "darwin" { // an ordinary copy in the place of the clone, which Ubuntu's usual disk cannot make (0012)
		b.env = append(b.env, "TRUN_TEST_CLONE=copy")
	}
	if !strings.Contains(cfg, "cpu_high") {
		cfg = "[admission]\ncpu_high = 100\ncpu_low = 100\nadmit_spacing_s = 0\n" + cfg
	}
	if !strings.Contains(cfg, "[panel]") {
		cfg += fmt.Sprintf("\n[panel]\nport = %d\n", freePort(t))
	}
	b.write(filepath.Join(h, "config.toml"), cfg)
	t.Cleanup(func() {
		if t.Failed() {
			l, _ := os.ReadFile(filepath.Join(h, "daemon.log"))
			t.Logf("daemon.log:\n%s", l)
		}
		b.shutDown()
		for i := 0; i < 50 && os.RemoveAll(h) != nil; i++ { // go may still be writing in its home
			time.Sleep(20 * time.Millisecond)
		}
	})
	return b
}

// shutDown stops its trund, as when the machine is switched off.
func (b *bench) shutDown() {
	if c, err := net.Dial("unix", filepath.Join(b.home, "trun.sock")); err == nil {
		fmt.Fprintln(c, `{"t":"stop"}`)
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
		_, _ = io.Copy(io.Discard, c) // until it closes: otherwise it could still write something
		c.Close()
	}
}

func (b *bench) write(path, s string) {
	b.t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(s), 0o755); err != nil {
		b.t.Fatal(err)
	}
}

func (b *bench) cmd(args ...string) *exec.Cmd {
	c := exec.Command(b.bin, args...)
	c.Dir, c.Env = b.dir, slices.Clone(b.env)
	return c
}

func (b *bench) en(dir string, args ...string) *exec.Cmd {
	c := b.cmd(args...)
	c.Dir = filepath.Join(b.dir, dir)
	os.MkdirAll(c.Dir, 0o755)
	b.t.Cleanup(func() { // if the test fails halfway, it must not be left running
		if c.Process != nil && c.ProcessState == nil {
			_ = c.Process.Signal(syscall.SIGTERM)
			_ = c.Wait()
		}
	})
	return c
}

type output struct {
	out, err string
	code     int
	d        time.Duration
}

func runCmd(c *exec.Cmd) output {
	var o, e bytes.Buffer
	c.Stdout, c.Stderr = &o, &e
	t0 := time.Now()
	_ = c.Run()
	return output{o.String(), e.String(), c.ProcessState.ExitCode(), time.Since(t0)}
}

func (b *bench) trun(args ...string) output { return runCmd(b.cmd(args...)) }

func (b *bench) state() (e struct {
	Running []struct {
		ID int
	} `json:"running"`
	Queue []struct {
		ID     int
		Reason string `json:"reason"`
	} `json:"queue"`
	Machines []struct {
		InUse int `json:"cores_in_use"`
	} `json:"machines"`
	Recent []struct {
		ID     int
		State  string    `json:"state"`
		Exit   int       `json:"exit_code"`
		Start  time.Time `json:"t_start"`
		End    time.Time `json:"t_end"`
		SyncMS int       `json:"t_sync_ms"`
	} `json:"recent"`
}) {
	b.t.Helper()
	r := b.trun("status", "--json")
	if err := json.Unmarshal([]byte(r.out), &e); err != nil {
		b.t.Fatalf("status: %v\n%s%s", err, r.out, r.err)
	}
	return e
}

func (b *bench) until(what string, max time.Duration, f func() bool) time.Duration {
	b.t.Helper()
	t0 := time.Now()
	for !f() {
		if time.Since(t0) > max {
			b.t.Fatalf("%s: it did not happen in %s", what, max)
		}
		time.Sleep(30 * time.Millisecond)
	}
	return time.Since(t0)
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func pidOf(b *bench, f string) int {
	var pid int
	b.until("start-up of "+f, 10*time.Second, func() bool {
		s, _ := os.ReadFile(filepath.Join(b.dir, f))
		pid, _ = strconv.Atoi(strings.TrimSpace(string(s)))
		return pid > 0
	})
	return pid
}

func contains(t *testing.T, s string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(s, p) {
			t.Errorf("%q is missing in:\n%s", p, s)
		}
	}
}

func TestCA01Transparent(t *testing.T) {
	t.Parallel()
	b := newOne(t, "")
	py := []string{"python3", "-c", "import sys; print('x'); print('y', file=sys.stderr); sys.exit(3)"}
	r, only := b.trun(py...), runCmd(exec.Command(py[0], py[1:]...))
	if r.out != only.out || r.code != 3 {
		t.Errorf("out=%q code=%d, expected %q and 3", r.out, r.code, only.out)
	}
	if cleaned := regexp.MustCompile(`(?m)^\[trun\].*\n`).ReplaceAllString(r.err, ""); cleaned != only.err {
		t.Errorf("stderr %q", cleaned)
	}
	contains(t, r.err, "[trun] ▶ #1 script", "[trun] ■ #1 exit 3")
	if c := b.trun("sh", "-c", "kill -9 $$").code; c != 137 { // RF-02
		t.Errorf("killed by SIGKILL → %d, expected 137", c)
	}
	if c := b.trun("this-command-does-not-exist").code; c != 127 {
		t.Errorf("command that does not exist → %d", c)
	}
	// stdout and stderr to the same place, interleaved and in order; and binary intact.
	c := b.cmd("--quiet", "sh", "-c", `for i in 1 2 3 4 5 6 7 8 9; do echo o$i; echo e$i >&2; done; printf '\000\377\r\n'`)
	o, _ := c.CombinedOutput()
	if e := "o1\ne1\no2\ne2\no3\ne3\no4\ne4\no5\ne5\no6\ne6\no7\ne7\no8\ne8\no9\ne9\n\x00\xff\r\n"; string(o) != e {
		t.Errorf("mixed output: %q", o)
	}
	c = b.cmd("--quiet", "cat")
	c.Stdin = strings.NewReader(strings.Repeat("0123456789abcdef", 200000))
	if r := runCmd(c); len(r.out) != 3200000 {
		t.Errorf("3200000 bytes went in through stdin and %d came out", len(r.out))
	}
}

func TestCA03SameRepo(t *testing.T) {
	t.Parallel()
	b := newOne(t, "budget = 6\n")
	git := func(a ...string) {
		c := exec.Command("git", append([]string{"-c", "user.name=x", "-c", "user.email=x@x", "-c", "commit.gpgsign=false"}, a...)...)
		c.Dir = b.dir
		if o, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%s", o)
		}
	}
	// Long enough for the last one to start meanwhile even if the disk makes everyone wait for half a second.
	mark := func(n string) string {
		return fmt.Sprintf("echo %s+ >> %s/order; sleep 2; echo %s- >> %s/order", n, b.dir, n, b.dir)
	}
	b.onPath("python", mark("$3"))
	b.onPath("vitest", mark("$2"))
	b.trun("true") // the daemon already running: starting it does not count as waiting
	git("init", "-q", "api")
	git("-C", "api", "commit", "-q", "--allow-empty", "-m", "x")
	git("-C", "api", "worktree", "add", "-q", "../api-2")
	git("init", "-q", "other")
	var cs []*exec.Cmd
	for _, x := range [][]string{{"api", "python", "manage.py", "test", "a"}, {"api-2", "python", "manage.py", "test", "b"}, {"api-2", "vitest", "run", "c"},
		{"api", "sh", "-c", mark("d")}, {"api-2", "sh", "-c", mark("e")}, {"other", "sh", "-c", mark("f")}} {
		c := b.en(x[0], append([]string{"--cores", "1"}, x[1:]...)...)
		c.Start()
		cs = append(cs, c)
		time.Sleep(100 * time.Millisecond)
	}
	for _, c := range cs {
		c.Wait()
	}
	o, _ := os.ReadFile(filepath.Join(b.dir, "order"))
	s := strings.Join(strings.Fields(string(o)), " ")
	// Who arrives first depends on the load of the machine; what is required is that a and b, the two
	// Django of a repo, do not overlap, and that the rest start without waiting for either.
	pos := func(x string) int { return strings.Index(s, x) }
	if pos("a-") > pos("b+") && pos("b-") > pos("a+") {
		t.Errorf("two Django of the same repo at once: %s", s)
	}
	if len(strings.Fields(s)) != 12 || max(pos("c+"), pos("d+"), pos("e+"), pos("f+")) > min(pos("a-"), pos("b-")) {
		t.Errorf("one that uses nothing in common waited: %s", s)
	}
}

func TestCA04DeadClient(t *testing.T) {
	t.Parallel()
	b := newOne(t, "budget = 2\n")
	// The job leaves a grandchild in another process group, which ignores SIGTERM.
	b.write(filepath.Join(b.dir, "a", "child.py"), `import os,subprocess,time
p=subprocess.Popen(["sh","-c","trap '' TERM; echo $$ > ../grandchild; while :; do sleep 0.2; done"], process_group=0)
open("../child","w").write(str(os.getpid()))
time.sleep(60)`)
	runs := b.en("a", "--cores", "2", "python3", "child.py")
	runs.Start()
	child, grandchild := pidOf(b, "child"), pidOf(b, "grandchild")
	queue := b.en("b", "--cores", "2", "true")
	queue.Start()
	b.until("second in the queue", 5*time.Second, func() bool { return len(b.state().Queue) == 1 })
	queue.Process.Kill()
	queue.Wait()
	if d := b.until("empty queue", 2*time.Second, func() bool { return len(b.state().Queue) == 0 }); d > 2*time.Second {
		t.Errorf("it took %s", d)
	}
	if e := b.state(); len(e.Recent) != 1 || e.Recent[0].State != "abandoned" { // 0005, R-1
		t.Errorf("%+v", e.Recent)
	}
	runs.Process.Kill()
	runs.Wait()
	d := b.until("free cores", 2*time.Second, func() bool { return b.state().Machines[0].InUse == 0 })
	t.Logf("cores freed in %s", d.Round(time.Millisecond))
	if alive(child) || alive(grandchild) {
		t.Errorf("still alive: child=%v grandchild=%v", alive(child), alive(grandchild))
	}
}

// What is run is exactly what was asked for: neither systemd nor anyone else touches the $.
func TestCommandUntouched(t *testing.T) {
	t.Parallel()
	b := newOne(t, "")
	r := b.trun("sh", "-c", `echo "$0" '$HOME ${HOME} $$ %h \n'; [ $$ -gt 1 ] && echo "${EMPTY:-yes}"`, "a b")
	if r.out != "a b $HOME ${HOME} $$ %h \\n\nyes\n" && r.out != "a b $HOME ${HOME} $$ %h \n\nyes\n" {
		t.Errorf("%q", r.out)
	}
}

func TestCA05Timeout(t *testing.T) {
	t.Parallel()
	b := newOne(t, "")
	r := b.trun("--timeout", "1", "sh", "-c", "echo $$ > pid; sleep 60 & wait")
	if r.code != 124 || r.d > 5*time.Second {
		t.Errorf("code=%d in %s", r.code, r.d)
	}
	if alive(pidOf(b, "pid")) {
		t.Error("the process is still alive")
	}
	// One that ignores SIGTERM dies by SIGKILL after 10 s.
	r = b.trun("--timeout", "0.5", "sh", "-c", "trap '' TERM; echo $$ > duro; while :; do sleep 0.2; done")
	if r.code != 124 || r.d < 9*time.Second || r.d > 14*time.Second || alive(pidOf(b, "duro")) {
		t.Errorf("code=%d in %s", r.code, r.d)
	}
}

func TestCA06MaxWait(t *testing.T) {
	t.Parallel()
	b := newOne(t, "budget = 1\n")
	o := b.en("a", "sleep", "30")
	o.Start()
	defer func() { o.Process.Signal(syscall.SIGTERM); o.Wait() }()
	b.until("running", 5*time.Second, func() bool { return len(b.state().Running) == 1 })
	r := runCmd(b.en("b", "--max-wait", "1", "true"))
	if r.code != 75 || r.d < time.Second || r.d > 2500*time.Millisecond {
		t.Errorf("code=%d in %s", r.code, r.d)
	}
	contains(t, r.err, "⏳", "QUEUE_TIMEOUT", "not enough cores free", "#1 sleep a@")
}

func TestCA07Daemon(t *testing.T) {
	t.Parallel()
	b := newOne(t, "") // stopped: it starts it
	if r := b.trun("echo", "hello"); r.out != "hello\n" || r.code != 0 || strings.Contains(r.err, "DAEMON_UNAVAILABLE") {
		t.Errorf("%+v", r)
	}
	// Broken: somebody has the lock and accepts connections, but does not answer.
	b = newOne(t, "")
	f, _ := os.Create(filepath.Join(b.home, "trund.lock"))
	defer f.Close()
	syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
	l, err := net.Listen("unix", filepath.Join(b.home, "trun.sock"))
	if err != nil {
		t.Fatal(err)
	}
	r := b.trun("sh", "-c", "echo hello; exit 4")
	l.Close()
	if r.out != "hello\n" || r.code != 4 || r.d > 8*time.Second {
		t.Errorf("%+v", r)
	}
	contains(t, r.err, "DAEMON_UNAVAILABLE", "no queue")
	if runtime.GOOS == "darwin" {
		contains(t, r.err, "nice 10")
	}
}

// If trund dies with a job running, the job goes on and is counted again.
func TestDaemonRestart(t *testing.T) {
	t.Parallel()
	b := newOne(t, "budget = 2\n")
	c := b.en("a", "--cores", "2", "sh", "-c", "sleep 8; exit 7")
	c.Start()
	b.until("running", 5*time.Second, func() bool { return len(b.state().Running) == 1 })
	b.trun("status")
	r := b.trun("status", "--json")
	pid, _ := strconv.Atoi(regexp.MustCompile(`"pid": (\d+)`).FindStringSubmatch(r.out)[1])
	syscall.Kill(pid, syscall.SIGKILL)
	b.until("taking back", 8*time.Second, func() bool { e := b.state(); return len(e.Running) == 1 && e.Machines[0].InUse == 2 })
	c.Wait()
	if c.ProcessState.ExitCode() != 7 {
		t.Errorf("exit %d", c.ProcessState.ExitCode())
	}
	b.until("closing", 2*time.Second, func() bool { return len(b.state().Running) == 0 })
	if e := b.state(); e.Recent[0].State != "failed" || e.Recent[0].Exit != 7 {
		t.Errorf("%+v", e.Recent)
	}
}

// RF-99: when trund restarts, what was waiting does not go ahead of what is already running of
// its project; and a job that no longer exists does not hold up the queue.
func TestRestartDoesNotOvertake(t *testing.T) {
	t.Parallel()
	b := newOne(t, "budget = 4\n")
	b.oneByOne("a")
	marks := filepath.Join(b.dir, "marks")
	script := func(n string, s int) string {
		return fmt.Sprintf("echo enters %s >> %s; sleep %d; echo leaves %s >> %s", n, marks, s, n, marks)
	}
	one := b.en("a", "--cores", "1", "sh", "-c", script("one", 5))
	one.Start()
	b.until("running", 5*time.Second, func() bool { return len(b.state().Running) == 1 })
	two := b.en("a", "--cores", "1", "sh", "-c", script("two", 0))
	two.Start()
	b.until("queued", 5*time.Second, func() bool { return len(b.state().Queue) == 1 })
	b.shutDown()
	b.trun("status")
	one.Wait()
	two.Wait()
	if s, _ := os.ReadFile(marks); string(s) != "enters one\nleaves one\nenters two\nleaves two\n" {
		t.Errorf("they overlapped:\n%s", s)
	}

	three := b.en("a", "sleep", "60")
	three.Start()
	b.until("it runs", 5*time.Second, func() bool { return len(b.state().Running) == 1 })
	b.shutDown()
	syscall.Kill(three.Process.Pid, syscall.SIGKILL)
	three.Wait()
	before := time.Now()
	if r := b.trun("true"); r.code != 0 || time.Since(before) > 9*time.Second {
		t.Errorf("it takes %s: %+v", time.Since(before), r)
	}
}

func TestCA10Setup(t *testing.T) {
	t.Parallel()
	b := newOne(t, "")
	cfg := filepath.Join(b.dir, "claude")
	real := filepath.Join(b.dir, "real", "settings.json")
	b.write(real, `{
  "model": "x",
  "hooks": {"PreToolUse": [{"matcher": "Edit", "hooks": [{"type": "command", "command": "other <hook>"}]}]},
  "alpha": [1, 2]
}`)
	os.MkdirAll(cfg, 0o755)
	os.Symlink(real, filepath.Join(cfg, "settings.json")) // like ~/.claude here: a link
	runSetup := func() output {
		c := b.cmd("setup", "--timeouts")
		c.Env = append(c.Env, "CLAUDE_CONFIG_DIR="+cfg, "TRUN_NO_SERVICE=1")
		return runCmd(c)
	}
	if r := runSetup(); r.code != 0 {
		t.Fatalf("%+v", r)
	}
	one, _ := os.ReadFile(real)
	if r := runSetup(); r.code != 0 {
		t.Fatalf("%+v", r)
	}
	two, _ := os.ReadFile(real)
	if string(one) != string(two) || strings.Count(string(two), "trun hook") != 1 {
		t.Errorf("the second time something changed:\n%s", two)
	}
	contains(t, string(two), `"other <hook>"`, `"BASH_MAX_TIMEOUT_MS": "3600000"`)
	if s := string(two); strings.Index(s, `"model"`) > strings.Index(s, `"alpha"`) {
		t.Error("the order of the keys was lost")
	}
	if st, _ := os.Lstat(filepath.Join(cfg, "settings.json")); st.Mode()&os.ModeSymlink == 0 {
		t.Error("the symbolic link was replaced")
	}
	if c, _ := filepath.Glob(filepath.Join(cfg, "*.bak-trun-*")); len(c) != 1 {
		t.Errorf("backups: %v", c)
	}
	// CA-23 of 0013: a limit the person has higher is not lowered.
	os.WriteFile(real, []byte(`{"env": {"BASH_DEFAULT_TIMEOUT_MS": "60000", "BASH_MAX_TIMEOUT_MS": "7200000"}}`), 0o600)
	runSetup().es(t, "the limits", 0)
	limits, _ := os.ReadFile(real)
	contains(t, string(limits), `"BASH_DEFAULT_TIMEOUT_MS": "900000"`, `"BASH_MAX_TIMEOUT_MS": "7200000"`)
	os.WriteFile(real, []byte("{broken"), 0o600)
	if r := runSetup(); r.code != 1 {
		t.Error("with a broken settings.json it must say so and not touch it")
	}
	if s, _ := os.ReadFile(real); string(s) != "{broken" {
		t.Error("it touched a broken settings.json")
	}
}

func TestCA17And18Results(t *testing.T) {
	t.Parallel()
	b := newOne(t, "")
	outputOf := func(n string) string {
		s, err := os.ReadFile("../core/outcome/testdata/" + n + ".txt")
		if err != nil {
			t.Fatal(err)
		}
		return string(s)
	}
	// A fake pytest that repeats real outputs: the result does not depend on having it
	// installed.
	b.write(filepath.Join(b.dir, "zero.txt"), outputOf("pytest_zero"))
	b.write(filepath.Join(b.dir, "failures.txt"), outputOf("pytest_failures"))
	b.write(filepath.Join(b.dir, "pytest"), "#!/bin/sh\ncase \"$*\" in *nothing*) cat zero.txt; exit 5;; *) cat failures.txt; exit 1;; esac\n")
	r := b.trun("./pytest", "-k", "nothing")
	contains(t, r.err, "0 tests run", "NO_TESTS_COLLECTED")
	if r.code != 5 {
		t.Errorf("cod=%d", r.code)
	}
	r = b.trun("./pytest", "-n", "auto")
	contains(t, r.err, "2 passed · 2 failed · 1 skipped", "✖ test_a.py:7 · test_fails · assert -1 == 3", "./pytest -n 2")

	r = b.trun("--json", "./pytest")
	var phases []string
	for _, l := range strings.Split(strings.TrimSpace(r.err), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Errorf("not JSON: %s", l)
			continue
		}
		phases = append(phases, m["phase"].(string))
	}
	if !slices.Equal(phases, []string{"admission", "run", "notice", "result"}) { // the notice says how to see it meanwhile (0006, R-12)
		t.Errorf("phases %v", phases)
	}
	if r.out != outputOf("pytest_failures") {
		t.Error("--json changed the output of the command")
	}
}

func TestCA23Overhead(t *testing.T) {
	b := newOne(t, "") // without t.Parallel: it measures times
	b.trun("true")
	var ds []time.Duration
	for range 100 {
		if r := b.trun("true"); r.code == 0 {
			ds = append(ds, r.d)
		}
	}
	slices.Sort(ds)
	t.Logf("trun true: median %s, p95 %s", ds[len(ds)/2].Round(time.Millisecond), ds[len(ds)*95/100].Round(time.Millisecond))
	if len(ds) != 100 || ds[50] > 150*time.Millisecond {
		t.Errorf("%d correct, median %s", len(ds), ds[len(ds)/2])
	}
}

func TestTasksAndNested(t *testing.T) { // RF-12 and RF-33
	t.Parallel()
	b := newOne(t, "budget = 1\n")
	b.write(filepath.Join(b.dir, ".trun.toml"), fmt.Sprintf(`
[task.greet]
run = "echo hello {args} end"
summary = "Greets"
[task.double]
run = "echo one && %s echo two $TRUN_CORES"
`, binary))
	r := runCmd(b.en("sub", "greet", "a b", "--", "-x"))
	if r.out != "hello a b -x end\n" {
		t.Errorf("%q %s", r.out, r.err)
	}
	// With a single core, if the inner trun were queued it would never end.
	r = b.trun("--timeout", "20", "double")
	if r.out != "one\ntwo 1\n" || r.code != 0 {
		t.Errorf("%+v", r)
	}
	contains(t, b.trun("tasks").out, "greet", "Greets")
}

func TestControl(t *testing.T) { // RF-09, RF-21, RF-22, RF-23, RF-73, RF-74
	t.Parallel()
	b := newOne(t, "budget = 1\n")
	b.write(filepath.Join(b.dir, "bin", "pytest"), "#!/bin/sh\n") // here it is only simulated
	b.env = append(b.env, "PATH="+filepath.Join(b.dir, "bin")+":"+os.Getenv("PATH"))
	b.trun("pause")
	c := b.en("a", "sh", "-c", "echo working; sleep 30")
	c.Start()
	b.until("paused", 5*time.Second, func() bool {
		e := b.state()
		return len(e.Queue) == 1 && strings.Contains(e.Queue[0].Reason, "paused")
	})
	b.trun("resume")
	b.until("resumed", 3*time.Second, func() bool { return len(b.state().Running) == 1 })
	d := b.en("b", "true")
	d.Start()
	e := b.en("c", "true")
	time.Sleep(200 * time.Millisecond)
	e.Start()
	b.until("two queued", 5*time.Second, func() bool { return len(b.state().Queue) == 2 })
	last := b.state().Queue[1].ID
	b.trun("bump", strconv.Itoa(last))
	if x := b.state().Queue[0].ID; x != last {
		t.Errorf("bump: the first one is #%d", x)
	}
	contains(t, b.trun("--dry-run", "pytest", "-n", "auto").err, "it would wait in the queue", "pytest -n 1")
	b.until("log", 3*time.Second, func() bool { return b.trun("logs", "1").out == "working\n" })
	b.trun("cancel", "1")
	c.Wait()
	if x := c.ProcessState.ExitCode(); x != 143 {
		t.Errorf("cancelled → %d", x)
	}
	d.Wait()
	e.Wait()
	if r := b.trun("config", "set", "admission.budget", "3"); r.code != 0 {
		t.Errorf("%+v", r)
	}
	contains(t, b.trun("status").out, "cores 0 of 3", "cancelled, exit 143")
	contains(t, b.trun("stats").out, "REPO", "sh")
	if r := b.trun("config", "set", "admission.cpu_high", "900"); r.code == 0 {
		t.Error("it accepted an impossible value")
	}
}

func TestSignals(t *testing.T) { // RF-10
	t.Parallel()
	b := newOne(t, "")
	for _, s := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		f := fmt.Sprintf("pid%d", s)
		c := b.cmd("python3", "-c", "import os,time,signal\nsignal.signal(signal.SIGINT, signal.SIG_DFL)\nopen('"+f+"','w').write(str(os.getpid()))\ntime.sleep(60)")
		c.Start()
		pid := pidOf(b, f)
		c.Process.Signal(s)
		c.Wait()
		if c.ProcessState.ExitCode() != 128+int(s) || alive(pid) {
			t.Errorf("%v → exit %d, alive=%v", s, c.ProcessState.ExitCode(), alive(pid))
		}
	}
}

// On a terminal, the command also sees a terminal and Ctrl-C reaches it.
func TestTerminal(t *testing.T) {
	t.Parallel()
	b := newOne(t, "")
	c := b.cmd("python3", "-c", "import sys,time\nprint([f.isatty() for f in (sys.stdin,sys.stdout,sys.stderr)], flush=True)\nprint(input()[::-1], flush=True)\ntime.sleep(60)")
	p, err := pty.Start(c)
	if err != nil {
		t.Fatal(err)
	}
	var o bytes.Buffer
	end := make(chan struct{})
	waits := func(s string) {
		b.until(s, 10*time.Second, func() bool { return strings.Contains(o.String(), s) })
	}
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := p.Read(buf)
			o.Write(buf[:n])
			if err != nil {
				close(end)
				return
			}
		}
	}()
	waits("[True, True, True]")
	p.Write([]byte("abc\n"))
	waits("cba")
	p.Write([]byte{3})
	err = c.Wait()
	if c.ProcessState.ExitCode() != 130 && c.ProcessState.ExitCode() != 1 {
		t.Errorf("Ctrl-C → %v\n%s", err, o.String())
	}
	<-end
	contains(t, o.String(), "KeyboardInterrupt")
}

func TestSecretsOffTheDisk(t *testing.T) { // RNF-12 and RNF-14
	t.Parallel()
	b := newOne(t, "")
	one, two := strings.Repeat("ab", 8), strings.Repeat("cd", 8)
	b.env = append(b.env, "OTHER_TOKEN="+two)
	r := b.trun("API_KEY="+one, "sh", "-c", "env; echo $API_KEY $OTHER_TOKEN")
	contains(t, r.out, one+" "+two)
	b.trun("status")
	filepath.WalkDir(b.home, func(p string, d os.DirEntry, _ error) error {
		if st, err := os.Stat(p); err == nil && st.Mode().Perm()&0o077 != 0 && !strings.HasSuffix(p, "config.toml") && p != b.home {
			t.Errorf("%s has permissions %v", p, st.Mode().Perm())
		}
		s, _ := os.ReadFile(p)
		if bytes.Contains(s, []byte(one)) || bytes.Contains(s, []byte(two)) {
			t.Errorf("%s stores a secret", p)
		}
		return nil
	})
}
