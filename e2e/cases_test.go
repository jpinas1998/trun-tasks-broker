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
	other.trun("config", "set", "cleanup.log_ttl_days", "15")
	e.until("it knows there is "+what, 15*time.Second, func() bool { return strings.Contains(e.trun("status", "--json").out, `"`+what) })
}

// CA-9 and D-23: it is only taken as good if it is known to fail for the same reason.
func TestRemoteTakenAsGood(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b")
	// b cannot even load the tests; here there is a really red one. Afterwards it is fixed.
	d := a.project("api", map[string]string{"pytest.sh": `echo "runs on $MACHINE"
[ $MACHINE = b ] && { echo "ImportError while loading conftest: no module psycopg"; exit 4; }
[ -f fixed ] || { echo "FAILED t.py::t_x - no"; echo "1 failed, 3 passed in 0.01s"; exit 1; }
` + passes})
	a.agent("api", "pytest").es(t, "there they do not load", 1, "1 failed", "!psycopg", "stops taking this command", "!as good")
	a.write(filepath.Join(d, "fixed"), "")
	a.agent("api", "pytest").es(t, "fixed", 0, "runs on a", "!it is repeated")
	a.agent("api", "pytest", "-q").es(t, "another command is tried there", 0, "runs on a", "!psycopg", "it is repeated here")

	// Both fail without saying how many tests, and for different things: nothing is recorded.
	a.project("odd", map[string]string{"pytest.sh": `[ $MACHINE = b ] && { echo "no database"; exit 3; }; echo "syntax error"; exit 3` + "\n"})
	a.agent("odd", "pytest").es(t, "for something else", 3, "syntax error", "it is not known whether it is for the same reason")
	a.agent("odd", "pytest").es(t, "once more", 3, "syntax error", "it is repeated here")
	a.project("same", map[string]string{"pytest.sh": "echo \"syntax error 0x$$\"; exit 3\n"})
	a.agent("same", "pytest").es(t, "for the same reason", 3, "as good")
	a.agent("same", "pytest").es(t, "nothing loads there: it is repeated every time", 3, "it is repeated here", "as good") // 0007, R-17
	a.project("red", map[string]string{"pytest.sh": "echo \"FAILED t.py::t_x - 0x$$\"; echo '1 failed in 0.01s'; exit 1\n"})
	a.agent("red", "pytest").es(t, "a red one", 1, "as good")
	a.agent("red", "pytest").es(t, "it is no longer repeated", 1, "!it is repeated", "over local Wi-Fi")

	// The suite passing says nothing about the tests it leaves out.
	a.project("outside", map[string]string{"pytest.sh": `echo "runs on $MACHINE"
[ $# = 0 ] || [ $MACHINE = a ] || { echo "FAILED t.py::t_db - no database"; echo "1 failed in 0.01s"; exit 1; }
` + passes})
	a.agent("outside", "pytest").es(t, "the suite", 0, "runs on b")
	a.agent("outside", "pytest", "-m", "integration").es(t, "the integration ones", 0, "runs on a", "!runs on b", "stops taking this command")
}

// R-18 and CA-37: nothing of the person's is deleted or overwritten, and if it is repeated here
// nothing is touched.
func TestRemoteDoesNotOverwrite(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b")
	d := a.project("api", map[string]string{".trun.toml": "[profile.test]\noutputs = [\"reports\", \"*.csv\"]\n", "pytest.sh": `echo "runs on $MACHINE"
mkdir -p reports; echo $MACHINE > reports/r.html; echo $MACHINE > output.csv; sleep 1.5; [ $MACHINE = a ] || [ -f pass ] || { echo "FAILED t.py::t_x - no"; echo "1 failed in 0.01s"; exit 1; }
` + passes})
	a.write(filepath.Join(d, "reports", "notes.md"), "version 1")
	a.write(filepath.Join(d, "data.csv"), "my own")
	a.agent("api", "pytest").es(t, "it is repeated", 0, "runs on a", "stops taking")
	if reads(d+"/reports/notes.md") != "version 1" || reads(d+"/data.csv") != "my own" || reads(d+"/reports/r.html") != "a\n" || reads(d+"/output.csv") != "a\n" {
		t.Error("when repeated here, what is from here")
	}
	a.write(filepath.Join(d, "pass"), "")
	go func() {
		time.Sleep(1200 * time.Millisecond)
		a.write(filepath.Join(d, "reports", "notes.md"), "version 2")
		a.write(filepath.Join(d, "reports", "new.md"), "new")
	}()
	a.launches("api", "--host", "b", "pytest").es(t, "green", 0, "runs on b")
	if reads(d+"/reports/notes.md") != "version 2" || reads(d+"/reports/new.md") != "new" || reads(d+"/data.csv") != "my own" || reads(d+"/reports/r.html") != "b\n" || reads(d+"/output.csv") != "b\n" {
		t.Errorf("%q %q %q %q", reads(d+"/reports/notes.md"), reads(d+"/reports/new.md"), reads(d+"/data.csv"), reads(d+"/reports/r.html"))
	}
	if m, _ := filepath.Glob(filepath.Join(d, ".trun-*")); len(m) > 0 {
		t.Errorf("%q is left", m)
	}

	// A report that git does not ignore is not "the code changed" (CA-26).
	a.project("rep", map[string]string{"pytest.sh": `for x; do case $x in --junitxml=*) echo "$MACHINE" > "${x#*=}";; esac; done
[ $MACHINE = a ] || { echo "FAILED t.py::t_db - no database"; echo "1 failed in 0.01s"; exit 1; }
` + passes})
	a.agent("rep", "pytest", "--junitxml=r.xml").es(t, "report", 0, "!The code changed", "stops taking this command")

	// A report inside a declared output comes back once.
	d = a.project("cob", map[string]string{".gitignore": "coverage\n", ".trun.toml": "[profile.test]\noutputs = [\"coverage\"]\n",
		"pytest.sh": "mkdir -p coverage; echo $PWD > coverage/coverage.xml; echo y > coverage/other\n" + passes})
	a.launches("cob", "--host", "b", "pytest", "--cov-report=xml:coverage/coverage.xml").es(t, "they overlap", 0, "!SYNC_FAILED")
	real, _ := filepath.EvalSymlinks(d)
	if reads(d+"/coverage/coverage.xml") != real+"\n" || reads(d+"/coverage/other") != "y\n" {
		t.Errorf("%q", reads(d+"/coverage/coverage.xml"))
	}
}

