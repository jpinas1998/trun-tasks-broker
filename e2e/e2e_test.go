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
	// On a machine without Go: scripts/probar-en.sh compiles here and takes it there ready made.
	if d := os.Getenv("TRUN_E2E_BIN"); d != "" {
		binary = filepath.Join(d, "trun")
		os.Exit(m.Run())
	}
	d, err := os.MkdirTemp("", "trun-e2e")
	if err != nil {
		panic(err)
	}
	binary = filepath.Join(d, "trun")
	if o, err := exec.Command("go", "build", "-o", binary, "..").CombinedOutput(); err != nil {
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
		if !strings.HasPrefix(e, "TRUN_") && !strings.HasPrefix(e, "CLAUDE") && !strings.HasPrefix(e, "HOME=") {
			b.env = append(b.env, e)
		}
	}
	// Without Tailscale: the tests of a single machine open no port. With their own home folder:
	// none touches the Claude Code of whoever runs them.
	homeDir := filepath.Join(h, "casa")
	if err := os.Mkdir(homeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	b.env = append(b.env, "TRUN_HOME="+h, "HOME="+homeDir, "TRUN_TAILSCALE=/no/existe")
	if !strings.Contains(cfg, "cpu_high") {
		cfg = "[admision]\ncpu_high = 100\ncpu_low = 100\nadmit_spacing_s = 0\n" + cfg
	}
	if !strings.Contains(cfg, "[panel]") {
		cfg += fmt.Sprintf("\n[panel]\npuerto = %d\n", freePort(t))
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
	} `json:"en_curso"`
	Queue []struct {
		ID     int
		Reason string `json:"motivo"`
	} `json:"cola"`
	Machines []struct {
		InUse int `json:"nucleos_en_uso"`
	} `json:"maquinas"`
	Recent []struct {
		ID    int
		State string `json:"estado"`
		Exit  int    `json:"exit_code"`
	} `json:"recientes"`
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
			b.t.Fatalf("%s: no ocurrió en %s", what, max)
		}
		time.Sleep(30 * time.Millisecond)
	}
	return time.Since(t0)
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func pidOf(b *bench, f string) int {
	var pid int
	b.until("arranque de "+f, 10*time.Second, func() bool {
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
			t.Errorf("falta %q en:\n%s", p, s)
		}
	}
}

func TestCA01Transparente(t *testing.T) {
	t.Parallel()
	b := newOne(t, "")
	py := []string{"python3", "-c", "import sys; print('x'); print('y', file=sys.stderr); sys.exit(3)"}
	r, only := b.trun(py...), runCmd(exec.Command(py[0], py[1:]...))
	if r.out != only.out || r.code != 3 {
		t.Errorf("out=%q cod=%d, esperado %q y 3", r.out, r.code, only.out)
	}
	if cleaned := regexp.MustCompile(`(?m)^\[trun\].*\n`).ReplaceAllString(r.err, ""); cleaned != only.err {
		t.Errorf("stderr %q", cleaned)
	}
	contains(t, r.err, "[trun] ▶ #1 script", "[trun] ■ #1 exit 3")
	if c := b.trun("sh", "-c", "kill -9 $$").code; c != 137 { // RF-02
		t.Errorf("muerto por SIGKILL → %d, esperado 137", c)
	}
	if c := b.trun("no-existe-este-comando").code; c != 127 {
		t.Errorf("comando inexistente → %d", c)
	}
	// stdout and stderr to the same place, interleaved and in order; and binary intact.
	c := b.cmd("--quiet", "sh", "-c", `for i in 1 2 3 4 5 6 7 8 9; do echo o$i; echo e$i >&2; done; printf '\000\377\r\n'`)
	o, _ := c.CombinedOutput()
	if e := "o1\ne1\no2\ne2\no3\ne3\no4\ne4\no5\ne5\no6\ne6\no7\ne7\no8\ne8\no9\ne9\n\x00\xff\r\n"; string(o) != e {
		t.Errorf("salida mezclada: %q", o)
	}
	c = b.cmd("--quiet", "cat")
	c.Stdin = strings.NewReader(strings.Repeat("0123456789abcdef", 200000))
	if r := runCmd(c); len(r.out) != 3200000 {
		t.Errorf("por stdin entraron 3200000 bytes y salieron %d", len(r.out))
	}
}

