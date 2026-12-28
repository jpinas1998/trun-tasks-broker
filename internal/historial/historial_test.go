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
	d, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Shut)
	return d
}

// CA-21: la mediana de las últimas cinco veces, sin la copia ni la instalación.
func TestHabitual(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	d := abrir(t)
	pon := func(dura time.Duration, sync int64, estado string) {
		t.Helper()
		x := &Job{Project: "acme/api", Fingerprint: "h", QueuedAt: time.Now()}
		if err := d.Create(x); err != nil {
			t.Fatal(err)
		}
		x.State, x.StartedAt, x.SyncMS = estado, time.UnixMilli(1_700_000_000_000), sync
		x.End = x.StartedAt.Add(dura + time.Duration(sync)*time.Millisecond)
		x.Journey = []Stage{{Phase: "copia", Peer: "nuc", MS: sync}}
		if err := d.Save(x); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := d.Usual("acme/api", "h"); ok {
		t.Error("sin historial no se sabe")
	}
	for _, s := range []time.Duration{100, 100, 100, 5, 6, 90, 4, 5} { // cuentan 5, 6, 90, 4 y 5
		pon(s*time.Second, 7000, "ok")
	}
	pon(time.Hour, 0, "cancelado")
	if h, ok := d.Usual("acme/api", "h"); !ok || h != 5*time.Second {
		t.Errorf("%s %v", h, ok)
	}
	if _, ok := d.Usual("otro/api", "h"); ok {
		t.Error("es de otro proyecto")
	}
	if r, err := d.Recent(1); err != nil || r[0].Journey[0].Peer != "nuc" || r[0].Project != "acme/api" {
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
		if r, err := d.Recent(5); err != nil || len(r) != 1 || r[0].Repo != "api" || r[0].Network != "" {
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
	now := time.Now().Truncate(time.Millisecond)
	pon := func(estado, key string, hace time.Duration) *Job {
		x := &Job{Project: "acme/api", Repo: "api", Runner: "pytest", CmdOriginal: "pytest", QueuedAt: now.Add(-hace - 3*time.Second),
			Relaunch: &Relaunch{Args: []string{"pytest"}, Cwd: "/x"}, Needs: []string{"python"}}
		if err := d.Create(x); err != nil {
			t.Fatal(err)
		}
		x.State, x.Key, x.Machine, x.CoresGranted, x.Log = estado, key, "nombre de entonces", 2, "/x.log"
		x.StartedAt, x.End = now.Add(-hace), now.Add(-hace+time.Second)
		x.Tests = &resultado.Digest{Runner: "pytest", OK: 3, Failed: 1, Failures: []resultado.Failure{{Test: "t", Msg: "lo que imprime"}}}
		if err := d.Save(x); err != nil {
			t.Fatal(err)
		}
		return x
	}
	a, b := pon("ok", "yo", 3*time.Minute), pon("fallido", "otro", time.Minute)
	sin := &Job{QueuedAt: now, State: "cancelado"} // no llegó a empezar
	_ = d.Create(sin)
	sin.End = now
	_ = d.Save(sin)
	if b.Turn <= a.Turn {
		t.Errorf("turnos %d y %d", a.Turn, b.Turn)
	}
	b.Network = "wifi local"
	before := b.Turn
	if _ = d.Save(b); b.Turn != before {
		t.Error("guardar otra vez no cambia el turno")
	}
	ts, err := d.ClosedSince(0, now.Add(-time.Hour), 10)
	if err != nil || len(ts) != 2 || ts[0].ID != a.ID || ts[1].Log+ts[1].Cwd != "" || ts[1].Relaunch != nil || ts[1].Tests.Failures != nil || ts[1].Tests.Failed != 1 {
		t.Fatalf("%+v %v", ts, err)
	}
	if ts, _ := d.ClosedSince(a.Turn, now.Add(-time.Hour), 10); len(ts) != 1 || ts[0].ID != b.ID {
		t.Errorf("%+v", ts)
	}
	// El otro tiene los mismos números.
	for range 2 {
		if err := d.Receive("nuc", ts); err != nil {
			t.Fatal(err)
		}
	}
	if n := d.TurnOf("nuc"); n != b.Turn || d.TurnOf("otro") != 0 {
		t.Errorf("turno %d", n)
	}
	every, err := d.Finished(Filter{})
	if err != nil || len(every) != 4 || every[0].ID != b.ID || every[3].ID != a.ID {
		t.Fatalf("%d %v", len(every), err)
	}
	if x, _ := d.Guest("nuc", b.ID); x == nil || x.De != "nuc" || x.Key != "otro" {
		t.Errorf("%+v", x)
	}
	if x, _ := d.Uno(b.ID); x.De != "" || x.Relaunch == nil || x.Relaunch.Cwd != "/x" || x.Needs[0] != "python" {
		t.Errorf("%+v", x)
	}
	if ts, _ := d.Finished(Filter{Failures: true, N: 1}); len(ts) != 1 || !ts[0].Bad() {
		t.Errorf("%+v", ts)
	}
	if ts, _ := d.Finished(Filter{Before: a.End, N: 10}); len(ts) != 2 {
		t.Errorf("%d", len(ts))
	}
	f, err := d.Stats(now.Add(-time.Hour))
	if err != nil || len(f) != 1 || f[0].Runs != 4 || f[0].FailuresPct != 50 || f[0].WaitS < 2.9 || f[0].WaitS > 3.1 {
		t.Errorf("%+v %v", f, err)
	}
	if _ = d.ForgetPeers(); d.TurnOf("nuc") != 0 {
		t.Error("al dejar el grupo se olvida lo de los demás")
	}
}
