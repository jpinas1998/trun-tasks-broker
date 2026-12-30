package e2e

import (
	"crypto/sha256"
	"encoding/json"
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

// Jobs that run on another machine (docs/specs/0003-jobs-on-other-machines.md). Each machine
// has its HOME, its PATH and its EQUIPO variable. The programs are fake: `pytest` runs the
// project's pytest.sh, and that way each test decides what happens on each machine.

// sharing links the machines. The first one is the one that launches and goes last in the order.
func sharing(t *testing.T, names ...string) (*homeDir, *pc) {
	t.Helper()
	c := freshHome(t, names...)
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is needed")
	}
	for n, e := range c.eq {
		bin, homeDir := filepath.Join(e.ts, "bin"), filepath.Join(e.ts, "home")
		for _, p := range []string{"pytest", "next", "tsc", "node"} {
			e.program(p, held+"exec sh ./"+p+`.sh "$@"`)
		}
		if err := os.Symlink(git, filepath.Join(bin, "git")); err != nil {
			t.Fatal(err)
		}
		path := bin + ":/usr/bin:/bin:/usr/sbin:/sbin"
		for _, f := range []string{".profile", ".zshrc"} { // trund reads the account's shell, not $SHELL
			e.write(filepath.Join(homeDir, f), "export MACHINE="+n+" PATH="+path+"\n")
		}
		e.env = append(e.env, "HOME="+homeDir, "MACHINE="+n, "PATH="+path, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		cfg, _ := os.ReadFile(filepath.Join(e.home, "config.toml"))
		e.write(filepath.Join(e.home, "config.toml"), strings.Replace(string(cfg), "[admission]", "[cleanup]\nmin_free_gb = 0\n[admission]\nlocal_preference_s = 0", 1))
	}
	a := c.eq[names[0]]
	c.linkTo(names[0], names[1:]...)
	a.order(append(slices.Clone(names[1:]), names[0])...)
	for _, e := range c.eq {
		e.until("ready to take jobs", 15*time.Second, func() bool { return !strings.Contains(a.trun("status").out, "takes no") })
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
	e.git(d, "-c", "user.name=x", "-c", "user.email=x@x", "commit", "-qm", "one")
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
	r := runCmd(c)
	if strings.Contains(r.err, "stops taking") { // the other machine says so a moment later
		for t0 := time.Now(); e.marks() == e.marked && time.Since(t0) < 3*time.Second; {
			time.Sleep(20 * time.Millisecond)
		}
		e.marked = e.marks()
	}
	return r
}

// marks are the things that this machine knows the others no longer take.
func (e *pc) marks() (n int) {
	var s struct {
		Machines []struct {
			Marks []any `json:"marks"`
		} `json:"machines"`
	}
	_ = json.Unmarshal([]byte(e.trun("status", "--json").out), &s)
	for _, m := range s.Machines {
		n += len(m.Marks)
	}
	return n
}

func (r output) es(t *testing.T, what string, code int, parts ...string) {
	t.Helper()
	if r.code != code {
		t.Errorf("%s: it exits %d and not %d\n--- out\n%s--- err\n%s", what, r.code, code, r.out, r.err)
	}
	for _, p := range parts {
		no := strings.HasPrefix(p, "!")
		if p = strings.TrimPrefix(p, "!"); strings.Contains(r.out+r.err, p) == no {
			t.Errorf("%s: %q %s\n--- out\n%s--- err\n%s", what, p, map[bool]string{true: "extra in", false: "missing in"}[no], r.out, r.err)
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
func TestRemoteCopy(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	d := a.project("one", map[string]string{
		".gitignore": ".env\n.env.test\n", "datum": "old\n", "sub/x": "x\n",
		".trun.toml": "[copy]\ninclude = [\".env.test\"]\nvariables = [\"DATABASE_URL\"]\n",
		"pytest.sh": `echo "I am $MACHINE in $(pwd)"; cat datum new; ls -A
echo "key=$SECRET_API url=$DATABASE_URL loose=$LOOSE"
umask 2>&1; touch t; ls -l t | cut -c1-10; rm t
` + passes})
	a.write(filepath.Join(d, "datum"), "changed\n")
	a.write(filepath.Join(d, "new"), "untracked\n")
	a.write(filepath.Join(d, ".env"), "SECRETO=1\n")
	a.write(filepath.Join(d, ".env.test"), "X=1\n")
	before, state := fingerprint(t, filepath.Join(d, ".git")), a.git(d, "--no-optional-locks", "status", "--porcelain")
	x := a.en("one", "LOOSE=yes", "pytest", "sub")
	x.Env = append(x.Env, "SECRET_API=stays-here", "DATABASE_URL=postgres://here")
	r := runCmd(x)
	d, _ = filepath.EvalSymlinks(d)
	r.es(t, "it goes to b", 0, "I am b in "+d+"\n", "changed", "untracked", ".env.test", "!\n.env\n", "key= url=postgres://here loose=yes",
		"b over local Wi-Fi", "!"+c.eq["b"].home)
	if h := fingerprint(t, filepath.Join(d, ".git")); h != before {
		t.Error(".git has changed")
	}
	if s := a.git(d, "status", "--porcelain"); s != state {
		t.Errorf("git status: %q and before %q", s, state)
	}
	more := exec.Command("sh", "-c", "umask")
	o, _ := more.Output()
	contains(t, r.out, string(o))

	// CA-5: byte by byte, separately and with the code.
	script := "printf '\\033[31mred\\033[0m %s %s %s' \"$FORCE_COLOR\" \"$TZ\" \"$LANG\"; printf 'bad\\r\\nno end' >&2; printf 'ñ\\0end'\nexit 3\n"
	a.project("two", map[string]string{"pytest.sh": script})
	several := []string{"FORCE_COLOR=1", "TZ=Asia/Tokyo", "LANG=es_ES.UTF-8"}
	direct := exec.Command("sh", "pytest.sh")
	direct.Dir, direct.Env = filepath.Join(a.dir, "two"), append(slices.Clone(a.env), several...)
	x = a.en("two", "--quiet", "--host", "b", "pytest")
	x.Env = append(x.Env, several...)
	with, without := runCmd(x), runCmd(direct)
	if with.out != without.out || with.err != without.err || with.code != 3 {
		t.Errorf("the output is not the same:\n%q\n%q\n%q\n%q\n%d", with.out, without.out, with.err, without.err, with.code)
	}

	// CA-6: the paths of the failure are the ones here, also in the summary.
	d = a.project("three", map[string]string{"pytest.sh": `echo "$(pwd)/tests/test_a.py:4: AssertionError"
echo "FAILED tests/test_a.py::test_one - $(pwd)/x"; echo "1 failed in 0.01s"; exit 1` + "\n"})
	d, _ = filepath.EvalSymlinks(d)
	a.launches("three", "--host", "B", "pytest").es(t, "rutas", 1, d+"/tests/test_a.py:4", "test_one", "unchecked", "trun --local pytest", "!/work/", "!"+c.eq["b"].home)
}

// CA-9, CA-25, CA-27, CA-33 and CA-37: which result counts when a machine is not known.
func TestRemoteCheck(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	for _, e := range c.eq {
		e.program("vitest", `exec sh ./vitest.sh "$@"`)
		e.program("playwright", `exec sh ./playwright.sh "$@"`)
	}
	// The unit ones pass on b; the integration ones, only here.
	a.project("base", map[string]string{"pytest.sh": `echo "runs on $MACHINE"
[ "$1" = unit ] || [ $MACHINE = a ] || { echo "FAILED t.py::t_db - no database"; echo "1 failed in 0.01s"; exit 1; }
` + passes})
	a.agent("base", "pytest", "unit").es(t, "unit ones", 0, "runs on b", "!runs on a")
	r := a.agent("base", "pytest", "int")
	r.es(t, "integration", 0, "runs on a", "!runs on b", "there it fails 1 test and here it passes", "stops taking this command")
	a.agent("base", "pytest", "int").es(t, "that one no longer goes", 0, "runs on a", "t.py > t_db", "!it is repeated")
	a.agent("base", "pytest", "unit").es(t, "the unit ones still do", 0, "runs on b", "!runs on a") // 0007, R-18

	// RF-93: if no test gets to load there, it only stops taking that command.
	a.project("carga", map[string]string{"vitest.sh": `echo "runs on $MACHINE"
[ "$2" != zz ] || [ $MACHINE = a ] || { printf ' Test Files  1 failed (1)\n      Tests  no tests\n'; exit 1; }
printf ' Test Files  1 passed (1)\n      Tests  1 passed (1)\n'` + "\n"})
	a.agent("carga", "vitest", "run", "zz").es(t, "no carga", 0, "runs on a", "!runs on b", "stops taking this command")
	a.agent("carga", "vitest", "run", "zz").es(t, "that one no longer goes", 0, "runs on a", "!it is repeated")
	a.agent("carga", "vitest", "run", "other").es(t, "the others do", 0, "runs on b", "!runs on a")
	// Nor if the runner does not get to start and gives no summary.
	a.project("it starts", map[string]string{"vitest.sh": `echo "runs on $MACHINE"
[ "$2" != zz ] || [ $MACHINE = a ] || { echo "Error [ERR_MODULE_NOT_FOUND]: not found /home/of/a"; exit 1; }
printf ' Test Files  1 passed (1)\n      Tests  1 passed (1)\n'` + "\n"})
	a.agent("it starts", "vitest", "run", "zz").es(t, "it does not start", 0, "runs on a", "!runs on b", "stops taking this command")
	a.agent("it starts", "vitest", "run", "other").es(t, "the others too", 0, "runs on b", "!runs on a")
	// Nor if a Playwright page fails, even if the others of that command pass.
	a.project("paginas", map[string]string{"playwright.sh": `echo "runs on $MACHINE"
[ "$2" != letters ] || [ $MACHINE = a ] || { echo "  1 failed"; echo "  9 passed (3s)"; exit 1; }
echo "  9 passed (3s)"` + "\n"})
	a.agent("paginas", "playwright", "test", "letters").es(t, "one page", 0, "runs on a", "!runs on b", "stops taking this command")
	a.agent("paginas", "playwright", "test", "letters").es(t, "that one no longer goes", 0, "runs on a", "!it is repeated")
	a.agent("paginas", "playwright", "test", "public").es(t, "the other pages", 0, "runs on b", "!runs on a")
	if s := a.trun("status").out; strings.Contains(s, "takes no vitest from") || strings.Contains(s, "takes no playwright from") {
		t.Errorf("it is not for the whole project:\n%s", s)
	}

	// A really broken test: red, a single output, and b is taken as good.
	a.project("broken", map[string]string{"pytest.sh": `echo "runs on $MACHINE"; echo "FAILED t.py::t_broken - no"; echo "1 failed in 0.01s"; exit 1` + "\n"})
	a.agent("broken", "pytest").es(t, "broken", 1, "runs on a", "!runs on b", "the result is the same")
	a.agent("broken", "pytest").es(t, "broken again", 1, "runs on b", "!runs on a")

	// With 200 failures there and one here, the one here.
	a.project("two hundred", map[string]string{"pytest.sh": `n=200; [ $MACHINE = a ] && n=1; echo "$n failed in 0.01s"; exit 1` + "\n"})
	a.agent("two hundred", "pytest").es(t, "200 and 1", 1, "here it fails 1 test", "!200 failed", "stops taking this command")

	// A green in which nothing ran.
	a.project("nothing", map[string]string{"pytest.sh": `if [ $MACHINE = b ]; then echo "3 skipped in 0.01s"; else echo "3 passed in 0.01s"; fi` + "\n"})
	a.agent("nothing", "pytest").es(t, "all skipped", 0, "3 passed", "!3 skipped in", "stops taking pytest")

	// Skipped ones: checked once per number.
	d := a.project("skips", map[string]string{"n": "33", "pytest.sh": `echo "runs on $MACHINE"; n=$(cat n); [ -f no ] && [ $MACHINE = a ] && { echo "50 passed in 0.01s"; exit; }
echo "5 passed, $n skipped in 0.01s"` + "\n"})
	a.agent("skips", "pytest").es(t, "33 the first time", 0, "runs on a", "the result is the same")
	a.agent("skips", "pytest").es(t, "33 the second time", 0, "runs on b", "!runs on a")
	a.write(filepath.Join(d, "n"), "40")
	a.agent("skips", "pytest").es(t, "40", 0, "runs on a", "the result is the same")
	a.write(filepath.Join(d, "n"), "41")
	a.write(filepath.Join(d, "no"), "")
	a.agent("skips", "pytest").es(t, "none here", 0, "on b 41 tests were skipped", "50 passed", "stops taking pytest")
	a.agent("skips", "pytest").es(t, "the next one", 0, "runs on a", "!runs on b")

	// If it is fixed between the two, it is not marked. And a mark goes away when .trun.toml
	// changes.
	d = filepath.Join(a.dir, "fixes")
	a.project("fixes", map[string]string{"pytest.sh": `echo "runs on $MACHINE"; [ -f fixed ] || { echo yes > ` + d + `/fixed; echo "1 failed in 0.01s"; exit 1; }
` + passes})
	a.agent("fixes", "pytest").es(t, "fixed halfway", 0, "runs on a", "The code changed", "!stops taking")
	a.agent("fixes", "pytest").es(t, "it still takes jobs", 0, "runs on b", "!runs on a")
	a.write(filepath.Join(a.dir, "base", ".trun.toml"), "[project]\nconcurrency = 1\n")
	a.agent("base", "pytest", "unit").es(t, "without a mark", 0, "runs on b", "!runs on a")

	// What is not checked: --host and `forbid`.
	a.project("orders", map[string]string{"pytest.sh": `echo "runs on $MACHINE"; [ $MACHINE = a ] || { echo "1 failed in 0.01s"; exit 1; }` + "\n"})
	a.agent("orders", "--host", "b", "pytest").es(t, "--host", 1, "runs on b", "!runs on a", "unchecked")
	a.project("forbids", map[string]string{".trun.toml": "[profile.test]\nlocal_fallback = \"forbid\"\n", "pytest.sh": `echo "runs on $MACHINE"; echo "1 failed in 0.01s"; exit 1` + "\n"})
	a.agent("forbids", "pytest").es(t, "forbid", 1, "runs on b", "!runs on a", "unchecked")

	// CA-34: with "Use" switched off here, it is checked all the same.
	if r := a.trun("drain", "a"); r.code != 0 {
		t.Fatalf("%+v", r)
	}
	a.project("off", map[string]string{"pytest.sh": `echo "runs on $MACHINE"; [ $MACHINE = a ] || { echo "1 failed in 0.01s"; exit 1; }
` + passes})
	a.agent("off", "pytest").es(t, "not used", 0, "runs on a", "!runs on b")
}

// RF-08: an agent is told that `--local` keeps it here for no reason, and it runs here all the
// same.
func TestRemoteLocalFromAgent(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b")
	a.project("one", map[string]string{"pytest.sh": `echo "runs on $MACHINE"` + "\n" + passes, "Makefile": "build:\n\techo made on $$MACHINE\n"})
	a.agent("one", "--local", "--quiet", "pytest").es(t, "agent", 0, "runs on a", "⚠ LOCAL_FORCED", "remove --local")
	a.agent("one", "pytest").es(t, "without --local", 0, "runs on b", "!LOCAL_FORCED")
	a.agent("one", "--local", "--reason", "it uses the server here", "pytest").es(t, "with a reason", 0, "runs on a", "!LOCAL_FORCED", "with --local: it uses the server here")
	a.launches("one", "--reason", "x", "pytest").es(t, "reason without --local", 2, "--local is missing")
	hookFile := func(cmd string) *exec.Cmd {
		x := a.en("one", "hook")
		x.Stdin = strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"` + cmd + `"}}`)
		return x
	}
	if r := runCmd(hookFile("trun --local pytest")); r.code != 2 || !strings.Contains(r.err, "--reason") {
		t.Errorf("the hook should ask for the reason: %+v", r)
	}
	if r := runCmd(hookFile("trun --local --reason servidor pytest")); r.code != 0 {
		t.Errorf("with a reason it goes through: %+v", r)
	}
	a.launches("one", "--local", "pytest").es(t, "a person", 0, "runs on a", "!LOCAL_FORCED")
	a.agent("one", "--local", "make", "build").es(t, "it could not leave", 0, "made on a", "!LOCAL_FORCED")
}

// CA-13, CA-24, CA-26, CA-32 and CA-36: the files a job leaves.
func TestRemoteFiles(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b")
	reads := func(p ...string) string {
		b, _ := os.ReadFile(filepath.Join(append([]string{a.dir}, p...)...))
		return strings.TrimSpace(string(b))
	}
	web := map[string]string{".gitignore": ".next\nnext-env.d.ts\noutside\n.env.local\n*.tsbuildinfo\n",
		"next.sh": "mkdir -p .next/cache; echo $MACHINE > .next/who; echo x > next-env.d.ts; echo x > tsconfig.tsbuildinfo\n"}
	a.project("web", web)
	a.write(filepath.Join(a.dir, "web", ".next", "rest"), "from before")
	a.launches("web", "next", "build").es(t, "build", 0, "b over local Wi-Fi", "!it is repeated", "!FILES_LEFT")
	if reads("web", ".next", "who") != "b" || reads("web", ".next", "rest") != "" {
		t.Errorf(".next has %q and %q", reads("web", ".next", "who"), reads("web", ".next", "rest"))
	}
	// With an undeclared .env it stays, and says so.
	a.write(filepath.Join(a.dir, "web", ".env.local"), "X=1")
	a.launches("web", "next", "build").es(t, "with .env", 0, "!over local Wi-Fi", ".env.local", "include")
	if reads("web", ".next", "who") != "a" {
		t.Error("it had to run here")
	}
	a.launches("web", "--dry-run", "next", "build").es(t, "dry-run", 0, "reason    there is a .env.local", "declare   `include")
	a.write(filepath.Join(a.dir, "web", ".trun.toml"), "[copy]\ninclude = [\".env.local\"]\n")
	a.launches("web", "next", "build").es(t, "declared", 0, "b over local Wi-Fi")

	// One that trun does not know.
	a.project("odd", map[string]string{"Makefile": "build:\n\techo made on $$MACHINE\n"})
	a.launches("odd", "make", "build").es(t, "unknown", 0, "made on a", "does not know which files it leaves", "outputs")

	// It leaves more than trun knows about: it is repeated here and stays from then on.
	web["next.sh"] += "mkdir -p outside; echo $MACHINE > outside/who\n"
	a.project("more", web)
	a.launches("more", "next", "build").es(t, "extra", 0, "it is repeated here", `outputs = [".next", "outside"]`)
	if reads("more", ".next", "who") != "a" || reads("more", "outside", "who") != "a" {
		t.Error("both folders have to be from here")
	}
	a.launches("more", "next", "build").es(t, "afterwards", 0, "!over local Wi-Fi", "it left more files")

	// tsc failing there because of a generated type that git ignores.
	a.project("types", map[string]string{".gitignore": "gen.d.ts\n", "tsc.sh": "[ -f gen.d.ts ] || { echo 'error TS2307'; exit 2; }\n"})
	a.write(filepath.Join(a.dir, "types", "gen.d.ts"), "x")
	a.launches("types", "tsc", "--noEmit").es(t, "tsc", 0, "!TS2307", "stops taking tsc")

	// A report comes back, whether it passes or fails; a new snapshot is named; what git tracks
	// is not touched.
	a.project("report", map[string]string{"still.xml": "mine", "pytest.sh": `for x; do case $x in --junitxml=*) echo "$MACHINE" > "${x#*=}";; esac; done
mkdir -p snap; echo x > snap/new; echo "1 failed in 0.01s"; exit 1` + "\n"})
	a.launches("report", "--host", "b", "pytest", "--junitxml=r.xml").es(t, "report", 1, "FILES_LEFT", "snap")
	if reads("report", "r.xml") != "b" {
		t.Errorf("r.xml: %q", reads("report", "r.xml"))
	}
	a.launches("report", "--host", "b", "pytest", "--junitxml=still.xml").es(t, "tracked", 1, "still.xml has not been overwritten")
	if reads("report", "still.xml") != "mine" {
		t.Errorf("still.xml: %q", reads("report", "still.xml"))
	}
}

// slow is a pytest that records its processes and waits; on the machines named in fast, not.
func slow(notebook, fast string) string {
	return `echo "runs on $MACHINE"
[ $MACHINE = "` + fast + `" ] && { echo '1 passed in 0.01s'; exit 0; }
sleep 300 & echo $! >> ` + notebook + `/$MACHINE; echo $$ >> ` + notebook + `/$MACHINE; echo started; wait
`
}

// notedOnes waits for a machine to record its two processes.
func notedOnes(b *bench, f string) (ps []int) {
	b.t.Helper()
	b.until("start-up on "+f, 15*time.Second, func() bool {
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
	b.until("no process is left", max, func() bool { return !slices.ContainsFunc(ps, alive) })
}

// CA-14: Ctrl-C, --timeout and cancelling from another machine leave nothing there.
func TestRemoteStop(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b", "c")
	q := t.TempDir()
	var w sync.WaitGroup
	for _, n := range []string{"ctrl", "deadline", "cancels"} {
		os.Mkdir(filepath.Join(q, n), 0o755)
		a.project(n, map[string]string{"pytest.sh": slow(filepath.Join(q, n), "")})
	}
	x := a.en("ctrl", "--host", "b", "--cores", "1", "pytest")
	x.Start()
	w.Go(func() {
		r := a.launches("deadline", "--host", "b", "--cores", "1", "--timeout", "3", "pytest")
		r.es(t, "--timeout", 124, "timeout")
	})
	y := a.en("cancels", "--host", "b", "--cores", "1", "pytest")
	var err strings.Builder
	y.Stderr = &err
	y.Start()
	pc, pp, px := notedOnes(a.bench, filepath.Join(q, "ctrl", "b")), notedOnes(a.bench, filepath.Join(q, "deadline", "b")), notedOnes(a.bench, filepath.Join(q, "cancels", "b"))
	if s := a.trun("status").out; !strings.Contains(s, "· b") {
		t.Errorf("status does not say where they run:\n%s", s)
	}
	other := c.eq["c"]
	var id string
	other.until("c sees it", 5*time.Second, func() bool {
		m := regexp.MustCompile(`a/\d+ .*cancels`).FindString(other.trun("status").out)
		id, _, _ = strings.Cut(m, " ")
		return id != ""
	})
	other.trun("cancel", id).es(t, "cancel from c", 0)
	x.Process.Signal(syscall.SIGINT)
	dead(a.bench, 12*time.Second, slices.Concat(pc, pp, px))
	x.Wait()
	y.Wait()
	w.Wait()
	if n := x.ProcessState.ExitCode(); n != 130 && n != 129 { // macOS's sh exits with 129
		t.Errorf("Ctrl-C exits %d", n)
	}
	if n := y.ProcessState.ExitCode(); n != 143 {
		t.Errorf("cancel exits %d\n%s", n, err.String())
	}
	a.until("without reservations", 5*time.Second, func() bool {
		e := c.eq["b"].state()
		return e.Machines[0].InUse+e.Machines[1].InUse+e.Machines[2].InUse == 0
	})
}

// CA-11 and CA-12: it is cut off halfway.
func TestRemoteCut(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b", "c")
	q := t.TempDir()
	for _, n := range []string{"one", "script", "lint"} {
		os.Mkdir(filepath.Join(q, n), 0o755)
	}
	a.project("test", map[string]string{"pytest.sh": slow(filepath.Join(q, "one"), "a")})
	a.project("script", map[string]string{".trun.toml": "[profile.script]\noutputs = []\n", "x.sh": slow(filepath.Join(q, "script"), "a")})
	a.project("lint", map[string]string{"eslint.sh": slow(filepath.Join(q, "lint"), "a")})
	for _, e := range c.eq {
		e.program("eslint", "exec sh ./eslint.sh")
	}
	type doneCh struct {
		r output
		t time.Time
	}
	test, script, lint := make(chan doneCh, 1), make(chan doneCh, 1), make(chan doneCh, 1)
	go func() { r := a.launches("test", "--cores", "1", "pytest"); test <- doneCh{r, time.Now()} }()
	go func() { r := a.launches("script", "--cores", "1", "sh", "x.sh"); script <- doneCh{r, time.Now()} }()
	go func() { r := a.launches("lint", "--cores", "1", "eslint", "src"); lint <- doneCh{r, time.Now()} }()
	ps := slices.Concat(notedOnes(a.bench, filepath.Join(q, "one", "b")), notedOnes(a.bench, filepath.Join(q, "script", "b")), notedOnes(a.bench, filepath.Join(q, "lint", "b")))
	a.until("what they have written so far has arrived", 10*time.Second, func() bool {
		logs, _ := filepath.Glob(filepath.Join(a.home, "logs", "*"))
		return len(slices.DeleteFunc(logs, func(f string) bool { return !strings.Contains(reads(f), "started") })) == 3
	})
	t0 := time.Now()
	c.eq["b"].wifi.freeze(true)
	g := <-script
	g.r.es(t, "script", 76, "LINK_LOST", "runs on b", "!runs on a", "!runs on c")
	if d := g.t.Sub(t0); d > 20*time.Second {
		t.Errorf("the script takes %s to find out", d)
	}
	others := append(notedOnes(a.bench, filepath.Join(q, "one", "c")), notedOnes(a.bench, filepath.Join(q, "lint", "c"))...)
	if d := time.Since(t0); d > 20*time.Second {
		t.Errorf("it takes %s to be launched again", d)
	}
	dead(a.bench, 20*time.Second-time.Since(t0)+2*time.Second, ps)
	// The second cut, all of a sudden: it ends here.
	c.eq["c"].wifi.cut()
	h := <-test
	h.r.es(t, "test", 0, "runs on a", "!runs on b", "!runs on c", "launched again")
	h = <-lint // a check is repeated too (0008, R-6)
	h.r.es(t, "check", 0, "runs on a", "!runs on b", "!runs on c", "launched again")
	dead(a.bench, 20*time.Second, others)
	if s, _ := os.ReadFile(filepath.Join(q, "script", "c")); len(s) > 0 {
		t.Error("the script has been repeated")
	}
}

// CA-1, CA-4, CA-8, CA-18 and CA-20: whose turn it is.
func TestRemoteOrder(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b", "c")
	b, z := c.eq["b"], c.eq["c"]
	q := t.TempDir()
	waits := "echo \"runs on $MACHINE\"; echo $MACHINE >> " + q + "/$1; while [ ! -f " + q + "/go-$1 ]; do sleep 0.1; done; cat datum 2>/dev/null\n" + passes
	files := map[string]string{"datum": "antes\n", "pytest.sh": waits}
	for _, n := range []string{"p1", "p2", "p3", "p4"} {
		a.project(n, files)
	}
	z.project("from-c", files)
	where := func(n string) string {
		var s []byte
		a.until("it starts "+n, 15*time.Second, func() bool { s, _ = os.ReadFile(filepath.Join(q, n)); return len(s) > 0 })
		return strings.TrimSpace(string(s))
	}
	goOn := func(ns ...string) {
		for _, n := range ns {
			a.write(filepath.Join(q, "go-"+n), "")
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
		t.Errorf("the three that fit go to %s", s)
	}
	goOn("j0", "j1", "j2")
	w.Wait()
	var rs []*output
	for i := range 3 {
		rs = append(rs, launches(a, fmt.Sprintf("p%d", i+1), fmt.Sprintf("k%d", i), "--cores", "3"))
		where(fmt.Sprintf("k%d", i))
	}
	if s := where("k0") + where("k1") + where("k2"); s != "bca" {
		t.Errorf("one by one they go to %s", s)
	}
	goOn("k0", "k1", "k2")
	w.Wait()
	for _, r := range rs {
		r.es(t, "k", 0, "1 passed")
	}
	// The order changed from another machine holds right away.
	z.order("c", "b", "a")
	a.until("the order arrives", 5*time.Second, func() bool { return a.ve() == "c b a" })
	launches(a, "p1", "l")
	if s := where("l"); s != "c" {
		t.Errorf("with the new order it goes to %s", s)
	}
	// Queued because of the same folder, whose copy is for one at a time: it runs with whatever is on disk when it starts.
	r := launches(a, "p1", "m", "--host", "c")
	a.until("queued", 5*time.Second, func() bool { return len(a.state().Queue) == 1 })
	contains(t, a.state().Queue[0].Reason, "on c: its copy there is for one job at a time")
	a.write(filepath.Join(a.dir, "p1", "datum"), "afterwards\n")
	goOn("l", "m")
	w.Wait()
	r.es(t, "edit while queued", 0, "runs on c", "afterwards", "!antes")
	// Two machines ask at once for b's last cores.
	a.order("b", "c", "a")
	z.until("the order arrives", 5*time.Second, func() bool { return z.ve() == "b c a" })
	launches(a, "p4", "n1", "--cores", "3")
	launches(z, "from-c", "n2", "--cores", "3")
	if s := where("n1") + where("n2"); s != "bc" && s != "cb" {
		t.Errorf("at the same time they go to %s", s)
	}
	goOn("n1", "n2")
	w.Wait()
	// With the others off, here and without waiting.
	b.shutDown()
	z.shutDown()
	a.until("they go down", 20*time.Second, func() bool { return a.relaunched("b").State == "down" && a.relaunched("c").State == "down" })
	goOn("or")
	s := a.launches("p2", "pytest", "or")
	s.es(t, "the others off", 0, "runs on a")
	if s.d > 3*time.Second {
		t.Errorf("it takes %s", s.d)
	}
}

// CA-10 and CA-40: something is missing there.
func TestRemoteMissing(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b", "c")
	// A missing program is found out when running: it moves on to the next one and is marked.
	for _, n := range []string{"a", "c"} {
		c.eq[n].program("review", `echo "reviews on $MACHINE"`)
	}
	a.project("lint", map[string]string{".trun.toml": "[profile.script]\noutputs = []\n"})
	a.launches("lint", "review").es(t, "without the program", 0, "reviews on c", "REMOTE_PATH_MISSING")
	contains(t, a.trun("status").out, "it does not have review")
	// The only one with flutter cannot install: output and code of that installation.
	c.eq["b"].program("flutter", `[ "$1" = pub ] && { echo "pub cannot find x" >&2; exit 69; }; echo no`)
	c.eq["b"].trun("config", "set", "cleanup.log_ttl_days", "15") // it also rereads the environment
	a.until("a knows that b has flutter", 10*time.Second, func() bool { return strings.Contains(a.trun("status", "--json").out, `"flutter`) })
	a.project("app", map[string]string{"pubspec.yaml": "name: app\n", "pubspec.lock": "x\n"})
	for _, what := range []string{"the first one", "the second one"} { // it waits for b to try it, and ends as that did (0007, CA-16)
		r := a.launches("app", "flutter", "test")
		r.es(t, what, 69, "pub cannot find x", "DEPS_INSTALL_FAILED")
		if r.d > 15*time.Second {
			t.Errorf("%s takes %s", what, r.d)
		}
	}
}

// R-16: on a terminal, what is there is a terminal: size, keys and Ctrl-C. And a pipe that
// looked empty and then brings data (R-8).
func TestRemoteTerminal(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	q := t.TempDir()
	a.project("tty", map[string]string{"pytest.sh": `echo "runs on $MACHINE"; [ -t 0 ] && [ -t 1 ] && echo "terminal of $(stty size)"
printf 'tell me: '; read x; echo "read <$x>"; ` + passes})
	en := func(dir string, args ...string) *terminal {
		old := a.bench.dir
		a.bench.dir = filepath.Join(old, dir)
		defer func() { a.bench.dir = old }()
		return a.terminal(args...)
	}
	code, s := en("tty", "pytest").waits("tell me: ", "hello\r").end()
	if code != 0 {
		t.Errorf("it exits %d", code)
	}
	contains(t, s, "runs on b", "terminal of 40 160", "read <hello>", "b over local Wi-Fi")
	a.project("corta", map[string]string{"pytest.sh": slow(q, "")})
	x := en("corta", "--host", "b", "pytest").waits("started", "")
	ps := notedOnes(a.bench, filepath.Join(q, "b"))
	x.p.Write([]byte{3})
	if code, s = x.end(); code < 129 {
		t.Errorf("Ctrl-C exits %d\n%s", code, s)
	}
	dead(a.bench, 12*time.Second, ps)

	a.project("pipe", map[string]string{"pytest.sh": `echo "runs on $MACHINE"; cat; ` + passes})
	k := a.en("pipe", "pytest")
	w, _ := k.StdinPipe()
	go func() { time.Sleep(1500 * time.Millisecond); fmt.Fprint(w, "late\n"); w.Close() }()
	runCmd(k).es(t, "late data", 0, "runs on a", "late", "!runs on b")
	k = a.en("pipe", "pytest")
	k.Stdin = strings.NewReader("pronto\n")
	runCmd(k).es(t, "data", 0, "runs on a", "pronto", "!over local Wi-Fi")
	_ = c
}
