package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// These use the real pip, npm, uv and test runners, and the internet: a pretend one leaves out what
// matters, such as the Python an environment has inside. They are only launched on purpose, with
// TRUN_REAL=1 (0007, CA-1, CA-4 and CA-9).

// real links two machines that have these programs. prepares runs a line in a project of the first one.
func real(t *testing.T, names ...string) (a *pc, prepares func(dir, line string)) {
	t.Helper()
	if os.Getenv("TRUN_REAL") == "" {
		t.Skip("without TRUN_REAL")
	}
	t.Parallel()
	c, a := sharing(t, "a", "b")
	last := ""
	for _, n := range names {
		f, err := exec.LookPath(n)
		if err != nil {
			t.Skip(err)
		}
		if n == "python3" { // the program itself, and by its version
			b, err := exec.Command(f, "-c", "import sys; print('python%d.%d' % sys.version_info[:2], sys.executable)").Output()
			if err != nil {
				t.Fatal(err)
			}
			n, f, _ = strings.Cut(strings.TrimSpace(string(b)), " ")
			for _, e := range c.eq {
				e.program("python3", `exec "`+f+`" "$@"`)
			}
			if exec.Command(f, "-c", "import ensurepip").Run() != nil { // Debian and Ubuntu: uv makes the environments (R-5)
				uv, err := exec.LookPath("uv")
				if err != nil {
					t.Skip("this Python cannot make environments, and there is no uv")
				}
				for _, e := range c.eq {
					e.program("uv", `exec "`+uv+`" "$@"`)
				}
			}
		}
		for _, e := range c.eq {
			e.program(n, `exec "`+f+`" "$@"`)
		}
		last = n
	}
	for i, n := range []string{"a", "b"} {
		c.eq[n].trun("config", "set", "cleanup.log_ttl_days", strconv.Itoa(16+i)) // on changing, it looks again at what it has
	}
	a.until("b has "+last, 10*time.Second, func() bool {
		return slices.ContainsFunc(a.relaunched("b").Capabilities, func(x string) bool { n, _, _ := strings.Cut(x, " "); return n == last })
	})
	return a, func(dir, line string) {
		t.Helper()
		x := exec.Command("/bin/sh", "-c", line)
		x.Dir, x.Env = dir, a.env
		if b, err := x.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", line, err, b)
		}
	}
}

// goesThere launches here first and, once its environment is ready there, there.
func (e *pc) goesThere(dir string, args ...string) {
	e.t.Helper()
	e.launches(dir, args...).es(e.t, "while it is prepared", 0, "runs on a")
	if r := e.inside(dir, "recipe", "prepare"); r.code != 0 {
		e.t.Fatalf("%+v", r)
	}
	for range 2 {
		e.launches(dir, args...).es(e.t, "with it ready", 0, "runs on b", "!installing")
	}
}

// inside runs another command of trun in a project.
func (e *pc) inside(dir string, args ...string) output {
	c := e.en(dir, "x")
	c.Args = append(c.Args[:1], args...)
	return runCmd(c)
}

// makes is the line that makes an environment here, with the same Python the machines have.
func makes(environ string) string {
	return "{ python3 -m venv " + environ + " >/dev/null || uv venv -q --seed --clear --python " + thePython + " " + environ + "; }"
}

const thePython = `"$(python3 -c 'import sys; print(sys.executable)')"`

const pyTest = "import os, sys\ndef test_a():\n    print('runs on', os.environ['MACHINE'], sys.prefix)\n"

