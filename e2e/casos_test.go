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

// Casos de la 0003 en los que un resultado de otro equipo podría engañar, o perder algo de
// la persona.

func lee(f string) string { b, _ := os.ReadFile(f); return string(b) }

// aprende relee en cada equipo qué programas hay, y espera a que a lo sepa.
func (e *pc) aprende(otro *pc, que string) {
	e.t.Helper()
	otro.trun("config", "set", "limpieza.log_ttl_days", "15")
	e.hasta("sabe que hay "+que, 15*time.Second, func() bool { return strings.Contains(e.trun("status", "--json").out, `"`+que) })
}

// CA-9 y D-23: «queda por bueno» solo si se sabe que falla por lo mismo.
func TestRemotoPorBueno(t *testing.T) {
	t.Parallel()
	_, a := reparto(t, "a", "b")
	// b no puede ni cargar los tests; aquí hay uno rojo de verdad. Después se arregla.
	d := a.proyecto("api", map[string]string{"pytest.sh": `echo "corre en $EQUIPO"
[ $EQUIPO = b ] && { echo "ImportError while loading conftest: no module psycopg"; exit 4; }
[ -f arreglado ] || { echo "FAILED t.py::t_x - no"; echo "1 failed, 3 passed in 0.01s"; exit 1; }
` + pasa})
	a.agente("api", "pytest").es(t, "allí no cargan", 1, "1 failed", "!psycopg", "deja de recibir este comando", "!por bueno")
	a.escribir(filepath.Join(d, "arreglado"), "")
	a.agente("api", "pytest").es(t, "arreglado", 0, "corre en a", "!se repite")
	a.agente("api", "pytest", "-q").es(t, "otro comando se prueba allí", 0, "corre en a", "!psycopg", "se repite aquí")

	// Los dos fallan sin decir cuántos tests, y por cosas distintas: no se apunta nada.
	a.proyecto("raro", map[string]string{"pytest.sh": `[ $EQUIPO = b ] && { echo "sin base de datos"; exit 3; }; echo "error de sintaxis"; exit 3` + "\n"})
	a.agente("raro", "pytest").es(t, "por otra cosa", 3, "error de sintaxis", "no se sabe si es por lo mismo")
	a.agente("raro", "pytest").es(t, "otra vez", 3, "error de sintaxis", "se repite aquí")
	a.proyecto("igual", map[string]string{"pytest.sh": "echo \"error de sintaxis 0x$$\"; exit 3\n"})
	a.agente("igual", "pytest").es(t, "por lo mismo", 3, "por bueno")
	a.agente("igual", "pytest").es(t, "ya no se repite", 3, "!se repite", "por wifi")

	// Que pase la batería no dice nada de los tests que deja fuera.
	a.proyecto("fuera", map[string]string{"pytest.sh": `echo "corre en $EQUIPO"
[ $# = 0 ] || [ $EQUIPO = a ] || { echo "FAILED t.py::t_bd - sin base"; echo "1 failed in 0.01s"; exit 1; }
` + pasa})
	a.agente("fuera", "pytest").es(t, "la batería", 0, "corre en b")
	a.agente("fuera", "pytest", "-m", "integration").es(t, "los de integración", 0, "corre en a", "!corre en b", "deja de recibir pytest")
}

// R-18 y CA-37: nada de la persona se borra ni se pisa, y si se repite aquí no se toca nada.
func TestRemotoNoPisa(t *testing.T) {
	t.Parallel()
	_, a := reparto(t, "a", "b")
	d := a.proyecto("api", map[string]string{".trun.toml": "[perfil.test]\nsalidas = [\"informes\", \"*.csv\"]\n", "pytest.sh": `echo "corre en $EQUIPO"
mkdir -p informes; echo $EQUIPO > informes/r.html; echo $EQUIPO > salida.csv; sleep 1.5; [ $EQUIPO = a ] || [ -f pasa ] || { echo "FAILED t.py::t_x - no"; echo "1 failed in 0.01s"; exit 1; }
` + pasa})
	a.escribir(filepath.Join(d, "informes", "notas.md"), "versión 1")
	a.escribir(filepath.Join(d, "datos.csv"), "lo mío")
	a.agente("api", "pytest").es(t, "se repite", 0, "corre en a", "deja de recibir")
	if lee(d+"/informes/notas.md") != "versión 1" || lee(d+"/datos.csv") != "lo mío" || lee(d+"/informes/r.html") != "a\n" || lee(d+"/salida.csv") != "a\n" {
		t.Error("al repetirse aquí, lo de aquí")
	}
	a.escribir(filepath.Join(d, "pasa"), "")
	go func() {
		time.Sleep(1200 * time.Millisecond)
		a.escribir(filepath.Join(d, "informes", "notas.md"), "versión 2")
		a.escribir(filepath.Join(d, "informes", "nuevo.md"), "nuevo")
	}()
	a.lanza("api", "--host", "b", "pytest").es(t, "verde", 0, "corre en b")
	if lee(d+"/informes/notas.md") != "versión 2" || lee(d+"/informes/nuevo.md") != "nuevo" || lee(d+"/datos.csv") != "lo mío" || lee(d+"/informes/r.html") != "b\n" || lee(d+"/salida.csv") != "b\n" {
		t.Errorf("%q %q %q %q", lee(d+"/informes/notas.md"), lee(d+"/informes/nuevo.md"), lee(d+"/datos.csv"), lee(d+"/informes/r.html"))
	}
	if m, _ := filepath.Glob(filepath.Join(d, ".trun-*")); len(m) > 0 {
		t.Errorf("queda %q", m)
	}

	// Un informe que git no ignora no es «el código cambió» (CA-26).
	a.proyecto("inf", map[string]string{"pytest.sh": `for x; do case $x in --junitxml=*) echo "$EQUIPO" > "${x#*=}";; esac; done
[ $EQUIPO = a ] || { echo "FAILED t.py::t_bd - sin base"; echo "1 failed in 0.01s"; exit 1; }
` + pasa})
	a.agente("inf", "pytest", "--junitxml=r.xml").es(t, "informe", 0, "!El código cambió", "deja de recibir pytest")

	// Un informe dentro de una salida declarada vuelve una vez.
	d = a.proyecto("cob", map[string]string{".gitignore": "coverage\n", ".trun.toml": "[perfil.test]\nsalidas = [\"coverage\"]\n",
		"pytest.sh": "mkdir -p coverage; echo $PWD > coverage/coverage.xml; echo y > coverage/otro\n" + pasa})
	a.lanza("cob", "--host", "b", "pytest", "--cov-report=xml:coverage/coverage.xml").es(t, "se solapan", 0, "!SYNC_FAILED")
	real, _ := filepath.EvalSymlinks(d)
	if lee(d+"/coverage/coverage.xml") != real+"\n" || lee(d+"/coverage/otro") != "y\n" {
		t.Errorf("%q", lee(d+"/coverage/coverage.xml"))
	}
}

