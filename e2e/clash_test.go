package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// Jobs of a project that run at once and get in each other's way (docs/specs/0006, R-7 to R-12).
// The programs are fake: each one runs the script with its name that there is in its folder.

// overlapping prepares a machine with fake runners.
func overlapping(t *testing.T) *pc {
	t.Helper()
	b := newOne(t, "budget = 6\n")
	e := &pc{bench: b, name: "a", ts: t.TempDir()}
	for _, p := range []string{"pytest", "vitest", "jest", "tsc", "vite", "node"} {
		e.program(p, "exec sh ./"+p+`.sh "$@"`)
	}
	e.env = append(e.env, "PATH="+filepath.Join(e.ts, "bin")+":"+os.Getenv("PATH"))
	if r := b.trun("true"); r.code != 0 { // trund already running: starting it does not count as waiting
		t.Fatalf("%+v", r)
	}
	return e
}

// clones are two folders of the same project, each with its files.
func (e *pc) clones(files map[string]string, names ...string) {
	e.t.Helper()
	for _, n := range names {
		e.git(e.project(n, files), "remote", "add", "origin", "https://github.com/acme/shop.git")
	}
}

// launched is a job in the background.
type launched struct {
	output
	done chan struct{}
}

func (e *pc) starts(c *exec.Cmd) *launched {
	l := &launched{done: make(chan struct{})}
	go func() { defer close(l.done); l.output = runCmd(c) }()
	e.t.Cleanup(func() { // if the test fails halfway. Only runCmd can wait for it: two at once would wait for ever
		for {
			select {
			case <-l.done:
				return
			case <-time.After(100 * time.Millisecond):
				if c.Process != nil {
					_ = c.Process.Signal(syscall.SIGTERM)
				}
			}
		}
	})
	return l
}

func (l *launched) ends(t *testing.T) output {
	t.Helper()
	select {
	case <-l.done:
	case <-time.After(60 * time.Second):
		t.Fatal("it does not end")
	}
	return l.output
}

