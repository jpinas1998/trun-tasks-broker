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

// Jobs that run on another machine (docs/specs/0003-trabajos-en-otros-equipos.md). Each machine
// has its HOME, its PATH and its EQUIPO variable. The programs are fake: `pytest` runs the
// project's pytest.sh, and that way each test decides what happens on each machine.

// sharing links the machines. The first one is the one that launches and goes last in the order.
func sharing(t *testing.T, names ...string) (*homeDir, *pc) {
	t.Helper()
	c := freshHome(t, names...)
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("hace falta git")
	}
	for n, e := range c.eq {
		bin, homeDir := filepath.Join(e.ts, "bin"), filepath.Join(e.ts, "casa")
		for _, p := range []string{"pytest", "next", "tsc", "node"} {
			e.program(p, "exec sh ./"+p+`.sh "$@"`)
		}
		if err := os.Symlink(git, filepath.Join(bin, "git")); err != nil {
			t.Fatal(err)
		}
		path := bin + ":/usr/bin:/bin:/usr/sbin:/sbin"
		for _, f := range []string{".profile", ".zshrc"} { // trund reads the account's shell, not $SHELL
			e.write(filepath.Join(homeDir, f), "export EQUIPO="+n+" PATH="+path+"\n")
		}
		e.env = append(e.env, "HOME="+homeDir, "EQUIPO="+n, "PATH="+path, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		cfg, _ := os.ReadFile(filepath.Join(e.home, "config.toml"))
		e.write(filepath.Join(e.home, "config.toml"), strings.Replace(string(cfg), "[admision]", "[limpieza]\nmin_free_gb = 0\n[admision]\nlocal_preference_s = 0", 1))
	}
	a := c.eq[names[0]]
	c.linkTo(names[0], names[1:]...)
	a.order(append(slices.Clone(names[1:]), names[0])...)
	for _, e := range c.eq {
		e.until("listos para recibir", 15*time.Second, func() bool { return !strings.Contains(a.trun("status").out, "no recibe") })
	}
	return c, a
}

func (e *pc) program(n, script string) {
	e.write(filepath.Join(e.ts, "bin", n), "#!/bin/sh\n"+script+"\n")
}

func (e *pc) order(ns ...string) {
	e.t.Helper()
	if r := e.trun(append([]string{"order"}, ns...)...); r.code != 0 {
		e.t.Fatalf("order: %+v", r)
	}
}

