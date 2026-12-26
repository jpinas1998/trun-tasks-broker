package e2e

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// Trabajos que corren en otro equipo (docs/specs/0003-ejecutar-en-tus-equipos.md). Cada equipo tiene
// su HOME, su PATH y su variable EQUIPO. Los programas son de mentira: `pytest` ejecuta el
// pytest.sh del proyecto, y así cada prueba decide qué pasa en cada equipo.

// reparto vincula los equipos. El primero es el que lanza y va el último en el orden.
func reparto(t *testing.T, nombres ...string) (*casa, *pc) {
	t.Helper()
	c := nuevaCasa(t, nombres...)
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("hace falta git")
	}
	for n, e := range c.eq {
		bin, casa := filepath.Join(e.ts, "bin"), filepath.Join(e.ts, "casa")
		for _, p := range []string{"pytest", "next", "tsc", "node"} {
			e.programa(p, "exec sh ./"+p+`.sh "$@"`)
		}
		if err := os.Symlink(git, filepath.Join(bin, "git")); err != nil {
			t.Fatal(err)
		}
		ruta := bin + ":/usr/bin:/bin:/usr/sbin:/sbin"
		for _, f := range []string{".profile", ".zshrc"} { // trund lee el shell de la cuenta, no $SHELL
			e.escribir(filepath.Join(casa, f), "export EQUIPO="+n+" PATH="+ruta+"\n")
		}
		e.env = append(e.env, "HOME="+casa, "EQUIPO="+n, "PATH="+ruta, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		cfg, _ := os.ReadFile(filepath.Join(e.home, "config.toml"))
		e.escribir(filepath.Join(e.home, "config.toml"), strings.Replace(string(cfg), "[admision]", "[limpieza]\nmin_free_gb = 0\n[admision]\nlocal_preference_s = 0", 1))
	}
	a := c.eq[nombres[0]]
	c.vincula(nombres[0], nombres[1:]...)
	a.orden(append(slices.Clone(nombres[1:]), nombres[0])...)
	for _, e := range c.eq {
		e.hasta("listos para recibir", 15*time.Second, func() bool { return !strings.Contains(a.trun("status").out, "no recibe") })
	}
	return c, a
}

func (e *pc) programa(n, guion string) {
	e.escribir(filepath.Join(e.ts, "bin", n), "#!/bin/sh\n"+guion+"\n")
}

func (e *pc) orden(ns ...string) {
	e.t.Helper()
	if r := e.trun(append([]string{"order"}, ns...)...); r.cod != 0 {
		e.t.Fatalf("order: %+v", r)
	}
}

// proyecto crea un repositorio con un commit.
func (e *pc) proyecto(nombre string, ficheros map[string]string) string {
	e.t.Helper()
	d := filepath.Join(e.dir, nombre)
	for f, s := range ficheros {
		e.escribir(filepath.Join(d, f), s)
	}
	e.git(d, "init", "-q", "-b", "main")
	e.git(d, "config", "maintenance.auto", "false") // si no, git toca .git por detrás un rato después
	e.git(d, "add", "-A")
	e.git(d, "-c", "user.name=x", "-c", "user.email=x@x", "commit", "-qm", "uno")
	return d
}

func (e *pc) git(d string, args ...string) string {
	e.t.Helper()
	c := exec.Command("git", args...)
	c.Dir, c.Env = d, e.env
	o, err := c.CombinedOutput()
	if err != nil {
		e.t.Fatalf("git %v: %v\n%s", args, err, o)
	}
	return string(o)
}

// lanza trun en un proyecto de este equipo.
func (e *pc) lanza(dir string, args ...string) salida { return correr(e.en(dir, args...)) }

func (e *pc) agente(dir string, args ...string) salida {
	c := e.en(dir, args...)
	c.Env = append(c.Env, "CLAUDECODE=1")
	return correr(c)
}

func (r salida) es(t *testing.T, que string, cod int, partes ...string) {
	t.Helper()
	if r.cod != cod {
		t.Errorf("%s: sale %d y no %d\n--- out\n%s--- err\n%s", que, r.cod, cod, r.out, r.err)
	}
	for _, p := range partes {
		no := strings.HasPrefix(p, "!")
		if p = strings.TrimPrefix(p, "!"); strings.Contains(r.out+r.err, p) == no {
			t.Errorf("%s: %q %s\n--- out\n%s--- err\n%s", que, p, map[bool]string{true: "sobra en", false: "falta en"}[no], r.out, r.err)
		}
	}
}

