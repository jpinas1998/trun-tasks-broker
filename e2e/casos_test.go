package e2e

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// Cases of 0003 in which a result from another machine could be misleading, or lose something of
// the person's.

func reads(f string) string { b, _ := os.ReadFile(f); return string(b) }

// learns rereads on each machine which programs there are, and waits for a to know.
func (e *pc) learns(other *pc, what string) {
	e.t.Helper()
	other.trun("config", "set", "limpieza.log_ttl_days", "15")
	e.until("sabe que hay "+what, 15*time.Second, func() bool { return strings.Contains(e.trun("status", "--json").out, `"`+what) })
}

// CA-9 and D-23: it is only taken as good if it is known to fail for the same reason.
func TestRemotoPorBueno(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b")
	// b cannot even load the tests; here there is a really red one. Afterwards it is fixed.
	d := a.project("api", map[string]string{"pytest.sh": `echo "corre en $EQUIPO"
[ $EQUIPO = b ] && { echo "ImportError while loading conftest: no module psycopg"; exit 4; }
[ -f arreglado ] || { echo "FAILED t.py::t_x - no"; echo "1 failed, 3 passed in 0.01s"; exit 1; }
` + passes})
	a.agent("api", "pytest").es(t, "allí no cargan", 1, "1 failed", "!psycopg", "deja de recibir este comando", "!por bueno")
	a.write(filepath.Join(d, "arreglado"), "")
	a.agent("api", "pytest").es(t, "arreglado", 0, "corre en a", "!se repite")
	a.agent("api", "pytest", "-q").es(t, "otro comando se prueba allí", 0, "corre en a", "!psycopg", "se repite aquí")

	// Both fail without saying how many tests, and for different things: nothing is recorded.
	a.project("raro", map[string]string{"pytest.sh": `[ $EQUIPO = b ] && { echo "sin base de datos"; exit 3; }; echo "error de sintaxis"; exit 3` + "\n"})
	a.agent("raro", "pytest").es(t, "por otra cosa", 3, "error de sintaxis", "no se sabe si es por lo mismo")
	a.agent("raro", "pytest").es(t, "otra vez", 3, "error de sintaxis", "se repite aquí")
	a.project("igual", map[string]string{"pytest.sh": "echo \"error de sintaxis 0x$$\"; exit 3\n"})
	a.agent("igual", "pytest").es(t, "por lo mismo", 3, "por bueno")
	a.agent("igual", "pytest").es(t, "ya no se repite", 3, "!se repite", "por wifi")

	// The suite passing says nothing about the tests it leaves out.
	a.project("fuera", map[string]string{"pytest.sh": `echo "corre en $EQUIPO"
[ $# = 0 ] || [ $EQUIPO = a ] || { echo "FAILED t.py::t_bd - sin base"; echo "1 failed in 0.01s"; exit 1; }
` + passes})
	a.agent("fuera", "pytest").es(t, "la batería", 0, "corre en b")
	a.agent("fuera", "pytest", "-m", "integration").es(t, "los de integración", 0, "corre en a", "!corre en b", "deja de recibir pytest")
}

// R-18 and CA-37: nothing of the person's is deleted or overwritten, and if it is repeated here
// nothing is touched.
func TestRemotoNoPisa(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b")
	d := a.project("api", map[string]string{".trun.toml": "[perfil.test]\nsalidas = [\"informes\", \"*.csv\"]\n", "pytest.sh": `echo "corre en $EQUIPO"
mkdir -p informes; echo $EQUIPO > informes/r.html; echo $EQUIPO > salida.csv; sleep 1.5; [ $EQUIPO = a ] || [ -f pasa ] || { echo "FAILED t.py::t_x - no"; echo "1 failed in 0.01s"; exit 1; }
` + passes})
	a.write(filepath.Join(d, "informes", "notas.md"), "versión 1")
	a.write(filepath.Join(d, "datos.csv"), "lo mío")
	a.agent("api", "pytest").es(t, "se repite", 0, "corre en a", "deja de recibir")
	if reads(d+"/informes/notas.md") != "versión 1" || reads(d+"/datos.csv") != "lo mío" || reads(d+"/informes/r.html") != "a\n" || reads(d+"/salida.csv") != "a\n" {
		t.Error("al repetirse aquí, lo de aquí")
	}
	a.write(filepath.Join(d, "pasa"), "")
	go func() {
		time.Sleep(1200 * time.Millisecond)
		a.write(filepath.Join(d, "informes", "notas.md"), "versión 2")
		a.write(filepath.Join(d, "informes", "nuevo.md"), "nuevo")
	}()
	a.launches("api", "--host", "b", "pytest").es(t, "verde", 0, "corre en b")
	if reads(d+"/informes/notas.md") != "versión 2" || reads(d+"/informes/nuevo.md") != "nuevo" || reads(d+"/datos.csv") != "lo mío" || reads(d+"/informes/r.html") != "b\n" || reads(d+"/salida.csv") != "b\n" {
		t.Errorf("%q %q %q %q", reads(d+"/informes/notas.md"), reads(d+"/informes/nuevo.md"), reads(d+"/datos.csv"), reads(d+"/informes/r.html"))
	}
	if m, _ := filepath.Glob(filepath.Join(d, ".trun-*")); len(m) > 0 {
		t.Errorf("queda %q", m)
	}

	// A report that git does not ignore is not "the code changed" (CA-26).
	a.project("inf", map[string]string{"pytest.sh": `for x; do case $x in --junitxml=*) echo "$EQUIPO" > "${x#*=}";; esac; done
[ $EQUIPO = a ] || { echo "FAILED t.py::t_bd - sin base"; echo "1 failed in 0.01s"; exit 1; }
` + passes})
	a.agent("inf", "pytest", "--junitxml=r.xml").es(t, "informe", 0, "!El código cambió", "deja de recibir pytest")

	// A report inside a declared output comes back once.
	d = a.project("cob", map[string]string{".gitignore": "coverage\n", ".trun.toml": "[perfil.test]\nsalidas = [\"coverage\"]\n",
		"pytest.sh": "mkdir -p coverage; echo $PWD > coverage/coverage.xml; echo y > coverage/otro\n" + passes})
	a.launches("cob", "--host", "b", "pytest", "--cov-report=xml:coverage/coverage.xml").es(t, "se solapan", 0, "!SYNC_FAILED")
	real, _ := filepath.EvalSymlinks(d)
	if reads(d+"/coverage/coverage.xml") != real+"\n" || reads(d+"/coverage/otro") != "y\n" {
		t.Errorf("%q", reads(d+"/coverage/coverage.xml"))
	}
}

