// Package history stores every job in SQLite (RF-72, section 6.5).
package history

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"trun/internal/config"
	"trun/internal/resultado"
)

// Job is the row of the `trabajos` table and also what travels through the API.
type Job struct {
	ID             int             `json:"id"`
	Origin         string          `json:"origen"`
	Repo           string          `json:"repo"`
	Worktree       string          `json:"worktree"`
	Cwd            string          `json:"cwd"`
	Profile        string          `json:"perfil"`
	Runner         string          `json:"runner"`
	CmdOriginal    string          `json:"cmd_original"`
	CmdFinal       string          `json:"cmd_final,omitempty"`
	Machine        string          `json:"maquina,omitempty"`
	CoresRequested int             `json:"nucleos_pedidos"`
	CoresGranted   int             `json:"nucleos_concedidos,omitempty"`
	OSLimit        string          `json:"limite_so,omitempty"`
	State          string          `json:"estado"`
	QueuedAt       time.Time       `json:"t_encolado"`
	StartedAt      time.Time       `json:"t_inicio,omitzero"`
	End            time.Time       `json:"t_fin,omitzero"`
	SyncMS         int64           `json:"t_sync_ms,omitempty"`
	DepsMS         int64           `json:"t_deps_ms,omitempty"`
	ExitCode       *int            `json:"exit_code,omitempty"`
	Tests          *outcome.Digest `json:"tests,omitempty"`
	LocalFallback  string          `json:"vuelta_a_local,omitempty"` // reason; empty = there was none
	SnapshotID     string          `json:"instantanea,omitempty"`
	Log            string          `json:"log,omitempty"`

	// Varios equipos (0003)
	Project        string  `json:"proyecto,omitempty"` // identidad (R-28)
	Fingerprint    string  `json:"huella,omitempty"`   // of the command and its folder: it is "the same one" again
	Key            string  `json:"maquina_clave,omitempty"`
	Network        string  `json:"red,omitempty"`          // empty if it did not leave the machine
	RelaunchedFrom string  `json:"relanzado_de,omitempty"` // machine where it was cut off
	RepeatedFrom   string  `json:"repetido,omitempty"`     // machine where it ran before being checked here
	Journey        []Stage `json:"recorrido,omitempty"`

	// Panel (0004)
	De            string    `json:"de,omitempty"`     // key of the machine that launched it; empty if it is this one
	Turn          int64     `json:"cierre,omitempty"` // turn in which it ended: to bring the others up to date
	Needs         []string  `json:"exige,omitempty"`  // system and tools its project needs
	CancelledFrom string    `json:"cancelado_desde,omitempty"`
	Repeatable    bool      `json:"repetible,omitempty"` // relaunching it does not do the same thing twice
	Loose         bool      `json:"suelto,omitempty"`    // of a folder without a project
	Relaunch      *Relaunch `json:"-"`
}

// Relaunch is what it takes to launch it again. It does not leave this machine.
type Relaunch struct {
	Args   []string `json:"args,omitempty"` // options, `--` if needed, and the command
	Cwd    string   `json:"cwd"`
	Secret bool     `json:"secreto,omitempty"` // the command had one: it has not been stored
}

// Stage is a stretch of a job's life: waiting, copying, installing, running…
type Stage struct {
	Phase    string `json:"fase"`
	Peer     string `json:"equipo,omitempty"`
	Key      string `json:"clave,omitempty"` // the machine's, which may change its name
	MS       int64  `json:"ms"`
	TextLine string `json:"texto,omitempty"`
}

const schema = `CREATE TABLE IF NOT EXISTS trabajos (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	origen TEXT, repo TEXT, worktree TEXT, cwd TEXT, perfil TEXT, runner TEXT,
	cmd_original TEXT, cmd_final TEXT, maquina TEXT,
	nucleos_pedidos INTEGER, nucleos_concedidos INTEGER, limite_so TEXT, estado TEXT,
	t_encolado INTEGER, t_inicio INTEGER, t_fin INTEGER, t_sync_ms INTEGER, t_deps_ms INTEGER,
	exit_code INTEGER, tests_ok INTEGER, tests_fallidos INTEGER, tests_omitidos INTEGER, fallos TEXT,
	vuelta_a_local INTEGER, vuelta_motivo TEXT, instantanea TEXT, log TEXT);
CREATE INDEX IF NOT EXISTS trabajos_fin ON trabajos(t_fin);`

// Columns the table has been gaining: an earlier history gets them empty.
var columns = []string{"proyecto TEXT", "huella TEXT", "maquina_clave TEXT", "red TEXT", "relanzado_de TEXT", "repetido TEXT", "recorrido TEXT",
	"cierre INTEGER", "exige TEXT", "cancelado_desde TEXT", "repetible INTEGER", "relanzar TEXT", "suelto INTEGER"}

