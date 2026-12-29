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
