package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPresupuesto(t *testing.T) {
	for _, c := range []struct {
		p    any
		n, e int
	}{{0.75, 8, 6}, {0.75, 16, 12}, {0.75, 1, 1}, {int64(4), 8, 4}, {int64(99), 8, 8}, {int64(1), 8, 1}, {1.0, 8, 8}, {0.1, 4, 1}} {
		g := Default()
		g.Admission.Budget = c.p
		if r := g.CoresBudget(c.n); r != c.e {
			t.Errorf("presupuesto %v de %d núcleos = %d, esperado %d", c.p, c.n, r, c.e)
		}
	}
}

func TestInicialEsElPorDefecto(t *testing.T) {
	g, err := Interpret(Initial)
	if err != nil {
		t.Fatal(err)
	}
	if g.Admission != Default().Admission || g.SO != Default().SO || g.Panel != Default().Panel {
		t.Errorf("Inicial y PorDefecto no coinciden: %+v", g)
	}
}

func TestFijar(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	for _, c := range [][2]string{{"admision.cpu_high", "80"}, {"admision.concurrencia", "worktree"}, {"so.nice", "15"}, {"perfil.test.nucleos", "3"}} {
		if err := Set(c[0], c[1]); err != nil {
			t.Fatalf("%v: %v", c, err)
		}
	}
	g, err := Load()
	if err != nil || g.Admission.CPUHigh != 80 || g.Admission.Concurrency != "worktree" || g.SO.Nice != 15 || *g.Profiles["test"].Cores != 3 {
		t.Fatalf("%v %+v", err, g)
	}
	before, _ := os.ReadFile(Path("config.toml"))
	if !strings.Contains(string(before), "# % CPU total: deja de admitir") {
		t.Error("se perdieron los comentarios")
	}
	for _, c := range [][2]string{{"admision.cpu_high", "20"}, {"admision.no_existe", "1"}, {"suelta", "1"}, {"admision.presupuesto", "0"}, {"admision.presupuesto", "1.5"}, {"so.mac_politica", "rara"}, {"admision.concurrencia", "0"}} {
		if Set(c[0], c[1]) == nil {
			t.Errorf("%v debería rechazarse", c)
		}
	}
	if d, _ := os.ReadFile(Path("config.toml")); string(d) != string(before) {
		t.Error("un cambio rechazado modificó el fichero")
	}
}

func TestConfigRotaNoImpideTrabajar(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	os.WriteFile(Path("config.toml"), []byte("esto no es toml ["), 0o600)
	g, err := Load()
	if err == nil || g.Admission != Default().Admission {
		t.Errorf("err=%v %+v", err, g.Admission)
	}
}

