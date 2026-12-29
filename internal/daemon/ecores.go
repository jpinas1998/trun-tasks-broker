package daemon

import (
	"slices"
	"strings"
	"time"

	"trun/internal/proc"
	"trun/internal/system"
	"trun/internal/text"
)

// This file keeps the jobs that start with the CPU high on the efficiency cores, and gives them all
// the cores back once it goes down (RF-24). There a job takes about six times as long.

// aside is a job on the efficiency cores.
type aside struct {
	since time.Time
	pid   int    // of the command or, if it is from another machine, of the executor that launches it
	what  string // for the log
	guest bool
	free  bool // it was launched before this trund: only to be let go
}

// asideFor is what a job that starts with that limit needs; nil if it can use all the cores.
func asideFor(l system.Limit, what string, guest bool) *aside {
	if !l.ECores {
		return nil
	}
	return &aside{since: time.Now(), what: what, guest: guest}
}

// tree are its processes. Of a guest, only what the executor launches with a limit, each in a group
// of its own: bringing the code goes at full speed.
func (a *aside) tree() []proc.Proc {
	ps := proc.Tree(a.pid)
	if a.guest {
		ps = slices.DeleteFunc(ps, func(p proc.Proc) bool { return p.PGID == a.pid })
	}
	return ps
}

// letGo gives it all the cores back. One that is born meanwhile is as its parent was: it is looked
// at again until there are no new ones.
func (a *aside) letGo() {
	done := map[int]bool{}
	for range 5 {
		ps := slices.DeleteFunc(a.tree(), func(p proc.Proc) bool { return done[p.PID] })
		if len(ps) == 0 {
			return
		}
		proc.ECores(ps, false)
		for _, p := range ps {
			done[p.PID] = true
		}
	}
}

// eCores keeps there the ones that started with the CPU high and, when it has gone down, lets go
// the one that has been there for longest. The next one waits as much as if it were admitted then,
// to see what the first one uses. With d.mu held.
func (d *Daemon) eCores(now time.Time) {
	var first *aside
	var leaves func()
	look := func(a *aside, f func()) {
		if a == nil || a.pid == 0 {
			return
		}
		if !a.free {
			proc.ECores(a.tree(), true) // what it has launched since the last time, too
		}
		if first == nil || a.since.Before(first.since) {
			first, leaves = a, f
		}
	}
	for _, t := range d.jobs {
		look(t.aside, func() {
			t.leftECores(now)
			d.save(t)
		})
	}
	for _, g := range d.guests {
		look(g.aside, func() { g.aside = nil })
	}
	if first == nil || system.Busy(d.cfg.OS, d.local.CPU) || now.Sub(d.letGoAt) < max(d.plan.U.Spacing, d.cpu.Window) {
		return
	}
	d.letGoAt = now
	first.letGo()
	leaves()
	d.reg.Printf("%s goes back to all the cores after %s, with the CPU at %.0f %%", first.what, now.Sub(first.since).Round(time.Millisecond), d.local.CPU)
}

// leftECores says in its row how long it has been on them. After a restart of trund it is not known.
func (t *job) leftECores(now time.Time) {
	if a := t.aside; a != nil && !a.free {
		t.reg.OSLimit = strings.Replace(t.reg.OSLimit, system.WhileBusy, text.Duration(now.Sub(a.since))+" on the E-cores", 1)
	}
	t.aside = nil
}
