package daemon

import (
	"slices"
	"strings"
	"time"

	"trun/internal/config"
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

	seen map[int]int64 // start mark of each process, by PID: one that detaches is no longer in the tree

	meter proc.Meter
	at    time.Time // when it was last measured, and what it had used
	left  time.Time // when it was let go
	cpu   time.Duration
	uses  float64 // % of the CPU of the machine
}

// asideFor is what a job that starts with that limit needs; nil if it can use all the cores.
func asideFor(l system.Limit, what string, guest bool) *aside {
	if !l.ECores {
		return nil
	}
	return &aside{since: time.Now(), what: what, guest: guest}
}

// look says which are its processes, and how much CPU they use. Of a guest, only what the executor
// launches with a limit counts, each in a group of its own: bringing the code goes at full speed.
func (a *aside) look(now time.Time, window time.Duration) (r []proc.Proc) {
	if a.seen == nil {
		a.seen = map[int]int64{}
	}
	ps := proc.Tree(a.pid)
	for _, p := range ps {
		if p.PID == a.pid && a.seen[p.PID] != 0 && a.seen[p.PID] != p.StartedAt {
			return nil // it has ended, and its number is now of somebody else
		}
	}
	for _, p := range ps {
		if a.seen[p.PID] = p.StartedAt; !a.guest || p.PGID != a.pid {
			r = append(r, p)
		}
	}
	a.meter.See(r)
	if cpu, _ := a.meter.Total(); a.at.IsZero() {
		a.at, a.cpu = now, cpu
	} else if d := now.Sub(a.at); d > 0 && d >= window {
		a.uses = 100 * float64(cpu-a.cpu) / float64(d) / float64(config.Logical())
		a.at, a.cpu = now, cpu
	}
	return r
}

// letGo gives it all the cores back, also to what has detached from it, which may outlive it. One
// that is born meanwhile is as its parent was: it is looked at again until there are no new ones.
func (a *aside) letGo() {
	if a.pid == 0 {
		return
	}
	done := map[int]bool{}
	for range 5 {
		a.look(a.at, time.Hour)
		ps := slices.DeleteFunc(proc.List(), func(p proc.Proc) bool { return done[p.PID] || a.seen[p.PID] != p.StartedAt })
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
// the one that has been there for longest. What they use themselves does not count: it did not
// either when they were put there, and those cores alone are half of the machine. The next one waits
// as much as if it were admitted then, to see what the first one uses. With d.mu held.
func (d *Daemon) eCores(now time.Time) {
	d.left = slices.DeleteFunc(d.left, func(a *aside) bool {
		a.letGo() // a process that was starting another program at that moment did not take it in
		return now.Sub(a.left) > 2*time.Second
	})
	var first *aside
	var leaves func()
	cpu := d.local.CPU
	look := func(a *aside, f func()) {
		if a == nil || a.pid == 0 {
			return
		}
		ps := a.look(now, d.cpu.Window)
		if !a.free {
			proc.ECores(ps, true) // what it has launched since the last time, too
		}
		cpu -= a.uses
		if first == nil || a.since.Before(first.since) {
			first, leaves = a, f
		}
	}
	for _, t := range d.jobs {
		look(t.aside, func() {
			t.leavesECores(d, now)
			d.save(t)
		})
	}
	for _, g := range d.guests {
		look(g.aside, func() { g.leavesECores(d, now) })
	}
	if first == nil || system.Busy(d.cfg.OS, cpu) || now.Sub(d.letGoAt) < max(d.plan.U.Spacing, d.cpu.Window) {
		return
	}
	d.letGoAt = now
	leaves()
	if !first.free {
		d.reg.Printf("%s goes back to all the cores after %s, with the CPU at %.0f %% and %.0f %% without it", first.what, now.Sub(first.since).Round(time.Millisecond), d.local.CPU, max(0, cpu))
	}
}

// leavesECores lets it go, and says in its row how long it has been there.
func (t *job) leavesECores(d *Daemon, now time.Time) {
	a := t.aside
	if a == nil {
		return
	}
	d.leaves(a, now)
	if !a.free {
		t.reg.OSLimit = strings.Replace(t.reg.OSLimit, system.WhileBusy, text.Duration(now.Sub(a.since))+" on the E-cores", 1)
	}
	t.aside = nil
}

// stillAside is for a job that goes on after a restart of trund. What its client says is what it was
// admitted with: the row knows whether it has left since. With d.mu held.
func (d *Daemon) stillAside(t *job) {
	if !strings.HasSuffix(t.reg.OSLimit, system.WhileBusy) {
		return
	}
	if d.hist != nil {
		if h, err := d.hist.One(t.reg.ID); err == nil && h != nil && h.OSLimit != "" && h.OSLimit != t.reg.OSLimit {
			t.reg.OSLimit = h.OSLimit
			return
		}
	}
	t.aside = &aside{since: t.reg.StartedAt, pid: t.pid, free: true}
}

func (g *guest) leavesECores(d *Daemon, now time.Time) {
	if g.aside != nil {
		d.leaves(g.aside, now)
		g.aside = nil
	}
}

func (d *Daemon) leaves(a *aside, now time.Time) {
	a.letGo()
	a.left = now
	d.left = append(d.left, a)
}