// R-25: a script is not run twice, however it ends.
func TestRemoteOnce(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b", "c")
	q := t.TempDir()
	a.project("sends", map[string]string{".trun.toml": "[profile.script]\noutputs = []\n", "x.sh": "echo \"mail from $MACHINE\" >> " + q + "/done\nthis_does_not_exist\n"})
	a.agent("sends", "sh", "x.sh").es(t, "it ends with 127", 127, "this_does_not_exist", "!REMOTE_PATH_MISSING")
	if h := reads(q + "/done"); h != "mail from b\n" {
		t.Errorf("times: %q", h)
	}
	if s := a.trun("status").out; strings.Contains(s, "takes no") {
		t.Errorf("nobody is marked: %s", s)
	}
}

// R-20 and R-21: when a mark stops holding, and that it does not count where it is launched.
func TestRemoteMarks(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b", "c")
	b := c.eq["b"]
	// A program that machines do not announce.
	for _, n := range []string{"a", "c"} {
		c.eq[n].program("review", `echo "reviews on $MACHINE"`)
	}
	a.project("lint", map[string]string{".trun.toml": "[profile.script]\noutputs = []\n", "pytest.sh": "echo passes on $MACHINE; echo '1 passed in 0.01s'\n"})
	a.launches("lint", "review").es(t, "missing on b", 0, "reviews on c", "it does not have review")
	a.launches("lint", "review").es(t, "marked", 0, "reviews on c")
	a.launches("lint", "pytest").es(t, "one that does not use it", 0, "passes on b")
	b.program("review", `echo "reviews on $MACHINE"`)
	a.launches("lint", "--host", "b", "review").es(t, "it is there now", 0, "reviews on b")
	a.until("b is no longer marked", 5*time.Second, func() bool { return !strings.Contains(a.trun("status").out, "takes no") })
	a.launches("lint", "review").es(t, "back to b", 0, "reviews on b")

	// b launches something that fails on a and passes on b: a is marked for the others, not for
	// itself.
	fs := map[string]string{".trun.toml": "[project]\nname = \"api\"\n", ".gitignore": "base\n", "pytest.sh": `echo "runs on $MACHINE"
[ -f base ] || { echo "FAILED t.py::t_db - no database"; echo "1 failed in 0.01s"; exit 1; }
` + passes}
	a.write(filepath.Join(a.project("api", fs), "base"), "")
	b.write(filepath.Join(b.project("api", fs), "base"), "")
	a.order("a", "b", "c")
	b.until("order", 5*time.Second, func() bool { return b.ve() == "a b c" })
	b.agent("api", "pytest").es(t, "b launches", 0, "runs on b", "stops taking")
	a.agent("api", "pytest").es(t, "a launches its own", 0, "runs on a", "!it is repeated")
}

// R-7: what is missing here may be on another, even if the machines do not announce it.
func TestRemoteMissingHere(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	b := c.eq["b"]
	b.program("only-b", `echo "on $MACHINE"; exit $1`)
	a.project("p", map[string]string{".trun.toml": "[profile.script]\noutputs = []\nrepeat = true\n"})
	a.launches("p", "only-b", "0").es(t, "it is on b", 0, "on b")
	a.launches("p", "only-b", "5").es(t, "it fails and cannot be checked here", 5, "on b", "!it is repeated here")
	a.launches("p", "not-there").es(t, "on none", 127, "it does not have not-there")
	b.trun("drain", "b")
	a.until("b takes no jobs", 5*time.Second, func() bool { return !a.relaunched("b").Use })
	t0 := time.Now()
	a.launches("p", "not-there").es(t, "misspelt and nobody else", 127, "COMMAND_NOT_FOUND")
	if time.Since(t0) > 5*time.Second {
		t.Error("there is no need to wait for anyone because of a misspelt command")
	}
}

