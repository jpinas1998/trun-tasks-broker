package history

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"slices"
	"time"

	"trun/internal/plan"
)

// This file keeps what each job waited and used (0005): in its own row for the ones launched
// here, and apart for those of the other machines.

// MeasuredDays is how far back the other machines are told what was measured.
const MeasuredDays = 30

// Why a job ended up on another machine than the one it had been given to.
const (
	WorseThere  = "worse_there" // it went better where it was launched
	NotLoaded   = "not_loaded"  // it did not even start there
	LackedThere = "missing"     // a program or a dependency
	CopyFailed  = "copy"
	CutOff      = "cut"     // the connection
	Matched     = "matched" // repeated, and it was the same: both passed
	SameFailure = "same"    // repeated, and it failed in the same way
	NotKnown    = "unknown"
)

// Measures are what a job waited and used. The ones of earlier versions have none.
type Measures struct {
	Waited      []plan.Wait `json:"waited,omitempty"`    // by cause: they add up to its wait (R-4)
	WithRoom    []plan.Wait `json:"with_room,omitempty"` // the part of it with room on some machine, by reason (R-5)
	Exhausted   bool        `json:"exhausted,omitempty"` // it used up --max-wait
	CPUMS       int64       `json:"cpu_ms,omitempty"`    // of all its executions (R-6)
	InvalidMS   int64       `json:"cpu_invalid_ms,omitempty"`
	RanMS       int64       `json:"ran_ms,omitempty"`       // the command of the execution that counts, without bringing its files back (0009, R-2)
	RAMMB       int64       `json:"ram_mb,omitempty"`       // the most its whole tree took
	LocalReason *string     `json:"local_reason,omitempty"` // of --local; nil without it
	RepeatedFor string      `json:"repeated_for,omitempty"`
	Files       string      `json:"files,omitempty"` // a digest of the names of the files of the project when a test failed (0011, R-7)
	Alone       string      `json:"alone,omitempty"` // how it ended up, if it overlapped with others of its project and it was in doubt (0006)
}

// How a job that overlapped with others of its project ended up.
const (
	Clash       = "clash"     // repeated alone, it goes better, and there was a sign
	Flaky       = "flaky"     // the same, without a sign
	SameAlone   = "same"      // it comes out the same
	CodeChanged = "changed"   // the code changed between the two runs
	Unchecked   = "unchecked" // it could not be repeated
)

// Wait is all the time it spent in the queue, except for a cause that is left out.
func (m *Measures) Wait(except plan.Cause) (d time.Duration) {
	for _, w := range m.Waited {
		if w.Cause != except || except == "" {
			d += time.Duration(w.MS) * time.Millisecond
		}
	}
	return d
}

// Into adds what is known of a job at its end to what it had waited.
func (m *Measures) Into(to *Measures) {
	x := *m
	x.Waited, x.WithRoom = to.Waited, to.WithRoom
	*to = x
}

func total(ws []plan.Wait) (d time.Duration) {
	for _, w := range ws {
		d += time.Duration(w.MS) * time.Millisecond
	}
	return d
}

var measureColumns = []string{"wait_causes TEXT", "wait_with_room TEXT", "wait_exhausted INTEGER", "cpu_ms INTEGER", "cpu_invalid_ms INTEGER", "ram_mb INTEGER",
	"local_reason TEXT", "repeated_for TEXT", "alone TEXT", "seen INTEGER", "ran_ms INTEGER", "files TEXT"}

// The owner is the machine that launched the job, or the one the usage is of. This machine's own
// usage has no owner.
const measuresSchema = `CREATE TABLE IF NOT EXISTS measures (owner TEXT, id INTEGER, t_end INTEGER, turn INTEGER, job TEXT, PRIMARY KEY (owner, id));
CREATE INDEX IF NOT EXISTS measures_end ON measures(t_end);
CREATE TABLE IF NOT EXISTS usage (owner TEXT, day TEXT, on_ms INTEGER, budget_ms INTEGER, reserved_ms INTEGER, by_taken INTEGER, PRIMARY KEY (owner, day));`

const saveMeasures = `wait_causes=COALESCE(?, wait_causes, '[]'), wait_with_room=COALESCE(?, wait_with_room), wait_exhausted=?, cpu_ms=COALESCE(?, cpu_ms),
	cpu_invalid_ms=COALESCE(?, cpu_invalid_ms), ram_mb=COALESCE(?, ram_mb), local_reason=COALESCE(?, local_reason), repeated_for=?, alone=?, ran_ms=COALESCE(?, ran_ms), files=?`

