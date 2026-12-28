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
type Cleanup struct {
	Uses    [2]int  `json:"usa"` // salidas y copias
	Asks    *[2]int `json:"pide,omitempty"`
	Outputs int     `json:"salidas,omitempty"` // las que se borrarían
	Copies  int     `json:"copias,omitempty"`
}

var deLimpieza = [2]string{config.SettingOutputs, config.SettingCopies}

// comoAjustes son esos días con el nombre de su ajuste común.
func comoAjustes(dias [2]int) map[string]string {
	return map[string]string{deLimpieza[0]: itoa(dias[0]), deLimpieza[1]: itoa(dias[1])}
}

func rutaDias() string { return config.Path("limpieza.json") }

// leerDias son los días con los que se estaba limpiando. Un equipo que aún no ha guardado
// nada empieza con los que tenga puestos.
func (d *Daemon) leerDias() {
	pide := d.pide()
	if b, err := os.ReadFile(rutaDias()); err == nil && json.Unmarshal(b, &d.dias) == nil && d.dias[0] > 0 && d.dias[1] > 0 {
		return
	}
	salidas, _ := filepath.Glob(config.Path("logs", "*.log"))
	if d.dias = pide; len(salidas)+len(copiasAqui()) > 0 { // viene de una versión anterior: tampoco ahí se borra sin preguntar
		f := config.Default().Cleanup
		d.dias = [2]int{max(pide[0], f.LogTTLDays), max(pide[1], f.WorkTTLDays)}
	}
	d.guardarDias()
}

func (d *Daemon) pide() [2]int { return [2]int{d.cfg.Cleanup.LogTTLDays, d.cfg.Cleanup.WorkTTLDays} }

func (d *Daemon) guardarDias() {
	b, _ := json.Marshal(d.dias)
	if err := config.WriteAtomic(rutaDias(), b, 0o600); err != nil {
		d.reg.Printf("no se pudieron guardar los días de limpieza: %v", err)
	}
}

// ajustarDias pone en uso los días que se piden: si son más, ya; si son menos, solo cuando
// una persona lo ha confirmado. Sin d.mu.
func (d *Daemon) ajustarDias() {
	var si [2]string
	if d.red != nil {
		for i, k := range deLimpieza {
			si[i] = d.red.Confirmed(k)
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
func (d *Daemon) limpiezaDe(doc *group.Doc, key string, l *Cleanup) *Cleanup {
	if l == nil {
		return nil
	}
	r, pide := &Cleanup{Uses: l.Uses}, d.pide()
	for i, k := range deLimpieza {
		if pide[i] >= r.Uses[i] || doc.Confirmed(key, k) != "" {
			r.Uses[i] = pide[i] // lo hará al volver, sin preguntar
		} else {
			r.Asks = &pide
		}
	}
	return r
}

// contarLimpieza mira cuánto se borraría con lo que se pide.
func (d *Daemon) contarLimpieza() {
	d.mu.Lock()
	l := &Cleanup{Uses: d.dias}
	pide := d.pide()
	d.mu.Unlock()
	if pide[0] < l.Uses[0] || pide[1] < l.Uses[1] {
		l.Asks = &pide
		l.Outputs, l.Copies = sobran(l.Uses, pide)
	}
	d.mu.Lock()
	d.limpieza = l
	d.mu.Unlock()
	d.contar()
}

// sobran cuenta lo que se borraría al guardar menos días.
func sobran(usa, pide [2]int) (salidas, copias int) {
	if pide[0] < usa[0] {
		fs, _ := filepath.Glob(config.Path("logs", "*.log"))
		salidas = viejas(fs, pide[0])
	}
	if pide[1] < usa[1] {
		copias = viejas(copiasAqui(), pide[1])
	}
	return salidas, copias
}

func copiasAqui() []string {
	cs, _ := filepath.Glob(filepath.Join(config.Path("work"), "*", "*"))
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
	fs, _ := filepath.Glob(config.Path("logs", "*.log"))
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