// R-7 and CA-22: what this machine cannot do leaves even if trun does not know what it leaves
// behind.
func TestRemoteRequires(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	b := c.eq["b"]
	b.program("deno", "mkdir -p dist; echo v > dist/v.mp4; echo made on $MACHINE")
	a.learns(b, "deno")
	a.project("p", map[string]string{".gitignore": "dist\n", ".trun.toml": "[task.video]\nrun = \"sh x.sh\"\nrequires = [\"deno\"]\n[task.two]\nrun = \"sh x.sh > r.txt\"\nrequires = [\"deno\"]\n", "x.sh": "deno\n"})
	a.launches("p", "video").es(t, "without declared outputs", 0, "made on b", "FILES_LEFT", "dist")
	a.launches("p", "--host", "b", "sh", "x.sh").es(t, "with --host what is ignored counts too", 0, "made on b", "FILES_LEFT", "dist")
	a.trun("config", "set", "admission.machine_wait_s", "2")
	a.trun("drain", "b")
	a.until("b takes no jobs", 5*time.Second, func() bool { return !a.relaunched("b").Use })
	a.launches("p", "video").es(t, "nobody else can", 75, "PEER_UNREACHABLE", "waits for b (\"Use\" is switched off)")
	t0 := time.Now()
	a.launches("p", "--max-wait", "5", "video").es(t, "--max-wait takes precedence", 75, "QUEUE_TIMEOUT")
	if d := time.Since(t0); d < 4500*time.Millisecond {
		t.Errorf("it waited %s", d)
	}
}

// CA-6 and R-8: the project opened through a link, and paths that leave it in a roundabout way.
func TestRemotePaths(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b")
	d := a.project("real", map[string]string{"tests/t.py": "x\n", "pytest.sh": `d=$(cd "$(dirname "$1")" && pwd -P); case $d in "$(pwd -P)"*) echo "in the copy on $MACHINE";; *) echo "outside the copy";; esac
for x; do case $x in --junitxml=*) echo $MACHINE > "${x#*=}";; esac; done
` + passes})
	l := filepath.Join(a.dir, "enlace")
	if err := os.Symlink(d, l); err != nil {
		t.Fatal(err)
	}
	a.launches("enlace", "pytest", filepath.Join(l, "tests/t.py"), "--junitxml="+l+"/r.xml").es(t, "through the link", 0, "in the copy on b", "!FILES_LEFT")
	if reads(d+"/r.xml") != "b\n" {
		t.Errorf("the report: %q", reads(d+"/r.xml"))
	}
	for _, f := range []string{"./../outside.py", "tests/../../outside.py", "--rootdir=./../x"} {
		a.launches("real", "--dry-run", "pytest", f).es(t, f, 0, "outside the project")
	}
	h := filepath.Join(a.ts, "home") // the home folder, also if it is a repository
	a.write(filepath.Join(h, "scripts", "pytest.sh"), "echo \"runs on $MACHINE\"\n"+passes)
	a.git(h, "init", "-q", "-b", "main")
	x := a.cmd("pytest")
	x.Dir = filepath.Join(h, "scripts")
	x.Env = append(x.Env, "HOME="+h)
	r := runCmd(x)
	r.es(t, "home folder", 0, "!runs on b")
}

// RF-56: `trun unlock` does not release what is being asked for at that moment.
func TestRemoteUnblock(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	a.project("api", map[string]string{"pytest.sh": passes})
	c.eq["b"].wifi.freeze(true)
	x := a.en("api", "pytest")
	doneCh := make(chan output, 1)
	go func() { doneCh <- runCmd(x) }()
	a.until("it is in the queue", 5*time.Second, func() bool { return len(a.state().Queue) == 1 })
	a.trun("unlock", "b")
	time.Sleep(time.Second)
	c.eq["b"].wifi.freeze(false)
	select {
	case r := <-doneCh:
		r.es(t, "it ends", 0, "1 passed")
	case <-time.After(30 * time.Second):
		_ = x.Process.Kill()
		t.Errorf("it hung:\n%s", a.log())
	}
}

// RNF-14: a secret of the other machine is not stored on this one either.
func TestRemoteSecrets(t *testing.T) {
	t.Parallel()
	const value = "not-a-real-one-123"
	c, a := sharing(t, "a", "b")
	b := c.eq["b"]
	for _, f := range []string{".profile", ".zshrc"} {
		p := filepath.Join(b.ts, "home", f)
		b.write(p, reads(p)+"export GITLAB_TOKEN="+value+"\n")
	}
	b.program("deno", "true") // to know when it has reread its environment
	a.learns(b, "deno")
	a.project("api", map[string]string{"pytest.sh": "echo \"Authorization: Bearer $GITLAB_TOKEN\"\n" + passes})
	a.launches("api", "--host", "b", "pytest").es(t, "imprime", 0, "Bearer "+value) // the output is not touched
	o, _ := exec.Command("grep", "-rls", value, a.home, b.home).Output()
	if len(o) > 0 {
		t.Errorf("stored in %s", o)
	}
	if l, _ := exec.Command("grep", "-rh", "Authorization", filepath.Join(a.home, "logs")).Output(); !strings.Contains(string(l), "Bearer ***") {
		t.Errorf("%q", l)
	}
}