// R-25: a script is not run twice, however it ends.
func TestRemotoUnaVez(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b", "c")
	q := t.TempDir()
	a.project("envia", map[string]string{".trun.toml": "[perfil.script]\nsalidas = []\n", "x.sh": "echo \"correo desde $EQUIPO\" >> " + q + "/hecho\nno_existe_esto\n"})
	a.agent("envia", "sh", "x.sh").es(t, "acaba en 127", 127, "no_existe_esto", "!REMOTE_PATH_MISSING")
	if h := reads(q + "/hecho"); h != "correo desde b\n" {
		t.Errorf("veces: %q", h)
	}
	if s := a.trun("status").out; strings.Contains(s, "no recibe") {
		t.Errorf("no se marca a nadie: %s", s)
	}
}

// R-20 and R-21: when a mark stops holding, and that it does not count where it is launched.
func TestRemotoMarcas(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b", "c")
	b := c.eq["b"]
	// A program that machines do not announce.
	for _, n := range []string{"a", "c"} {
		c.eq[n].program("revisa", `echo "revisa en $EQUIPO"`)
	}
	a.project("lint", map[string]string{".trun.toml": "[perfil.script]\nsalidas = []\n"})
	a.launches("lint", "revisa").es(t, "falta en b", 0, "revisa en c", "no tiene revisa")
	a.launches("lint", "revisa").es(t, "marcado", 0, "revisa en c")
	b.program("revisa", `echo "revisa en $EQUIPO"`)
	a.launches("lint", "--host", "b", "revisa").es(t, "ya está", 0, "revisa en b")
	a.until("b deja de estar marcado", 5*time.Second, func() bool { return !strings.Contains(a.trun("status").out, "no recibe") })
	a.launches("lint", "revisa").es(t, "vuelve a b", 0, "revisa en b")

	// b launches something that fails on a and passes on b: a is marked for the others, not for
	// itself.
	fs := map[string]string{".trun.toml": "[proyecto]\nnombre = \"api\"\n", ".gitignore": "base\n", "pytest.sh": `echo "corre en $EQUIPO"
[ -f base ] || { echo "FAILED t.py::t_bd - sin base"; echo "1 failed in 0.01s"; exit 1; }
` + passes}
	a.write(filepath.Join(a.project("api", fs), "base"), "")
	b.write(filepath.Join(b.project("api", fs), "base"), "")
	a.order("a", "b", "c")
	b.until("orden", 5*time.Second, func() bool { return b.ve() == "a b c" })
	b.agent("api", "pytest").es(t, "b lanza", 0, "corre en b", "deja de recibir")
	a.agent("api", "pytest").es(t, "a lanza lo suyo", 0, "corre en a", "!se repite")
}

