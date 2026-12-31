package history

import (
	"cmp"
	"encoding/json"
	"slices"
	"strconv"
	"time"
)

// This file joins what belongs to this machine with the digests of the others (0004, R-3 and
// R-10).

// maxCommand is what the others are told of a command: an agent may launch one with thousands of
// lines.
const maxCommand = 400

// Digest is what the other machines are told about a job: not the output, nor the messages of
// the failures, nor where the log is.
func (t Job) Digest() Job {
	t.Log, t.Cwd, t.Fingerprint, t.SnapshotID, t.OSLimit, t.CmdFinal, t.Relaunch, t.Measures = "", "", "", "", "", "", nil, nil
	if r := []rune(t.CmdOriginal); len(r) > maxCommand {
		t.CmdOriginal = string(r[:maxCommand]) + "…"
	}
	if t.Tests != nil {
		x := *t.Tests
		x.Failures = nil
		t.Tests = &x
	}
	return t
}

// Shift moves its times: the clock of the machine that tells it does not match the one here.
func (t *Job) Shift(d time.Duration) {
	shift(d, &t.QueuedAt, &t.StartedAt, &t.End)
	t.Help.Shift(d)
}

// Shift does the same with those of the machine that helped, if there was one.
func (h *Help) Shift(d time.Duration) {
	if h != nil {
		shift(d, &h.Began, &h.End)
	}
}

func shift(d time.Duration, ts ...*time.Time) {
	for _, x := range ts {
		if !x.IsZero() {
			*x = x.Add(d)
		}
	}
}

// ClosedSince are the ones that ended after a turn, in order. The ones earlier than since are
// not told.
func (d *DB) ClosedSince(turn int64, since time.Time, n int) ([]Job, error) {
	ts, err := d.read(`WHERE t_end IS NOT NULL AND t_start IS NOT NULL AND COALESCE(turn,t_end) > ? AND t_end >= ? ORDER BY COALESCE(turn,t_end) LIMIT ?`, turn, since.UnixMilli(), n)
	for i := range ts {
		ts[i] = ts[i].Digest()
	}
	return ts, err
}

// TurnOf is the last one known from another machine.
func (d *DB) TurnOf(from string) (n int64) {
	_ = d.db.QueryRow(`SELECT COALESCE(MAX(turn),0) FROM digests WHERE owner=?`, from).Scan(&n)
	return n
}

