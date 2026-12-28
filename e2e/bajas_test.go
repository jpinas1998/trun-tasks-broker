package e2e

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// compiled are two versions of trun, one newer than the other. They are built once.
var compiled = sync.OnceValues(func() (string, error) {
	if d := os.Getenv("TRUN_E2E_BIN"); d != "" {
		return d, nil
	}
	d := filepath.Dir(binary)
	for _, f := range []string{"100", "200"} {
		if o, err := exec.Command("go", "build", "-ldflags", "-X trun/internal/version.Date="+f, "-o", filepath.Join(d, "trun-"+f), "..").CombinedOutput(); err != nil {
			return "", fmt.Errorf("%s", o)
		}
	}
	return d, nil
})

// version gives a machine its own copy of one of the two.
func (e *pc) version(f string) {
	e.t.Helper()
	d, err := compiled()
	if err != nil {
		e.t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(d, "trun-"+f))
	if err != nil {
		e.t.Fatal(err)
	}
	e.bin = filepath.Join(e.t.TempDir(), "trun")
	if err := os.WriteFile(e.bin, b, 0o755); err != nil {
		e.t.Fatal(err)
	}
}

func (e *pc) registry() string {
	b, _ := os.ReadFile(filepath.Join(e.home, "daemon.log"))
	return string(b)
}

func (e *pc) carries() string { return strings.TrimSpace(e.trun("--version", "--completa").out) }

// What is sent by a machine that is no longer linked is not installed.
func TestActualizaDesdeUnEchado(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b")
	a, b := c.eq["a"], c.eq["b"]
	a.version("200")
	b.version("100")
	c.linkTo("a", "b")
	long := b.cmd("--cores", "1", "sh", "-c", "while [ ! -f sigue ]; do sleep 0.2; done; exit 9")
	long.Start()
	b.until("en marcha", 5*time.Second, func() bool { return len(b.state().Running) == 1 })
	a.terminal("link").waits("¿Sigo?", "s\n")
	b.until("b tiene el programa y espera", 10*time.Second, func() bool { return strings.Contains(b.registry(), "actualización lista") })
	b.terminal("unlink", "a").waits("copias de tu código", "n\n").waits("¿Sigo?", "s\n").end()
	b.write(filepath.Join(b.dir, "sigue"), "")
	long.Wait()
	if n := long.ProcessState.ExitCode(); n != 9 {
		t.Errorf("lo que estaba en marcha sale %d", n)
	}
	time.Sleep(2 * time.Second) // that is when it used to restart
	if v := b.carries(); !strings.HasSuffix(v, "+100") || b.ve() != "b" {
		t.Errorf("b lleva %s y ve %s", v, b.ve())
	}
}

// If two machines ask a third one to update at once, the second gets an answer: it does not stay
// on "Actualizando…" for ever (0004, R-13).
func TestActualizaPedidoDosVeces(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b", "c")
	a, b, z := c.eq["a"], c.eq["b"], c.eq["c"]
	a.version("200")
	z.version("200")
	b.version("100")
	c.linkTo("a", "b", "c")
	long := b.cmd("--cores", "1", "sh", "-c", "while [ ! -f sigue ]; do sleep 0.2; done")
	long.Start()
	b.until("en marcha", 5*time.Second, func() bool { return len(b.state().Running) == 1 })
	z.until("c ve a b", 20*time.Second, func() bool { return z.relaunched("b").State == "otra_version" })
	n, m := a.panel(), z.panel()
	n.fine("POST", "/machines/"+n.key("b")+"/update", nil, nil)
	b.until("tiene el programa y espera", 10*time.Second, func() bool { return strings.Contains(b.registry(), "actualización lista") })
	q := b.panel()
	q.fine("POST", "/machines/"+q.key("a")+"/update", nil, nil) // with the same one: already on it
	time.Sleep(500 * time.Millisecond)
	if v := b.relaunched("a").Notice; strings.Contains(v, "no se pudo") || strings.Contains(v, "otro equipo") {
		t.Errorf("b dice de a: %q", v)
	}
	m.fine("POST", "/machines/"+m.key("b")+"/update", nil, nil)
	z.until("a c se le contesta", 10*time.Second, func() bool { return strings.Contains(z.relaunched("b").Notice, "ya se está actualizando") })
	b.write(filepath.Join(b.dir, "sigue"), "")
	long.Wait()
	z.until("y al acabar, está al día", 30*time.Second, func() bool { return z.relaunched("b").State == "en_linea" && z.relaunched("b").Notice == "" })
	if v := b.carries(); !strings.HasSuffix(v, "+200") {
		t.Errorf("b lleva %s", v)
	}
}