// R-7: what is missing here may be on another, even if the machines do not announce it.
func TestRemotoFaltaAqui(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	b := c.eq["b"]
	b.program("solo-b", `echo "en $EQUIPO"; exit $1`)
	a.project("p", map[string]string{".trun.toml": "[perfil.script]\nsalidas = []\nrepetir = true\n"})
	a.launches("p", "solo-b", "0").es(t, "está en b", 0, "en b")
	a.launches("p", "solo-b", "5").es(t, "falla y aquí no se puede comprobar", 5, "en b", "!se repite aquí")
	a.launches("p", "no-esta").es(t, "en ninguno", 127, "no tiene no-esta")
	b.trun("drain", "b")
	a.until("b no recibe", 5*time.Second, func() bool { return !a.relaunched("b").Use })
	t0 := time.Now()
	a.launches("p", "no-esta").es(t, "mal escrito y nadie más", 127, "COMMAND_NOT_FOUND")
	if time.Since(t0) > 5*time.Second {
		t.Error("no hay que esperar a nadie por un comando mal escrito")
	}
}

// R-7 and CA-22: what this machine cannot do leaves even if trun does not know what it leaves
// behind.
func TestRemotoRequiere(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	b := c.eq["b"]
	b.program("deno", "mkdir -p dist; echo v > dist/v.mp4; echo hecho en $EQUIPO")
	a.learns(b, "deno")
	a.project("p", map[string]string{".gitignore": "dist\n", ".trun.toml": "[tarea.video]\nrun = \"sh x.sh\"\nrequiere = [\"deno\"]\n[tarea.dos]\nrun = \"sh x.sh > r.txt\"\nrequiere = [\"deno\"]\n", "x.sh": "deno\n"})
	a.launches("p", "video").es(t, "sin salidas declaradas", 0, "hecho en b", "FILES_LEFT", "dist")
	a.launches("p", "--host", "b", "sh", "x.sh").es(t, "con --host también se cuenta lo ignorado", 0, "hecho en b", "FILES_LEFT", "dist")
	a.trun("config", "set", "admision.espera_equipo_s", "2")
	a.trun("drain", "b")
	a.until("b no recibe", 5*time.Second, func() bool { return !a.relaunched("b").Use })
	a.launches("p", "video").es(t, "nadie más puede", 75, "PEER_UNREACHABLE", "espera a b («Usar» está apagado)")
	t0 := time.Now()
	a.launches("p", "--max-wait", "5", "video").es(t, "--max-wait manda", 75, "QUEUE_TIMEOUT")
	if d := time.Since(t0); d < 4500*time.Millisecond {
		t.Errorf("ha esperado %s", d)
	}
}

// CA-6 and R-8: the project opened through a link, and paths that leave it in a roundabout way.
func TestRemotoRutas(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b")
	d := a.project("real", map[string]string{"tests/t.py": "x\n", "pytest.sh": `d=$(cd "$(dirname "$1")" && pwd -P); case $d in "$(pwd -P)"*) echo "en la copia de $EQUIPO";; *) echo "fuera de la copia";; esac
for x; do case $x in --junitxml=*) echo $EQUIPO > "${x#*=}";; esac; done
` + passes})
	l := filepath.Join(a.dir, "enlace")
	if err := os.Symlink(d, l); err != nil {
		t.Fatal(err)
	}
	a.launches("enlace", "pytest", filepath.Join(l, "tests/t.py"), "--junitxml="+l+"/r.xml").es(t, "por el enlace", 0, "en la copia de b", "!FILES_LEFT")
	if reads(d+"/r.xml") != "b\n" {
		t.Errorf("el informe: %q", reads(d+"/r.xml"))
	}
	for _, f := range []string{"./../fuera.py", "tests/../../fuera.py", "--rootdir=./../x"} {
		a.launches("real", "--dry-run", "pytest", f).es(t, f, 0, "fuera del proyecto")
	}
	h := filepath.Join(a.ts, "casa") // the home folder, also if it is a repository
	a.write(filepath.Join(h, "guiones", "pytest.sh"), "echo \"corre en $EQUIPO\"\n"+passes)
	a.git(h, "init", "-q", "-b", "main")
	x := a.cmd("pytest")
	x.Dir = filepath.Join(h, "guiones")
	x.Env = append(x.Env, "HOME="+h)
	r := runCmd(x)
	r.es(t, "carpeta personal", 0, "!corre en b")
}

// RF-56: `trun unlock` does not release what is being asked for at that moment.
func TestRemotoDesatascar(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	a.project("api", map[string]string{"pytest.sh": passes})
	c.eq["b"].wifi.freeze(true)
	x := a.en("api", "pytest")
	doneCh := make(chan output, 1)
	go func() { doneCh <- runCmd(x) }()
	a.until("está en la cola", 5*time.Second, func() bool { return len(a.state().Queue) == 1 })
	a.trun("unlock", "b")
	time.Sleep(time.Second)
	c.eq["b"].wifi.freeze(false)
	select {
	case r := <-doneCh:
		r.es(t, "acaba", 0, "1 passed")
	case <-time.After(30 * time.Second):
		_ = x.Process.Kill()
		t.Errorf("se ha quedado colgado:\n%s", a.registry())
	}
}

