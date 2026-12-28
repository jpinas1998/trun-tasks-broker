package history

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"

	"trun/internal/config"
	"trun/internal/legacy"
)

// The history of the versions that spoke Spanish (RNF-18): its tables and columns.
const (
	oldJobs    = "trabajos"
	oldDigests = "resumenes"
)

var oldColumns = map[string]map[string]string{
	"jobs": {"origen": "origin", "perfil": "profile", "maquina": "machine", "nucleos_pedidos": "cores_requested", "nucleos_concedidos": "cores_granted",
		"limite_so": "os_limit", "estado": "state", "t_encolado": "t_queued", "t_inicio": "t_start", "t_fin": "t_end",
		"tests_fallidos": "tests_failed", "tests_omitidos": "tests_skipped", "fallos": "failures", "vuelta_a_local": "local_fallback", "vuelta_motivo": "fallback_reason",
		"instantanea": "snapshot", "proyecto": "project", "huella": "fingerprint", "maquina_clave": "machine_key", "red": "network",
		"relanzado_de": "relaunched_from", "repetido": "repeated_from", "recorrido": "journey", "cierre": "turn", "exige": "needs",
		"cancelado_desde": "cancelled_from", "repetible": "repeatable", "relanzar": "relaunch", "suelto": "loose"},
	"digests": {"de": "owner", "t_fin": "t_end", "cierre": "turn", "proyecto": "project", "trabajo": "job"},
}

// modernise gives the new names to an earlier history. All of it changes or nothing does, and a
// copy of how it was stays in the folder of what is old.
func modernise(db *sql.DB) (err error) {
	old, err := namesOf(db, `SELECT name FROM sqlite_master WHERE type='table'`)
	if err != nil || !old[oldJobs] || old["jobs"] {
		return err
	}
	kept := config.Path(legacy.Kept, "trun.db")
	if _, e := os.Lstat(kept); errors.Is(e, os.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(kept), 0o700); err != nil {
			return err
		}
		if _, err := db.Exec(`VACUUM INTO ?`, kept); err != nil {
			return err
		}
		_ = os.Chmod(kept, 0o600)
	}
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, i := range []string{"trabajos_fin", "trabajos_huella", "trabajos_cierre", "resumenes_fin"} {
		if _, err := tx.Exec(`DROP INDEX IF EXISTS ` + i); err != nil {
			return err
		}
	}
	for _, t := range [][2]string{{oldJobs, "jobs"}, {oldDigests, "digests"}} {
		if !old[t[0]] {
			continue
		}
		if _, err := tx.Exec(`ALTER TABLE ` + t[0] + ` RENAME TO ` + t[1]); err != nil {
			return err
		}
		present, err := namesOf(tx, `SELECT name FROM pragma_table_info('`+t[1]+`')`)
		if err != nil {
			return err
		}
		for a, b := range oldColumns[t[1]] {
			if present[a] {
				if _, err := tx.Exec(`ALTER TABLE ` + t[1] + ` RENAME COLUMN ` + a + ` TO ` + b); err != nil {
					return err
				}
				delete(present, a)
				present[b] = true
			}
		}
		// A column keeps the words of the key it travels with, except the ones kept as JSON.
		for c, say := range map[string]func(string) string{
			"origin": word("origin"), "state": word("state"), "profile": word("profile"), "runner": word("runner"), "network": word("network"), "worktree": word("worktree"),
			"journey": document, "failures": document, "relaunch": document, "job": document,
		} {
			if present[c] {
				if err := retell(tx, t[1], c, say); err != nil {
					return err
				}
			}
		}
	}
	return tx.Commit()
}

func word(key string) func(string) string {
	return func(s string) string { return legacy.Word(key, s) }
}

func document(s string) string { return string(legacy.Modern([]byte(s))) }

type asker interface {
	Query(string, ...any) (*sql.Rows, error)
}

func namesOf(db asker, query string, args ...any) (map[string]bool, error) {
	f, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := map[string]bool{}
	for f.Next() {
		var n string
		if err := f.Scan(&n); err != nil {
			return nil, err
		}
		r[n] = true
	}
	return r, f.Err()
}

// retell says again every value of a column.
func retell(tx *sql.Tx, table, column string, say func(string) string) error {
	f, err := tx.Query(`SELECT rowid, ` + column + ` FROM ` + table + ` WHERE typeof(` + column + `)='text' AND ` + column + `<>''`)
	if err != nil {
		return err
	}
	defer f.Close()
	changed := map[int64]string{}
	for f.Next() {
		var row int64
		var was string
		if err := f.Scan(&row, &was); err != nil {
			return err
		}
		if n := say(was); n != was {
			changed[row] = n
		}
	}
	if err := errors.Join(f.Err(), f.Close()); err != nil {
		return err
	}
	set, err := tx.Prepare(`UPDATE ` + table + ` SET ` + column + `=? WHERE rowid=?`)
	if err != nil {
		return err
	}
	defer set.Close()
	for row, n := range changed {
		if _, err := set.Exec(n, row); err != nil {
			return err
		}
	}
	return nil
}
