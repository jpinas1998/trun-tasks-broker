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

// Cleanup is how many days a machine keeps and, if it has been asked to keep fewer and nobody
// has confirmed it, how much would be deleted (0004, R-25).
type Cleanup struct {
	Uses    [2]int  `json:"usa"` // outputs and copies
	Asks    *[2]int `json:"pide,omitempty"`
	Outputs int     `json:"salidas,omitempty"` // the ones that would be deleted
	Copies  int     `json:"copias,omitempty"`
}

var ofCleanup = [2]string{config.SettingOutputs, config.SettingCopies}

// asSettings are those days with the name of their common setting.
func asSettings(days [2]int) map[string]string {
	return map[string]string{ofCleanup[0]: itoa(days[0]), ofCleanup[1]: itoa(days[1])}
}

func daysPath() string { return config.Path("limpieza.json") }

// readDays are the days it was cleaning with. A machine that has not stored anything yet starts
// with the ones it has set.
func (d *Daemon) readDays() {
	asks := d.asks()
	if b, err := os.ReadFile(daysPath()); err == nil && json.Unmarshal(b, &d.days) == nil && d.days[0] > 0 && d.days[1] > 0 {
		return
	}
	outputs, _ := filepath.Glob(config.Path("logs", "*.log"))
	if d.days = asks; len(outputs)+len(copiesHere()) > 0 { // it comes from an earlier version: nor is anything deleted there without asking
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

// adjustDays puts to use the days that are asked for: if they are more, now; if they are fewer,
// only once a person has confirmed it. Without d.mu.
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

// cleanupOf is what a machine without a connection keeps and whether it waits for a person. It
// cannot tell that it has already been decided, so the group is looked at. With d.mu held.
func (d *Daemon) cleanupOf(doc *group.Doc, key string, l *Cleanup) *Cleanup {
	if l == nil {
		return nil
	}
	r, asks := &Cleanup{Uses: l.Uses}, d.asks()
	for i, k := range ofCleanup {
		if asks[i] >= r.Uses[i] || doc.Confirmed(key, k) != "" {
			r.Uses[i] = asks[i] // it will do it on coming back, without asking
		} else {
			r.Asks = &asks
		}
	}
	return r
}

// countCleanup looks at how much would be deleted with what is asked for.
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

// surplusOnes counts what would be deleted by keeping fewer days.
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

// cleanLogs deletes the expired logs of ~/.trun/logs (RF-73).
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
