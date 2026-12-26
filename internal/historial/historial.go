// Package historial guarda cada trabajo en SQLite (RF-72, sección 6.5).
package historial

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

// Trabajo es la fila de la tabla `trabajos` y también lo que viaja por la API.
type Trabajo struct {
	ID                int                `json:"id"`
	Origen            string             `json:"origen"`
	Repo              string             `json:"repo"`
	Worktree          string             `json:"worktree"`
	Cwd               string             `json:"cwd"`
	Perfil            string             `json:"perfil"`
	Runner            string             `json:"runner"`
	CmdOriginal       string             `json:"cmd_original"`
	CmdFinal          string             `json:"cmd_final,omitempty"`
	Maquina           string             `json:"maquina,omitempty"`
	NucleosPedidos    int                `json:"nucleos_pedidos"`
	NucleosConcedidos int                `json:"nucleos_concedidos,omitempty"`
	LimiteSO          string             `json:"limite_so,omitempty"`
	Estado            string             `json:"estado"`
	Encolado          time.Time          `json:"t_encolado"`
	Inicio            time.Time          `json:"t_inicio,omitzero"`
	Fin               time.Time          `json:"t_fin,omitzero"`
	SyncMS            int64              `json:"t_sync_ms,omitempty"`
	DepsMS            int64              `json:"t_deps_ms,omitempty"`
	ExitCode          *int               `json:"exit_code,omitempty"`
	Tests             *resultado.Resumen `json:"tests,omitempty"`
	VueltaLocal       string             `json:"vuelta_a_local,omitempty"` // motivo; vacío = no hubo
	Instantanea       string             `json:"instantanea,omitempty"`
	Log               string             `json:"log,omitempty"`

	// Varios equipos (0003)
	Proyecto  string  `json:"proyecto,omitempty"` // identidad (R-28)
	Huella    string  `json:"huella,omitempty"`   // del comando y su carpeta: es «el mismo» otra vez
	Clave     string  `json:"maquina_clave,omitempty"`
	Red       string  `json:"red,omitempty"`          // vacía si no salió del equipo
	Relanzado string  `json:"relanzado_de,omitempty"` // equipo donde se cortó
	Repetido  string  `json:"repetido,omitempty"`     // equipo donde se corrió antes de comprobarlo aquí
	Recorrido []Etapa `json:"recorrido,omitempty"`

	// Panel (0004)
	De         string    `json:"de,omitempty"`     // clave del equipo que lo lanzó; vacía si es este
	Cierre     int64     `json:"cierre,omitempty"` // turno en que terminó: para poner al día a los demás
	Exige      []string  `json:"exige,omitempty"`  // sistema y herramientas que necesita su proyecto
	CanceladoD string    `json:"cancelado_desde,omitempty"`
	Repetible  bool      `json:"repetible,omitempty"` // relanzarlo no hace dos veces lo mismo
	Suelto     bool      `json:"suelto,omitempty"`    // de una carpeta sin proyecto
	Relanzar   *Relanzar `json:"-"`
}

// Relanzar es lo que hace falta para lanzarlo otra vez. No sale de este equipo.
type Relanzar struct {
	Args    []string `json:"args,omitempty"` // opciones, `--` si hace falta, y el comando
	Cwd     string   `json:"cwd"`
	Secreto bool     `json:"secreto,omitempty"` // el comando llevaba uno: no se ha guardado
}

// Etapa es un tramo de la vida de un trabajo: esperar, copiar, instalar, correr…
type Etapa struct {
	Fase   string `json:"fase"`
	Equipo string `json:"equipo,omitempty"`
	Clave  string `json:"clave,omitempty"` // la del equipo, que puede cambiar de nombre
	MS     int64  `json:"ms"`
	Texto  string `json:"texto,omitempty"`
}