func TestCA03MismoRepo(t *testing.T) {
	t.Parallel()
	b := newOne(t, "presupuesto = 4\n")
	git := func(a ...string) {
		c := exec.Command("git", append([]string{"-c", "user.name=x", "-c", "user.email=x@x", "-c", "commit.gpgsign=false"}, a...)...)
		c.Dir = b.dir
		if o, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%s", o)
		}
	}
	b.trun("true") // the daemon already running: starting it does not count as waiting
	git("init", "-q", "api")
	git("-C", "api", "commit", "-q", "--allow-empty", "-m", "x")
	git("-C", "api", "worktree", "add", "-q", "../api-2")
	git("init", "-q", "otro")
	mark := func(n string) string {
		return fmt.Sprintf("echo %s+ >> %s/orden; sleep 0.7; echo %s- >> %s/orden", n, b.dir, n, b.dir)
	}
	var cs []*exec.Cmd
	for _, x := range [][2]string{{"api", "a"}, {"api-2", "b"}, {"otro", "c"}} {
		c := b.en(x[0], "--cores", "1", "sh", "-c", mark(x[1]))
		c.Start()
		cs = append(cs, c)
		time.Sleep(150 * time.Millisecond)
	}
	for _, c := range cs {
		c.Wait()
	}
	o, _ := os.ReadFile(filepath.Join(b.dir, "orden"))
	s := strings.Join(strings.Fields(string(o)), " ")
	// Who arrives first depends on the load of the machine; what is required is that a and b
	// (same repo) do not overlap and that c (another repo) starts without waiting for either.
	pos := func(x string) int { return strings.Index(s, x) }
	if pos("a-") > pos("b+") && pos("b-") > pos("a+") {
		t.Errorf("dos trabajos del mismo repo a la vez: %s", s)
	}
	if len(strings.Fields(s)) != 6 || pos("c+") > min(pos("a-"), pos("b-")) {
		t.Errorf("el otro repo esperó: %s", s)
	}
}

func TestCA04ClienteMuerto(t *testing.T) {
	t.Parallel()
	b := newOne(t, "presupuesto = 2\n")
	// The job leaves a grandchild in another process group, which ignores SIGTERM.
	b.write(filepath.Join(b.dir, "a", "hijo.py"), `import os,subprocess,time
p=subprocess.Popen(["sh","-c","trap '' TERM; echo $$ > ../nieto; while :; do sleep 0.2; done"], process_group=0)
open("../hijo","w").write(str(os.getpid()))
time.sleep(60)`)
	runs := b.en("a", "--cores", "2", "python3", "hijo.py")
	runs.Start()
	child, grandchild := pidOf(b, "hijo"), pidOf(b, "nieto")
	queue := b.en("b", "--cores", "2", "true")
	queue.Start()
	b.until("segundo en cola", 5*time.Second, func() bool { return len(b.state().Queue) == 1 })
	queue.Process.Kill()
	queue.Wait()
	if d := b.until("cola vacía", 2*time.Second, func() bool { return len(b.state().Queue) == 0 }); d > 2*time.Second {
		t.Errorf("tardó %s", d)
	}
	runs.Process.Kill()
	runs.Wait()
	d := b.until("núcleos libres", 2*time.Second, func() bool { return b.state().Machines[0].InUse == 0 })
	t.Logf("núcleos liberados en %s", d.Round(time.Millisecond))
	if alive(child) || alive(grandchild) {
		t.Errorf("siguen vivos: hijo=%v nieto=%v", alive(child), alive(grandchild))
	}
}

// What is run is exactly what was asked for: neither systemd nor anyone else touches the $.
func TestComandoIntacto(t *testing.T) {
	t.Parallel()
	b := newOne(t, "")
	r := b.trun("sh", "-c", `echo "$0" '$HOME ${HOME} $$ %h \n'; [ $$ -gt 1 ] && echo "${VACIA:-sí}"`, "a b")
	if r.out != "a b $HOME ${HOME} $$ %h \\n\nsí\n" && r.out != "a b $HOME ${HOME} $$ %h \n\nsí\n" {
		t.Errorf("%q", r.out)
	}
}

func TestCA05Timeout(t *testing.T) {
	t.Parallel()
	b := newOne(t, "")
	r := b.trun("--timeout", "1", "sh", "-c", "echo $$ > pid; sleep 60 & wait")
	if r.code != 124 || r.d > 5*time.Second {
		t.Errorf("cod=%d en %s", r.code, r.d)
	}
	if alive(pidOf(b, "pid")) {
		t.Error("el proceso sigue vivo")
	}
	// One that ignores SIGTERM dies by SIGKILL after 10 s.
	r = b.trun("--timeout", "0.5", "sh", "-c", "trap '' TERM; echo $$ > duro; while :; do sleep 0.2; done")
	if r.code != 124 || r.d < 9*time.Second || r.d > 14*time.Second || alive(pidOf(b, "duro")) {
		t.Errorf("cod=%d en %s", r.code, r.d)
	}
}

