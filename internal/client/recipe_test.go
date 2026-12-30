package client

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"trun/internal/config"
	"trun/internal/daemon"
	"trun/internal/plan"
	"trun/internal/profile"
	"trun/internal/recipe"
)

// CA-3 and CA-4: the line that fixes what is broken, and where it goes.
func TestFix(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	root, _ := filepath.EvalSymlinks(t.TempDir())
	for f, s := range map[string]string{".gitignore": ".env\nlocal.json\n", ".env": "DB=1\n", "backend/.env": "SECRET_KEY=the-real-one\nexport API_KEY='x y'\nDEBUG=1\n", "backend/local.json": "{}", "backend/a.py": ""} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, f)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, f), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if b, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("%s", b)
	}
	cfg, _ := config.Load()
	r := &FolderRecipe{Languages: []LanguageNeed{{AddTo: "backend/requirements/dev.txt", ByHand: []recipe.Package{{Name: "ruamel.yaml", Here: "0.18.6"}}}}}
	e := newExecution(cfg, nil, filepath.Join(root, "backend"), nil, []string{"pytest"})
	for name, c := range map[string]struct {
		m           daemon.OnMachine
		where, line string
	}{
		"a version of Flutter": {daemon.OnMachine{Peer: "b", State: plan.Broken, Missing: "flutter3.47.9", System: "linux"}, "in a terminal of b", "fvm install 3.47.9"},
		"fvm":                  {daemon.OnMachine{Peer: "b", State: plan.Broken, Missing: "fvm", System: "macos"}, "in a terminal of b", "curl -fsSL https://fvm.app/install.sh | bash"},
		"a variable":           {daemon.OnMachine{State: plan.Broken, Cause: "KeyError: 'SECRET_KEY'"}, "in .trun.toml", `values = { SECRET_KEY = "…" }`},
		"two, in the output":   {daemon.OnMachine{State: plan.Unchecked, Cause: "it does not start", Output: []byte("SECRET_KEY and API_KEY are required")}, "in .trun.toml", `values = { API_KEY = "…", SECRET_KEY = "…" }`},
		"a package by hand":    {daemon.OnMachine{State: plan.Broken, Cause: "ModuleNotFoundError: No module named 'ruamel_yaml'"}, "in backend/requirements/dev.txt", "ruamel.yaml==0.18.6"},
		"another package":      {daemon.OnMachine{State: plan.Broken, Cause: "ModuleNotFoundError: No module named 'other'"}, "", ""},
		"an ignored file":      {daemon.OnMachine{State: plan.Broken, Cause: "FileNotFoundError: [Errno 2] No such file or directory: 'local.json'"}, "in .trun.toml", `include = ["backend/local.json"]`},
		"one that is not here": {daemon.OnMachine{State: plan.Broken, Cause: "FileNotFoundError: [Errno 2] No such file or directory: 'nothing.json'"}, "", ""},
		"Python on a Mac":      {daemon.OnMachine{State: plan.Broken, Missing: "python3.14", Peer: "Mac", System: "macos"}, "in a terminal of Mac", "brew install python@3.14"},
		"Python on Ubuntu":     {daemon.OnMachine{State: plan.Broken, Missing: "python3.14", Peer: "nuc", System: "linux"}, "in a terminal of nuc", "sudo apt install python3.14 python3.14-venv"},
		"ready":                {daemon.OnMachine{State: plan.Prepared, Output: []byte("SECRET_KEY")}, "", ""},
	} {
		f := r.fix(e, c.m)
		if f == nil {
			f = &Fix{}
		}
		if got := strings.Join(f.Lines, "\n"); f.Where != c.where || !strings.HasSuffix(got, c.line) || c.line == "" && got != "" || strings.Contains(f.Why+got, "the-real-one") {
			t.Errorf("%s: %+v", name, f)
		}
	}
}

// 0007, R-7 and R-13: what is not tried, and who gets the values of the tests, by what the command
// really does and not by what surrounds it.
func TestTravelsOrNot(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	root, _ := filepath.EvalSymlinks(t.TempDir())
	for f, s := range map[string]string{".gitignore": ".env\n.venv\nout\nmine.py\nnode_modules\n", ".trun.toml": "[copy]\nvalues = { A = \"1\" }\n", "requirements.txt": "pytest\n", "package.json": `{"scripts":{"mine":"pytest mine.py","ok":"pytest tests"}}`,
		".venv/bin/activate": "", ".venv/pyvenv.cfg": "version = 3.12.1\n", "mine.py": "", "tests/test_a.py": "", "out/old.xml": ""} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, f)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, f), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if b, err := exec.Command("sh", "-c", "cd '"+root+"' && git init -q && git add . && git -c user.name=x -c user.email=x@x commit -qm x").CombinedOutput(); err != nil {
		t.Fatalf("%s", b)
	}
	cfg, _ := config.Load()
	project, err := config.LoadProject(root)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	for cmd, q := range map[string]struct{ stays, values bool }{
		"pytest " + link + "/mine.py":                 {true, true},
		"pytest " + link + "/tests":                   {false, true},
		"pytest tests":                                {false, true},
		"pytest mine.py":                              {true, true},
		"source .venv/bin/activate && pytest tests":   {false, true},
		". .venv/bin/activate && cd tests && pytest":  {false, true},
		"export X=1; pytest tests; echo done":         {false, true},
		"pytest tests --junitxml out/r.xml":           {false, true},
		"set -e; pytest tests --html out/old.xml":     {false, true},
		"pytest -c mine.py":                           {true, true},
		"pytest tests && python setup.py bdist_wheel": {false, false},
		"npm run ok":                                  {false, true},
		"npm run mine":                                {true, true},
	} {
		e := newExecution(cfg, project, root, nil, []string{"bash", "-c", cmd})
		e.root, e.alias = root, profile.Alias(e.argv, e.vars, e.cwd, root)
		if got := e.staysBehind(); got != q.stays {
			t.Errorf("%s: it stays behind: %v", cmd, got)
		}
		if got := len(e.valuesAway()) > 0; got != q.values {
			t.Errorf("%s: it gets the values: %v", cmd, got)
		}
	}
	e := newExecution(cfg, project, root, nil, []string{"pytest"})
	e.ped.Needs = []plan.Need{{Recipe: "a", Runner: "pytest"}, {Recipe: "b", Runner: "vitest"}}
	e.checks, e.class.Runner = make([]recipe.Check, 2), "vitest"
	if one, both := e.shown(false), e.shown(true); len(one) != 1 || one[0].Recipe != "b" || len(both) != 2 {
		t.Errorf("a failure only says something of the runner that was read: %+v %+v", one, both)
	}
}
