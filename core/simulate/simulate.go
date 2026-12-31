// Package simulate runs a real history through the planner again, to know whether a change makes
// the jobs wait more (0005, R-14). It is only used by its test: nothing of it goes into trun.
package simulate

import (
	"cmp"
	"container/heap"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"trun/core/plan"
)

// History is what the machines ran in some days, with nothing that says whose it is (R-15).
type History struct {
	Cores []int `json:"cores"` // that each machine gives to jobs; the ones that launch fill them in this order
	Jobs  []Job `json:"jobs"`
}

type Job struct {
	AtMS      int64    `json:"at_ms"` // since the first one
	From      int      `json:"from,omitempty"`
	Project   int      `json:"project,omitempty"`
	Folder    int      `json:"folder,omitempty"`
	Command   int      `json:"command,omitempty"`
	Runner    string   `json:"runner"`
	Uses      []string `json:"uses,omitempty"`    // of its project (0016, R-1)
	Writes    []int    `json:"writes,omitempty"`  // in its folder: what, by number (0016, R-2)
	Whole     bool     `json:"whole,omitempty"`   // it needs its folder for itself
	Unknown   bool     `json:"unknown,omitempty"` // trun does not know what it does
	Cores     int      `json:"cores"`
	Leaves    bool     `json:"leaves,omitempty"`    // it could go to another machine
	MS        []int64  `json:"ms,omitempty"`        // how long it takes on each machine
	Estimated []bool   `json:"estimated,omitempty"` // on the ones where it did not run
	LeftMS    int64    `json:"left_ms,omitempty"`   // it never started: how long it waited
	Used      float64  `json:"used,omitempty"`      // cores, on average, if it was measured and got all it asked for (0009)
	Most      int      `json:"most,omitempty"`      // the ones it could use up, of a test that trun can give more to (0011)
}

// Runners are the only names a job may have.
var Runners = []string{"dart", "django", "eslint", "flutter", "go", "jest", "make", "node", "npm", "playwright", "pytest", "python", "ruff", "script", "tsc", "unittest", "vite", "vitest", "vue-tsc", "other"}

// Result of a simulation.
type Result struct {
	WaitS float64 `json:"wait_s"`     // of all the jobs together
	P95S  float64 `json:"wait_p95_s"` // the nearest rank
}

//go:embed history.json
var history []byte

//go:embed stored.json
var stored []byte

func Load() (h History, r Result, err error) {
	if err = strict(history, &h); err == nil {
		err = strict(stored, &r)
	}
	return h, r, err
}

func strict(b []byte, v any) error {
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.DisallowUnknownFields()
	return d.Decode(v)
}

// Margin is how far from what is stored a result may be.
const Margin = 0.05

// Compare says what is wrong with a result. Better is wrong too: if it is not stored, what was
// gained could be lost with nobody seeing it.
func Compare(is, stored Result) error {
	for _, x := range []struct {
		what    string
		is, was float64
	}{{"the wait of all the jobs", is.WaitS, stored.WaitS}, {"the 95th percentile of the wait", is.P95S, stored.P95S}} {
		switch {
		case x.is > x.was*(1+Margin):
			return fmt.Errorf("%s goes from %.0f to %.0f s: if it is on purpose, say so in the spec that causes it and store it", x.what, x.was, x.is)
		case x.is < x.was*(1-Margin):
			return fmt.Errorf("%s improves from %.0f to %.0f s: store it, so as not to lose it", x.what, x.was, x.is)
		}
	}
	return nil
}

type event struct {
	at   int64
	kind int
	job  int
}

const (
	ends  = iota // before the ones that arrive at the same time: its cores are free
	joins        // the helper of a suite has collected it and starts to run files (0015)
	arrives
	leaves
	asks  // a suite asks for a helper
	looks // with something in the queue, every so often: the pause between two jobs may be over
	nothing
)

type events []event

func (e events) Len() int { return len(e) }
func (e events) Less(a, b int) bool {
	return cmp.Or(cmp.Compare(e[a].at, e[b].at), e[a].kind-e[b].kind, e[a].job-e[b].job) < 0
}
func (e events) Swap(a, b int) { e[a], e[b] = e[b], e[a] }
func (e *events) Push(x any)   { *e = append(*e, x.(event)) }
func (e *events) Pop() any {
	o := *e
	x := o[len(o)-1]
	*e = o[:len(o)-1]
	return x
}

// The settings that come by default (docs/SPEC.md, 7.4).
const (
	spacing  = 1500 * time.Millisecond
	maxWait  = 10 * time.Minute
	askAgain = 3 * time.Second // another machine said no
	tick     = 500 * time.Millisecond
)

