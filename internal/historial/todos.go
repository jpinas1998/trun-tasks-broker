package historial

import (
	"cmp"
	"encoding/json"
	"slices"
	"strconv"
	"time"
)

// Este fichero junta lo de este equipo con los resúmenes de los demás (0004, R-3 y R-10).

// maxComando es lo que se cuenta a los demás de un comando: un agente puede lanzar uno de
// miles de líneas.
const maxComando = 400

// Resumen es lo que se cuenta de un trabajo a los demás equipos: ni la salida, ni los
// mensajes de los fallos, ni dónde está el registro.
func (t Trabajo) Resumen() Trabajo {
	t.Log, t.Cwd, t.Huella, t.Instantanea, t.LimiteSO, t.CmdFinal, t.Relanzar = "", "", "", "", "", "", nil
	if r := []rune(t.CmdOriginal); len(r) > maxComando {
		t.CmdOriginal = string(r[:maxComando]) + "…"
	}
	if t.Tests != nil {
		x := *t.Tests
		x.Fallos = nil
		t.Tests = &x
	}
	return t
}

// Cerrados son los que terminaron después de un turno, en orden. Los anteriores a desde no
// se cuentan.
func (d *DB) Cerrados(turno int64, desde time.Time, n int) ([]Trabajo, error) {
	ts, err := d.leer(`WHERE t_fin IS NOT NULL AND t_inicio IS NOT NULL AND COALESCE(cierre,t_fin) > ? AND t_fin >= ? ORDER BY COALESCE(cierre,t_fin) LIMIT ?`, turno, desde.UnixMilli(), n)
	for i := range ts {
		ts[i] = ts[i].Resumen()
	}
	return ts, err
}

// Turno es el último que se conoce de otro equipo.
func (d *DB) Turno(de string) (n int64) {
	_ = d.db.QueryRow(`SELECT COALESCE(MAX(cierre),0) FROM resumenes WHERE de=?`, de).Scan(&n)
	return n
}

// Recibir guarda lo que otro equipo cuenta de los suyos.
func (d *DB) Recibir(de string, ts []Trabajo) error {
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, t := range ts {
		if t.ID == 0 || t.Inicio.IsZero() || t.Fin.IsZero() {
			continue
		}
		t = t.Resumen()
		t.De = de
		b, _ := json.Marshal(t)
		if _, err := tx.Exec(`INSERT OR REPLACE INTO resumenes (de, id, t_fin, cierre, proyecto, trabajo) VALUES (?,?,?,?,?,?)`, de, t.ID, t.Fin.UnixMilli(), t.Cierre, t.Proyecto, string(b)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// OlvidarAjenos borra lo que contaron los demás: este equipo ha dejado su grupo (R-23).
func (d *DB) OlvidarAjenos() error {
	_, err := d.db.Exec(`DELETE FROM resumenes`)
	return err
}

// Olvidar borra lo que contó un equipo.
func (d *DB) Olvidar(de string) error {
	_, err := d.db.Exec(`DELETE FROM resumenes WHERE de=?`, de)
	return err
}

// Ajeno es el resumen de un trabajo de otro equipo.
func (d *DB) Ajeno(de string, id int) (*Trabajo, error) {
	ts, err := d.leerAjenos(`WHERE de=? AND id=?`, de, id)
	if err != nil || len(ts) == 0 {
		return nil, err
	}
	return &ts[0], nil
}

func (d *DB) leerAjenos(donde string, args ...any) ([]Trabajo, error) {
	f, err := d.db.Query(`SELECT trabajo FROM resumenes `+donde, args...)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var ts []Trabajo
	for f.Next() {
		var b string
		var t Trabajo
		if err := f.Scan(&b); err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(b), &t) == nil {
			ts = append(ts, t)
		}
	}
	return ts, f.Err()
}

// Filtro de la lista de terminados.
type Filtro struct {
	Fallos bool
	Antes  time.Time // los que acabaron entonces o antes; cero, desde el último
	Desde  time.Time
	N      int
}

// Mal dice si un trabajo cuenta como fallo: los cancelados, no (R-10).
func (t *Trabajo) Mal() bool {
	return t.Estado == "fallido" || t.Estado == "timeout" || t.Estado == "cortado"
}

// Terminados de todos los equipos, del más nuevo al más viejo. Lo que no llegó a empezar
// no está.
func (d *DB) Terminados(x Filtro) ([]Trabajo, error) {
	donde, args := `WHERE t_fin >= ?`, []any{max(0, x.Desde.UnixMilli())}
	if !x.Antes.IsZero() {
		donde, args = donde+` AND t_fin <= ?`, append(args, x.Antes.UnixMilli())
	}
	fin := ` ORDER BY t_fin DESC, id DESC`
	if x.N > 0 && !x.Fallos {
		fin += ` LIMIT ` + strconv.Itoa(x.N)
	}
	mios, err := d.leer(donde+` AND t_inicio IS NOT NULL`+fin, args...)
	if err != nil {
		return nil, err
	}
	suyos, err := d.leerAjenos(donde+fin, args...)
	if err != nil {
		return nil, err
	}
	ts := append(mios, suyos...)
	if x.Fallos {
		ts = slices.DeleteFunc(ts, func(t Trabajo) bool { return !t.Mal() })
	}
	slices.SortStableFunc(ts, func(a, b Trabajo) int { return cmp.Compare(b.Fin.UnixMilli(), a.Fin.UnixMilli()) })
	if x.N > 0 && len(ts) > x.N {
		ts = ts[:x.N]
	}
	return ts, nil
}

// Fila es lo que gasta un proyecto con un runner (RF-74).
type Fila struct {
	Proyecto    string  `json:"proyecto,omitempty"`
	Repo        string  `json:"repo"`
	Runner      string  `json:"runner"`
	Ejecuciones int     `json:"ejecuciones"`
	MediaS      float64 `json:"media_s"`
	MaximoS     float64 `json:"maximo_s"`
	FallosPct   float64 `json:"fallos_pct"`
	HorasCPU    float64 `json:"horas_cpu"`
	EsperaS     float64 `json:"espera_media_s"`
}

// Estadisticas de los trabajos de todos los equipos, de más a menos CPU. Cada uno cuenta
// una vez.
func (d *DB) Estadisticas(desde time.Time) ([]Fila, error) {
	ts, err := d.Terminados(Filtro{Desde: desde})
	if err != nil {
		return nil, err
	}
	por := map[[2]string]*Fila{}
	var r []*Fila
	for _, t := range ts {
		k := [2]string{cmp.Or(t.Proyecto, t.Repo), t.Runner}
		f := por[k]
		if f == nil {
			f = &Fila{Proyecto: t.Proyecto, Repo: t.Repo, Runner: t.Runner}
			por[k], r = f, append(r, f)
		}
		dura := t.Fin.Sub(t.Inicio).Seconds()
		f.Ejecuciones++
		f.MediaS += dura
		f.MaximoS = max(f.MaximoS, dura)
		f.HorasCPU += dura * float64(t.NucleosConcedidos) / 3600
		f.EsperaS += max(0, t.Inicio.Sub(t.Encolado).Seconds())
		if t.Mal() {
			f.FallosPct++
		}
	}
	slices.SortStableFunc(r, func(a, b *Fila) int { return cmp.Compare(b.HorasCPU, a.HorasCPU) })
	filas := make([]Fila, 0, len(r))
	for _, f := range r {
		n := float64(f.Ejecuciones)
		f.MediaS, f.EsperaS, f.FallosPct = f.MediaS/n, f.EsperaS/n, 100*f.FallosPct/n
		filas = append(filas, *f)
	}
	return filas, nil
}