// values in the order of saveMeasures. What is not known does not delete what there was: whoever
// closes a job may not be the one that counted its wait.
func (m *Measures) values() []any {
	number := func(n int64) any {
		if n == 0 {
			return nil // not measured
		}
		return n
	}
	var why any
	if m.LocalReason != nil {
		why = *m.LocalReason
	}
	return []any{toJSON(m.Waited, len(m.Waited) > 0), toJSON(m.WithRoom, len(m.WithRoom) > 0), m.Exhausted, number(m.CPUMS), number(m.InvalidMS), number(m.RAMMB), why, m.RepeatedFor, m.Alone, number(m.RanMS), m.Files}
}

// readMeasures are the columns as they come out of the table.
type readMeasures struct {
	waited, withRoom, reason, repeated, alone, files sql.NullString
	exhausted, cpu, invalid, ram, seen, ran          sql.NullInt64
}

const selectMeasures = `wait_causes, wait_with_room, wait_exhausted, cpu_ms, cpu_invalid_ms, ram_mb, local_reason, repeated_for, alone, seen, ran_ms, files`

func (r *readMeasures) targets() []any {
	return []any{&r.waited, &r.withRoom, &r.exhausted, &r.cpu, &r.invalid, &r.ram, &r.reason, &r.repeated, &r.alone, &r.seen, &r.ran, &r.files}
}

func (r *readMeasures) measures() *Measures {
	if !r.waited.Valid {
		return nil
	}
	m := &Measures{Exhausted: r.exhausted.Int64 != 0, CPUMS: r.cpu.Int64, InvalidMS: r.invalid.Int64, RanMS: r.ran.Int64, RAMMB: r.ram.Int64, RepeatedFor: r.repeated.String, Alone: r.alone.String, Files: r.files.String}
	_ = json.Unmarshal([]byte(r.waited.String), &m.Waited)
	_ = json.Unmarshal([]byte(r.withRoom.String), &m.WithRoom)
	if r.reason.Valid {
		m.LocalReason = &r.reason.String
	}
	return m
}

