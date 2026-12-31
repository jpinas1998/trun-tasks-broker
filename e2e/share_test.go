package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"trun/core/system"
)

// Who waits for whom (docs/specs/0006, R-5, R-6, R-13 and R-17, and 0016, R-1 to R-3), with the real
// binary.

// stays is a script that notes down that it starts, and stays until go is there.
func stays(q string) string {
	return "echo in >> " + q + "/in; while [ ! -e " + q + "/go ]; do sleep 0.05; done\n" + passes
}

// CA-1, CA-2, CA-5 and CA-19 (0006), and CA-1 to CA-4 and CA-13 (0016).
func TestAtOnce(t *testing.T) {
	t.Parallel()
	e, q := overlapping(t), t.TempDir()
	files := map[string]string{"manage.py": ""}
	for _, p := range []string{"python", "make", "npm", "playwright", "flutter"} {
		e.program(p, "exec sh ./"+p+`.sh "$@"`)
	}
	for _, p := range []string{"python", "make", "npm", "playwright", "flutter", "vitest", "vite", "tsc", "pytest", "node"} {
		files[p+".sh"] = stays(q)
	}
	e.clones(files, "one", "two", "three", "linked")
	e.write(filepath.Join(e.dir, "one", "node_modules/x"), "")
	if err := os.Symlink(filepath.Join(e.dir, "one", "node_modules"), filepath.Join(e.dir, "linked", "node_modules")); err != nil {
		t.Fatal(err)
	}
	make := func(folder, target string) []string { return []string{folder, "make", target} }
	for _, c := range []together{
		{what: "three Vitest", jobs: [][]string{{"one", "vitest", "run"}, {"two", "vitest", "run"}, {"three", "vitest", "run"}}, in: 3},
		{what: "two Django and a Vitest", jobs: [][]string{{"one", "python", "manage.py", "test"}, {"two", "vitest", "run"}, {"three", "python", "manage.py", "test"}}, in: 2,
			reason: "both use the database of shop"},
		{what: "two scripts and a build", jobs: [][]string{make("one", "test"), make("two", "test"), {"three", "vite", "build"}}, in: 3},
		{what: "a script, a Django and a Playwright", jobs: [][]string{make("one", "test"), {"two", "python", "manage.py", "migrate"}, {"three", "playwright", "test"}}, in: 3},
		{what: "a migration and a pytest with a database", jobs: [][]string{{"one", "python", "manage.py", "migrate"}, {"two", "DATABASE_URL=postgres://x", "pytest"}}, in: 1,
			reason: "both use the database of shop"},
		{what: "two Playwright", jobs: [][]string{{"one", "playwright", "test"}, {"two", "playwright", "test"}}, in: 1, reason: "both use the browser of shop"},
		{what: "two on a device", jobs: [][]string{{"one", "flutter", "test", "-d", "x"}, {"two", "flutter", "test", "-d", "x"}}, in: 1, reason: "both use the device of shop"},
		{what: "two installations", jobs: [][]string{{"one", "npm", "ci"}, {"two", "npm", "ci"}}, in: 1, reason: "both use the dependencies of shop"},
		{what: "an installation and who links to it", jobs: [][]string{{"one", "npm", "ci"}, make("linked", "test")}, in: 1, reason: "one of the two installs the dependencies they share"},
		{what: "and the other way round", jobs: [][]string{make("linked", "test"), {"one", "npm", "ci"}}, in: 1, reason: "one of the two installs the dependencies they share"},
		{what: "one folder", jobs: [][]string{make("one", "test"), {"one", "pytest"}, {"one", "tsc", "--noEmit"}, {"one", "python", "-m", "unittest"}, make("one", "lint")}, in: 5},
		{what: "the same script twice in it", jobs: [][]string{make("one", "test"), make("one", "test")}, in: 1, reason: "the same command is already running in this folder"},
		{what: "two that leave the same", jobs: [][]string{{"one", "vitest", "run", "--coverage"}, {"one", "vitest", "run", "--coverage"}}, in: 1,
			reason: "both write coverage/"},
		{what: "a build of that folder", jobs: [][]string{make("one", "test"), {"one", "vite", "build"}}, in: 1, reason: "one of the two needs their folder for itself"},
		{what: "what config.toml says of a project", jobs: [][]string{{"one", "python", "manage.py", "test"}, {"two", "python", "manage.py", "test"}}, in: 2, before: func() {
			f := filepath.Join(e.home, "config.toml")
			e.write(f, reads(f)+"\n[project.\"acme/shop\".uses]\ndjango = []\n")
		}},
		{what: "a project whose scripts use anything", jobs: [][]string{{"one", "python", "manage.py", "test"}, make("two", "test")}, in: 1, reason: "both use what is common in shop", before: func() {
			f := filepath.Join(e.home, "config.toml")
			e.write(f, strings.Replace(reads(f), "django = []\n", "script = [\"common\"]\n", 1))
		}},
		{what: "what the repository says goes first", jobs: [][]string{{"one", "python", "manage.py", "test"}, {"two", "python", "manage.py", "test"}}, in: 1, reason: "both use db", before: func() {
			for _, d := range []string{"one", "two"} {
				e.write(filepath.Join(e.dir, d, ".trun.toml"), "[uses]\ndjango = [\"db\"]\n")
			}
		}},
	} {
		c.check(e, q, "--cores", "1")
	}
}