const esquema = `CREATE TABLE IF NOT EXISTS trabajos (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	origen TEXT, repo TEXT, worktree TEXT, cwd TEXT, perfil TEXT, runner TEXT,
	cmd_original TEXT, cmd_final TEXT, maquina TEXT,
	nucleos_pedidos INTEGER, nucleos_concedidos INTEGER, limite_so TEXT, estado TEXT,
	t_encolado INTEGER, t_inicio INTEGER, t_fin INTEGER, t_sync_ms INTEGER, t_deps_ms INTEGER,
	exit_code INTEGER, tests_ok INTEGER, tests_fallidos INTEGER, tests_omitidos INTEGER, fallos TEXT,
	vuelta_a_local INTEGER, vuelta_motivo TEXT, instantanea TEXT, log TEXT);
CREATE INDEX IF NOT EXISTS trabajos_fin ON trabajos(t_fin);`

// Columnas que ha ido ganando la tabla: un historial anterior las recibe vacías.
var columnas = []string{"proyecto TEXT", "huella TEXT", "maquina_clave TEXT", "red TEXT", "relanzado_de TEXT", "repetido TEXT", "recorrido TEXT",
	"cierre INTEGER", "exige TEXT", "cancelado_desde TEXT", "repetible INTEGER", "relanzar TEXT", "suelto INTEGER"}

// Lo que otros equipos cuentan de sus trabajos terminados: las mismas columnas, pero cada
// uno se nombra por equipo y número (0004, R-3).
const esquemaAjenos = `CREATE TABLE IF NOT EXISTS resumenes (de TEXT, id INTEGER, t_fin INTEGER, cierre INTEGER, proyecto TEXT, trabajo TEXT, PRIMARY KEY (de, id));
CREATE INDEX IF NOT EXISTS resumenes_fin ON resumenes(t_fin);
CREATE INDEX IF NOT EXISTS trabajos_cierre ON trabajos(cierre);`

type DB struct{ db *sql.DB }

func (d *DB) ampliar() error {
	f, err := d.db.Query(`SELECT name FROM pragma_table_info('trabajos')`)
	if err != nil {
		return err
	}
	hay := map[string]bool{}
	for f.Next() {
		var n string
		if err := f.Scan(&n); err != nil {
			return err
		}
		hay[n] = true
	}
	if err := errors.Join(f.Err(), f.Close()); err != nil {
		return err
	}
	for _, c := range columnas {
		n, _, _ := strings.Cut(c, " ")
		if !hay[n] {
			if _, err := d.db.Exec(`ALTER TABLE trabajos ADD COLUMN ` + c); err != nil {
				return err
			}
		}
	}
	_, err = d.db.Exec(`CREATE INDEX IF NOT EXISTS trabajos_huella ON trabajos(huella);` + esquemaAjenos)
	return err
}

func Abrir() (*DB, error) {
	db, err := sql.Open("sqlite", "file:"+config.Ruta("trun.db")+"?_pragma=busy_timeout(2000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(esquema); err != nil {
		db.Close()
		return nil, err
	}
	_ = os.Chmod(config.Ruta("trun.db"), 0o600)
	d := &DB{db}
	if err := d.ampliar(); err != nil {
		db.Close()
		return nil, err
	}
	return d, nil
}

func (d *DB) Cerrar() {
	if d != nil {
		d.db.Close()
	}
}

