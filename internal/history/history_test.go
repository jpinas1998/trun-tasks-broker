package history

import (
	"database/sql"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"trun/internal/outcome"
	"trun/internal/plan"
)

func open(t *testing.T) *DB {
	t.Helper()
	d, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Shut)
	return d
}

// CA-21: the median of the last five times, without the copy or the installation.
func TestUsual(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	d := open(t)
	add := func(lasts time.Duration, sync int64, state string) {
		t.Helper()
		x := &Job{Project: "acme/api", Fingerprint: "h", QueuedAt: time.Now()}
		if err := d.Create(x); err != nil {
			t.Fatal(err)
		}
		x.State, x.StartedAt, x.SyncMS = state, time.UnixMilli(1_700_000_000_000), sync
		x.End = x.StartedAt.Add(lasts + time.Duration(sync)*time.Millisecond)
		x.Journey = []Stage{{Phase: "copy", Peer: "nuc", MS: sync}}
		if err := d.Save(x); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := d.Usual("acme/api", "h"); ok {
		t.Error("without a history it is not known")
	}
	for _, s := range []time.Duration{100, 100, 100, 5, 6, 90, 4, 5} { // 5, 6, 90, 4 and 5 count
		add(s*time.Second, 7000, "ok")
	}
	add(time.Hour, 0, "cancelled")
	if h, ok := d.Usual("acme/api", "h"); !ok || h != 5*time.Second {
		t.Errorf("%s %v", h, ok)
	}
	if _, ok := d.Usual("other/api", "h"); ok {
		t.Error("it is from another project")
	}
	if r, err := d.Recent(1); err != nil || r[0].Journey[0].Peer != "nuc" || r[0].Project != "acme/api" {
		t.Errorf("%+v %v", r, err)
	}
}

// RNF-18: the history of a version that spoke Spanish keeps everything, with the new names, and a
// copy of how it was is left.
func TestOldHistory(t *testing.T) {
	h := t.TempDir()
	t.Setenv("TRUN_HOME", h)
	v, err := sql.Open("sqlite", "file:"+filepath.Join(h, "trun.db"))
	if err != nil {
		t.Fatal(err)
	}
	do := func(q string, args ...any) {
		t.Helper()
		if _, err := v.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	do(oldSchema)
	for _, c := range []string{"proyecto TEXT", "huella TEXT", "maquina_clave TEXT", "red TEXT", "relanzado_de TEXT", "repetido TEXT", "recorrido TEXT",
		"cierre INTEGER", "exige TEXT", "cancelado_desde TEXT", "repetible INTEGER", "relanzar TEXT", "suelto INTEGER"} {
		do(`ALTER TABLE trabajos ADD COLUMN ` + c)
	}
	do(oldPeersSchema)
	do(`INSERT INTO trabajos (origen, repo, worktree, cwd, perfil, runner, cmd_original, cmd_final, maquina, nucleos_pedidos, nucleos_concedidos, estado, t_encolado, t_inicio, t_fin,
		exit_code, tests_ok, tests_fallidos, tests_omitidos, fallos, vuelta_motivo, proyecto, huella, red, recorrido, cierre, exige, relanzar)
		VALUES ('agente: Codex','api','principal','/x','test','pytest','pytest salida','pytest -n 2','nuc',2,2,'cortado',1000,2000,3000,1,4,1,0,?,'x','acme/api','h','wifi local',?,7,'["docker"]',?)`,
		`[{"test":"t_a","fichero":"a.py","linea":3,"mensaje":"copia"}]`, `[{"fase":"espera","ms":5},{"fase":"copia","equipo":"nuc","clave":"k","ms":6,"texto":"salida"}]`,
		`{"args":["pytest","salida"],"cwd":"/x","secreto":true}`)
	do(`INSERT INTO resumenes VALUES ('k', 4, 5000, 9, 'copia', '{"id":4,"origen":"terminal","repo":"copia","perfil":"test","estado":"fallido","t_encolado":"2026-12-28T10:00:00Z","t_inicio":"2026-12-28T10:00:01Z","t_fin":"2026-12-28T10:00:02Z","de":"k","cierre":9}')`)
	v.Close()
	for range 2 {
		d := open(t)
		r, err := d.Recent(5)
		if err != nil || len(r) != 1 {
			t.Fatalf("%+v %v", r, err)
		}
		x := r[0]
		if x.Origin != "agent: Codex" || x.Worktree != "main" || x.State != "cut_off" || x.Network != "local Wi-Fi" || x.CmdOriginal != "pytest salida" || x.Machine != "nuc" || x.CoresGranted != 2 || x.Turn != 7 ||
			x.Journey[0].Phase != "wait" || x.Journey[1] != (Stage{Phase: "copy", Peer: "nuc", Key: "k", MS: 6, TextLine: "salida"}) || x.Tests.Failed != 1 || x.Tests.Failures[0].Msg != "copia" || x.Tests.Failures[0].Line != 3 ||
			x.Relaunch.Args[1] != "salida" || !x.Relaunch.Secret || x.Needs[0] != "docker" || x.LocalFallback != "x" {
			t.Errorf("%+v %+v %+v", x, x.Tests, x.Relaunch)
		}
		g, err := d.Guest("k", 4)
		if err != nil || g.State != "failed" || g.Repo != "copia" || g.Turn != 9 || g.From != "k" || d.TurnOf("k") != 9 {
			t.Errorf("%+v %v", g, err)
		}
		if err := d.Create(&Job{QueuedAt: time.Now(), State: "queued"}); err != nil {
			t.Error(err)
		}
		d.Shut()
	}
	v, _ = sql.Open("sqlite", "file:"+filepath.Join(h, "before-english", "trun.db"))
	defer v.Close()
	var state string
	if err := v.QueryRow(`SELECT estado FROM trabajos`).Scan(&state); err != nil || state != "cortado" {
		t.Errorf("the copy: %q %v", state, err)
	}
}

const oldSchema = `CREATE TABLE IF NOT EXISTS trabajos (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	origen TEXT, repo TEXT, worktree TEXT, cwd TEXT, perfil TEXT, runner TEXT,
	cmd_original TEXT, cmd_final TEXT, maquina TEXT,
	nucleos_pedidos INTEGER, nucleos_concedidos INTEGER, limite_so TEXT, estado TEXT,
	t_encolado INTEGER, t_inicio INTEGER, t_fin INTEGER, t_sync_ms INTEGER, t_deps_ms INTEGER,
	exit_code INTEGER, tests_ok INTEGER, tests_fallidos INTEGER, tests_omitidos INTEGER, fallos TEXT,
	vuelta_a_local INTEGER, vuelta_motivo TEXT, instantanea TEXT, log TEXT);
CREATE INDEX IF NOT EXISTS trabajos_fin ON trabajos(t_fin);`

const oldPeersSchema = `CREATE TABLE IF NOT EXISTS resumenes (de TEXT, id INTEGER, t_fin INTEGER, cierre INTEGER, proyecto TEXT, trabajo TEXT, PRIMARY KEY (de, id));
CREATE INDEX IF NOT EXISTS resumenes_fin ON resumenes(t_fin);
CREATE INDEX IF NOT EXISTS trabajos_cierre ON trabajos(cierre);`

// A history from the previous version is kept and gains the new columns.
func TestEarlierHistory(t *testing.T) {
	h := t.TempDir()
	t.Setenv("TRUN_HOME", h)
	v, err := sql.Open("sqlite", "file:"+filepath.Join(h, "trun.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.Exec(schema + `INSERT INTO jobs (origin, repo, worktree, cwd, profile, cmd_original, cores_requested, state, t_queued, t_start, t_end, exit_code)
		VALUES ('terminal','api','main','/x','test','pytest',2,'ok',1,2,3,0)`); err != nil {
		t.Fatal(err)
	}
	v.Close()
	for range 2 { // also the second time it is opened
		d := open(t)
		if r, err := d.Recent(5); err != nil || len(r) != 1 || r[0].Repo != "api" || r[0].Network != "" {
			t.Fatalf("%+v %v", r, err)
		}
	}
	if st, _ := os.Stat(filepath.Join(h, "trun.db")); st.Mode().Perm() != 0o600 {
		t.Error("permissions of the history")
	}
}

// 0004, CA-18 and CA-22: what belongs to another machine is named by machine and number, counts
// once, is brought up to date by turns and belongs to its key, not to its name.
func TestSeveralMachines(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	d := open(t)
	now := time.Now().Truncate(time.Millisecond)
	add := func(state, key string, ago time.Duration) *Job {
		x := &Job{Project: "acme/api", Repo: "api", Runner: "pytest", CmdOriginal: "pytest", QueuedAt: now.Add(-ago - 3*time.Second),
			Relaunch: &Relaunch{Args: []string{"pytest"}, Cwd: "/x"}, Needs: []string{"python"}}
		if err := d.Create(x); err != nil {
			t.Fatal(err)
		}
		x.State, x.Key, x.Machine, x.CoresGranted, x.Log = state, key, "name back then", 2, "/x.log"
		x.StartedAt, x.End = now.Add(-ago), now.Add(-ago+time.Second)
		x.Tests = &outcome.Digest{Runner: "pytest", OK: 3, Failed: 1, Failures: []outcome.Failure{{Test: "t", Msg: "what it prints"}}}
		if err := d.Save(x); err != nil {
			t.Fatal(err)
		}
		return x
	}
	a, b := add("ok", "self", 3*time.Minute), add("failed", "other", time.Minute)
	without := &Job{QueuedAt: now, State: "cancelled"} // it never got to start
	_ = d.Create(without)
	without.End = now
	_ = d.Save(without)
	if b.Turn <= a.Turn {
		t.Errorf("turns %d and %d", a.Turn, b.Turn)
	}
	b.Network = "local Wi-Fi"
	before := b.Turn
	if _ = d.Save(b); b.Turn != before {
		t.Error("saving again does not change the turn")
	}
	ts, err := d.ClosedSince(0, now.Add(-time.Hour), 10)
	if err != nil || len(ts) != 2 || ts[0].ID != a.ID || ts[1].Log+ts[1].Cwd != "" || ts[1].Relaunch != nil || ts[1].Tests.Failures != nil || ts[1].Tests.Failed != 1 {
		t.Fatalf("%+v %v", ts, err)
	}
	if ts, _ := d.ClosedSince(a.Turn, now.Add(-time.Hour), 10); len(ts) != 1 || ts[0].ID != b.ID {
		t.Errorf("%+v", ts)
	}
	// The other one has the same numbers.
	for range 2 {
		if err := d.Receive("nuc", ts); err != nil {
			t.Fatal(err)
		}
	}
	if n := d.TurnOf("nuc"); n != b.Turn || d.TurnOf("other") != 0 {
		t.Errorf("turn %d", n)
	}
	every, err := d.Finished(Filter{})
	if err != nil || len(every) != 4 || every[0].ID != b.ID || every[3].ID != a.ID {
		t.Fatalf("%d %v", len(every), err)
	}
	if x, _ := d.Guest("nuc", b.ID); x == nil || x.From != "nuc" || x.Key != "other" {
		t.Errorf("%+v", x)
	}
	if x, _ := d.One(b.ID); x.From != "" || x.Relaunch == nil || x.Relaunch.Cwd != "/x" || x.Needs[0] != "python" {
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
		t.Error("on leaving the group, what belongs to the others is forgotten")
	}
}

// 0009, CA-2 and CA-3: which runs say what a job is expected to use.
func TestExpected(t *testing.T) {
	now := time.Now()
	type run struct {
		command string
		average float64
		change  func(*Job)
	}
	expects := func(cores int, runs ...run) (plan.Tenths, bool) {
		t.Helper()
		t.Setenv("TRUN_HOME", t.TempDir())
		d := open(t)
		for _, r := range runs {
			const lasts = 10 * time.Second
			x := &Job{Project: "acme/web", Fingerprint: r.command, Kind: "vitest", CoresRequested: 2, QueuedAt: now.Add(-time.Hour), Measures: &Measures{}}
			if err := d.Create(x); err != nil {
				t.Fatal(err)
			}
			x.State, x.CoresGranted, x.StartedAt, x.End = "ok", 2, now.Add(-time.Hour), now.Add(-time.Hour).Add(lasts)
			x.Measures.CPUMS = int64(r.average * float64(lasts.Milliseconds()))
			if r.change != nil {
				r.change(x)
			}
			if err := d.Save(x); err != nil {
				t.Fatal(err)
			}
		}
		return d.Expected("acme/web", "h", "vitest", cores, now)
	}
	own := run{"h", 0.8, nil}
	but := func(f func(*Job)) run { return run{"h", 1.9, f} }
	for what, c := range map[string]struct {
		cores     int
		runs      []run
		uses      float64
		ofCommand bool
	}{
		"its last runs":                      {2, []run{own, own, own}, 0.8, true},
		"without a history":                  {2, nil, 0, false},
		"with fewer cores than it asks for":  {8, []run{own, own, own}, 0, false},
		"one is not enough":                  {2, []run{own}, 0, false},
		"the most of the last 20":            {2, append([]run{{"h", 1.7, nil}}, slices.Repeat([]run{own}, 20)...), 0.8, true},
		"cancelled":                          {2, []run{own, own, but(func(x *Job) { x.State = "cancelled" })}, 0.8, true},
		"out of time":                        {2, []run{own, own, but(func(x *Job) { x.State = "timeout" })}, 0.8, true},
		"not measured":                       {2, []run{own, own, but(func(x *Job) { x.Measures.CPUMS = 0 })}, 0.8, true},
		"without measures":                   {2, []run{own, own, but(func(x *Job) { x.Measures = nil })}, 0.8, true},
		"of long ago":                        {2, []run{own, own, but(func(x *Job) { x.StartedAt, x.End = x.StartedAt.AddDate(0, 0, -31), x.End.AddDate(0, 0, -31) })}, 0.8, true},
		"it failed: it counts":               {2, []run{own, own, but(func(x *Job) { x.State = "failed" })}, 1.9, true},
		"repeated: only the one that counts": {2, []run{own, own, but(func(x *Job) { x.Measures.InvalidMS = 12000 })}, 0.8, true},
		"without the copy":                   {2, []run{own, own, but(func(x *Job) { x.Measures.CPUMS, x.SyncMS, x.DepsMS = 6000, 3000, 2000 })}, 1.2, true},
		"without bringing its files back":    {2, []run{own, own, but(func(x *Job) { x.Measures.CPUMS, x.Measures.RanMS = 6000, 5000 })}, 1.2, true},
		"with more than it asked for":        {2, []run{own, own, but(func(x *Job) { x.CoresGranted = 4 })}, 0.8, true}, // 0011, R-5
		"of its runner":                      {2, append(slices.Repeat([]run{{"x", 0.9, nil}}, 18), run{"y", 2, nil}, run{"y", 2, nil}), 0.9, false},
	} {
		if uses, ofCommand := expects(c.cores, c.runs...); uses != plan.TenthsOf(c.uses) || ofCommand != c.ofCommand {
			t.Errorf("%s: %s %v, and it should be %v", what, uses, ofCommand, c.uses)
		}
	}
}

// 0009, R-9: what was taken counts as reserved; the ones from before, what they were granted.
func TestReservedByWhatIsTaken(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	d := open(t)
	for _, taken := range []float64{1.2, 0} {
		x := &Job{Project: "acme/web", Runner: "vitest", QueuedAt: time.Now()}
		if err := d.Create(x); err != nil {
			t.Fatal(err)
		}
		x.State, x.CoresGranted, x.Taken, x.End = "ok", 4, plan.TenthsOf(taken), time.Now()
		x.StartedAt = x.End.Add(-time.Hour)
		if err := d.Save(x); err != nil {
			t.Fatal(err)
		}
	}
	r, err := d.Stats(time.Now().Add(-2 * time.Hour))
	if err != nil || len(r) != 1 || math.Abs(r[0].ReservedHours-5.2) > 0.01 || math.Abs(r[0].GrantedHours-8) > 0.01 {
		t.Errorf("%+v %v", r, err)
	}
}
