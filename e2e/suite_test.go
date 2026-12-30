package e2e

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	pytests "trun/core/runners/pytest/real"
)

// A test suite that two machines share (docs/specs/0015-share-a-suite.md), with a real pytest. MACHINE says
// where each test runs, and each one leaves its name in a file.

// shared is a project with a suite of 24 files, on two machines.
type shared struct {
	c    *homeDir
	a, b *pc
	d    string // the project, in the folder of a
	q    string // where the tests leave their names
}

const suiteFiles = 24

// ofFile is a test file with two tests. Where the main run is, the ones from the eighth file on wait for
// the helper: how long it takes to come depends on how busy the machine of the tests is.
func ofFile(q, body string) string {
	return `import os, time
q = '` + q + `'
where = os.environ['MACHINE']
first = open(q + '/first').read() if os.path.exists(q + '/first') else where
if where != first:
    open(q + '/joined', 'w').close()

def ran(n):
    name, t0 = os.path.basename(__file__), time.time()
    while name >= 'test_08' and os.path.exists(q + '/first') and not os.path.exists(q + '/joined') and time.time() < t0 + 30:
        time.sleep(0.05)
    time.sleep(0.2)
    with open(q + '/ran', 'a') as f:
        f.write(where + ' ' + name + ' ' + n + '\n')

` + body + `
def test_one():
    ran('one')

def test_two():
    ran('two')
`
}

// shares prepares it. more replaces or adds files; with a nil, there is none. first is where the main run goes.
func shares(t *testing.T, first string, more func(q string) map[string]string) *shared {
	t.Helper()
	python := pytests.Python(t)
	c, a := sharing(t, "a", "b")
	s := &shared{c: c, a: a, b: c.eq["b"], d: "p", q: t.TempDir()}
	files := map[string]string{"pytest.ini": "[pytest]\ntestpaths = t\n", ".gitignore": "__pycache__\n.pytest_cache\n"}
	for i := range suiteFiles {
		files[fmt.Sprintf("t/test_%02d.py", i)] = ofFile(s.q, "")
	}
	if more != nil {
		maps.Copy(files, more(s.q))
	}
	for _, e := range c.eq {
		e.program("pytest", "exec "+python+` -m pytest -p no:cacheprovider "$@"`)
		e.env = append(e.env, "TRUN_TEST_SUITE=0.5")
		e.trun("config", "set", "os.mac_policy", "none") // in the background, with the rest of the tests at once, it takes seconds
	}
	if first == "a" {
		a.order("a", "b")
	}
	a.project("p", files)
	for _, n := range []string{"a", "b"} { // the runner has to have passed on both
		a.launches(s.d, "--host", n, "pytest", "-q", "t/test_00.py").es(t, "a file on "+n, 0, "2 passed")
	}
	if first == "b" {
		a.launches(s.d, "--host", "b", "--whole", "pytest", "-n", "2").es(t, "whole on b", 0)
	}
	s.waits(first)
	return s
}

// waits makes the main run, which is on first, wait for its helper. Empty, there will be none.
func (s *shared) waits(first string) {
	for _, f := range []string{"/ran", "/first", "/joined"} {
		os.Remove(s.q + f)
	}
	if first != "" {
		s.a.write(s.q+"/first", first)
	}
}

// ran are the tests that each machine has run, with the name of the file and of the test.
func (s *shared) ran() (r map[string][]string) {
	r = map[string][]string{}
	for _, l := range strings.Split(strings.TrimSpace(reads(s.q+"/ran")), "\n") {
		if where, n, ok := strings.Cut(l, " "); ok {
			r[where] = append(r[where], n)
		}
	}
	return r
}

// once checks that each test ran exactly once, and on both machines.
func (s *shared) once(t *testing.T) {
	t.Helper()
	r := s.ran()
	all := slices.Sorted(slices.Values(slices.Concat(r["a"], r["b"])))
	if len(all) != 2*suiteFiles || len(slices.Compact(all)) != 2*suiteFiles || len(r["a"]) == 0 || len(r["b"]) == 0 {
		t.Errorf("%d tests, a %d and b %d", len(all), len(r["a"]), len(r["b"]))
	}
}