func enJSON(v any, hay bool) any {
	if !hay {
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

// Crear reserva el id de un trabajo nuevo.
func (d *DB) Crear(t *Trabajo) error {
	r, err := d.db.Exec(`INSERT INTO trabajos (origen, repo, worktree, cwd, perfil, runner, cmd_original, nucleos_pedidos, estado, t_encolado, proyecto, huella, exige, repetible, relanzar, suelto)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, t.Origen, t.Repo, t.Worktree, t.Cwd, t.Perfil, t.Runner, t.CmdOriginal, t.NucleosPedidos, t.Estado, ms(t.Encolado), t.Proyecto, t.Huella,
		enJSON(t.Exige, len(t.Exige) > 0), t.Repetible, enJSON(t.Relanzar, t.Relanzar != nil), t.Suelto)
	if err != nil {
		return err
	}
	id, err := r.LastInsertId()
	t.ID = int(id)
	return err
}

// Guardar actualiza lo que cambia durante la vida del trabajo.
func (d *DB) Guardar(t *Trabajo) error {
	var ok, mal, om, fallos any
	if t.Tests != nil {
		ok, mal, om, fallos = t.Tests.OK, t.Tests.Fallidos, t.Tests.Omitidos, enJSON(t.Tests.Fallos, true)
	}
	var salida any
	if t.ExitCode != nil {
		salida = *t.ExitCode
	}
	// El turno sube siempre, aunque cambie el reloj: así nadie se pierde uno al ponerse al día.
	var cierre any
	if !t.Fin.IsZero() {
		cierre = time.Now().UnixMilli()
	}
	err := d.db.QueryRow(`UPDATE trabajos SET runner=?, cmd_final=?, maquina=?, nucleos_concedidos=?, limite_so=?, estado=?, t_inicio=?, t_fin=?,
		t_sync_ms=?, t_deps_ms=?, exit_code=?, tests_ok=?, tests_fallidos=?, tests_omitidos=?, fallos=?, vuelta_a_local=?, vuelta_motivo=?,
		instantanea=?, log=?, maquina_clave=?, red=?, relanzado_de=?, repetido=?, recorrido=?, cancelado_desde=?,
		cierre=CASE WHEN ? IS NULL THEN NULL ELSE COALESCE(cierre, MAX(?, (SELECT COALESCE(MAX(cierre),0)+1 FROM trabajos))) END
		WHERE id=? RETURNING COALESCE(cierre,0)`,
		t.Runner, t.CmdFinal, t.Maquina, t.NucleosConcedidos, t.LimiteSO, t.Estado, ms(t.Inicio), ms(t.Fin), t.SyncMS, t.DepsMS,
		salida, ok, mal, om, fallos, t.VueltaLocal != "", t.VueltaLocal, t.Instantanea, t.Log,
		t.Clave, t.Red, t.Relanzado, t.Repetido, enJSON(t.Recorrido, len(t.Recorrido) > 0), t.CanceladoD, cierre, cierre, t.ID).Scan(&t.Cierre)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // lo borraron a mano mientras corría
	}
	return err
}

// Huerfanos cierra los trabajos que quedaron a medias en un corte de luz: todos menos los
// que siguen. Dice cuántos eran.
func (d *DB) Huerfanos(siguen []int) (int64, error) {
	b, _ := json.Marshal(append([]int{}, siguen...))
	r, err := d.db.Exec(`UPDATE trabajos SET estado='cancelado', t_fin=COALESCE(t_inicio, t_encolado), cierre=?+id
		WHERE t_fin IS NULL AND id NOT IN (SELECT value FROM json_each(?))`, time.Now().UnixMilli(), string(b))
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

// EnMarcha son los que corrían en este equipo cuando trund se paró.
func (d *DB) EnMarcha(clave string) (ids []int, err error) {
	ts, err := d.leer(`WHERE t_fin IS NULL AND estado='ejecutando' AND COALESCE(maquina_clave,'') IN ('', ?)`, clave)
	for _, t := range ts {
		ids = append(ids, t.ID)
	}
	return ids, err
}

// Recientes devuelve los últimos n trabajos terminados.
func (d *DB) Recientes(n int) ([]Trabajo, error) {
	return d.leer(`WHERE t_fin IS NOT NULL ORDER BY id DESC LIMIT ?`, n)
}

func (d *DB) Uno(id int) (*Trabajo, error) {
	ts, err := d.leer(`WHERE id=?`, id)
	if err != nil || len(ts) == 0 {
		return nil, err
	}
	return &ts[0], nil
}

func (d *DB) leer(donde string, args ...any) ([]Trabajo, error) {
	f, err := d.db.Query(`SELECT id, origen, repo, worktree, cwd, perfil, COALESCE(runner,''), cmd_original, COALESCE(cmd_final,''), COALESCE(maquina,''),
		nucleos_pedidos, COALESCE(nucleos_concedidos,0), COALESCE(limite_so,''), estado, t_encolado, COALESCE(t_inicio,0), COALESCE(t_fin,0),
		exit_code, tests_ok, tests_fallidos, tests_omitidos, COALESCE(fallos,''), COALESCE(vuelta_motivo,''), COALESCE(log,''),
		COALESCE(t_sync_ms,0), COALESCE(t_deps_ms,0), COALESCE(proyecto,''), COALESCE(huella,''), COALESCE(maquina_clave,''), COALESCE(red,''),
		COALESCE(relanzado_de,''), COALESCE(repetido,''), COALESCE(recorrido,''), COALESCE(cierre,t_fin,0), COALESCE(exige,''), COALESCE(cancelado_desde,''),
		COALESCE(repetible,0), COALESCE(relanzar,''), COALESCE(suelto,0) FROM trabajos `+donde, args...)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var ts []Trabajo
	for f.Next() {
		var t Trabajo
		var enc, ini, fin int64
		var salida, ok, mal, om sql.NullInt64
		var fallos, recorrido, exige, relanzar string
		if err := f.Scan(&t.ID, &t.Origen, &t.Repo, &t.Worktree, &t.Cwd, &t.Perfil, &t.Runner, &t.CmdOriginal, &t.CmdFinal, &t.Maquina,
			&t.NucleosPedidos, &t.NucleosConcedidos, &t.LimiteSO, &t.Estado, &enc, &ini, &fin, &salida, &ok, &mal, &om, &fallos, &t.VueltaLocal, &t.Log,
			&t.SyncMS, &t.DepsMS, &t.Proyecto, &t.Huella, &t.Clave, &t.Red, &t.Relanzado, &t.Repetido, &recorrido,
			&t.Cierre, &exige, &t.CanceladoD, &t.Repetible, &relanzar, &t.Suelto); err != nil {
			return nil, err
		}
		t.Encolado = time.UnixMilli(enc)
		if ini > 0 {
			t.Inicio = time.UnixMilli(ini)
		}
		if fin > 0 {
			t.Fin = time.UnixMilli(fin)
		}
		if salida.Valid {
			n := int(salida.Int64)
			t.ExitCode = &n
		}
		if ok.Valid {
			t.Tests = &resultado.Resumen{Runner: t.Runner, OK: int(ok.Int64), Fallidos: int(mal.Int64), Omitidos: int(om.Int64)}
			_ = json.Unmarshal([]byte(fallos), &t.Tests.Fallos)
		}
		for _, x := range []struct {
			de string
			a  any
		}{{recorrido, &t.Recorrido}, {exige, &t.Exige}, {relanzar, &t.Relanzar}} {
			if x.de != "" {
				_ = json.Unmarshal([]byte(x.de), x.a)
			}
		}
		ts = append(ts, t)
	}
	return ts, f.Err()
}

// Habitual es la mediana de lo que tardó ese comando las últimas 5 veces, en cualquier
// equipo y sin contar la copia ni la instalación (0003, R-4). ok es falso sin historial.
func (d *DB) Habitual(proyecto, huella string) (dura time.Duration, ok bool) {
	f, err := d.db.Query(`SELECT t_fin-t_inicio-COALESCE(t_sync_ms,0)-COALESCE(t_deps_ms,0) FROM trabajos
		WHERE huella=? AND proyecto=? AND estado IN ('ok','fallido') AND t_inicio IS NOT NULL ORDER BY id DESC LIMIT 5`, huella, proyecto)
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
