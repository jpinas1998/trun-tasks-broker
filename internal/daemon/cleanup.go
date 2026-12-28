package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"trun/internal/config"
	"trun/internal/mirror"
)

// cleanCopies deletes what is no longer needed (R-15): the copies from other machines unused for
// work_ttl_days, and those of folders from here that no longer exist, wherever they are. It
// returns how many it has removed on this machine.
func (d *Daemon) cleanCopies(ctx context.Context) (n int) {
	d.cleaning.Lock()
	defer d.cleaning.Unlock()
	d.mu.Lock()
	max := time.Duration(d.days[1]) * 24 * time.Hour
	d.mu.Unlock()

	// The ones others have left here.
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

	// The ones from here, on this machine and on the others.
	for _, f := range mirror.Cards(config.Path("objects")) {
		switch {
		case f.Surplus():
			if d.warnSurplus(f) {
				if err := f.Forget(); err != nil {
					d.reg.Printf("clean-up: %v", err)
				}
			}
		case time.Since(f.Used) > max:
			_ = f.Forget() // there it expires all the same; if it is needed again, it goes whole
		case usedToday(f.Store):
			d.compact(ctx, f.Store, "")
		}
	}
	if n > 0 {
		d.reg.Printf("clean-up: %d copies deleted", n)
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
		d.reg.Printf("clean-up of %s: %v", filepath.Base(store), err)
	}
}

// removeCopy deletes a copy from another machine, if nobody uses it. A job that arrives in
// between receives it whole again.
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
		d.reg.Printf("clean-up: %v", err)
	}
	return err == nil
}

// warnSurplus tells the machines that have a copy of a deleted folder to remove it. It is false
// if one has not found out: it is tried again tomorrow.
func (d *Daemon) warnSurplus(f mirror.Card) bool {
	if d.network == nil {
		return false
	}
	every := true
	for key, name := range f.Copies {
		if d.network.Doc().Member(d.network.Self(), key) == nil {
			continue // it no longer belongs to the group: there it expires
		}
		if d.network.Send(key, "surplus", name) != nil {
			every = false
		}
	}
	return every
}

// surplus: another machine says that one of its copies is no longer needed.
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
		d.reg.Printf("clean-up: %s no longer exists on %s", name, hisOne)
	}
}

func isFolder(r string) bool {
	st, err := os.Lstat(r)
	return err == nil && st.IsDir()
}
