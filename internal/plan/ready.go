package plan

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"trun/internal/text"
)

// This file decides whether what a job needs is ready on each machine (0007, R-8 to R-16).

// Need is one of the things a job needs: a recipe, and the runner that uses it.
type Need struct {
	Recipe string `json:"recipe"`
	Runner string `json:"runner"`
}

// States of a recipe on a machine.
const (
	Trying    = "trying"
	Prepared  = "ready"
	Broken    = "broken"
	Unchecked = "unchecked"
	Cancelled = "cancelled" // somebody stopped its trial
)

// Ready is how a recipe is on a machine, for a runner or, on installing, for all of them (R-14).
type Ready struct {
	Project string    `json:"project"`
	Recipe  string    `json:"recipe"`
	Runner  string    `json:"runner,omitempty"`  // empty: for all the ones that use it
	Runners []string  `json:"runners,omitempty"` // which, if it is for all of them
	State   string    `json:"state"`
	Cause   string    `json:"cause,omitempty"`   // in one line
	Missing string    `json:"missing,omitempty"` // the program, or the version of Python
	Install bool      `json:"install,omitempty"` // it failed on installing, and not on checking
	Setting string    `json:"setting,omitempty"` // fingerprint of the test values and the check it was tried with
	Around  string    `json:"around,omitempty"`  // and of the rest of what the project says
	Commit  string    `json:"commit,omitempty"`  // the code it was checked with
	When    time.Time `json:"when"`
	Expires time.Time `json:"expires,omitzero"`
	Again   bool      `json:"again,omitempty"` // it no longer holds: it is tried with the next job. Only to be shown (R-15)
}

// RunnersOf are the ones that use a recipe.
func RunnersOf(ns []Need, recipe string) (r []string) {
	for _, n := range ns {
		if n.Recipe == recipe && n.Runner != "" && !slices.Contains(r, n.Runner) {
			r = append(r, n.Runner)
		}
	}
	return r
}

// holds says whether it still holds for a job.
func (r Ready) holds(t *Job, caps map[string]string, now time.Time) bool {
	switch {
	case r.Again || !r.Expires.IsZero() && now.After(r.Expires):
		return false
	case r.State == Trying || r.State == Cancelled || r.Install && r.Missing == "":
		return true
	case r.Missing != "":
		return !Meets(caps, r.Missing)
	}
	return r.Setting == t.Setting && (r.State != Broken || r.Around == t.Around)
}

type stage int

const (
	prepared  stage = iota
	pending         // it is being tried, or it can be
	broken          // no use sending it there
	cancelled       // and nobody is going to try it for a while
)

// stage says how what a job needs is on a machine, and the line that says so. Where it is launched
// it does not matter, and an earlier version of trun installs on its own.
func (t *Job) stage(m *Machine, now time.Time) (stage, *Ready) {
	if m.Self || !m.ByRecipe {
		return prepared, nil
	}
	return t.among(m.Recipes, m.Capabilities, now)
}

// Untried says whether something of what a job needs has to be tried on this machine, with what is
// known here.
func (t *Job) Untried(rs []Ready, caps map[string]string, now time.Time) bool {
	s, r := t.among(rs, caps, now)
	return s == pending && (r == nil || r.State != Trying) || r != nil && r.State == Unchecked
}

func (t *Job) among(rs []Ready, caps map[string]string, now time.Time) (stage, *Ready) {
	s, why := prepared, (*Ready)(nil)
	for _, n := range t.Needs {
		mine, line := pending, (*Ready)(nil)
		for i := range rs {
			r := &rs[i]
			if r.Project != t.Project || r.Recipe != n.Recipe || r.Runner != "" && r.Runner != n.Runner || !r.holds(t, caps, now) {
				continue
			}
			x := map[string]stage{Prepared: prepared, Unchecked: prepared, Broken: broken, Cancelled: cancelled}[r.State]
			switch {
			case r.State == Trying: // it says more than anything from before
				x = pending
				mine, line = x, r
			case line != nil && line.State == Trying:
			case line == nil || x > mine:
				mine, line = x, r
			}
		}
		if mine > s || why == nil || line != nil && line.State == Unchecked && why.State == Prepared {
			s, why = max(s, mine), line
		}
	}
	return s, why
}