// RNF-14: a secret of the other machine is not stored on this one either.
func TestRemotoSecretos(t *testing.T) {
	t.Parallel()
	const value = "no-es-de-verdad-123"
	c, a := sharing(t, "a", "b")
	b := c.eq["b"]
	for _, f := range []string{".profile", ".zshrc"} {
		p := filepath.Join(b.ts, "casa", f)
		b.write(p, reads(p)+"export GITLAB_TOKEN="+value+"\n")
	}
	b.program("deno", "true") // to know when it has reread its environment
	a.learns(b, "deno")
	a.project("api", map[string]string{"pytest.sh": "echo \"Authorization: Bearer $GITLAB_TOKEN\"\n" + passes})
	a.launches("api", "--host", "b", "pytest").es(t, "imprime", 0, "Bearer "+value) // the output is not touched
	o, _ := exec.Command("grep", "-rls", value, a.home, b.home).Output()
	if len(o) > 0 {
		t.Errorf("guardado en %s", o)
	}
	if l, _ := exec.Command("grep", "-rh", "Authorization", filepath.Join(a.home, "logs")).Output(); !strings.Contains(string(l), "Bearer ***") {
		t.Errorf("%q", l)
	}
}

// CA-14: a command that ignores Ctrl-C does not last more than 12 s either.
func TestRemotoSordo(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b")
	q := t.TempDir()
	a.project("api", map[string]string{"pytest.sh": "trap '' INT TERM; echo $$ >> " + q + "/b; echo $$ >> " + q + "/b; while :; do sleep 1; done\n"})
	x := a.en("api", "--host", "b", "pytest")
	if err := x.Start(); err != nil {
		t.Fatal(err)
	}
	ps := notedOnes(a.bench, filepath.Join(q, "b"))
	_ = x.Process.Signal(syscall.SIGINT)
	dead(a.bench, 12*time.Second, ps[:1])
	if _ = x.Wait(); x.ProcessState.ExitCode() == 0 {
		t.Error("cancelado no es un éxito")
	}
}

// CA-13, CA-26, CA-36 and R-9: what builds leave.
func TestRemotoBuilds(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	for _, e := range c.eq {
		e.program("vite", `exec sh ./vite.sh "$@"`)
	}
	d := a.project("vite", map[string]string{".gitignore": "build\n", "vite.sh": "mkdir -p build/client; echo $EQUIPO > build/client/x\n"})
	a.launches("vite", "vite", "build", "--outDir", "build/client").es(t, "salida dentro de una carpeta ignorada", 0, "!se repite", "por wifi")
	if reads(d+"/build/client/x") != "b\n" {
		t.Errorf("%q", reads(d+"/build/client/x"))
	}
	d = a.project("tsc", map[string]string{"tsc.sh": "echo corre en $EQUIPO; echo {} > tsconfig.tsbuildinfo\n"})
	a.launches("tsc", "tsc", "--noEmit").es(t, "incremental", 0, "corre en b", "!se repite", "!FILES_LEFT")
	if _, err := os.Stat(d + "/tsconfig.tsbuildinfo"); err == nil {
		t.Error("su caché es de allí")
	}
	a.project("elf", map[string]string{".gitignore": ".next\n", "next.sh": "mkdir -p .next; printf '\\177ELFxxxx' > .next/sharp.node\n"})
	if r := a.launches("elf", "next", "build"); strings.Contains(r.err, "FOREIGN_BINARIES") != (exec.Command("test", "-e", "/proc").Run() != nil) {
		t.Errorf("programas de otro sistema: %s", r.err)
	}
	a.project("sigue", map[string]string{".next/quien": "x\n", "next.sh": "echo $EQUIPO > .next/quien; echo corre en $EQUIPO\n"})
	a.launches("sigue", "next", "build").es(t, "git sigue la salida", 0, "corre en a", "No salió de este equipo: git sigue lo que deja (.next)")

	// The line proposed can be pasted and works: with more than one output, and from a
	// subfolder.
	paste := func(r output, where string) string {
		_, l, _ := strings.Cut(r.err, "`"+where+" = ")
		l, _, _ = strings.Cut(l, "`")
		return where + " = " + l + "\n"
	}
	d = a.project("mas", map[string]string{".gitignore": ".next\nfuera\n", "next.sh": "mkdir -p .next fuera; echo $EQUIPO > .next/x; echo $EQUIPO > fuera/x\n"})
	r := a.launches("mas", "next", "build")
	r.es(t, "deja de más", 0, "se repite aquí")
	a.write(filepath.Join(d, ".trun.toml"), "[perfil.build]\n"+paste(r, "salidas"))
	a.launches("mas", "next", "build").es(t, "declarado", 0, "!CONFIG_INVALID", "por wifi")
	if reads(d+"/fuera/x") != "b\n" {
		t.Errorf("%q", reads(d+"/fuera/x"))
	}
	d = a.project("mono", map[string]string{".gitignore": ".next\n.env.local\n", "apps/web/next.sh": "mkdir -p .next; echo ve $(cat .env.local)\n", "apps/web/.trun.toml": "\n"})
	a.write(filepath.Join(d, "apps/web/.env.local"), "X=1")
	r = a.launches("mono/apps/web", "next", "build")
	r.es(t, "con .env", 0, "`incluir = [\".env.local\"]`")
	a.write(filepath.Join(d, "apps/web/.trun.toml"), "[copia]\n"+paste(r, "incluir"))
	a.launches("mono/apps/web", "next", "build").es(t, "declarado", 0, "ve X=1", "por wifi")
}

