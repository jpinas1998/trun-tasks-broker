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

	"trun/core/config"
	"trun/core/outcome"
	"trun/core/plan"
	"trun/core/share"
)

// Job is the row of the `jobs` table and also what travels through the API.
type Job struct {
	ID             int             `json:"id"`
	Origin         string          `json:"origin"`
	Repo           string          `json:"repo"`
	Worktree       string          `json:"worktree"`
	Cwd            string          `json:"cwd"`
	Profile        string          `json:"profile"`
	Runner         string          `json:"runner"`
	CmdOriginal    string          `json:"cmd_original"`
	CmdFinal       string          `json:"cmd_final,omitempty"`
	Machine        string          `json:"machine,omitempty"`
	CoresRequested int             `json:"cores_requested"`
	CoresGranted   int             `json:"cores_granted,omitempty"`
	Taken          plan.Tenths     `json:"cores_taken,omitempty"` // from the budget (0009, R-1); 0 in the earlier ones: what they were granted
	ByUse          bool            `json:"by_use,omitempty"`      // the machine that ran it was with reserve = "used"
	OSLimit        string          `json:"os_limit,omitempty"`
	State          string          `json:"state"`
	QueuedAt       time.Time       `json:"t_queued"`
	StartedAt      time.Time       `json:"t_start,omitzero"`
	End            time.Time       `json:"t_end,omitzero"`
	SyncMS         int64           `json:"t_sync_ms,omitempty"`
	DepsMS         int64           `json:"t_deps_ms,omitempty"`
	ExitCode       *int            `json:"exit_code,omitempty"`
	Tests          *outcome.Digest `json:"tests,omitempty"`
	LocalFallback  string          `json:"local_fallback,omitempty"` // reason; empty = there was none
	SnapshotID     string          `json:"snapshot,omitempty"`
	Log            string          `json:"log,omitempty"`

	// Several machines (0003)
	Project        string  `json:"project,omitempty"`     // identity (R-28)
	Fingerprint    string  `json:"fingerprint,omitempty"` // of the command and its folder: it is "the same one" again
	Kind           string  `json:"kind,omitempty"`        // the runners of all its parts (0006, R-7); empty in the earlier ones
	Key            string  `json:"machine_key,omitempty"`
	Network        string  `json:"network,omitempty"`         // empty if it did not leave the machine
	RelaunchedFrom string  `json:"relaunched_from,omitempty"` // machine where it was cut off
	RepeatedFrom   string  `json:"repeated_from,omitempty"`   // machine where it ran before being checked here
	Journey        []Stage `json:"journey,omitempty"`

	// Panel (0004)
	From          string    `json:"from,omitempty"`  // key of the machine that launched it; empty if it is this one
	Turn          int64     `json:"turn,omitempty"`  // turn in which it ended: to bring the others up to date
	Needs         []string  `json:"needs,omitempty"` // system and tools its project needs
	CancelledFrom string    `json:"cancelled_from,omitempty"`
	Repeatable    bool      `json:"repeatable,omitempty"` // relaunching it does not do the same thing twice
	Loose         bool      `json:"loose,omitempty"`      // of a folder without a project
	Relaunch      *Relaunch `json:"-"`

	Help *Help `json:"help,omitempty"` // the machine that ran some of its test files (0015, R-18)

	Measures *Measures `json:"measures,omitempty"` // what it waited and used (0005); nil in those of earlier versions
	seen     time.Time // in the queue, the last time it was known
}

// Help is what another machine did of a test suite: with it, how long the job took and what it used say
// nothing of its command (0015, R-13).
type Help struct {
	Key     string      `json:"key"`
	Machine string      `json:"machine"`
	Cores   int         `json:"cores"`
	Began   time.Time   `json:"t_start,omitzero"`
	End     time.Time   `json:"t_end,omitzero"`
	Main    share.Tally `json:"main"`  // the tests that count of the machine of the job
	Tests   share.Tally `json:"tests"` // and of this one
}

// whole leaves out the jobs that another machine helped.
const whole = ` AND help IS NULL`