// Run plays the whole history, with a planner on each machine that asks the others for room, as
// trund does. The CPU holds nothing back: how busy it was is not in the history.
func Run(h History) Result { return run(h, byDefault).Result }

// rules are the settings a history is played with.
type rules struct {
	mode  string // 0006, R-15
	byUse bool   // a job takes what it is expected to use (0009, R-6)
	climb bool   // a test that uses up its cores gets more (0011, R-9)
	share bool   // a second machine helps with a long suite (0015, R-17)
}

var byDefault = rules{"resource", true, true, true}

// played is what each job waited and ran, in the order of the history.
type played struct {
	Result
	waits, lasts []float64 // seconds
	helped       []bool
}

func run(h History, by rules) played {
	key := func(m int) string { return strconv.Itoa(m) }
	plans := make([]*plan.Plan, len(h.Cores))
	for i := range plans {
		plans[i] = &plan.Plan{U: plan.Thresholds{High: 85, Low: 70, Spacing: spacing}, Waits: maxWait}
		for m, n := range h.Cores {
			plans[i].Add(&plan.Machine{Key: key(m), Name: key(m), Self: m == i, Budget: n, ByUse: by.byUse, ByFile: true, TestCores: map[bool]int{true: 8}[by.climb]})
		}
	}
	jobs := make([]*plan.Job, len(h.Jobs))
	guests := make([]*plan.Job, len(h.Jobs)) // the same job, as the machine where it runs sees it
	es := &events{}
	for i, x := range h.Jobs {
		heap.Push(es, event{x.AtMS, arrives, i})
	}
	// share tells each machine what the others have launched on the rest.
	share := func() {
		for i, p := range plans {
			for m, there := range p.Machines {
				there.Guests = there.Guests[:0]
				for _, o := range plans[m].Machines[m].Running() {
					if m != i && o.Origin != key(i) {
						there.Guests = append(there.Guests, o)
					}
				}
			}
		}
	}
	free := func(i int) {
		if g := guests[i]; g != nil {
			m, _ := strconv.Atoi(g.Machine)
			plans[m].Remove(plan.Key{Origin: g.Origin, ID: g.ID})
			guests[i] = nil
		}
	}
	// gone lets go of the turns of a job that got in somewhere or left: the others see it.
	gone := func(i, id int) {
		for _, p := range plans {
			p.DropTurn(plan.Key{Origin: key(i), ID: id})
		}
	}
	past, lasts, helped := runs{}, make([]float64, len(h.Jobs)), make([]bool, len(h.Jobs))
	on, whole := map[int]*suite{}, map[[3]int]bool{} // the suites that may be helped, and where each command has already passed
	// goes puts off or brings forward the end of a suite, by those that are running it.
	goes := func(n int, at int64) {
		s := on[n]
		s.end = at + max(1, s.lasts())
		heap.Push(es, event{s.end, ends, n})
	}
	var next int64 = -1 // when to look again
	for es.Len() > 0 {
		e := heap.Pop(es).(event)
		now := time.UnixMilli(e.at)
		if s := on[e.job]; s != nil && e.kind == ends && s.end != e.at || s == nil && (e.kind == asks || e.kind == joins) {
			e.kind = nothing // since then it was given another end, or it is over
		}
		switch e.kind {
		case asks:
			s, x, t := on[e.job], h.Jobs[e.job], jobs[e.job]
			if s.work(e.at); s.lasts() <= worth {
				break // and it will be less and less
			}
			share()
			p := plans[x.From]
			for _, m := range p.Helpers(t, now) {
				at, _ := strconv.Atoi(m.Key)
				if !whole[[3]int{x.Project, anyCommand, at}] {
					continue
				}
				g := *t
				g.ID, g.Helps, g.Granted, g.Takes, g.Machine = -t.ID, true, 0, 0, ""
				if g.Expected = past.expect(x, min(x.Cores, h.Cores[at])); at != x.From {
					g.Origin = key(x.From)
				}
				if a := plans[at].Help(&g, now); a.Cores > 0 {
					if s.helper, s.at = &g, at; at != x.From {
						mine := g
						mine.Origin = ""
						p.Joins(&mine, m.Key, a.Cores, a.Takes, now)
					}
					helped[e.job] = true
					heap.Push(es, event{e.at + collects, joins, e.job})
					break
				}
			}
			if s.helper == nil {
				heap.Push(es, event{e.at + askHelp.Milliseconds(), asks, e.job})
			}
		case joins:
			s := on[e.job]
			s.work(e.at)
			s.speed += 1 / float64(max(1, h.Jobs[e.job].takes(s.at, s.helper.Granted)))
			goes(e.job, e.at)
		case arrives:
			x := h.Jobs[e.job]
			t := &plan.Job{ID: e.job + 1, Project: "p" + strconv.Itoa(x.Project), Folder: "f" + strconv.Itoa(x.Folder), Fingerprint: strconv.Itoa(x.Command),
				Mode: by.mode, Max: 1, Uses: x.Uses, UsesHere: x.Uses, Writes: x.Whole, Unknown: x.Unknown, Requested: x.Cores, Runner: x.Runner, QueuedAt: now}
			for _, n := range x.Writes {
				t.Leaves = append(t.Leaves, strconv.Itoa(n))
			}
			t.Expected = past.expect(x, min(x.Cores, h.Cores[x.From]))
			t.Steps = past.steps(x, plans[x.From], now)
			if !x.Leaves {
				t.Here = "it cannot leave"
			}
			jobs[e.job] = t
			plans[x.From].Enqueue(t)
			if x.LeftMS > 0 {
				heap.Push(es, event{e.at + x.LeftMS, leaves, e.job})
			}
		case leaves:
			if t := jobs[e.job]; t.Machine == "" {
				p := plans[h.Jobs[e.job].From]
				p.Settle(t, now)
				p.Remove(plan.Key{ID: t.ID})
				gone(h.Jobs[e.job].From, t.ID)
			}
		case ends:
			t, x := jobs[e.job], h.Jobs[e.job]
			free(e.job)
			at, _ := strconv.Atoi(t.Machine)
			if s := on[e.job]; s != nil {
				lasts[e.job] += float64(e.at-s.began) / 1000
				if g := s.helper; g != nil {
					plans[s.at].Remove(plan.Key{Origin: g.Origin, ID: g.ID})
					plans[x.From].Remove(plan.Key{ID: g.ID})
				}
				delete(on, e.job)
			}
			if !helped[e.job] || t.Recheck { // a shared one teaches nothing (0015, R-13)
				past.add(x, at, t.Granted, now)
				whole[[3]int{x.Project, x.Command, at}], whole[[3]int{x.Project, anyCommand, at}] = true, true
			}
			if t.Machine != key(x.From) && !t.Recheck && !slices.Contains(x.Estimated, true) { // it ran on both: it was repeated here
				t.Recheck = true
				plans[x.From].Requeue(t)
			} else {
				plans[x.From].Remove(plan.Key{ID: t.ID})
			}
		case looks:
			next = -1
		}
		if es.Len() > 0 && (*es)[0].at == e.at {
			continue // all that happens at once is looked at together
		}
		again := false
		for i, p := range plans {
			share()
			for _, t := range p.Evaluate(now) {
				n := t.ID - 1
				if t.Reserving {
					m, _ := strconv.Atoi(t.Machine)
					g := *t
					g.Origin, g.Reserving, g.Granted, g.Takes, g.Machine = key(i), false, 0, 0, ""
					a := plans[m].Cede(&g, now)
					if a.Cores == 0 {
						p.Refuse(t, plan.Refusal{Reason: a.Reason, Cause: a.Cause, Until: now.Add(askAgain)}, now)
						continue
					}
					guests[n] = &g
					p.Confirm(t, a.Cores, a.Takes, nil, now)
				}
				gone(i, t.ID)
				m, _ := strconv.Atoi(t.Machine)
				x := h.Jobs[n]
				ms := max(1, x.takes(m, t.Granted))
				if by.share && x.splits() && !t.Recheck && (m == x.From || whole[[3]int{x.Project, x.Command, m}]) {
					on[n] = &suite{left: 1, speed: 1 / float64(ms), last: e.at, began: e.at}
					goes(n, e.at)
					heap.Push(es, event{e.at + collects, asks, n})
				} else {
					lasts[n] += float64(ms) / 1000
					heap.Push(es, event{e.at + ms, ends, n})
				}
				share()
			}
			again = again || len(p.Queue) > 0
		}
		if at := e.at + tick.Milliseconds(); again && (next < 0 || next > at) {
			next = at
			heap.Push(es, event{at, looks, -1})
		}
	}
	var r Result
	var waits []float64
	for _, t := range jobs { // in the order of the history
		s := 0.0
		for _, w := range t.Waited {
			s += float64(w.MS) / 1000
		}
		r.WaitS += s
		waits = append(waits, s)
	}
	if s := slices.Sorted(slices.Values(waits)); len(s) > 0 {
		r.P95S = s[(95*len(s)+99)/100-1]
	}
	return played{r, waits, lasts, helped}
}

