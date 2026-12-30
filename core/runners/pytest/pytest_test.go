package pytest

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"trun/core/runners/pytest/real"
	"trun/core/share"
)

// heard is a run as the plugin tells it.
type heard struct {
	mu      sync.Mutex
	workers int
	why     []string
	files   map[string]share.File
	claims  []string
	done    map[string]share.How
	twice   []string
	torn    int
	code    int
	gives   func(file string) bool
	stall   bool // it never answers
}

func (h *heard) Hello(n int, why []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.workers, h.why = n, append(h.why, why...)
}

func (h *heard) Collected(files map[string]share.File, why []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.files == nil {
		h.files, h.why = files, append(h.why, why...)
	}
}

func (h *heard) Claim(file string) bool {
	h.mu.Lock()
	h.claims = append(h.claims, file)
	stall, gives := h.stall, h.gives
	h.mu.Unlock()
	if stall {
		time.Sleep(3 * time.Second)
	}
	return gives == nil || gives(file)
}

func (h *heard) Done(x share.Test) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.done[x.Name]; ok {
		h.twice = append(h.twice, x.Name)
	}
	h.done[x.Name] = x.How
}

func (h *heard) Torn() { h.mu.Lock(); h.torn++; h.mu.Unlock() }
func (h *heard) Finish(code int) {
	h.mu.Lock()
	h.code = code
	h.mu.Unlock()
}

