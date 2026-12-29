package client

import (
	"fmt"
	"slices"
	"time"

	"trun/internal/daemon"
	"trun/internal/text"
)

// A test suite may only fail when it is given more cores. This file says so, and learns with how many it
// passes (0011, R-7 and R-8).

// with is how many cores a run had.
func (p *round) with() string { return "with " + text.Plural(p.admission.Cores, "core", "cores") }

// passesWith notes that what failed in a run passed in another with fewer cores and the same code: from
// now on it does not get more than those on the machine of the first one. It is false if it is not so.
func (e *execution) passesWith(failed, passed *round) bool {
	return failed.state == "failed" && passed.state == "ok" && e.fits(failed.admission.Key, failed.admission.Cores, passed.admission.Cores)
}

func (e *execution) fits(key string, failed, passed int) bool {
	if passed >= failed || failed <= e.ped.Cores {
		return false
	}
	e.note(daemon.Learned{Peer: key, Fits: passed})
	return true
}

// byCores looks at whether the result may come from the cores it had: with more than it asks for and
// having never passed with that many, it is said; and if it passes with fewer than the last time, when it
// failed, and nothing has changed since, it is learnt.
func (e *execution) byCores(p *round) {
	if e.class.Most(e.argv) == 0 {
		return
	}
	n := p.admission.Cores
	switch {
	case p.state == "failed" && n > e.ped.Cores:
		if r, err := e.asksCores(n); err == nil && !r.Past {
			e.remark("It has never passed %s. To check whether that is why it fails: trun --cores %d %s", p.with(), e.ped.Cores, e.censor.Redact(e.original))
		}
	case p.state == "ok":
		r, err := e.asksCores(n)
		if err != nil || r.Job == nil || r.Job.Cwd != e.cwd || !e.unchanged(r.Job.StartedAt, p) {
			return
		}
		if e.fits(r.Job.Key, r.Job.CoresGranted, n) {
			e.remark("The same code failed with %s: from now on it gets %d.", text.Plural(r.Job.CoresGranted, "core", "cores"), n)
		}
	}
}

func (e *execution) asksCores(n int) (daemon.Msg, error) {
	r, err := Ask(daemon.Msg{T: "cores", Request: &e.ped, Cores: n})
	if err == nil && r.T == "error" {
		err = fmt.Errorf("%s", r.Error)
	}
	return r, err
}

// unchanged says whether nobody has touched the project since a moment: what this run has written again
// does not count. Without git it is not known, and it is false.
func (e *execution) unchanged(since time.Time, p *round) bool {
	if e.origin.Common == "" {
		return false
	}
	first := *p
	first.began = since
	before, err := e.changedSince(&first)
	if err != nil {
		return false
	}
	written, err := e.changedSince(p)
	return err == nil && !slices.ContainsFunc(before, func(f string) bool { return !slices.Contains(written, f) })
}
