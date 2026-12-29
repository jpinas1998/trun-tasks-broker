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
	e.bin, e.ownVersion = filepath.Join(e.t.TempDir(), "trun"), true
	putProgram(e.t, filepath.Join(d, "trun-"+f), e.bin)
}

// putProgram copies a program that is run next. Another process writes it: if this one did, whatever
// another test launches meanwhile would have it open too, and Linux does not run what is being
// written ("text file busy"). Nor does it write over what has just run, so it is put by its name.
func putProgram(t *testing.T, from, to string) {
	t.Helper()
	if o, err := exec.Command("sh", "-c", `cp "$1" "$2.new" && chmod 755 "$2.new" && mv "$2.new" "$2"`, "sh", from, to).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, o)
	}
}

func (e *pc) log() string {
	b, _ := os.ReadFile(filepath.Join(e.home, "daemon.log"))
	return string(b)
}

func (e *pc) carries() string { return strings.TrimSpace(e.trun("--version", "--full").out) }

// What is sent by a machine that is no longer linked is not installed.
func TestUpdateFromAnUnlinkedOne(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b")
	a, b := c.eq["a"], c.eq["b"]
	a.version("200")
	b.version("100")
	c.linkTo("a", "b")
	long := b.cmd("--cores", "1", "sh", "-c", "while [ ! -f go ]; do sleep 0.2; done; exit 9")
	long.Start()
	b.until("running", 5*time.Second, func() bool { return len(b.state().Running) == 1 })
	a.terminal("link").waits("Continue?", "y\n")
	b.until("b has the program and waits", 10*time.Second, func() bool { return strings.Contains(b.log(), "update ready") })
	b.terminal("unlink", "a").waits("copies of your code", "n\n").waits("Continue?", "y\n").end()
	b.write(filepath.Join(b.dir, "go"), "")
	long.Wait()
	if n := long.ProcessState.ExitCode(); n != 9 {
		t.Errorf("what was running exits %d", n)
	}
	time.Sleep(2 * time.Second) // that is when it used to restart
	if v := b.carries(); !strings.HasSuffix(v, "+100") || b.ve() != "b" {
		t.Errorf("b has %s and sees %s", v, b.ve())
	}
}

// If two machines ask a third one to update at once, the second gets an answer: it does not stay
// on "Actualizando…" for ever (0004, R-13).
func TestUpdateAskedForTwice(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b", "c")
	a, b, z := c.eq["a"], c.eq["b"], c.eq["c"]
	a.version("200")
	z.version("200")
	b.version("100")
	c.linkTo("a", "b", "c")
	long := b.cmd("--cores", "1", "sh", "-c", "while [ ! -f go ]; do sleep 0.2; done")
	long.Start()
	b.until("running", 5*time.Second, func() bool { return len(b.state().Running) == 1 })
	z.until("c ve a b", 20*time.Second, func() bool { return z.relaunched("b").State == "other_version" })
	n, m := a.panel(), z.panel()
	n.fine("POST", "/machines/"+n.key("b")+"/update", nil, nil)
	b.until("it has the program and waits", 10*time.Second, func() bool { return strings.Contains(b.log(), "update ready") })
	q := b.panel()
	q.fine("POST", "/machines/"+q.key("a")+"/update", nil, nil) // with the same one: already on it
	time.Sleep(500 * time.Millisecond)
	if v := b.relaunched("a").Notice; strings.Contains(v, "could not update") || strings.Contains(v, "another machine") {
		t.Errorf("b says of a: %q", v)
	}
	m.fine("POST", "/machines/"+m.key("b")+"/update", nil, nil)
	z.until("c gets an answer", 10*time.Second, func() bool { return strings.Contains(z.relaunched("b").Notice, "it is already updating") })
	b.write(filepath.Join(b.dir, "go"), "")
	long.Wait()
	z.until("and when it ends, it is up to date", 30*time.Second, func() bool { return z.relaunched("b").State == "online" && z.relaunched("b").Notice == "" })
	if v := b.carries(); !strings.HasSuffix(v, "+200") {
		t.Errorf("b has %s", v)
	}
}

