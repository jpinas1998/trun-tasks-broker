package config

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestBudget(t *testing.T) {
	for _, c := range []struct {
		p    any
		n, e int
	}{{0.75, 8, 6}, {0.75, 16, 12}, {0.75, 1, 1}, {int64(4), 8, 4}, {int64(99), 8, 8}, {int64(1), 8, 1}, {1.0, 8, 8}, {0.1, 4, 1}} {
		g := Default()
		g.Admission.Budget = c.p
		if r := g.CoresBudget(c.n); r != c.e {
			t.Errorf("budget %v of %d cores = %d, expected %d", c.p, c.n, r, c.e)
		}
	}
}

func TestInitialIsTheDefault(t *testing.T) {
	g, err := Interpret(Initial)
	if err != nil {
		t.Fatal(err)
	}
	if g.Admission != Default().Admission || g.OS != Default().OS || g.Panel != Default().Panel {
		t.Errorf("Initial and Default do not match: %+v", g)
	}
}

func TestSet(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	for _, c := range [][2]string{{"admission.cpu_high", "80"}, {"admission.concurrency", "worktree"}, {"os.nice", "15"}, {"profile.test.cores", "3"}} {
		if err := Set(c[0], c[1]); err != nil {
			t.Fatalf("%v: %v", c, err)
		}
	}
	g, err := Load()
	if err != nil || g.Admission.CPUHigh != 80 || g.Admission.Concurrency != "worktree" || g.OS.Nice != 15 || *g.Profiles["test"].Cores != 3 {
		t.Fatalf("%v %+v", err, g)
	}
	before, _ := os.ReadFile(Path("config.toml"))
	if !strings.Contains(string(before), "# total CPU %: stops admitting") {
		t.Error("the comments were lost")
	}
	for _, c := range [][2]string{{"admission.cpu_high", "20"}, {"admission.not_there", "1"}, {"loose", "1"}, {"admission.budget", "0"}, {"admission.budget", "1.5"}, {"os.mac_policy", "odd"}, {"admission.concurrency", "0"}} {
		if Set(c[0], c[1]) == nil {
			t.Errorf("%v should be rejected", c)
		}
	}
	if d, _ := os.ReadFile(Path("config.toml")); string(d) != string(before) {
		t.Error("a rejected change modified the file")
	}
}

func TestBrokenConfigDoesNotStopWork(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	os.WriteFile(Path("config.toml"), []byte("this is not toml ["), 0o600)
	g, err := Load()
	if err == nil || g.Admission != Default().Admission {
		t.Errorf("err=%v %+v", err, g.Admission)
	}
}

// An error says where it is, without repeating what is written: it could be a secret.
func TestPlainError(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	for _, c := range [][2]string{
		{"[admission]\ncpu_high = = hunter2\n", "line 2: the value of cpu_high is not valid"},
		{"[admission]\ncpu_high\n", `line 2: "cpu_high" cannot be understood`},
		{"[admission\n", `line 1: "[admission" cannot be understood`},
	} {
		os.WriteFile(Path("config.toml"), []byte(c[0]), 0o600)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), c[1]) || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%q: %v", c[0], err)
		}
	}
}

func TestProject(t *testing.T) {
	d := t.TempDir()
	os.MkdirAll(filepath.Join(d, "a", "b"), 0o755)
	os.WriteFile(filepath.Join(d, ".trun.toml"), []byte("[project]\nname='x'\nconcurrency=2\n[task.test]\nrun='pytest {args}'\n"), 0o644)
	p, err := LoadProject(filepath.Join(d, "a", "b"))
	if err != nil || p == nil || p.Tasks["test"].Run != "pytest {args}" {
		t.Fatalf("%v %+v", err, p)
	}
	if _, n, _ := Concurrency(p.Project.Concurrency); n != 2 {
		t.Errorf("concurrency = %d", n)
	}
	os.Mkdir(filepath.Join(d, "a", ".git"), 0o755) // another repo: it does not inherit
	if p, _ := LoadProject(filepath.Join(d, "a", "b")); p != nil {
		t.Error("it must not leave the repo")
	}
}