// Relaunch is what it takes to launch it again. It does not leave this machine.
type Relaunch struct {
	Args   []string `json:"args,omitempty"` // options, `--` if needed, and the command
	Cwd    string   `json:"cwd"`
	Secret bool     `json:"secret,omitempty"` // the command had one: it has not been stored
}

// Stage is a stretch of a job's life: waiting, copying, installing, running…
type Stage struct {
	Phase    string `json:"phase"`
	Peer     string `json:"peer,omitempty"`
	Key      string `json:"key,omitempty"` // the machine's, which may change its name
	MS       int64  `json:"ms"`
	TextLine string `json:"text,omitempty"`
	// FailedWith are the cores it failed with there, if the same code was then repeated here (0011, R-7).
	FailedWith int `json:"failed_with,omitempty"`
}

const schema = `CREATE TABLE IF NOT EXISTS jobs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	origin TEXT, repo TEXT, worktree TEXT, cwd TEXT, profile TEXT, runner TEXT,
	cmd_original TEXT, cmd_final TEXT, machine TEXT,
	cores_requested INTEGER, cores_granted INTEGER, os_limit TEXT, state TEXT,
	t_queued INTEGER, t_start INTEGER, t_end INTEGER, t_sync_ms INTEGER, t_deps_ms INTEGER,
	exit_code INTEGER, tests_ok INTEGER, tests_failed INTEGER, tests_skipped INTEGER, failures TEXT,
	local_fallback INTEGER, fallback_reason TEXT, snapshot TEXT, log TEXT);
CREATE INDEX IF NOT EXISTS jobs_end ON jobs(t_end);`

// Columns the table has been gaining: an earlier history gets them empty.
var columns = []string{"project TEXT", "fingerprint TEXT", "machine_key TEXT", "network TEXT", "relaunched_from TEXT", "repeated_from TEXT", "journey TEXT",
	"turn INTEGER", "needs TEXT", "cancelled_from TEXT", "repeatable INTEGER", "relaunch TEXT", "loose INTEGER", "kind TEXT", "cores_taken REAL", "by_use INTEGER", "help TEXT"}

// What other machines tell about their finished jobs: the same columns, but each one is named by
// machine and number (0004, R-3).
const peersSchema = `CREATE TABLE IF NOT EXISTS digests (owner TEXT, id INTEGER, t_end INTEGER, turn INTEGER, project TEXT, job TEXT, PRIMARY KEY (owner, id));
CREATE INDEX IF NOT EXISTS digests_end ON digests(t_end);
CREATE INDEX IF NOT EXISTS jobs_turn ON jobs(turn);`

// DB is the history. What is read to be shown goes over reads: a long one does not hold back
// what is stored while admitting (RNF-02).
type DB struct{ db, reads *sql.DB }