// R-25: un script no se ejecuta dos veces, acabe como acabe.
func TestRemotoUnaVez(t *testing.T) {
	t.Parallel()
	_, a := reparto(t, "a", "b", "c")
	q := t.TempDir()
	a.proyecto("envia", map[string]string{".trun.toml": "[perfil.script]\nsalidas = []\n", "x.sh": "echo \"correo desde $EQUIPO\" >> " + q + "/hecho\nno_existe_esto\n"})
	a.agente("envia", "sh", "x.sh").es(t, "acaba en 127", 127, "no_existe_esto", "!REMOTE_PATH_MISSING")
	if h := lee(q + "/hecho"); h != "correo desde b\n" {
		t.Errorf("veces: %q", h)
	}
	if s := a.trun("status").out; strings.Contains(s, "no recibe") {
		t.Errorf("no se marca a nadie: %s", s)
	}
}

// R-20 y R-21: cuándo deja de valer una marca, y que no cuenta donde se lanza.
func TestRemotoMarcas(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b", "c")
	b := c.eq["b"]
	// Un programa que los equipos no anuncian.
	for _, n := range []string{"a", "c"} {
		c.eq[n].programa("revisa", `echo "revisa en $EQUIPO"`)
	}
	a.proyecto("lint", map[string]string{".trun.toml": "[perfil.script]\nsalidas = []\n"})
	a.lanza("lint", "revisa").es(t, "falta en b", 0, "revisa en c", "no tiene revisa")
	a.lanza("lint", "revisa").es(t, "marcado", 0, "revisa en c")
	b.programa("revisa", `echo "revisa en $EQUIPO"`)
	a.lanza("lint", "--host", "b", "revisa").es(t, "ya está", 0, "revisa en b")
	a.hasta("b deja de estar marcado", 5*time.Second, func() bool { return !strings.Contains(a.trun("status").out, "no recibe") })
	a.lanza("lint", "revisa").es(t, "vuelve a b", 0, "revisa en b")

	// b lanza algo que falla en a y pasa en b: a queda marcado para los demás, no para él.
	fs := map[string]string{".trun.toml": "[proyecto]\nnombre = \"api\"\n", ".gitignore": "base\n", "pytest.sh": `echo "corre en $EQUIPO"
[ -f base ] || { echo "FAILED t.py::t_bd - sin base"; echo "1 failed in 0.01s"; exit 1; }
` + pasa}
	a.escribir(filepath.Join(a.proyecto("api", fs), "base"), "")
	b.escribir(filepath.Join(b.proyecto("api", fs), "base"), "")
	a.orden("a", "b", "c")
	b.hasta("orden", 5*time.Second, func() bool { return b.ve() == "a b c" })
	b.agente("api", "pytest").es(t, "b lanza", 0, "corre en b", "deja de recibir")
	a.agente("api", "pytest").es(t, "a lanza lo suyo", 0, "corre en a", "!se repite")
}

