package history

import (
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"trun/core/share"
)

// What the history knows of the files of a test suite (docs/specs/0015-share-a-suite.md, R-14 and R-15): how
// long each one takes on each machine, which ones skipped tests the last time a command ran there, and
// which ones are not given to a machine for a while.
const suitesSchema = `CREATE TABLE IF NOT EXISTS file_times (project TEXT, machine_key TEXT, file TEXT, t INTEGER, ms INTEGER, fingerprint TEXT, PRIMARY KEY (project, machine_key, file)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS suite_skips (project TEXT, fingerprint TEXT, machine_key TEXT, t INTEGER, skips TEXT, PRIMARY KEY (project, fingerprint, machine_key)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS file_bans (project TEXT, machine_key TEXT, file TEXT, t INTEGER, PRIMARY KEY (project, machine_key, file)) WITHOUT ROWID;`

const (
	suiteDays = 60
	banLasts  = 24 * time.Hour
)

// Learnt is what a run of a suite says of its files. Main and Helper are the keys of the machines;
// without a helper, the second one is empty.
type Learnt struct {
	Of     Of           `json:"of"`
	Main   string       `json:"main"`
	Helper string       `json:"helper,omitempty"`
	Result share.Result `json:"result"`
}

// LearnSuite stores what a suite has said.
func (d *DB) LearnSuite(l Learnt, now time.Time) error {
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	t, skips := now.UnixMilli(), map[string]string{}
	for _, x := range l.Result.Learnt {
		key := l.Main
		if x.Helper {
			key = l.Helper
		}
		if x.Skips != "" {
			skips[x.File] = x.Skips
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO file_times (project, machine_key, file, t, ms, fingerprint) VALUES (?,?,?,?,?,?)`,
			l.Of.Project, key, x.File, t, x.Took.Milliseconds(), l.Of.Fingerprint); err != nil {
			return err
		}
	}
	if l.Result.Skips { // of the files of the helper too: they only count if they skip what is skipped there
		b, _ := json.Marshal(skips)
		if _, err := tx.Exec(`INSERT OR REPLACE INTO suite_skips (project, fingerprint, machine_key, t, skips) VALUES (?,?,?,?,?)`,
			l.Of.Project, l.Of.Fingerprint, l.Main, t, string(b)); err != nil {
			return err
		}
	}
	for _, f := range l.Result.Better {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO file_bans (project, machine_key, file, t) VALUES (?,?,?,?)`, l.Of.Project, l.Helper, f, t); err != nil {
			return err
		}
	}
	for _, x := range []struct {
		table string
		lasts time.Duration
	}{{"file_times", suiteDays * 24 * time.Hour}, {"suite_skips", suiteDays * 24 * time.Hour}, {"file_bans", banLasts}} {
		if _, err := tx.Exec(`DELETE FROM `+x.table+` WHERE t<?`, now.Add(-x.lasts).UnixMilli()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// KnownSuite is what is known of the files of a project on a machine, for a command. The time of a file
// that has only run on another one is that of there, by what the files that ran on both took on each.
func (d *DB) KnownSuite(of Of, key string, now time.Time) (k share.Known, err error) {
	f, err := d.db.Query(`SELECT machine_key, file, ms FROM file_times WHERE project=? AND t>=? ORDER BY t`, of.Project, now.AddDate(0, 0, -suiteDays).UnixMilli())
	if err != nil {
		return k, err
	}
	defer f.Close()
	own, others := map[string]int64{}, map[string]map[string]int64{}
	for f.Next() {
		var machine, file string
		var ms int64
		if err := f.Scan(&machine, &file, &ms); err != nil {
			return k, err
		}
		if machine == key {
			own[file] = ms
			continue
		}
		if others[machine] == nil {
			others[machine] = map[string]int64{}
		}
		others[machine][file] = ms
	}
	if err := f.Err(); err != nil {
		return k, err
	}
	k.Times = make(map[string]time.Duration, len(own))
	for file, ms := range own {
		k.Times[file] = time.Duration(ms) * time.Millisecond
	}
	for _, theirs := range others {
		var here, there int64
		for file, ms := range theirs {
			if n, ok := own[file]; ok {
				here, there = here+n, there+ms
			}
		}
		times := 1.0
		if here > 0 && there > 0 {
			times = float64(here) / float64(there)
		}
		for file, ms := range theirs {
			if _, ok := own[file]; !ok {
				k.Times[file] = time.Duration(float64(ms) * times * float64(time.Millisecond))
			}
		}
	}
	var skips string
	switch err := d.db.QueryRow(`SELECT skips FROM suite_skips WHERE project=? AND fingerprint=? AND machine_key=? AND t>=?`,
		of.Project, of.Fingerprint, key, now.AddDate(0, 0, -suiteDays).UnixMilli()).Scan(&skips); {
	case errors.Is(err, sql.ErrNoRows):
		return k, nil
	case err != nil:
		return k, err
	}
	k.Ran = json.Unmarshal([]byte(skips), &k.Skips) == nil
	return k, nil
}

// Banned are the files of a project that failed on a machine and passed where the main run was, less
// than a day ago.
func (d *DB) Banned(project, key string, now time.Time) (files []string, err error) {
	ns, err := namesOf(d.db, `SELECT file FROM file_bans WHERE project=? AND machine_key=? AND t>=?`, project, key, now.Add(-banLasts).UnixMilli())
	return slices.Sorted(maps.Keys(ns)), err
}

// PassedOn says whether a runner has ever passed in a project on a machine. The jobs from before
// it was linked do not say where they ran, and it was here.
func (d *DB) PassedOn(project, runner, key string, here bool) bool {
	var n int
	err := d.db.QueryRow(`SELECT 1 FROM jobs WHERE project=? AND runner=? AND state='ok' AND (machine_key=? OR ? AND COALESCE(machine_key,'')='') LIMIT 1`, project, runner, key, here).Scan(&n)
	return err == nil
}
