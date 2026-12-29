package plan

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// This file gives more cores to the test suites that are known to use up the ones they get
// (docs/specs/0011).

var steps = []int{2, 4, 8}

const (
	runnerSteps = 4 // the most a command nobody has seen gets, by its runner (R-3)

	usesUp    = 0.8 // of the cores of its step: it goes up (R-2)
	usesFew   = 0.7 // less than this, twice in three: it goes down
	staysDown = 30  // days without going up again

	// StepDays is how far back the runs that say a step are looked at: the ones that made it go down
	// have to be there for as long as it stays down.
	StepDays = 2 * staysDown
)

// Ran is a run of a test that counts to know what it uses (0009, R-2).
type Ran struct {
	Cores int     // it was granted
	Used  float64 // on average
	Long  bool
	Ended time.Time
	Fits  bool // it is not a run: the same code failed with more cores than these and passed with them (R-7)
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

// Climb is the step where some runs leave a command, from the first to the last, and the one that
// says so; nil if none does (R-2). Of the runs that got the cores of another step it is only known
// that it had got there: that is how one that already had 8 is still there when the first ones are
// too old to count.
func Climb(runs []Ran, on []int, now time.Time) (cores int, by *Ran) {
	if len(on) == 0 {
		return 0, nil
	}
	at, top, few := 0, len(on)-1, []bool{}
	var until time.Time
	down := func(to int, r *Ran) {
		at, top, until, few, by = min(at, to), to, r.Ended.AddDate(0, 0, staysDown), nil, r
	}
	for i := range runs {
		r := &runs[i]
		if r.Ended.After(until) {
			top = len(on) - 1
		}
		if r.Fits {
			down(max(0, fits(on, r.Cores)), r)
			continue
		}
		if !r.Long {
			continue
		}
		if k := slices.Index(on, r.Cores); k > at && k <= top {
			at, few = k, nil
		}
		if r.Cores != on[at] {
			continue
		}
		by = r
		share := r.Used / float64(r.Cores)
		if few = append(few, share < usesFew); len(few) > 3 {
			few = few[1:]
		}
		switch {
		case at > 0 && count(few) > 1:
			down(at-1, r)
		case share >= usesUp && at < top:
			at, few = at+1, nil
		}
	}
	return on[at], by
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

func count(bs []bool) (n int) {
	for _, b := range bs {
		if b {
			n++
		}
	}
	return n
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
// known to use that up, its step (R-4).
func (p *Plan) climbs(m *Machine, t *Job, s share, now time.Time) share {
	step := t.StepOn(m)
	n := min(step.Cores, m.Most())
	if n <= t.Requested || s.cores < t.Requested || m.HeldBack || m.CPU > p.U.Low || m.FreeRAM >= 0 && m.FreeRAM < 2*p.U.FreeRAM {
		return s
	}
	later := p.later(m, t, s, now)
	left, takes := s.left-later.takes, Cores(n)
	if m.ByUse && n == step.Cores && step.Expected > 0 {
		takes = min(takes, step.Expected)
	}
	room := n
	if m.ByUse {
		room = mostGranted*m.Budget - m.granted() - later.cores
	}
	if takes > left || room < n { // all of it does not fit: the whole cores that are left
		n = min(n, room, int(left/core))
		takes = Cores(n)
	}
	if n <= t.Requested {
		return s
	}
	return share{n, takes, s.left}
}

// later is what the ones behind a job would get on a machine, once it has its own. Those that wait
// for something in use would not get in, and those that have waited for nothing but the pause since
// they arrived have lost nothing yet (R-4).
func (p *Plan) later(m *Machine, t *Job, s share, now time.Time) (sum share) {
	behind := false
	add := func(o *Job) {
		if h := p.roomFor(m, o); h.own {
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
func StepOf(mine, alike []Ran, runner string, workers, most int, now time.Time) Step {
	runs, who, last := mine, "it", "the last time"
	if len(mine) == 0 {
		runs, most, who, last = alike, min(most, runnerSteps), "the last long "+runner+" of this project", ""
	}
	on := StepsOn(workers, most)
	n, by := Climb(runs, on, now)
	s := Step{Cores: n}
	switch {
	case n == 0: // that machine cannot give more to anybody
	case by == nil:
		s.Why = "no long run has used up 2 yet"
	case by.Fits:
		s.Why = fmt.Sprintf("the same code failed with more, and passed with %d", by.Cores)
	case by.Cores < n:
		s.Why = fmt.Sprintf("%s used up %d %s", who, by.Cores, last)
	case by.Cores > n:
		s.Why = fmt.Sprintf("%s used too few of %d %s", who, by.Cores, last)
	default:
		s.Why = fmt.Sprintf("%s used %s of %d %s", who, TenthsOf(by.Used), by.Cores, last)
	}
	s.Why = strings.TrimSpace(s.Why)
	return s
}
