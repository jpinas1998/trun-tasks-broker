package history

import (
	"database/sql"
	"errors"
	"time"

	"trun/core/plan"
)

// What the history knows of how many cores a test is worth giving (docs/specs/0011).

// fits: a code that went worse with more cores went better with these (R-7, R-8). It does not go with the job: the one
// that failed on another machine is repeated here, and only the last one stays in the history.
const stepsSchema = `CREATE TABLE IF NOT EXISTS fits (t INTEGER, project TEXT, fingerprint TEXT, runner TEXT, machine_key TEXT, cores INTEGER);
CREATE INDEX IF NOT EXISTS fits_project ON fits(project, t);`

// Of is a command, or all the ones of a runner in a project.
type Of struct {
	Project     string
	Fingerprint string
	Runner      string // without a fingerprint
}

func (o Of) where() (column, value string) {
	if o.Fingerprint != "" {
		return "fingerprint", o.Fingerprint
	}
	return "runner", o.Runner
}

// Ran are the runs that say a step, by machine and from the first to the last: the ones launched here
// that asked for some cores, ended by themselves and got at least those (0009, R-2). Of a runner, only
// the long ones, which are the ones that say something.
func (d *DB) Ran(of Of, asked int, now time.Time) map[string][]plan.Ran {
	column, value := of.where()
	if value == "" {
		return nil
	}
	f, err := d.db.Query(`SELECT key, cores, cpu, lasts, t, fits FROM (
			SELECT COALESCE(machine_key,'') key, cores_granted cores, cpu_ms-COALESCE(cpu_invalid_ms,0) cpu, `+lasts+` lasts, t_end t, 0 fits
			FROM jobs WHERE `+column+`=?1 AND project=?2 AND state IN ('ok','failed') AND cpu_ms IS NOT NULL AND cores_requested=?3 AND cores_granted>=?3 AND t_end>=?4`+whole+`
			UNION ALL SELECT machine_key, cores, 1, 1, t, 1 FROM fits WHERE `+column+`=?1 AND project=?2 AND t>=?4)
		WHERE cpu>0 AND lasts>0 ORDER BY t, fits`, value, of.Project, asked, now.AddDate(0, 0, -plan.StepDays).UnixMilli())
	if err != nil {
		return nil
	}
	defer f.Close()
	r := map[string][]plan.Ran{}
	for f.Next() {
		var key string
		var cores int
		var cpu, lasts, t int64
		var fits bool
		if f.Scan(&key, &cores, &cpu, &lasts, &t, &fits) != nil {
			return nil
		}
		x := plan.Ran{Cores: cores, Ended: time.UnixMilli(t), Fits: fits}
		if !fits {
			x.Used, x.Long = float64(cpu)/float64(lasts), plan.IsLong(time.Duration(lasts)*time.Millisecond, time.Duration(cpu)*time.Millisecond)
		}
		if of.Fingerprint != "" || x.Long || fits {
			r[key] = append(r[key], x)
		}
	}
	return r
}

// Fits notes that what went worse on a machine with more cores went better with these.
func (d *DB) Fits(of Of, key string, cores int, now time.Time) error {
	_, err := d.db.Exec(`INSERT INTO fits (t, project, fingerprint, runner, machine_key, cores) VALUES (?, ?, ?, ?, ?, ?)`, now.UnixMilli(), of.Project, of.Fingerprint, of.Runner, key, cores)
	return err
}

// Passed is the largest number of cores a command has ever passed with; 0, it never has.
func (d *DB) Passed(of Of) (cores int, err error) {
	err = d.db.QueryRow(`SELECT COALESCE(MAX(cores_granted), 0) FROM jobs WHERE fingerprint=? AND project=? AND state='ok'`+whole, of.Fingerprint, of.Project).Scan(&cores)
	return cores, err
}

// FailedWithin is the last run of a command, of the ones that got to run, that had these cores at the
// most, if it failed; nil if not.
func (d *DB) FailedWithin(of Of, cores int) (*Job, error) {
	return d.lastFailed(`SELECT id, state FROM jobs WHERE fingerprint=?1 AND project=?2 AND state IN ('ok','failed') AND cpu_ms IS NOT NULL AND cores_granted<=?3`+whole+` ORDER BY id DESC LIMIT 1`, of, cores)
}

// FailedWithMore is the last run of a command that was given more cores than these, on top of what it
// asked for, if it failed and that has not been noted yet for its machine; nil if there is none.
func (d *DB) FailedWithMore(of Of, cores int) (*Job, error) {
	return d.lastFailed(`SELECT id, state FROM jobs WHERE fingerprint=?1 AND project=?2 AND state IN ('ok','failed') AND cpu_ms IS NOT NULL AND cores_granted>?3 AND cores_granted>cores_requested`+whole+`
		AND t_end>COALESCE((SELECT MAX(t) FROM fits WHERE fingerprint=?1 AND project=?2 AND cores<=?3 AND machine_key=COALESCE(jobs.machine_key,'')), 0) ORDER BY id DESC LIMIT 1`, of, cores)
}

func (d *DB) lastFailed(query string, of Of, cores int) (*Job, error) {
	var id int
	var state string
	err := d.db.QueryRow(query, of.Fingerprint, of.Project, cores).Scan(&id, &state)
	if errors.Is(err, sql.ErrNoRows) || err == nil && state != "failed" {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return d.One(id)
}