func TestRealPip(t *testing.T) {
	a, prepares := real(t, "python3")
	d := a.project("api", map[string]string{".gitignore": ".venv\n__pycache__\n.pytest_cache\nout.xml\n", "requirements.txt": "-r base.txt\npytest-xdist\n", "base.txt": "pytest==8.3.4\n", "tests/test_a.py": pyTest})
	prepares(d, makes(".venv")+" && .venv/bin/pip install -q -r requirements.txt")
	a.goesThere("api", ".venv/bin/pytest", "-s", "-q")
	a.launches("api", "bash", "-c", "source .venv/bin/activate && python -m pytest -s -q --junitxml out.xml").es(t, "activating it", 0, "runs on b")
	a.launches("api", ".venv/bin/python", "-m", "pytest", "-n", "auto", "-q").es(t, "with workers", 0, "test · b over", "-n 2")
	a.git(d, "worktree", "add", "-q", filepath.Join(a.dir, "other"), "-b", "other")
	a.launches("other", ".venv/bin/pytest", "-s", "-q").es(t, "a new worktree", 0, "runs on b", "other/.venv", "reusing dependencies, on b", "!installing")
	a.write(filepath.Join(a.dir, "other", "tests/test_own.py"), ownPython)
	a.launches("other", "bash", "-c", "source .venv/bin/activate && python -m pytest -s -q tests/test_own.py").es(t, "nothing of the other copy", 0, "test · b over", "No broken requirements found", "1 passed")

	// One that installs the project itself points to its folder: each copy has its own (0012, CA-6).
	d = a.project("own", map[string]string{".gitignore": ".venv\n__pycache__\n.pytest_cache\n*.egg-info\nbuild\n", "requirements.txt": "pytest==8.3.4\n-e .\n", "pyproject.toml": "[project]\nname = \"mine\"\nversion = \"0\"\n[tool.setuptools]\npackages = [\"mine\"]\n",
		"mine/__init__.py": "code = 'one'\n", "tests/test_a.py": "import mine, os\ndef test_a():\n    print('runs on', os.environ['MACHINE'], 'with', mine.code)\n"})
	prepares(d, makes(".venv")+" && .venv/bin/pip install -q -r requirements.txt")
	a.goesThere("own", ".venv/bin/pytest", "-s", "-q")
	a.git(d, "worktree", "add", "-q", filepath.Join(a.dir, "own-2"), "-b", "own-2")
	a.write(filepath.Join(a.dir, "own-2", "mine/__init__.py"), "code = 'two'\n")
	a.launches("own-2", ".venv/bin/pytest", "-s", "-q").es(t, "with its own code", 0, "runs on b with two", "!reusing")
	a.inside("own-2", "recipe").es(t, "why", 0, "Each copy installs its own: requirements.txt installs a path of the project: -e .")
}

// ownPython looks, from inside, at whether an environment that comes from another copy is its own in
// everything (0012, CA-5).
const ownPython = `import glob, os, subprocess, sys
here = os.path.realpath('.venv')
def test_own():
    assert sys.prefix == here
    print(subprocess.run(['pip', 'install', '-q', 'pytest-mock'], check=True))
    assert glob.glob(here + '/lib/python*/site-packages/pytest_mock')
    print(subprocess.run(['pip', 'check'], check=True, capture_output=True, text=True).stdout)
    copies = os.path.dirname(os.path.dirname(here))
    for f in glob.glob(here + '/bin/*') + [here + '/pyvenv.cfg']:
        text = open(f, 'rb').read()
        if os.path.islink(f) or b'\0' in text: continue
        assert text.count(copies.encode()) == text.count(here.encode()), f
`

func TestRealDjango(t *testing.T) {
	a, prepares := real(t, "python3")
	d := a.project("dj", map[string]string{".gitignore": "venv\n__pycache__\n.env\n", ".env": "SECRET_KEY=mine\n", "backend/requirements.txt": "django==5.1.4\n", "backend/web/__init__.py": "",
		"backend/manage.py": "import os, sys\nos.environ.setdefault('DJANGO_SETTINGS_MODULE', 'conf')\nif os.path.exists('../.env'):\n    os.environ.setdefault(*open('../.env').read().strip().split('='))\n" +
			"from django.core.management import execute_from_command_line\nexecute_from_command_line(sys.argv)\n",
		"backend/conf.py":      "import os\nSECRET_KEY = os.environ['SECRET_KEY']\nINSTALLED_APPS = ['web']\nDATABASES = {'default': {'ENGINE': 'django.db.backends.sqlite3', 'NAME': ':memory:'}}\n",
		"backend/web/tests.py": "import os\nfrom django.test import TestCase\nclass A(TestCase):\n    def test_a(self):\n        print('runs on', os.environ['MACHINE'])\n"})
	prepares(filepath.Join(d, "backend"), makes("venv")+" && venv/bin/pip install -q -r requirements.txt")
	if r := a.inside("dj/backend", "recipe", "prepare"); r.code != 1 || !strings.Contains(r.out, "SECRET_KEY is in .env") || strings.Contains(r.out, "mine") {
		t.Errorf("%+v", r)
	}
	a.write(filepath.Join(d, ".trun.toml"), "[copy]\nvalues = { SECRET_KEY = \"only-for-tests\" }\n")
	a.goesThere("dj/backend", "venv/bin/python", "manage.py", "test", "web")
}