// SaveWaits stores what the ones in the queue have waited so far: if trund died, that would be
// lost (R-3).
func (d *DB) SaveWaits(ts []*Job, now time.Time) error {
	if len(ts) == 0 {
		return nil
	}
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, t := range ts {
		if t.Measures == nil {
			continue
		}
		if _, err := tx.Exec(`UPDATE jobs SET wait_causes=?, wait_with_room=?, seen=? WHERE id=?`, toJSON(append([]plan.Wait{}, t.Measures.Waited...), true),
			toJSON(t.Measures.WithRoom, len(t.Measures.WithRoom) > 0), now.UnixMilli(), t.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Slim is what the other machines are told about what was measured in a job, whether or not it
// started. Its command and where it ran do not go: they are in its digest.
func (t Job) Slim() Job {
	return Job{ID: t.ID, Repo: t.Repo, Runner: t.Runner, State: t.State, Project: t.Project, Key: t.Key, Turn: t.Turn, From: t.From, CoresGranted: t.CoresGranted,
		QueuedAt: t.QueuedAt, StartedAt: t.StartedAt, End: t.End, LocalFallback: t.LocalFallback, Measures: t.Measures}
}

// MeasuredSince are the ones with measures that changed after a turn, in order. One that was
// taken as gone and has come back has no end: the others have to forget it.
func (d *DB) MeasuredSince(turn int64, since time.Time, n int) ([]Job, error) {
	ts, err := d.read(`WHERE wait_causes IS NOT NULL AND turn > ? AND (t_end IS NULL OR t_end >= ?) ORDER BY turn LIMIT ?`, turn, since.UnixMilli(), n)
	for i := range ts {
		ts[i] = ts[i].Slim()
	}
	return ts, err
}

// MeasuredTurnOf is the last one known from another machine.
func (d *DB) MeasuredTurnOf(from string) (n int64) {
	_ = d.db.QueryRow(`SELECT COALESCE(MAX(turn),0) FROM measures WHERE owner=?`, from).Scan(&n)
	return n
}

// Usage is what a machine was on and reserved for jobs in a day.
type Usage struct {
	Day        string `json:"day"`
	OnMS       int64  `json:"on_ms"`
	BudgetMS   int64  `json:"budget_ms"`          // its cores for trun, by the time it was on
	ReservedMS int64  `json:"reserved_ms"`        // the ones jobs took, by the time they had them
	ByTaken    bool   `json:"by_taken,omitempty"` // the whole day counted that way; before 0009, by the ones they were granted
}

const Day = "2006-01-02"

// AddUsage adds up what was spent. Without an owner it is this machine.
func (d *DB) AddUsage(us []Usage) error {
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, u := range us {
		if _, err := tx.Exec(`INSERT INTO usage (owner, day, on_ms, budget_ms, reserved_ms, by_taken) VALUES ('',?,?,?,?,?) ON CONFLICT (owner, day)
			DO UPDATE SET on_ms=on_ms+excluded.on_ms, budget_ms=budget_ms+excluded.budget_ms, reserved_ms=reserved_ms+excluded.reserved_ms`, u.Day, u.OnMS, u.BudgetMS, u.ReservedMS, u.ByTaken); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// FillUsage writes with zeros the days this machine was off: they are known, not missing.
func (d *DB) FillUsage(now time.Time) error {
	var last sql.NullString
	if err := d.db.QueryRow(`SELECT MAX(day) FROM usage WHERE owner=''`).Scan(&last); err != nil {
		return err
	}
	day := now
	if t, err := time.ParseInLocation(Day, last.String, now.Location()); err == nil {
		day = t.AddDate(0, 0, 1)
	}
	if first := now.AddDate(0, 0, -MeasuredDays); day.Before(first) {
		day = first
	}
	var us []Usage
	for ; day.Format(Day) <= now.Format(Day); day = day.AddDate(0, 0, 1) {
		us = append(us, Usage{Day: day.Format(Day), ByTaken: true})
	}
	return d.AddUsage(us)
}

// UsageOf the days of a machine from one on; this one has no owner.
func (d *DB) UsageOf(owner, since string) (us []Usage, err error) {
	f, err := d.reads.Query(`SELECT day, on_ms, budget_ms, reserved_ms, COALESCE(by_taken,0) FROM usage WHERE owner=? AND day>=? ORDER BY day`, owner, since)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	for f.Next() {
		var u Usage
		if err := f.Scan(&u.Day, &u.OnMS, &u.BudgetMS, &u.ReservedMS, &u.ByTaken); err != nil {
			return nil, err
		}
		us = append(us, u)
	}
	return us, f.Err()
}

// ReceiveMeasures stores what another machine measured in its jobs and in itself.
func (d *DB) ReceiveMeasures(from string, ts []Job, us []Usage) error {
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, t := range ts {
		if t.ID == 0 || t.Measures == nil {
			continue
		}
		if t.End.IsZero() {
			if _, err := tx.Exec(`DELETE FROM measures WHERE owner=? AND id=?`, from, t.ID); err != nil {
				return err
			}
			continue
		}
		t = t.Slim()
		t.From = from
		b, _ := json.Marshal(t)
		if _, err := tx.Exec(`INSERT OR REPLACE INTO measures (owner, id, t_end, turn, job) VALUES (?,?,?,?,?)`, from, t.ID, t.End.UnixMilli(), t.Turn, string(b)); err != nil {
			return err
		}
	}
	for _, u := range us {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO usage (owner, day, on_ms, budget_ms, reserved_ms, by_taken) VALUES (?,?,?,?,?,?)`, from, u.Day, u.OnMS, u.BudgetMS, u.ReservedMS, u.ByTaken); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Measured jobs of every machine that ended or left the queue in a stretch, from oldest to
// newest: also the ones that never started.
func (d *DB) Measured(since, until time.Time) ([]Job, error) {
	ts, err := d.read(`WHERE t_end >= ? AND t_end < ? AND wait_causes IS NOT NULL`, since.UnixMilli(), until.UnixMilli())
	if err != nil {
		return nil, err
	}
	hisOnes, err := d.jobsIn(`SELECT job FROM measures WHERE t_end >= ? AND t_end < ?`, since.UnixMilli(), until.UnixMilli())
	if err != nil {
		return nil, err
	}
	ts = append(ts, hisOnes...)
	slices.SortStableFunc(ts, func(a, b Job) int { return cmp.Compare(a.End.UnixMilli(), b.End.UnixMilli()) })
	return ts, nil
}

// MeasuredFrom is when the first measured job was asked for; zero if there is none.
func (d *DB) MeasuredFrom() (t time.Time) {
	var n sql.NullInt64
	_ = d.reads.QueryRow(`SELECT MIN(t) FROM (SELECT MIN(t_end) t FROM jobs WHERE wait_causes IS NOT NULL UNION ALL SELECT MIN(t_end) FROM measures)`).Scan(&n)
	if n.Valid {
		t = time.UnixMilli(n.Int64)
	}
	return t
}

// ForgetOldMeasures deletes what the others told and is no longer shown.
func (d *DB) ForgetOldMeasures(now time.Time) error {
	first := now.AddDate(0, 0, -MeasuredDays-1)
	_, err := d.db.Exec(`DELETE FROM measures WHERE t_end < ?`, first.UnixMilli())
	if err == nil {
		_, err = d.db.Exec(`DELETE FROM usage WHERE day < ?`, first.Format(Day))
	}
	return err
}
