package historial

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"trun/internal/resultado"
)

func abrir(t *testing.T) *DB {
	t.Helper()
	d, err := Abrir()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Cerrar)
	return d
}

// CA-21: la mediana de las últimas cinco veces, sin la copia ni la instalación.
func TestHabitual(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	d := abrir(t)
	pon := func(dura time.Duration, sync int64, estado string) {
		t.Helper()
		x := &Trabajo{Proyecto: "acme/api", Huella: "h", Encolado: time.Now()}
		if err := d.Crear(x); err != nil {
			t.Fatal(err)
		}
		x.Estado, x.Inicio, x.SyncMS = estado, time.UnixMilli(1_700_000_000_000), sync
		x.Fin = x.Inicio.Add(dura + time.Duration(sync)*time.Millisecond)
		x.Recorrido = []Etapa{{Fase: "copia", Equipo: "nuc", MS: sync}}
		if err := d.Guardar(x); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := d.Habitual("acme/api", "h"); ok {
		t.Error("sin historial no se sabe")
	}
	for _, s := range []time.Duration{100, 100, 100, 5, 6, 90, 4, 5} { // cuentan 5, 6, 90, 4 y 5
		pon(s*time.Second, 7000, "ok")
	}
	pon(time.Hour, 0, "cancelado")
	if h, ok := d.Habitual("acme/api", "h"); !ok || h != 5*time.Second {
		t.Errorf("%s %v", h, ok)
	}
	if _, ok := d.Habitual("otro/api", "h"); ok {
		t.Error("es de otro proyecto")
	}
	if r, err := d.Recientes(1); err != nil || r[0].Recorrido[0].Equipo != "nuc" || r[0].Proyecto != "acme/api" {
		t.Errorf("%+v %v", r, err)
	}
}

// Un historial de la versión anterior se conserva y gana las columnas nuevas.
func TestHistorialAnterior(t *testing.T) {
	h := t.TempDir()
	t.Setenv("TRUN_HOME", h)
	v, err := sql.Open("sqlite", "file:"+filepath.Join(h, "trun.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.Exec(esquema + `INSERT INTO trabajos (origen, repo, worktree, cwd, perfil, cmd_original, nucleos_pedidos, estado, t_encolado, t_inicio, t_fin, exit_code)
		VALUES ('terminal','api','principal','/x','test','pytest',2,'ok',1,2,3,0)`); err != nil {
		t.Fatal(err)
	}
	v.Close()
	for range 2 { // también la segunda vez que se abre
		d := abrir(t)
		if r, err := d.Recientes(5); err != nil || len(r) != 1 || r[0].Repo != "api" || r[0].Red != "" {
			t.Fatalf("%+v %v", r, err)
		}
	}
	if st, _ := os.Stat(filepath.Join(h, "trun.db")); st.Mode().Perm() != 0o600 {
		t.Error("permisos del historial")
	}
}

// 0004, CA-18 y CA-22: lo de otro equipo se nombra por equipo y número, cuenta una vez, se
// pone al día por turnos y es de su clave, no de su nombre.
func TestVariosEquipos(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	d := abrir(t)
	ahora := time.Now().Truncate(time.Millisecond)
	pon := func(estado, clave string, hace time.Duration) *Trabajo {
		x := &Trabajo{Proyecto: "acme/api", Repo: "api", Runner: "pytest", CmdOriginal: "pytest", Encolado: ahora.Add(-hace - 3*time.Second),
			Relanzar: &Relanzar{Args: []string{"pytest"}, Cwd: "/x"}, Exige: []string{"python"}}
		if err := d.Crear(x); err != nil {
			t.Fatal(err)
		}
		x.Estado, x.Clave, x.Maquina, x.NucleosConcedidos, x.Log = estado, clave, "nombre de entonces", 2, "/x.log"
		x.Inicio, x.Fin = ahora.Add(-hace), ahora.Add(-hace+time.Second)
		x.Tests = &resultado.Resumen{Runner: "pytest", OK: 3, Fallidos: 1, Fallos: []resultado.Fallo{{Test: "t", Mensaje: "lo que imprime"}}}
		if err := d.Guardar(x); err != nil {
			t.Fatal(err)
		}
		return x
	}
	a, b := pon("ok", "yo", 3*time.Minute), pon("fallido", "otro", time.Minute)
	sin := &Trabajo{Encolado: ahora, Estado: "cancelado"} // no llegó a empezar
	_ = d.Crear(sin)
	sin.Fin = ahora
	_ = d.Guardar(sin)
	if b.Cierre <= a.Cierre {
		t.Errorf("turnos %d y %d", a.Cierre, b.Cierre)
	}
	b.Red = "wifi local"
	antes := b.Cierre
	if _ = d.Guardar(b); b.Cierre != antes {
		t.Error("guardar otra vez no cambia el turno")
	}
	ts, err := d.Cerrados(0, ahora.Add(-time.Hour), 10)
	if err != nil || len(ts) != 2 || ts[0].ID != a.ID || ts[1].Log+ts[1].Cwd != "" || ts[1].Relanzar != nil || ts[1].Tests.Fallos != nil || ts[1].Tests.Fallidos != 1 {
		t.Fatalf("%+v %v", ts, err)
	}
	if ts, _ := d.Cerrados(a.Cierre, ahora.Add(-time.Hour), 10); len(ts) != 1 || ts[0].ID != b.ID {
		t.Errorf("%+v", ts)
	}
	// El otro tiene los mismos números.
	for range 2 {
		if err := d.Recibir("nuc", ts); err != nil {
			t.Fatal(err)
		}
	}
	if n := d.Turno("nuc"); n != b.Cierre || d.Turno("otro") != 0 {
		t.Errorf("turno %d", n)
	}
	todos, err := d.Terminados(Filtro{})
	if err != nil || len(todos) != 4 || todos[0].ID != b.ID || todos[3].ID != a.ID {
		t.Fatalf("%d %v", len(todos), err)
	}
	if x, _ := d.Ajeno("nuc", b.ID); x == nil || x.De != "nuc" || x.Clave != "otro" {
		t.Errorf("%+v", x)
	}
	if x, _ := d.Uno(b.ID); x.De != "" || x.Relanzar == nil || x.Relanzar.Cwd != "/x" || x.Exige[0] != "python" {
		t.Errorf("%+v", x)
	}
	if ts, _ := d.Terminados(Filtro{Fallos: true, N: 1}); len(ts) != 1 || !ts[0].Mal() {
		t.Errorf("%+v", ts)
	}
	if ts, _ := d.Terminados(Filtro{Antes: a.Fin, N: 10}); len(ts) != 2 {
		t.Errorf("%d", len(ts))
	}
	f, err := d.Estadisticas(ahora.Add(-time.Hour))
	if err != nil || len(f) != 1 || f[0].Ejecuciones != 4 || f[0].FallosPct != 50 || f[0].EsperaS < 2.9 || f[0].EsperaS > 3.1 {
		t.Errorf("%+v %v", f, err)
	}
	if _ = d.OlvidarAjenos(); d.Turno("nuc") != 0 {
		t.Error("al dejar el grupo se olvida lo de los demás")
	}
}
