package e2e

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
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
func (p *step) freeze(si bool) { p.ice.Store(si) }

// passes forwards as long as it is not frozen.
func (p *step) passes(a, de net.Conn) {
	b := make([]byte, 32<<10)
	for {
		n, err := de.Read(b)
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
	de.Close()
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

func freePort(t *testing.T) int {
	// Outside the range the system hands out: otherwise a connection from another test may take
	// it between choosing it and trund opening it.
	for range 2000 {
		p := 20000 + (os.Getpid()%24*500+int(lastPort.Add(1)))%12000
		l, err := net.Listen("tcp", fmt.Sprintf(":%d", p))
		if err == nil {
			l.Close()
			return p
		}
	}
	t.Fatal("no hay puertos libres")
	return 0
}

func freshHome(t *testing.T, names ...string) *homeDir {
	c := &homeDir{t, map[string]*pc{}}
	for _, n := range names {
		e := &pc{name: n, port: freePort(t), ts: t.TempDir()}
		e.bench = newOne(t, fmt.Sprintf("presupuesto = 3\n[red]\npuerto = %d\n", e.port))
		e.wifi = &step{a: fmt.Sprintf("[::1]:%d", e.port)}
		e.wifi.open(t)
		t.Cleanup(e.wifi.cut)
		b, _ := json.Marshal(map[string]any{"direcciones": []string{e.wifi.dir}, "rangos": []string{"::1/128"}, "router": "aa:bb"})
		e.write(filepath.Join(e.ts, "red.json"), string(b))
		e.write(filepath.Join(e.ts, "tailscale"), "#!/bin/sh\ncase $1 in status) cat "+e.ts+"/estado;; whois) cat "+e.ts+"/quien;; esac\n")
		e.write(filepath.Join(e.ts, "quien"), `{"Node":{"StableID":"x","Name":"alguien.x.","User":1},"UserProfile":{"ID":1}}`)
		e.env = append(e.env, "TRUN_TAILSCALE="+filepath.Join(e.ts, "tailscale"), "TRUN_RED_PRUEBA="+filepath.Join(e.ts, "red.json"), "TRUN_SIN_SERVICIO=1")
		c.eq[n] = e
	}
	peerNode := func(n string) map[string]any {
		return map[string]any{"ID": "id-" + n, "DNSName": n + ".x.ts.net.", "OS": "linux", "UserID": 1, "TailscaleIPs": []string{"127.0.0.1"}, "Online": true, "TrunPuerto": c.eq[n].port}
	}
	for _, n := range names {
		others := map[string]any{}
		for _, o := range names {
			if o != n {
				others[o] = peerNode(o)
			}
		}
		b, _ := json.Marshal(map[string]any{"BackendState": "Running", "Self": peerNode(n), "Peer": others})
		c.eq[n].write(filepath.Join(c.eq[n].ts, "estado"), string(b))
	}
	return c
}

type machine struct {
	Use     bool   `json:"usar"`
	State   string `json:"estado"`
	Network string `json:"red"`
	Version string
	Key     string `json:"clave"`
	Name    string `json:"nombre"`
	Notice  string `json:"aviso"`
	Yo      bool
	Since   int64 `json:"desde"`
}

func (e *pc) machines() (ms []machine) {
	e.t.Helper()
	r := e.trun("status", "--json")
	var x struct {
		Machines []machine `json:"maquinas"`
	}
	if err := json.Unmarshal([]byte(r.out), &x); err != nil {
		e.t.Fatalf("status de %s: %v\n%s%s", e.name, err, r.out, r.err)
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
	x := &terminal{t: e.t, c: e.cmd(args...), f: make(chan struct{})}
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
			x.t.Fatalf("no sale %q en:\n%s", text, s)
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
		x.t.Fatalf("no termina:\n%s", x.everything())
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
		e.until(o+" escucha", 10*time.Second, func() bool {
			c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", e.port))
			if err == nil {
				c.Close()
			}
			return err == nil
		})
	}
	c.t.Helper()
	x := c.eq[a].terminal("link").waits("Intro para seguir", "\r").waits("¿Los vinculo?", "s\n")
	for _, o := range others {
		c.eq[o].until("llega la petición", 10*time.Second, func() bool { return strings.Contains(c.eq[o].trun("status").out, "quiere vincularse") })
		c.eq[o].terminal().waits("¿Lo aceptas?", "s\n").waits("Salir", "q").end()
	}
	code, s := x.end()
	if code != 0 {
		c.t.Fatalf("link terminó con %d:\n%s", code, s)
	}
	return s
}

// CA-6, CA-18 and CA-19: it is linked once, they all know each other and it says over which
// network.
func TestVincular(t *testing.T) {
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
	b.until("escucha en Tailscale", 5*time.Second, func() bool { return opened(b, fmt.Sprintf("127.0.0.1:%d", b.port)) })
	if opened(b, fmt.Sprintf("[::1]:%d", b.port)) {
		t.Error("sin nada vinculado, escucha también fuera de Tailscale")
	}
	s := c.linkTo("a", "b", "c")
	contains(t, s, "Quedarán juntos a, b y c", "serán los de «a»", "ejecutar trabajos y copiarse el código", "✓ b", "✓ c", "wifi local", "9 núcleos entre tus 3 equipos")
	for _, e := range c.eq {
		e.until(e.name+" los ve a todos por la wifi", 10*time.Second, func() bool {
			ms := e.machines()
			for _, m := range ms {
				if !m.Yo && (m.State != "en_linea" || m.Network != "wifi local") {
					return false
				}
			}
			return len(ms) == 3 && e.ve() == "a b c"
		})
	}
	contains(t, c.eq["b"].trun("status").out, "wifi local, ", "«a» vinculó este equipo")
	// Repeating it does nothing odd: they are already there.
	code, s := c.eq["a"].terminal("link").end()
	if code != 1 || strings.Count(s, "ya vinculado") != 2 {
		t.Errorf("%d\n%s", code, s)
	}
	// "It wasn't me", from the terminal: a and b stay together.
	contains(t, func() string {
		_, s := c.eq["c"].terminal().waits("escribe «no» y se deshace.", "no\n").waits("Salir", "q").end()
		return s
	}(), "Deshecho.")
	if c.eq["c"].ve() != "c" {
		t.Errorf("c ve %s", c.eq["c"].ve())
	}
	for _, n := range []string{"a", "b"} {
		c.eq[n].until(n+" sin c", 5*time.Second, func() bool { return c.eq[n].ve() == "a b" })
	}
}

// CA-3, CA-19 and CA-23: without Wi-Fi it switches to Tailscale on its own, and back; without
// anything, it says so.
func TestSinWifi(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b")
	c.linkTo("a", "b")
	a, b := c.eq["a"], c.eq["b"]
	a.until("por la wifi", 5*time.Second, func() bool { return a.relaunched("b").Network == "wifi local" })
	a.wifi.cut()
	b.wifi.cut()
	a.until("pasa a Tailscale", 10*time.Second, func() bool { m := a.relaunched("b"); return m.Network == "Tailscale" && m.State == "en_linea" })
	contains(t, a.trun("status").out, "Tailscale, ", "misma wifi y aun así va por Tailscale")
	contains(t, a.trun("doctor").out, "Tailscale, ")
	b.wifi.open(t)
	d := a.until("vuelve a la wifi", 40*time.Second, func() bool { return a.relaunched("b").Network == "wifi local" })
	t.Logf("de vuelta en la wifi en %s", d)
}

// CA-3 and R-23: b disappears without a goodbye, as if the power had gone.
func TestSinLuz(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b")
	c.linkTo("a", "b")
	a, b := c.eq["a"], c.eq["b"]
	a.until("conectados", 5*time.Second, func() bool { return a.relaunched("b").State == "en_linea" })
	pid := regexp.MustCompile(`"pid": (\d+)`).FindStringSubmatch(b.trun("status", "--json").out)[1]
	exec.Command("kill", "-STOP", pid).Run()
	d := a.until("se nota", 20*time.Second, func() bool { m := a.relaunched("b"); return m.State == "caida" && m.Since > 0 })
	contains(t, a.trun("status").out, "sin conexión desde las ")
	exec.Command("kill", "-CONT", pid).Run()
	a.until("vuelve solo", 15*time.Second, func() bool { return a.relaunched("b").State == "en_linea" })
	if d < 10*time.Second {
		t.Errorf("se dio por perdido en %s: demasiado pronto", d)
	}
}

// CA-10: without a person in front it neither links nor opens the menu.
func TestSoloUnaPersona(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b")
	a := c.eq["a"]
	for _, args := range [][]string{nil, {"link"}, {"unlink", "b"}} {
		if r := a.trun(args...); r.code != 2 {
			t.Errorf("%v sin terminal: %+v", args, r)
		}
		a.env = append(a.env, "CLAUDECODE=1")
		if code, s := a.terminal(args...).end(); code != 2 || strings.Contains(s, "Buscando") {
			t.Errorf("%v con un agente: %d %s", args, code, s)
		}
		a.env = a.env[:len(a.env)-1]
	}
	contains(t, a.trun().out, "Uso:")
	a.until("sigue solo", 5*time.Second, func() bool { return a.ve() == "a" })
	code, s := a.terminal().waits("› Ver en vivo", "\x1b[B").waits("› Vincular equipos", "\x1b[B").waits("› Cambiar el orden", "\x1b[B").
		waits("› Pausar", "\r").waits("› Reanudar", "\r").waits("› Pausar", "q").end()
	if code != 0 {
		t.Errorf("menú: %d\n%s", code, s)
	}
	contains(t, s, "Nada en marcha", "La cola está en pausa")
}

// CA-22 and CA-14: removing one from the terminal; it is said and cut off.
func TestDesvincular(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b", "c")
	c.linkTo("a", "b", "c")
	a, b := c.eq["a"], c.eq["b"]
	b.until("los tres", 10*time.Second, func() bool { return b.ve() == "a b c" })
	code, s := a.terminal("unlink", "B").waits("copias de tu código", "n\n").waits("¿Sigo?", "s\n").end()
	if code != 0 {
		t.Fatalf("%d\n%s", code, s)
	}
	contains(t, s, "«b» se quita de todos", "Desvinculado.")
	b.until("se queda solo", 5*time.Second, func() bool { return b.ve() == "b" })
	contains(t, b.trun("status").out, "Desvincularon este equipo")
	c.eq["c"].until("c se entera", 5*time.Second, func() bool { return c.eq["c"].ve() == "a c" })
	_, s = c.eq["c"].terminal("unlink", "c").waits("¿Sigo?", "s\n").end()
	contains(t, s, "saldrá del grupo", "ya no está en el grupo")
	a.until("a se queda solo", 5*time.Second, func() bool { return a.ve() == "a" })
	if code, s = a.terminal("unlink", "zzz").end(); code != 1 || !strings.Contains(s, "no hay ningún equipo") {
		t.Errorf("%d %s", code, s)
	}
}

// CA-24: with the port taken it says by whom, and what is local goes on working.
func TestPuertoOcupado(t *testing.T) {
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
	a.until("se sabe quién es", 10*time.Second, func() bool { return strings.Contains(a.trun("status").out, pid) })
	contains(t, a.trun("doctor").out, pid)
}

// CA-13: with different versions there is a notice, and the old one updates without cutting
// anything off.
func TestActualizar(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b")
	a, b := c.eq["a"], c.eq["b"]
	a.version("200")
	b.version("100")
	contains(t, c.linkTo("a", "b"), "No llevan la misma versión")
	a.until("se avisa", 5*time.Second, func() bool { return a.relaunched("b").State == "otra_version" })
	contains(t, a.trun("status").out, "otra versión de trun")
	contains(t, a.trun("doctor").out, "VERSION_MISMATCH")
	long := b.cmd("--cores", "1", "sh", "-c", "sleep 4; exit 9")
	long.Start()
	b.until("en marcha", 5*time.Second, func() bool { return len(b.state().Running) == 1 })
	code, s := a.terminal("link").waits("¿Sigo?", "s\n").waits("Todos llevan la misma versión", "").end()
	if code != 0 {
		t.Errorf("%d\n%s", code, s)
	}
	long.Wait()
	if long.ProcessState.ExitCode() != 9 {
		t.Errorf("lo que estaba en marcha terminó con %d", long.ProcessState.ExitCode())
	}
	if v := strings.TrimSpace(b.trun("--version", "--completa").out); !strings.HasSuffix(v, "+200") {
		t.Errorf("b lleva %s", v)
	}
	if a.relaunched("b").State != "en_linea" || a.ve() != "a b" {
		t.Errorf("%+v", a.machines())
	}
}

// Editing config.toml by hand reaches the other machines; with a typo, nothing changes.
func TestAjustesComunes(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b")
	c.linkTo("a", "b")
	a, b := c.eq["a"], c.eq["b"]
	path := filepath.Join(a.home, "config.toml")
	before, _ := os.ReadFile(path)
	os.WriteFile(path, []byte(strings.Replace(string(before), "admit_spacing_s = 0", "admit_spacing_s = 1.5", 1)), 0o600)
	value := func(e *pc) string { return strings.TrimSpace(e.trun("config", "get", "admision.admit_spacing_s").out) }
	b.until("llega a b", 8*time.Second, func() bool { return value(b) == "1.5" })
	os.WriteFile(path, []byte("[admision\nadmit_spacing_s = 9"), 0o600)
	a.until("se avisa", 5*time.Second, func() bool { return strings.Contains(a.trun("status").out, "config.toml tiene un error") })
	if value(b) != "1.5" {
		t.Errorf("la errata llegó a b: %s", value(b))
	}
	if len(a.machines()) != 2 {
		t.Error("se perdió el grupo")
	}
}
