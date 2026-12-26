package daemon

import (
	"encoding/json"
	"os"
	"time"

	"trun/internal/config"
	"trun/internal/historial"
)

// Este fichero lleva a cada equipo lo que los demás han terminado y lo último que se supo
// de los que no están (0004, R-3).

const loteResumenes = 200

// Un equipo dice «hay terminados» y los demás le piden desde el último que tienen: así da
// lo mismo cuántos se pierdan por el camino.
type resumenes struct {
	Trabajos []historial.Trabajo `json:"trabajos"`
	Mas      bool                `json:"mas,omitempty"`
}

// anunciar avisa a los demás de que hay un trabajo más en el historial. Sin d.mu.
func (d *Daemon) anunciar() {
	if d.red == nil || d.hist == nil {
		return
	}
	for _, m := range d.red.Doc().Miembros(d.red.Yo()) {
		if m.Clave != d.red.Yo() {
			_ = d.red.Enviar(m.Clave, "terminados", nil)
		}
	}
}

func (d *Daemon) pedirResumenes(clave string) {
	if d.hist != nil {
		_ = d.red.Enviar(clave, "dame", d.hist.Turno(clave))
	}
}

func (d *Daemon) darResumenes(clave string, turno int64) {
	if d.hist == nil {
		return
	}
	ts, err := d.hist.Cerrados(turno, d.guardaDesde(), loteResumenes)
	if err != nil || len(ts) == 0 {
		return
	}
	_ = d.red.Enviar(clave, "resumenes", resumenes{ts, len(ts) == loteResumenes})
}

// guardaDesde: lo que gasta más CPU se mira en 7 días, aunque la salida se borre antes.
func (d *Daemon) guardaDesde() time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	return time.Now().AddDate(0, 0, -max(7, d.dias[0]))
}

func (d *Daemon) lleganResumenes(clave string, r resumenes) {
	d.mu.Lock()
	desfase := time.Duration(0)
	if l := d.lejos[clave]; l != nil {
		desfase = l.desfase
	}
	d.mu.Unlock()
	if desfase != 0 { // su reloj no va con el de aquí
		for i := range r.Trabajos {
			t := &r.Trabajos[i]
			t.Encolado, t.Inicio, t.Fin = t.Encolado.Add(desfase), t.Inicio.Add(desfase), t.Fin.Add(desfase)
		}
	}
	if err := d.hist.Recibir(clave, r.Trabajos); err != nil {
		d.reg.Printf("no se pudo guardar lo que han terminado los demás: %v", err)
		return
	}
	d.mu.Lock()
	d.terminados++
	d.mu.Unlock()
	if r.Mas {
		d.pedirResumenes(clave)
	}
}

// saleDelGrupo: a este equipo lo han desvinculado, o ha salido él. Los demás conservan sus
// resúmenes, y él borra los de ellos (R-23).
func (d *Daemon) saleDelGrupo() {
	if d.hist != nil {
		if err := d.hist.OlvidarAjenos(); err != nil {
			d.reg.Printf("no se pudo borrar el historial de los demás: %v", err)
		}
	}
	d.mu.Lock()
	d.terminados++
	d.mu.Unlock()
}

// Lo último que se supo de cada equipo, por si trund se reinicia con alguno sin conexión.

type visto struct {
	Estado EstadoMaquina `json:"estado"`
	Desde  int64         `json:"desde"`
}

func rutaVistos() string { return config.Ruta("equipos.json") }

func (d *Daemon) leerVistos() {
	var vs map[string]visto
	if b, err := os.ReadFile(rutaVistos()); err != nil || json.Unmarshal(b, &vs) != nil {
		return
	}
	for k, v := range vs {
		d.lejos[k] = &lejano{estado: v.Estado, desde: time.UnixMilli(v.Desde)}
	}
}

// guardarVistos con d.mu tomado.
func (d *Daemon) guardarVistos() {
	if d.red == nil {
		return
	}
	vs := map[string]visto{}
	for k, l := range d.lejos {
		v := visto{l.estado, l.desde.UnixMilli()}
		if l.desde.IsZero() {
			v.Desde = time.Now().UnixMilli()
		}
		v.Estado.Lanzados, v.Estado.Corren = nil, nil
		vs[k] = v
	}
	b, _ := json.Marshal(vs)
	if err := config.EscribirAtomico(rutaVistos(), b, 0o600); err != nil {
		d.reg.Printf("no se pudo guardar lo último que se sabe de los demás: %v", err)
	}
}

// lanzados son los trabajos de este equipo que están en cola o en marcha. Con d.mu tomado.
func (d *Daemon) lanzados() []Lanzado {
	r := []Lanzado{}
	uno := func(t *trabajo) Lanzado {
		x := t.reg
		return Lanzado{De: d.local.Clave, ID: x.ID, Proyecto: x.Proyecto, Suelto: x.Suelto, Repo: x.Repo, Worktree: x.Worktree, Runner: x.Runner, Comando: x.Resumen().CmdOriginal,
			Origen: x.Origen, Estado: x.Estado, Equipo: x.Clave, Nucleos: x.NucleosConcedidos, Encolado: x.Encolado, Inicio: x.Inicio}
	}
	for _, t := range d.trabajos {
		if t.plan.Concedidos > 0 && !t.plan.Reservando {
			r = append(r, uno(t))
		}
	}
	for i, p := range d.plan.Cola {
		l := uno(d.trabajos[p.ID])
		l.Estado, l.Equipo, l.Nucleos, l.Posicion, l.Motivo, l.Inicio = "en_cola", "", 0, i+1, p.Motivo, time.Time{}
		r = append(r, l)
	}
	return r
}

// apuntarCPU guarda la media de cada minuto de la última hora. Con d.mu tomado.
func (d *Daemon) apuntarCPU(c float64, ahora time.Time) {
	const minutos = 60
	h := &d.hora
	if m := ahora.Unix() / 60; m != h.minuto {
		if h.n > 0 {
			h.medias = append(h.medias, int(h.suma/float64(h.n)+0.5))
			for i := h.minuto + 1; i < m && len(h.medias) < 2*minutos; i++ { // el equipo estuvo dormido
				h.medias = append(h.medias, -1)
			}
			h.medias = h.medias[max(0, len(h.medias)-minutos):]
		}
		h.minuto, h.suma, h.n = m, 0, 0
	}
	h.suma += c
	h.n++
}

type horaCPU struct {
	medias []int
	minuto int64
	suma   float64
	n      int
}

// ponerExtras añade lo que solo usa el panel. Con d.mu tomado.
func (d *Daemon) ponerExtras(e *EstadoMaquina) {
	e.Lanzados, e.CPUHora, e.Limpieza, e.Claude, e.Arranque, e.SinSesion = d.lanzados(), d.hora.medias, d.limpieza, d.claude, d.arranca, d.sinSesion
	e.RAM, e.RAMUsada = float64(d.ram[0]>>20)/1024, float64(d.ram[1]>>20)/1024
	e.Reloj = time.Now().UnixMilli()
}