// project creates a repository with one commit.
func (e *pc) project(name string, files map[string]string) string {
	e.t.Helper()
	d := filepath.Join(e.dir, name)
	for f, s := range files {
		e.write(filepath.Join(d, f), s)
	}
	e.git(d, "init", "-q", "-b", "main")
	e.git(d, "config", "maintenance.auto", "false") // otherwise git touches .git behind our back a while later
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

// launches trun in a project of this machine.
func (e *pc) launches(dir string, args ...string) output { return runCmd(e.en(dir, args...)) }

func (e *pc) agent(dir string, args ...string) output {
	c := e.en(dir, args...)
	c.Env = append(c.Env, "CLAUDECODE=1")
	return runCmd(c)
}

func (r output) es(t *testing.T, what string, code int, parts ...string) {
	t.Helper()
	if r.code != code {
		t.Errorf("%s: sale %d y no %d\n--- out\n%s--- err\n%s", what, r.code, code, r.out, r.err)
	}
	for _, p := range parts {
		no := strings.HasPrefix(p, "!")
		if p = strings.TrimPrefix(p, "!"); strings.Contains(r.out+r.err, p) == no {
			t.Errorf("%s: %q %s\n--- out\n%s--- err\n%s", what, p, map[bool]string{true: "sobra en", false: "falta en"}[no], r.out, r.err)
		}
	}
}

// fingerprint of a whole folder, with dates and permissions: to know that it has not been
// touched.
func fingerprint(t *testing.T, d string) string {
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

const passes = "echo '1 passed in 0.01s'\n"

// CA-3, CA-5, CA-6, CA-15 and CA-31: it sees there the same as here, and here the same is seen
// as without trun.
func TestRemotoCopia(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	d := a.project("uno", map[string]string{
		".gitignore": ".env\n.env.test\n", "dato": "viejo\n", "sub/x": "x\n",
		".trun.toml": "[copia]\nincluir = [\".env.test\"]\nvariables = [\"DATABASE_URL\"]\n",
		"pytest.sh": `echo "soy $EQUIPO en $(pwd)"; cat dato nuevo; ls -A
echo "clave=$CLAVE_API url=$DATABASE_URL suelta=$SUELTA"
umask 2>&1; touch t; ls -l t | cut -c1-10; rm t
` + passes})
	a.write(filepath.Join(d, "dato"), "cambiado\n")
	a.write(filepath.Join(d, "nuevo"), "sin seguir\n")
	a.write(filepath.Join(d, ".env"), "SECRETO=1\n")
	a.write(filepath.Join(d, ".env.test"), "X=1\n")
	before, state := fingerprint(t, filepath.Join(d, ".git")), a.git(d, "--no-optional-locks", "status", "--porcelain")
	x := a.en("uno", "SUELTA=si", "pytest", "sub")
	x.Env = append(x.Env, "CLAVE_API=no-sale", "DATABASE_URL=postgres://aqui")
	r := runCmd(x)
	d, _ = filepath.EvalSymlinks(d)
	r.es(t, "va a b", 0, "soy b en "+d+"\n", "cambiado", "sin seguir", ".env.test", "!\n.env\n", "clave= url=postgres://aqui suelta=si",
		"b por wifi local", "!"+c.eq["b"].home)
	if h := fingerprint(t, filepath.Join(d, ".git")); h != before {
		t.Error(".git ha cambiado")
	}
	if s := a.git(d, "status", "--porcelain"); s != state {
		t.Errorf("git status: %q y antes %q", s, state)
	}
	more := exec.Command("sh", "-c", "umask")
	o, _ := more.Output()
	contains(t, r.out, string(o))

	// CA-5: byte by byte, separately and with the code.
	script := "printf '\\033[31mrojo\\033[0m %s %s %s' \"$FORCE_COLOR\" \"$TZ\" \"$LANG\"; printf 'mal\\r\\nsin fin' >&2; printf 'ñ\\0fin'\nexit 3\n"
	a.project("dos", map[string]string{"pytest.sh": script})
	several := []string{"FORCE_COLOR=1", "TZ=Asia/Tokyo", "LANG=es_ES.UTF-8"}
	direct := exec.Command("sh", "pytest.sh")
	direct.Dir, direct.Env = filepath.Join(a.dir, "dos"), append(slices.Clone(a.env), several...)
	x = a.en("dos", "--quiet", "--host", "b", "pytest")
	x.Env = append(x.Env, several...)
	con, without := runCmd(x), runCmd(direct)
	if con.out != without.out || con.err != without.err || con.code != 3 {
		t.Errorf("no sale lo mismo:\n%q\n%q\n%q\n%q\n%d", con.out, without.out, con.err, without.err, con.code)
	}

	// CA-6: the paths of the failure are the ones here, also in the summary.
	d = a.project("tres", map[string]string{"pytest.sh": `echo "$(pwd)/tests/test_a.py:4: AssertionError"
echo "FAILED tests/test_a.py::test_uno - $(pwd)/x"; echo "1 failed in 0.01s"; exit 1` + "\n"})
	d, _ = filepath.EvalSymlinks(d)
	a.launches("tres", "--host", "B", "pytest").es(t, "rutas", 1, d+"/tests/test_a.py:4", "test_uno", "sin comprobar", "trun --local pytest", "!/work/", "!"+c.eq["b"].home)
}

// CA-9, CA-25, CA-27, CA-33 and CA-37: which result counts when a machine is not known.
func TestRemotoComprobar(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	for _, e := range c.eq {
		e.program("vitest", `exec sh ./vitest.sh "$@"`)
		e.program("playwright", `exec sh ./playwright.sh "$@"`)
	}
	marked := func() bool { return strings.Contains(a.trun("status").out, "no recibe pytest de") }

	// The unit ones pass on b; the integration ones, only here.
	a.project("base", map[string]string{"pytest.sh": `echo "corre en $EQUIPO"
[ "$1" = unit ] || [ $EQUIPO = a ] || { echo "FAILED t.py::t_bd - sin base"; echo "1 failed in 0.01s"; exit 1; }
` + passes})
	a.agent("base", "pytest", "unit").es(t, "unitarios", 0, "corre en b", "!corre en a")
	r := a.agent("base", "pytest", "int")
	r.es(t, "integración", 0, "corre en a", "!corre en b", "allí falla 1 test y aquí pasa", "deja de recibir pytest")
	if !marked() {
		t.Error("b tendría que estar marcado")
	}
	a.agent("base", "pytest", "unit").es(t, "marcado", 0, "corre en a", "!corre en b")

	// RF-93: if no test gets to load there, it only stops taking that command.
	a.project("carga", map[string]string{"vitest.sh": `echo "corre en $EQUIPO"
[ "$2" != zz ] || [ $EQUIPO = a ] || { printf ' Test Files  1 failed (1)\n      Tests  no tests\n'; exit 1; }
printf ' Test Files  1 passed (1)\n      Tests  1 passed (1)\n'` + "\n"})
	a.agent("carga", "vitest", "run", "zz").es(t, "no carga", 0, "corre en a", "!corre en b", "deja de recibir este comando")
	a.agent("carga", "vitest", "run", "zz").es(t, "ese ya no va", 0, "corre en a", "!se repite")
	a.agent("carga", "vitest", "run", "otro").es(t, "los demás sí", 0, "corre en b", "!corre en a")
	// Nor if the runner does not get to start and gives no summary.
	a.project("arranca", map[string]string{"vitest.sh": `echo "corre en $EQUIPO"
[ "$2" != zz ] || [ $EQUIPO = a ] || { echo "Error [ERR_MODULE_NOT_FOUND]: no está /casa/de/a"; exit 1; }
printf ' Test Files  1 passed (1)\n      Tests  1 passed (1)\n'` + "\n"})
	a.agent("arranca", "vitest", "run", "zz").es(t, "no arranca", 0, "corre en a", "!corre en b", "deja de recibir este comando")
	a.agent("arranca", "vitest", "run", "otro").es(t, "los demás también", 0, "corre en b", "!corre en a")
	// Nor if a Playwright page fails, even if the others of that command pass.
	a.project("paginas", map[string]string{"playwright.sh": `echo "corre en $EQUIPO"
[ "$2" != letras ] || [ $EQUIPO = a ] || { echo "  1 failed"; echo "  9 passed (3s)"; exit 1; }
echo "  9 passed (3s)"` + "\n"})
	a.agent("paginas", "playwright", "test", "letras").es(t, "una página", 0, "corre en a", "!corre en b", "deja de recibir este comando")
	a.agent("paginas", "playwright", "test", "letras").es(t, "esa ya no va", 0, "corre en a", "!se repite")
	a.agent("paginas", "playwright", "test", "publicas").es(t, "las demás páginas", 0, "corre en b", "!corre en a")
	if s := a.trun("status").out; strings.Contains(s, "no recibe vitest de") || strings.Contains(s, "no recibe playwright de") {
		t.Errorf("no es para todo el proyecto:\n%s", s)
	}

	// A really broken test: red, a single output, and b is taken as good.
	a.project("roto", map[string]string{"pytest.sh": `echo "corre en $EQUIPO"; echo "FAILED t.py::t_roto - no"; echo "1 failed in 0.01s"; exit 1` + "\n"})
	a.agent("roto", "pytest").es(t, "roto", 1, "corre en a", "!corre en b", "sale lo mismo")
	a.agent("roto", "pytest").es(t, "roto otra vez", 1, "corre en b", "!corre en a")

	// With 200 failures there and one here, the one here.
	a.project("doscientos", map[string]string{"pytest.sh": `n=200; [ $EQUIPO = a ] && n=1; echo "$n failed in 0.01s"; exit 1` + "\n"})
	a.agent("doscientos", "pytest").es(t, "200 y 1", 1, "aquí falla 1 test", "!200 failed", "deja de recibir pytest")

	// A green in which nothing ran.
	a.project("nada", map[string]string{"pytest.sh": `if [ $EQUIPO = b ]; then echo "3 skipped in 0.01s"; else echo "3 passed in 0.01s"; fi` + "\n"})
	a.agent("nada", "pytest").es(t, "todos omitidos", 0, "3 passed", "!3 skipped", "deja de recibir pytest")

	// Skipped ones: checked once per number.
	d := a.project("omite", map[string]string{"n": "33", "pytest.sh": `echo "corre en $EQUIPO"; n=$(cat n); [ -f no ] && [ $EQUIPO = a ] && { echo "50 passed in 0.01s"; exit; }
echo "5 passed, $n skipped in 0.01s"` + "\n"})
	a.agent("omite", "pytest").es(t, "33 la primera", 0, "corre en a", "sale lo mismo")
	a.agent("omite", "pytest").es(t, "33 la segunda", 0, "corre en b", "!corre en a")
	a.write(filepath.Join(d, "n"), "40")
	a.agent("omite", "pytest").es(t, "40", 0, "corre en a", "sale lo mismo")
	a.write(filepath.Join(d, "n"), "41")
	a.write(filepath.Join(d, "no"), "")
	a.agent("omite", "pytest").es(t, "aquí ninguno", 0, "en b se han omitido 41 tests", "50 passed", "deja de recibir pytest")
	a.agent("omite", "pytest").es(t, "el siguiente", 0, "corre en a", "!corre en b")

	// If it is fixed between the two, it is not marked. And a mark goes away when .trun.toml
	// changes.
	d = filepath.Join(a.dir, "arregla")
	a.project("arregla", map[string]string{"pytest.sh": `echo "corre en $EQUIPO"; [ -f arreglado ] || { echo si > ` + d + `/arreglado; echo "1 failed in 0.01s"; exit 1; }
` + passes})
	a.agent("arregla", "pytest").es(t, "corregido a mitad", 0, "corre en a", "El código cambió", "!deja de recibir")
	a.agent("arregla", "pytest").es(t, "sigue recibiendo", 0, "corre en b", "!corre en a")
	a.write(filepath.Join(a.dir, "base", ".trun.toml"), "[proyecto]\nconcurrencia = 1\n")
	a.agent("base", "pytest", "unit").es(t, "sin marca", 0, "corre en b", "!corre en a")

	// What is not checked: --host and prohibir.
	a.project("manda", map[string]string{"pytest.sh": `echo "corre en $EQUIPO"; [ $EQUIPO = a ] || { echo "1 failed in 0.01s"; exit 1; }` + "\n"})
	a.agent("manda", "--host", "b", "pytest").es(t, "--host", 1, "corre en b", "!corre en a", "sin comprobar")
	a.project("prohibe", map[string]string{".trun.toml": "[perfil.test]\nvuelta_a_local = \"prohibir\"\n", "pytest.sh": `echo "corre en $EQUIPO"; echo "1 failed in 0.01s"; exit 1` + "\n"})
	a.agent("prohibe", "pytest").es(t, "prohibir", 1, "corre en b", "!corre en a", "sin comprobar")

	// CA-34: with "Use" switched off here, it is checked all the same.
	if r := a.trun("drain", "a"); r.code != 0 {
		t.Fatalf("%+v", r)
	}
	a.project("apagado", map[string]string{"pytest.sh": `echo "corre en $EQUIPO"; [ $EQUIPO = a ] || { echo "1 failed in 0.01s"; exit 1; }
` + passes})
	a.agent("apagado", "pytest").es(t, "sin usar", 0, "corre en a", "!corre en b")
}

// RF-08: an agent is told that `--local` keeps it here for no reason, and it runs here all the
// same.
func TestRemotoLocalDeAgente(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b")
	a.project("uno", map[string]string{"pytest.sh": `echo "corre en $EQUIPO"` + "\n" + passes, "Makefile": "build:\n\techo hecho en $$EQUIPO\n"})
	a.agent("uno", "--local", "--quiet", "pytest").es(t, "agente", 0, "corre en a", "⚠ LOCAL_FORCED", "quita --local")
	a.agent("uno", "pytest").es(t, "sin --local", 0, "corre en b", "!LOCAL_FORCED")
	a.agent("uno", "--local", "--reason", "usa el servidor de aquí", "pytest").es(t, "con motivo", 0, "corre en a", "!LOCAL_FORCED", "con --local: usa el servidor de aquí")
	a.launches("uno", "--reason", "x", "pytest").es(t, "motivo sin --local", 2, "falta --local")
	hookFile := func(cmd string) *exec.Cmd {
		x := a.en("uno", "hook")
		x.Stdin = strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"` + cmd + `"}}`)
		return x
	}
	if r := runCmd(hookFile("trun --local pytest")); r.code != 2 || !strings.Contains(r.err, "--reason") {
		t.Errorf("el hook tendría que pedir el motivo: %+v", r)
	}
	if r := runCmd(hookFile("trun --local --reason servidor pytest")); r.code != 0 {
		t.Errorf("con motivo pasa: %+v", r)
	}
	a.launches("uno", "--local", "pytest").es(t, "una persona", 0, "corre en a", "!LOCAL_FORCED")
	a.agent("uno", "--local", "make", "build").es(t, "no podría salir", 0, "hecho en a", "!LOCAL_FORCED")
}

// CA-13, CA-24, CA-26, CA-32 and CA-36: the files a job leaves.
func TestRemotoFicheros(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b")
	reads := func(p ...string) string {
		b, _ := os.ReadFile(filepath.Join(append([]string{a.dir}, p...)...))
		return strings.TrimSpace(string(b))
	}
	web := map[string]string{".gitignore": ".next\nnext-env.d.ts\nfuera\n.env.local\n*.tsbuildinfo\n",
		"next.sh": "mkdir -p .next/cache; echo $EQUIPO > .next/quien; echo x > next-env.d.ts; echo x > tsconfig.tsbuildinfo\n"}
	a.project("web", web)
	a.write(filepath.Join(a.dir, "web", ".next", "resto"), "de antes")
	a.launches("web", "next", "build").es(t, "build", 0, "b por wifi local", "!se repite", "!FILES_LEFT")
	if reads("web", ".next", "quien") != "b" || reads("web", ".next", "resto") != "" {
		t.Errorf("en .next hay %q y %q", reads("web", ".next", "quien"), reads("web", ".next", "resto"))
	}
	// With an undeclared .env it stays, and says so.
	a.write(filepath.Join(a.dir, "web", ".env.local"), "X=1")
	a.launches("web", "next", "build").es(t, "con .env", 0, "!por wifi", ".env.local", "incluir")
	if reads("web", ".next", "quien") != "a" {
		t.Error("tenía que correr aquí")
	}
	a.launches("web", "--dry-run", "next", "build").es(t, "dry-run", 0, "motivo    hay un .env.local", "declara   `incluir")
	a.write(filepath.Join(a.dir, "web", ".trun.toml"), "[copia]\nincluir = [\".env.local\"]\n")
	a.launches("web", "next", "build").es(t, "declarado", 0, "b por wifi local")

	// One that trun does not know.
	a.project("raro", map[string]string{"Makefile": "build:\n\techo hecho en $$EQUIPO\n"})
	a.launches("raro", "make", "build").es(t, "sin conocer", 0, "hecho en a", "no sabe qué ficheros deja", "salidas")

	// It leaves more than trun knows about: it is repeated here and stays from then on.
	web["next.sh"] += "mkdir -p fuera; echo $EQUIPO > fuera/quien\n"
	a.project("mas", web)
	a.launches("mas", "next", "build").es(t, "de más", 0, "se repite aquí", `salidas = [".next", "fuera"]`)
	if reads("mas", ".next", "quien") != "a" || reads("mas", "fuera", "quien") != "a" {
		t.Error("las dos carpetas tienen que ser de aquí")
	}
	a.launches("mas", "next", "build").es(t, "después", 0, "!por wifi", "dejó más ficheros")

	// tsc failing there because of a generated type that git ignores.
	a.project("tipos", map[string]string{".gitignore": "gen.d.ts\n", "tsc.sh": "[ -f gen.d.ts ] || { echo 'error TS2307'; exit 2; }\n"})
	a.write(filepath.Join(a.dir, "tipos", "gen.d.ts"), "x")
	a.launches("tipos", "tsc", "--noEmit").es(t, "tsc", 0, "!TS2307", "deja de recibir tsc")

	// A report comes back, whether it passes or fails; a new snapshot is named; what git tracks
	// is not touched.
	a.project("informe", map[string]string{"sigue.xml": "mío", "pytest.sh": `for x; do case $x in --junitxml=*) echo "$EQUIPO" > "${x#*=}";; esac; done
mkdir -p snap; echo x > snap/nuevo; echo "1 failed in 0.01s"; exit 1` + "\n"})
	a.launches("informe", "--host", "b", "pytest", "--junitxml=r.xml").es(t, "informe", 1, "FILES_LEFT", "snap")
	if reads("informe", "r.xml") != "b" {
		t.Errorf("r.xml: %q", reads("informe", "r.xml"))
	}
	a.launches("informe", "--host", "b", "pytest", "--junitxml=sigue.xml").es(t, "seguido", 1, "No se ha sobrescrito sigue.xml")
	if reads("informe", "sigue.xml") != "mío" {
		t.Errorf("sigue.xml: %q", reads("informe", "sigue.xml"))
	}
}

// slow is a pytest that records its processes and waits; on the machines named in fast, not.
func slow(notebook, fast string) string {
	return `echo "corre en $EQUIPO"
[ $EQUIPO = "` + fast + `" ] && { echo '1 passed in 0.01s'; exit 0; }
sleep 300 & echo $! >> ` + notebook + `/$EQUIPO; echo $$ >> ` + notebook + `/$EQUIPO; echo empezado; wait
`
}

// notedOnes waits for a machine to record its two processes.
func notedOnes(b *bench, f string) (ps []int) {
	b.t.Helper()
	b.until("arranque en "+f, 15*time.Second, func() bool {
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

func dead(b *bench, max time.Duration, ps []int) {
	b.t.Helper()
	b.until("no queda ningún proceso", max, func() bool { return !slices.ContainsFunc(ps, alive) })
}

// CA-14: Ctrl-C, --timeout and cancelling from another machine leave nothing there.
func TestRemotoParar(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b", "c")
	q := t.TempDir()
	var w sync.WaitGroup
	for _, n := range []string{"ctrl", "plazo", "cancela"} {
		os.Mkdir(filepath.Join(q, n), 0o755)
		a.project(n, map[string]string{"pytest.sh": slow(filepath.Join(q, n), "")})
	}
	x := a.en("ctrl", "--host", "b", "--cores", "1", "pytest")
	x.Start()
	w.Go(func() {
		r := a.launches("plazo", "--host", "b", "--cores", "1", "--timeout", "3", "pytest")
		r.es(t, "--timeout", 124, "timeout")
	})
	y := a.en("cancela", "--host", "b", "--cores", "1", "pytest")
	var err strings.Builder
	y.Stderr = &err
	y.Start()
	pc, pp, px := notedOnes(a.bench, filepath.Join(q, "ctrl", "b")), notedOnes(a.bench, filepath.Join(q, "plazo", "b")), notedOnes(a.bench, filepath.Join(q, "cancela", "b"))
	if s := a.trun("status").out; !strings.Contains(s, "· b") {
		t.Errorf("status no dice dónde corren:\n%s", s)
	}
	other := c.eq["c"]
	var id string
	other.until("c lo ve", 5*time.Second, func() bool {
		m := regexp.MustCompile(`a/\d+ .*cancela`).FindString(other.trun("status").out)
		id, _, _ = strings.Cut(m, " ")
		return id != ""
	})
	other.trun("cancel", id).es(t, "cancelar desde c", 0)
	x.Process.Signal(syscall.SIGINT)
	dead(a.bench, 12*time.Second, slices.Concat(pc, pp, px))
	x.Wait()
	y.Wait()
	w.Wait()
	if n := x.ProcessState.ExitCode(); n != 130 && n != 129 { // macOS's sh exits with 129
		t.Errorf("Ctrl-C sale %d", n)
	}
	if n := y.ProcessState.ExitCode(); n != 143 {
		t.Errorf("cancelar sale %d\n%s", n, err.String())
	}
	a.until("sin reservas", 5*time.Second, func() bool {
		e := c.eq["b"].state()
		return e.Machines[0].InUse+e.Machines[1].InUse+e.Machines[2].InUse == 0
	})
}

// CA-11 and CA-12: it is cut off halfway.
func TestRemotoCorte(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b", "c")
	q := t.TempDir()
	for _, n := range []string{"uno", "guion"} {
		os.Mkdir(filepath.Join(q, n), 0o755)
	}
	a.project("test", map[string]string{"pytest.sh": slow(filepath.Join(q, "uno"), "a")})
	a.project("guion", map[string]string{".trun.toml": "[perfil.script]\nsalidas = []\n", "x.sh": slow(filepath.Join(q, "guion"), "a")})
	type doneCh struct {
		r output
		t time.Time
	}
	test, script := make(chan doneCh, 1), make(chan doneCh, 1)
	go func() { r := a.launches("test", "--cores", "1", "pytest"); test <- doneCh{r, time.Now()} }()
	go func() { r := a.launches("guion", "--cores", "1", "sh", "x.sh"); script <- doneCh{r, time.Now()} }()
	ps := append(notedOnes(a.bench, filepath.Join(q, "uno", "b")), notedOnes(a.bench, filepath.Join(q, "guion", "b"))...)
	t0 := time.Now()
	c.eq["b"].wifi.freeze(true)
	g := <-script
	g.r.es(t, "script", 76, "LINK_LOST", "corre en b", "!corre en a", "!corre en c")
	if d := g.t.Sub(t0); d > 20*time.Second {
		t.Errorf("el script tarda %s en enterarse", d)
	}
	others := notedOnes(a.bench, filepath.Join(q, "uno", "c"))
	if d := time.Since(t0); d > 20*time.Second {
		t.Errorf("tarda %s en relanzarse", d)
	}
	dead(a.bench, 20*time.Second-time.Since(t0)+2*time.Second, ps)
	// The second cut, all of a sudden: it ends here.
	c.eq["c"].wifi.cut()
	h := <-test
	h.r.es(t, "test", 0, "corre en a", "!corre en b", "!corre en c", "relanzado")
	dead(a.bench, 20*time.Second, others)
	if s, _ := os.ReadFile(filepath.Join(q, "guion", "c")); len(s) > 0 {
		t.Error("el script se ha repetido")
	}
}

// CA-1, CA-4, CA-8, CA-18 and CA-20: whose turn it is.
func TestRemotoOrden(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b", "c")
	b, z := c.eq["b"], c.eq["c"]
	q := t.TempDir()
	waits := "echo \"corre en $EQUIPO\"; echo $EQUIPO >> " + q + "/$1; while [ ! -f " + q + "/sigue-$1 ]; do sleep 0.1; done; cat dato 2>/dev/null\n" + passes
	files := map[string]string{"dato": "antes\n", "pytest.sh": waits}
	for _, n := range []string{"p1", "p2", "p3", "p4"} {
		a.project(n, files)
	}
	z.project("de-c", files)
	where := func(n string) string {
		var s []byte
		a.until("empieza "+n, 15*time.Second, func() bool { s, _ = os.ReadFile(filepath.Join(q, n)); return len(s) > 0 })
		return strings.TrimSpace(string(s))
	}
	goOn := func(ns ...string) {
		for _, n := range ns {
			a.write(filepath.Join(q, "sigue-"+n), "")
		}
	}
	var w sync.WaitGroup
	launches := func(e *pc, dir, n string, op ...string) *output {
		r := &output{}
		w.Go(func() { *r = e.launches(dir, append(op, "pytest", n)...) })
		return r
	}
	// All three fit on b; afterwards, one on each.
	for i := range 3 {
		launches(a, fmt.Sprintf("p%d", i+1), fmt.Sprintf("j%d", i), "--cores", "1")
	}
	if s := where("j0") + where("j1") + where("j2"); s != "bbb" {
		t.Errorf("los tres que caben van a %s", s)
	}
	goOn("j0", "j1", "j2")
	w.Wait()
	var rs []*output
	for i := range 3 {
		rs = append(rs, launches(a, fmt.Sprintf("p%d", i+1), fmt.Sprintf("k%d", i), "--cores", "3"))
		where(fmt.Sprintf("k%d", i))
	}
	if s := where("k0") + where("k1") + where("k2"); s != "bca" {
		t.Errorf("de uno en uno van a %s", s)
	}
	goOn("k0", "k1", "k2")
	w.Wait()
	for _, r := range rs {
		r.es(t, "k", 0, "1 passed")
	}
	// The order changed from another machine holds right away.
	z.order("c", "b", "a")
	a.until("llega el orden", 5*time.Second, func() bool { return a.ve() == "c b a" })
	launches(a, "p1", "l")
	if s := where("l"); s != "c" {
		t.Errorf("con el orden nuevo va a %s", s)
	}
	// Queued because of the same project: it runs with whatever is on disk when it starts.
	r := launches(a, "p1", "m", "--host", "c")
	a.until("en cola", 5*time.Second, func() bool { return len(a.state().Queue) == 1 })
	contains(t, a.state().Queue[0].Reason, "otro trabajo del mismo proyecto en c")
	a.write(filepath.Join(a.dir, "p1", "dato"), "despues\n")
	goOn("l", "m")
	w.Wait()
	r.es(t, "edición en cola", 0, "corre en c", "despues", "!antes")
	// Two machines ask at once for b's last cores.
	a.order("b", "c", "a")
	z.until("llega el orden", 5*time.Second, func() bool { return z.ve() == "b c a" })
	launches(a, "p4", "n1", "--cores", "3")
	launches(z, "de-c", "n2", "--cores", "3")
	if s := where("n1") + where("n2"); s != "bc" && s != "cb" {
		t.Errorf("a la vez van a %s", s)
	}
	goOn("n1", "n2")
	w.Wait()
	// With the others off, here and without waiting.
	b.shutDown()
	z.shutDown()
	a.until("caen", 20*time.Second, func() bool { return a.relaunched("b").State == "caida" && a.relaunched("c").State == "caida" })
	goOn("o")
	s := a.launches("p2", "pytest", "o")
	s.es(t, "los demás apagados", 0, "corre en a")
	if s.d > 3*time.Second {
		t.Errorf("tarda %s", s.d)
	}
}

// CA-10 and CA-40: something is missing there.
func TestRemotoFalta(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b", "c")
	// A missing program is found out when running: it moves on to the next one and is marked.
	for _, n := range []string{"a", "c"} {
		c.eq[n].program("revisa", `echo "revisa en $EQUIPO"`)
	}
	a.project("lint", map[string]string{".trun.toml": "[perfil.script]\nsalidas = []\n"})
	a.launches("lint", "revisa").es(t, "sin el programa", 0, "revisa en c", "REMOTE_PATH_MISSING")
	contains(t, a.trun("status").out, "no tiene revisa")
	// The only one with flutter cannot install: output and code of that installation.
	c.eq["b"].program("flutter", `[ "$1" = pub ] && { echo "pub no encuentra x" >&2; exit 69; }; echo no`)
	c.eq["b"].trun("config", "set", "limpieza.log_ttl_days", "15") // it also rereads the environment
	a.until("a sabe que b tiene flutter", 10*time.Second, func() bool { return strings.Contains(a.trun("status", "--json").out, `"flutter`) })
	a.project("app", map[string]string{"pubspec.yaml": "name: app\n", "pubspec.lock": "x\n"})
	for _, what := range []string{"la primera", "la segunda"} {
		r := a.launches("app", "flutter", "test")
		r.es(t, what, 69, "pub no encuentra x", "DEPS_INSTALL_FAILED")
		if r.d > 15*time.Second {
			t.Errorf("%s tarda %s", what, r.d)
		}
	}
}

// R-16: on a terminal, what is there is a terminal: size, keys and Ctrl-C. And a pipe that
// looked empty and then brings data (R-8).
func TestRemotoTerminal(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	q := t.TempDir()
	a.project("tty", map[string]string{"pytest.sh": `echo "corre en $EQUIPO"; [ -t 0 ] && [ -t 1 ] && echo "terminal de $(stty size)"
printf 'dime: '; read x; echo "leo <$x>"; ` + passes})
	en := func(dir string, args ...string) *terminal {
		old := a.bench.dir
		a.bench.dir = filepath.Join(old, dir)
		defer func() { a.bench.dir = old }()
		return a.terminal(args...)
	}
	code, s := en("tty", "pytest").waits("dime: ", "hola\r").end()
	if code != 0 {
		t.Errorf("sale %d", code)
	}
	contains(t, s, "corre en b", "terminal de 40 160", "leo <hola>", "b por wifi local")
	a.project("corta", map[string]string{"pytest.sh": slow(q, "")})
	x := en("corta", "--host", "b", "pytest").waits("empezado", "")
	ps := notedOnes(a.bench, filepath.Join(q, "b"))
	x.p.Write([]byte{3})
	if code, s = x.end(); code < 129 {
		t.Errorf("Ctrl-C sale %d\n%s", code, s)
	}
	dead(a.bench, 12*time.Second, ps)

	a.project("tubo", map[string]string{"pytest.sh": `echo "corre en $EQUIPO"; cat; ` + passes})
	k := a.en("tubo", "pytest")
	w, _ := k.StdinPipe()
	go func() { time.Sleep(1500 * time.Millisecond); fmt.Fprint(w, "tarde\n"); w.Close() }()
	runCmd(k).es(t, "datos tardíos", 0, "corre en a", "tarde", "!corre en b")
	k = a.en("tubo", "pytest")
	k.Stdin = strings.NewReader("pronto\n")
	runCmd(k).es(t, "datos", 0, "corre en a", "pronto", "!por wifi")
	_ = c
}
