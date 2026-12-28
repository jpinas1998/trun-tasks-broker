package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"trun/internal/config"
	"trun/internal/copia"
)

// limpiarCopias borra lo que ya no hace falta (R-15): las copias de otros equipos sin uso
// en work_ttl_days, y las de carpetas de aquí que ya no existen, donde estén. Devuelve
// cuántas ha quitado en este equipo.
func (d *Daemon) cleanCopies(ctx context.Context) (n int) {
	d.cleaning.Lock()
	defer d.cleaning.Unlock()
	d.mu.Lock()
	max := time.Duration(d.days[1]) * 24 * time.Hour
	d.mu.Unlock()

	// Las que otros han dejado aquí.
	for _, c := range copiesHere() {
		st, err := os.Stat(c)
		store := config.Path("mirrors", filepath.Base(filepath.Dir(c)), filepath.Base(c)+".git")
		switch {
		case err != nil:
		case time.Since(st.ModTime()) > max:
			if d.removeCopy(c) {
				n++
			}
		case usedToday(store):
			d.compact(ctx, store, c)
		}
	}

	// Las de aquí, en este equipo y en los demás.
	for _, f := range mirror.Cards(config.Path("objetos")) {
		switch {
		case f.Surplus():
			if d.warnSurplus(f) {
				if err := f.Forget(); err != nil {
					d.reg.Printf("limpieza: %v", err)
				}
			}
		case time.Since(f.Used) > max:
			_ = f.Forget() // allí caduca igual; si vuelve a hacer falta, va entera
		case usedToday(f.Store):
			d.compact(ctx, f.Store, "")
		}
	}
	if n > 0 {
		d.reg.Printf("limpieza: %d copias borradas", n)
	}
	return n
}

func usedToday(store string) bool {
	st, err := os.Stat(filepath.Join(store, "refs", "trun"))
	return err == nil && time.Since(st.ModTime()) < 25*time.Hour
}

func (d *Daemon) compact(ctx context.Context, store, folder string) {
	d.mu.Lock()
	busyOne := folder != "" && d.inUse(folder)
	d.mu.Unlock()
	if busyOne {
		return
	}
	if err := mirror.Compact(ctx, store); err != nil && ctx.Err() == nil {
		d.reg.Printf("limpieza de %s: %v", filepath.Base(store), err)
	}
}

// quitarCopia borra una copia de otro equipo, si no la usa nadie. Un trabajo que llegue
// entre medias la vuelve a recibir entera.
func (d *Daemon) removeCopy(folder string) bool {
	d.mu.Lock()
	busyOne := d.inUse(folder)
	d.mu.Unlock()
	if busyOne {
		return false
	}
	store := config.Path("mirrors", filepath.Base(filepath.Dir(folder)), filepath.Base(folder)+".git")
	err := errors.Join(mirror.Remove(store), mirror.Remove(folder))
	_ = os.Remove(store + ".lock")
	if err != nil {
		d.reg.Printf("limpieza: %v", err)
	}
	return err == nil
}

// avisarSobra dice a los equipos que tienen copia de una carpeta borrada que la quiten.
// Es falso si alguno no se ha enterado: se vuelve a intentar mañana.
func (d *Daemon) warnSurplus(f mirror.Card) bool {
	if d.network == nil {
		return false
	}
	every := true
	for key, name := range f.Copies {
		if d.network.Doc().Member(d.network.Yo(), key) == nil {
			continue // ya no es del grupo: allí caduca
		}
		if d.network.Send(key, "sobra", name) != nil {
			every = false
		}
	}
	return every
}

// sobra: otro equipo dice que una de sus copias ya no hace falta.
func (d *Daemon) surplus(key, name string) {
	if name == "" || !filepath.IsLocal(name) || name != filepath.Base(name) {
		return
	}
	d.mu.Lock()
	hisOne := folderOf(d.name(key), key)
	d.mu.Unlock()
	d.cleaning.Lock()
	defer d.cleaning.Unlock()
	if c := config.Path("work", hisOne, name); isFolder(c) && d.removeCopy(c) {
		d.reg.Printf("limpieza: %s ya no existe en %s", name, hisOne)
	}
}

func isFolder(r string) bool {
	st, err := os.Lstat(r)
	return err == nil && st.IsDir()
}