// together are some jobs that are launched one after the other, and how many of them run at once.
type together struct {
	what   string
	before func()
	jobs   [][]string // folder and command
	in     int        // how many run at once
	reason string
}

// check launches them, with a file go in q for them to end.
func (c together) check(e *pc, q string, options ...string) {
	t := e.t
	t.Helper()
	os.Remove(q + "/go")
	os.Remove(q + "/in")
	if c.before != nil {
		c.before()
	}
	var ls []*launched
	for i, j := range c.jobs {
		ls = append(ls, e.starts(e.en(j[0], append(slices.Clone(options), j[1:]...)...)))
		e.until(c.what+": it arrives", 10*time.Second, func() bool { s := e.state(); return len(s.Running)+len(s.Queue) == i+1 })
	}
	e.until(c.what+": they are where they should", 10*time.Second, func() bool {
		s := e.state()
		return len(s.Running) == c.in && len(s.Queue) == len(c.jobs)-c.in && strings.Count(reads(q+"/in"), "in") == c.in
	})
	if c.reason != "" {
		contains(t, e.state().Queue[0].Reason, c.reason)
	}
	e.write(q+"/go", "")
	for _, l := range ls {
		l.ends(t).es(t, c.what, 0, "1 passed")
	}
}

// CA-16 (0006): with little memory left, only one that runs alone gets in.
func TestLittleMemory(t *testing.T) {
	t.Parallel()
	if total, used := system.Memory(); total <= 0 || float64(total-used) > 0.85*float64(total) {
		t.Skip("this machine has almost all of its memory free")
	}
	b := newOne(t, "[admission]\ncpu_high = 100\ncpu_low = 100\nadmit_spacing_s = 0\nbudget = 4\nfree_ram_pct = 90\n")
	b.trun("true")
	end := b.holds("one", "--cores", "1")
	x := b.en("two", "--cores", "1", "true")
	x.Start()
	b.queued(1)
	contains(t, b.state().Queue[0].Reason, "memory")
	end()
	if x.Wait(); x.ProcessState.ExitCode() != 0 {
		t.Errorf("exit %d", x.ProcessState.ExitCode())
	}
}

// CA-7 (0006): a job from another machine keeps its turn there, even if others that use the same
// keep arriving.
func TestRemoteTurn(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	b, q := c.eq["b"], t.TempDir()
	for _, e := range c.eq {
		for i := range 5 {
			d := e.project(fmt.Sprintf("p%d", i), map[string]string{
				".trun.toml": "[uses]\npytest = [\"db\"]\nscript = [\"db\"]\n[profile.script]\noutputs = []\n",
				"pytest.sh":  "echo $1 >> " + q + "/order; while [ ! -e " + q + "/go ]; do sleep 0.05; done; sleep 0.3\n" + passes,
				"x.sh":       "echo script >> ../../../../../../../../../../../../.." + q + "/order\n"})
			e.git(d, "remote", "add", "origin", "https://github.com/acme/db.git")
		}
	}
	var ls []*launched
	first := func(i int) {
		ls = append(ls, b.starts(b.en(fmt.Sprintf("p%d", i), "--local", "--cores", "1", "pytest", fmt.Sprint(i))))
	}
	first(0)
	b.runs("the first one", q+"/order")
	first(1)
	b.queued(1)
	script := a.starts(a.en("p0", "--host", "b", "--cores", "1", "sh", "x.sh"))
	a.queued(1)
	time.Sleep(time.Second) // it asks b for room, which notes down its turn
	for i := 2; i < 5; i++ {
		first(i)
		b.queued(i)
	}
	b.write(q+"/go", "")
	script.ends(t).es(t, "the script", 0, "on b", "!on a ")
	for _, l := range ls {
		l.ends(t).es(t, "the others", 0)
	}
	if s := strings.Fields(reads(q + "/order")); strings.Join(s, " ") != "0 1 script 2 3 4" {
		t.Errorf("order: %v", s)
	}
}

// CA-4 (0006): a variable of the machine where it runs makes a test use its database there.
func TestRemoteUses(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	b, q := c.eq["b"], t.TempDir()
	a.clones(map[string]string{"pytest.sh": stays(q)}, "one", "two")
	for _, f := range []string{".profile", ".zshrc"} {
		p := filepath.Join(b.ts, "home", f)
		b.write(p, reads(p)+"export TEST_USE_POSTGRES=1\n")
	}
	b.trun("config", "set", "admission.admit_spacing_s", "0") // it also rereads the environment
	time.Sleep(2 * time.Second)
	one := a.starts(a.en("one", "--host", "b", "--cores", "1", "pytest"))
	a.runs("the first one", q+"/in")
	two := a.starts(a.en("two", "--host", "b", "--cores", "1", "pytest"))
	a.until("the second one waits", 10*time.Second, func() bool {
		s := a.state()
		return len(s.Queue) == 1 && strings.Contains(s.Queue[0].Reason, "both use the database of shop")
	})
	a.write(q+"/go", "")
	one.ends(t).es(t, "the first one", 0, "b over local Wi-Fi")
	two.ends(t).es(t, "the second one", 0, "b over local Wi-Fi")
}