// Stage is how a machine is for a job, for whoever shows it: the state and its line, if there is
// one.
func (t *Job) Stage(m *Machine, now time.Time) (state string, r *Ready) {
	s, r := t.stage(m, now)
	switch {
	case r != nil:
		return r.State, r
	case s == prepared:
		return Prepared, nil
	}
	return "", nil
}

func (m *Machine) takes() bool { return m.NotTaking == "" && !m.SwitchedOff }

// fit chooses among the machines that can do a job by how what it needs is on them (R-8, R-9 and
// R-16).
func (p *Plan) fit(t *Job, ms []*Machine, now time.Time) (r []*Machine, reason, end string) {
	at := func(s stage) []*Machine {
		return filter(ms, func(m *Machine) bool { x, _ := t.stage(m, now); return x == s })
	}
	ready := at(prepared)
	if slices.ContainsFunc(ready, func(m *Machine) bool { return m.Self || m.takes() }) {
		return ready, "", ""
	}
	if wait := filter(at(pending), (*Machine).takes); len(wait) > 0 {
		return wait, "", ""
	}
	if len(ready) > 0 {
		return ready, "", "" // it waits for one that does not answer now
	}
	if wait := at(pending); len(wait) > 0 {
		return wait, "", ""
	}
	bad := at(broken)
	for _, m := range bad {
		if _, r := t.stage(m, now); !r.Install && r.Missing == "" {
			return []*Machine{m}, "", "" // only the check failed: whatever comes out counts
		}
	}
	for _, m := range bad {
		if _, r := t.stage(m, now); r.Missing == "" {
			t.At = m.Key
			return nil, m.Name + ": " + r.Cause, NotInstalled
		}
	}
	for _, m := range bad {
		_, r := t.stage(m, now)
		t.At = m.Key
		return nil, m.Name + ": " + r.Cause, NoProgram
	}
	m := ms[0]
	return nil, "somebody cancelled the preparation of its environment on " + m.Name, NoReply
}

// trial is the wait for another machine to try what the job needs (R-9).
func (p *Plan) trial(t *Job, ms []*Machine, now time.Time) decision {
	d := decision{cause: Wait{Cause: CauseTrial}}
	for _, m := range ms {
		if _, r := t.stage(m, now); r != nil && r.State == Trying {
			t.noTrialSince = time.Time{}
			d.reason = fmt.Sprintf("%s is preparing %s's environment%s", m.Name, Short(t.Project), lasting(now.Sub(r.When)))
			return d
		}
	}
	if t.noTrialSince.IsZero() {
		t.noTrialSince = now
	}
	m := ms[0]
	d.reason = fmt.Sprintf("%s has to prepare %s's environment first", m.Name, Short(t.Project))
	if why := t.trialRefused[m.Key]; why != "" {
		d.reason += ": " + why
	}
	if p.Waits > 0 && !t.OwnWait && now.Sub(t.noTrialSince) >= p.Waits {
		d.end = NoReply
	}
	return d
}

// lasting is how long something has been going on, in steps: every change of a reason is told.
func lasting(d time.Duration) string {
	switch {
	case d < 10*time.Second:
		return ""
	case d < time.Minute:
		d = d.Truncate(10 * time.Second)
	default:
		d = d.Truncate(time.Minute)
	}
	return ", " + text.Duration(d)
}

