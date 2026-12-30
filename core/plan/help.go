package plan

import (
	"slices"
	"time"
)

// This file lets a second machine run files of a test suite that is already running, only with room that
// nobody else wants (docs/specs/0015-share-a-suite.md, R-4).

// Helpers are the machines that could help a job that is running, in the order they are asked: the ones
// that can do it, with what it needs ready, and that nobody from here is waiting for.
func (p *Plan) Helpers(t *Job, now time.Time) (r []*Machine) {
	x := *t
	x.Host, x.Forbid = "", false
	ms, _, _ := p.candidates(&x, now)
	for _, m := range ms {
		if m.Key == t.Machine || !m.Self && !m.ByFile || m.Self && t.NotHere != "" || !m.takes() || x.mark(m, now) != nil {
			continue
		}
		if state, _ := x.Stage(m, now); !m.Self && len(x.Needs) > 0 && state != Prepared {
			continue
		}
		if !slices.ContainsFunc(p.Queue, func(o *Job) bool { return o.wants(m) }) {
			r = append(r, m)
		}
	}
	return r
}

// wants says whether a job of the queue is waiting for room on a machine, and not for another job of
// its project to end.
func (t *Job) wants(m *Machine) bool { return t.waitsFor[m.Key] || t.Reserving && t.Machine == m.Key }

// Help decides whether this machine makes room for part of a suite. If anybody is waiting for room here,
// it does not; and it keeps no turn: it is asked again later.
func (p *Plan) Help(t *Job, now time.Time) Grant {
	here := p.self()
	if no := p.shut(t); no != nil {
		return *no
	}
	var first *Job
	p.line(now, func(o *Job) bool {
		if o.wants(here) {
			first = o
		}
		return first == nil
	}, func(u *Turn) bool {
		if h := p.roomFor(here, u.Job); !h.own { // with room, it takes it as soon as it asks again
			first = u.Job
		}
		return first == nil
	})
	if first != nil {
		return Grant{Reason: first.Name() + " is waiting for room", Cause: waitFor(CauseTurn, first)}
	}
	h := p.roomFor(here, t)
	switch {
	case h.why != "":
		return Grant{Reason: h.why, Cause: h.cause}
	case h.alone: // its CPU is busy with something else
		return Grant{Reason: "CPU held back on " + here.Name, Cause: Wait{Cause: CauseCPU}}
	case now.Sub(here.lastAt) < p.U.Spacing:
		return Grant{Reason: "spacing between admissions", Cause: Wait{Cause: CausePause}, Retry: true}
	}
	h.share = p.climbs(here, t, h.share, now)
	p.lets(t, h, now)
	return Grant{Cores: t.Granted, Takes: t.Takes}
}

// Joins notes that another machine helps with these cores.
func (p *Plan) Joins(t *Job, key string, cores int, takes Tenths, now time.Time) {
	t.Machine, t.Granted, t.Takes, t.Started = key, cores, takes, now
	if m := p.Machine(key); m != nil {
		m.jobs[t.key()] = t
	}
}
