package e2e

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// What is not repeated alone, and what counts when it cannot be (docs/specs/0006, R-8, R-11 and R-12).

// around runs f while another test of its project holds on; go-on lets it end.
func (e *pc) around(q, dir string, f func()) {
	e.t.Helper()
	os.Remove(q + "/hold")
	os.Remove(q + "/go")
	h := e.starts(e.en(dir, "--cores", "1", "vitest", "run"))
	e.runs("the other one", q+"/hold")
	f()
	e.write(q+"/go", "")
	h.ends(e.t).es(e.t, "the other one", 0)
}

const failing = "echo 'FAILED test_a.py::test_x - assert 1 == 2'; echo '1 failed in 0.01s'; exit 1\n"

func holding(q string) string {
	return "echo in > " + q + "/hold; while [ ! -e " + q + "/go ]; do sleep 0.05; done\n" + passes
}

func times(f string) int { return strings.Count(reads(f), "x") }

// Ctrl-C in a terminal reaches the command as a key: trun gets no signal, and it is not repeated.
func TestClashInterrupted(t *testing.T) {
	t.Parallel()
	e, q := overlapping(t), t.TempDir()
	e.clones(map[string]string{"vitest.sh": holding(q), "pytest.sh": "echo x >> " + q + "/runs\ntrap 'echo stopped; exit 2' INT\necho ready; while :; do sleep 0.05; done\n"}, "one", "two")
	e.around(q, "one", func() {
		x := e.onTerminal(e.en("two", "--cores", "1", "pytest"))
		code, s := x.waits("ready", "\x03").end()
		if code != 2 || times(q+"/runs") != 1 || strings.Contains(s, "it is repeated alone") || !strings.Contains(s, "stopped") || !strings.Contains(s, "cancelled") {
			t.Errorf("exit %d, it ran %d times:\n%s", code, times(q+"/runs"), s)
		}
	})
	// Nor what somebody has been answering, as with pytest --pdb.
	e.write(filepath.Join(e.dir, "two", "pytest.sh"), "echo x >> "+q+"/pdb\necho '(Pdb)'; read a; echo \"typed $a\"\n"+failing)
	e.around(q, "one", func() {
		code, s := e.onTerminal(e.en("two", "--cores", "1", "pytest", "--pdb")).waits("(Pdb)", "q\r").end()
		if code != 1 || times(q+"/pdb") != 1 || !strings.Contains(s, "typed q") || !strings.Contains(s, "To check it") {
			t.Errorf("--pdb: exit %d, it ran %d times:\n%s", code, times(q+"/pdb"), s)
		}
	})
}

// R-11: a pipe that was silent at first. If something came through it, the second run would not
// have it; if nothing did, it is repeated, also if it was closed.
func TestClashPipe(t *testing.T) {
	t.Parallel()
	e, q := overlapping(t), t.TempDir()
	e.clones(map[string]string{"vitest.sh": holding(q), "pytest.sh": "echo x >> " + q + "/runs\n[ -e " + q + "/reads ] && read a\nwhile [ ! -e " + q + "/end ]; do sleep 0.05; done\n" + failing}, "one", "two")
	for _, c := range []struct {
		what    string
		does    func(w *os.File)
		repeats bool
	}{
		{"data, and it stays open", func(w *os.File) { e.write(q+"/reads", ""); fmt.Fprintln(w, "yes") }, false},
		{"nothing, and it stays open", func(*os.File) {}, true},
		{"nothing, and it is closed", func(w *os.File) { w.Close() }, true},
	} {
		for _, f := range []string{"/runs", "/reads", "/end"} {
			os.Remove(q + f)
		}
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		e.around(q, "one", func() {
			x := e.en("two", "--cores", "1", "pytest")
			x.Stdin = r
			l := e.starts(x)
			e.runs(c.what, q+"/runs")
			c.does(w)
			time.Sleep(200 * time.Millisecond)
			e.write(q+"/end", "")
			if c.repeats {
				e.until(c.what+": it waits to be repeated", 20*time.Second, func() bool { return len(e.state().Queue) == 1 })
				e.write(q+"/go", "")
			}
			l.ends(t).es(t, c.what, 1, map[bool]string{true: "Repeated alone", false: "To check it: trun --alone pytest"}[c.repeats])
		})
		w.Close()
		r.Close()
		if n, want := times(q+"/runs"), map[bool]int{true: 2, false: 1}[c.repeats]; n != want {
			t.Errorf("%s: it ran %d times, and not %d", c.what, n, want)
		}
	}
}

