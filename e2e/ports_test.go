package e2e

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The ports a command opens (docs/specs/0016, R-6 to R-8), with real ones.

// listen is a command that opens a port, says so if it is taken, and goes on all the same until the
// file E2E_GO is there. It notes down in E2E_IN that it is running.
func listen(port string) {
	if l, err := net.Listen("tcp", "127.0.0.1:"+port); err != nil {
		fmt.Println(err)
	} else {
		defer l.Close()
	}
	f, err := os.OpenFile(os.Getenv("E2E_IN"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		panic(err)
	}
	fmt.Fprintln(f, "in")
	f.Close()
	for t0 := time.Now(); time.Since(t0) < time.Minute; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(os.Getenv("E2E_GO")); err == nil {
			return
		}
	}
	os.Exit(1)
}

// fixedPort is one that is free and that the system does not give at random.
func fixedPort(t *testing.T) string {
	t.Helper()
	for range 100 {
		p := fmt.Sprint(12000 + rand.IntN(18000))
		if l, err := net.Listen("tcp", "127.0.0.1:"+p); err == nil {
			l.Close()
			return p
		}
	}
	t.Fatal("there is no free port")
	return ""
}

// servers prepares a machine whose scripts open a port: the one of $PORT or, without it, p.
func servers(t *testing.T, p string) (e *pc, q string) {
	t.Helper()
	e, q = overlapping(t), t.TempDir()
	me, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s := fmt.Sprintf("E2E_LISTEN=${PORT:-%s} E2E_IN=%s/in E2E_GO=%s/go exec %s\n", p, q, q, me)
	files := map[string]string{"srv.sh": s, "other.sh": "true\n" + s}
	e.clones(files, "one", "two")
	e.git(e.project("api", files), "remote", "add", "origin", "https://github.com/acme/api.git")
	return e, q
}

// opens are the ports trun knows of a command.
func (e *pc) opens(dir string, args ...string) (ns []int) {
	e.t.Helper()
	r := e.launches(dir, append([]string{"--dry-run", "--json"}, args...)...)
	for l := range strings.Lines(r.err) {
		var x struct{ Ports []int }
		if json.Unmarshal([]byte(l), &x) == nil && len(x.Ports) > 0 {
			ns = x.Ports
		}
	}
	return ns
}

// serve launches some commands, waits until they are all running and, once they have been looked at,
// lets them end.
func (e *pc) serve(q string, jobs ...[]string) (rs []output) {
	e.t.Helper()
	os.Remove(q + "/in")
	os.Remove(q + "/go")
	var ls []*launched
	for i, j := range jobs {
		ls = append(ls, e.starts(e.en(j[0], append([]string{"--cores", "1"}, j[1:]...)...)))
		e.until(fmt.Sprintf("%v runs", j), 10*time.Second, func() bool { return strings.Count(reads(q+"/in"), "in") == i+1 })
	}
	time.Sleep(2500 * time.Millisecond) // the first look is a second after it starts
	e.write(q+"/go", "")
	for _, l := range ls {
		r := l.ends(e.t)
		r.es(e.t, "it passes", 0)
		rs = append(rs, r)
	}
	return rs
}

// wait launches two, and the second one waits for the port of the first.
func (e *pc) wait(q, port string, first, second []string) {
	e.t.Helper()
	os.Remove(q + "/in")
	os.Remove(q + "/go")
	a := e.starts(e.en(first[0], append([]string{"--cores", "1"}, first[1:]...)...))
	e.runs("the first one", q+"/in")
	b := e.starts(e.en(second[0], append([]string{"--cores", "1"}, second[1:]...)...))
	e.until("the second one waits", 10*time.Second, func() bool { return len(e.state().Queue) == 1 })
	contains(e.t, e.state().Queue[0].Reason, "both open port "+port)
	if (first[0] == "api") != (second[0] == "api") { // of another project, it says of which
		contains(e.t, e.state().Queue[0].Reason, " of shop on ")
	}
	e.launches(second[0], append([]string{"--dry-run"}, second[1:]...)...).es(e.t, "what it would do", 0, "both open port "+port, "trun does not know this command", "it waits for whatever opens port "+port)
	e.write(q+"/go", "")
	a.ends(e.t).es(e.t, "the first one", 0, "!address already in use")
	b.ends(e.t).es(e.t, "the second one", 0, "!address already in use")
}