// Receive stores what another machine tells about its own.
func (d *DB) Receive(from string, ts []Job) error {
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, t := range ts {
		if t.ID == 0 || t.StartedAt.IsZero() || t.End.IsZero() {
			continue
		}
		t = t.Digest()
		t.From = from
		b, _ := json.Marshal(t)
		if _, err := tx.Exec(`INSERT OR REPLACE INTO digests (owner, id, t_end, turn, project, job) VALUES (?,?,?,?,?,?)`, from, t.ID, t.End.UnixMilli(), t.Turn, t.Project, string(b)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ForgetPeers deletes what the others told: this machine has left its group (R-23).
func (d *DB) ForgetPeers() error {
	_, err := d.db.Exec(`DELETE FROM digests; DELETE FROM measures; DELETE FROM usage WHERE owner<>''`)
	return err
}

// Forget deletes what one machine told.
func (d *DB) Forget(from string) error {
	for _, t := range []string{"digests", "measures", "usage"} {
		if _, err := d.db.Exec(`DELETE FROM `+t+` WHERE owner=?`, from); err != nil {
			return err
		}
	}
	return nil
}

// Guest is the digest of a job from another machine.
func (d *DB) Guest(from string, id int) (*Job, error) {
	ts, err := d.readPeers(`WHERE owner=? AND id=?`, from, id)
	if err != nil || len(ts) == 0 {
		return nil, err
	}
	return &ts[0], nil
}

func (d *DB) readPeers(where string, args ...any) ([]Job, error) {
	return d.jobsIn(`SELECT job FROM digests `+where, args...)
}

func (d *DB) jobsIn(query string, args ...any) ([]Job, error) {
	f, err := d.reads.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var ts []Job
	for f.Next() {
		var b string
		var t Job
		if err := f.Scan(&b); err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(b), &t) == nil {
			ts = append(ts, t)
		}
	}
	return ts, f.Err()
}

// Filter of the list of finished jobs.
type Filter struct {
	Failures bool
	Before   time.Time // the ones that ended then or before; zero, from the last one
	Since    time.Time
	N        int
}

// Bad says whether a job counts as a failure: cancelled ones do not (R-10).
func (t *Job) Bad() bool {
	return t.State == "failed" || t.State == "timeout" || t.State == "cut_off"
}

// Finished jobs of every machine, from newest to oldest. What never got to start is not there.
func (d *DB) Finished(x Filter) ([]Job, error) {
	where, args := `WHERE t_end >= ?`, []any{max(0, x.Since.UnixMilli())}
	if !x.Before.IsZero() {
		where, args = where+` AND t_end <= ?`, append(args, x.Before.UnixMilli())
	}
	end := ` ORDER BY t_end DESC, id DESC`
	if x.N > 0 && !x.Failures {
		end += ` LIMIT ` + strconv.Itoa(x.N)
	}
	myOnes, err := d.read(where+` AND t_start IS NOT NULL`+end, args...)
	if err != nil {
		return nil, err
	}
	hisOnes, err := d.readPeers(where+end, args...)
	if err != nil {
		return nil, err
	}
	ts := append(myOnes, hisOnes...)
	if x.Failures {
		ts = slices.DeleteFunc(ts, func(t Job) bool { return !t.Bad() })
	}
	slices.SortStableFunc(ts, func(a, b Job) int { return cmp.Compare(b.End.UnixMilli(), a.End.UnixMilli()) })
	if x.N > 0 && len(ts) > x.N {
		ts = ts[:x.N]
	}
	return ts, nil
}

// Row is what a project spends with a runner (RF-74).
type Row struct {
	Project       string  `json:"project,omitempty"`
	Repo          string  `json:"repo"`
	Runner        string  `json:"runner"`
	Runs          int     `json:"runs"`
	MeanS         float64 `json:"mean_s"`
	MaxS          float64 `json:"max_s"`
	FailuresPct   float64 `json:"failures_pct"`
	ReservedHours float64 `json:"cpu_hours"` // cores taken from the budget by time, used or not (0009, R-9)
	GrantedHours  float64 `json:"cores_granted_h"`
	WaitS         float64 `json:"mean_wait_s"`

	Left      int      `json:"left"` // without starting (0005, R-9)
	WaitP50S  float64  `json:"wait_p50_s"`
	WaitP95S  float64  `json:"wait_p95_s"`
	UsedHours *float64 `json:"cpu_used_h,omitempty"` // of the ones that were measured; nil if none was
	Measured  int      `json:"cpu_measured_runs,omitempty"`
	MaxRAMMB  int64    `json:"ram_max_mb,omitempty"`
}

// Stats of the jobs of every machine, from the most to the least cores reserved. Each one counts
// once.
func (d *DB) Stats(since time.Time) ([]Row, error) {
	ts, err := d.Finished(Filter{Since: since})
	if err != nil {
		return nil, err
	}
	measured, err := d.Measured(since, time.Now().Add(time.Hour))
	if err != nil {
		return nil, err
	}
	type key struct {
		from string
		id   int
	}
	measures := map[key]*Measures{}
	for _, t := range measured {
		measures[key{t.From, t.ID}] = t.Measures
	}
	type row struct {
		Row
		waits []time.Duration
	}
	by := map[[2]string]*row{}
	var r []*row
	of := func(t Job) [2]string { return [2]string{cmp.Or(t.Project, t.Repo), t.Runner} }
	for _, t := range ts {
		f := by[of(t)]
		if f == nil {
			f = &row{Row: Row{Project: t.Project, Repo: t.Repo, Runner: t.Runner}}
			by[of(t)], r = f, append(r, f)
		}
		lasts, wait := t.End.Sub(t.StartedAt).Seconds(), max(0, t.StartedAt.Sub(t.QueuedAt))
		if m := measures[key{t.From, t.ID}]; m != nil {
			wait, f.MaxRAMMB = m.Wait(""), max(f.MaxRAMMB, m.RAMMB)
			if m.CPUMS > 0 {
				if f.Measured++; f.UsedHours == nil {
					f.UsedHours = new(float64)
				}
				*f.UsedHours += float64(m.CPUMS) / 3.6e6
			}
		}
		f.Runs++
		f.MeanS += lasts
		f.MaxS = max(f.MaxS, lasts)
		f.ReservedHours += lasts * t.Reserved().Cores() / 3600
		f.GrantedHours += lasts * float64(t.CoresGranted) / 3600
		f.WaitS += wait.Seconds()
		f.waits = append(f.waits, wait)
		if t.Bad() {
			f.FailuresPct++
		}
	}
	for _, t := range measured { // the ones that left the queue waited too
		if f := by[of(t)]; f != nil && t.StartedAt.IsZero() {
			f.Left++
			f.waits = append(f.waits, t.Measures.Wait(""))
		}
	}
	slices.SortStableFunc(r, func(a, b *row) int { return cmp.Compare(b.ReservedHours, a.ReservedHours) })
	rows := make([]Row, 0, len(r))
	for _, f := range r {
		n := float64(f.Runs)
		f.MeanS, f.WaitS, f.FailuresPct = f.MeanS/n, f.WaitS/n, 100*f.FailuresPct/n
		slices.Sort(f.waits)
		f.WaitP50S, f.WaitP95S = quantile(f.waits, 0.5).Seconds(), quantile(f.waits, 0.95).Seconds()
		rows = append(rows, f.Row)
	}
	return rows, nil
}