// CA-14: a command that ignores Ctrl-C does not last more than 12 s either.
func TestRemoteDeaf(t *testing.T) {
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
		t.Error("cancelled is not a success")
	}
}

// CA-13, CA-26, CA-36 and R-9: what builds leave.
func TestRemoteBuilds(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	for _, e := range c.eq {
		e.program("vite", `exec sh ./vite.sh "$@"`)
	}
	d := a.project("vite", map[string]string{".gitignore": "build\n", "vite.sh": "mkdir -p build/client; echo $MACHINE > build/client/x\n"})
	a.launches("vite", "vite", "build", "--outDir", "build/client").es(t, "output inside an ignored folder", 0, "!it is repeated", "over local Wi-Fi")
	if reads(d+"/build/client/x") != "b\n" {
		t.Errorf("%q", reads(d+"/build/client/x"))
	}
	d = a.project("tsc", map[string]string{"tsc.sh": "echo runs on $MACHINE; echo {} > tsconfig.tsbuildinfo\n"})
	a.launches("tsc", "tsc", "--noEmit").es(t, "incremental", 0, "runs on b", "!it is repeated", "!FILES_LEFT")
	if _, err := os.Stat(d + "/tsconfig.tsbuildinfo"); err == nil {
		t.Error("its cache is from there")
	}
	a.project("elf", map[string]string{".gitignore": ".next\n", "next.sh": "mkdir -p .next; printf '\\177ELFxxxx' > .next/sharp.node\n"})
	if r := a.launches("elf", "next", "build"); strings.Contains(r.err, "FOREIGN_BINARIES") != (exec.Command("test", "-e", "/proc").Run() != nil) {
		t.Errorf("programs of another system: %s", r.err)
	}
	a.project("go", map[string]string{".next/who": "x\n", "next.sh": "echo $MACHINE > .next/who; echo runs on $MACHINE\n"})
	a.launches("go", "next", "build").es(t, "git tracks the output", 0, "runs on a", "It did not leave this machine: git tracks what it leaves (.next)")

	// The line proposed can be pasted and works: with more than one output, and from a
	// subfolder.
	paste := func(r output, where string) string {
		_, l, _ := strings.Cut(r.err, "`"+where+" = ")
		l, _, _ = strings.Cut(l, "`")
		return where + " = " + l + "\n"
	}
	d = a.project("more", map[string]string{".gitignore": ".next\noutside\n", "next.sh": "mkdir -p .next outside; echo $MACHINE > .next/x; echo $MACHINE > outside/x\n"})
	r := a.launches("more", "next", "build")
	r.es(t, "it leaves more", 0, "it is repeated here")
	a.write(filepath.Join(d, ".trun.toml"), "[profile.build]\n"+paste(r, "outputs"))
	a.launches("more", "next", "build").es(t, "declared", 0, "!CONFIG_INVALID", "over local Wi-Fi")
	if reads(d+"/outside/x") != "b\n" {
		t.Errorf("%q", reads(d+"/outside/x"))
	}
	d = a.project("mono", map[string]string{".gitignore": ".next\n.env.local\n", "apps/web/next.sh": "mkdir -p .next; echo ve $(cat .env.local)\n", "apps/web/.trun.toml": "\n"})
	a.write(filepath.Join(d, "apps/web/.env.local"), "X=1")
	r = a.launches("mono/apps/web", "next", "build")
	r.es(t, "with .env", 0, "`include = [\".env.local\"]`")
	a.write(filepath.Join(d, "apps/web/.trun.toml"), "[copy]\n"+paste(r, "include"))
	a.launches("mono/apps/web", "next", "build").es(t, "declared", 0, "ve X=1", "over local Wi-Fi")
}

// CA-16: each case that stays here, with --dry-run.
func TestRemoteStay(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	for _, e := range c.eq {
		for _, p := range []string{"npm", "vitest", "jest"} {
			e.program(p, "echo "+p)
		}
	}
	a.project("p", map[string]string{"package.json": `{"scripts":{"test":"vitest run","test:look":"jest --watch","test:w":"vitest watch","test:u":"vitest run --update"}}`})
	for cmd, word := range map[string]string{"npm run test:look": "watch", "npm run test:w": "watch", "npm test -- --watch": "watch", "npm run test:u": "rewrites", "jest -u": "rewrites", "jest -o": "git history",
		"pytest /usr/share/x": "outside the project", "vitest run --changed": "git history"} {
		a.launches("p", append([]string{"--dry-run"}, strings.Fields(cmd)...)...).es(t, cmd, 0, word)
	}
	s := a.project("sub", map[string]string{"x": "x"})
	m := a.project("with", map[string]string{"pytest.sh": passes})
	a.git(m, "-c", "protocol.file.allow=always", "-c", "user.name=x", "-c", "user.email=x@x", "submodule", "add", "-q", s, "lib")
	a.launches("with", "--dry-run", "pytest").es(t, "submodule", 0, "another repository inside (lib)")
	g := filepath.Join(a.dir, "fat") // more than 500 MB without git
	_ = os.MkdirAll(g, 0o755)
	f, err := os.Create(filepath.Join(g, "f"))
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Truncate(501 << 20)
	f.Close()
	a.launches("fat", "--dry-run", "pytest").es(t, "fat", 0, "is over 500 MB")
	a.project("env", map[string]string{".gitignore": "config/\n.next\n", "next.sh": "mkdir -p .next\n"})
	a.write(filepath.Join(a.dir, "env", "config", ".env"), "X=1")
	a.launches("env", "--dry-run", "next", "build").es(t, ".env in an ignored folder", 0, "config/.env")
	v := filepath.Join(a.dir, "loose") // without git, vendor may be code
	a.write(filepath.Join(v, "vendor", "lib.py"), "x")
	a.write(filepath.Join(v, "pytest.sh"), "echo runs on $MACHINE; [ -f vendor/lib.py ] || exit 1\n"+passes)
	a.launches("loose", "pytest").es(t, "no git", 0, "runs on b")
	a.trun("drain", "a")
	a.launches("p", "jest", "-u").es(t, "\"Use\" switched off and it cannot leave", 0, "this machine takes no jobs, but this one cannot leave it")
	a.project("pro", map[string]string{".trun.toml": "[profile.test]\nlocal_fallback = \"forbid\"\n"})
	a.launches("pro", "pytest", "--snapshot-update").es(t, "forbidden and it cannot leave", 75, "FALLBACK_FORBIDDEN")
}