// An error says where it is, without repeating what is written: it could be a secret.
func TestErrorEnClaro(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	for _, c := range [][2]string{
		{"[admision]\ncpu_high = = hunter2\n", "línea 2: el valor de cpu_high no vale"},
		{"[admision]\ncpu_high\n", `línea 2: no se entiende "cpu_high"`},
		{"[admision\n", `línea 1: no se entiende "[admision"`},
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
	os.WriteFile(filepath.Join(d, ".trun.toml"), []byte("[proyecto]\nnombre='x'\nconcurrencia=2\n[tarea.test]\nrun='pytest {args}'\n"), 0o644)
	p, err := LoadProject(filepath.Join(d, "a", "b"))
	if err != nil || p == nil || p.Tasks["test"].Run != "pytest {args}" {
		t.Fatalf("%v %+v", err, p)
	}
	if _, n, _ := Concurrency(p.Project.Concurrency); n != 2 {
		t.Errorf("concurrencia = %d", n)
	}
	os.Mkdir(filepath.Join(d, "a", ".git"), 0o755) // otro repo: no hereda
	if p, _ := LoadProject(filepath.Join(d, "a", "b")); p != nil {
		t.Error("no debe salir del repo")
	}
}

// 0004, CA-11: with a typo, empty or deleted, the settings there were stay, also when starting
// again.
func TestUltimaValida(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	write := func(s string) { os.WriteFile(Path("config.toml"), []byte(s), 0o600) }
	write("[admision]\ncpu_high = 60\ncpu_low = 50\n[limpieza]\nlog_ttl_days = 90\n[perfil.x]\npatrones=['a']\nsalidas=[]\n")
	g, err := Load()
	if err != nil || SaveValid(g) != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"[limpieza\nlog", "", "  \n", "[admision]\ncpu_high = 10\ncpu_low = 50\n", "[limpieza]\nlog_ttl_days = 0\n"} {
		write(s)
		if g, err := Load(); err == nil || g.Cleanup.LogTTLDays != 90 || g.Admission.CPUHigh != 60 || g.Profiles["x"].Outputs == nil {
			t.Errorf("%q: %v %+v", s, err, g)
		}
	}
	os.Remove(Path("config.toml"))
	if g, err := Load(); err == nil || g.Cleanup.LogTTLDays != 90 {
		t.Errorf("borrado: %v %+v", err, g.Cleanup)
	}
	// When one changes, the file is rebuilt with the ones there were, not with the factory ones.
	for _, s := range []string{"", "-"} {
		if write(s); s == "-" {
			os.Remove(Path("config.toml"))
		}
		if err := Set("admision.admit_spacing_s", "2"); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(Path("config.toml"))
		if g, err := Interpret(string(b)); err != nil || g.Cleanup.LogTTLDays != 90 || g.Admission.CPUHigh != 60 || g.Admission.AdmitSpacingS != 2 || len(g.Profiles) != 1 {
			t.Errorf("rehecho: %v\n%s", err, b)
		}
	}
	// A missing setting is not a change; a missing profile has indeed been removed.
	write("[admision]\ncpu_low = 40\n")
	if g, err := Load(); err != nil || g.Cleanup.LogTTLDays != 90 || g.Admission.CPUHigh != 60 || g.Admission.CPULow != 40 || len(g.Profiles) != 0 {
		t.Errorf("%v %+v", err, g)
	}
}

// The variables of config.toml hold for every project, and once deleted they stop travelling.
func TestVariables(t *testing.T) {
	g, err := Interpret("[copia]\nvariables = [\"A\"]\nse_quedan = [\"B\"]\n")
	if err != nil || !slices.Equal(g.Copy.Travel, []string{"A"}) || !slices.Equal(g.Copy.StayHere, []string{"B"}) {
		t.Fatalf("%+v %v", g.Copy, err)
	}
	if g, err = interpret("[admision]\n", g); err != nil || g.Copy.Travel != nil || g.Copy.StayHere != nil {
		t.Errorf("siguen: %+v %v", g.Copy, err)
	}
}

func TestCompartidos(t *testing.T) {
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
			t.Errorf("%s: %s en el fichero, %s en uso", k, v, n.Shared()[k])
		}
	}
	for k, v := range map[string]string{SettingCPU: "[50,60]", SettingCede: "x", SettingOutputs: "366", "otro": "1"} {
		if m, err := n.Apply(map[string]string{k: v}); err == nil || m.Cleanup != n.Cleanup || m.Admission != n.Admission {
			t.Errorf("%s=%s: %v", k, v, err)
		}
	}
	before, _ := os.ReadFile(Path("config.toml"))
	if m, err := n.Try(map[string]string{SettingPause: "9"}); err != nil || m.Admission.AdmitSpacingS != 9 {
		t.Errorf("%v %+v", err, m.Admission)
	}
	if b, _ := os.ReadFile(Path("config.toml")); string(b) != string(before) {
		t.Errorf("probar escribe:\n%s", b)
	}
	// With a typo, or in a way it cannot change, it holds all the same and the file is not
	// touched.
	for _, x := range []string{"[esto no\n", "limpieza = { log_ttl_days = 7 }\n[admision]\ncpu_high = = 85\n", "admision = { cpu_high = 85, cpu_low = 65 }\n"} {
		os.WriteFile(Path("config.toml"), []byte(x), 0o600)
		if m, err := n.Apply(map[string]string{SettingCPU: "[70,65]", SettingOutputs: "21"}); err == nil || m.Admission.CPUHigh != 70 || m.Cleanup.LogTTLDays != 21 {
			t.Errorf("%v %+v", err, m)
		}
		if b, _ := os.ReadFile(Path("config.toml")); string(b) != x {
			t.Errorf("%q queda\n%s", x, b)
		}
	}
}
