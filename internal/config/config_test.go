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
		g := PorDefecto()
		g.Admision.Presupuesto = c.p
		if r := g.NucleosPresupuesto(c.n); r != c.e {
			t.Errorf("presupuesto %v de %d núcleos = %d, esperado %d", c.p, c.n, r, c.e)
		}
	}
}

func TestInicialEsElPorDefecto(t *testing.T) {
	g, err := Interpretar(Inicial)
	if err != nil {
		t.Fatal(err)
	}
	if g.Admision != PorDefecto().Admision || g.SO != PorDefecto().SO || g.Panel != PorDefecto().Panel {
		t.Errorf("Inicial y PorDefecto no coinciden: %+v", g)
	}
}

func TestFijar(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	for _, c := range [][2]string{{"admision.cpu_high", "80"}, {"admision.concurrencia", "worktree"}, {"so.nice", "15"}, {"perfil.test.nucleos", "3"}} {
		if err := Fijar(c[0], c[1]); err != nil {
			t.Fatalf("%v: %v", c, err)
		}
	}
	g, err := Cargar()
	if err != nil || g.Admision.CPUHigh != 80 || g.Admision.Concurrencia != "worktree" || g.SO.Nice != 15 || *g.Perfiles["test"].Nucleos != 3 {
		t.Fatalf("%v %+v", err, g)
	}
	antes, _ := os.ReadFile(Ruta("config.toml"))
	if !strings.Contains(string(antes), "# % CPU total: deja de admitir") {
		t.Error("se perdieron los comentarios")
	}
	for _, c := range [][2]string{{"admision.cpu_high", "20"}, {"admision.no_existe", "1"}, {"suelta", "1"}, {"admision.presupuesto", "0"}, {"admision.presupuesto", "1.5"}, {"so.mac_politica", "rara"}, {"admision.concurrencia", "0"}} {
		if Fijar(c[0], c[1]) == nil {
			t.Errorf("%v debería rechazarse", c)
		}
	}
	if d, _ := os.ReadFile(Ruta("config.toml")); string(d) != string(antes) {
		t.Error("un cambio rechazado modificó el fichero")
	}
}

func TestConfigRotaNoImpideTrabajar(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	os.WriteFile(Ruta("config.toml"), []byte("esto no es toml ["), 0o600)
	g, err := Cargar()
	if err == nil || g.Admision != PorDefecto().Admision {
		t.Errorf("err=%v %+v", err, g.Admision)
	}
}

// Un error dice dónde está, sin repetir lo que hay escrito: podría ser un secreto.
func TestErrorEnClaro(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	for _, c := range [][2]string{
		{"[admision]\ncpu_high = = hunter2\n", "línea 2: el valor de cpu_high no vale"},
		{"[admision]\ncpu_high\n", `línea 2: no se entiende "cpu_high"`},
		{"[admision\n", `línea 1: no se entiende "[admision"`},
	} {
		os.WriteFile(Ruta("config.toml"), []byte(c[0]), 0o600)
		if _, err := Cargar(); err == nil || !strings.Contains(err.Error(), c[1]) || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%q: %v", c[0], err)
		}
	}
}

func TestProyecto(t *testing.T) {
	d := t.TempDir()
	os.MkdirAll(filepath.Join(d, "a", "b"), 0o755)
	os.WriteFile(filepath.Join(d, ".trun.toml"), []byte("[proyecto]\nnombre='x'\nconcurrencia=2\n[tarea.test]\nrun='pytest {args}'\n"), 0o644)
	p, err := CargarProyecto(filepath.Join(d, "a", "b"))
	if err != nil || p == nil || p.Tareas["test"].Run != "pytest {args}" {
		t.Fatalf("%v %+v", err, p)
	}
	if _, n, _ := Concurrencia(p.Proyecto.Concurrencia); n != 2 {
		t.Errorf("concurrencia = %d", n)
	}
	os.Mkdir(filepath.Join(d, "a", ".git"), 0o755) // otro repo: no hereda
	if p, _ := CargarProyecto(filepath.Join(d, "a", "b")); p != nil {
		t.Error("no debe salir del repo")
	}
}