// 0004, CA-11: with a typo, empty or deleted, the settings there were stay, also when starting
// again.
func TestLastValid(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	write := func(s string) { os.WriteFile(Path("config.toml"), []byte(s), 0o600) }
	write("[admission]\ncpu_high = 60\ncpu_low = 50\n[cleanup]\nlog_ttl_days = 90\n[profile.x]\npatterns=['a']\noutputs=[]\n")
	g, err := Load()
	if err != nil || SaveValid(g) != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"[cleanup\nlog", "", "  \n", "[admission]\ncpu_high = 10\ncpu_low = 50\n", "[cleanup]\nlog_ttl_days = 0\n"} {
		write(s)
		if g, err := Load(); err == nil || g.Cleanup.LogTTLDays != 90 || g.Admission.CPUHigh != 60 || g.Profiles["x"].Outputs == nil {
			t.Errorf("%q: %v %+v", s, err, g)
		}
	}
	os.Remove(Path("config.toml"))
	if g, err := Load(); err == nil || g.Cleanup.LogTTLDays != 90 {
		t.Errorf("deleted: %v %+v", err, g.Cleanup)
	}
	// When one changes, the file is rebuilt with the ones there were, not with the factory ones.
	for _, s := range []string{"", "-"} {
		if write(s); s == "-" {
			os.Remove(Path("config.toml"))
		}
		if err := Set("admission.admit_spacing_s", "2"); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(Path("config.toml"))
		if g, err := Interpret(string(b)); err != nil || g.Cleanup.LogTTLDays != 90 || g.Admission.CPUHigh != 60 || g.Admission.AdmitSpacingS != 2 || len(g.Profiles) != 1 {
			t.Errorf("made again: %v\n%s", err, b)
		}
	}
	// A missing setting is not a change; a missing profile has indeed been removed.
	write("[admission]\ncpu_low = 40\n")
	if g, err := Load(); err != nil || g.Cleanup.LogTTLDays != 90 || g.Admission.CPUHigh != 60 || g.Admission.CPULow != 40 || len(g.Profiles) != 0 {
		t.Errorf("%v %+v", err, g)
	}
}

// The variables of config.toml hold for every project, and once deleted they stop travelling.
func TestVariables(t *testing.T) {
	g, err := Interpret("[copy]\nvariables = [\"A\"]\nstay_here = [\"B\"]\n")
	if err != nil || !slices.Equal(g.Copy.Travel, []string{"A"}) || !slices.Equal(g.Copy.StayHere, []string{"B"}) {
		t.Fatalf("%+v %v", g.Copy, err)
	}
	if g, err = interpret("[admission]\n", g); err != nil || g.Copy.Travel != nil || g.Copy.StayHere != nil {
		t.Errorf("they still apply: %+v %v", g.Copy, err)
	}
}

func TestShared(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	g := Default()
	n, err := g.Apply(map[string]string{SettingCPU: "[60,50]", SettingCede: CedeDiscreet, SettingAtOnce: `"worktree"`, SettingOutputs: "14"})
	if err != nil {
		t.Fatal(err)
	}
	l, err := Load()
	if err != nil || l.Admission.CPUHigh != 60 || l.Admission.CPULow != 50 || l.Cleanup.LogTTLDays != 14 || l.Admission.Concurrency != "worktree" {
		t.Errorf("%v %+v", err, l)
	}
	for k, v := range l.Shared() {
		if n.Shared()[k] != v {
			t.Errorf("%s: %s in the file, %s in use", k, v, n.Shared()[k])
		}
	}
	for k, v := range map[string]string{SettingCPU: "[50,60]", SettingCede: "x", SettingOutputs: "366", "other": "1"} {
		if m, err := n.Apply(map[string]string{k: v}); err == nil || m.Cleanup != n.Cleanup || m.Admission != n.Admission {
			t.Errorf("%s=%s: %v", k, v, err)
		}
	}
	before, _ := os.ReadFile(Path("config.toml"))
	if m, err := n.Try(map[string]string{SettingPause: "9"}); err != nil || m.Admission.AdmitSpacingS != 9 {
		t.Errorf("%v %+v", err, m.Admission)
	}
	if b, _ := os.ReadFile(Path("config.toml")); string(b) != string(before) {
		t.Errorf("trying it writes:\n%s", b)
	}
	// With a typo, or in a way it cannot change, it holds all the same and the file is not
	// touched.
	for _, x := range []string{"[not this\n", "cleanup = { log_ttl_days = 7 }\n[admission]\ncpu_high = = 85\n", "admission = { cpu_high = 85, cpu_low = 65 }\n"} {
		os.WriteFile(Path("config.toml"), []byte(x), 0o600)
		if m, err := n.Apply(map[string]string{SettingCPU: "[70,65]", SettingOutputs: "21"}); err == nil || m.Admission.CPUHigh != 70 || m.Cleanup.LogTTLDays != 21 {
			t.Errorf("%v %+v", err, m)
		}
		if b, _ := os.ReadFile(Path("config.toml")); string(b) != x {
			t.Errorf("%q leaves\n%s", x, b)
		}
	}
}