// R-7: lo que aquí falta puede estar en otro, aunque los equipos no lo anuncien.
func TestRemotoFaltaAqui(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b")
	b := c.eq["b"]
	b.programa("solo-b", `echo "en $EQUIPO"; exit $1`)
	a.proyecto("p", map[string]string{".trun.toml": "[perfil.script]\nsalidas = []\nrepetir = true\n"})
	a.lanza("p", "solo-b", "0").es(t, "está en b", 0, "en b")
	a.lanza("p", "solo-b", "5").es(t, "falla y aquí no se puede comprobar", 5, "en b", "!se repite aquí")
	a.lanza("p", "no-esta").es(t, "en ninguno", 127, "no tiene no-esta")
	b.trun("drain", "b")
	a.hasta("b no recibe", 5*time.Second, func() bool { return !a.otra("b").Usar })
	t0 := time.Now()
	a.lanza("p", "no-esta").es(t, "mal escrito y nadie más", 127, "COMMAND_NOT_FOUND")
	if time.Since(t0) > 5*time.Second {
		t.Error("no hay que esperar a nadie por un comando mal escrito")
	}
}

// R-7 y CA-22: lo que este equipo no puede hacer sale aunque trun no sepa qué deja.
func TestRemotoRequiere(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b")
	b := c.eq["b"]
	b.programa("deno", "mkdir -p dist; echo v > dist/v.mp4; echo hecho en $EQUIPO")
	a.aprende(b, "deno")
	a.proyecto("p", map[string]string{".gitignore": "dist\n", ".trun.toml": "[tarea.video]\nrun = \"sh x.sh\"\nrequiere = [\"deno\"]\n[tarea.dos]\nrun = \"sh x.sh > r.txt\"\nrequiere = [\"deno\"]\n", "x.sh": "deno\n"})
	a.lanza("p", "video").es(t, "sin salidas declaradas", 0, "hecho en b", "FILES_LEFT", "dist")
	a.lanza("p", "--host", "b", "sh", "x.sh").es(t, "con --host también se cuenta lo ignorado", 0, "hecho en b", "FILES_LEFT", "dist")
	a.trun("config", "set", "admision.espera_equipo_s", "2")
	a.trun("drain", "b")
	a.hasta("b no recibe", 5*time.Second, func() bool { return !a.otra("b").Usar })
	a.lanza("p", "video").es(t, "nadie más puede", 75, "PEER_UNREACHABLE", "espera a b («Usar» está apagado)")
	t0 := time.Now()
	a.lanza("p", "--max-wait", "5", "video").es(t, "--max-wait manda", 75, "QUEUE_TIMEOUT")
	if d := time.Since(t0); d < 4500*time.Millisecond {
		t.Errorf("ha esperado %s", d)
	}
}

// CA-6 y R-8: el proyecto abierto por un enlace, y rutas que salen de él dando un rodeo.
func TestRemotoRutas(t *testing.T) {
	t.Parallel()
	_, a := reparto(t, "a", "b")
	d := a.proyecto("real", map[string]string{"tests/t.py": "x\n", "pytest.sh": `d=$(cd "$(dirname "$1")" && pwd -P); case $d in "$(pwd -P)"*) echo "en la copia de $EQUIPO";; *) echo "fuera de la copia";; esac
for x; do case $x in --junitxml=*) echo $EQUIPO > "${x#*=}";; esac; done
` + pasa})
	l := filepath.Join(a.dir, "enlace")
	if err := os.Symlink(d, l); err != nil {
		t.Fatal(err)
	}
	a.lanza("enlace", "pytest", filepath.Join(l, "tests/t.py"), "--junitxml="+l+"/r.xml").es(t, "por el enlace", 0, "en la copia de b", "!FILES_LEFT")
	if lee(d+"/r.xml") != "b\n" {
		t.Errorf("el informe: %q", lee(d+"/r.xml"))
	}
	for _, f := range []string{"./../fuera.py", "tests/../../fuera.py", "--rootdir=./../x"} {
		a.lanza("real", "--dry-run", "pytest", f).es(t, f, 0, "fuera del proyecto")
	}
	h := filepath.Join(a.ts, "casa") // la carpeta personal, también si es un repositorio
	a.escribir(filepath.Join(h, "guiones", "pytest.sh"), "echo \"corre en $EQUIPO\"\n"+pasa)
	a.git(h, "init", "-q", "-b", "main")
	x := a.cmd("pytest")
	x.Dir = filepath.Join(h, "guiones")
	x.Env = append(x.Env, "HOME="+h)
	r := correr(x)
	r.es(t, "carpeta personal", 0, "!corre en b")
}

// RF-56: `trun unlock` no suelta lo que se está pidiendo en ese momento.
func TestRemotoDesatascar(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b")
	a.proyecto("api", map[string]string{"pytest.sh": pasa})
	c.eq["b"].wifi.congelar(true)
	x := a.en("api", "pytest")
	hecho := make(chan salida, 1)
	go func() { hecho <- correr(x) }()
	a.hasta("está en la cola", 5*time.Second, func() bool { return len(a.estado().Cola) == 1 })
	a.trun("unlock", "b")
	time.Sleep(time.Second)
	c.eq["b"].wifi.congelar(false)
	select {
	case r := <-hecho:
		r.es(t, "acaba", 0, "1 passed")
	case <-time.After(30 * time.Second):
		_ = x.Process.Kill()
		t.Errorf("se ha quedado colgado:\n%s", a.registro())
	}
}