func TestRealUv(t *testing.T) {
	a, prepares := real(t, "python3", "uv")
	d := a.project("uvp", map[string]string{".gitignore": ".venv\n__pycache__\n.pytest_cache\n", "test_a.py": pyTest,
		"pyproject.toml": "[project]\nname = \"uvp\"\nversion = \"0\"\nrequires-python = \">=3.9\"\ndependencies = []\n[dependency-groups]\ndev = [\"pytest\"]\n"})
	prepares(d, "uv sync -q --python "+thePython) // uv may have others of its own
	a.goesThere("uvp", "uv", "run", "pytest", "-s", "-q")
	a.launches("uvp", ".venv/bin/pytest", "-s", "-q").es(t, "by its path", 0, "runs on b")
	a.git(d, "worktree", "add", "-q", filepath.Join(a.dir, "uv-2"), "-b", "uv-2")
	a.write(filepath.Join(a.dir, "uv-2", "uv.lock"), reads(filepath.Join(d, "uv.lock"))) // it was made after the commit
	a.launches("uv-2", "uv", "run", "pytest", "-s", "-q").es(t, "a new worktree", 0, "runs on b", "uv-2/.venv", "reusing dependencies, on b")
	a.launches("uv-2", ".venv/bin/pytest", "-s", "-q").es(t, "by its path", 0, "runs on b", "uv-2/.venv", "!uvp@main")
}

func TestRealNpm(t *testing.T) {
	a, prepares := real(t, "npx", "node", "npm")
	d := a.project("mono", map[string]string{".gitignore": "node_modules\n", "package.json": `{"name":"mono","private":true,"workspaces":["apps/*"],"scripts":{"test":"npm test -w web"}}`,
		"apps/web/package.json": `{"name":"web","private":true,"scripts":{"test":"vitest run"},"devDependencies":{"vitest":"^3.2.4"}}`,
		"apps/web/a.test.js":    "import { test } from 'vitest'\ntest('a', () => { console.log('runs on', process.env.MACHINE) })\n"})
	prepares(d, "npm install --silent --no-audit --no-fund && git add -A && git -c user.name=x -c user.email=x@x commit -qm lock")
	a.goesThere("mono", "npm", "test")
	a.launches("mono/apps/web", "npx", "vitest", "run").es(t, "in its package", 0, "runs on b")
	a.launches("mono", "bash", "-c", "npm ci --silent && npm test").es(t, "installing them itself", 0, "runs on b")
	a.git(d, "worktree", "add", "-q", filepath.Join(a.dir, "other"), "-b", "other")
	a.launches("other", "npm", "test").es(t, "a new worktree", 0, "runs on b", "reusing dependencies, on b", "!installing")

	// A package of the project that is compiled when it is installed carries its code (0012, CA-6).
	d = a.project("kit", map[string]string{".gitignore": "node_modules\ndist\n", "package.json": `{"name":"kit","private":true,"workspaces":["packages/*"],"scripts":{"test":"vitest run"},"devDependencies":{"vitest":"^3.2.4","ui":"*"}}`,
		"packages/ui/package.json": `{"name":"ui","version":"1.0.0","type":"module","main":"dist/a.js","scripts":{"prepare":"mkdir -p dist && cp a.js dist/a.js"}}`, "packages/ui/a.js": "export const code = 'one'\n",
		"a.test.js": "import { test } from 'vitest'\nimport { code } from 'ui'\ntest('a', () => { console.log('runs on', process.env.MACHINE, 'with', code) })\n"})
	prepares(d, "npm install --silent --no-audit --no-fund && git add -A && git -c user.name=x -c user.email=x@x commit -qm lock")
	a.goesThere("kit", "npm", "test")
	a.git(d, "worktree", "add", "-q", filepath.Join(a.dir, "kit-2"), "-b", "kit-2")
	a.write(filepath.Join(a.dir, "kit-2", "packages/ui/a.js"), "export const code = 'two'\n")
	a.launches("kit-2", "npm", "test").es(t, "with its own code", 0, "runs on b with two", "!reusing")
	a.inside("kit-2", "recipe").es(t, "why", 0, "packages/ui/package.json runs a script of its own when it is installed (prepare: ")
}