func TestCA06MaxEspera(t *testing.T) {
	t.Parallel()
	b := newOne(t, "presupuesto = 1\n")
	o := b.en("a", "sleep", "30")
	o.Start()
	defer func() { o.Process.Signal(syscall.SIGTERM); o.Wait() }()
	b.until("en marcha", 5*time.Second, func() bool { return len(b.state().Running) == 1 })
	r := runCmd(b.en("b", "--max-wait", "1", "true"))
	if r.code != 75 || r.d < time.Second || r.d > 2500*time.Millisecond {
		t.Errorf("cod=%d en %s", r.code, r.d)
	}
	contains(t, r.err, "⏳", "QUEUE_TIMEOUT", "sin núcleos libres", "#1 sleep a@")
}

func TestCA07Daemon(t *testing.T) {
	t.Parallel()
	b := newOne(t, "") // stopped: it starts it
	if r := b.trun("echo", "hola"); r.out != "hola\n" || r.code != 0 || strings.Contains(r.err, "DAEMON_UNAVAILABLE") {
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
	r := b.trun("sh", "-c", "echo hola; exit 4")
	l.Close()
	if r.out != "hola\n" || r.code != 4 || r.d > 8*time.Second {
		t.Errorf("%+v", r)
	}
	contains(t, r.err, "DAEMON_UNAVAILABLE", "sin cola")
	if runtime.GOOS == "darwin" {
		contains(t, r.err, "nice 10")
	}
}

// If trund dies with a job running, the job goes on and is counted again.
func TestReinicioDelDaemon(t *testing.T) {
	t.Parallel()
	b := newOne(t, "presupuesto = 2\n")
	c := b.en("a", "--cores", "2", "sh", "-c", "sleep 8; exit 7")
	c.Start()
	b.until("en marcha", 5*time.Second, func() bool { return len(b.state().Running) == 1 })
	b.trun("status")
	r := b.trun("status", "--json")
	pid, _ := strconv.Atoi(regexp.MustCompile(`"pid": (\d+)`).FindStringSubmatch(r.out)[1])
	syscall.Kill(pid, syscall.SIGKILL)
	b.until("readopción", 8*time.Second, func() bool { e := b.state(); return len(e.Running) == 1 && e.Machines[0].InUse == 2 })
	c.Wait()
	if c.ProcessState.ExitCode() != 7 {
		t.Errorf("exit %d", c.ProcessState.ExitCode())
	}
	b.until("cierre", 2*time.Second, func() bool { return len(b.state().Running) == 0 })
	if e := b.state(); e.Recent[0].State != "fallido" || e.Recent[0].Exit != 7 {
		t.Errorf("%+v", e.Recent)
	}
}

// RF-99: when trund restarts, what was waiting does not go ahead of what is already running of
// its project; and a job that no longer exists does not hold up the queue.
func TestReinicioNoAdelanta(t *testing.T) {
	t.Parallel()
	b := newOne(t, "presupuesto = 4\n")
	marks := filepath.Join(b.dir, "marcas")
	script := func(n string, s int) string {
		return fmt.Sprintf("echo entra %s >> %s; sleep %d; echo sale %s >> %s", n, marks, s, n, marks)
	}
	one := b.en("a", "--cores", "1", "sh", "-c", script("uno", 5))
	one.Start()
	b.until("en marcha", 5*time.Second, func() bool { return len(b.state().Running) == 1 })
	two := b.en("a", "--cores", "1", "sh", "-c", script("dos", 0))
	two.Start()
	b.until("en cola", 5*time.Second, func() bool { return len(b.state().Queue) == 1 })
	b.shutDown()
	b.trun("status")
	one.Wait()
	two.Wait()
	if s, _ := os.ReadFile(marks); string(s) != "entra uno\nsale uno\nentra dos\nsale dos\n" {
		t.Errorf("se han cruzado:\n%s", s)
	}

	three := b.en("a", "sleep", "60")
	three.Start()
	b.until("corre", 5*time.Second, func() bool { return len(b.state().Running) == 1 })
	b.shutDown()
	syscall.Kill(three.Process.Pid, syscall.SIGKILL)
	three.Wait()
	before := time.Now()
	if r := b.trun("true"); r.code != 0 || time.Since(before) > 9*time.Second {
		t.Errorf("tarda %s: %+v", time.Since(before), r)
	}
}

func TestCA10Setup(t *testing.T) {
	t.Parallel()
	b := newOne(t, "")
	cfg := filepath.Join(b.dir, "claude")
	real := filepath.Join(b.dir, "real", "settings.json")
	b.write(real, `{
  "model": "x",
  "hooks": {"PreToolUse": [{"matcher": "Edit", "hooks": [{"type": "command", "command": "otro <hook>"}]}]},
  "alpha": [1, 2]
}`)
	os.MkdirAll(cfg, 0o755)
	os.Symlink(real, filepath.Join(cfg, "settings.json")) // like ~/.claude here: a link
	runSetup := func() output {
		c := b.cmd("setup", "--timeouts")
		c.Env = append(c.Env, "CLAUDE_CONFIG_DIR="+cfg, "TRUN_SIN_SERVICIO=1")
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
		t.Errorf("la segunda vez cambió algo:\n%s", two)
	}
	contains(t, string(two), `"otro <hook>"`, `"BASH_MAX_TIMEOUT_MS": "3600000"`)
	if s := string(two); strings.Index(s, `"model"`) > strings.Index(s, `"alpha"`) {
		t.Error("se perdió el orden de las claves")
	}
	if st, _ := os.Lstat(filepath.Join(cfg, "settings.json")); st.Mode()&os.ModeSymlink == 0 {
		t.Error("se sustituyó el enlace simbólico")
	}
	if c, _ := filepath.Glob(filepath.Join(cfg, "*.bak-trun-*")); len(c) != 1 {
		t.Errorf("copias de seguridad: %v", c)
	}
	os.WriteFile(real, []byte("{roto"), 0o600)
	if r := runSetup(); r.code != 1 {
		t.Error("con un settings.json roto debe avisar y no tocarlo")
	}
	if s, _ := os.ReadFile(real); string(s) != "{roto" {
		t.Error("tocó un settings.json roto")
	}
}

func TestCA17y18Resultados(t *testing.T) {
	t.Parallel()
	b := newOne(t, "")
	outputOf := func(n string) string {
		s, err := os.ReadFile("../internal/resultado/testdata/" + n + ".txt")
		if err != nil {
			t.Fatal(err)
		}
		return string(s)
	}
	// A fake pytest that repeats real outputs: the result does not depend on having it
	// installed.
	b.write(filepath.Join(b.dir, "cero.txt"), outputOf("pytest_cero"))
	b.write(filepath.Join(b.dir, "fallos.txt"), outputOf("pytest_fallos"))
	b.write(filepath.Join(b.dir, "pytest"), "#!/bin/sh\ncase \"$*\" in *nada*) cat cero.txt; exit 5;; *) cat fallos.txt; exit 1;; esac\n")
	r := b.trun("./pytest", "-k", "nada")
	contains(t, r.err, "0 tests ejecutados", "NO_TESTS_COLLECTED")
	if r.code != 5 {
		t.Errorf("cod=%d", r.code)
	}
	r = b.trun("./pytest", "-n", "auto")
	contains(t, r.err, "2 aprobados · 2 fallidos · 1 omitido", "✖ test_a.py:7 · test_falla · assert -1 == 3", "./pytest -n 2")

	r = b.trun("--json", "./pytest")
	var phases []string
	for _, l := range strings.Split(strings.TrimSpace(r.err), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Errorf("no es JSON: %s", l)
			continue
		}
		phases = append(phases, m["fase"].(string))
	}
	if !slices.Equal(phases, []string{"admision", "ejecucion", "resultado"}) {
		t.Errorf("fases %v", phases)
	}
	if r.out != outputOf("pytest_fallos") {
		t.Error("--json alteró la salida del comando")
	}
}