// CA-7 (0016): it is learnt from the first run, and holds for other folders, commands and projects.
func TestPorts(t *testing.T) {
	t.Parallel()
	p := fixedPort(t)
	e, q := servers(t, p)
	e.serve(q, []string{"one", "sh", "srv.sh"})
	e.serve(q, []string{"api", "sh", "other.sh"})
	if got := e.opens("two", "sh", "srv.sh"); fmt.Sprint(got) != "["+p+"]" {
		t.Fatalf("it knows %v", got)
	}
	e.wait(q, p, []string{"one", "sh", "srv.sh"}, []string{"two", "sh", "srv.sh"})
	e.wait(q, p, []string{"one", "sh", "srv.sh"}, []string{"api", "sh", "other.sh"})
	e.shutDown() // it is still known
	e.wait(q, p, []string{"one", "sh", "srv.sh"}, []string{"two", "sh", "srv.sh"})
	for _, d := range []string{"one", "two"} {
		e.write(filepath.Join(e.dir, d, ".trun.toml"), "[uses]\nscript = []\n")
	}
	e.serve(q, []string{"one", "sh", "srv.sh"}, []string{"two", "sh", "srv.sh"})
}

// CA-7 (0016): a command that changes port waits for nobody from its third run on.
func TestPortsThatChange(t *testing.T) {
	t.Parallel()
	a, b := "PORT="+fixedPort(t), "PORT="+fixedPort(t)
	e, q := servers(t, "0")
	e.serve(q, []string{"one", a, "sh", "srv.sh"})
	e.serve(q, []string{"two", b, "sh", "srv.sh"})
	for _, r := range e.serve(q, []string{"one", a, "sh", "srv.sh"}, []string{"two", b, "sh", "srv.sh"}) {
		r.es(t, "at once", 0, "!address already in use")
	}
	// With one the system gives each time, from the first.
	e, q = servers(t, "0")
	for range 2 {
		e.serve(q, []string{"one", "sh", "srv.sh"}, []string{"two", "sh", "srv.sh"})
	}
	if got := e.opens("one", "sh", "srv.sh"); len(got) != 0 {
		t.Errorf("it knows %v", got)
	}
}

// CA-8 (0016): the first time nobody knows it. The one that could not open it passes, says so, and
// from then on they wait for each other.
func TestPortsClash(t *testing.T) {
	t.Parallel()
	for name, second := range map[string][]string{"the same command": {"two", "sh", "srv.sh"}, "another one": {"two", "sh", "other.sh"}, "another project": {"api", "sh", "other.sh"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := fixedPort(t)
			e, q := servers(t, p)
			first := []string{"one", "sh", "srv.sh"}
			rs := e.serve(q, first, second)
			rs[0].es(t, "the one that has it", 0, "!in use")
			rs[1].es(t, "the one that could not", 0, "address already in use", "ts output speaks of a port in use", "If it can run twice, to check it: trun ")
			if got := e.opens(second[0], second[1:]...); !strings.Contains(fmt.Sprint(got), p) {
				t.Fatalf("it knows %v", got)
			}
			e.wait(q, p, first, second)
		})
	}
}

// 0016, R-6: the ports of a job from another machine are of the one where it runs.
func TestRemotePorts(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	b, q, p := c.eq["b"], t.TempDir(), fixedPort(t)
	me, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	a.clones(map[string]string{".trun.toml": "[profile.script]\noutputs = []\n",
		"srv.sh": fmt.Sprintf("E2E_LISTEN=%s E2E_IN=../../../../../../../../../../../../..%s/in E2E_GO=../../../../../../../../../../../../..%s/go exec ../../../../../../../../../../../../..%s\n", p, q, q, me)}, "one", "two")
	b.trun("config", "set", "admission.admit_spacing_s", "0")
	there := []string{"--host", "b", "sh", "srv.sh"}
	a.serve(q, append([]string{"one"}, there...))
	os.Remove(q + "/in")
	os.Remove(q + "/go")
	one := a.starts(a.en("one", append([]string{"--cores", "1"}, there...)...))
	a.runs("the first one", q+"/in")
	two := a.starts(a.en("two", append([]string{"--cores", "1"}, there...)...))
	a.until("the second one waits there", 10*time.Second, func() bool {
		s := a.state()
		return len(s.Queue) == 1 && strings.Contains(s.Queue[0].Reason, "both open port "+p)
	})
	a.write(q+"/go", "")
	one.ends(t).es(t, "the first one", 0, "!in use")
	two.ends(t).es(t, "the second one", 0, "!in use")
}