// from gives the files from the n-th on another body: both machines get to some of them.
func from(n int, q, body string) map[string]string {
	r := map[string]string{}
	for i := n; i < suiteFiles; i++ {
		r[fmt.Sprintf("t/test_%02d.py", i)] = ofFile(q, body)
	}
	return r
}

// failed shows what happened, if the test has failed.
func (s *shared) failed(t *testing.T, r output) {
	if t.Failed() {
		t.Logf("--- err\n%s--- ran\n%s", r.err, reads(s.q+"/ran"))
	}
}

// CA-1, CA-2 and CA-21: the main run here and the helper on another machine, and the other way round.
func TestSuiteShared(t *testing.T) {
	t.Parallel()
	for _, first := range []string{"a", "b"} {
		t.Run("on "+first, func(t *testing.T) {
			t.Parallel()
			s := shares(t, first, func(q string) map[string]string {
				return map[string]string{
					// CA-21: it sums up the tests, and says that it does not matter.
					".trun.toml":   "[profile.test]\nshare = true\n",
					"conftest.py":  "def pytest_sessionfinish():\n    pass\n",
					"shop.py":      "price = 3\n",
					"t/test_01.py": "import shop\n" + ofFile(q, "def test_price():\n    assert shop.price == 3\n"),
					"t/test_05.py": "import sys, types\nsys.modules['shop'] = types.ModuleType('shop')\n" + ofFile(q, ""),
				}
			})
			x := s.a.en(s.d, "pytest", "-n", "2")
			x.Env = append(x.Env, "CLAUDECODE=1")
			l := s.a.starts(x)
			other := map[string]string{"a": "b", "b": "a"}[first]
			s.b.until("b sees one job on both", time.Minute, func() bool {
				return strings.Contains(s.b.trun("status").out, "2 cores, and 2 cores on "+other+" · pytest -n 2")
			})
			r := l.ends(t)
			r.es(t, "shared", 0, "49 passed on 2 machines: ", " helps with it", "0 failed", "!NO_TESTS")
			s.once(t)
			id := s.last(t)
			log := s.a.trun("logs", id).out
			contains(t, log, "ran, which is not in the output of the job")
			if n := strings.Count(r.out, "test session starts"); n != 1 || strings.Count(log, "test session starts") != 2 {
				t.Errorf("%d outputs, and %d in trun logs", n, strings.Count(log, "test session starts"))
			}
			s.failed(t, r)
		})
	}
}

// last is the number of the last job.
func (s *shared) last(t *testing.T) string {
	t.Helper()
	var js struct {
		Recent []struct {
			ID   int
			Help *struct{ Machine string }
		} `json:"recent"`
	}
	if err := json.Unmarshal([]byte(s.a.trun("status", "--json").out), &js); err != nil || len(js.Recent) == 0 {
		t.Fatalf("there is no last job: %v", err)
	}
	if js.Recent[0].Help == nil {
		t.Error("the history does not say who helped")
	}
	return fmt.Sprint(js.Recent[0].ID)
}

// asked are the lines of the log of a that say that a machine was asked for help.
func (s *shared) asked() string {
	return strings.Join(regexp.MustCompile(`(?m)^.*(helps, with|has no help).*$`).FindAllString(reads(s.a.home+"/daemon.log"), -1), "\n")
}