// RNF-14: un secreto del otro equipo tampoco se guarda en este.
func TestRemotoSecretos(t *testing.T) {
	t.Parallel()
	const valor = "no-es-de-verdad-123"
	c, a := reparto(t, "a", "b")
	b := c.eq["b"]
	for _, f := range []string{".profile", ".zshrc"} {
		p := filepath.Join(b.ts, "casa", f)
		b.escribir(p, lee(p)+"export GITLAB_TOKEN="+valor+"\n")
	}
	b.programa("deno", "true") // para saber cuándo ha releído su entorno
	a.aprende(b, "deno")
	a.proyecto("api", map[string]string{"pytest.sh": "echo \"Authorization: Bearer $GITLAB_TOKEN\"\n" + pasa})
	a.lanza("api", "--host", "b", "pytest").es(t, "imprime", 0, "Bearer "+valor) // la salida no se toca
	o, _ := exec.Command("grep", "-rls", valor, a.home, b.home).Output()
	if len(o) > 0 {
		t.Errorf("guardado en %s", o)
	}
	if l, _ := exec.Command("grep", "-rh", "Authorization", filepath.Join(a.home, "logs")).Output(); !strings.Contains(string(l), "Bearer ***") {
		t.Errorf("%q", l)
	}
}

// CA-14: un comando que no hace caso a Ctrl-C tampoco dura más de 12 s.
func TestRemotoSordo(t *testing.T) {
	t.Parallel()
	_, a := reparto(t, "a", "b")
	q := t.TempDir()
	a.proyecto("api", map[string]string{"pytest.sh": "trap '' INT TERM; echo $$ >> " + q + "/b; echo $$ >> " + q + "/b; while :; do sleep 1; done\n"})
	x := a.en("api", "--host", "b", "pytest")
	if err := x.Start(); err != nil {
		t.Fatal(err)
	}
	ps := apuntados(a.banco, filepath.Join(q, "b"))
	_ = x.Process.Signal(syscall.SIGINT)
	muertos(a.banco, 12*time.Second, ps[:1])
	if _ = x.Wait(); x.ProcessState.ExitCode() == 0 {
		t.Error("cancelado no es un éxito")
	}
}

// CA-13, CA-26, CA-36 y R-9: lo que dejan los builds.
func TestRemotoBuilds(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b")
	for _, e := range c.eq {
		e.programa("vite", `exec sh ./vite.sh "$@"`)
	}
	d := a.proyecto("vite", map[string]string{".gitignore": "build\n", "vite.sh": "mkdir -p build/client; echo $EQUIPO > build/client/x\n"})
	a.lanza("vite", "vite", "build", "--outDir", "build/client").es(t, "salida dentro de una carpeta ignorada", 0, "!se repite", "por wifi")
	if lee(d+"/build/client/x") != "b\n" {
		t.Errorf("%q", lee(d+"/build/client/x"))
	}
	d = a.proyecto("tsc", map[string]string{"tsc.sh": "echo corre en $EQUIPO; echo {} > tsconfig.tsbuildinfo\n"})
	a.lanza("tsc", "tsc", "--noEmit").es(t, "incremental", 0, "corre en b", "!se repite", "!FILES_LEFT")
	if _, err := os.Stat(d + "/tsconfig.tsbuildinfo"); err == nil {
		t.Error("su caché es de allí")
	}
	a.proyecto("elf", map[string]string{".gitignore": ".next\n", "next.sh": "mkdir -p .next; printf '\\177ELFxxxx' > .next/sharp.node\n"})
	if r := a.lanza("elf", "next", "build"); strings.Contains(r.err, "FOREIGN_BINARIES") != (exec.Command("test", "-e", "/proc").Run() != nil) {
		t.Errorf("programas de otro sistema: %s", r.err)
	}
	a.proyecto("sigue", map[string]string{".next/quien": "x\n", "next.sh": "echo $EQUIPO > .next/quien; echo corre en $EQUIPO\n"})
	a.lanza("sigue", "next", "build").es(t, "git sigue la salida", 0, "corre en a", "No salió de este equipo: git sigue lo que deja (.next)")

	// La línea que se propone se pega y vale: con más de una salida, y desde una subcarpeta.
	pegar := func(r salida, donde string) string {
		_, l, _ := strings.Cut(r.err, "`"+donde+" = ")
		l, _, _ = strings.Cut(l, "`")
		return donde + " = " + l + "\n"
	}
	d = a.proyecto("mas", map[string]string{".gitignore": ".next\nfuera\n", "next.sh": "mkdir -p .next fuera; echo $EQUIPO > .next/x; echo $EQUIPO > fuera/x\n"})
	r := a.lanza("mas", "next", "build")
	r.es(t, "deja de más", 0, "se repite aquí")
	a.escribir(filepath.Join(d, ".trun.toml"), "[perfil.build]\n"+pegar(r, "salidas"))
	a.lanza("mas", "next", "build").es(t, "declarado", 0, "!CONFIG_INVALID", "por wifi")
	if lee(d+"/fuera/x") != "b\n" {
		t.Errorf("%q", lee(d+"/fuera/x"))
	}
	d = a.proyecto("mono", map[string]string{".gitignore": ".next\n.env.local\n", "apps/web/next.sh": "mkdir -p .next; echo ve $(cat .env.local)\n", "apps/web/.trun.toml": "\n"})
	a.escribir(filepath.Join(d, "apps/web/.env.local"), "X=1")
	r = a.lanza("mono/apps/web", "next", "build")
	r.es(t, "con .env", 0, "`incluir = [\".env.local\"]`")
	a.escribir(filepath.Join(d, "apps/web/.trun.toml"), "[copia]\n"+pegar(r, "incluir"))
	a.lanza("mono/apps/web", "next", "build").es(t, "declarado", 0, "ve X=1", "por wifi")
}