func (d *DB) extend() error {
	f, err := d.db.Query(`SELECT name FROM pragma_table_info('jobs')`)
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
	for _, c := range slices.Concat(columns, measureColumns) {
		n, _, _ := strings.Cut(c, " ")
		if !present[n] {
			if _, err := d.db.Exec(`ALTER TABLE jobs ADD COLUMN ` + c); err != nil {
				return err
			}
		}
	}
	if _, err = d.db.Exec(`CREATE INDEX IF NOT EXISTS jobs_fingerprint ON jobs(fingerprint); CREATE INDEX IF NOT EXISTS jobs_kind ON jobs(project, kind);` + peersSchema + measuresSchema + stepsSchema + suitesSchema); err != nil {
		return err
	}
	var n int
	if err = d.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('usage') WHERE name='by_taken'`).Scan(&n); err == nil && n == 0 {
		_, err = d.db.Exec(`ALTER TABLE usage ADD COLUMN by_taken INTEGER`)
	}
	return err
}

func Open() (*DB, error) {
	name := "file:" + config.Path("trun.db") + "?_pragma=busy_timeout(2000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", name)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := modernise(db); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	_ = os.Chmod(config.Path("trun.db"), 0o600)
	reads, err := sql.Open("sqlite", name+"&_pragma=query_only(1)")
	if err != nil {
		db.Close()
		return nil, err
	}
	reads.SetMaxOpenConns(2)
	d := &DB{db, reads}
	if err := d.extend(); err != nil {
		d.Shut()
		return nil, err
	}
	return d, nil
}

func (d *DB) Shut() {
	if d != nil {
		d.reads.Close()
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
	var waited, reason any
	if t.Measures != nil {
		if waited = "[]"; t.Measures.LocalReason != nil {
			reason = *t.Measures.LocalReason
		}
	}
	r, err := d.db.Exec(`INSERT INTO jobs (origin, repo, worktree, cwd, profile, runner, cmd_original, cores_requested, state, t_queued, project, fingerprint, needs, repeatable, relaunch, loose, kind,
		wait_causes, local_reason, seen) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, t.Origin, t.Repo, t.Worktree, t.Cwd, t.Profile, t.Runner, t.CmdOriginal, t.CoresRequested, t.State, ms(t.QueuedAt), t.Project, t.Fingerprint,
		toJSON(t.Needs, len(t.Needs) > 0), t.Repeatable, toJSON(t.Relaunch, t.Relaunch != nil), t.Loose, t.Kind, waited, reason, ms(t.QueuedAt))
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
	// The turn goes up every time it closes, opens again or ends in another way, and always, even
	// if the clock changes: that way nobody misses one when catching up.
	set, args := "", []any(nil)
	if t.Measures != nil {
		set, args = saveMeasures+", ", t.Measures.values()
	}
	err := d.db.QueryRow(`UPDATE jobs SET `+set+`runner=?, cmd_final=?, machine=?, cores_granted=?, cores_taken=?, by_use=?, os_limit=?, state=?, t_start=?, t_end=?,
		t_sync_ms=?, t_deps_ms=?, exit_code=?, tests_ok=?, tests_failed=?, tests_skipped=?, failures=?, local_fallback=?, fallback_reason=?,
		snapshot=?, log=?, machine_key=?, network=?, relaunched_from=?, repeated_from=?, journey=?, cancelled_from=?, help=?,
		turn=CASE WHEN (t_end IS NOT NULL)=? AND (t_end IS NULL OR state=?) THEN turn ELSE MAX(?, (SELECT COALESCE(MAX(turn),0)+1 FROM jobs)) END
		WHERE id=? RETURNING COALESCE(turn,0)`,
		append(args, t.Runner, t.CmdFinal, t.Machine, t.CoresGranted, t.Taken.Cores(), t.ByUse, t.OSLimit, t.State, ms(t.StartedAt), ms(t.End), t.SyncMS, t.DepsMS,
			output, ok, bad, om, failures, t.LocalFallback != "", t.LocalFallback, t.SnapshotID, t.Log,
			t.Key, t.Network, t.RelaunchedFrom, t.RepeatedFrom, toJSON(t.Journey, len(t.Journey) > 0), t.CancelledFrom, toJSON(t.Help, t.Help != nil), !t.End.IsZero(), t.State, time.Now().UnixMilli(), t.ID)...).Scan(&t.Turn)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // it was deleted by hand while running
	}
	return err
}

// TrundStopped is what the journey says of a job that was running then and never came back.
const TrundStopped = "trund stopped while it was running"

// Seen is the last time it was known to be in the queue.
func (t *Job) Seen() time.Time { return t.seen }

// RanUntil is when what it ran ended, for one that went back to the queue afterwards and was
// last seen there: the time it did not wait, it ran.
func (t *Job) RanUntil(seen time.Time) time.Time {
	if t.Measures == nil {
		return t.StartedAt
	}
	return t.StartedAt.Add(max(0, seen.Sub(t.QueuedAt)-t.Measures.Wait("")))
}

