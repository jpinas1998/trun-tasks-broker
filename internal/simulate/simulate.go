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

	"trun/internal/plan"
)

// History is what the machines ran in some days, with nothing that says whose it is (R-15).
type History struct {
	Cores []int `json:"cores"` // that each machine gives to jobs; the ones that launch fill them in this order
	Jobs  []Job `json:"jobs"`
}

type Job struct {
	AtMS      int64   `json:"at_ms"` // since the first one
	From      int     `json:"from,omitempty"`
	Project   int     `json:"project,omitempty"`
	Folder    int     `json:"folder,omitempty"`
	Command   int     `json:"command,omitempty"`
	Runner    string  `json:"runner"`
	Shares    bool    `json:"shares,omitempty"` // it uses what is common in its project (0006, R-2)
	Writes    bool    `json:"writes,omitempty"` // in its folder (0006, R-4)
	Cores     int     `json:"cores"`
	Leaves    bool    `json:"leaves,omitempty"`    // it could go to another machine
	MS        []int64 `json:"ms,omitempty"`        // how long it takes on each machine
	Estimated []bool  `json:"estimated,omitempty"` // on the ones where it did not run
	LeftMS    int64   `json:"left_ms,omitempty"`   // it never started: how long it waited
	Used      float64 `json:"used,omitempty"`      // cores, on average, if it was measured and got all it asked for (0009)
}

// Runners are the only names a job may have.
var Runners = []string{"dart", "django", "eslint", "flutter", "go", "jest", "make", "node", "npm", "playwright", "pytest", "python", "ruff", "script", "tsc", "vite", "vitest", "vue-tsc", "other"}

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
	ends = iota // before the ones that arrive at the same time: its cores are free
	arrives
	leaves
	looks // with something in the queue, every so often: the pause between two jobs may be over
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
func Run(h History) Result { r, _ := run(h, "resource", true); return r }

// run also takes the setting of 0006, R-15, and whether a job takes what it is expected to use (0009, R-6).
func run(h History, mode string, byUse bool) (Result, []float64) {
	key := func(m int) string { return strconv.Itoa(m) }
	plans := make([]*plan.Plan, len(h.Cores))
	for i := range plans {
		plans[i] = &plan.Plan{U: plan.Thresholds{High: 85, Low: 70, Spacing: spacing}, Waits: maxWait}
		for m, n := range h.Cores {
			plans[i].Add(&plan.Machine{Key: key(m), Name: key(m), Self: m == i, Budget: n, ByUse: byUse})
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
	past := runs{}
	var next int64 = -1 // when to look again
	for es.Len() > 0 {
		e := heap.Pop(es).(event)
		now := time.UnixMilli(e.at)
		switch e.kind {
		case arrives:
			x := h.Jobs[e.job]
			t := &plan.Job{ID: e.job + 1, Project: "p" + strconv.Itoa(x.Project), Folder: "f" + strconv.Itoa(x.Folder), Fingerprint: strconv.Itoa(x.Command),
				Mode: mode, Max: 1, Writes: x.Writes, Requested: x.Cores, Runner: x.Runner, QueuedAt: now}
			if x.Shares {
				t.Uses, t.UsesHere = []string{plan.Common}, []string{plan.Common}
			}
			t.Expected = past.expect(x, h.Cores[x.From])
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
			past.add(x, t.Granted)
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
				heap.Push(es, event{e.at + max(1, h.Jobs[n].takes(m)), ends, n})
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
	return r, waits
}

// runs are the ones that have ended so far, by the machine that launched them: what is known of a
// job when it is queued (0009, R-2).
type runs map[[3]int][]ran

type ran struct {
	runner string
	cores  int
	used   float64
}

const anyCommand = -1

func (r runs) add(x Job, cores int) {
	if x.Used == 0 || cores < x.Cores {
		return
	}
	for _, c := range []int{x.Command, anyCommand} {
		k := [3]int{x.From, x.Project, c}
		r[k] = append(r[k], ran{x.Runner, cores, x.Used})
	}
}

func (r runs) expect(x Job, budget int) plan.Tenths {
	last := func(command int) (us []float64) {
		for _, o := range slices.Backward(r[[3]int{x.From, x.Project, command}]) {
			if o.cores >= min(x.Cores, budget) && (command != anyCommand || o.runner == x.Runner) {
				if us = append(us, o.used); len(us) == plan.LastRuns {
					break
				}
			}
		}
		return us
	}
	uses, _ := plan.Expect(last(x.Command), last(anyCommand))
	return uses
}

func (j Job) takes(m int) int64 {
	if m < len(j.MS) {
		return j.MS[m]
	}
	return 0
}