// CA-3, CA-12 and CA-21: a suite that is not shared, because of what it carries or because somebody said so.
func TestSuiteWhole(t *testing.T) {
	t.Parallel()
	ownHook := map[string]string{"conftest.py": "def pytest_sessionfinish():\n    pass\n"}
	const says = "because of pytest_sessionfinish in conftest.py. If it does not matter"
	for what, c := range map[string]struct {
		files map[string]string
		vars  []string
		args  []string
		set   bool
		first string
		says  string
	}{
		"it stops before the end":        {args: []string{"pytest", "-n", "2", "-x"}},
		"PYTEST_ADDOPTS writes a report": {vars: []string{"PYTEST_ADDOPTS=--junitxml=/dev/null"}},
		"the project has its own way":    {files: ownHook, says: says},
		"and it runs on the other one":   {files: ownHook, first: "b", says: says},
		"--whole":                        {args: []string{"--whole", "pytest", "-n", "2"}},
		"share = false":                  {files: map[string]string{".trun.toml": "[profile.test]\nshare = false\n"}},
		"share_suites = false":           {set: true},
		"share = true and its own loop":  {files: map[string]string{".trun.toml": "[profile.test]\nshare = true\n", "conftest.py": "def pytest_runtest_protocol():\n    pass\n"}},
		"a single process":               {args: []string{"pytest"}},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			first, other := cmp.Or(c.first, "a"), "b"
			if first == "b" {
				other = "a"
			}
			s := shares(t, first, func(string) map[string]string { return c.files })
			s.waits("")
			if c.set {
				s.a.trun("config", "set", "admission.share_suites", "false").es(t, "it is switched off", 0)
			}
			args := c.args
			if args == nil {
				args = []string{"pytest", "-n", "2"}
			}
			x := s.a.en(s.d, args...)
			x.Env = append(x.Env, c.vars...)
			r := runCmd(x)
			r.es(t, "whole", 0, "48 passed", "!on 2 machines", c.says)
			if n, asked := len(s.ran()[other]), s.asked(); n != 0 || asked != "" {
				t.Errorf("%s runs %d tests, and it was asked: %q", other, n, asked)
			}
			s.failed(t, r)
		})
	}
}

// CA-5 to CA-8, CA-11, CA-17 and CA-18: what the helper does counts only if it is beyond doubt.
func TestSuiteDoubts(t *testing.T) {
	t.Parallel()
	onB := func(s string) string { return "if where == 'b':\n    " + s + "\n" }
	for what, c := range map[string]struct {
		body  string // of the files from the eighth on
		files map[string]string
		first string // where the main run goes; a if it does not say
		code  int
		says  []string
		cuts  bool // b is cut off once it has begun one
	}{
		"it fails there": {body: "def test_there():\n    assert where != 'b'\n",
			says: []string{"64 passed", "On b it failed t/test_", "for a day b does not get"}},
		"it fails on both": {body: "def test_always():\n    assert where == 'c'\n", code: 1,
			says: []string{"48 passed", "16 failed", "FAILED t/test_08.py::test_always"}},
		"it skips there what runs here": {body: "import pytest\n\n@pytest.mark.skipif(where == 'b', reason='x')\ndef test_skips():\n    pass\n",
			says: []string{"64 passed", "0 skipped", "run again on a"}},
		"it has other tests there": {body: "import pytest\n\n@pytest.mark.parametrize('x', range(2 if where == 'b' else 1))\ndef test_some(x):\n    pass\n",
			says: []string{"64 passed", "0 failed"}},
		"it hangs there": {body: onB("ran = lambda n: (open(q + '/hangs', 'w').close(), time.sleep(600))"),
			says: []string{"48 passed", "run again on a"}},
		"it is cut off halfway": {body: onB("ran = lambda n: (open(q + '/hangs', 'w').close(), time.sleep(600))"), cuts: true,
			says: []string{"48 passed", "run again on a"}},
		"it is killed halfway": {body: "import signal\n" + onB("ran = lambda n: (time.sleep(0.3), os.kill(os.getppid(), signal.SIGKILL))"),
			says: []string{"48 passed", "run again on a"}},
		"it ends in red with everything passed": {files: map[string]string{"conftest.py": "import atexit, os, sys\nif os.environ['MACHINE'] == 'b' and '-n' in sys.argv and 'PYTEST_XDIST_WORKER' not in os.environ:\n    atexit.register(os._exit, 3)\n"},
			says: []string{"48 passed", "run again on a"}},
		"a file breaks what the session tears down": {body: "def test_breaks():\n    os.environ['BROKEN'] = 'yes'\n", code: 1,
			files: map[string]string{"conftest.py": "import os, pytest\n\n@pytest.fixture(scope='session', autouse=True)\ndef clean():\n    yield\n    assert 'BROKEN' not in os.environ\n"},
			says:  []string{" failed"}},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			s := shares(t, "a", func(q string) map[string]string {
				r := map[string]string{}
				if c.body != "" {
					r = from(8, q, c.body)
				}
				maps.Copy(r, c.files)
				return r
			})
			x := s.a.en(s.d, "pytest", "-n", "2")
			x.Env = append(x.Env, "CLAUDECODE=1")
			l := s.a.starts(x)
			if c.cuts {
				s.a.until("b has begun one", time.Minute, func() bool { return exists(s.q + "/hangs") })
				s.c.eq["b"].wifi.cut()
			}
			r := l.ends(t)
			r.es(t, "shared", c.code, append(c.says, " helps with it")...)
			if ran := s.ran(); len(slices.Compact(slices.Sorted(slices.Values(slices.Concat(ran["a"], ran["b"]))))) != 2*suiteFiles {
				t.Errorf("not all of them have run")
			}
			s.failed(t, r)
		})
	}
}