// Wants are the machines where what a job needs has to be tried: the ones that would take it, but
// for their CPU or for being full (R-8). The ones where it is not known whether it works are tried
// again with each job, once it has started somewhere else: it may go there itself, which checks it
// too (R-14).
func (p *Plan) Wants(t *Job, now time.Time) (ms []*Machine) {
	if t.Host != "" || t.Here != "" || t.Recheck || t.NoTrial || len(t.Needs) == 0 {
		return nil
	}
	for _, m := range p.Machines {
		if m.Self || !m.ByRecipe || !m.takes() || t.Avoid[m.Key] != "" || t.Missing(m) != "" || t.mark(m, now) != nil {
			continue
		}
		s, r := t.stage(m, now)
		if s == pending && (r == nil || r.State != Trying) || s == prepared && r != nil && r.State == Unchecked && t.Granted > 0 && !t.Reserving && t.Machine != m.Key {
			ms = append(ms, m)
		}
	}
	return ms
}

// TrialRefused notes why a machine could not start the trial a job asked for; empty if it did.
func (t *Job) TrialRefused(key, why string) {
	if t.trialRefused == nil {
		t.trialRefused = map[string]string{}
	}
	t.trialRefused[key] = why
}

// trialCores is the most a trial uses (R-10).
const trialCores = 2

// CedeTrial decides whether this machine can try a recipe now. A trial shares nothing with the
// jobs of its project: only its copy and the cores of the machine.
func (p *Plan) CedeTrial(t *Job, now time.Time) Grant {
	here := p.self()
	no := func(c Cause, why string) Grant { return Grant{Reason: why, Cause: Wait{Cause: c}} }
	switch {
	case p.Closed:
		return no(CauseStopped, "it is being updated")
	case p.Paused:
		return no(CauseStopped, "the queue is paused")
	case p.StillMissing:
		return no(CauseStopped, justStarted)
	case here.NotTaking != "":
		return no(CauseMachine, here.NotTaking)
	case here.SwitchedOff:
		return no(CauseMachine, "\"Use\" is switched off")
	}
	present := here.every()
	for _, o := range present {
		if o.Trial {
			return no(CauseTrial, "it is preparing "+Short(o.Project)+"'s environment")
		}
		if o.Folder == t.Folder {
			return Grant{Reason: "another job uses its copy", Cause: waitFor(CauseFolder, o)}
		}
	}
	x := *t
	x.Requested, x.Expected = trialCores, 0 // what an installation uses is not known
	n := here.gives(&x, share{}).cores
	short := here.FreeRAM >= 0 && here.FreeRAM < p.U.FreeRAM
	switch {
	case n < 1:
		return Grant{Reason: "it does not have enough free cores", Cause: waitFor(CauseCores, here.busiest((*Job).Taken))}
	case len(present) > 0 && here.HeldBack:
		return no(CauseCPU, fmt.Sprintf("its CPU is at %.0f %%", here.CPU))
	case len(present) > 0 && short:
		return no(CauseMemory, "it has little memory left")
	case here.HeldBack || short:
		n = 1
	}
	t.Trial, t.Granted, t.Takes, t.Machine, t.Started = true, n, Cores(n), here.Key, now
	here.jobs[t.key()] = t
	return Grant{Cores: n}
}

// IsPython says whether what is missing is a version of Python.
func IsPython(missing string) bool { return strings.HasPrefix(missing, "python3.") }

// IsVersion says whether what is missing is a specific version of Python or of Flutter: machines tell
// each other which ones they have.
func IsVersion(missing string) bool { return IsPython(missing) || flutter(missing) != "" }

// flutter is the version in flutter3.47.9; empty if it is something else.
func flutter(missing string) string {
	if v, ok := strings.CutPrefix(missing, "flutter"); ok && v != "" && v[0] >= '0' && v[0] <= '9' {
		return v
	}
	return ""
}

// Lacks says in a few words what a machine does not have.
func Lacks(missing string) string {
	if IsPython(missing) {
		return "it lacks Python " + strings.TrimPrefix(missing, "python")
	}
	if v := flutter(missing); v != "" {
		return "it lacks Flutter " + v + " in fvm"
	}
	return "it does not have " + cmp.Or(missing, "some program")
}