// port is a script that opens a port, the folder p, and says so if it is taken; it keeps it until
// go-$1 is there. Every start is noted down in `starts`.
func port(q string) string {
	return `echo $1 >> ` + q + `/starts
mkdir ` + q + `/p 2>/dev/null || { echo "Error: listen EADDRINUSE: address already in use :::3000"; echo "1 failed in 0.01s"; exit 1; }
trap 'rmdir ` + q + `/p' EXIT
echo in >> ` + q + `/$1; while [ ! -e ` + q + `/go-$1 ]; do sleep 0.05; done
echo "1 passed in 0.01s"
`
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func (e *pc) runs(what, f string) {
	e.t.Helper()
	e.until(what, 20*time.Second, func() bool { return exists(f) })
}

// repeats waits for a job to be queued to run again alone, and not because it has just arrived.
func (e *pc) repeats(what string) {
	e.t.Helper()
	e.until(what, 30*time.Second, func() bool {
		q := e.state().Queue
		return len(q) == 1 && strings.Contains(q[0].Reason, "one of the two has to run alone")
	})
}

// CA-8 (0006): the one that fails is repeated alone, and those two no longer overlap.
func TestClash(t *testing.T) {
	t.Parallel()
	e, q := overlapping(t), t.TempDir()
	files := map[string]string{"pytest.sh": port(q), "vitest.sh": "echo in >> " + q + "/third\n" + passes}
	e.clones(files, "one", "two", "three")
	one := e.starts(e.en("one", "--cores", "1", "pytest", "a"))
	e.runs("the first one", q+"/a")
	e.write(q+"/go-b", "")
	two := e.starts(e.en("two", "--cores", "1", "pytest", "b"))
	e.repeats("it waits to be repeated")
	three := e.starts(e.en("three", "--cores", "1", "vitest", "run"))
	e.until("the third one waits for its turn", 20*time.Second, func() bool { return len(e.state().Queue) == 2 })
	if exists(q + "/third") {
		t.Error("one of the project got in ahead of the one that is repeated alone")
	}
	e.write(q+"/go-a", "")
	one.ends(t).es(t, "the first one", 0, "1 passed", "!Repeated")
	r := two.ends(t)
	r.es(t, "the one that clashed", 0, "repeated alone", "it clashed with #2 (pytest) (a port in use)", "they do not run at once")
	if strings.Contains(r.out, "EADDRINUSE") || !strings.Contains(r.out, "1 passed") {
		t.Errorf("the output that counts is the second one:\n%s", r.out)
	}
	three.ends(t).es(t, "the third one", 0)

	// From now on they go one after the other, and one with another .trun.toml does not.
	for _, f := range []string{"/a", "/go-a", "/starts"} {
		os.Remove(q + f)
	}
	one = e.starts(e.en("one", "--cores", "1", "pytest", "a"))
	e.runs("the first one again", q+"/a")
	two = e.starts(e.en("two", "--cores", "1", "pytest", "b"))
	e.until("it waits", 20*time.Second, func() bool { return len(e.state().Queue) == 1 })
	contains(t, e.state().Queue[0].Reason, "clashed")
	e.write(filepath.Join(e.dir, "three", ".trun.toml"), "[uses]\nother = []\n")
	e.write(q+"/go-c", "")
	three = e.starts(e.en("three", "--cores", "1", "pytest", "c"))
	e.until("with another .trun.toml they overlap", 20*time.Second, func() bool { b, _ := os.ReadFile(q + "/starts"); return strings.Contains(string(b), "c") })
	e.write(q+"/go-a", "")
	three.ends(t).es(t, "with another .trun.toml", 0, "repeated alone")
	one.ends(t).es(t, "the first one", 0)
	two.ends(t).es(t, "the second one", 0, "!repeated alone")
}

// CA-9 (0006): a sign counts even if it passes, unless it also comes out when alone.
func TestClashSign(t *testing.T) {
	t.Parallel()
	e, q := overlapping(t), t.TempDir()
	hold := "echo in > " + q + "/hold; while [ ! -e " + q + "/go ]; do sleep 0.05; done\n" + passes
	noisy := "echo x >> " + q + "/noisy; echo 'Port 3000 is in use, trying another one'\n" + passes
	e.clones(map[string]string{"vitest.sh": hold, "pytest.sh": noisy, "jest.sh": noisy}, "one", "two")
	around := func(f func()) {
		os.Remove(q + "/hold")
		os.Remove(q + "/go")
		h := e.starts(e.en("one", "--cores", "1", "vitest", "run"))
		e.runs("the other one", q+"/hold")
		f()
		e.write(q+"/go", "")
		h.ends(t).es(t, "the other one", 0)
	}
	times := func() int { b, _ := os.ReadFile(q + "/noisy"); return strings.Count(string(b), "x") }
	around(func() {
		r := e.starts(e.en("two", "--cores", "1", "pytest"))
		e.repeats("it waits to be repeated")
		e.write(q+"/go", "")
		r.ends(t).es(t, "it passes with a sign", 0, "repeated alone", "it comes out the same")
	})
	if times() != 2 {
		t.Errorf("it ran %d times, and not 2", times())
	}
	around(func() {
		e.launches("two", "--cores", "1", "pytest").es(t, "that sign no longer counts for this command", 0, "!repeated alone")
	})
	if times() != 3 {
		t.Errorf("it ran %d times, and not 3", times())
	}
	around(func() {
		c := e.en("two", "--cores", "1", "jest")
		c.Stdin = strings.NewReader("1\n")
		e.starts(c).ends(t).es(t, "with data on its input it is not repeated", 0, "It overlapped with #", "(vitest)", "trun --alone jest", "!repeated alone")
	})
}

// CA-10 and CA-11 (0006): without a sign, a broken test proves the pair and a flaky one does not
// keep it apart.
func TestClashWithoutSign(t *testing.T) {
	t.Parallel()
	e, q := overlapping(t), t.TempDir()
	hold := "echo in > " + q + "/hold; while [ ! -e " + q + "/go ]; do sleep 0.05; done\n" + passes
	broken := "echo x >> " + q + "/runs\necho 'FAILED test_a.py::test_x - assert 1 == 2'; echo '1 failed in 0.01s'; exit 1\n"
	flaky := "echo x >> " + q + "/runs\n[ -e " + q + "/go ] && { echo '1 passed in 0.01s'; exit 0; }\necho 'FAILED test_a.py::test_x - assert 1 == 2'; echo '1 failed in 0.01s'; exit 1\n"
	e.clones(map[string]string{"vitest.sh": hold, "tsc.sh": hold, "pytest.sh": broken}, "one", "two")
	e.clones(map[string]string{"vitest.sh": hold, "pytest.sh": flaky}, "f1", "f2")
	for _, d := range []string{"f1", "f2"} {
		e.git(filepath.Join(e.dir, d), "remote", "set-url", "origin", "https://github.com/acme/flaky.git")
	}
	round := func(a, b string, repeats bool, other ...string) (output, int) {
		for _, f := range []string{"/hold", "/go", "/runs"} {
			os.Remove(q + f)
		}
		h := e.starts(e.en(a, append([]string{"--cores", "1"}, other...)...))
		e.runs("the other one", q+"/hold")
		r := e.starts(e.en(b, "--cores", "1", "pytest"))
		if repeats {
			e.repeats("it waits to be repeated")
			e.write(q+"/go", "")
		}
		s := r.ends(t)
		e.write(q+"/go", "")
		h.ends(t)
		n, _ := os.ReadFile(q + "/runs")
		return s, strings.Count(string(n), "x")
	}
	if r, n := round("one", "two", false, "tsc", "--noEmit"); n != 1 || r.code != 1 {
		t.Errorf("next to one that only checks types it is not repeated: %d, %+v", n, r)
	}
	for i := range 4 {
		r, n := round("one", "two", i < 3, "vitest", "run")
		r.es(t, fmt.Sprintf("broken, %d", i+1), 1, "test_x")
		if want := map[bool]int{true: 2, false: 1}[i < 3]; n != want {
			t.Errorf("broken, %d: it ran %d times, and not %d", i+1, n, want)
		}
	}
	for i := range 5 {
		r, n := round("f1", "f2", true, "vitest", "run")
		r.es(t, fmt.Sprintf("flaky, %d", i+1), 0, "may be a flaky test")
		if n != 2 {
			t.Errorf("flaky, %d: it ran %d times", i+1, n)
		}
	}
}

// CA-13 and CA-14 (0006): the output is a single one, and what trun does not know is not repeated.
func TestClashOutput(t *testing.T) {
	t.Parallel()
	e, q := overlapping(t), t.TempDir()
	e.clones(map[string]string{
		"vitest.sh": "echo in > " + q + "/hold; while [ ! -e " + q + "/go ]; do sleep 0.05; done\n" + passes,
		"jest.sh": "echo x >> " + q + "/runs; echo \"{\\\"run\\\": $(wc -l < " + q + "/runs | tr -d ' ')}\"\n[ -e " + q + "/go ] && exit 0\n" +
			"echo written > " + q + "/written; while [ ! -e " + q + "/on ]; do sleep 0.05; done; echo 'EADDRINUSE' >&2; exit 1\n",
		"x.sh":         "echo it fails; exit 3\n",
		"vite.sh":      "echo built\n",
		"node.sh":      "echo published >> " + q + "/published; exit 1\n",
		"package.json": `{"scripts": {"build:release": "vite build && node publish.mjs"}}`,
	}, "one", "two")
	h := e.starts(e.en("one", "--cores", "1", "vitest", "run"))
	e.runs("the other one", q+"/hold")
	e.launches("two", "--cores", "1", "sh", "x.sh").es(t, "a script is not repeated", 3, "it fails", "!repeated alone")
	if _, err := exec.LookPath("npm"); err == nil {
		e.launches("two", "--cores", "1", "npm", "run", "build:release").es(t, "nor what does something unknown", 1, "It overlapped with #", "(vitest)", "Read the failure first. If it can run twice, to check it: trun --alone npm run build:release", "!repeated alone")
		if b, _ := os.ReadFile(q + "/published"); strings.Count(string(b), "published") != 1 {
			t.Errorf("published: %q", b)
		}
	}
	r := e.starts(e.en("two", "--cores", "1", "jest", "--json"))
	e.runs("the first run has written", q+"/written")
	id := e.state().Running[len(e.state().Running)-1].ID
	if l := e.trun("logs", fmt.Sprint(id)); !strings.Contains(l.out, `{"run": 1}`) {
		t.Errorf("the log shows what is held: %+v", l)
	}
	e.write(q+"/on", "")
	e.repeats("it waits to be repeated")
	e.write(q+"/go", "")
	s := r.ends(t)
	s.es(t, "repeated", 0, fmt.Sprintf("trun logs %d -f", id))
	if s.out != "{\"run\": 2}\n" {
		t.Errorf("the output is only the second one: %q", s.out)
	}
	h.ends(t)
}

// CA-15 (0006): by hand, and without a gap.
func TestAloneByHand(t *testing.T) {
	t.Parallel()
	e, q := overlapping(t), t.TempDir()
	e.clones(map[string]string{
		"long.sh":   "echo in > " + q + "/hold; while [ ! -e " + q + "/go ]; do sleep 0.05; done\n",
		"pytest.sh": "echo $1 >> " + q + "/order; [ \"$1\" = bad ] || " + passes + "exit 1\n",
	}, "one", "two", "three")
	h := e.starts(e.en("one", "--cores", "1", "sh", "long.sh"))
	e.runs("the script", q+"/hold")
	a := e.starts(e.en("two", "--alone", "--cores", "1", "pytest", "alone"))
	e.until("it waits for the script", 20*time.Second, func() bool { return len(e.state().Queue) == 1 })
	b := e.starts(e.en("three", "--cores", "1", "pytest", "later"))
	e.until("and the one that arrives later, for it", 20*time.Second, func() bool { return len(e.state().Queue) == 2 })
	e.write(q+"/go", "")
	var w sync.WaitGroup
	for _, l := range []*launched{h, a, b} {
		w.Go(func() { l.ends(t) })
	}
	w.Wait()
	if s, _ := os.ReadFile(q + "/order"); string(s) != "alone\nlater\n" {
		t.Errorf("order: %q", s)
	}
}

// CA-21 (0006): with trund restarted halfway, it is still known who overlapped with whom.
func TestClashAfterRestart(t *testing.T) {
	t.Parallel()
	e, q := overlapping(t), t.TempDir()
	e.clones(map[string]string{
		"vitest.sh": "echo in > " + q + "/hold; while [ ! -e " + q + "/go ]; do sleep 0.05; done\n" + passes,
		"pytest.sh": "echo in >> " + q + "/in; [ -e " + q + "/go ] && { echo '1 passed in 0.01s'; exit 0; }\n" +
			"while [ ! -e " + q + "/on ]; do sleep 0.05; done; echo 'database is locked'; echo '1 failed in 0.01s'; exit 1\n",
	}, "one", "two")
	h := e.starts(e.en("one", "--cores", "1", "vitest", "run"))
	e.runs("the other one", q+"/hold")
	r := e.starts(e.en("two", "--cores", "1", "pytest"))
	e.runs("the one that will clash", q+"/in")
	e.shutDown()
	e.trun("status")
	e.until("both are taken back", 20*time.Second, func() bool { return len(e.state().Running) == 2 })
	e.write(q+"/on", "")
	e.repeats("it waits to be repeated")
	e.write(q+"/go", "")
	r.ends(t).es(t, "after a restart", 0, "it clashed with #2 (vitest) (a locked database)")
	h.ends(t).es(t, "the other one", 0)
}

// CA-12 (0006): what fails on another machine and overlaps, there or here. Only one of the two
// things is noted down.
func TestRemoteClash(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	for _, e := range c.eq {
		e.program("vitest", `exec sh ./vitest.sh "$@"`)
	}
	q := t.TempDir()
	hold := "echo in > " + q + "/hold; while [ ! -e " + q + "/go ]; do sleep 0.05; done\n" + passes
	// project has two clones, and holding launches the one that is around, on a machine.
	project := func(name, pytest string) {
		for _, n := range []string{"-1", "-2"} {
			a.git(a.project(name+n, map[string]string{"vitest.sh": hold, "pytest.sh": "echo \"runs on $MACHINE\"; echo $MACHINE >> " + q + "/" + name + "\n" + pytest}),
				"remote", "add", "origin", "https://github.com/acme/"+name+".git")
		}
	}
	holding := func(name string, where ...string) *launched {
		os.Remove(q + "/hold")
		os.Remove(q + "/go")
		h := a.starts(a.en(name+"-1", append(where, "--cores", "1", "vitest", "run")...))
		a.runs("the other one", q+"/hold")
		return h
	}
	runs := func(name string) string {
		b, _ := os.ReadFile(q + "/" + name)
		return strings.Join(strings.Fields(string(b)), "")
	}
	const failed = `echo "FAILED t.py::t_x - no"; echo "1 failed in 0.01s"; exit 1; }` + "\n"
	here := []string{"--local", "--reason", "the test"}

	// It fails there on its own, and here because of the port: once more, alone.
	project("port", "[ $MACHINE = a ] || { "+failed+"[ -e "+q+"/go ] || { echo EADDRINUSE; "+failed+passes)
	h := holding("port", here...)
	r := a.starts(a.en("port-2", "--cores", "1", "pytest"))
	a.repeats("it waits to be repeated")
	a.write(q+"/go", "")
	r.ends(t).es(t, "clash here", 0, "it clashed with #", "stops taking this command", "1 passed", "!1 failed")
	h.ends(t)
	if s := runs("port"); s != "baa" {
		t.Errorf("clash here: it ran on %s", s)
	}

	// The same failure on both, without a sign: it is its own fault.
	project("own", "{ "+failed)
	h = holding("own", here...)
	a.launches("own-2", "--cores", "1", "pytest").es(t, "its own fault", 1, "the result is the same", "!repeated alone")
	a.write(q+"/go", "")
	h.ends(t)
	if s := runs("own"); s != "ba" {
		t.Errorf("its own fault: it ran on %s", s)
	}

	// It overlapped there and passes here. Without a sign, it is the machine.
	project("quiet", "[ $MACHINE = a ] || { "+failed+passes)
	h = holding("quiet", "--host", "b")
	a.launches("quiet-2", "--cores", "1", "pytest").es(t, "there, without a sign", 0, "stops taking this command", "!clashed")
	a.write(q+"/go", "")
	h.ends(t)

	// With one, it is the other job: b keeps taking them, but not at once.
	project("loud", "[ $MACHINE = a ] || { echo EADDRINUSE; "+failed+passes)
	h = holding("loud", "--host", "b")
	a.launches("loud-2", "--cores", "1", "pytest").es(t, "there, with a sign", 0, "There it clashed with #", "!stops taking")
	r = a.starts(a.en("loud-2", "--host", "b", "--cores", "1", "pytest"))
	a.until("they do not overlap any more", 20*time.Second, func() bool {
		s := a.state()
		return len(s.Queue) == 1 && strings.Contains(s.Queue[0].Reason, "clashed")
	})
	a.write(q+"/go", "")
	h.ends(t)
	r.ends(t)
}

// CA-6 (0016): what fails while something unknown changes its folder is repeated alone, also a check,
// which does not wait for the other folders.
func TestClashInItsFolder(t *testing.T) {
	t.Parallel()
	e, q := overlapping(t), t.TempDir()
	hold := "echo in >> " + q + "/$1; while [ ! -e " + q + "/go-$1 ]; do sleep 0.05; done\n"
	reads := func(fails, passes string) string {
		return "echo x >> " + q + "/runs\n[ -e types ] || { " + fails + "; exit 1; }\n" + passes
	}
	e.clones(map[string]string{"types": "", "make.sh": "rm types; " + hold + "echo > types\n", "x.sh": hold,
		"tsc.sh": reads("echo 'error TS2304'", "echo fine\n"), "pytest.sh": reads("echo '1 failed in 0.01s'", passes)}, "one", "two")
	e.program("make", `exec sh ./make.sh "$@"`)
	far := e.starts(e.en("two", "--cores", "1", "sh", "x.sh", "far"))
	e.runs("the script of the other folder", q+"/far")
	for i, c := range []struct {
		command []string
		out     string
	}{{[]string{"tsc", "--noEmit"}, "fine\n"}, {[]string{"pytest"}, "1 passed in 0.01s\n"}} {
		near := fmt.Sprintf("near%d", i)
		os.Remove(q + "/runs")
		m := e.starts(e.en("one", "--cores", "1", "make", near))
		e.runs("the script of its folder", q+"/"+near)
		if c.command[0] == "pytest" { // it runs alone in its project: the other folder has to end too
			e.write(q+"/go-far", "")
			far.ends(t).es(t, "the script of the other folder", 0)
		}
		l := e.starts(e.en("one", append([]string{"--cores", "1"}, c.command...)...))
		e.until("it waits to be repeated", 20*time.Second, func() bool { return len(e.state().Queue) == 1 && times(q+"/runs") == 1 })
		e.write(q+"/go-"+near, "")
		r := l.ends(t)
		r.es(t, c.command[0], 0, "perhaps for reading a file half written in its folder", "Repeated alone", "(make)", "!(sh)", "!TS2304")
		if r.out != c.out || times(q+"/runs") != 2 {
			t.Errorf("%v: it ran %d times: %q", c.command, times(q+"/runs"), r.out)
		}
		m.ends(t).es(t, "the script", 0)
	}
	os.Remove(filepath.Join(e.dir, "one", "types"))
	os.Remove(q + "/runs")
	os.Remove(q + "/go-far")
	os.Remove(q + "/far")
	far = e.starts(e.en("two", "--cores", "1", "sh", "x.sh", "far"))
	e.runs("the script of the other folder", q+"/far")
	e.launches("one", "--cores", "1", "tsc", "--noEmit").es(t, "with nothing in its folder it is not repeated", 1, "!epeated alone", "error TS2304")
	if times(q+"/runs") != 1 {
		t.Errorf("it ran %d times", times(q+"/runs"))
	}
	e.write(q+"/go-far", "")
	far.ends(t)
}