// CA-6 and CA-7, once something is known of the files: one that failed on b is not given to it, and what a
// file skips on b counts only if it is what it skips on a.
func TestSuiteLearns(t *testing.T) {
	t.Parallel()
	skips := func(who, n string) string {
		return "@pytest.mark.skipif(" + who + ", reason='x')\ndef test_" + n + "():\n    pass\n\n"
	}
	for what, c := range map[string]struct {
		body string
		says []string
	}{
		"what fails there":       {"def test_there():\n    assert where != 'b'\n", []string{"64 passed"}},
		"the same skips":         {"import pytest\n\n" + skips("True", "x"), []string{"48 passed on 2 machines", "16 skipped", "!run again on a", "!On b"}},
		"each one skips another": {"import pytest\n\n" + skips("where == 'a'", "x") + skips("where == 'b'", "y"), []string{"64 passed", "16 skipped", "run again on a"}},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			s := shares(t, "a", func(q string) map[string]string { return from(8, q, c.body) })
			before := s.a.agent(s.d, "pytest", "-n", "2")
			before.es(t, "the first time", 0, "[trun] ⟲ ")
			s.waits("a")
			r := s.a.agent(s.d, "pytest", "-n", "2")
			r.es(t, "the second time", 0, c.says...)
			_, said, _ := strings.Cut(before.err, "On b it failed ")
			for _, n := range regexp.MustCompile(`test_\d+\.py`).FindAllString(said, -1) {
				if slices.ContainsFunc(s.ran()["b"], func(x string) bool { return strings.HasPrefix(x, n) }) {
					t.Errorf("b gets %s again", n)
				}
			}
			s.failed(t, r)
		})
	}
}

// CA-9 and CA-20: the code changes while the suite runs.
func TestSuiteChanges(t *testing.T) {
	t.Parallel()
	for what, c := range map[string]struct {
		first, body string
		code        int
		says        []string
		a, b        int // the tests that each one has run
	}{
		"with the helper in the folder itself": {"b", "if where != first:\n    open('new.txt', 'w').close()\n", 0,
			[]string{"48 passed", "!on 2 machines", "run again on b", "!The code changed"}, -1, 48},
		"with something pending": {"a", "def test_there():\n    if where == 'a' and 'b test' in open(q + '/ran').read():\n        open('new.txt', 'w').close()\n    assert where != 'b'\n", 0,
			[]string{"64 passed", "The code changed while two machines ran the suite", "!on 2 machines"}, -1, -1},
		"with something pending, and in red": {"a", "def test_there():\n    if where == 'a' and 'b test' in open(q + '/ran').read():\n        open('new.txt', 'w').close()\n    assert False\n", 1,
			[]string{" failed", "!it is run again", "!⟲"}, -1, -1},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			s := shares(t, c.first, func(q string) map[string]string { return from(8, q, c.body) })
			r := s.a.agent(s.d, "pytest", "-n", "2")
			r.es(t, "shared", c.code, append(c.says, " helps with it")...)
			if n := len(s.ran()["b"]); c.b >= 0 && n != c.b {
				t.Errorf("b has run %d", n)
			}
			s.failed(t, r)
		})
	}
}