// A typo in config.toml does not give the others back their earlier settings on restarting.
func TestTypoOnRestart(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b")
	c.linkTo("a", "b")
	a, b := c.eq["a"], c.eq["b"]
	value := func(e *pc) string { return strings.TrimSpace(e.trun("config", "get", "admission.admit_spacing_s").out) }
	a.trun("config", "set", "admission.admit_spacing_s", "1.5")
	b.until("it reaches b", 8*time.Second, func() bool { return value(b) == "1.5" })
	b.write(filepath.Join(b.home, "config.toml"), "[admission\ntypo")
	b.shutDown()
	a.until("a sees that it is not there", 10*time.Second, func() bool { return a.relaunched("b").State == "down" })
	b.trun("status")
	a.until("it comes back", 20*time.Second, func() bool { return a.relaunched("b").State == "online" })
	time.Sleep(time.Second)
	if value(a) != "1.5" {
		t.Errorf("b's typo has taken everyone back to the old settings: %s", value(a))
	}
}

// CA-22: with running jobs, they are named and cut off, and the copies are deleted if asked to.
func TestUnlinkWithJobs(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b", "c")
	q := t.TempDir()
	a.project("web", map[string]string{"pytest.sh": slow(q, "a")})
	copies := func(e *pc) int { r, _ := filepath.Glob(filepath.Join(e.home, "work", "*", "web*")); return len(r) }
	runs := func() *exec.Cmd { x := a.en("web", "pytest"); x.Start(); return x }
	for _, y := range []struct{ peer, erase string }{{"b", "y"}, {"c", "n"}} {
		e := c.eq[y.peer]
		x := runs()
		ps := notedOnes(a.bench, filepath.Join(q, y.peer))
		a.until("a knows it runs there", 5*time.Second, func() bool { return strings.Contains(a.trun("status").out, "· "+y.peer+" ·") })
		if copies(e) != 1 {
			t.Errorf("%s should have a copy", y.peer)
		}
		code, s := a.terminal("unlink", y.peer).waits("copies of your code", y.erase+"\n").waits("Continue?", "y\n").end()
		if code != 0 {
			t.Errorf("%d", code)
		}
		contains(t, s, "1 job running that will be cut off: pytest from web", "Unlinked")
		dead(a.bench, 12*time.Second, ps)
		if y.peer == "b" { // it is relaunched on c: it is cut off here to start over
			x.Process.Signal(os.Interrupt)
			x.Wait()
			os.Remove(filepath.Join(q, "c"))
			e.until("without copies", 8*time.Second, func() bool { return copies(e) == 0 })
			continue
		}
		x.Wait() // no other one is left: it ends here
		if n := x.ProcessState.ExitCode(); n != 0 {
			t.Errorf("launched again here, it exits %d", n)
		}
		if copies(e) != 1 {
			t.Error("deleting the copy was not asked for")
		}
	}
}

// What is waiting for a person is said when a job ends, and an agent cannot remove it.
func TestNoticeAfterAJob(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b")
	a, b := c.eq["a"], c.eq["b"]
	b.trun("status")
	x := a.terminal("link").waits("Enter to continue", "\r").waits("Link them?", "y\n")
	b.until("the request arrives", 10*time.Second, func() bool { return strings.Contains(b.trun("status").out, "wants to link") })
	_, s := b.terminal("sh", "-c", "exit 0").end()
	contains(t, s, "exit 0", "wants to link")
	if r := b.trun("sh", "-c", "exit 0"); strings.Contains(r.err, "wants to link") {
		t.Errorf("an agent is not told: %s", r.err)
	}
	s = b.trun("status", "--json").out
	m := regexp.MustCompile(`"id": "([^"]+)"`).FindStringSubmatch(s)
	if m == nil {
		t.Fatalf("without a notice on %s", s)
	}
	for _, x := range []string{`"action":"close_notice","body":{"id":"` + m[1] + `"}`, `"action":"answer","body":{"id":"` + m[1] + `","yes":true}`, `"action":"prune"`} {
		for _, first := range []string{`{"v":2,"t":"action",`, `{"t":"accion",`} { // the second, an earlier client
			k, err := net.Dial("unix", filepath.Join(b.home, "trun.sock"))
			if err != nil {
				t.Fatal(err)
			}
			fmt.Fprintln(k, first+x+`}`)
			k.SetReadDeadline(time.Now().Add(2 * time.Second))
			o := make([]byte, 4096)
			n, _ := k.Read(o)
			k.Close()
			if !strings.Contains(string(o[:n]), "only a person can do this") {
				t.Errorf("%s%s without a person: %s", first, x, o[:n])
			}
		}
	}
	contains(t, b.trun("status").out, "wants to link")
	x.c.Process.Kill()
}