// What other machines tell about their finished jobs: the same columns, but each one is named by
// machine and number (0004, R-3).
const peersSchema = `CREATE TABLE IF NOT EXISTS resumenes (de TEXT, id INTEGER, t_fin INTEGER, cierre INTEGER, proyecto TEXT, trabajo TEXT, PRIMARY KEY (de, id));
CREATE INDEX IF NOT EXISTS resumenes_fin ON resumenes(t_fin);
CREATE INDEX IF NOT EXISTS trabajos_cierre ON trabajos(cierre);`

type DB struct{ db *sql.DB }

func (d *DB) extend() error {
	f, err := d.db.Query(`SELECT name FROM pragma_table_info('trabajos')`)
	if err != nil {
		return err
	}
	present := map[string]bool{}
	for f.Next() {
		var n string
		if err := f.Scan(&n); err != nil {
			return err
		}
		present[n] = true
	}
	if err := errors.Join(f.Err(), f.Close()); err != nil {
		return err
	}
	for _, c := range columns {
		n, _, _ := strings.Cut(c, " ")
		if !present[n] {
			if _, err := d.db.Exec(`ALTER TABLE trabajos ADD COLUMN ` + c); err != nil {
				return err
			}
		}
	}
	_, err = d.db.Exec(`CREATE INDEX IF NOT EXISTS trabajos_huella ON trabajos(huella);` + peersSchema)
	return err
}