// CA-28 and CA-34: `warn` and `forbid`, and checking here with "Use" switched off.
func TestRemoteFallback(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	a.trun("config", "set", "admission.machine_wait_s", "2")
	a.project("pro", map[string]string{".trun.toml": "[profile.test]\nlocal_fallback = \"forbid\"\n", "pytest.sh": "echo runs on $MACHINE\n" + passes})
	a.project("avi", map[string]string{".trun.toml": "[profile.test]\nlocal_fallback = \"warn\"\n", "pytest.sh": "echo runs on $MACHINE\n" + passes})
	a.project("red", map[string]string{"pytest.sh": `[ $MACHINE = a ] || { echo "1 failed in 0.01s"; exit 1; }; echo runs on $MACHINE` + "\n" + passes})
	a.trun("drain", "a")
	a.agent("red", "pytest").es(t, "it is checked here even if it takes no jobs", 0, "runs on a", "stops taking")
	a.trun("undrain", "a")
	a.launches("avi", "pytest").es(t, "notify, on b", 0, "runs on b", "!Not equivalent")
	a.order("a", "b")
	a.launches("avi", "pytest").es(t, "notify, here by order", 0, "runs on a", "!Not equivalent")
	a.launches("pro", "pytest").es(t, "forbid, even if it is the first one", 0, "runs on b")
	c.eq["b"].shutDown()
	a.until("it goes down", 20*time.Second, func() bool { return a.relaunched("b").State == "down" })
	a.launches("pro", "pytest").es(t, "forbid with nobody", 75, "FALLBACK_FORBIDDEN")
	a.order("b", "a")
	a.launches("avi", "pytest").es(t, "notify, nobody else", 0, "runs on a", "Not equivalent")
}

// CA-29 and CA-30: the copy fails on a machine; one without disk; and the copy of a deleted
// folder.
func TestRemoteCopies(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b", "c")
	b := c.eq["b"]
	d := a.project("p", map[string]string{"pytest.sh": "echo runs on $MACHINE\n" + passes})
	a.launches("p", "pytest").es(t, "it goes to b", 0, "runs on b")
	present := func() int { g, _ := filepath.Glob(filepath.Join(b.home, "work", "*", "p@*")); return len(g) }
	if present() != 1 {
		t.Fatal("no copy on b")
	}
	if err := os.RemoveAll(d); err != nil {
		t.Fatal(err)
	}
	if code, s := a.terminal("prune").end(); code != 0 {
		t.Errorf("%d %s", code, s)
	}
	a.until("its copy is deleted", 10*time.Second, func() bool { return present() == 0 })

	ms, _ := filepath.Glob(filepath.Join(b.home, "mirrors", "*"))
	if len(ms) != 1 {
		t.Fatal(ms)
	}
	m := ms[0]
	_ = os.Chmod(m, 0o500)
	t.Cleanup(func() { _ = os.Chmod(m, 0o700) })
	a.project("q", map[string]string{"pytest.sh": "echo runs on $MACHINE\n" + passes})
	if os.Getuid() != 0 {
		a.launches("q", "pytest").es(t, "the copy fails on b", 0, "runs on c", "SYNC_FAILED", "b: the copy failed")
	}
	_ = os.Chmod(m, 0o700)
	b.trun("config", "set", "cleanup.min_free_gb", "1000000")
	a.until("b takes no jobs", 10*time.Second, func() bool { return strings.Contains(a.trun("status").out, "low on disk") })
	a.launches("q", "pytest").es(t, "low on disk", 0, "runs on c")
}