// CA-16: each case that stays here, with --dry-run.
func TestRemotoSeQuedan(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	for _, e := range c.eq {
		for _, p := range []string{"npm", "vitest", "jest"} {
			e.program(p, "echo "+p)
		}
	}
	a.project("p", map[string]string{"package.json": `{"scripts":{"test":"vitest run","test:mira":"jest --watch","test:w":"vitest watch","test:u":"vitest run --update"}}`})
	for cmd, por := range map[string]string{"npm run test:mira": "watch", "npm run test:w": "watch", "npm test -- --watch": "watch", "npm run test:u": "reescribe", "jest -u": "reescribe", "jest -o": "historial",
		"pytest /usr/share/x": "fuera del proyecto", "vitest run --changed": "historial"} {
		a.launches("p", append([]string{"--dry-run"}, strings.Fields(cmd)...)...).es(t, cmd, 0, por)
	}
	s := a.project("sub", map[string]string{"x": "x"})
	m := a.project("con", map[string]string{"pytest.sh": passes})
	a.git(m, "-c", "protocol.file.allow=always", "-c", "user.name=x", "-c", "user.email=x@x", "submodule", "add", "-q", s, "lib")
	a.launches("con", "--dry-run", "pytest").es(t, "submódulo", 0, "otro repositorio dentro (lib)")
	g := filepath.Join(a.dir, "gorda") // more than 500 MB without git
	_ = os.MkdirAll(g, 0o755)
	f, err := os.Create(filepath.Join(g, "f"))
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Truncate(501 << 20)
	f.Close()
	a.launches("gorda", "--dry-run", "pytest").es(t, "gorda", 0, "pasa de 500 MB")
	a.project("env", map[string]string{".gitignore": "config/\n.next\n", "next.sh": "mkdir -p .next\n"})
	a.write(filepath.Join(a.dir, "env", "config", ".env"), "X=1")
	a.launches("env", "--dry-run", "next", "build").es(t, ".env en una carpeta ignorada", 0, "config/.env")
	v := filepath.Join(a.dir, "suelta") // without git, vendor may be code
	a.write(filepath.Join(v, "vendor", "lib.py"), "x")
	a.write(filepath.Join(v, "pytest.sh"), "echo corre en $EQUIPO; [ -f vendor/lib.py ] || exit 1\n"+passes)
	a.launches("suelta", "pytest").es(t, "sin git", 0, "corre en b")
	a.trun("drain", "a")
	a.launches("p", "jest", "-u").es(t, "«Usar» apagado y no puede salir", 0, "no recibe trabajos, pero este no puede salir de él")
	a.project("pro", map[string]string{".trun.toml": "[perfil.test]\nvuelta_a_local = \"prohibir\"\n"})
	a.launches("pro", "pytest", "--snapshot-update").es(t, "prohibir y no puede salir", 75, "FALLBACK_FORBIDDEN")
}

// CA-28 and CA-34: `avisar` and `prohibir`, and checking here with "Use" switched off.
func TestRemotoVuelta(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	a.trun("config", "set", "admision.espera_equipo_s", "2")
	a.project("pro", map[string]string{".trun.toml": "[perfil.test]\nvuelta_a_local = \"prohibir\"\n", "pytest.sh": "echo corre en $EQUIPO\n" + passes})
	a.project("avi", map[string]string{".trun.toml": "[perfil.test]\nvuelta_a_local = \"avisar\"\n", "pytest.sh": "echo corre en $EQUIPO\n" + passes})
	a.project("rojo", map[string]string{"pytest.sh": `[ $EQUIPO = a ] || { echo "1 failed in 0.01s"; exit 1; }; echo corre en $EQUIPO` + "\n" + passes})
	a.trun("drain", "a")
	a.agent("rojo", "pytest").es(t, "se comprueba aquí aunque no reciba", 0, "corre en a", "deja de recibir")
	a.trun("undrain", "a")
	a.launches("avi", "pytest").es(t, "avisar, en b", 0, "corre en b", "!No equivalente")
	a.order("a", "b")
	a.launches("avi", "pytest").es(t, "avisar, aquí por orden", 0, "corre en a", "!No equivalente")
	a.launches("pro", "pytest").es(t, "prohibir, aunque sea el primero", 0, "corre en b")
	c.eq["b"].shutDown()
	a.until("cae", 20*time.Second, func() bool { return a.relaunched("b").State == "caida" })
	a.launches("pro", "pytest").es(t, "prohibir sin nadie", 75, "FALLBACK_FORBIDDEN")
	a.order("b", "a")
	a.launches("avi", "pytest").es(t, "avisar, nadie más", 0, "corre en a", "No equivalente")
}