// CA-16: cada caso que se queda aquí, con --dry-run.
func TestRemotoSeQuedan(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b")
	for _, e := range c.eq {
		for _, p := range []string{"npm", "vitest", "jest"} {
			e.programa(p, "echo "+p)
		}
	}
	a.proyecto("p", map[string]string{"package.json": `{"scripts":{"test":"vitest run","test:mira":"jest --watch","test:w":"vitest watch","test:u":"vitest run --update"}}`})
	for cmd, por := range map[string]string{"npm run test:mira": "watch", "npm run test:w": "watch", "npm test -- --watch": "watch", "npm run test:u": "reescribe", "jest -u": "reescribe", "jest -o": "historial",
		"pytest /usr/share/x": "fuera del proyecto", "vitest run --changed": "historial"} {
		a.lanza("p", append([]string{"--dry-run"}, strings.Fields(cmd)...)...).es(t, cmd, 0, por)
	}
	s := a.proyecto("sub", map[string]string{"x": "x"})
	m := a.proyecto("con", map[string]string{"pytest.sh": pasa})
	a.git(m, "-c", "protocol.file.allow=always", "-c", "user.name=x", "-c", "user.email=x@x", "submodule", "add", "-q", s, "lib")
	a.lanza("con", "--dry-run", "pytest").es(t, "submódulo", 0, "otro repositorio dentro (lib)")
	g := filepath.Join(a.dir, "gorda") // más de 500 MB sin git
	_ = os.MkdirAll(g, 0o755)
	f, err := os.Create(filepath.Join(g, "f"))
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Truncate(501 << 20)
	f.Close()
	a.lanza("gorda", "--dry-run", "pytest").es(t, "gorda", 0, "pasa de 500 MB")
	a.proyecto("env", map[string]string{".gitignore": "config/\n.next\n", "next.sh": "mkdir -p .next\n"})
	a.escribir(filepath.Join(a.dir, "env", "config", ".env"), "X=1")
	a.lanza("env", "--dry-run", "next", "build").es(t, ".env en una carpeta ignorada", 0, "config/.env")
	v := filepath.Join(a.dir, "suelta") // sin git, vendor puede ser código
	a.escribir(filepath.Join(v, "vendor", "lib.py"), "x")
	a.escribir(filepath.Join(v, "pytest.sh"), "echo corre en $EQUIPO; [ -f vendor/lib.py ] || exit 1\n"+pasa)
	a.lanza("suelta", "pytest").es(t, "sin git", 0, "corre en b")
	a.trun("drain", "a")
	a.lanza("p", "jest", "-u").es(t, "«Usar» apagado y no puede salir", 0, "no recibe trabajos, pero este no puede salir de él")
	a.proyecto("pro", map[string]string{".trun.toml": "[perfil.test]\nvuelta_a_local = \"prohibir\"\n"})
	a.lanza("pro", "pytest", "--snapshot-update").es(t, "prohibir y no puede salir", 75, "FALLBACK_FORBIDDEN")
}

// CA-28 y CA-34: `avisar` y `prohibir`, y comprobar aquí con «Usar» apagado.
func TestRemotoVuelta(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b")
	a.trun("config", "set", "admision.espera_equipo_s", "2")
	a.proyecto("pro", map[string]string{".trun.toml": "[perfil.test]\nvuelta_a_local = \"prohibir\"\n", "pytest.sh": "echo corre en $EQUIPO\n" + pasa})
	a.proyecto("avi", map[string]string{".trun.toml": "[perfil.test]\nvuelta_a_local = \"avisar\"\n", "pytest.sh": "echo corre en $EQUIPO\n" + pasa})
	a.proyecto("rojo", map[string]string{"pytest.sh": `[ $EQUIPO = a ] || { echo "1 failed in 0.01s"; exit 1; }; echo corre en $EQUIPO` + "\n" + pasa})
	a.trun("drain", "a")
	a.agente("rojo", "pytest").es(t, "se comprueba aquí aunque no reciba", 0, "corre en a", "deja de recibir")
	a.trun("undrain", "a")
	a.lanza("avi", "pytest").es(t, "avisar, en b", 0, "corre en b", "!No equivalente")
	a.orden("a", "b")
	a.lanza("avi", "pytest").es(t, "avisar, aquí por orden", 0, "corre en a", "!No equivalente")
	a.lanza("pro", "pytest").es(t, "prohibir, aunque sea el primero", 0, "corre en b")
	c.eq["b"].apagar()
	a.hasta("cae", 20*time.Second, func() bool { return a.otra("b").Estado == "caida" })
	a.lanza("pro", "pytest").es(t, "prohibir sin nadie", 75, "FALLBACK_FORBIDDEN")
	a.orden("b", "a")
	a.lanza("avi", "pytest").es(t, "avisar, nadie más", 0, "corre en a", "No equivalente")
}

