package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"trun/internal/config"
	"trun/internal/grupo"
)

// Limpieza es cuántos días guarda un equipo y, si le han pedido guardar menos y nadie lo ha
// confirmado, cuánto se borraría (0004, R-25).
type Limpieza struct {
	Usa     [2]int  `json:"usa"` // salidas y copias
	Pide    *[2]int `json:"pide,omitempty"`
	Salidas int     `json:"salidas,omitempty"` // las que se borrarían
	Copias  int     `json:"copias,omitempty"`
}

var deLimpieza = [2]string{config.AjusteSalidas, config.AjusteCopias}

// comoAjustes son esos días con el nombre de su ajuste común.
func comoAjustes(dias [2]int) map[string]string {
	return map[string]string{deLimpieza[0]: itoa(dias[0]), deLimpieza[1]: itoa(dias[1])}
}

func rutaDias() string { return config.Ruta("limpieza.json") }

// leerDias son los días con los que se estaba limpiando. Un equipo que aún no ha guardado
// nada empieza con los que tenga puestos.
func (d *Daemon) leerDias() {
	pide := d.pide()
	if b, err := os.ReadFile(rutaDias()); err == nil && json.Unmarshal(b, &d.dias) == nil && d.dias[0] > 0 && d.dias[1] > 0 {
		return
	}
	salidas, _ := filepath.Glob(config.Ruta("logs", "*.log"))
	if d.dias = pide; len(salidas)+len(copiasAqui()) > 0 { // viene de una versión anterior: tampoco ahí se borra sin preguntar
		f := config.PorDefecto().Limpieza
		d.dias = [2]int{max(pide[0], f.LogTTLDays), max(pide[1], f.WorkTTLDays)}
	}
	d.guardarDias()
}

func (d *Daemon) pide() [2]int { return [2]int{d.cfg.Limpieza.LogTTLDays, d.cfg.Limpieza.WorkTTLDays} }

func (d *Daemon) guardarDias() {
	b, _ := json.Marshal(d.dias)
	if err := config.EscribirAtomico(rutaDias(), b, 0o600); err != nil {
		d.reg.Printf("no se pudieron guardar los días de limpieza: %v", err)
	}
}

// ajustarDias pone en uso los días que se piden: si son más, ya; si son menos, solo cuando
// una persona lo ha confirmado. Sin d.mu.
func (d *Daemon) ajustarDias() {
	var si [2]string
	if d.red != nil {
		for i, k := range deLimpieza {
			si[i] = d.red.Confirmada(k)
		}
	}
	d.mu.Lock()
	before, pide := d.dias, d.pide()
	for i := range pide {
		if pide[i] >= d.dias[i] || si[i] == itoa(pide[i]) {
			d.dias[i] = pide[i]
		}
	}
	baja := d.dias[0] < before[0] || d.dias[1] < before[1]
	if d.dias != before {
		d.guardarDias()
		d.reg.Printf("limpieza: se guardan %d días de salidas y %d de copias", d.dias[0], d.dias[1])
	}
	d.mu.Unlock()
	d.contarLimpieza()
	if baja {
		go func() {
			d.limpiarLogs()
			d.limpiarCopias(context.Background())
		}()
	}
}

// limpiezaDe es lo que guarda un equipo sin conexión y si espera a una persona. Él no puede
// contar que ya se ha decidido, así que se mira en el grupo. Con d.mu tomado.
func (d *Daemon) limpiezaDe(doc *group.Doc, key string, l *Limpieza) *Limpieza {
	if l == nil {
		return nil
	}
	r, pide := &Limpieza{Usa: l.Usa}, d.pide()
	for i, k := range deLimpieza {
		if pide[i] >= r.Usa[i] || doc.Confirmada(key, k) != "" {
			r.Usa[i] = pide[i] // lo hará al volver, sin preguntar
		} else {
			r.Pide = &pide
		}
	}
	return r
}

// contarLimpieza mira cuánto se borraría con lo que se pide.
func (d *Daemon) contarLimpieza() {
	d.mu.Lock()
	l := &Limpieza{Usa: d.dias}
	pide := d.pide()
	d.mu.Unlock()
	if pide[0] < l.Usa[0] || pide[1] < l.Usa[1] {
		l.Pide = &pide
		l.Salidas, l.Copias = sobran(l.Usa, pide)
	}
	d.mu.Lock()
	d.limpieza = l
	d.mu.Unlock()
	d.contar()
}

// sobran cuenta lo que se borraría al guardar menos días.
func sobran(usa, pide [2]int) (salidas, copias int) {
	if pide[0] < usa[0] {
		fs, _ := filepath.Glob(config.Ruta("logs", "*.log"))
		salidas = viejas(fs, pide[0])
	}
	if pide[1] < usa[1] {
		copias = viejas(copiasAqui(), pide[1])
	}
	return salidas, copias
}

func copiasAqui() []string {
	cs, _ := filepath.Glob(filepath.Join(config.Ruta("work"), "*", "*"))
	return cs
}

func viejas(fs []string, dias int) (n int) {
	for _, f := range fs {
		if vieja(f, dias) {
			n++
		}
	}
	return n
}

func vieja(f string, dias int) bool {
	st, err := os.Stat(f)
	return err == nil && time.Since(st.ModTime()) > time.Duration(dias)*24*time.Hour
}

// limpiarLogs borra los registros caducados de ~/.trun/logs (RF-73).
func (d *Daemon) limpiarLogs() {
	d.mu.Lock()
	dias := d.dias[0]
	d.mu.Unlock()
	fs, _ := filepath.Glob(config.Ruta("logs", "*.log"))
	n := 0
	for _, f := range fs {
		if vieja(f, dias) && os.Remove(f) == nil {
			n++
		}
	}
	if n > 0 {
		d.reg.Printf("limpieza: %d salidas borradas", n)
	}
}