// CA-4: a job that waits for room on b gets it before the suite does.
func TestSuiteGivesWay(t *testing.T) {
	t.Parallel()
	s := shares(t, "a", nil)
	s.waits("")
	end := s.b.holds("x", "--local", "--cores", "3")
	q := t.TempDir()
	other := s.b.starts(s.b.en("y", "--local", "--cores", "3", "sh", "-c", "echo > "+q+"/in; while [ ! -e "+q+"/go ]; do sleep 0.05; done"))
	s.b.queued(1)
	l := s.a.starts(s.a.en(s.d, "pytest", "-n", "2"))
	s.a.until("the suite has begun", 20*time.Second, func() bool { return len(s.ran()["a"]) > 4 })
	end()
	s.b.until("the one that waited gets in", 3*time.Second, func() bool { return exists(q + "/in") })
	r := l.ends(t)
	r.es(t, "without help", 0, "48 passed", "!on 2 machines")
	contains(t, s.asked(), "has no help")
	s.b.write(q+"/go", "")
	other.ends(t).es(t, "the other one", 0)
	s.failed(t, r)
}

// CA-13: on cancelling it, or if trun is killed, nothing is left on either machine.
func TestSuiteStops(t *testing.T) {
	t.Parallel()
	ctrlC := func(s *shared, x *terminal) { _, _ = x.p.Write([]byte{3}) }
	killed := func(s *shared, x *terminal) { _ = x.c.Process.Kill() }
	cancelled := func(s *shared, x *terminal) {
		rs := s.a.state().Running
		s.a.trun("cancel", fmt.Sprint(rs[len(rs)-1].ID)).es(s.a.t, "cancel", 0)
	}
	for what, c := range map[string]struct {
		first string
		stops func(*shared, *terminal)
	}{"Ctrl-C": {"a", ctrlC}, "Ctrl-C with the helper here": {"b", ctrlC}, "killed": {"a", killed}, "killed with the helper here": {"b", killed}, "cancelled": {"a", cancelled}, "cancelled with the helper here": {"b", cancelled}} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			s := shares(t, c.first, func(q string) map[string]string {
				return from(8, q, "if os.path.exists(q + '/first'):\n    ran = lambda n: (open(q + '/pid-' + where + '-' + str(os.getpid()), 'w').close(), open(q + '/pid-' + where + '-' + str(os.getppid()), 'w').close(), time.sleep(600))\n")
			})
			x := s.a.onTerminal(s.a.en(s.d, "pytest", "-n", "2"))
			pids := func(where string) (ps []int) {
				fs, _ := filepath.Glob(s.q + "/pid-" + where + "-*")
				for _, f := range fs {
					n, _ := strconv.Atoi(f[strings.LastIndexByte(f, '-')+1:])
					ps = append(ps, n)
				}
				return ps
			}
			s.a.until("both have begun", time.Minute, func() bool { return len(pids("a")) == 3 && len(pids("b")) == 3 })
			c.stops(s, x)
			dead(s.a.bench, 20*time.Second, slices.Concat(pids("a"), pids("b")))
			select {
			case <-x.f:
			case <-time.After(20 * time.Second):
				t.Error("trun does not end")
			}
			if out := x.everything(); strings.Count(out, "test session starts") != 1 || strings.Contains(out, "⟲") {
				t.Errorf("something is repeated:\n%s", out)
			}
			s.a.until("no core is taken", 10*time.Second, func() bool {
				e := s.b.state()
				return e.Machines[0].InUse+e.Machines[1].InUse == 0
			})
		})
	}
}
