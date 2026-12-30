package plan

import (
	"bytes"
	"math"
	"slices"
	"strconv"
)

// This file says how many cores a machine gives a job, and how many of its budget the job takes:
// what it is expected to use (docs/specs/0009).

// Tenths of a core. They are written as cores, 1.2, also in --json and between machines.
type Tenths int

const core Tenths = 10

func Cores(n int) Tenths { return Tenths(n) * core }

// TenthsOf is the nearest one to some cores.
func TenthsOf(cores float64) Tenths { return Tenths(math.Round(cores * float64(core))) }

func (t Tenths) Cores() float64 { return float64(t) / float64(core) }

// Up is the whole number of cores they are part of.
func (t Tenths) Up() int { return int((t + core - 1) / core) }

func (t Tenths) String() string { return strconv.FormatFloat(t.Cores(), 'f', -1, 64) }

func (t Tenths) MarshalJSON() ([]byte, error) { return []byte(t.String()), nil }

func (t *Tenths) UnmarshalJSON(b []byte) error {
	n, err := strconv.ParseFloat(string(bytes.TrimSpace(b)), 64)
	*t = TenthsOf(n)
	return err
}

const (
	LastRuns    = 20 // how many earlier runs say what a job is expected to use
	enoughSame  = 2  // of the same command
	enoughAlike = 5  // of the same runners in its project
	leastTaken  = core / 2
	mostGranted = 2 // times the budget, all the jobs of a machine together (R-4)
)

// Expect is what a job is expected to use, from the average cores of its latest runs: the most of
// the same command or, if they are few, what only 1 in 10 of those with the same runners goes over
// (R-2). 0, it is not known.
func Expect(same, alike []float64) (uses Tenths, ofCommand bool) {
	up := func(cores float64) Tenths {
		return max(leastTaken, Tenths(math.Ceil(cores*float64(core)-1e-6))) // 1.1 times 10 is a little more than 11
	}
	switch {
	case len(same) >= enoughSame:
		return up(slices.Max(same)), true
	case len(alike) >= enoughAlike:
		s := slices.Sorted(slices.Values(alike))
		return up(s[len(s)-1-len(s)/10]), false
	}
	return 0, false
}

// Taken is what a running job takes from the budget. One that comes from an earlier version does
// not say it: what it was granted.
func (t *Job) Taken() Tenths {
	if t.Takes > 0 {
		return t.Takes
	}
	return Cores(t.Granted)
}

// Taken is what is reserved of the budget of a machine.
func (m *Machine) Taken() (n Tenths) {
	for _, t := range m.every() {
		n += t.Taken()
	}
	return n
}

func (t *Job) granted() Tenths { return Cores(t.Granted) }

func (m *Machine) granted() (n int) {
	for _, t := range m.every() {
		n += t.Granted
	}
	return n
}

// full says whether its jobs hold all they can, however little they are expected to use (R-4).
func (m *Machine) full() bool { return m.ByUse && m.granted() >= mostGranted*m.Budget }

// Reserves is what a job takes from the budget of a machine that gives it some cores.
func (m *Machine) Reserves(t *Job, cores int) Tenths {
	if m.ByUse && t.Expected > 0 {
		return min(t.Expected, Cores(cores))
	}
	return Cores(cores)
}

// share is what a machine gives a job: how many cores, what they take from the budget and what
// was left of it before.
type share struct {
	cores       int
	takes, left Tenths
	room        int // the cores it can still grant, however little they take (R-4)
}

func (s share) plus(o share) share { return share{cores: s.cores + o.cores, takes: s.takes + o.takes} }

// gives is the only place where what a machine would give a job, of the cores it asks for, is worked
// out (R-5); climbs adds the ones of its step (0011). kept is what
// others are about to take.
func (m *Machine) gives(t *Job, kept share) share {
	s := share{cores: min(t.Requested, m.Budget), left: Cores(m.Budget) - m.Taken() - kept.takes}
	if m.Reserves(t, s.cores) > s.left { // all of it does not fit: the whole cores that are left
		s.cores = max(0, int(s.left/core))
	}
	if m.ByUse {
		s.room = mostGranted*m.Budget - m.granted() - kept.cores
		s.cores = max(0, min(s.cores, s.room))
	}
	s.takes = m.Reserves(t, s.cores)
	return s
}

// GivesAll says whether a machine has room for all the cores a job asks for, or for the most it
// can have there.
func (m *Machine) GivesAll(t *Job) bool {
	n := min(t.Requested, m.Budget)
	return n > 0 && m.gives(t, share{}).cores >= n
}