func TestCA23Sobrecoste(t *testing.T) {
	b := newOne(t, "") // without t.Parallel: it measures times
	b.trun("true")
	var ds []time.Duration
	for range 100 {
		if r := b.trun("true"); r.code == 0 {
			ds = append(ds, r.d)
		}
	}
	slices.Sort(ds)
	t.Logf("trun true: mediana %s, p95 %s", ds[len(ds)/2].Round(time.Millisecond), ds[len(ds)*95/100].Round(time.Millisecond))
	if len(ds) != 100 || ds[50] > 150*time.Millisecond {
		t.Errorf("%d correctas, mediana %s", len(ds), ds[len(ds)/2])
	}
}

func TestTareasYAnidado(t *testing.T) { // RF-12 and RF-33
	t.Parallel()
	b := newOne(t, "presupuesto = 1\n")
	b.write(filepath.Join(b.dir, ".trun.toml"), fmt.Sprintf(`
[tarea.saluda]
run = "echo hola {args} fin"
descripcion = "Saluda"
[tarea.doble]
run = "echo uno && %s echo dos $TRUN_CORES"
`, binary))
	r := runCmd(b.en("sub", "saluda", "a b", "--", "-x"))
	if r.out != "hola a b -x fin\n" {
		t.Errorf("%q %s", r.out, r.err)
	}
	// With a single core, if the inner trun were queued it would never end.
	r = b.trun("--timeout", "20", "doble")
	if r.out != "uno\ndos 1\n" || r.code != 0 {
		t.Errorf("%+v", r)
	}
	contains(t, b.trun("tasks").out, "saluda", "Saluda")
}