// RNF-18: the names of the versions that spoke Spanish are still understood, and what a person
// writes in their projects is never changed.
func TestOldNames(t *testing.T) {
	h := t.TempDir()
	t.Setenv("TRUN_HOME", h)
	path := filepath.Join(h, "config.toml")
	write := func(f, s string) {
		t.Helper()
		if err := os.WriteFile(f, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(path, "[admision]\npresupuesto = 3 # mine\nconcurrencia = 2\n[red]\npuerto = 9001\n[perfil.test]\nvuelta_a_local = \"avisar\"\n")
	g, err := Load()
	if err != nil || g.CoresBudget(8) != 3 || g.Network.Port != 9001 || g.Profiles["test"].LocalFallback != "warn" {
		t.Fatalf("%+v %v", g, err)
	}
	if v, err := ValueOf("red.puerto"); err != nil || v != int64(9001) {
		t.Errorf("%v %v", v, err)
	}
	if err := SetSeveral([][2]string{{"admision.presupuesto", "4"}, {"perfil.test.vuelta_a_local", "prohibir"}}); err != nil {
		t.Fatal(err)
	}
	want := "[admission]\nbudget = 4                    # mine\nconcurrency = 2\n[network]\nport = 9001\n[profile.test]\nlocal_fallback = \"forbid\"\n"
	if b, _ := os.ReadFile(path); string(b) != want {
		t.Errorf("%q", b)
	}
	d := t.TempDir()
	old := "[proyecto]\nnombre = 'x'\nrequiere = ['docker']\n[copia]\nincluir = ['.env.test']\n[tarea.salidas]\nrun = 'x'\nsalidas = ['dist']\nperfil = 'interactivo'\n"
	write(filepath.Join(d, ".trun.toml"), old)
	p, err := LoadProject(d)
	if err != nil || p.Project.Name != "x" || len(p.Project.Requires) != 1 || len(p.Copy.Include) != 1 || len(p.Tasks["salidas"].Outputs) != 1 || p.Tasks["salidas"].Profile != "interactive" {
		t.Fatalf("%+v %v", p, err)
	}
	if b, _ := os.ReadFile(filepath.Join(d, ".trun.toml")); string(b) != old {
		t.Errorf("%q", b)
	}
}

// 0006, R-13 and R-15.
func TestResource(t *testing.T) {
	for _, c := range []struct {
		v    any
		mode string
		n    int
	}{{nil, "resource", 1}, {"resource", "resource", 1}, {"repo", "repo", 1}, {"worktree", "worktree", 1}, {int64(3), "repo", 3}} {
		if m, n, err := Concurrency(c.v); m != c.mode || n != c.n || err != nil {
			t.Errorf("%v: %s %d %v", c.v, m, n, err)
		}
	}
	if g, err := Interpret("[admission]\nfree_ram_pct = 0\n"); err != nil || g.Admission.FreeRAMPct != 0 {
		t.Errorf("0 switches it off: %v %v", g.Admission.FreeRAMPct, err)
	}
	for _, v := range []string{"-1", "95"} {
		if _, err := Interpret("[admission]\nfree_ram_pct = " + v + "\n"); err == nil {
			t.Errorf("%s was taken as good", v)
		}
	}
}

// 0006, R-17: a project may be described without touching it, and what it says goes first.
func TestSection(t *testing.T) {
	g, err := Interpret(`[profile.test]
cores = 3
[project.shop]
concurrency = "repo"
requires = ["docker"]
[project.shop.uses]
script = []
django = ["db"]
[project.shop.copy]
include = [".env"]
[project.shop.task.unit]
run = "vitest run"
uses = ["web"]
`)
	if err != nil {
		t.Fatal(err)
	}
	p, err := g.Of(nil, "/r", "acme/shop", "shop")
	if err != nil || p == nil || p.Root != "/r" || p.File || p.Section == "" {
		t.Fatalf("%+v %v", p, err)
	}
	if p.Project.Concurrency != "repo" || !slices.Equal(p.Project.Requires, []string{"docker"}) || !slices.Equal(p.Copy.Include, []string{".env"}) ||
		p.Uses["script"] == nil || len(p.Uses["script"]) != 0 || !slices.Equal(p.Uses["django"], []string{"db"}) || !slices.Equal(p.Tasks["unit"].Uses, []string{"web"}) {
		t.Errorf("%+v", p)
	}
	if o, err := g.Of(nil, "/r", "acme/other", "other"); o != nil || err != nil {
		t.Errorf("of another project: %+v %v", o, err)
	}

	d := t.TempDir()
	os.WriteFile(filepath.Join(d, ".trun.toml"), []byte("[project]\nname = \"shop\"\n[uses]\ndjango = []\n[task.unit]\nrun = \"vitest run a\"\n"), 0o644)
	own, err := LoadProject(d)
	if err != nil {
		t.Fatal(err)
	}
	p, err = g.Of(own, "/elsewhere", "shop")
	if err != nil || !p.File || p.Root != d || p.Project.Name != "shop" || p.Project.Concurrency != "repo" {
		t.Fatalf("%+v %v", p, err)
	}
	if len(p.Uses["django"]) != 0 || p.Uses["script"] == nil || p.Tasks["unit"].Run != "vitest run a" || !slices.Equal(p.Tasks["unit"].Uses, []string{"web"}) {
		t.Errorf("key by key, the repository goes first: %+v", p)
	}
	for _, bad := range []string{"[project.shop]\nconcurrency = 0\n", "[project.shop.copy]\ninclude = [\"../x\"]\n", "[project.shop.uses]\ndjango = 1\n"} {
		if _, err := Interpret(bad); err == nil || !strings.Contains(err.Error(), "shop") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

// 0007, CA-25: the steps, the check and the test values of a project.
func TestSteps(t *testing.T) {
	load := func(text string) (*Project, error) {
		d := t.TempDir()
		if err := os.WriteFile(filepath.Join(d, ".trun.toml"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return LoadProject(d)
	}
	p, err := load("[dependencies]\nsteps = [{ for = \"python\", in = \"services\", install = \"pip install x\", depends_on = [\"a.txt\"] }]\ncheck = { pytest = \"pytest --collect-only -q\" }\n" +
		"[copy]\nvalues = { SECRET_KEY = \"only-for-tests\" }\n")
	if err != nil || !reflect.DeepEqual(p.Dependencies.Steps, []Step{{"python", "services", "pip install x", []string{"a.txt"}}}) ||
		p.Dependencies.Check["pytest"] != "pytest --collect-only -q" || p.Copy.Values["SECRET_KEY"] != "only-for-tests" {
		t.Fatalf("%+v %v", p, err)
	}
	for text, says := range map[string]string{
		"[dependencies]\ninstall = \"make\"\nsteps = [{ for = \"python\", install = \"x\" }]": "`install` replaces everything",
		"[dependencies]\nsteps = [{ install = \"x\" }]":                                       "step 1 has to say its language",
		"[dependencies]\nsteps = [{ for = \"ruby\", install = \"x\" }]":                       "step 1 has to say its language",
		"[dependencies]\nsteps = [{ for = \"node\" }]":                                        "does not say what to run",
		"[dependencies]\nsteps = [{ for = \"node\", install = \"x\", in = \"../y\" }]":        "is not inside the project",
		"[copy]\nvalues = { \"A B\" = \"very-secret\" }":                                      "is not the name of a variable",
	} {
		if _, err := load(text); err == nil || !strings.Contains(err.Error(), says) || strings.Contains(err.Error(), "very-secret") {
			t.Errorf("%s: %v", text, err)
		}
	}
	// What the project says in its own way rules over its section of config.toml.
	g := Global{Projects: map[string]map[string]any{"web": {"dependencies": map[string]any{"install": "make", "check": map[string]any{"pytest": "x"}}}}}
	if p, err = g.Of(p, p.Root, "web"); err != nil || p.Dependencies.Install != "" || len(p.Dependencies.Steps) != 1 {
		t.Errorf("%+v %v", p, err)
	}
}

// 0011, R-9 and CA-7: how many cores a long test may be given.
func TestTestCoresMax(t *testing.T) {
	if testCoresMax("linux") != 8 || testCoresMax("darwin") != 2 {
		t.Error("by default")
	}
	for n, ok := range map[string]bool{"2": true, "4": true, "8": true, "0": false, "3": false, "16": false, "'8'": false} {
		if g, err := Interpret("[admission]\ntest_cores_max = " + n + "\n"); (err == nil) != ok || ok && fmt.Sprint(g.Admission.TestCoresMax) != n {
			t.Errorf("%s: %d %v", n, g.Admission.TestCoresMax, err)
		}
	}
}