// CA-8: two clones of the same project launched from two machines. They wait for each other
// because of what they use, and not for being of the same project (0006, R-5).
func TestRemoteClones(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b", "c")
	z := c.eq["c"]
	q := t.TempDir()
	const uses = "[uses]\npytest = [\"db\"]\n"
	g := "cat who; echo enters >> " + q + "/l; sleep 1; echo leaves >> " + q + "/l\n" + passes
	a.git(a.project("one", map[string]string{"pytest.sh": g, "who": "I am from a\n", ".trun.toml": uses}), "remote", "add", "origin", "https://github.com/Acme/API.git")
	z.git(z.project("two", map[string]string{"pytest.sh": g, "who": "I am from c\n", ".trun.toml": uses}), "remote", "add", "origin", "git@github.com:acme/api")
	var w sync.WaitGroup
	w.Go(func() { a.launches("one", "--host", "b", "--cores", "1", "pytest").es(t, "a", 0, "I am from a") })
	w.Go(func() { z.launches("two", "--host", "b", "--cores", "1", "pytest").es(t, "c", 0, "I am from c") })
	w.Wait()
	if l := reads(q + "/l"); l != "enters\nleaves\nenters\nleaves\n" {
		t.Errorf("at the same time: %q", l)
	}
	if ws, _ := filepath.Glob(filepath.Join(c.eq["b"].home, "work", "*", "*")); len(ws) != 2 {
		t.Errorf("%q", ws)
	}
}

// CA-1 with the default pause: three at once that fit on the first one all go to it.
func TestRemotePause(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b", "c")
	for _, e := range c.eq {
		e.trun("config", "set", "admission.admit_spacing_s", "1.5")
	}
	var w sync.WaitGroup
	for i := range 3 {
		n := fmt.Sprint("p", i)
		a.project(n, map[string]string{"pytest.sh": "echo runs on $MACHINE; sleep 4\n" + passes})
		w.Go(func() { a.launches(n, "--cores", "1", "pytest").es(t, n, 0, "runs on b") })
	}
	w.Wait()
}

// R-31: if it is cut off while being checked here, what came out there is shown; and a huge
// output is let go, and it is said.
func TestRemoteRepeat(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b")
	q := t.TempDir()
	a.project("p", map[string]string{"pytest.sh": `echo "runs on $MACHINE"; [ $MACHINE = a ] && { echo > ` + q + `/here; sleep 30; }; echo "1 failed in 0.01s"; exit 1` + "\n"})
	x := a.en("p", "pytest")
	x.Env = append(x.Env, "CLAUDECODE=1")
	go func() {
		for range 200 {
			if _, err := os.Stat(q + "/here"); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		time.Sleep(300 * time.Millisecond)
		_ = x.Process.Signal(syscall.SIGINT)
	}()
	r := runCmd(x)
	r.es(t, "cut off when repeating", 130, "runs on b", "was never checked here")
	a.project("g", map[string]string{"pytest.sh": `[ $MACHINE = a ] || { head -c 36000000 /dev/zero | tr '\0' x; echo; echo "1 failed in 0.01s"; exit 1; }
` + passes})
	r = a.agent("g", "pytest")
	if r.code != 0 || len(r.out) < 36000000 || !strings.Contains(r.err, "the output goes over 32 MB") {
		t.Errorf("it exits %d with %d bytes: %s", r.code, len(r.out), r.err)
	}
}

// R-4 and R-11: reading the project is part of the copy, not of what the test takes.
func TestRemoteUsual(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	c.eq["b"].trun("config", "set", "os.mac_policy", "none") // in the background, with the rest of the tests at once, it takes seconds
	d := a.project("p", map[string]string{"pytest.sh": "echo runs on $MACHINE\n" + passes})
	for i := range 60 {
		_ = os.MkdirAll(filepath.Join(d, fmt.Sprint("d", i)), 0o755)
		for j := range 150 {
			_ = os.WriteFile(filepath.Join(d, fmt.Sprint("d", i), fmt.Sprint(j, ".txt")), []byte(fmt.Sprint(i, j, strings.Repeat("x", 500))), 0o644)
		}
	}
	a.launches("p", "pytest").es(t, "first", 0, "runs on b")
	x := a.state().Recent[0]
	copied := time.Duration(x.SyncMS) * time.Millisecond
	own := x.End.Sub(x.Start) - copied
	if copied < 100*time.Millisecond {
		t.Fatalf("it says nothing: the copy took %s", copied)
	}
	// It would only be over the limit if the copy counted, however busy the machine is.
	a.trun("config", "set", "admission.local_preference_s", fmt.Sprintf("%.3f", (own+copied/2).Seconds()))
	a.launches("p", "pytest").es(t, "it usually takes less than that", 0, "runs on a")
}

// R-8 and R-18: a known build does not leave if its folder is a repository: it would be lost.
func TestRemoteOutputWithRepo(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	for _, e := range c.eq {
		e.program("vite", `exec sh ./vite.sh "$@"`)
	}
	d := a.project("web", map[string]string{".gitignore": "dist\n", "vite.sh": "mkdir -p dist; echo $MACHINE > dist/index.html\n"})
	pub := filepath.Join(d, "dist")
	a.write(filepath.Join(pub, "CNAME"), "my.domain\n")
	a.git(pub, "init", "-q", "-b", "gh-pages")
	a.git(pub, "add", "-A")
	a.git(pub, "-c", "user.name=x", "-c", "user.email=x@x", "commit", "-qm", "published")
	a.launches("web", "--dry-run", "vite", "build").es(t, "why it stays", 0, "repository")
	a.launches("web", "vite", "build").es(t, "build", 0)
	if s := a.git(pub, "log", "--oneline"); !strings.Contains(s, "published") || reads(pub+"/index.html") != "a\n" {
		t.Errorf("%q %q", s, reads(pub+"/index.html"))
	}
}

// R-9: what only deletes stays, or it would delete nothing here.
func TestRemoteOnlyDeletes(t *testing.T) {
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
			t.Errorf("%v deleted nothing here", cmd)
		}
	}
}