// CA-29 y CA-30: la copia falla en un equipo; uno sin disco; y la copia de una carpeta borrada.
func TestRemotoCopias(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b", "c")
	b := c.eq["b"]
	d := a.proyecto("p", map[string]string{"pytest.sh": "echo corre en $EQUIPO\n" + pasa})
	a.lanza("p", "pytest").es(t, "va a b", 0, "corre en b")
	hay := func() int { g, _ := filepath.Glob(filepath.Join(b.home, "work", "*", "p@*")); return len(g) }
	if hay() != 1 {
		t.Fatal("sin copia en b")
	}
	if err := os.RemoveAll(d); err != nil {
		t.Fatal(err)
	}
	if cod, s := a.terminal("prune").fin(); cod != 0 {
		t.Errorf("%d %s", cod, s)
	}
	a.hasta("se borra su copia", 10*time.Second, func() bool { return hay() == 0 })

	ms, _ := filepath.Glob(filepath.Join(b.home, "mirrors", "*"))
	if len(ms) != 1 {
		t.Fatal(ms)
	}
	m := ms[0]
	_ = os.Chmod(m, 0o500)
	t.Cleanup(func() { _ = os.Chmod(m, 0o700) })
	a.proyecto("q", map[string]string{"pytest.sh": "echo corre en $EQUIPO\n" + pasa})
	if os.Getuid() != 0 {
		a.lanza("q", "pytest").es(t, "la copia falla en b", 0, "corre en c", "SYNC_FAILED", "b: falló la copia")
	}
	_ = os.Chmod(m, 0o700)
	b.trun("config", "set", "limpieza.min_free_gb", "1000000")
	a.hasta("b no recibe", 10*time.Second, func() bool { return strings.Contains(a.trun("status").out, "poco disco") })
	a.lanza("q", "pytest").es(t, "poco disco", 0, "corre en c")
}

// CA-8: dos clones del mismo proyecto lanzados desde dos equipos.
func TestRemotoClones(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b", "c")
	z := c.eq["c"]
	q := t.TempDir()
	g := "cat quien; echo entra >> " + q + "/l; sleep 1; echo sale >> " + q + "/l\n" + pasa
	a.git(a.proyecto("uno", map[string]string{"pytest.sh": g, "quien": "soy de a\n"}), "remote", "add", "origin", "https://github.com/Acme/API.git")
	z.git(z.proyecto("dos", map[string]string{"pytest.sh": g, "quien": "soy de c\n"}), "remote", "add", "origin", "git@github.com:acme/api")
	var w sync.WaitGroup
	w.Go(func() { a.lanza("uno", "--host", "b", "--cores", "1", "pytest").es(t, "a", 0, "soy de a") })
	w.Go(func() { z.lanza("dos", "--host", "b", "--cores", "1", "pytest").es(t, "c", 0, "soy de c") })
	w.Wait()
	if l := lee(q + "/l"); l != "entra\nsale\nentra\nsale\n" {
		t.Errorf("a la vez: %q", l)
	}
	if ws, _ := filepath.Glob(filepath.Join(c.eq["b"].home, "work", "*", "*")); len(ws) != 2 {
		t.Errorf("%q", ws)
	}
}

// CA-1 con la pausa por defecto: tres a la vez que caben en el primero van los tres a él.
func TestRemotoPausa(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b", "c")
	for _, e := range c.eq {
		e.trun("config", "set", "admision.admit_spacing_s", "1.5")
	}
	var w sync.WaitGroup
	for i := range 3 {
		n := fmt.Sprint("p", i)
		a.proyecto(n, map[string]string{"pytest.sh": "echo corre en $EQUIPO; sleep 4\n" + pasa})
		w.Go(func() { a.lanza(n, "--cores", "1", "pytest").es(t, n, 0, "corre en b") })
	}
	w.Wait()
}

// R-31: si lo cortan mientras se comprueba aquí, se ve lo de allí; y una salida enorme se
// suelta, y se dice.
func TestRemotoRepeticion(t *testing.T) {
	t.Parallel()
	_, a := reparto(t, "a", "b")
	q := t.TempDir()
	a.proyecto("p", map[string]string{"pytest.sh": `echo "corre en $EQUIPO"; [ $EQUIPO = a ] && { echo > ` + q + `/aqui; sleep 30; }; echo "1 failed in 0.01s"; exit 1` + "\n"})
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
	r := correr(x)
	r.es(t, "cortado al repetir", 130, "corre en b", "no se llegó a comprobar")
	a.proyecto("g", map[string]string{"pytest.sh": `[ $EQUIPO = a ] || { head -c 36000000 /dev/zero | tr '\0' x; echo; echo "1 failed in 0.01s"; exit 1; }
` + pasa})
	r = a.agente("g", "pytest")
	if r.cod != 0 || len(r.out) < 36000000 || !strings.Contains(r.err, "la salida pasa de 32 MB") {
		t.Errorf("sale %d con %d bytes: %s", r.cod, len(r.out), r.err)
	}
}