// folder leaves some files in a new project.
func folder(t *testing.T, files map[string]string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for n, s := range files {
		f := filepath.Join(dir, n)
		if err := errors.Join(os.MkdirAll(filepath.Dir(f), 0o755), os.WriteFile(f, []byte(s), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func clean(env ...string) []string {
	r := slices.DeleteFunc(os.Environ(), func(v string) bool {
		return strings.HasPrefix(v, "PYTEST_") || strings.HasPrefix(v, "PYTHON") || strings.HasPrefix(v, "TRUN_") || strings.HasPrefix(v, "COV_")
	})
	return append(r, append([]string{"COLUMNS=120", "PYTHONDONTWRITEBYTECODE=1"}, env...)...)
}

func run(t *testing.T, dir string, env []string, argv ...string) (out string, code int) {
	t.Helper()
	c := exec.Command(argv[0], argv[1:]...)
	c.Dir, c.Env = dir, env
	b, err := c.CombinedOutput()
	var x *exec.ExitError
	if err != nil && !errors.As(err, &x) {
		t.Fatalf("%v: %v", argv, err)
	}
	return string(b), c.ProcessState.ExitCode()
}

// with runs a pytest with the plugin.
func with(t *testing.T, h *heard, helper bool, dir string, env []string, argv ...string) (string, int) {
	t.Helper()
	return declares(t, h, helper, false, dir, env, argv...)
}

// declares is the same in a project that may say that its own hooks do not matter.
func declares(t *testing.T, h *heard, helper, hooks bool, dir string, env []string, argv ...string) (string, int) {
	t.Helper()
	h.done = map[string]share.How{}
	s, err := Listen(h)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.Hooks = hooks
	return run(t, dir, s.Environ(env, helper), argv...)
}

var (
	lasted = regexp.MustCompile(`in \d+\.\d+s( \([^)]*\))?`)
	starts = regexp.MustCompile(`(?m)^(created|bringing|scheduling).*\n?`)
	which  = regexp.MustCompile(`gw\d|\[ *\d+%\]`)
	marks  = regexp.MustCompile(`(?m)^[.sxFE]+ *$`)
	lines  = regexp.MustCompile(`={3,}`) // longer or shorter so that the time fits
)

// plain is an output without what changes from one time to another: how long it took, and in which order
// the workers ended.
func plain(s string) string {
	s = lines.ReplaceAllString(s, "===")
	s = which.ReplaceAllString(starts.ReplaceAllString(lasted.ReplaceAllString(s, "in N"), ""), "")
	return marks.ReplaceAllStringFunc(s, func(m string) string {
		b := []byte(strings.TrimSpace(m))
		slices.Sort(b)
		return string(b)
	})
}

var several = map[string]string{
	"t/test_a.py": "import pytest\ndef test_1(): pass\ndef test_2(): pytest.skip('no')\n",
	"t/test_b.py": "import pytest\n@pytest.mark.xfail\ndef test_1(): assert 0\n@pytest.mark.parametrize('x', ['a b', 'ñ', 'a::b'])\ndef test_2(x): pass\n",
	"t/test_c.py": "class TestC:\n    def test_1(self): pass\n    def test_2(self): pass\n",
	"t/test_d.py": "def test_1(): pass\n",
}

// The output, the exit code and the tests are the ones of a run without the plugin (0015, CA-10).
func TestNothingChanges(t *testing.T) {
	python := real.Python(t)
	bin := filepath.Join(filepath.Dir(python), "pytest")
	red := map[string]string{"t/test_e.py": "def test_1(): assert 1 == 2\ndef test_2(capsys): print('hi')\n"}
	for n, s := range several {
		red[n] = s
	}
	// One that launches another pytest, which has to get nothing of this, and prints what it sees.
	nested := map[string]string{"t/test_n.py": `
import os, subprocess, sys
def test_1(tmp_path):
    assert "trun" not in " ".join("%s=%s" % x for x in os.environ.items() if x[0] in ("PYTEST_ADDOPTS", "PYTHONPATH", "TRUN_SUITE")).lower()
    assert not [p for p in sys.path if os.path.exists(os.path.join(p, "trun_suite.py"))]
    (tmp_path / "test_x.py").write_text("def test_1(): pass\n")
    r = subprocess.run([sys.executable, "-m", "pytest", "-n", "2", "-q", str(tmp_path)], capture_output=True, text=True)
    assert r.returncode == 0 and "1 passed" in r.stdout, r.stdout + r.stderr
def test_2():
    assert os.environ.get("PYTEST_ADDOPTS") == os.environ.get("EXPECTED")
`}
	forbidden := map[string]string{"t/conftest.py": "import pytest, socket\n@pytest.fixture(autouse=True, scope='session')\ndef no():\n    s = socket.socket\n    def f(*a, **k): raise RuntimeError('no network')\n    socket.socket = f\n    yield\n    socket.socket = s\n"}
	for n, s := range several {
		forbidden[n] = s
	}
	// The project sets, in a conftest, what the pytest that a test launches needs.
	own := map[string]string{"lib/mine.py": "X = 1\n", "t/conftest.py": `
import os
os.environ["PYTHONPATH"] = os.pathsep.join([os.path.abspath("lib")] + [x for x in [os.environ.get("PYTHONPATH")] if x and os.environ.get("KEEPS")])
os.environ["PYTEST_ADDOPTS"] = " ".join([os.environ.get("PYTEST_ADDOPTS", ""), "-rs"]).strip()
`, "t/test_a.py": `
import os, subprocess, sys
def test_1():
    subprocess.run([sys.executable, "-c", "import mine"], check=True)
    assert set(os.environ["PYTHONPATH"].split(os.pathsep)) == {os.path.abspath("lib")}
    assert set(os.environ["PYTEST_ADDOPTS"].split()) == {"-rs"}
`, "t/test_b.py": "def test_1(): pass\n"}
	early := map[string]string{"conftest.py": "import socket\ndef f(*a, **k): raise RuntimeError('no network')\nsocket.socket = f\n"}
	fails := map[string]string{"conftest.py": "import pytest, socket\ndef f(*a, **k): pytest.fail('no network')\nsocket.socket.connect = f\n"}
	for n, s := range several {
		early[n], fails[n] = s, s
	}
	// What a conftest sees and leaves in the variables is what it would without this: each test tells it.
	sees := func(body string) map[string]string {
		return map[string]string{"lib/x.py": "", "t/test_a.py": "import os\ndef test_1(): assert 0, 'it sees ' + repr([os.environ.get(n) for n in ('PYTHONPATH', 'PYTEST_ADDOPTS', 'SEEN', 'TRUN_SUITE')])\n",
			"conftest.py": "import os\nold = [os.environ.get(n) for n in ('PYTHONPATH', 'PYTEST_ADDOPTS')]\n" + body + "\n"}
	}
	unset := sees("os.environ['SEEN'] = repr(old)\nos.environ.setdefault('PYTHONPATH', 'lib')\nos.environ.setdefault('PYTEST_ADDOPTS', '-rs')")
	adds := sees("os.environ['PYTHONPATH'] = 'lib:' + os.environ.get('PYTHONPATH', '')")
	later := sees("def pytest_configure(config):\n    if not hasattr(config, 'workerinput'):\n        os.environ['SEEN'] = repr([os.environ.get(n) for n in ('PYTHONPATH', 'PYTEST_ADDOPTS')])\n        os.environ.setdefault('PYTHONPATH', 'lib')")
	gone := sees("for n in ('PYTHONPATH', 'PYTEST_ADDOPTS'): os.environ.pop(n, None)")
	some := []string{"PYTHONPATH=lib", "PYTEST_ADDOPTS=-q"}
	mine := map[string]string{"conftest.py": "def pytest_addoption(parser): parser.addoption('--mine', action='store_true')\n", "pytest.ini": "[pytest]\naddopts = --mine\nfilterwarnings = error\n", "t/test_a.py": several["t/test_a.py"]}
	for what, c := range map[string]struct {
		files map[string]string
		env   []string
		argv  []string
		blind bool // that interpreter does not load it
	}{
		"pytest":                         {files: several, argv: []string{bin, "-n", "2", "-v"}},
		"python -m pytest":               {files: red, argv: []string{python, "-m", "pytest", "-n", "2", "-rA"}},
		"quiet":                          {files: red, argv: []string{python, "-m", "pytest", "-n2", "-q"}},
		"with -I":                        {files: several, argv: []string{python, "-I", "-m", "pytest", "-n", "2", "-q"}, blind: true},
		"PYTEST_ADDOPTS, PYTHONPATH":     {files: map[string]string{"lib/mine.py": "X = 1\n", "t/test_a.py": "import mine\ndef test_1(): assert mine.X\ndef test_2(): pass\n"}, env: []string{"PYTEST_ADDOPTS=-v -k test_1", "PYTHONPATH=lib"}, argv: []string{bin, "-n", "2"}},
		"it launches another pytest":     {files: nested, argv: []string{bin, "-n", "2", "-q"}},
		"the same, with PYTEST_ADDOPTS":  {files: nested, env: []string{"PYTEST_ADDOPTS=-rs", "EXPECTED=-rs"}, argv: []string{bin, "-n", "2", "-q"}},
		"with the network forbidden":     {files: forbidden, argv: []string{bin, "-n", "2", "-q"}},
		"forbidden on being imported":    {files: early, argv: []string{bin, "-n", "2", "-q"}},
		"forbidden in the way of pytest": {files: fails, argv: []string{bin, "-n", "2", "-q"}},
		"it looks whether they are set":  {files: unset, argv: []string{bin, "-n", "2", "-q"}},
		"the same, and they are":         {files: unset, env: some, argv: []string{bin, "-n", "2", "-q"}},
		"the same, and they are empty":   {files: unset, env: []string{"PYTHONPATH=", "PYTEST_ADDOPTS="}, argv: []string{bin, "-n", "2", "-q"}},
		"it adds a folder before":        {files: adds, argv: []string{bin, "-n", "2", "-q"}},
		"the same, with others":          {files: adds, env: some, argv: []string{bin, "-n", "2", "-q"}},
		"on being configured":            {files: later, argv: []string{bin, "-n", "2", "-q"}},
		"the same, with some set":        {files: later, env: some, argv: []string{bin, "-n", "2", "-q"}},
		"it takes them out":              {files: gone, env: some, argv: []string{bin, "-n", "2", "-q"}},
		"in one process, too":            {files: unset, argv: []string{bin, "-q"}},
		"a conftest sets the variables":  {files: own, argv: []string{bin, "-n", "2", "-q"}},
		"or adds to them":                {files: own, env: []string{"KEEPS=1"}, argv: []string{bin, "-n", "2", "-q"}},
		"an option of a conftest":        {files: mine, argv: []string{bin, "-n", "2", "-q"}},
		"the same, with pytest-socket":   {files: several, argv: []string{bin, "-n", "2", "-q", "--disable-socket"}},
		"one that does not load":         {files: map[string]string{"t/test_a.py": "import nothing_like_this\n"}, argv: []string{bin, "-n", "2", "-q"}},
		"no tests":                       {files: map[string]string{"t/x.py": ""}, argv: []string{bin, "-n", "2", "-q"}},
		"in one process":                 {files: several, argv: []string{bin, "-v"}},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			dir := folder(t, c.files)
			env := clean(c.env...)
			i := slices.Index(c.argv, "pytest")
			if loads := Loads(context.Background(), c.argv[:max(i, 0)+1], env, dir); loads == c.blind {
				t.Fatalf("it loads the plugin: %v", loads)
			}
			if c.blind {
				return
			}
			h := &heard{}
			before, code := run(t, dir, env, c.argv...)
			after, again := with(t, h, false, dir, env, c.argv...)
			sorted := func(s string) []string {
				ls := strings.Split(plain(s), "\n")
				slices.Sort(ls)
				return ls
			}
			if code != again || !slices.Equal(sorted(before), sorted(after)) {
				t.Errorf("without it, exit %d:\n%s\nwith it, exit %d:\n%s", code, before, again, after)
			}
			if len(h.twice) > 0 {
				t.Errorf("told twice: %v", h.twice)
			}
		})
	}
}

// What a trun that was killed left behind goes, and what is in use or is not of this does not.
func TestSweep(t *testing.T) {
	tmp, err := os.MkdirTemp("/tmp", "sweep") // short, for the socket
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	t.Setenv("TMPDIR", tmp)
	s, err := Listen(&heard{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	old := time.Now().Add(-25 * time.Hour)
	for _, n := range []string{prefix + "old", prefix + "new", "trun-other"} {
		if err := os.Mkdir(filepath.Join(tmp, n), 0o700); err != nil {
			t.Fatal(err)
		}
		if n != prefix+"new" {
			_ = os.Chtimes(filepath.Join(tmp, n), old, old)
		}
	}
	_ = os.Chtimes(s.dir, old, old)
	sweep(tmp)
	left, _ := filepath.Glob(tmp + "/*")
	if want := []string{filepath.Join(tmp, prefix+"new"), filepath.Join(tmp, "trun-other"), s.dir}; !slices.Equal(slices.Sorted(slices.Values(left)), slices.Sorted(slices.Values(want))) {
		t.Errorf("what is left: %v", left)
	}
}

// Looking at whether it loads does not run the code of the project once more.
func TestLoads(t *testing.T) {
	python := real.Python(t)
	dir := folder(t, map[string]string{"conftest.py": "open('seen', 'w').close()\n", "t/test_a.py": "def test_1(): pass\n"})
	if !Loads(context.Background(), []string{python, "-m", "pytest"}, clean(), dir) {
		t.Error("it does not load it")
	}
	if _, err := os.Stat(filepath.Join(dir, "seen")); err == nil {
		t.Error("the conftest of the project has run")
	}
}

// What it tells of a run: what there is and how each test ended.
func TestTells(t *testing.T) {
	python := real.Python(t)
	files := map[string]string{"t/test_e.py": `
import os, pytest
def test_fails(): assert 0
@pytest.fixture
def bad(): raise ValueError
def test_setup(bad): pass
@pytest.fixture
def late():
    yield
    raise ValueError
def test_teardown(late): pass
@pytest.mark.xfail(strict=True)
def test_should(): pass
@pytest.mark.xfail
def test_could(): pass
`, "t/test_z.py": "import os\ndef test_dies(): os._exit(3)\n"}
	for n, s := range several {
		files[n] = s
	}
	h := &heard{}
	out, code := with(t, h, false, folder(t, files), clean(), python, "-m", "pytest", "-n", "2")
	want := map[string]share.How{"t/test_a.py::test_1": share.Passed, "t/test_a.py::test_2": share.Skipped, "t/test_b.py::test_1": share.Expected, "t/test_b.py::test_2[a b]": share.Passed,
		`t/test_b.py::test_2[\xf1]`: share.Passed, "t/test_b.py::test_2[a::b]": share.Passed, "t/test_c.py::TestC::test_1": share.Passed, "t/test_c.py::TestC::test_2": share.Passed, "t/test_d.py::test_1": share.Passed,
		"t/test_e.py::test_fails": share.Failed, "t/test_e.py::test_setup": share.Broken, "t/test_e.py::test_teardown": share.Broken, "t/test_e.py::test_should": share.Failed, "t/test_e.py::test_could": share.Passed,
		"t/test_z.py::test_dies": share.Broken}
	if !reflect.DeepEqual(h.done, want) || code != 1 || h.code != 1 || h.workers != 2 || len(h.why) > 0 || h.torn != 0 {
		t.Errorf("exit %d and %d, %d workers, why %v, torn %d\n%v\n%s", code, h.code, h.workers, h.why, h.torn, h.done, out)
	}
	for f, n := range map[string]int{"t/test_a.py": 2, "t/test_b.py": 4, "t/test_c.py": 2, "t/test_d.py": 1, "t/test_e.py": 5, "t/test_z.py": 1} {
		if h.files[f].Tests != n || len(h.files[f].Digest) != 16 {
			t.Errorf("%s: %+v", f, h.files[f])
		}
	}
}

// Two runs that share the files out make up the same as one, whatever the way of spreading them among
// the workers is (0015, CA-2 and CA-11).
func TestTwoRuns(t *testing.T) {
	python := real.Python(t)
	files := map[string]string{
		// A module that is replaced on being imported: it depends on who comes first.
		"lib.py":          "def real(): return 1\n",
		"t/test_0.py":     "import lib\nfrom lib import real\ndef test_1(): assert real() == 1\n",
		"t/test_1.py":     "import sys, types\nm = types.ModuleType('lib')\nm.real = lambda: 2\nsys.modules['lib'] = m\ndef test_1(): pass\n",
		"t/test_2.py":     "import lib\ndef test_1(): assert lib.real() == 2\n",
		"t/conftest.py":   "import pytest\nUP = []\n@pytest.fixture(scope='package', autouse=True)\ndef whole():\n    UP.append(1)\n    assert len(UP) == 1\n    yield\n    UP.pop()\n",
		"pytest.ini":      "[pytest]\npythonpath = .\naddopts = --import-mode=importlib\n",
		"t/s/__init__.py": "",
	}
	for i := range 6 {
		files["t/s/test_"+string(rune('a'+i))+".py"] = "import pytest\n@pytest.fixture(scope='module')\ndef m():\n    yield 1\n@pytest.fixture(scope='class')\ndef k():\n    yield 1\n" +
			"class TestK:\n    def test_1(self, m, k): pass\n    def test_2(self, k): pass\ndef test_3(m): pass\n"
	}
	dir := folder(t, files)
	for _, dist := range []string{"load", "loadscope", "loadfile", "worksteal"} {
		t.Run(dist, func(t *testing.T) {
			t.Parallel()
			var mu sync.Mutex
			owner := map[string]int{}
			claims := func(who int) func(string) bool {
				return func(f string) bool {
					mu.Lock()
					defer mu.Unlock()
					if _, ok := owner[f]; !ok {
						owner[f] = who
					}
					return owner[f] == who
				}
			}
			hs := []*heard{{gives: claims(1)}, {gives: claims(2)}}
			outs, codes := make([]string, 2), make([]int, 2)
			var all sync.WaitGroup
			for i, h := range hs {
				all.Go(func() {
					outs[i], codes[i] = with(t, h, i == 1, dir, clean(), python, "-m", "pytest", "-n", "2", "-p", "no:cacheprovider", "--dist", dist)
				})
			}
			all.Wait()
			if codes[0]+codes[1] != 0 || hs[0].torn+hs[1].torn > 0 || len(hs[0].why)+len(hs[1].why) > 0 {
				t.Fatalf("exit %v, %v %v\n%s\n%s", codes, hs[0].why, hs[1].why, outs[0], outs[1])
			}
			if !reflect.DeepEqual(hs[0].files, hs[1].files) || len(hs[0].files) != 9 {
				t.Errorf("they do not collect the same: %v %v", hs[0].files, hs[1].files)
			}
			for n := range hs[0].done {
				if _, ok := hs[1].done[n]; ok {
					t.Errorf("both run %s", n)
				}
			}
			if n := len(hs[0].done) + len(hs[1].done); n != 21 {
				t.Errorf("%d tests between both", n)
			}
		})
	}
}

// What fails on tearing down what a file left behind is an error of that run, also if the file that comes
// next is of the other one (0015, R-7 and CA-11).
func TestTornOnSkipping(t *testing.T) {
	python := real.Python(t)
	dir := folder(t, map[string]string{
		"t/__init__.py": "", "t/a/__init__.py": "", "t/b/__init__.py": "",
		"t/a/conftest.py": "import pytest\nLEFT = []\n@pytest.fixture(scope='package', autouse=True)\ndef whole():\n    yield LEFT\n    assert not LEFT, 'left behind'\n",
		"t/a/test_a.py":   "def test_1(whole): whole.append(1)\n",
		"t/a/test_b.py":   "def test_1(): pass\n",
		"t/b/test_c.py":   "def test_1(): pass\n",
	})
	for what, c := range map[string]struct {
		late time.Duration // the answer
		want map[string]share.How
		says string
	}{
		"in time":  {want: map[string]share.How{"t/a/test_a.py::test_1": share.Passed, "t/b/test_c.py::test_1": share.Passed}, says: "2 passed, 1 error"},
		"too late": {late: 1500 * time.Millisecond, want: map[string]share.How{"t/a/test_a.py::test_1": share.Passed}, says: "1 passed, 1 error"}, // and its connection is closed
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			h := &heard{gives: func(f string) bool {
				if f == "t/a/test_b.py" {
					time.Sleep(c.late)
				}
				return f != "t/a/test_b.py"
			}}
			out, code := with(t, h, true, dir, clean(), python, "-m", "pytest", "-n", "1", "-p", "no:cacheprovider")
			if code != 1 || !strings.Contains(out, "left behind") || !strings.Contains(out, c.says) || h.torn == 0 || !reflect.DeepEqual(h.done, c.want) {
				t.Errorf("exit %d, torn %d, %v\n%s", code, h.torn, h.done, out)
			}
		})
	}
}

// Without an answer in a second, the main run goes on by itself and the helper stops (0015, R-8).
func TestNoAnswer(t *testing.T) {
	python := real.Python(t)
	dir := folder(t, several)
	for _, helper := range []bool{false, true} {
		h := &heard{stall: true}
		out, code := with(t, h, helper, dir, clean(), python, "-m", "pytest", "-n", "2", "-p", "no:cacheprovider", "-q")
		if want := map[bool]int{false: 9, true: 0}[helper]; code != 0 || !helper && !strings.Contains(out, "7 passed, 1 skipped, 1 xfailed") || len(h.claims) > 2 || helper && len(h.done) != want {
			t.Errorf("helper %v: exit %d, %d claims, %d tests\n%s", helper, code, len(h.claims), len(h.done), out)
		}
	}
}

// A project can say that what sums its tests up does not matter, and not that it runs them in its own
// way (0015, R-17 and CA-21).
func TestOwnHooks(t *testing.T) {
	python := real.Python(t)
	for hooks, want := range map[bool][]string{false: {"hook pytest_sessionfinish in t/conftest.py", "pytest_runtestloop in t/conftest.py"}, true: {"pytest_runtestloop in t/conftest.py"}} {
		h := &heard{}
		dir := folder(t, map[string]string{"t/test_a.py": several["t/test_a.py"], "t/conftest.py": "def pytest_sessionfinish(): pass\ndef pytest_runtestloop(): pass\n"})
		out, _ := declares(t, h, false, hooks, dir, clean(), python, "-m", "pytest", "-n", "2", "-q", "t")
		if got := slices.Compact(slices.Sorted(slices.Values(h.why))); !slices.Equal(got, want) {
			t.Errorf("declared %v: %q\n%s", hooks, got, out)
		}
	}
}

// Whatever trun does not know leaves the suite whole (0015, R-1 and CA-3).
func TestWhyNot(t *testing.T) {
	python := real.Python(t)
	base := []string{python, "-m", "pytest", "-n", "2", "-q", "-p", "no:cacheprovider"}
	hook := func(name, args string) map[string]string {
		return map[string]string{"t/test_a.py": several["t/test_a.py"], "t/conftest.py": "def " + name + "(" + args + "): pass\n"}
	}
	for what, c := range map[string]struct {
		files map[string]string
		env   string
		more  []string
		want  string // empty: it can be shared
	}{
		"as it comes":                  {},
		"with what is harmless":        {more: []string{"-vv", "--tb=short", "-k", "test", "-m", "not slow", "-ra", "--strict-markers", "--maxprocesses=2", "t"}},
		"a report":                     {more: []string{"--junitxml=x.xml"}, want: "option xmlpath"},
		"it stops at the first":        {more: []string{"-x"}, want: "option maxfail"},
		"the ones that failed":         {more: []string{"-p", "cacheprovider", "--lf"}, want: "option lf"},
		"in PYTEST_ADDOPTS":            {env: "PYTEST_ADDOPTS=--maxfail=3", want: "option maxfail"},
		"in the settings":              {files: map[string]string{"pytest.ini": "[pytest]\naddopts = --maxfail=3\n"}, want: "option maxfail"},
		"harmless settings":            {files: map[string]string{"pytest.ini": "[pytest]\ntestpaths = t\nmarkers = slow\nxfail_strict = true\n"}},
		"a setting that is not known":  {files: map[string]string{"pytest.ini": "[pytest]\nlog_file = x.log\n"}, want: "setting log_file"},
		"every worker runs it all":     {more: []string{"--dist", "each"}, want: "dist each"},
		"by groups":                    {more: []string{"--dist", "loadgroup"}, want: "dist loadgroup"},
		"how long the slowest took":    {more: []string{"--durations=5"}, want: "option durations"},
		"an option of the project":     {files: map[string]string{"conftest.py": "def pytest_addoption(parser): parser.addoption('--mine', action='store_true')\n"}, more: []string{"--mine"}, want: "option mine"},
		"the same, and it is not used": {files: map[string]string{"conftest.py": "def pytest_addoption(parser): parser.addoption('--mine', action='store_true')\n"}},
		"a conftest that sums up":      {files: hook("pytest_terminal_summary", ""), want: "pytest_terminal_summary in"},
		"a conftest at the end":        {files: hook("pytest_sessionfinish", ""), want: "pytest_sessionfinish in"},
		"its own way of running":       {files: hook("pytest_runtestloop", ""), want: "pytest_runtestloop in"},
		"it notes each result":         {files: hook("pytest_runtest_logreport", "report"), want: "pytest_runtest_logreport in"},
		"its own way with each test":   {files: hook("pytest_runtest_protocol", ""), want: "pytest_runtest_protocol in"},
		"a report of the main process": {files: map[string]string{"conftest.py": "class Report:\n    def pytest_sessionfinish(self): pass\ndef pytest_configure(config):\n    if not hasattr(config, 'workerinput'): config.pluginmanager.register(Report(), 'mine')\n"}, want: "pytest_sessionfinish in mine"},
		"a test that is there twice":   {files: map[string]string{"conftest.py": "def pytest_collection_modifyitems(items): items.append(items[0])\n"}, want: "a test is collected twice"},
		"it gives up on the workers":   {more: []string{"--max-worker-restart=1"}, want: "option maxworkerrestart"},
		"in pyproject.toml":            {files: map[string]string{"pyproject.toml": "[tool.pytest.ini_options]\naddopts = '--maxfail=3'\n"}, want: "option maxfail"},
		"in setup.cfg":                 {files: map[string]string{"setup.cfg": "[tool:pytest]\nlog_file = x.log\n"}, want: "setting log_file"},
		"in tox.ini":                   {files: map[string]string{"tox.ini": "[pytest]\naddopts = -x\n"}, want: "option maxfail"},
		"warnings are errors":          {files: map[string]string{"pytest.ini": "[pytest]\nfilterwarnings = error\n"}},
		"a harmless conftest":          {files: hook("pytest_collection_modifyitems", "items")},
		"a plugin of the project":      {files: map[string]string{"mine.py": "class P:\n    def pytest_unconfigure(self): pass\ndef pytest_configure(config): config.pluginmanager.register(P(), 'mine-p')\n", "pytest.ini": "[pytest]\npythonpath = .\n", "conftest.py": "pytest_plugins = ['mine']\n"}, want: "pytest_unconfigure in mine-p"},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			files := map[string]string{"t/test_a.py": several["t/test_a.py"]}
			for n, s := range c.files {
				files[n] = s
			}
			h := &heard{}
			out, _ := with(t, h, false, folder(t, files), clean(c.env), append(slices.Clone(base), c.more...)...)
			if got := strings.Join(h.why, "; "); h.workers == 0 || c.want == "" && got != "" || !strings.Contains(got, c.want) {
				t.Errorf("%q, with %d workers\n%s", got, h.workers, out)
			}
		})
	}
}
