package plan

import (
	"fmt"
	"slices"
	"time"
)

// This file gives more cores to the test suites that are known to use up the ones they get
// (docs/specs/0011).

var steps = []int{2, 4, 8}

const (
	runnerSteps = 4 // the most a command nobody has seen gets, by its runner (R-3)

	usesUp  = 0.8 // of the cores of its step: it goes up (R-2)
	usesFew = 0.7 // less than this, twice in three: it goes down

	// StaysDown is how many days a test does not go up again, once it has gone down.
	StaysDown = 30

	// StepDays is how far back the runs that say a step are looked at: the ones that made it go down
	// have to be there for as long as it stays down.
	StepDays = 2 * StaysDown
)

// Ran is a run of a test that counts to know what it uses (0009, R-2).
type Ran struct {
	Cores int     // it was granted
	Used  float64 // on average
	Long  bool
	Ended time.Time
	Fits  bool // it is not a run: the same code went worse with more cores than these (R-7, R-8)
}

// IsLong says whether a run says anything of the step of its command (R-2).
func IsLong(lasts, cpu time.Duration) bool { return lasts > time.Minute || cpu > 90*time.Second }

// Step is how many cores a test is worth giving on a machine (R-1).
type Step struct {
	Cores    int    `json:"cores"`
	Expected Tenths `json:"cores_expected,omitempty"` // what it is expected to use with them; 0, it is not known
	Why      string `json:"why,omitempty"`            // for the person
}

// Most is the largest step a machine can give: two thirds of its budget, or what its setting says
// (R-4 and R-9). 0, it is from an earlier version.
func (m *Machine) Most() int { return min(m.TestCores, 2*m.Budget/3) }

// StepsOn are the ones of a command that can use up to some workers, on a machine that gives it up
// to some cores.
func StepsOn(workers, most int) (r []int) {
	for _, s := range steps {
		if s = min(s, workers); s <= most && !slices.Contains(r, s) {
			r = append(r, s)
		}
	}
	return r
}

// Down says how far a test goes back when it only passes with some cores, however many workers it has.
func Down(workers, cores int) int {
	on := StepsOn(workers, steps[len(steps)-1])
	if len(on) == 0 {
		return cores
	}
	return on[fits(on, cores)]
}

// Climb is the step where some runs leave a command, from the first to the last, and the one that
// says so; nil if none does (R-2). The last one is the one that keeps it from going up now, if any. Of
// the runs that got the cores of another step it is only known that it had got there: that is how one
// that already had 8 is still there when the first ones are too old to count.
func Climb(runs []Ran, on []int, now time.Time) (cores int, by, kept *Ran) {
	if len(on) == 0 {
		return 0, nil, nil
	}
	type down struct {
		to int
		r  *Ran
	}
	var downs []down
	top := func(t time.Time) (to int, why *Ran) { // the highest it can be at a moment
		to = len(on) - 1
		for _, d := range downs {
			if d.to < to && !t.After(d.r.Ended.AddDate(0, 0, StaysDown)) {
				to, why = d.to, d.r
			}
		}
		return to, why
	}
	at, last := 0, []*Ran{} // its step, and the last three runs in it
	goes := func(to int, r *Ran) { at, last, by, downs = min(at, to), nil, r, append(downs, down{to, r}) }
	for i := range runs {
		r := &runs[i]
		if r.Fits {
			goes(fits(on, r.Cores), r)
			continue
		}
		if !r.Long {
			continue
		}
		most, _ := top(r.Ended)
		k := slices.Index(on, r.Cores)
		if r.Cores > on[len(on)-1] { // more than it can have now
			k, by = most, r
		}
		if k > at && k <= most {
			at, last = k, nil
		}
		if r.Cores != on[at] {
			continue
		}
		by = r
		if last = append(last, r); len(last) > 3 {
			last = last[1:]
		}
		few := 0 // two that are too far apart would not be looked at for as long as it stays down
		for _, o := range last {
			if o.Used < usesFew*float64(o.Cores) && r.Ended.Sub(o.Ended) <= StaysDown*24*time.Hour {
				few++
			}
		}
		switch {
		case at > 0 && few > 1:
			goes(at-1, r)
		case r.Used >= usesUp*float64(r.Cores) && at < most:
			at, last = at+1, nil
		}
	}
	_, kept = top(now)
	return on[at], by, kept
}

// fits is the highest step that is not above some cores.
func fits(on []int, cores int) (at int) {
	for i, s := range on {
		if s <= cores {
			at = i
		}
	}
	return at
}

// StepOn is the step of a job on a machine. One from another machine only knows the one here.
func (t *Job) StepOn(m *Machine) Step {
	if s, ok := t.Steps[m.Key]; ok {
		return s
	}
	return t.Steps[AnyMachine]
}

// AnyMachine is the key of a step that holds wherever the job runs.
const AnyMachine = "*"