// R-4 y R-11: leer el proyecto es parte de la copia, no de lo que tarda el test.
func TestRemotoHabitual(t *testing.T) {
	t.Parallel()
	_, a := reparto(t, "a", "b")
	a.trun("config", "set", "admision.local_preference_s", "1")
	d := a.proyecto("p", map[string]string{"pytest.sh": "echo corre en $EQUIPO\n" + pasa})
	for i := range 60 {
		_ = os.MkdirAll(filepath.Join(d, fmt.Sprint("d", i)), 0o755)
		for j := range 150 {
			_ = os.WriteFile(filepath.Join(d, fmt.Sprint("d", i), fmt.Sprint(j, ".txt")), []byte(fmt.Sprint(i, j, strings.Repeat("x", 500))), 0o644)
		}
	}
	a.lanza("p", "pytest").es(t, "primera", 0, "corre en b")
	a.lanza("p", "pytest").es(t, "suele durar milisegundos", 0, "corre en a")
}

// R-8 y R-18: un build conocido no sale si su carpeta es un repositorio: se perdería.
func TestRemotoSalidaConRepo(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b")
	for _, e := range c.eq {
		e.programa("vite", `exec sh ./vite.sh "$@"`)
	}
	d := a.proyecto("web", map[string]string{".gitignore": "dist\n", "vite.sh": "mkdir -p dist; echo $EQUIPO > dist/index.html\n"})
	pub := filepath.Join(d, "dist")
	a.escribir(filepath.Join(pub, "CNAME"), "mi.dominio\n")
	a.git(pub, "init", "-q", "-b", "gh-pages")
	a.git(pub, "add", "-A")
	a.git(pub, "-c", "user.name=x", "-c", "user.email=x@x", "commit", "-qm", "publicado")
	a.lanza("web", "--dry-run", "vite", "build").es(t, "por qué se queda", 0, "repositorio")
	a.lanza("web", "vite", "build").es(t, "build", 0)
	if s := a.git(pub, "log", "--oneline"); !strings.Contains(s, "publicado") || lee(pub+"/index.html") != "a\n" {
		t.Errorf("%q %q", s, lee(pub+"/index.html"))
	}
}

// R-9: lo que solo borra se queda, o aquí no borraría nada.
func TestRemotoSoloBorra(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b")
	for _, e := range c.eq {
		e.programa("npm", `[ "$1" = run ] && exec sh -c "rm -rf dist"; exit 0`)
	}
	a.aprende(c.eq["b"], "npm")
	d := a.proyecto("p", map[string]string{".gitignore": "dist\n", "package.json": `{"scripts":{"clean":"rm -rf dist"}}`})
	for _, cmd := range [][]string{{"npm", "run", "clean"}, {"rm", "-rf", "dist"}} {
		a.escribir(filepath.Join(d, "dist", "x"), "x")
		a.lanza("p", cmd...).es(t, strings.Join(cmd, " "), 0)
		if lee(d+"/dist/x") != "" {
			t.Errorf("%v no ha borrado nada aquí", cmd)
		}
	}
}

// D-20: una tubería que se cierra sin datos antes de que el trabajo salga no es un corte.
func TestRemotoTuberiaQueSeCierra(t *testing.T) {
	t.Parallel()
	_, a := reparto(t, "a", "b")
	a.proyecto("p", map[string]string{"pytest.sh": "echo corre en $EQUIPO\n" + pasa})
	for _, s := range []string{"0.06", "0.08", "0.1", "0.15"} {
		x := a.en("p")
		y := exec.Command("sh", "-c", "sleep "+s+" | "+a.bin+" --host b pytest")
		y.Dir, y.Env = x.Dir, x.Env
		correr(y).es(t, "se cierra a los "+s, 0, "corre en b", "!LINK_LOST")
	}
}

// R-21: cuando la instalación que falló va bien, el equipo vuelve a recibir ese proyecto.
func TestRemotoMarcaDeInstalarSeQuita(t *testing.T) {
	t.Parallel()
	_, a := reparto(t, "a", "b")
	q := filepath.Join(t.TempDir(), "red")
	a.proyecto("p", map[string]string{"x.lock": "1", ".trun.toml": "[dependencias]\ninstalar = \"sh ./i.sh\"\nlockfiles = [\"x.lock\"]\n",
		"i.sh": "[ $EQUIPO = a ] || [ -f " + q + " ] || { echo sin red; exit 1; }\n", "pytest.sh": "echo corre en $EQUIPO\n" + pasa})
	a.lanza("p", "pytest").es(t, "sin red en b", 0, "DEPS_INSTALL_FAILED", "corre en a")
	a.lanza("p", "pytest").es(t, "marcado", 0, "corre en a", "!DEPS_INSTALL_FAILED")
	a.escribir(q, "")
	a.lanza("p", "--host", "b", "pytest").es(t, "ya hay red", 0, "corre en b")
	a.hasta("sin marca", 5*time.Second, func() bool { return !strings.Contains(a.trun("status").out, "no recibe trabajos de p") })
	a.lanza("p", "pytest").es(t, "vuelve a recibir", 0, "corre en b")
}