// D-20: a pipe that closes without data before the job leaves is not a cut.
func TestRemoteClosingPipe(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b")
	a.project("p", map[string]string{"pytest.sh": "echo runs on $MACHINE\n" + passes})
	for _, s := range []string{"0.06", "0.08", "0.1", "0.15"} {
		x := a.en("p")
		y := exec.Command("sh", "-c", "sleep "+s+" | "+a.bin+" --host b pytest")
		y.Dir, y.Env = x.Dir, x.Env
		runCmd(y).es(t, "it closes after "+s, 0, "runs on b", "!LINK_LOST")
	}
}

// R-21: when the installation that failed goes well, the machine takes that project again.
func TestRemoteInstallMarkIsRemoved(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b")
	q := filepath.Join(t.TempDir(), "red")
	a.project("p", map[string]string{"x.lock": "1", ".trun.toml": "[dependencies]\ninstall = \"sh ./i.sh\"\nlockfiles = [\"x.lock\"]\n",
		"i.sh": "[ $MACHINE = a ] || [ -f " + q + " ] || { echo no network; exit 1; }\n", "pytest.sh": "echo runs on $MACHINE\n" + passes})
	a.tries("b", "p", "broken", a.en("p", "pytest")).es(t, "not tried yet", 0, "runs on a")
	a.launches("p", "pytest").es(t, "broken", 0, "runs on a", "b: no network")
	a.write(q, "")
	a.launches("p", "--host", "b", "pytest").es(t, "there is network now", 0, "runs on b")
	a.recipeIs("b", "p", "ready")
	a.launches("p", "pytest").es(t, "it takes jobs again", 0, "runs on b")
}

// R-14: Django's tests go to another machine, and there the environment has the name it has in
// the command. Here it is a link to another folder, as in a worktree.
func TestRemoteDjango(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	const python = "#!/bin/sh\n" + held + `[ "$1" = -m ] || exec sh ./manage.sh "$@"
`
	for _, e := range c.eq {
		e.write(filepath.Join(e.ts, "python"), python)
		e.program("python3", `[ "$1 $2" = "-m venv" ] || exit 9
echo "crea $3" >> "`+e.ts+`/created"; mkdir -p "$3/bin"; cp "`+e.ts+`/python" "$3/bin/python"; chmod +x "$3/bin/python"`)
	}
	d := a.project("dj", map[string]string{".gitignore": "venv\n/backend/venv\n", "backend/requirements.txt": "", "backend/manage.py": "",
		"backend/manage.sh": `echo "runs on $MACHINE with $DJANGO_TEST_PROCESSES: $*, $SECRET_KEY"
[ "$3" != broken ] || { printf '=====\nFAIL: test_a (app.tests.Case.test_a)\n-----\n\n-----\nRan 1 test in 0.%ss\n\nFAILED (failures=1)\n' $$ >&2; exit 1; }
printf 'Ran 3 tests in 0.1s\n\nOK\n' >&2` + "\n"})
	a.write(filepath.Join(a.ts, "other/venv/bin/python"), python)
	if err := os.Symlink(filepath.Join(a.ts, "other/venv"), filepath.Join(d, "backend/venv")); err != nil {
		t.Fatal(err)
	}
	a.tries("b", "dj", "ready", a.en("dj/backend", "venv/bin/python", "manage.py", "test")).es(t, "while it is tried", 0, "runs on a")
	a.agent("dj/backend", "SECRET_KEY=x1", "venv/bin/python", "manage.py", "test", "app", "--parallel", "64").
		es(t, "it passes there", 0, "runs on b", "!runs on a", "!--parallel 64", ", x1", "3 passed")
	a.agent("dj/backend", "venv/bin/python", "manage.py", "test", "another", "--parallel").es(t, "once more", 0, "runs on b", "!runs on a", "!with :")
	a.agent("dj/backend", "venv/bin/python", "manage.py", "test", "broken").es(t, "the same fails", 1, "runs on a", "the result is the same")
	a.agent("dj/backend", "venv/bin/python", "manage.py", "migrate").es(t, "the rest stays", 0, "runs on a", "!runs on b")
	// Exported variables, if config.toml says so: some travel and others leave the job here.
	with := func(vars ...string) output {
		x := a.en("dj/backend", "venv/bin/python", "manage.py", "test", "with")
		x.Env = append(x.Env, append(vars, "CLAUDECODE=1")...)
		return runCmd(x)
	}
	with("SECRET_KEY=x2", "WITH_DB=1").es(t, "without saying it", 0, "runs on b", "!, x2")
	cfg := filepath.Join(a.home, "config.toml")
	a.write(cfg, reads(cfg)+"\n[copy]\nvariables = [\"SECRET_KEY\"]\nstay_here = [\"WITH_DB\"]\n")
	with("SECRET_KEY=x2").es(t, "it travels", 0, "runs on b", ", x2")
	with("SECRET_KEY=x2", "WITH_DB=1").es(t, "it stays", 0, "runs on a", "!runs on b")
	a.agent("dj/backend", "--dry-run", "WITH_DB=1", "venv/bin/python", "manage.py", "test").es(t, "the reason", 0, "it uses WITH_DB, which belongs to this machine")
	if x := reads(filepath.Join(c.eq["b"].ts, "created")); x != "crea venv\n" {
		t.Errorf("there it is created once and with its name: %q", x)
	}
}