// What a shared suite does, in ms: when it is worth it and how often it asks (0015, R-3), and what was
// measured with a real one: how long the helper takes to collect it, and that the last files do not
// end at once on both.
const (
	worth    = 60_000
	collects = 20_000
	askHelp  = 5 * time.Second
	uneven   = 1.1
)

// splits says whether a second machine may help with it (0015, R-1), as far as the history knows.
func (j Job) splits() bool {
	return j.Runner == "pytest" && j.Cores > 1 && j.Leaves && !j.Whole && len(j.Uses)+len(j.Writes) == 0
}

// suite is one that is running and may be helped.
type suite struct {
	left, speed      float64 // of all of it, and per ms
	began, last, end int64
	helper           *plan.Job
	at               int // the machine of the helper
}

// work notes what has been done up to now.
func (s *suite) work(now int64) {
	s.left, s.last = max(0, s.left-float64(now-s.last)*s.speed), now
}

// lasts is how long it has left.
func (s *suite) lasts() int64 {
	ms := s.left / s.speed
	if s.helper != nil {
		ms *= uneven
	}
	return int64(ms)
}

// runs are the ones that have ended so far, by the machine that launched them: what is known of a
// job when it is queued (0009, R-2; 0011, R-2 and R-3).
type runs map[[3]int][]ran