// R-12: whoever follows the output of a job sees the run that counts whole, and `trun stats` knows
// how it ended up (CA-22).
func TestClashFollow(t *testing.T) {
	t.Parallel()
	e, q := overlapping(t), t.TempDir()
	e.clones(map[string]string{"vitest.sh": holding(q), "pytest.sh": "echo x >> " + q + "/runs\nif [ -e " + q + "/go ]; then echo 'this is the second one'; sleep 1; echo '1 passed in 0.01s'; exit 0; fi\n" +
		"echo 'this is the first one, and it writes more than the other'; echo in > " + q + "/first; while [ ! -e " + q + "/on ]; do sleep 0.05; done\necho EADDRINUSE; " + failing}, "one", "two")
	e.around(q, "one", func() {
		l := e.starts(e.en("two", "--cores", "1", "pytest"))
		e.runs("the first run", q+"/first")
		id := fmt.Sprint(e.state().Running[len(e.state().Running)-1].ID)
		f := e.starts(e.cmd("logs", id, "-f"))
		time.Sleep(500 * time.Millisecond)
		e.write(q+"/on", "")
		e.until("it waits to be repeated", 20*time.Second, func() bool { return len(e.state().Queue) == 1 })
		e.write(q+"/go", "")
		l.ends(t).es(t, "repeated", 0, "it clashed with")
		if s := f.ends(t); !strings.Contains(s.out, "this is the first one") || !strings.HasSuffix(s.out, "this is the second one\n1 passed in 0.01s\n") || !strings.Contains(s.err, "starts again") {
			t.Errorf("followed: %+v", s)
		}
		if s := e.trun("logs", id).out; s != "this is the second one\n1 passed in 0.01s\n" {
			t.Errorf("the log: %q", s)
		}
		if exists(filepath.Join(e.home, "logs", id+".first.log")) {
			t.Error("the first output is still there")
		}
	})
	var s struct {
		Now struct {
			Alone []struct {
				What string
				N    int
			}
		}
	}
	if o := e.trun("stats", "--summary", "--json").out; json.Unmarshal([]byte(o), &s) != nil || len(s.Now.Alone) != 1 || s.Now.Alone[0].What != "clash" || s.Now.Alone[0].N != 1 {
		t.Errorf("stats: %s", o)
	}
	e.trun("stats").es(t, "stats", 0, "In doubt", "clashed")
}