func Open() (*DB, error) {
	db, err := sql.Open("sqlite", "file:"+config.Path("trun.db")+"?_pragma=busy_timeout(2000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	_ = os.Chmod(config.Path("trun.db"), 0o600)
	d := &DB{db}
	if err := d.extend(); err != nil {
		db.Close()
		return nil, err
	}
	return d, nil
}

func (d *DB) Shut() {
	if d != nil {
		d.db.Close()
	}
}

func toJSON(v any, present bool) any {
	if !present {
		return nil
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func ms(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UnixMilli()
}

// Create reserves the id of a new job.
func (d *DB) Create(t *Job) error {
	r, err := d.db.Exec(`INSERT INTO trabajos (origen, repo, worktree, cwd, perfil, runner, cmd_original, nucleos_pedidos, estado, t_encolado, proyecto, huella, exige, repetible, relanzar, suelto)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, t.Origin, t.Repo, t.Worktree, t.Cwd, t.Profile, t.Runner, t.CmdOriginal, t.CoresRequested, t.State, ms(t.QueuedAt), t.Project, t.Fingerprint,
		toJSON(t.Needs, len(t.Needs) > 0), t.Repeatable, toJSON(t.Relaunch, t.Relaunch != nil), t.Loose)
	if err != nil {
		return err
	}
	id, err := r.LastInsertId()
	t.ID = int(id)
	return err
}

// Save updates what changes during the life of the job.
func (d *DB) Save(t *Job) error {
	var ok, bad, om, failures any
	if t.Tests != nil {
		ok, bad, om, failures = t.Tests.OK, t.Tests.Failed, t.Tests.Skipped, toJSON(t.Tests.Failures, true)
	}
	var output any
	if t.ExitCode != nil {
		output = *t.ExitCode
	}
	// The turn always goes up, even if the clock changes: that way nobody misses one when
	// catching up.
	var closing any
	if !t.End.IsZero() {
		closing = time.Now().UnixMilli()
	}
	err := d.db.QueryRow(`UPDATE trabajos SET runner=?, cmd_final=?, maquina=?, nucleos_concedidos=?, limite_so=?, estado=?, t_inicio=?, t_fin=?,
		t_sync_ms=?, t_deps_ms=?, exit_code=?, tests_ok=?, tests_fallidos=?, tests_omitidos=?, fallos=?, vuelta_a_local=?, vuelta_motivo=?,
		instantanea=?, log=?, maquina_clave=?, red=?, relanzado_de=?, repetido=?, recorrido=?, cancelado_desde=?,
		cierre=CASE WHEN ? IS NULL THEN NULL ELSE COALESCE(cierre, MAX(?, (SELECT COALESCE(MAX(cierre),0)+1 FROM trabajos))) END
		WHERE id=? RETURNING COALESCE(cierre,0)`,
		t.Runner, t.CmdFinal, t.Machine, t.CoresGranted, t.OSLimit, t.State, ms(t.StartedAt), ms(t.End), t.SyncMS, t.DepsMS,
		output, ok, bad, om, failures, t.LocalFallback != "", t.LocalFallback, t.SnapshotID, t.Log,
		t.Key, t.Network, t.RelaunchedFrom, t.RepeatedFrom, toJSON(t.Journey, len(t.Journey) > 0), t.CancelledFrom, closing, closing, t.ID).Scan(&t.Turn)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // it was deleted by hand while running
	}
	return err
}

// Orphans closes the jobs left halfway by a power cut: all but the ones that go on. It says how
// many there were.
func (d *DB) Orphans(stillGoing []int) (int64, error) {
	b, _ := json.Marshal(append([]int{}, stillGoing...))
	r, err := d.db.Exec(`UPDATE trabajos SET estado='cancelado', t_fin=COALESCE(t_inicio, t_encolado), cierre=?+id
		WHERE t_fin IS NULL AND id NOT IN (SELECT value FROM json_each(?))`, time.Now().UnixMilli(), string(b))
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

// StillRunning are the ones that were running on this machine when trund stopped.
func (d *DB) StillRunning(key string) (ids []int, err error) {
	ts, err := d.read(`WHERE t_fin IS NULL AND estado='ejecutando' AND COALESCE(maquina_clave,'') IN ('', ?)`, key)
	for _, t := range ts {
		ids = append(ids, t.ID)
	}
	return ids, err
}

// Recent returns the last n finished jobs.
func (d *DB) Recent(n int) ([]Job, error) {
	return d.read(`WHERE t_fin IS NOT NULL ORDER BY id DESC LIMIT ?`, n)
}

func (d *DB) Uno(id int) (*Job, error) {
	ts, err := d.read(`WHERE id=?`, id)
	if err != nil || len(ts) == 0 {
		return nil, err
	}
	return &ts[0], nil
}

func (d *DB) read(where string, args ...any) ([]Job, error) {
	f, err := d.db.Query(`SELECT id, origen, repo, worktree, cwd, perfil, COALESCE(runner,''), cmd_original, COALESCE(cmd_final,''), COALESCE(maquina,''),
		nucleos_pedidos, COALESCE(nucleos_concedidos,0), COALESCE(limite_so,''), estado, t_encolado, COALESCE(t_inicio,0), COALESCE(t_fin,0),
		exit_code, tests_ok, tests_fallidos, tests_omitidos, COALESCE(fallos,''), COALESCE(vuelta_motivo,''), COALESCE(log,''),
		COALESCE(t_sync_ms,0), COALESCE(t_deps_ms,0), COALESCE(proyecto,''), COALESCE(huella,''), COALESCE(maquina_clave,''), COALESCE(red,''),
		COALESCE(relanzado_de,''), COALESCE(repetido,''), COALESCE(recorrido,''), COALESCE(cierre,t_fin,0), COALESCE(exige,''), COALESCE(cancelado_desde,''),
		COALESCE(repetible,0), COALESCE(relanzar,''), COALESCE(suelto,0) FROM trabajos `+where, args...)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var ts []Job
	for f.Next() {
		var t Job
		var encoded, ini, end int64
		var output, ok, bad, om sql.NullInt64
		var failures, journey, needs, relaunchJob string
		if err := f.Scan(&t.ID, &t.Origin, &t.Repo, &t.Worktree, &t.Cwd, &t.Profile, &t.Runner, &t.CmdOriginal, &t.CmdFinal, &t.Machine,
			&t.CoresRequested, &t.CoresGranted, &t.OSLimit, &t.State, &encoded, &ini, &end, &output, &ok, &bad, &om, &failures, &t.LocalFallback, &t.Log,
			&t.SyncMS, &t.DepsMS, &t.Project, &t.Fingerprint, &t.Key, &t.Network, &t.RelaunchedFrom, &t.RepeatedFrom, &journey,
			&t.Turn, &needs, &t.CancelledFrom, &t.Repeatable, &relaunchJob, &t.Loose); err != nil {
			return nil, err
		}
		t.QueuedAt = time.UnixMilli(encoded)
		if ini > 0 {
			t.StartedAt = time.UnixMilli(ini)
		}
		if end > 0 {
			t.End = time.UnixMilli(end)
		}
		if output.Valid {
			n := int(output.Int64)
			t.ExitCode = &n
		}
		if ok.Valid {
			t.Tests = &outcome.Digest{Runner: t.Runner, OK: int(ok.Int64), Failed: int(bad.Int64), Skipped: int(om.Int64)}
			_ = json.Unmarshal([]byte(failures), &t.Tests.Failures)
		}
		for _, x := range []struct {
			de string
			a  any
		}{{journey, &t.Journey}, {needs, &t.Needs}, {relaunchJob, &t.Relaunch}} {
			if x.de != "" {
				_ = json.Unmarshal([]byte(x.de), x.a)
			}
		}
		ts = append(ts, t)
	}
	return ts, f.Err()
}

// Usual is the median of what that command took the last 5 times, on any machine and not
// counting the copy or the installation (0003, R-4). ok is false without a history.
func (d *DB) Usual(project, fingerprint string) (lasts time.Duration, ok bool) {
	f, err := d.db.Query(`SELECT t_fin-t_inicio-COALESCE(t_sync_ms,0)-COALESCE(t_deps_ms,0) FROM trabajos
		WHERE huella=? AND proyecto=? AND estado IN ('ok','fallido') AND t_inicio IS NOT NULL ORDER BY id DESC LIMIT 5`, fingerprint, project)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	var ds []int64
	for f.Next() {
		var n int64
		if f.Scan(&n) == nil {
			ds = append(ds, n)
		}
	}
	if len(ds) == 0 || f.Err() != nil {
		return 0, false
	}
	slices.Sort(ds)
	return time.Duration(ds[len(ds)/2]) * time.Millisecond, true
}