// RNF-14: a secret from there does not end up on disk as the name of what is missing.
func TestRemoteMissingSecret(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	b := c.eq["b"]
	const value = "not-a-real-one-456"
	for _, f := range []string{".profile", ".zshrc"} {
		p := filepath.Join(b.ts, "home", f)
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
				t.Errorf("stored in %s", r)
			}
			return nil
		})
	}
}

// CA-16: `--dry-run` also says that it stays because it receives data.
func TestRemoteDryRunWithData(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b")
	a.project("p", map[string]string{"pytest.sh": passes})
	x := a.en("p", "--dry-run", "pytest")
	x.Stdin = strings.NewReader("data")
	runCmd(x).es(t, "with data", 0, "standard input")
}

// CA-20 and CA-21 of 0007: what would be deleted, with its size; the maximum waits for a person; and
// `trun prune` deletes exactly that.
func TestRemotePrune(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	b := c.eq["b"]
	files := map[string]string{"x.lock": "1", ".gitignore": "node_modules\n", ".trun.toml": "[dependencies]\ninstall = \"sh ./i.sh\"\nlockfiles = [\"x.lock\"]\n",
		"i.sh":      "echo installs >> installs.txt; [ $MACHINE = a ] && exit; mkdir -p node_modules; head -c 2097152 /dev/zero > node_modules/big\n",
		"pytest.sh": "case \"$*\" in *--collect-only*) " + lists + ";; esac\necho \"runs on $MACHINE\"; ls node_modules\n" + passes}
	folder := func(p string) string {
		g, _ := filepath.Glob(filepath.Join(b.home, "work", "*", p+"@*"))
		if len(g) != 1 {
			t.Fatalf("the copy of %s: %q", p, g)
		}
		return g[0]
	}
	var gone string
	for i, p := range []string{"old", "newer", "gone"} {
		d := a.project(p, files)
		a.launches(p, "--host", "b", "pytest").es(t, p, 0, "runs on b", "big")
		at := time.Now().Add(-time.Duration(72-24*i) * time.Hour)
		if err := os.Chtimes(folder(p), at, at); err != nil {
			t.Fatal(err)
		}
		gone = d
	}
	a.trun("prune", "--dry-run").es(t, "under the maximum", 0, "a: nothing to delete", "b: nothing to delete")
	b.trun("config", "set", "cleanup.deps_max_gb", "0.003").es(t, "an agent lowers it", 0, "until a person confirms it")
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	const asks = "waits for a person"
	r := a.trun("prune", "--dry-run")
	r.es(t, "over it", 0, "old@", "from a", "2 MB", asks, "gone@", "!newer@")
	if x := a.trun("--dry-run", "prune"); x.out != r.out {
		t.Errorf("wherever the option goes:\n%s", x.out)
	}
	a.trun("prune").es(t, "an agent", 2, "only a person")
	if !strings.Contains(a.trun("prune", "--dry-run", "--json").out, `"asks": true`) {
		t.Error("in JSON")
	}
	there := func(p string) bool {
		_, err := os.Stat(filepath.Join(folder(p), "node_modules", "big"))
		return err == nil
	}
	if !there("old") || !there("newer") || !there("gone") {
		t.Fatal("something has been deleted by only looking")
	}
	if code, s := a.terminal("prune").waits("Keep to that maximum", "n\n").end(); code != 0 || !strings.Contains(s, "b has been asked") {
		t.Errorf("%d %s", code, s)
	}
	a.until("the one that no longer exists", 10*time.Second, func() bool {
		g, _ := filepath.Glob(filepath.Join(b.home, "work", "*", "gone@*"))
		return len(g) == 0
	})
	if !there("old") {
		t.Error("the person has said no")
	}
	if code, s := a.terminal("prune").waits("Keep to that maximum", "y\n").end(); code != 0 {
		t.Errorf("%d %s", code, s)
	}
	a.until("what the person has confirmed", 10*time.Second, func() bool { return !there("old") })
	if !there("newer") || reads(filepath.Join(folder("old"), "pytest.sh")) == "" {
		t.Error("the other one, or the code")
	}
	a.trun("prune", "--dry-run").es(t, "afterwards", 0, "b: nothing to delete", "!"+asks)
	a.launches("old", "--host", "b", "pytest").es(t, "it is installed again", 0, "runs on b", "big")
}