// R-14: las pruebas de Django van a otro equipo, y allí el entorno se llama como en el comando.
// Aquí es un enlace a otra carpeta, como en un worktree.
func TestRemotoDjango(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b")
	const python = `#!/bin/sh
[ "$1" = -m ] || exec sh ./manage.sh "$@"
`
	for _, e := range c.eq {
		e.escribir(filepath.Join(e.ts, "python"), python)
		e.programa("python3", `[ "$1 $2" = "-m venv" ] || exit 9
echo "crea $3" >> "`+e.ts+`/creados"; mkdir -p "$3/bin"; cp "`+e.ts+`/python" "$3/bin/python"; chmod +x "$3/bin/python"`)
	}
	d := a.proyecto("dj", map[string]string{".gitignore": "venv\n/backend/venv\n", "backend/requirements.txt": "", "backend/manage.py": "",
		"backend/manage.sh": `echo "corre en $EQUIPO con $DJANGO_TEST_PROCESSES: $*, $SECRET_KEY"
[ "$3" != roto ] || { printf '=====\nFAIL: test_a (app.pruebas.Caso.test_a)\n-----\n\n-----\nRan 1 test in 0.%ss\n\nFAILED (failures=1)\n' $$ >&2; exit 1; }
printf 'Ran 3 tests in 0.1s\n\nOK\n' >&2` + "\n"})
	a.escribir(filepath.Join(a.ts, "otro/venv/bin/python"), python)
	if err := os.Symlink(filepath.Join(a.ts, "otro/venv"), filepath.Join(d, "backend/venv")); err != nil {
		t.Fatal(err)
	}
	a.agente("dj/backend", "SECRET_KEY=x1", "venv/bin/python", "manage.py", "test", "app", "--parallel", "64").
		es(t, "pasa allí", 0, "corre en b", "!corre en a", "!--parallel 64", ", x1", "3 aprobados")
	a.agente("dj/backend", "venv/bin/python", "manage.py", "test", "otra", "--parallel").es(t, "otra vez", 0, "corre en b", "!corre en a", "!con :")
	a.agente("dj/backend", "venv/bin/python", "manage.py", "test", "roto").es(t, "falla lo mismo", 1, "corre en a", "sale lo mismo")
	a.agente("dj/backend", "venv/bin/python", "manage.py", "migrate").es(t, "lo demás se queda", 0, "corre en a", "!corre en b")
	// Las variables exportadas, si config.toml lo dice: unas viajan y otras dejan el trabajo aquí.
	con := func(vars ...string) salida {
		x := a.en("dj/backend", "venv/bin/python", "manage.py", "test", "con")
		x.Env = append(x.Env, append(vars, "CLAUDECODE=1")...)
		return correr(x)
	}
	con("SECRET_KEY=x2", "CON_BASE=1").es(t, "sin decirlo", 0, "corre en b", "!, x2")
	cfg := filepath.Join(a.home, "config.toml")
	a.escribir(cfg, lee(cfg)+"\n[copia]\nvariables = [\"SECRET_KEY\"]\nse_quedan = [\"CON_BASE\"]\n")
	con("SECRET_KEY=x2").es(t, "viaja", 0, "corre en b", ", x2")
	con("SECRET_KEY=x2", "CON_BASE=1").es(t, "se queda", 0, "corre en a", "!corre en b")
	a.agente("dj/backend", "--dry-run", "CON_BASE=1", "venv/bin/python", "manage.py", "test").es(t, "el motivo", 0, "usa CON_BASE, que es de este equipo")
	if x := lee(filepath.Join(c.eq["b"].ts, "creados")); x != "crea venv\n" {
		t.Errorf("allí se crea una vez y con su nombre: %q", x)
	}
}

// RNF-14: un secreto de allí no acaba en disco como el nombre de lo que falta.
func TestRemotoSecretoQueFalta(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b")
	b := c.eq["b"]
	const valor = "no-es-de-verdad-456"
	for _, f := range []string{".profile", ".zshrc"} {
		p := filepath.Join(b.ts, "casa", f)
		b.escribir(p, lee(p)+"export GITLAB_TOKEN="+valor+"\n")
	}
	b.programa("deno", "true")
	a.aprende(b, "deno")
	a.proyecto("api", map[string]string{"pytest.sh": "$GITLAB_TOKEN\nexit 127\n"})
	a.lanza("api", "pytest")
	a.apagar()
	b.apagar()
	for _, h := range []string{a.home, b.home} {
		_ = filepath.WalkDir(h, func(r string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() && strings.Contains(lee(r), valor) {
				t.Errorf("guardado en %s", r)
			}
			return nil
		})
	}
}

// CA-16: `--dry-run` también dice que se queda por recibir datos.
func TestRemotoSimulaConDatos(t *testing.T) {
	t.Parallel()
	_, a := reparto(t, "a", "b")
	a.proyecto("p", map[string]string{"pytest.sh": pasa})
	x := a.en("p", "--dry-run", "pytest")
	x.Stdin = strings.NewReader("datos")
	correr(x).es(t, "con datos", 0, "entrada estándar")
}