// CA-29 and CA-30: the copy fails on a machine; one without disk; and the copy of a deleted
// folder.
func TestRemotoCopias(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b", "c")
	b := c.eq["b"]
	d := a.project("p", map[string]string{"pytest.sh": "echo corre en $EQUIPO\n" + passes})
	a.launches("p", "pytest").es(t, "va a b", 0, "corre en b")
	present := func() int { g, _ := filepath.Glob(filepath.Join(b.home, "work", "*", "p@*")); return len(g) }
	if present() != 1 {
		t.Fatal("sin copia en b")
	}
	if err := os.RemoveAll(d); err != nil {
		t.Fatal(err)
	}
	if code, s := a.terminal("prune").end(); code != 0 {
		t.Errorf("%d %s", code, s)
	}
	a.until("se borra su copia", 10*time.Second, func() bool { return present() == 0 })

	ms, _ := filepath.Glob(filepath.Join(b.home, "mirrors", "*"))
	if len(ms) != 1 {
		t.Fatal(ms)
	}
	m := ms[0]
	_ = os.Chmod(m, 0o500)
	t.Cleanup(func() { _ = os.Chmod(m, 0o700) })
	a.project("q", map[string]string{"pytest.sh": "echo corre en $EQUIPO\n" + passes})
	if os.Getuid() != 0 {
		a.launches("q", "pytest").es(t, "la copia falla en b", 0, "corre en c", "SYNC_FAILED", "b: falló la copia")
	}
	_ = os.Chmod(m, 0o700)
	b.trun("config", "set", "limpieza.min_free_gb", "1000000")
	a.until("b no recibe", 10*time.Second, func() bool { return strings.Contains(a.trun("status").out, "poco disco") })
	a.launches("q", "pytest").es(t, "poco disco", 0, "corre en c")
}

// CA-8: two clones of the same project launched from two machines.
func TestRemotoClones(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b", "c")
	z := c.eq["c"]
	q := t.TempDir()
	g := "cat quien; echo entra >> " + q + "/l; sleep 1; echo sale >> " + q + "/l\n" + passes
	a.git(a.project("uno", map[string]string{"pytest.sh": g, "quien": "soy de a\n"}), "remote", "add", "origin", "https://github.com/Acme/API.git")
	z.git(z.project("dos", map[string]string{"pytest.sh": g, "quien": "soy de c\n"}), "remote", "add", "origin", "git@github.com:acme/api")
	var w sync.WaitGroup
	w.Go(func() { a.launches("uno", "--host", "b", "--cores", "1", "pytest").es(t, "a", 0, "soy de a") })
	w.Go(func() { z.launches("dos", "--host", "b", "--cores", "1", "pytest").es(t, "c", 0, "soy de c") })
	w.Wait()
	if l := reads(q + "/l"); l != "entra\nsale\nentra\nsale\n" {
		t.Errorf("a la vez: %q", l)
	}
	if ws, _ := filepath.Glob(filepath.Join(c.eq["b"].home, "work", "*", "*")); len(ws) != 2 {
		t.Errorf("%q", ws)
	}
}

// CA-1 with the default pause: three at once that fit on the first one all go to it.
func TestRemotoPausa(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b", "c")
	for _, e := range c.eq {
		e.trun("config", "set", "admision.admit_spacing_s", "1.5")
	}
	var w sync.WaitGroup
	for i := range 3 {
		n := fmt.Sprint("p", i)
		a.project(n, map[string]string{"pytest.sh": "echo corre en $EQUIPO; sleep 4\n" + passes})
		w.Go(func() { a.launches(n, "--cores", "1", "pytest").es(t, n, 0, "corre en b") })
	}
	w.Wait()
}