// A typo in config.toml does not give the others back their earlier settings on restarting.
func TestErrataAlReiniciar(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b")
	c.linkTo("a", "b")
	a, b := c.eq["a"], c.eq["b"]
	value := func(e *pc) string { return strings.TrimSpace(e.trun("config", "get", "admision.admit_spacing_s").out) }
	a.trun("config", "set", "admision.admit_spacing_s", "1.5")
	b.until("llega a b", 8*time.Second, func() bool { return value(b) == "1.5" })
	b.write(filepath.Join(b.home, "config.toml"), "[admision\nerrata")
	b.shutDown()
	a.until("a ve que no está", 10*time.Second, func() bool { return a.relaunched("b").State == "caida" })
	b.trun("status")
	a.until("vuelve", 20*time.Second, func() bool { return a.relaunched("b").State == "en_linea" })
	time.Sleep(time.Second)
	if value(a) != "1.5" {
		t.Errorf("la errata de b ha devuelto a todos los ajustes viejos: %s", value(a))
	}
}

// CA-22: with running jobs, they are named and cut off, and the copies are deleted if asked to.
func TestDesvincularConTrabajos(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b", "c")
	q := t.TempDir()
	a.project("web", map[string]string{"pytest.sh": slow(q, "a")})
	copies := func(e *pc) int { r, _ := filepath.Glob(filepath.Join(e.home, "work", "*", "web*")); return len(r) }
	runs := func() *exec.Cmd { x := a.en("web", "pytest"); x.Start(); return x }
	for _, y := range []struct{ peer, erase string }{{"b", "s"}, {"c", "n"}} {
		e := c.eq[y.peer]
		x := runs()
		ps := notedOnes(a.bench, filepath.Join(q, y.peer))
		a.until("a sabe que corre allí", 5*time.Second, func() bool { return strings.Contains(a.trun("status").out, "· "+y.peer+" ·") })
		if copies(e) != 1 {
			t.Errorf("%s tendría que tener una copia", y.peer)
		}
		code, s := a.terminal("unlink", y.peer).waits("copias de tu código", y.erase+"\n").waits("¿Sigo?", "s\n").end()
		if code != 0 {
			t.Errorf("%d", code)
		}
		contains(t, s, "1 trabajo en marcha y se cortará: pytest de web", "Desvinculado")
		dead(a.bench, 12*time.Second, ps)
		if y.peer == "b" { // it is relaunched on c: it is cut off here to start over
			x.Process.Signal(os.Interrupt)
			x.Wait()
			os.Remove(filepath.Join(q, "c"))
			e.until("sin copias", 8*time.Second, func() bool { return copies(e) == 0 })
			continue
		}
		x.Wait() // no other one is left: it ends here
		if n := x.ProcessState.ExitCode(); n != 0 {
			t.Errorf("relanzado aquí sale %d", n)
		}
		if copies(e) != 1 {
			t.Error("no se pidió borrar la copia")
		}
	}
}

// What is waiting for a person is said when a job ends, and an agent cannot remove it.
func TestAvisoTrasUnTrabajo(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b")
	a, b := c.eq["a"], c.eq["b"]
	b.trun("status")
	x := a.terminal("link").waits("Intro para seguir", "\r").waits("¿Los vinculo?", "s\n")
	b.until("llega la petición", 10*time.Second, func() bool { return strings.Contains(b.trun("status").out, "quiere vincularse") })
	_, s := b.terminal("sh", "-c", "exit 0").end()
	contains(t, s, "exit 0", "quiere vincularse")
	if r := b.trun("sh", "-c", "exit 0"); strings.Contains(r.err, "quiere vincularse") {
		t.Errorf("a un agente no se le dice: %s", r.err)
	}
	s = b.trun("status", "--json").out
	m := regexp.MustCompile(`"id": "([^"]+)"`).FindStringSubmatch(s)
	if m == nil {
		t.Fatalf("sin aviso en %s", s)
	}
	for _, x := range []string{`"accion":"cerrar_aviso","cuerpo":{"id":"` + m[1] + `"}`, `"accion":"responder","cuerpo":{"id":"` + m[1] + `","si":true}`, `"accion":"limpiar"`} {
		k, err := net.Dial("unix", filepath.Join(b.home, "trun.sock"))
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintln(k, `{"t":"accion",`+x+`}`)
		k.SetReadDeadline(time.Now().Add(2 * time.Second))
		o := make([]byte, 4096)
		n, _ := k.Read(o)
		k.Close()
		if !strings.Contains(string(o[:n]), "solo puede hacerlo una persona") {
			t.Errorf("%s sin una persona: %s", x, o[:n])
		}
	}
	contains(t, b.trun("status").out, "quiere vincularse")
	x.c.Process.Kill()
}