// 0004, CA-11: con una errata, vacío o borrado siguen los ajustes que había, también
// al volver a arrancar.
func TestUltimaValida(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	escribir := func(s string) { os.WriteFile(Ruta("config.toml"), []byte(s), 0o600) }
	escribir("[admision]\ncpu_high = 60\ncpu_low = 50\n[limpieza]\nlog_ttl_days = 90\n[perfil.x]\npatrones=['a']\nsalidas=[]\n")
	g, err := Cargar()
	if err != nil || GuardarValida(g) != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"[limpieza\nlog", "", "  \n", "[admision]\ncpu_high = 10\ncpu_low = 50\n", "[limpieza]\nlog_ttl_days = 0\n"} {
		escribir(s)
		if g, err := Cargar(); err == nil || g.Limpieza.LogTTLDays != 90 || g.Admision.CPUHigh != 60 || g.Perfiles["x"].Salidas == nil {
			t.Errorf("%q: %v %+v", s, err, g)
		}
	}
	os.Remove(Ruta("config.toml"))
	if g, err := Cargar(); err == nil || g.Limpieza.LogTTLDays != 90 {
		t.Errorf("borrado: %v %+v", err, g.Limpieza)
	}
	// Al cambiar uno, el fichero se rehace con los que había, no con los de fábrica.
	for _, s := range []string{"", "-"} {
		if escribir(s); s == "-" {
			os.Remove(Ruta("config.toml"))
		}
		if err := Fijar("admision.admit_spacing_s", "2"); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(Ruta("config.toml"))
		if g, err := Interpretar(string(b)); err != nil || g.Limpieza.LogTTLDays != 90 || g.Admision.CPUHigh != 60 || g.Admision.AdmitSpacingS != 2 || len(g.Perfiles) != 1 {
			t.Errorf("rehecho: %v\n%s", err, b)
		}
	}
	// Un ajuste que falta no es un cambio; un perfil que falta sí se ha quitado.
	escribir("[admision]\ncpu_low = 40\n")
	if g, err := Cargar(); err != nil || g.Limpieza.LogTTLDays != 90 || g.Admision.CPUHigh != 60 || g.Admision.CPULow != 40 || len(g.Perfiles) != 0 {
		t.Errorf("%v %+v", err, g)
	}
}

// Las variables de config.toml valen para todos los proyectos, y al borrarlas dejan de viajar.
func TestVariables(t *testing.T) {
	g, err := Interpretar("[copia]\nvariables = [\"A\"]\nse_quedan = [\"B\"]\n")
	if err != nil || !slices.Equal(g.Copia.Viajan, []string{"A"}) || !slices.Equal(g.Copia.SeQuedan, []string{"B"}) {
		t.Fatalf("%+v %v", g.Copia, err)
	}
	if g, err = interpretar("[admision]\n", g); err != nil || g.Copia.Viajan != nil || g.Copia.SeQuedan != nil {
		t.Errorf("siguen: %+v %v", g.Copia, err)
	}
}

func TestCompartidos(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	g := PorDefecto()
	n, err := g.Aplicar(map[string]string{AjusteCPU: "[60,50]", AjusteCeder: CederDiscreto, AjusteALaVez: `"worktree"`, AjusteSalidas: "14"})
	if err != nil {
		t.Fatal(err)
	}
	l, err := Cargar()
	if err != nil || l.Admision.CPUHigh != 60 || l.Admision.CPULow != 50 || l.Limpieza.LogTTLDays != 14 || l.Admision.Concurrencia != "worktree" {
		t.Errorf("%v %+v", err, l)
	}
	for k, v := range l.Compartidos() {
		if n.Compartidos()[k] != v {
			t.Errorf("%s: %s en el fichero, %s en uso", k, v, n.Compartidos()[k])
		}
	}
	for k, v := range map[string]string{AjusteCPU: "[50,60]", AjusteCeder: "x", AjusteSalidas: "366", "otro": "1"} {
		if m, err := n.Aplicar(map[string]string{k: v}); err == nil || m.Limpieza != n.Limpieza || m.Admision != n.Admision {
			t.Errorf("%s=%s: %v", k, v, err)
		}
	}
	antes, _ := os.ReadFile(Ruta("config.toml"))
	if m, err := n.Probar(map[string]string{AjustePausa: "9"}); err != nil || m.Admision.AdmitSpacingS != 9 {
		t.Errorf("%v %+v", err, m.Admision)
	}
	if b, _ := os.ReadFile(Ruta("config.toml")); string(b) != string(antes) {
		t.Errorf("probar escribe:\n%s", b)
	}
	// Con una errata, o de una forma que no se sabe cambiar, vale igual y el fichero no se toca.
	for _, x := range []string{"[esto no\n", "limpieza = { log_ttl_days = 7 }\n[admision]\ncpu_high = = 85\n", "admision = { cpu_high = 85, cpu_low = 65 }\n"} {
		os.WriteFile(Ruta("config.toml"), []byte(x), 0o600)
		if m, err := n.Aplicar(map[string]string{AjusteCPU: "[70,65]", AjusteSalidas: "21"}); err == nil || m.Admision.CPUHigh != 70 || m.Limpieza.LogTTLDays != 21 {
			t.Errorf("%v %+v", err, m)
		}
		if b, _ := os.ReadFile(Ruta("config.toml")); string(b) != x {
			t.Errorf("%q queda\n%s", x, b)
		}
	}
}