// R-31: if it is cut off while being checked here, what came out there is shown; and a huge
// output is let go, and it is said.
func TestRemotoRepeticion(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b")
	q := t.TempDir()
	a.project("p", map[string]string{"pytest.sh": `echo "corre en $EQUIPO"; [ $EQUIPO = a ] && { echo > ` + q + `/aqui; sleep 30; }; echo "1 failed in 0.01s"; exit 1` + "\n"})
	x := a.en("p", "pytest")
	x.Env = append(x.Env, "CLAUDECODE=1")
	go func() {
		for range 200 {
			if _, err := os.Stat(q + "/aqui"); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		time.Sleep(300 * time.Millisecond)
		_ = x.Process.Signal(syscall.SIGINT)
	}()
	r := runCmd(x)
	r.es(t, "cortado al repetir", 130, "corre en b", "no se llegó a comprobar")
	a.project("g", map[string]string{"pytest.sh": `[ $EQUIPO = a ] || { head -c 36000000 /dev/zero | tr '\0' x; echo; echo "1 failed in 0.01s"; exit 1; }
` + passes})
	r = a.agent("g", "pytest")
	if r.code != 0 || len(r.out) < 36000000 || !strings.Contains(r.err, "la salida pasa de 32 MB") {
		t.Errorf("sale %d con %d bytes: %s", r.code, len(r.out), r.err)
	}
}

// R-4 and R-11: reading the project is part of the copy, not of what the test takes.
func TestRemotoHabitual(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b")
	a.trun("config", "set", "admision.local_preference_s", "1")
	d := a.project("p", map[string]string{"pytest.sh": "echo corre en $EQUIPO\n" + passes})
	for i := range 60 {
		_ = os.MkdirAll(filepath.Join(d, fmt.Sprint("d", i)), 0o755)
		for j := range 150 {
			_ = os.WriteFile(filepath.Join(d, fmt.Sprint("d", i), fmt.Sprint(j, ".txt")), []byte(fmt.Sprint(i, j, strings.Repeat("x", 500))), 0o644)
		}
	}
	a.launches("p", "pytest").es(t, "primera", 0, "corre en b")
	a.launches("p", "pytest").es(t, "suele durar milisegundos", 0, "corre en a")
}

// R-8 and R-18: a known build does not leave if its folder is a repository: it would be lost.
func TestRemotoSalidaConRepo(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	for _, e := range c.eq {
		e.program("vite", `exec sh ./vite.sh "$@"`)
	}
	d := a.project("web", map[string]string{".gitignore": "dist\n", "vite.sh": "mkdir -p dist; echo $EQUIPO > dist/index.html\n"})
	pub := filepath.Join(d, "dist")
	a.write(filepath.Join(pub, "CNAME"), "mi.dominio\n")
	a.git(pub, "init", "-q", "-b", "gh-pages")
	a.git(pub, "add", "-A")
	a.git(pub, "-c", "user.name=x", "-c", "user.email=x@x", "commit", "-qm", "publicado")
	a.launches("web", "--dry-run", "vite", "build").es(t, "por qué se queda", 0, "repositorio")
	a.launches("web", "vite", "build").es(t, "build", 0)
	if s := a.git(pub, "log", "--oneline"); !strings.Contains(s, "publicado") || reads(pub+"/index.html") != "a\n" {
		t.Errorf("%q %q", s, reads(pub+"/index.html"))
	}
}

// R-9: what only deletes stays, or it would delete nothing here.
func TestRemotoSoloBorra(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	for _, e := range c.eq {
		e.program("npm", `[ "$1" = run ] && exec sh -c "rm -rf dist"; exit 0`)
	}
	a.learns(c.eq["b"], "npm")
	d := a.project("p", map[string]string{".gitignore": "dist\n", "package.json": `{"scripts":{"clean":"rm -rf dist"}}`})
	for _, cmd := range [][]string{{"npm", "run", "clean"}, {"rm", "-rf", "dist"}} {
		a.write(filepath.Join(d, "dist", "x"), "x")
		a.launches("p", cmd...).es(t, strings.Join(cmd, " "), 0)
		if reads(d+"/dist/x") != "" {
			t.Errorf("%v no ha borrado nada aquí", cmd)
		}
	}
}

// D-20: a pipe that closes without data before the job leaves is not a cut.
func TestRemotoTuberiaQueSeCierra(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b")
	a.project("p", map[string]string{"pytest.sh": "echo corre en $EQUIPO\n" + passes})
	for _, s := range []string{"0.06", "0.08", "0.1", "0.15"} {
		x := a.en("p")
		y := exec.Command("sh", "-c", "sleep "+s+" | "+a.bin+" --host b pytest")
		y.Dir, y.Env = x.Dir, x.Env
		runCmd(y).es(t, "se cierra a los "+s, 0, "corre en b", "!LINK_LOST")
	}
}

// R-21: when the installation that failed goes well, the machine takes that project again.
func TestRemotoMarcaDeInstalarSeQuita(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b")
	q := filepath.Join(t.TempDir(), "red")
	a.project("p", map[string]string{"x.lock": "1", ".trun.toml": "[dependencias]\ninstalar = \"sh ./i.sh\"\nlockfiles = [\"x.lock\"]\n",
		"i.sh": "[ $EQUIPO = a ] || [ -f " + q + " ] || { echo sin red; exit 1; }\n", "pytest.sh": "echo corre en $EQUIPO\n" + passes})
	a.launches("p", "pytest").es(t, "sin red en b", 0, "DEPS_INSTALL_FAILED", "corre en a")
	a.launches("p", "pytest").es(t, "marcado", 0, "corre en a", "!DEPS_INSTALL_FAILED")
	a.write(q, "")
	a.launches("p", "--host", "b", "pytest").es(t, "ya hay red", 0, "corre en b")
	a.until("sin marca", 5*time.Second, func() bool { return !strings.Contains(a.trun("status").out, "no recibe trabajos de p") })
	a.launches("p", "pytest").es(t, "vuelve a recibir", 0, "corre en b")
}

// R-14: Django's tests go to another machine, and there the environment has the name it has in
// the command. Here it is a link to another folder, as in a worktree.
func TestRemotoDjango(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	const python = `#!/bin/sh
[ "$1" = -m ] || exec sh ./manage.sh "$@"
`
	for _, e := range c.eq {
		e.write(filepath.Join(e.ts, "python"), python)
		e.program("python3", `[ "$1 $2" = "-m venv" ] || exit 9
echo "crea $3" >> "`+e.ts+`/creados"; mkdir -p "$3/bin"; cp "`+e.ts+`/python" "$3/bin/python"; chmod +x "$3/bin/python"`)
	}
	d := a.project("dj", map[string]string{".gitignore": "venv\n/backend/venv\n", "backend/requirements.txt": "", "backend/manage.py": "",
		"backend/manage.sh": `echo "corre en $EQUIPO con $DJANGO_TEST_PROCESSES: $*, $SECRET_KEY"
[ "$3" != roto ] || { printf '=====\nFAIL: test_a (app.pruebas.Caso.test_a)\n-----\n\n-----\nRan 1 test in 0.%ss\n\nFAILED (failures=1)\n' $$ >&2; exit 1; }
printf 'Ran 3 tests in 0.1s\n\nOK\n' >&2` + "\n"})
	a.write(filepath.Join(a.ts, "otro/venv/bin/python"), python)
	if err := os.Symlink(filepath.Join(a.ts, "otro/venv"), filepath.Join(d, "backend/venv")); err != nil {
		t.Fatal(err)
	}
	a.agent("dj/backend", "SECRET_KEY=x1", "venv/bin/python", "manage.py", "test", "app", "--parallel", "64").
		es(t, "pasa allí", 0, "corre en b", "!corre en a", "!--parallel 64", ", x1", "3 aprobados")
	a.agent("dj/backend", "venv/bin/python", "manage.py", "test", "otra", "--parallel").es(t, "otra vez", 0, "corre en b", "!corre en a", "!con :")
	a.agent("dj/backend", "venv/bin/python", "manage.py", "test", "roto").es(t, "falla lo mismo", 1, "corre en a", "sale lo mismo")
	a.agent("dj/backend", "venv/bin/python", "manage.py", "migrate").es(t, "lo demás se queda", 0, "corre en a", "!corre en b")
	// Exported variables, if config.toml says so: some travel and others leave the job here.
	con := func(vars ...string) output {
		x := a.en("dj/backend", "venv/bin/python", "manage.py", "test", "con")
		x.Env = append(x.Env, append(vars, "CLAUDECODE=1")...)
		return runCmd(x)
	}
	con("SECRET_KEY=x2", "CON_BASE=1").es(t, "sin decirlo", 0, "corre en b", "!, x2")
	cfg := filepath.Join(a.home, "config.toml")
	a.write(cfg, reads(cfg)+"\n[copia]\nvariables = [\"SECRET_KEY\"]\nse_quedan = [\"CON_BASE\"]\n")
	con("SECRET_KEY=x2").es(t, "viaja", 0, "corre en b", ", x2")
	con("SECRET_KEY=x2", "CON_BASE=1").es(t, "se queda", 0, "corre en a", "!corre en b")
	a.agent("dj/backend", "--dry-run", "CON_BASE=1", "venv/bin/python", "manage.py", "test").es(t, "el motivo", 0, "usa CON_BASE, que es de este equipo")
	if x := reads(filepath.Join(c.eq["b"].ts, "creados")); x != "crea venv\n" {
		t.Errorf("allí se crea una vez y con su nombre: %q", x)
	}
}

// RNF-14: a secret from there does not end up on disk as the name of what is missing.
func TestRemotoSecretoQueFalta(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	b := c.eq["b"]
	const value = "no-es-de-verdad-456"
	for _, f := range []string{".profile", ".zshrc"} {
		p := filepath.Join(b.ts, "casa", f)
		b.write(p, reads(p)+"export GITLAB_TOKEN="+value+"\n")
	}
	b.program("deno", "true")
	a.learns(b, "deno")
	a.project("api", map[string]string{"pytest.sh": "$GITLAB_TOKEN\nexit 127\n"})
	a.launches("api", "pytest")
	a.shutDown()
	b.shutDown()
	for _, h := range []string{a.home, b.home} {
		_ = filepath.WalkDir(h, func(r string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() && strings.Contains(reads(r), value) {
				t.Errorf("guardado en %s", r)
			}
			return nil
		})
	}
}

// CA-16: `--dry-run` also says that it stays because it receives data.
func TestRemotoSimulaConDatos(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b")
	a.project("p", map[string]string{"pytest.sh": passes})
	x := a.en("p", "--dry-run", "pytest")
	x.Stdin = strings.NewReader("datos")
	runCmd(x).es(t, "con datos", 0, "entrada estándar")
}