func TestControl(t *testing.T) { // RF-09, RF-21, RF-22, RF-23, RF-73, RF-74
	t.Parallel()
	b := newOne(t, "presupuesto = 1\n")
	b.write(filepath.Join(b.dir, "bin", "pytest"), "#!/bin/sh\n") // here it is only simulated
	b.env = append(b.env, "PATH="+filepath.Join(b.dir, "bin")+":"+os.Getenv("PATH"))
	b.trun("pause")
	c := b.en("a", "sh", "-c", "echo corriendo; sleep 30")
	c.Start()
	b.until("en pausa", 5*time.Second, func() bool {
		e := b.state()
		return len(e.Queue) == 1 && strings.Contains(e.Queue[0].Reason, "pausa")
	})
	b.trun("resume")
	b.until("reanudada", 3*time.Second, func() bool { return len(b.state().Running) == 1 })
	d := b.en("b", "true")
	d.Start()
	e := b.en("c", "true")
	time.Sleep(200 * time.Millisecond)
	e.Start()
	b.until("dos en cola", 5*time.Second, func() bool { return len(b.state().Queue) == 2 })
	last := b.state().Queue[1].ID
	b.trun("bump", strconv.Itoa(last))
	if x := b.state().Queue[0].ID; x != last {
		t.Errorf("bump: el primero es #%d", x)
	}
	contains(t, b.trun("--dry-run", "pytest", "-n", "auto").err, "esperaría en cola", "pytest -n 1")
	b.until("log", 3*time.Second, func() bool { return b.trun("logs", "1").out == "corriendo\n" })
	b.trun("cancel", "1")
	c.Wait()
	if x := c.ProcessState.ExitCode(); x != 143 {
		t.Errorf("cancelado → %d", x)
	}
	d.Wait()
	e.Wait()
	if r := b.trun("config", "set", "admision.presupuesto", "3"); r.code != 0 {
		t.Errorf("%+v", r)
	}
	contains(t, b.trun("status").out, "núcleos 0 de 3", "cancelado, exit 143")
	contains(t, b.trun("stats").out, "REPO", "sh")
	if r := b.trun("config", "set", "admision.cpu_high", "900"); r.code == 0 {
		t.Error("aceptó un valor imposible")
	}
}

func TestSenales(t *testing.T) { // RF-10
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
			t.Errorf("%v → exit %d, vivo=%v", s, c.ProcessState.ExitCode(), alive(pid))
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

func TestSecretosFueraDeDisco(t *testing.T) { // RNF-12 and RNF-14
	t.Parallel()
	b := newOne(t, "")
	one, two := strings.Repeat("ab", 8), strings.Repeat("cd", 8)
	b.env = append(b.env, "OTRO_TOKEN="+two)
	r := b.trun("API_KEY="+one, "sh", "-c", "env; echo $API_KEY $OTRO_TOKEN")
	contains(t, r.out, one+" "+two)
	b.trun("status")
	filepath.WalkDir(b.home, func(p string, d os.DirEntry, _ error) error {
		if st, err := os.Stat(p); err == nil && st.Mode().Perm()&0o077 != 0 && !strings.HasSuffix(p, "config.toml") && p != b.home {
			t.Errorf("%s tiene permisos %v", p, st.Mode().Perm())
		}
		s, _ := os.ReadFile(p)
		if bytes.Contains(s, []byte(one)) || bytes.Contains(s, []byte(two)) {
			t.Errorf("%s guarda un secreto", p)
		}
		return nil
	})
}
