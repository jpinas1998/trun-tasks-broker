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

var ofCleanup = [2]string{config.SettingOutputs, config.SettingCopies}

// comoAjustes son esos días con el nombre de su ajuste común.
func asSettings(days [2]int) map[string]string {
	return map[string]string{ofCleanup[0]: itoa(days[0]), ofCleanup[1]: itoa(days[1])}
}

func daysPath() string { return config.Path("limpieza.json") }

// leerDias son los días con los que se estaba limpiando. Un equipo que aún no ha guardado
// nada empieza con los que tenga puestos.
func (d *Daemon) readDays() {
	asks := d.asks()
	if b, err := os.ReadFile(daysPath()); err == nil && json.Unmarshal(b, &d.days) == nil && d.days[0] > 0 && d.days[1] > 0 {
		return
	}
	outputs, _ := filepath.Glob(config.Path("logs", "*.log"))
	if d.days = asks; len(outputs)+len(copiesHere()) > 0 { // viene de una versión anterior: tampoco ahí se borra sin preguntar
		f := config.Default().Cleanup
		d.days = [2]int{max(asks[0], f.LogTTLDays), max(asks[1], f.WorkTTLDays)}
	}
	d.saveDays()
}

func (d *Daemon) asks() [2]int { return [2]int{d.cfg.Cleanup.LogTTLDays, d.cfg.Cleanup.WorkTTLDays} }

func (d *Daemon) saveDays() {
	b, _ := json.Marshal(d.days)
	if err := config.WriteAtomic(daysPath(), b, 0o600); err != nil {
		d.reg.Printf("no se pudieron guardar los días de limpieza: %v", err)
	}
}

// ajustarDias pone en uso los días que se piden: si son más, ya; si son menos, solo cuando
// una persona lo ha confirmado. Sin d.mu.
func (d *Daemon) adjustDays() {
	var si [2]string
	if d.network != nil {
		for i, k := range ofCleanup {
			si[i] = d.network.Confirmed(k)
		}
	}
	d.mu.Lock()
	before, asks := d.days, d.asks()
	for i := range asks {
		if asks[i] >= d.days[i] || si[i] == itoa(asks[i]) {
			d.days[i] = asks[i]
		}
	}
	removal := d.days[0] < before[0] || d.days[1] < before[1]
	if d.days != before {
		d.saveDays()
		d.reg.Printf("limpieza: se guardan %d días de salidas y %d de copias", d.days[0], d.days[1])
	}
	d.mu.Unlock()
	d.countCleanup()
	if removal {
		go func() {
			d.cleanLogs()
			d.cleanCopies(context.Background())
		}()
	}
}

// limpiezaDe es lo que guarda un equipo sin conexión y si espera a una persona. Él no puede
// contar que ya se ha decidido, así que se mira en el grupo. Con d.mu tomado.
func (d *Daemon) cleanupOf(doc *group.Doc, key string, l *Cleanup) *Cleanup {
	if l == nil {
		return nil
	}
	r, asks := &Cleanup{Uses: l.Uses}, d.asks()
	for i, k := range ofCleanup {
		if asks[i] >= r.Uses[i] || doc.Confirmed(key, k) != "" {
			r.Uses[i] = asks[i] // lo hará al volver, sin preguntar
		} else {
			r.Asks = &asks
		}
	}
	return r
}

// contarLimpieza mira cuánto se borraría con lo que se pide.
func (d *Daemon) countCleanup() {
	d.mu.Lock()
	l := &Cleanup{Uses: d.days}
	asks := d.asks()
	d.mu.Unlock()
	if asks[0] < l.Uses[0] || asks[1] < l.Uses[1] {
		l.Asks = &asks
		l.Outputs, l.Copies = surplusOnes(l.Uses, asks)
	}
	d.mu.Lock()
	d.cleanup = l
	d.mu.Unlock()
	d.tellOthers()
}

// sobran cuenta lo que se borraría al guardar menos días.
func surplusOnes(uses, asks [2]int) (outputs, copies int) {
	if asks[0] < uses[0] {
		fs, _ := filepath.Glob(config.Path("logs", "*.log"))
		outputs = oldOnes(fs, asks[0])
	}
	if asks[1] < uses[1] {
		copies = oldOnes(copiesHere(), asks[1])
	}
	return outputs, copies
}

func copiesHere() []string {
	cs, _ := filepath.Glob(filepath.Join(config.Path("work"), "*", "*"))
	return cs
}

func oldOnes(fs []string, days int) (n int) {
	for _, f := range fs {
		if oldOne(f, days) {
			n++
		}
	}
	return n
}

func oldOne(f string, days int) bool {
	st, err := os.Stat(f)
	return err == nil && time.Since(st.ModTime()) > time.Duration(days)*24*time.Hour
}

// limpiarLogs borra los registros caducados de ~/.trun/logs (RF-73).
func (d *Daemon) cleanLogs() {
	d.mu.Lock()
	days := d.days[0]
	d.mu.Unlock()
	fs, _ := filepath.Glob(config.Path("logs", "*.log"))
	n := 0
	for _, f := range fs {
		if oldOne(f, days) && os.Remove(f) == nil {
			n++
		}
	}
	if n > 0 {
		d.reg.Printf("limpieza: %d salidas borradas", n)
	}
}