type ran struct {
	plan.Ran
	runner    string
	asked, at int // cores, and the machine
}

const anyCommand = -1

func (r runs) add(x Job, at, cores int, now time.Time) {
	if x.Used == 0 || cores < min(x.Cores, 2) {
		return
	}
	lasts, cpu := x.with(cores)
	ms := float64(x.takes(at, cores))
	o := ran{plan.Ran{Cores: cores, Used: x.Used * cpu / lasts, Ended: now}, x.Runner, x.Cores, at}
	o.Long = plan.IsLong(time.Duration(ms)*time.Millisecond, time.Duration(ms*o.Used)*time.Millisecond)
	for _, c := range []int{x.Command, anyCommand} {
		k := [3]int{x.From, x.Project, c}
		r[k] = append(r[k], o)
	}
}

// expect is what a job uses with some cores: the ones it asks for, or the ones of a step.
func (r runs) expect(x Job, cores int) plan.Tenths {
	last := func(command int) (us []float64) {
		for _, o := range slices.Backward(r[[3]int{x.From, x.Project, command}]) {
			if (o.Cores == cores || cores <= x.Cores && o.Cores >= cores && o.Cores <= o.asked) && (command != anyCommand || o.runner == x.Runner) {
				if us = append(us, o.Used); len(us) == plan.LastRuns {
					break
				}
			}
		}
		return us
	}
	uses, _ := plan.Expect(last(x.Command), last(anyCommand))
	return uses
}

func (r runs) steps(x Job, p *plan.Plan, now time.Time) map[string]plan.Step {
	if x.Most <= x.Cores {
		return nil
	}
	steps := map[string]plan.Step{}
	for at, m := range p.Machines {
		of := func(command int) (rs []plan.Ran) {
			for _, o := range r[[3]int{x.From, x.Project, command}] {
				if o.at == at && o.asked == x.Cores && (command != anyCommand || o.runner == x.Runner && o.Long) {
					rs = append(rs, o.Ran)
				}
			}
			return rs
		}
		s := plan.StepOf(of(x.Command), of(anyCommand), x.Runner, x.Most, m, now)
		if s.Cores > x.Cores {
			s.Expected = r.expect(x, s.Cores)
		}
		steps[m.Key] = s
	}
	return steps
}

// with is how much longer a job lasts with some cores than with the ones it asks for, and how much more
// CPU it spends: what was measured with two suites (0011, "Análisis").
func (j Job) with(cores int) (lasts, cpu float64) {
	if cores <= j.Cores || j.Most <= j.Cores {
		return 1, 1
	}
	at := map[int][2]float64{2: {1, 1}, 4: {0.52, 1}, 8: {0.26, 1}}
	if j.Runner == "pytest" {
		at = map[int][2]float64{2: {1, 1}, 4: {0.69, 1.34}, 8: {0.57, 1.77}}
	}
	low, high := 2, 4
	if cores > 4 {
		low, high = 4, 8
	}
	part := float64(min(cores, 8)-low) / float64(high-low)
	return at[low][0] + part*(at[high][0]-at[low][0]), at[low][1] + part*(at[high][1]-at[low][1])
}

// takes is how long it lasts on a machine with some cores, in ms.
func (j Job) takes(m, cores int) int64 {
	if m >= len(j.MS) {
		return 0
	}
	lasts, _ := j.with(cores)
	return int64(float64(j.MS[m]) * lasts)
}