// climbs is what a machine gives a job whose turn has come: what it asks for or, if it is a test
// known to use that up, its step (R-4). Why it gets fewer than those is noted in the job.
func (p *Plan) climbs(m *Machine, t *Job, s share, now time.Time) share {
	step := t.StepOn(m)
	n := min(step.Cores, m.Most())
	t.Fewer = ""
	switch {
	case n <= t.Requested:
		return s
	case m.HeldBack || m.CPU > p.U.Low:
		t.Fewer = fmt.Sprintf("its CPU is at %.0f %%", m.CPU)
		return s
	case m.FreeRAM >= 0 && m.FreeRAM < 2*p.U.FreeRAM:
		t.Fewer = fmt.Sprintf("less than %.0f %% of its memory is available", 2*p.U.FreeRAM)
		return s
	case s.cores < t.Requested:
		t.Fewer = noRoom
		return s
	}
	later := p.later(m, t, s, now)
	left, takes := s.left-later.takes, Cores(n)
	if m.ByUse && n == step.Cores && step.Expected > 0 {
		takes = min(takes, step.Expected)
	}
	room := n
	if m.ByUse {
		room = s.room - later.cores
	}
	if takes > left || room < n { // all of it does not fit: the whole cores that are left
		if t.Fewer = noRoom; later.cores > 0 {
			t.Fewer = "others are waiting for the rest"
		}
		n = min(n, room, int(left/core))
		takes = Cores(n)
	}
	if n <= t.Requested {
		return s
	}
	s.cores, s.takes = n, takes
	return s
}

const noRoom = "there are not enough free cores"

// later is what the ones behind a job would get on a machine, once it has its own. Those that wait
// for something in use, or that the job will use, would not get in; and those that have waited for
// nothing but the pause since they arrived have lost nothing yet (R-4).
func (p *Plan) later(m *Machine, t *Job, s share, now time.Time) (sum share) {
	behind := false
	add := func(o *Job) {
		if h := p.roomFor(m, o); h.own {
			return
		}
		if c, _ := m.clash(o, t); c != "" {
			return
		}
		if x, _ := m.capped(o, t); x != nil && o.Project == t.Project {
			return
		}
		kept := m.gives(o, s.plus(sum))
		sum = sum.plus(share{cores: kept.cores, takes: kept.takes})
	}
	p.line(now, func(o *Job) bool {
		if o == t {
			behind = true
		} else if behind && !(o.Reserving && !o.knocks) && o.hasWaited() && p.wouldTake(m, o, now) {
			add(o)
		}
		return true
	}, func(u *Turn) bool {
		if u.key() == t.key() {
			behind = true
		} else if behind && m.Self && u.held {
			add(u.Job)
		}
		return true
	})
	return sum
}

func (p *Plan) wouldTake(m *Machine, t *Job, now time.Time) bool {
	ms, _, end := p.candidates(t, now)
	return end == "" && slices.Contains(ms, m)
}

// hasWaited says whether something has held a job back since it arrived, other than the pause
// between two jobs.
func (t *Job) hasWaited() bool {
	if c := t.Cause.Cause; c != "" && c != CausePause {
		return true
	}
	return slices.ContainsFunc(t.Waited, func(w Wait) bool { return w.Cause != "" && w.Cause != CausePause })
}

// StepOf is the step of a command on a machine: from its runs there or, if it has none, from the
// ones of its runner in the project (R-2 and R-3).
func StepOf(mine, alike []Ran, runner string, workers int, m *Machine, now time.Time) Step {
	full := StepsOn(workers, m.Most())
	mine = slices.DeleteFunc(slices.Clone(mine), func(r Ran) bool { // the ones that got the cores left say nothing
		return r.Long && !slices.Contains(full, r.Cores) && len(full) > 0 && r.Cores < full[len(full)-1]
	})
	runs, most, who, last, other := mine, m.Most(), "it", " the last time", "it"
	if len(mine) == 0 {
		runs, most, who, last, other = alike, min(most, runnerSteps), "the last long "+runner+" of this project", "", "another "+runner+" of this project"
	}
	on := StepsOn(workers, most)
	n, by, kept := Climb(runs, on, now)
	s := Step{Cores: n}
	switch {
	case n == 0: // that machine cannot give more to anybody
	case kept != nil && kept.Fits:
		s.Why = fmt.Sprintf("%s went worse with more than %d; %s", other, kept.Cores, kept.until())
	case kept != nil:
		s.Why = fmt.Sprintf("%s used only %s of %d; %s", who, TenthsOf(kept.Used), kept.Cores, kept.until())
	case len(on) == 1 || by != nil && by.Cores == n && by.Used >= usesUp*float64(n) && (n == workers || n == full[len(full)-1] && n < steps[len(steps)-1]):
		s.Why = m.whyMost(n, workers)
	case by != nil && by.Fits:
		s.Why = fmt.Sprintf("%s went worse with more than %d on %s", other, by.Cores, by.Ended.Format("2 Jan"))
	case by == nil:
		s.Why = "it has had no run of more than a minute yet"
	case by.Cores < n:
		s.Why = fmt.Sprintf("%s used up %d%s", who, by.Cores, last)
	default:
		s.Why = fmt.Sprintf("%s used %s of %d%s", who, TenthsOf(by.Used), by.Cores, last)
	}
	return s
}

func (r *Ran) until() string {
	return "it stays there until " + r.Ended.AddDate(0, 0, StaysDown).Format("2 Jan")
}

// whyMost says why a test that would use more cores than those never gets them on a machine.
func (m *Machine) whyMost(n, workers int) string {
	switch {
	case n == workers:
		return fmt.Sprintf("its command says %d workers", workers)
	case n == m.TestCores:
		return "it is the most " + m.Name + " gives a test (admission.test_cores_max)"
	}
	return fmt.Sprintf("it is the most that fits in two thirds of the %d cores %s has for trun", m.Budget, m.Name)
}