// huella de una carpeta entera, con fechas y permisos: para saber que no se ha tocado.
func huella(t *testing.T, d string) string {
	t.Helper()
	h := sha256.New()
	err := filepath.WalkDir(d, func(r string, x fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		i, err := x.Info()
		if err != nil {
			return err
		}
		fmt.Fprintln(h, strings.TrimPrefix(r, d), i.Mode(), i.Size(), i.ModTime().UnixNano())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

const pasa = "echo '1 passed in 0.01s'\n"

// CA-3, CA-5, CA-6, CA-15 y CA-31: allí ve lo mismo que aquí, y aquí se ve lo mismo que sin trun.
func TestRemotoCopia(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b")
	d := a.proyecto("uno", map[string]string{
		".gitignore": ".env\n.env.test\n", "dato": "viejo\n", "sub/x": "x\n",
		".trun.toml": "[copia]\nincluir = [\".env.test\"]\nvariables = [\"DATABASE_URL\"]\n",
		"pytest.sh": `echo "soy $EQUIPO en $(pwd)"; cat dato nuevo; ls -A
echo "clave=$CLAVE_API url=$DATABASE_URL suelta=$SUELTA"
umask 2>&1; touch t; ls -l t | cut -c1-10; rm t
` + pasa})
	a.escribir(filepath.Join(d, "dato"), "cambiado\n")
	a.escribir(filepath.Join(d, "nuevo"), "sin seguir\n")
	a.escribir(filepath.Join(d, ".env"), "SECRETO=1\n")
	a.escribir(filepath.Join(d, ".env.test"), "X=1\n")
	antes, estado := huella(t, filepath.Join(d, ".git")), a.git(d, "--no-optional-locks", "status", "--porcelain")
	x := a.en("uno", "SUELTA=si", "pytest", "sub")
	x.Env = append(x.Env, "CLAVE_API=no-sale", "DATABASE_URL=postgres://aqui")
	r := correr(x)
	d, _ = filepath.EvalSymlinks(d)
	r.es(t, "va a b", 0, "soy b en "+d+"\n", "cambiado", "sin seguir", ".env.test", "!\n.env\n", "clave= url=postgres://aqui suelta=si",
		"b por wifi local", "!"+c.eq["b"].home)
	if h := huella(t, filepath.Join(d, ".git")); h != antes {
		t.Error(".git ha cambiado")
	}
	if s := a.git(d, "status", "--porcelain"); s != estado {
		t.Errorf("git status: %q y antes %q", s, estado)
	}
	mas := exec.Command("sh", "-c", "umask")
	o, _ := mas.Output()
	contiene(t, r.out, string(o))

	// CA-5: byte a byte, por separado y con el código.
	guion := "printf '\\033[31mrojo\\033[0m %s %s %s' \"$FORCE_COLOR\" \"$TZ\" \"$LANG\"; printf 'mal\\r\\nsin fin' >&2; printf 'ñ\\0fin'\nexit 3\n"
	a.proyecto("dos", map[string]string{"pytest.sh": guion})
	varias := []string{"FORCE_COLOR=1", "TZ=Asia/Tokyo", "LANG=es_ES.UTF-8"}
	directo := exec.Command("sh", "pytest.sh")
	directo.Dir, directo.Env = filepath.Join(a.dir, "dos"), append(slices.Clone(a.env), varias...)
	x = a.en("dos", "--quiet", "--host", "b", "pytest")
	x.Env = append(x.Env, varias...)
	con, sin := correr(x), correr(directo)
	if con.out != sin.out || con.err != sin.err || con.cod != 3 {
		t.Errorf("no sale lo mismo:\n%q\n%q\n%q\n%q\n%d", con.out, sin.out, con.err, sin.err, con.cod)
	}

	// CA-6: las rutas del fallo son las de aquí, también en el resumen.
	d = a.proyecto("tres", map[string]string{"pytest.sh": `echo "$(pwd)/tests/test_a.py:4: AssertionError"
echo "FAILED tests/test_a.py::test_uno - $(pwd)/x"; echo "1 failed in 0.01s"; exit 1` + "\n"})
	d, _ = filepath.EvalSymlinks(d)
	a.lanza("tres", "--host", "B", "pytest").es(t, "rutas", 1, d+"/tests/test_a.py:4", "test_uno", "sin comprobar", "trun --local pytest", "!/work/", "!"+c.eq["b"].home)
}

// CA-9, CA-25, CA-27, CA-33 y CA-37: qué resultado vale cuando un equipo no se conoce.
func TestRemotoComprobar(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b")
	for _, e := range c.eq {
		e.programa("vitest", `exec sh ./vitest.sh "$@"`)
		e.programa("playwright", `exec sh ./playwright.sh "$@"`)
	}
	marcado := func() bool { return strings.Contains(a.trun("status").out, "no recibe pytest de") }

	// Los unitarios pasan en b; los de integración, solo aquí.
	a.proyecto("base", map[string]string{"pytest.sh": `echo "corre en $EQUIPO"
[ "$1" = unit ] || [ $EQUIPO = a ] || { echo "FAILED t.py::t_bd - sin base"; echo "1 failed in 0.01s"; exit 1; }
` + pasa})
	a.agente("base", "pytest", "unit").es(t, "unitarios", 0, "corre en b", "!corre en a")
	r := a.agente("base", "pytest", "int")
	r.es(t, "integración", 0, "corre en a", "!corre en b", "allí falla 1 test y aquí pasa", "deja de recibir pytest")
	if !marcado() {
		t.Error("b tendría que estar marcado")
	}
	a.agente("base", "pytest", "unit").es(t, "marcado", 0, "corre en a", "!corre en b")

	// RF-93: si allí no llega a cargar ningún test, solo deja de recibir ese comando.
	a.proyecto("carga", map[string]string{"vitest.sh": `echo "corre en $EQUIPO"
[ "$2" != zz ] || [ $EQUIPO = a ] || { printf ' Test Files  1 failed (1)\n      Tests  no tests\n'; exit 1; }
printf ' Test Files  1 passed (1)\n      Tests  1 passed (1)\n'` + "\n"})
	a.agente("carga", "vitest", "run", "zz").es(t, "no carga", 0, "corre en a", "!corre en b", "deja de recibir este comando")
	a.agente("carga", "vitest", "run", "zz").es(t, "ese ya no va", 0, "corre en a", "!se repite")
	a.agente("carga", "vitest", "run", "otro").es(t, "los demás sí", 0, "corre en b", "!corre en a")
	// Ni si el runner no llega a arrancar y no da resumen.
	a.proyecto("arranca", map[string]string{"vitest.sh": `echo "corre en $EQUIPO"
[ "$2" != zz ] || [ $EQUIPO = a ] || { echo "Error [ERR_MODULE_NOT_FOUND]: no está /casa/de/a"; exit 1; }
printf ' Test Files  1 passed (1)\n      Tests  1 passed (1)\n'` + "\n"})
	a.agente("arranca", "vitest", "run", "zz").es(t, "no arranca", 0, "corre en a", "!corre en b", "deja de recibir este comando")
	a.agente("arranca", "vitest", "run", "otro").es(t, "los demás también", 0, "corre en b", "!corre en a")
	// Ni si falla una página de Playwright, aunque las demás de esa orden pasen.
	a.proyecto("paginas", map[string]string{"playwright.sh": `echo "corre en $EQUIPO"
[ "$2" != letras ] || [ $EQUIPO = a ] || { echo "  1 failed"; echo "  9 passed (3s)"; exit 1; }
echo "  9 passed (3s)"` + "\n"})
	a.agente("paginas", "playwright", "test", "letras").es(t, "una página", 0, "corre en a", "!corre en b", "deja de recibir este comando")
	a.agente("paginas", "playwright", "test", "letras").es(t, "esa ya no va", 0, "corre en a", "!se repite")
	a.agente("paginas", "playwright", "test", "publicas").es(t, "las demás páginas", 0, "corre en b", "!corre en a")
	if s := a.trun("status").out; strings.Contains(s, "no recibe vitest de") || strings.Contains(s, "no recibe playwright de") {
		t.Errorf("no es para todo el proyecto:\n%s", s)
	}

	// Un test roto de verdad: rojo, una sola salida, y b queda por bueno.
	a.proyecto("roto", map[string]string{"pytest.sh": `echo "corre en $EQUIPO"; echo "FAILED t.py::t_roto - no"; echo "1 failed in 0.01s"; exit 1` + "\n"})
	a.agente("roto", "pytest").es(t, "roto", 1, "corre en a", "!corre en b", "sale lo mismo")
	a.agente("roto", "pytest").es(t, "roto otra vez", 1, "corre en b", "!corre en a")

	// Con 200 fallos allí y uno aquí, el de aquí.
	a.proyecto("doscientos", map[string]string{"pytest.sh": `n=200; [ $EQUIPO = a ] && n=1; echo "$n failed in 0.01s"; exit 1` + "\n"})
	a.agente("doscientos", "pytest").es(t, "200 y 1", 1, "aquí falla 1 test", "!200 failed", "deja de recibir pytest")

	// Un verde en el que no corrió nada.
	a.proyecto("nada", map[string]string{"pytest.sh": `if [ $EQUIPO = b ]; then echo "3 skipped in 0.01s"; else echo "3 passed in 0.01s"; fi` + "\n"})
	a.agente("nada", "pytest").es(t, "todos omitidos", 0, "3 passed", "!3 skipped", "deja de recibir pytest")

	// Omitidos: se comprueba una vez por número.
	d := a.proyecto("omite", map[string]string{"n": "33", "pytest.sh": `echo "corre en $EQUIPO"; n=$(cat n); [ -f no ] && [ $EQUIPO = a ] && { echo "50 passed in 0.01s"; exit; }
echo "5 passed, $n skipped in 0.01s"` + "\n"})
	a.agente("omite", "pytest").es(t, "33 la primera", 0, "corre en a", "sale lo mismo")
	a.agente("omite", "pytest").es(t, "33 la segunda", 0, "corre en b", "!corre en a")
	a.escribir(filepath.Join(d, "n"), "40")
	a.agente("omite", "pytest").es(t, "40", 0, "corre en a", "sale lo mismo")
	a.escribir(filepath.Join(d, "n"), "41")
	a.escribir(filepath.Join(d, "no"), "")
	a.agente("omite", "pytest").es(t, "aquí ninguno", 0, "en b se han omitido 41 tests", "50 passed", "deja de recibir pytest")
	a.agente("omite", "pytest").es(t, "el siguiente", 0, "corre en a", "!corre en b")

	// Si se corrige entre las dos, no se marca. Y una marca se va al cambiar .trun.toml.
	d = filepath.Join(a.dir, "arregla")
	a.proyecto("arregla", map[string]string{"pytest.sh": `echo "corre en $EQUIPO"; [ -f arreglado ] || { echo si > ` + d + `/arreglado; echo "1 failed in 0.01s"; exit 1; }
` + pasa})
	a.agente("arregla", "pytest").es(t, "corregido a mitad", 0, "corre en a", "El código cambió", "!deja de recibir")
	a.agente("arregla", "pytest").es(t, "sigue recibiendo", 0, "corre en b", "!corre en a")
	a.escribir(filepath.Join(a.dir, "base", ".trun.toml"), "[proyecto]\nconcurrencia = 1\n")
	a.agente("base", "pytest", "unit").es(t, "sin marca", 0, "corre en b", "!corre en a")

	// Lo que no se comprueba: --host y prohibir.
	a.proyecto("manda", map[string]string{"pytest.sh": `echo "corre en $EQUIPO"; [ $EQUIPO = a ] || { echo "1 failed in 0.01s"; exit 1; }` + "\n"})
	a.agente("manda", "--host", "b", "pytest").es(t, "--host", 1, "corre en b", "!corre en a", "sin comprobar")
	a.proyecto("prohibe", map[string]string{".trun.toml": "[perfil.test]\nvuelta_a_local = \"prohibir\"\n", "pytest.sh": `echo "corre en $EQUIPO"; echo "1 failed in 0.01s"; exit 1` + "\n"})
	a.agente("prohibe", "pytest").es(t, "prohibir", 1, "corre en b", "!corre en a", "sin comprobar")

	// CA-34: con «Usar» apagado aquí, se comprueba igual.
	if r := a.trun("drain", "a"); r.cod != 0 {
		t.Fatalf("%+v", r)
	}
	a.proyecto("apagado", map[string]string{"pytest.sh": `echo "corre en $EQUIPO"; [ $EQUIPO = a ] || { echo "1 failed in 0.01s"; exit 1; }
` + pasa})
	a.agente("apagado", "pytest").es(t, "sin usar", 0, "corre en a", "!corre en b")
}

// RF-08: a un agente se le dice que `--local` lo deja aquí sin necesidad, y corre aquí igual.
func TestRemotoLocalDeAgente(t *testing.T) {
	t.Parallel()
	_, a := reparto(t, "a", "b")
	a.proyecto("uno", map[string]string{"pytest.sh": `echo "corre en $EQUIPO"` + "\n" + pasa, "Makefile": "build:\n\techo hecho en $$EQUIPO\n"})
	a.agente("uno", "--local", "--quiet", "pytest").es(t, "agente", 0, "corre en a", "⚠ LOCAL_FORCED", "quita --local")
	a.agente("uno", "pytest").es(t, "sin --local", 0, "corre en b", "!LOCAL_FORCED")
	a.agente("uno", "--local", "--reason", "usa el servidor de aquí", "pytest").es(t, "con motivo", 0, "corre en a", "!LOCAL_FORCED", "con --local: usa el servidor de aquí")
	a.lanza("uno", "--reason", "x", "pytest").es(t, "motivo sin --local", 2, "falta --local")
	gancho := func(cmd string) *exec.Cmd {
		x := a.en("uno", "hook")
		x.Stdin = strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"` + cmd + `"}}`)
		return x
	}
	if r := correr(gancho("trun --local pytest")); r.cod != 2 || !strings.Contains(r.err, "--reason") {
		t.Errorf("el hook tendría que pedir el motivo: %+v", r)
	}
	if r := correr(gancho("trun --local --reason servidor pytest")); r.cod != 0 {
		t.Errorf("con motivo pasa: %+v", r)
	}
	a.lanza("uno", "--local", "pytest").es(t, "una persona", 0, "corre en a", "!LOCAL_FORCED")
	a.agente("uno", "--local", "make", "build").es(t, "no podría salir", 0, "hecho en a", "!LOCAL_FORCED")
}

// CA-13, CA-24, CA-26, CA-32 y CA-36: los ficheros que deja un trabajo.
func TestRemotoFicheros(t *testing.T) {
	t.Parallel()
	_, a := reparto(t, "a", "b")
	lee := func(p ...string) string {
		b, _ := os.ReadFile(filepath.Join(append([]string{a.dir}, p...)...))
		return strings.TrimSpace(string(b))
	}
	web := map[string]string{".gitignore": ".next\nnext-env.d.ts\nfuera\n.env.local\n*.tsbuildinfo\n",
		"next.sh": "mkdir -p .next/cache; echo $EQUIPO > .next/quien; echo x > next-env.d.ts; echo x > tsconfig.tsbuildinfo\n"}
	a.proyecto("web", web)
	a.escribir(filepath.Join(a.dir, "web", ".next", "resto"), "de antes")
	a.lanza("web", "next", "build").es(t, "build", 0, "b por wifi local", "!se repite", "!FILES_LEFT")
	if lee("web", ".next", "quien") != "b" || lee("web", ".next", "resto") != "" {
		t.Errorf("en .next hay %q y %q", lee("web", ".next", "quien"), lee("web", ".next", "resto"))
	}
	// Con un .env sin declarar se queda, y lo dice.
	a.escribir(filepath.Join(a.dir, "web", ".env.local"), "X=1")
	a.lanza("web", "next", "build").es(t, "con .env", 0, "!por wifi", ".env.local", "incluir")
	if lee("web", ".next", "quien") != "a" {
		t.Error("tenía que correr aquí")
	}
	a.lanza("web", "--dry-run", "next", "build").es(t, "dry-run", 0, "motivo    hay un .env.local", "declara   `incluir")
	a.escribir(filepath.Join(a.dir, "web", ".trun.toml"), "[copia]\nincluir = [\".env.local\"]\n")
	a.lanza("web", "next", "build").es(t, "declarado", 0, "b por wifi local")

	// Uno que trun no conoce.
	a.proyecto("raro", map[string]string{"Makefile": "build:\n\techo hecho en $$EQUIPO\n"})
	a.lanza("raro", "make", "build").es(t, "sin conocer", 0, "hecho en a", "no sabe qué ficheros deja", "salidas")

	// Deja más de lo que trun conoce: se repite aquí y desde entonces se queda.
	web["next.sh"] += "mkdir -p fuera; echo $EQUIPO > fuera/quien\n"
	a.proyecto("mas", web)
	a.lanza("mas", "next", "build").es(t, "de más", 0, "se repite aquí", `salidas = [".next", "fuera"]`)
	if lee("mas", ".next", "quien") != "a" || lee("mas", "fuera", "quien") != "a" {
		t.Error("las dos carpetas tienen que ser de aquí")
	}
	a.lanza("mas", "next", "build").es(t, "después", 0, "!por wifi", "dejó más ficheros")

	// tsc que falla allí por un tipo generado que git ignora.
	a.proyecto("tipos", map[string]string{".gitignore": "gen.d.ts\n", "tsc.sh": "[ -f gen.d.ts ] || { echo 'error TS2307'; exit 2; }\n"})
	a.escribir(filepath.Join(a.dir, "tipos", "gen.d.ts"), "x")
	a.lanza("tipos", "tsc", "--noEmit").es(t, "tsc", 0, "!TS2307", "deja de recibir tsc")

	// Un informe vuelve, pase o falle; un snapshot nuevo se nombra; lo que git sigue no se toca.
	a.proyecto("informe", map[string]string{"sigue.xml": "mío", "pytest.sh": `for x; do case $x in --junitxml=*) echo "$EQUIPO" > "${x#*=}";; esac; done
mkdir -p snap; echo x > snap/nuevo; echo "1 failed in 0.01s"; exit 1` + "\n"})
	a.lanza("informe", "--host", "b", "pytest", "--junitxml=r.xml").es(t, "informe", 1, "FILES_LEFT", "snap")
	if lee("informe", "r.xml") != "b" {
		t.Errorf("r.xml: %q", lee("informe", "r.xml"))
	}
	a.lanza("informe", "--host", "b", "pytest", "--junitxml=sigue.xml").es(t, "seguido", 1, "No se ha sobrescrito sigue.xml")
	if lee("informe", "sigue.xml") != "mío" {
		t.Errorf("sigue.xml: %q", lee("informe", "sigue.xml"))
	}
}

// lento es un pytest que apunta sus procesos y espera; en los equipos que diga rápido, no.
func lento(cuaderno, rapido string) string {
	return `echo "corre en $EQUIPO"
[ $EQUIPO = "` + rapido + `" ] && { echo '1 passed in 0.01s'; exit 0; }
sleep 300 & echo $! >> ` + cuaderno + `/$EQUIPO; echo $$ >> ` + cuaderno + `/$EQUIPO; echo empezado; wait
`
}

// apuntados espera a que un equipo apunte sus dos procesos.
func apuntados(b *banco, f string) (ps []int) {
	b.t.Helper()
	b.hasta("arranque en "+f, 15*time.Second, func() bool {
		s, _ := os.ReadFile(f)
		ps = nil
		for _, l := range strings.Fields(string(s)) {
			n, _ := strconv.Atoi(l)
			ps = append(ps, n)
		}
		return len(ps) >= 2
	})
	return ps
}

func muertos(b *banco, max time.Duration, ps []int) {
	b.t.Helper()
	b.hasta("no queda ningún proceso", max, func() bool { return !slices.ContainsFunc(ps, vivo) })
}

// CA-14: Ctrl-C, --timeout y cancelar desde otro equipo no dejan nada allí.
func TestRemotoParar(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b", "c")
	q := t.TempDir()
	var w sync.WaitGroup
	for _, n := range []string{"ctrl", "plazo", "cancela"} {
		os.Mkdir(filepath.Join(q, n), 0o755)
		a.proyecto(n, map[string]string{"pytest.sh": lento(filepath.Join(q, n), "")})
	}
	x := a.en("ctrl", "--host", "b", "--cores", "1", "pytest")
	x.Start()
	w.Go(func() {
		r := a.lanza("plazo", "--host", "b", "--cores", "1", "--timeout", "3", "pytest")
		r.es(t, "--timeout", 124, "timeout")
	})
	y := a.en("cancela", "--host", "b", "--cores", "1", "pytest")
	var err strings.Builder
	y.Stderr = &err
	y.Start()
	pc, pp, px := apuntados(a.banco, filepath.Join(q, "ctrl", "b")), apuntados(a.banco, filepath.Join(q, "plazo", "b")), apuntados(a.banco, filepath.Join(q, "cancela", "b"))
	if s := a.trun("status").out; !strings.Contains(s, "· b") {
		t.Errorf("status no dice dónde corren:\n%s", s)
	}
	otro := c.eq["c"]
	var id string
	otro.hasta("c lo ve", 5*time.Second, func() bool {
		m := regexp.MustCompile(`a/\d+ .*cancela`).FindString(otro.trun("status").out)
		id, _, _ = strings.Cut(m, " ")
		return id != ""
	})
	otro.trun("cancel", id).es(t, "cancelar desde c", 0)
	x.Process.Signal(syscall.SIGINT)
	muertos(a.banco, 12*time.Second, slices.Concat(pc, pp, px))
	x.Wait()
	y.Wait()
	w.Wait()
	if n := x.ProcessState.ExitCode(); n != 130 && n != 129 { // el sh de macOS sale 129
		t.Errorf("Ctrl-C sale %d", n)
	}
	if n := y.ProcessState.ExitCode(); n != 143 {
		t.Errorf("cancelar sale %d\n%s", n, err.String())
	}
	a.hasta("sin reservas", 5*time.Second, func() bool {
		e := c.eq["b"].estado()
		return e.Maquinas[0].EnUso+e.Maquinas[1].EnUso+e.Maquinas[2].EnUso == 0
	})
}

// CA-11 y CA-12: se corta a mitad.
func TestRemotoCorte(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b", "c")
	q := t.TempDir()
	for _, n := range []string{"uno", "guion"} {
		os.Mkdir(filepath.Join(q, n), 0o755)
	}
	a.proyecto("test", map[string]string{"pytest.sh": lento(filepath.Join(q, "uno"), "a")})
	a.proyecto("guion", map[string]string{".trun.toml": "[perfil.script]\nsalidas = []\n", "x.sh": lento(filepath.Join(q, "guion"), "a")})
	type hecho struct {
		r salida
		t time.Time
	}
	test, guion := make(chan hecho, 1), make(chan hecho, 1)
	go func() { r := a.lanza("test", "--cores", "1", "pytest"); test <- hecho{r, time.Now()} }()
	go func() { r := a.lanza("guion", "--cores", "1", "sh", "x.sh"); guion <- hecho{r, time.Now()} }()
	ps := append(apuntados(a.banco, filepath.Join(q, "uno", "b")), apuntados(a.banco, filepath.Join(q, "guion", "b"))...)
	t0 := time.Now()
	c.eq["b"].wifi.congelar(true)
	g := <-guion
	g.r.es(t, "script", 76, "LINK_LOST", "corre en b", "!corre en a", "!corre en c")
	if d := g.t.Sub(t0); d > 20*time.Second {
		t.Errorf("el script tarda %s en enterarse", d)
	}
	otros := apuntados(a.banco, filepath.Join(q, "uno", "c"))
	if d := time.Since(t0); d > 20*time.Second {
		t.Errorf("tarda %s en relanzarse", d)
	}
	muertos(a.banco, 20*time.Second-time.Since(t0)+2*time.Second, ps)
	// El segundo corte, de golpe: termina aquí.
	c.eq["c"].wifi.cortar()
	h := <-test
	h.r.es(t, "test", 0, "corre en a", "!corre en b", "!corre en c", "relanzado")
	muertos(a.banco, 20*time.Second, otros)
	if s, _ := os.ReadFile(filepath.Join(q, "guion", "c")); len(s) > 0 {
		t.Error("el script se ha repetido")
	}
}

// CA-1, CA-4, CA-8, CA-18 y CA-20: a quién le toca.
func TestRemotoOrden(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b", "c")
	b, z := c.eq["b"], c.eq["c"]
	q := t.TempDir()
	espera := "echo \"corre en $EQUIPO\"; echo $EQUIPO >> " + q + "/$1; while [ ! -f " + q + "/sigue-$1 ]; do sleep 0.1; done; cat dato 2>/dev/null\n" + pasa
	ficheros := map[string]string{"dato": "antes\n", "pytest.sh": espera}
	for _, n := range []string{"p1", "p2", "p3", "p4"} {
		a.proyecto(n, ficheros)
	}
	z.proyecto("de-c", ficheros)
	donde := func(n string) string {
		var s []byte
		a.hasta("empieza "+n, 15*time.Second, func() bool { s, _ = os.ReadFile(filepath.Join(q, n)); return len(s) > 0 })
		return strings.TrimSpace(string(s))
	}
	sigue := func(ns ...string) {
		for _, n := range ns {
			a.escribir(filepath.Join(q, "sigue-"+n), "")
		}
	}
	var w sync.WaitGroup
	lanza := func(e *pc, dir, n string, op ...string) *salida {
		r := &salida{}
		w.Go(func() { *r = e.lanza(dir, append(op, "pytest", n)...) })
		return r
	}
	// Caben los tres en b; después, uno en cada uno.
	for i := range 3 {
		lanza(a, fmt.Sprintf("p%d", i+1), fmt.Sprintf("j%d", i), "--cores", "1")
	}
	if s := donde("j0") + donde("j1") + donde("j2"); s != "bbb" {
		t.Errorf("los tres que caben van a %s", s)
	}
	sigue("j0", "j1", "j2")
	w.Wait()
	var rs []*salida
	for i := range 3 {
		rs = append(rs, lanza(a, fmt.Sprintf("p%d", i+1), fmt.Sprintf("k%d", i), "--cores", "3"))
		donde(fmt.Sprintf("k%d", i))
	}
	if s := donde("k0") + donde("k1") + donde("k2"); s != "bca" {
		t.Errorf("de uno en uno van a %s", s)
	}
	sigue("k0", "k1", "k2")
	w.Wait()
	for _, r := range rs {
		r.es(t, "k", 0, "1 passed")
	}
	// El orden cambiado desde otro equipo vale enseguida.
	z.orden("c", "b", "a")
	a.hasta("llega el orden", 5*time.Second, func() bool { return a.ve() == "c b a" })
	lanza(a, "p1", "l")
	if s := donde("l"); s != "c" {
		t.Errorf("con el orden nuevo va a %s", s)
	}
	// En cola por el mismo proyecto: corre con lo que haya en el disco al empezar.
	r := lanza(a, "p1", "m", "--host", "c")
	a.hasta("en cola", 5*time.Second, func() bool { return len(a.estado().Cola) == 1 })
	contiene(t, a.estado().Cola[0].Motivo, "otro trabajo del mismo proyecto en c")
	a.escribir(filepath.Join(a.dir, "p1", "dato"), "despues\n")
	sigue("l", "m")
	w.Wait()
	r.es(t, "edición en cola", 0, "corre en c", "despues", "!antes")
	// Dos equipos piden a la vez los últimos núcleos de b.
	a.orden("b", "c", "a")
	z.hasta("llega el orden", 5*time.Second, func() bool { return z.ve() == "b c a" })
	lanza(a, "p4", "n1", "--cores", "3")
	lanza(z, "de-c", "n2", "--cores", "3")
	if s := donde("n1") + donde("n2"); s != "bc" && s != "cb" {
		t.Errorf("a la vez van a %s", s)
	}
	sigue("n1", "n2")
	w.Wait()
	// Con los demás apagados, aquí y sin esperar.
	b.apagar()
	z.apagar()
	a.hasta("caen", 20*time.Second, func() bool { return a.otra("b").Estado == "caida" && a.otra("c").Estado == "caida" })
	sigue("o")
	s := a.lanza("p2", "pytest", "o")
	s.es(t, "los demás apagados", 0, "corre en a")
	if s.d > 3*time.Second {
		t.Errorf("tarda %s", s.d)
	}
}

// CA-10 y CA-40: allí falta algo.
func TestRemotoFalta(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b", "c")
	// Un programa que falta se descubre al ejecutar: pasa al siguiente y queda marcado.
	for _, n := range []string{"a", "c"} {
		c.eq[n].programa("revisa", `echo "revisa en $EQUIPO"`)
	}
	a.proyecto("lint", map[string]string{".trun.toml": "[perfil.script]\nsalidas = []\n"})
	a.lanza("lint", "revisa").es(t, "sin el programa", 0, "revisa en c", "REMOTE_PATH_MISSING")
	contiene(t, a.trun("status").out, "no tiene revisa")
	// El único con flutter no puede instalar: salida y código de esa instalación.
	c.eq["b"].programa("flutter", `[ "$1" = pub ] && { echo "pub no encuentra x" >&2; exit 69; }; echo no`)
	c.eq["b"].trun("config", "set", "limpieza.log_ttl_days", "15") // relee también el entorno
	a.hasta("a sabe que b tiene flutter", 10*time.Second, func() bool { return strings.Contains(a.trun("status", "--json").out, `"flutter`) })
	a.proyecto("app", map[string]string{"pubspec.yaml": "name: app\n", "pubspec.lock": "x\n"})
	for _, que := range []string{"la primera", "la segunda"} {
		r := a.lanza("app", "flutter", "test")
		r.es(t, que, 69, "pub no encuentra x", "DEPS_INSTALL_FAILED")
		if r.d > 15*time.Second {
			t.Errorf("%s tarda %s", que, r.d)
		}
	}
}

// R-16: en un terminal, lo de allí es un terminal: tamaño, teclas y Ctrl-C. Y una tubería
// que parecía vacía y luego trae datos (R-8).
func TestRemotoTerminal(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b")
	q := t.TempDir()
	a.proyecto("tty", map[string]string{"pytest.sh": `echo "corre en $EQUIPO"; [ -t 0 ] && [ -t 1 ] && echo "terminal de $(stty size)"
printf 'dime: '; read x; echo "leo <$x>"; ` + pasa})
	en := func(dir string, args ...string) *terminal {
		viejo := a.banco.dir
		a.banco.dir = filepath.Join(viejo, dir)
		defer func() { a.banco.dir = viejo }()
		return a.terminal(args...)
	}
	cod, s := en("tty", "pytest").espera("dime: ", "hola\r").fin()
	if cod != 0 {
		t.Errorf("sale %d", cod)
	}
	contiene(t, s, "corre en b", "terminal de 40 160", "leo <hola>", "b por wifi local")
	a.proyecto("corta", map[string]string{"pytest.sh": lento(q, "")})
	x := en("corta", "--host", "b", "pytest").espera("empezado", "")
	ps := apuntados(a.banco, filepath.Join(q, "b"))
	x.p.Write([]byte{3})
	if cod, s = x.fin(); cod < 129 {
		t.Errorf("Ctrl-C sale %d\n%s", cod, s)
	}
	muertos(a.banco, 12*time.Second, ps)

	a.proyecto("tubo", map[string]string{"pytest.sh": `echo "corre en $EQUIPO"; cat; ` + pasa})
	k := a.en("tubo", "pytest")
	w, _ := k.StdinPipe()
	go func() { time.Sleep(1500 * time.Millisecond); fmt.Fprint(w, "tarde\n"); w.Close() }()
	correr(k).es(t, "datos tardíos", 0, "corre en a", "tarde", "!corre en b")
	k = a.en("tubo", "pytest")
	k.Stdin = strings.NewReader("pronto\n")
	correr(k).es(t, "datos", 0, "corre en a", "pronto", "!por wifi")
	_ = c
}