// takes makes a command that has already run count as one that takes that long.
func (e *pc) takes(like string, minutes int) {
	e.t.Helper()
	d, err := sql.Open("sqlite", "file:"+filepath.Join(e.home, "trun.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		e.t.Fatal(err)
	}
	defer d.Close()
	r, err := d.Exec(`UPDATE jobs SET t_start = t_end - ? WHERE cmd_original LIKE ?`, minutes*60_000, like)
	if err != nil {
		e.t.Fatal(err)
	}
	if n, _ := r.RowsAffected(); n == 0 {
		e.t.Fatalf("%s has not run", like)
	}
}

// CA-15 (0006): if one of those running usually needs long, the first result counts right away;
// also if trund was restarted. By hand, it waits.
func TestClashNoGap(t *testing.T) {
	t.Parallel()
	e, q := overlapping(t), t.TempDir()
	e.clones(map[string]string{"vitest.sh": holding(q), "pytest.sh": "echo x >> " + q + "/runs\n" + failing, "jest.sh": "echo x >> " + q + "/jest\n" + passes}, "one", "two", "three")
	e.write(q+"/go", "")
	e.launches("one", "--cores", "1", "vitest", "run").es(t, "once", 0)
	e.takes("vitest%", 30)
	e.around(q, "one", func() {
		for i := range 2 {
			if i == 1 {
				e.shutDown()
				e.trun("status")
				e.until("the long one is taken back", 20*time.Second, func() bool { return len(e.state().Running) == 1 })
			}
			r := e.launches("two", "--cores", "1", "pytest")
			r.es(t, "no gap", 1, "Unchecked: it overlapped with #", "would need some 30 min more", "To check it: trun --alone pytest", "!Repeated alone")
			if !strings.Contains(r.out, "1 failed") || times(q+"/runs") != i+1 {
				t.Errorf("the first result counts: it ran %d times\n%s", times(q+"/runs"), r.out)
			}
		}
		e.launches("three", "--cores", "1", "jest").es(t, "the others do not stop", 0)
		a := e.starts(e.en("two", "--alone", "--cores", "1", "jest"))
		e.until("by hand it waits", 20*time.Second, func() bool { return len(e.state().Queue) == 1 })
		time.Sleep(500 * time.Millisecond)
		if len(e.state().Queue) != 1 {
			t.Error("by hand it does not wait")
		}
		e.write(q+"/go", "")
		a.ends(t).es(t, "by hand", 0)
	})
	if o := e.trun("stats").out; !strings.Contains(o, "2  left unchecked") {
		t.Errorf("stats:\n%s", o)
	}
}

// R-8: with --max-wait, or without trund, there is no waiting: what there is counts.
func TestClashCannotWait(t *testing.T) {
	t.Parallel()
	e, q := overlapping(t), t.TempDir()
	e.clones(map[string]string{"vitest.sh": holding(q), "pytest.sh": "echo x >> " + q + "/runs\n" + failing}, "one", "two")
	e.around(q, "one", func() {
		e.launches("two", "--max-wait", "1", "--cores", "1", "pytest").es(t, "--max-wait", 1, "Unchecked", "no waiting time left", "test_x")
	})
	h := e.starts(e.en("one", "--cores", "1", "vitest", "run"))
	os.Remove(q + "/go")
	os.Remove(q + "/hold")
	e.runs("the other one", q+"/hold")
	l := e.starts(e.en("two", "--cores", "1", "pytest"))
	e.until("it waits to be repeated", 20*time.Second, func() bool { return len(e.state().Queue) == 1 })
	e.shutDown()
	// Somebody else has its place, and does not answer.
	f, _ := os.OpenFile(filepath.Join(e.home, "trund.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	defer f.Close()
	deadline := time.Now().Add(5 * time.Second)
	for syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		if time.Now().After(deadline) {
			t.Skip("another trund got there first")
		}
	}
	os.Remove(filepath.Join(e.home, "trun.sock"))
	x, err := net.Listen("unix", filepath.Join(e.home, "trun.sock"))
	if err != nil {
		t.Fatal(err)
	}
	r := l.ends(t)
	r.es(t, "without trund", 1, "Unchecked", "trund does not answer")
	if !strings.Contains(r.out, "1 failed") || times(q+"/runs") != 2 {
		t.Errorf("what there was counts: it ran %d times in all\n%s", times(q+"/runs"), r.out)
	}
	x.Close()
	syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	e.write(q+"/go", "")
	h.ends(t)
}

// CA-10 (0006): checking types alone is not repeated; with a test behind it, it is. R-9: a file
// that is deleted between the two runs is a change, and one that the test itself writes is not.
func TestClashWhatChanged(t *testing.T) {
	t.Parallel()
	e, q := overlapping(t), t.TempDir()
	e.clones(map[string]string{"vitest.sh": holding(q), "tsc.sh": "echo x >> " + q + "/tsc; exit 2\n", "jest.sh": "echo x >> " + q + "/jest\n" + failing,
		"pytest.sh": "echo x >> " + q + "/runs; date > result.txt; sleep 0.05\n[ -e " + q + "/go ] && { " + passes + "exit 0; }\n" + failing}, "one", "two")
	d := filepath.Join(e.dir, "two")
	repeated := func(what string, code int, meanwhile func(), says string, args ...string) {
		e.around(q, "one", func() {
			l := e.starts(e.en("two", append([]string{"--cores", "1"}, args...)...))
			e.until(what+": it waits to be repeated", 20*time.Second, func() bool { return len(e.state().Queue) == 1 })
			meanwhile()
			e.write(q+"/go", "")
			l.ends(t).es(t, what, code, says)
		})
	}
	e.around(q, "one", func() {
		e.launches("two", "--cores", "1", "tsc", "--noEmit").es(t, "types", 2, "!repeated alone")
	})
	if times(q+"/tsc") != 1 {
		t.Errorf("tsc ran %d times", times(q+"/tsc"))
	}
	repeated("types and a test", 1, func() {}, "Repeated alone", "sh", "-c", "tsc --noEmit; jest")
	repeated("it writes a file of its own", 0, func() {}, "may be a flaky test", "pytest")
	repeated("a file is deleted", 0, func() { os.Remove(filepath.Join(d, "jest.sh")) }, "The code changed between the two", "pytest")
}

// R-11: what Node gives as a pipe is a socket, and it does not say whether it brought anything. The
// second run has nothing to read, instead of waiting for what the first one already read.
func TestClashSocket(t *testing.T) {
	t.Parallel()
	e, q := overlapping(t), t.TempDir()
	e.clones(map[string]string{"vitest.sh": holding(q), "pytest.sh": "echo x >> " + q + "/runs\nread a; " + failing}, "one", "two")
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	r, w := os.NewFile(uintptr(fds[0]), "r"), os.NewFile(uintptr(fds[1]), "w")
	defer w.Close()
	syscall.CloseOnExec(fds[1])
	e.around(q, "one", func() {
		x := e.en("two", "--cores", "1", "pytest")
		x.Stdin = r
		l := e.starts(x)
		e.runs("the first run", q+"/runs")
		w.Write([]byte("yes\n"))
		e.until("it waits to be repeated", 20*time.Second, func() bool { return len(e.state().Queue) == 1 })
		e.write(q+"/go", "")
		l.ends(t).es(t, "repeated", 1, "it comes out the same")
	})
}

// twoOf are two clones of a project of a, with fake runners, and around is one of them running.
func twoOf(a *pc, name string, files map[string]string) {
	for _, n := range []string{"-1", "-2"} {
		a.git(a.project(name+n, files), "remote", "add", "origin", "https://github.com/acme/"+name+".git")
	}
}

// remoteAround launches args in the second clone while the first one holds on, and lets both go on
// once it waits to be repeated.
func (e *pc) remoteAround(q, name string, holder, args []string, meanwhile func(*exec.Cmd)) output {
	e.t.Helper()
	for _, f := range []string{"/hold", "/go", "/second"} {
		os.Remove(q + f)
	}
	h := e.starts(e.en(name+"-1", append(holder, "--cores", "1", "vitest", "run")...))
	e.runs("the other one", q+"/hold")
	x := e.en(name+"-2", args...)
	r := e.starts(x)
	e.until("it waits to be repeated", 30*time.Second, func() bool { return len(e.state().Queue) == 1 })
	e.write(q+"/go", "")
	if meanwhile != nil {
		meanwhile(x)
	}
	o := r.ends(e.t)
	h.ends(e.t)
	return o
}

// CA-12 (0006): what comes back from another machine is that of the run that counts.
func TestRemoteClashFiles(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	for _, e := range c.eq {
		e.program("vitest", `exec sh ./vitest.sh "$@"`)
	}
	q := t.TempDir()
	for name, exit := range map[string]string{"passes": "0", "fails": "1"} {
		twoOf(a, name, map[string]string{".gitignore": ".next\nnext-env.d.ts\n", "vitest.sh": holding(q),
			"next.sh": "mkdir -p .next; [ -e " + q + "/go ] || { echo first > .next/who; echo EADDRINUSE; exit " + exit + "; }; echo second > .next/who; echo fine\n"})
		d := filepath.Join(a.dir, name+"-2")
		a.write(filepath.Join(d, ".next", "who"), "old\n")
		a.remoteAround(q, name, []string{"--host", "b"}, []string{"--host", "b", "--cores", "1", "next", "build"}, nil).es(t, name, 0, "Repeated alone")
		if s := reads(filepath.Join(d, ".next", "who")); s != "second\n" {
			t.Errorf("%s: what came back is %q", name, s)
		}
		if m, _ := filepath.Glob(filepath.Join(d, ".trun-*")); len(m) > 0 {
			t.Errorf("%s: left behind: %v", name, m)
		}
	}
}

// R-12: if the second run is cancelled, only the first one is shown, which is whole.
func TestRemoteClashCancelled(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	for _, e := range c.eq {
		e.program("vitest", `exec sh ./vitest.sh "$@"`)
	}
	q := t.TempDir()
	second := "[ -e " + q + "/go ] && { echo halfway; echo in > " + q + "/second; while :; do sleep 0.05; done; }\n"
	first := "echo whole; echo EADDRINUSE; echo '2 failed in 0.01s'; exit 1\n"
	twoOf(a, "there", map[string]string{"vitest.sh": holding(q), "pytest.sh": second + first})
	twoOf(a, "both", map[string]string{"vitest.sh": holding(q), "pytest.sh": "[ $MACHINE = b ] && { echo from b; echo '1 failed in 0.01s'; exit 1; }\n" + second + first})
	stop := func(x *exec.Cmd) {
		a.runs("the second run", q+"/second")
		time.Sleep(200 * time.Millisecond)
		_ = x.Process.Signal(syscall.SIGINT)
	}
	for name, where := range map[string][]string{"there": {"--host", "b"}, "both": {}} {
		holder := where
		if len(where) == 0 {
			holder = []string{"--local", "--reason", "the test"}
		}
		if r := a.remoteAround(q, name, holder, append(where, "--cores", "1", "pytest"), stop); r.code != 130 || r.out != "whole\nEADDRINUSE\n2 failed in 0.01s\n" {
			t.Errorf("%s: exit %d\n%s\n%s", name, r.code, r.out, r.err)
		}
	}
}