// Orphans closes the jobs left halfway by a power cut: all but the ones that go on. The ones in
// the queue left it the last time they were seen (0005, R-3). It says how many there were.
func (d *DB) Orphans(stillGoing []int) (n int, err error) {
	b, _ := json.Marshal(append([]int{}, stillGoing...))
	ts, err := d.read(`WHERE t_end IS NULL AND id NOT IN (SELECT value FROM json_each(?))`, string(b))
	if err != nil {
		return 0, err
	}
	for i := range ts {
		t := &ts[i]
		if t.State == "queued" { // also if it was going to be repeated
			if t.State, t.End = "abandoned", t.seen; !t.StartedAt.IsZero() {
				t.End = t.RanUntil(t.seen)
			} else if t.End.Before(t.QueuedAt) {
				t.End = t.QueuedAt
			}
		} else {
			t.State, t.End = "cancelled", t.StartedAt
			t.Journey = append(t.Journey, Stage{Phase: "note", TextLine: TrundStopped})
		}
		if err := d.Save(t); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// StillRunning are the ones that were running on this machine when trund stopped.
func (d *DB) StillRunning(key string) (ids []int, err error) {
	ts, err := d.read(`WHERE t_end IS NULL AND state='running' AND COALESCE(machine_key,'') IN ('', ?)`, key)
	for _, t := range ts {
		ids = append(ids, t.ID)
	}
	return ids, err
}

// Recent returns the last n finished jobs.
func (d *DB) Recent(n int) ([]Job, error) {
	return d.read(`WHERE t_end IS NOT NULL ORDER BY id DESC LIMIT ?`, n)
}

// RecentOf are the same, of one project; a loose folder with the same name is not the project.
func (d *DB) RecentOf(project string, n int) ([]Job, error) {
	return d.read(`WHERE t_end IS NOT NULL AND project=? AND COALESCE(loose,0)=0 ORDER BY id DESC LIMIT ?`, project, n)
}

func (d *DB) One(id int) (*Job, error) {
	ts, err := d.read(`WHERE id=?`, id)
	if err != nil || len(ts) == 0 {
		return nil, err
	}
	return &ts[0], nil
}

func (d *DB) read(where string, args ...any) ([]Job, error) {
	f, err := d.reads.Query(`SELECT id, origin, repo, worktree, cwd, profile, COALESCE(runner,''), cmd_original, COALESCE(cmd_final,''), COALESCE(machine,''),
		cores_requested, COALESCE(cores_granted,0), COALESCE(os_limit,''), state, t_queued, COALESCE(t_start,0), COALESCE(t_end,0),
		exit_code, tests_ok, tests_failed, tests_skipped, COALESCE(failures,''), COALESCE(fallback_reason,''), COALESCE(log,''),
		COALESCE(t_sync_ms,0), COALESCE(t_deps_ms,0), COALESCE(project,''), COALESCE(fingerprint,''), COALESCE(machine_key,''), COALESCE(network,''),
		COALESCE(relaunched_from,''), COALESCE(repeated_from,''), COALESCE(journey,''), COALESCE(turn,t_end,0), COALESCE(needs,''), COALESCE(cancelled_from,''),
		COALESCE(repeatable,0), COALESCE(relaunch,''), COALESCE(loose,0), COALESCE(kind,''), COALESCE(cores_taken,0), COALESCE(by_use,0), COALESCE(help,''),
		`+selectMeasures+` FROM jobs `+where, args...)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var ts []Job
	for f.Next() {
		var t Job
		var encoded, first, end int64
		var output, ok, bad, om sql.NullInt64
		var failures, journey, needs, relaunchJob, help string
		var taken float64
		var m readMeasures
		if err := f.Scan(append([]any{&t.ID, &t.Origin, &t.Repo, &t.Worktree, &t.Cwd, &t.Profile, &t.Runner, &t.CmdOriginal, &t.CmdFinal, &t.Machine,
			&t.CoresRequested, &t.CoresGranted, &t.OSLimit, &t.State, &encoded, &first, &end, &output, &ok, &bad, &om, &failures, &t.LocalFallback, &t.Log,
			&t.SyncMS, &t.DepsMS, &t.Project, &t.Fingerprint, &t.Key, &t.Network, &t.RelaunchedFrom, &t.RepeatedFrom, &journey,
			&t.Turn, &needs, &t.CancelledFrom, &t.Repeatable, &relaunchJob, &t.Loose, &t.Kind, &taken, &t.ByUse, &help}, m.targets()...)...); err != nil {
			return nil, err
		}
		if t.Measures = m.measures(); m.seen.Valid {
			t.seen = time.UnixMilli(m.seen.Int64)
		}
		t.Taken, t.QueuedAt = plan.TenthsOf(taken), time.UnixMilli(encoded)
		if first > 0 {
			t.StartedAt = time.UnixMilli(first)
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
			from string
			a    any
		}{{journey, &t.Journey}, {needs, &t.Needs}, {relaunchJob, &t.Relaunch}, {help, &t.Help}} {
			if x.from != "" {
				_ = json.Unmarshal([]byte(x.from), x.a)
			}
		}
		ts = append(ts, t)
	}
	return ts, f.Err()
}

// Usual is the median of what that command took the last 5 times, on any machine and not
// counting the copy or the installation (0003, R-4). ok is false without a history.
func (d *DB) Usual(project, fingerprint string) (lasts time.Duration, ok bool) {
	f, err := d.db.Query(`SELECT t_end-t_start-COALESCE(t_sync_ms,0)-COALESCE(t_deps_ms,0) FROM jobs
		WHERE fingerprint=? AND project=? AND state IN ('ok','failed') AND t_start IS NOT NULL`+whole+` ORDER BY id DESC LIMIT 5`, fingerprint, project)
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

// lasts is how long the run that counted took: its command alone or, in the ones from before that was
// stored, all but the copy and the installation.
const lasts = `COALESCE(ran_ms, t_end-t_start-COALESCE(t_sync_ms,0)-COALESCE(t_deps_ms,0))`

// Expected is what a job that asks for some cores is expected to use, by the last runs of the same
// command or of the same runners in its project; 0, it is not known. Only the ones launched here
// that ended by themselves with at least those cores count, and of each one, the run that counted,
// without the copy, the installation or bringing its files back (0009, R-2).
func (d *DB) Expected(project, fingerprint, kind string, cores int, now time.Time) (uses plan.Tenths, ofCommand bool) {
	return d.expected(project, fingerprint, kind, "cores_granted>=? AND cores_granted<=cores_requested", cores, now) // with more than it asked for, it is another step
}

// ExpectedAt is the same for a test that gets just those cores, whatever it asked for (0011, R-5).
func (d *DB) ExpectedAt(project, fingerprint, kind string, cores int, now time.Time) plan.Tenths {
	uses, _ := d.expected(project, fingerprint, kind, "cores_granted=?", cores, now)
	return uses
}

func (d *DB) expected(project, fingerprint, kind, granted string, cores int, now time.Time) (uses plan.Tenths, ofCommand bool) {
	averages := func(column, value string) (r []float64) {
		if value == "" {
			return nil
		}
		f, err := d.db.Query(`SELECT 1.0*cpu/lasts FROM (SELECT id, cpu_ms-COALESCE(cpu_invalid_ms,0) cpu, `+lasts+` lasts FROM jobs
			WHERE `+column+`=? AND project=? AND state IN ('ok','failed') AND cpu_ms IS NOT NULL AND `+granted+` AND t_end>=?`+whole+`)
			WHERE cpu>0 AND lasts>0 ORDER BY id DESC LIMIT ?`, value, project, cores, now.AddDate(0, 0, -MeasuredDays).UnixMilli(), plan.LastRuns)
		if err != nil {
			return nil
		}
		defer f.Close()
		for f.Next() {
			var x float64
			if f.Scan(&x) == nil {
				r = append(r, x)
			}
		}
		return r
	}
	if uses, ok := plan.Expect(averages("fingerprint", fingerprint), nil); ok {
		return uses, true
	}
	return plan.Expect(nil, averages("kind", kind))
}

// Reserved is what a job took from the budget; the ones from before 0009, what they were granted.
func (t *Job) Reserved() plan.Tenths {
	if t.Taken > 0 {
		return t.Taken
	}
	return plan.Cores(t.CoresGranted)
}
