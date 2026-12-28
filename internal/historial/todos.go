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
	t.Log, t.Cwd, t.Fingerprint, t.SnapshotID, t.OSLimit, t.CmdFinal, t.Relaunch = "", "", "", "", "", "", nil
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

// ClosedSince are the ones that ended after a turn, in order. The ones earlier than since are
// not told.
func (d *DB) ClosedSince(turn int64, since time.Time, n int) ([]Job, error) {
	ts, err := d.read(`WHERE t_fin IS NOT NULL AND t_inicio IS NOT NULL AND COALESCE(cierre,t_fin) > ? AND t_fin >= ? ORDER BY COALESCE(cierre,t_fin) LIMIT ?`, turn, since.UnixMilli(), n)
	for i := range ts {
		ts[i] = ts[i].Digest()
	}
	return ts, err
}

// TurnOf is the last one known from another machine.
func (d *DB) TurnOf(de string) (n int64) {
	_ = d.db.QueryRow(`SELECT COALESCE(MAX(cierre),0) FROM resumenes WHERE de=?`, de).Scan(&n)
	return n
}

// Receive stores what another machine tells about its own.
func (d *DB) Receive(de string, ts []Job) error {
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
		t.De = de
		b, _ := json.Marshal(t)
		if _, err := tx.Exec(`INSERT OR REPLACE INTO resumenes (de, id, t_fin, cierre, proyecto, trabajo) VALUES (?,?,?,?,?,?)`, de, t.ID, t.End.UnixMilli(), t.Turn, t.Project, string(b)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ForgetPeers deletes what the others told: this machine has left its group (R-23).
func (d *DB) ForgetPeers() error {
	_, err := d.db.Exec(`DELETE FROM resumenes`)
	return err
}

// Forget deletes what one machine told.
func (d *DB) Forget(de string) error {
	_, err := d.db.Exec(`DELETE FROM resumenes WHERE de=?`, de)
	return err
}

// Guest is the digest of a job from another machine.
func (d *DB) Guest(de string, id int) (*Job, error) {
	ts, err := d.readPeers(`WHERE de=? AND id=?`, de, id)
	if err != nil || len(ts) == 0 {
		return nil, err
	}
	return &ts[0], nil
}

func (d *DB) readPeers(where string, args ...any) ([]Job, error) {
	f, err := d.db.Query(`SELECT trabajo FROM resumenes `+where, args...)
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
	return t.State == "fallido" || t.State == "timeout" || t.State == "cortado"
}

// Finished jobs of every machine, from newest to oldest. What never got to start is not there.
func (d *DB) Finished(x Filter) ([]Job, error) {
	where, args := `WHERE t_fin >= ?`, []any{max(0, x.Since.UnixMilli())}
	if !x.Before.IsZero() {
		where, args = where+` AND t_fin <= ?`, append(args, x.Before.UnixMilli())
	}
	end := ` ORDER BY t_fin DESC, id DESC`
	if x.N > 0 && !x.Failures {
		end += ` LIMIT ` + strconv.Itoa(x.N)
	}
	myOnes, err := d.read(where+` AND t_inicio IS NOT NULL`+end, args...)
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
	Project       string  `json:"proyecto,omitempty"`
	Repo          string  `json:"repo"`
	Runner        string  `json:"runner"`
	Runs          int     `json:"ejecuciones"`
	MeanS         float64 `json:"media_s"`
	MaxS          float64 `json:"maximo_s"`
	FailuresPct   float64 `json:"fallos_pct"`
	ReservedHours float64 `json:"horas_cpu"`
	WaitS         float64 `json:"espera_media_s"`
}

// Stats of the jobs of every machine, from most to least CPU. Each one counts once.
func (d *DB) Stats(since time.Time) ([]Row, error) {
	ts, err := d.Finished(Filter{Since: since})
	if err != nil {
		return nil, err
	}
	por := map[[2]string]*Row{}
	var r []*Row
	for _, t := range ts {
		k := [2]string{cmp.Or(t.Project, t.Repo), t.Runner}
		f := por[k]
		if f == nil {
			f = &Row{Project: t.Project, Repo: t.Repo, Runner: t.Runner}
			por[k], r = f, append(r, f)
		}
		lasts := t.End.Sub(t.StartedAt).Seconds()
		f.Runs++
		f.MeanS += lasts
		f.MaxS = max(f.MaxS, lasts)
		f.ReservedHours += lasts * float64(t.CoresGranted) / 3600
		f.WaitS += max(0, t.StartedAt.Sub(t.QueuedAt).Seconds())
		if t.Bad() {
			f.FailuresPct++
		}
	}
	slices.SortStableFunc(r, func(a, b *Row) int { return cmp.Compare(b.ReservedHours, a.ReservedHours) })
	rows := make([]Row, 0, len(r))
	for _, f := range r {
		n := float64(f.Runs)
		f.MeanS, f.WaitS, f.FailuresPct = f.MeanS/n, f.WaitS/n, 100*f.FailuresPct/n
		rows = append(rows, *f)
	}
	return rows, nil
}
