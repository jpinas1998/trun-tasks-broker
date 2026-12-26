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

// compiladas son dos versiones de trun, una más nueva que otra. Se hacen una vez.
var compiladas = sync.OnceValues(func() (string, error) {
	if d := os.Getenv("TRUN_E2E_BIN"); d != "" {
		return d, nil
	}
	d := filepath.Dir(binario)
	for _, f := range []string{"100", "200"} {
		if o, err := exec.Command("go", "build", "-ldflags", "-X trun/internal/version.Fecha="+f, "-o", filepath.Join(d, "trun-"+f), "..").CombinedOutput(); err != nil {
			return "", fmt.Errorf("%s", o)
		}
	}
	return d, nil
})

// version pone en un equipo su propia copia de una de las dos.
func (e *pc) version(f string) {
	e.t.Helper()
	d, err := compiladas()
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

func (e *pc) registro() string {
	b, _ := os.ReadFile(filepath.Join(e.home, "daemon.log"))
	return string(b)
}

func (e *pc) lleva() string { return strings.TrimSpace(e.trun("--version", "--completa").out) }

// Lo que manda un equipo que ya no está vinculado no se instala.
func TestActualizaDesdeUnEchado(t *testing.T) {
	t.Parallel()
	c := nuevaCasa(t, "a", "b")
	a, b := c.eq["a"], c.eq["b"]
	a.version("200")
	b.version("100")
	c.vincula("a", "b")
	largo := b.cmd("--cores", "1", "sh", "-c", "while [ ! -f sigue ]; do sleep 0.2; done; exit 9")
	largo.Start()
	b.hasta("en marcha", 5*time.Second, func() bool { return len(b.estado().EnCurso) == 1 })
	a.terminal("link").espera("¿Sigo?", "s\n")
	b.hasta("b tiene el programa y espera", 10*time.Second, func() bool { return strings.Contains(b.registro(), "actualización lista") })
	b.terminal("unlink", "a").espera("copias de tu código", "n\n").espera("¿Sigo?", "s\n").fin()
	b.escribir(filepath.Join(b.dir, "sigue"), "")
	largo.Wait()
	if n := largo.ProcessState.ExitCode(); n != 9 {
		t.Errorf("lo que estaba en marcha sale %d", n)
	}
	time.Sleep(2 * time.Second) // es cuando se reiniciaba
	if v := b.lleva(); !strings.HasSuffix(v, "+100") || b.ve() != "b" {
		t.Errorf("b lleva %s y ve %s", v, b.ve())
	}
}

// Si dos equipos piden a la vez a un tercero que se actualice, al segundo se le contesta: no
// se queda en «Actualizando…» para siempre (0004, R-13).
func TestActualizaPedidoDosVeces(t *testing.T) {
	t.Parallel()
	c := nuevaCasa(t, "a", "b", "c")
	a, b, z := c.eq["a"], c.eq["b"], c.eq["c"]
	a.version("200")
	z.version("200")
	b.version("100")
	c.vincula("a", "b", "c")
	largo := b.cmd("--cores", "1", "sh", "-c", "while [ ! -f sigue ]; do sleep 0.2; done")
	largo.Start()
	b.hasta("en marcha", 5*time.Second, func() bool { return len(b.estado().EnCurso) == 1 })
	z.hasta("c ve a b", 20*time.Second, func() bool { return z.otra("b").Estado == "otra_version" })
	n, m := a.panel(), z.panel()
	n.bien("POST", "/machines/"+n.clave("b")+"/update", nil, nil)
	b.hasta("tiene el programa y espera", 10*time.Second, func() bool { return strings.Contains(b.registro(), "actualización lista") })
	q := b.panel()
	q.bien("POST", "/machines/"+q.clave("a")+"/update", nil, nil) // con el mismo: ya está en ello
	time.Sleep(500 * time.Millisecond)
	if v := b.otra("a").Aviso; strings.Contains(v, "no se pudo") || strings.Contains(v, "otro equipo") {
		t.Errorf("b dice de a: %q", v)
	}
	m.bien("POST", "/machines/"+m.clave("b")+"/update", nil, nil)
	z.hasta("a c se le contesta", 10*time.Second, func() bool { return strings.Contains(z.otra("b").Aviso, "ya se está actualizando") })
	b.escribir(filepath.Join(b.dir, "sigue"), "")
	largo.Wait()
	z.hasta("y al acabar, está al día", 30*time.Second, func() bool { return z.otra("b").Estado == "en_linea" && z.otra("b").Aviso == "" })
	if v := b.lleva(); !strings.HasSuffix(v, "+200") {
		t.Errorf("b lleva %s", v)
	}
}

// Una errata en config.toml no devuelve a los demás los ajustes de antes al reiniciar.
func TestErrataAlReiniciar(t *testing.T) {
	t.Parallel()
	c := nuevaCasa(t, "a", "b")
	c.vincula("a", "b")
	a, b := c.eq["a"], c.eq["b"]
	valor := func(e *pc) string { return strings.TrimSpace(e.trun("config", "get", "admision.admit_spacing_s").out) }
	a.trun("config", "set", "admision.admit_spacing_s", "1.5")
	b.hasta("llega a b", 8*time.Second, func() bool { return valor(b) == "1.5" })
	b.escribir(filepath.Join(b.home, "config.toml"), "[admision\nerrata")
	b.apagar()
	a.hasta("a ve que no está", 10*time.Second, func() bool { return a.otra("b").Estado == "caida" })
	b.trun("status")
	a.hasta("vuelve", 20*time.Second, func() bool { return a.otra("b").Estado == "en_linea" })
	time.Sleep(time.Second)
	if valor(a) != "1.5" {
		t.Errorf("la errata de b ha devuelto a todos los ajustes viejos: %s", valor(a))
	}
}

// CA-22: con trabajos en marcha se nombran y se cortan, y las copias se borran si se pide.
func TestDesvincularConTrabajos(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b", "c")
	q := t.TempDir()
	a.proyecto("web", map[string]string{"pytest.sh": lento(q, "a")})
	copias := func(e *pc) int { r, _ := filepath.Glob(filepath.Join(e.home, "work", "*", "web*")); return len(r) }
	corre := func() *exec.Cmd { x := a.en("web", "pytest"); x.Start(); return x }
	for _, y := range []struct{ equipo, borrar string }{{"b", "s"}, {"c", "n"}} {
		e := c.eq[y.equipo]
		x := corre()
		ps := apuntados(a.banco, filepath.Join(q, y.equipo))
		a.hasta("a sabe que corre allí", 5*time.Second, func() bool { return strings.Contains(a.trun("status").out, "· "+y.equipo+" ·") })
		if copias(e) != 1 {
			t.Errorf("%s tendría que tener una copia", y.equipo)
		}
		cod, s := a.terminal("unlink", y.equipo).espera("copias de tu código", y.borrar+"\n").espera("¿Sigo?", "s\n").fin()
		if cod != 0 {
			t.Errorf("%d", cod)
		}
		contiene(t, s, "1 trabajo en marcha y se cortará: pytest de web", "Desvinculado")
		muertos(a.banco, 12*time.Second, ps)
		if y.equipo == "b" { // se relanza en c: se corta aquí para empezar de nuevo
			x.Process.Signal(os.Interrupt)
			x.Wait()
			os.Remove(filepath.Join(q, "c"))
			e.hasta("sin copias", 8*time.Second, func() bool { return copias(e) == 0 })
			continue
		}
		x.Wait() // ya no queda otro: termina aquí
		if n := x.ProcessState.ExitCode(); n != 0 {
			t.Errorf("relanzado aquí sale %d", n)
		}
		if copias(e) != 1 {
			t.Error("no se pidió borrar la copia")
		}
	}
}

// Lo que espera a una persona se dice al acabar un trabajo, y un agente no puede quitarlo.
func TestAvisoTrasUnTrabajo(t *testing.T) {
	t.Parallel()
	c := nuevaCasa(t, "a", "b")
	a, b := c.eq["a"], c.eq["b"]
	b.trun("status")
	x := a.terminal("link").espera("Intro para seguir", "\r").espera("¿Los vinculo?", "s\n")
	b.hasta("llega la petición", 10*time.Second, func() bool { return strings.Contains(b.trun("status").out, "quiere vincularse") })
	_, s := b.terminal("sh", "-c", "exit 0").fin()
	contiene(t, s, "exit 0", "quiere vincularse")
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
	contiene(t, b.trun("status").out, "quiere vincularse")
	x.c.Process.Kill()
}
