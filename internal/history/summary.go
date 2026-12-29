package history

import (
	"cmp"
	"maps"
	"math"
	"slices"
	"time"

	"trun/internal/plan"
)

// This file sums up how the jobs are being shared out (0005, R-8, R-9 and R-12). It has no clock
// of its own.

// Summary of a stretch of days, next to the one before.
type Summary struct {
	Days          int          `json:"days"`
	MeasuredSince time.Time    `json:"measured_since,omitzero"`  // earlier jobs have no causes and are not here
	ReservedSince string       `json:"reserved_since,omitempty"` // from this day on what is reserved is counted in another way, and it is not compared with the days before (0009, R-9)
	Now           Period       `json:"now"`
	Before        *Period      `json:"before,omitempty"` // nil if there is nothing whole to compare with
	Machines      []MachineUse `json:"machines"`
	Goals         []Goal       `json:"goals"`
}

// Period is what happened with the jobs that ended or left in a stretch, and with the ones that
// are still in the queue now.
type Period struct {
	Jobs         int     `json:"jobs"`
	Left         int     `json:"left"` // without starting
	Queued       int     `json:"queued,omitempty"`
	WaitS        float64 `json:"wait_s"` // of all of them together
	WaitP50S     float64 `json:"wait_p50_s"`
	WaitP95S     float64 `json:"wait_p95_s"`
	WaitMaxS     float64 `json:"wait_max_s"`
	Causes       []Share `json:"causes"`
	WithRoomS    float64 `json:"with_room_s"`
	WithRoom     []Share `json:"with_room"`
	Away         int     `json:"away"` // the ones another machine was given
	Repeated     int     `json:"repeated"`
	RepeatedFor  []Count `json:"repeated_for"`
	Alone        []Count `json:"alone,omitempty"` // how the ones in doubt after running next to another of their project ended up (0006)
	Local        int     `json:"local"`           // with --local
	LocalReasons []Count `json:"local_reasons"`
	CPUUsedH     float64 `json:"cpu_used_h"`
	CPUInvalidH  float64 `json:"cpu_invalid_h"` // of what did not count
}

// Share is the wait of one cause, or with room for one reason, with who made the others wait the
// most.
type Share struct {
	Cause   plan.Cause `json:"cause,omitempty"`
	Reason  string     `json:"reason,omitempty"`
	S       float64    `json:"s"`
	Jobs    int        `json:"jobs"`              // how many waited for it
	Project string     `json:"project,omitempty"` // the one that made them wait the most
	From    string     `json:"from,omitempty"`    // the job that did: its machine and its number
	ID      int        `json:"id,omitempty"`
}

type Count struct {
	What string `json:"what"`
	N    int    `json:"n"`
}

// Others is what the rest of the reasons are added up under.
const Others = "others"

// MachineUse is how much of a machine's cores jobs took while it was on.
type MachineUse struct {
	Key         string   `json:"key"`
	Name        string   `json:"name"`
	OnH         float64  `json:"on_h"`
	UsedPct     float64  `json:"used_pct"`
	BeforePct   *float64 `json:"before_pct,omitempty"`
	MissingDays []string `json:"missing_days,omitempty"` // their data has not arrived
	NotMeasured bool     `json:"not_measured,omitempty"` // it has never told any
}

// The goals (R-12).
const (
	GoalWait = "wait" // 95 % wait less than a minute
	GoalRoom = "room" // less than 10 % of the wait is with room somewhere
	GoalAway = "away" // less than 5 % of the ones that leave end up elsewhere because of that machine

	GoalDays     = 7
	FewJobs      = 50
	waitGoal     = 60 * time.Second
	waitGoalPct  = 95
	roomGoalPct  = 10
	roomGoalLess = 10 * time.Minute
	awayGoalPct  = 5
)

const (
	Met    = "met"
	Missed = "missed"
	TooFew = "too_few" // there are not enough jobs yet
)

type Goal struct {
	ID    string  `json:"id"`
	State string  `json:"state"`
	Pct   float64 `json:"pct"`
	Limit float64 `json:"limit"`
	Jobs  int     `json:"jobs"`
	Worst *Share  `json:"worst,omitempty"` // what weighs the most, if it is missed
}

// Member is a machine of the group.
type Member struct{ Key, Name string }

// Material is all that a summary is made of.
type Material struct {
	Now     time.Time
	Days    int
	Self    string // key of this machine
	Since   time.Time
	Jobs    []Job // measured, of the two periods and of the goals
	Queued  []Job // the ones in the queue now, with what they have waited
	Members []Member
	Usage   map[string][]Usage // by the key of the machine
}

// Summary sums up the last days of every machine. queued are the jobs in the queue now.
func (d *DB) Summary(now time.Time, days int, self string, members []Member, queued []Job) (*Summary, error) {
	x := Material{Now: now, Days: days, Self: self, Queued: queued, Members: members, Since: d.MeasuredFrom(), Usage: map[string][]Usage{}}
	back := max(2*days, GoalDays)
	var err error
	if x.Jobs, err = d.Measured(now.AddDate(0, 0, -back), now.Add(time.Minute)); err != nil {
		return nil, err
	}
	for _, m := range members {
		owner := m.Key
		if owner == self {
			owner = ""
		}
		if x.Usage[m.Key], err = d.UsageOf(owner, now.AddDate(0, 0, -2*days).Format(Day)); err != nil {
			return nil, err
		}
	}
	return Summarise(x), nil
}

func Summarise(x Material) *Summary {
	s := &Summary{Days: x.Days, MeasuredSince: x.Since}
	since := func(days int) time.Time { return x.Now.AddDate(0, 0, -days) }
	between := func(from, to time.Time) []Job {
		return slices.DeleteFunc(slices.Clone(x.Jobs), func(t Job) bool { return t.End.Before(from) || !t.End.Before(to) })
	}
	s.Now = x.period(append(between(since(x.Days), x.Now.Add(time.Minute)), x.Queued...), len(x.Queued))
	whole := 2*x.Days <= MeasuredDays && !x.Since.IsZero() && !x.Since.After(since(2*x.Days))
	for _, m := range x.Members {
		u, since := x.use(m)
		whole = whole && (u.BeforePct != nil || since != "")
		s.ReservedSince = max(s.ReservedSince, since)
		s.Machines = append(s.Machines, u)
	}
	if whole {
		b := x.period(between(since(2*x.Days), since(x.Days)), 0)
		s.Before = &b
	}
	s.Goals = x.goals(append(between(since(GoalDays), x.Now.Add(time.Minute)), x.Queued...))
	return s
}

// use also says since what day what is reserved is counted in another way, if the days it would
// compare are not all alike.
func (x *Material) use(m Member) (u MachineUse, since string) {
	u = MachineUse{Key: m.Key, Name: m.Name}
	by := map[string]Usage{}
	for _, d := range x.Usage[m.Key] {
		by[d.Day] = d
	}
	if len(by) == 0 {
		u.NotMeasured = true
		return u, ""
	}
	first := slices.Min(slices.Collect(maps.Keys(by)))
	earlier := false // some day of the ones it adds up is counted as before
	add := func(from, to int) (t Usage, whole bool) {
		whole = true
		for n := from; n < to; n++ {
			day := x.Now.AddDate(0, 0, -n).Format(Day)
			d, ok := by[day]
			if !ok && n == 0 && x.Now.Hour() == 0 { // it has just begun: the others tell it every few minutes
				continue
			}
			if !ok {
				if whole = false; day > first {
					u.MissingDays = append(u.MissingDays, day)
				}
				continue
			}
			t.OnMS, t.BudgetMS, t.ReservedMS = t.OnMS+d.OnMS, t.BudgetMS+d.BudgetMS, t.ReservedMS+d.ReservedMS
			if d.ByTaken && (since == "" || day < since) {
				since = day
			}
			earlier = earlier || !d.ByTaken && d.ReservedMS > 0
		}
		return t, whole
	}
	now, ok := add(0, x.Days)
	u.OnH, u.UsedPct = float64(now.OnMS)/3.6e6, percent(float64(now.ReservedMS), float64(now.BudgetMS))
	before, whole := add(x.Days, 2*x.Days)
	slices.Sort(u.MissingDays)
	if ok && whole && earlier && since != "" {
		return u, since
	}
	if ok && whole {
		p := percent(float64(before.ReservedMS), float64(before.BudgetMS))
		u.BeforePct = &p
	}
	return u, ""
}

func percent(n, of float64) float64 {
	if of == 0 {
		return 0
	}
	return 100 * n / of
}

// quantile is the nearest rank: a wait that some job really had.
func quantile(sorted []time.Duration, q float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	return sorted[max(0, int(math.Ceil(q*float64(len(sorted))))-1)]
}

func (x *Material) period(ts []Job, queued int) Period {
	p := Period{Jobs: len(ts), Queued: queued}
	var waits []time.Duration
	causes, room := shares{}, shares{}
	repeated, local, alone := map[string]int{}, map[string]int{}, map[string]int{}
	for i := range ts {
		t := &ts[i]
		m := t.Measures
		w := m.Wait("")
		waits = append(waits, w)
		p.WaitS += w.Seconds()
		if t.StartedAt.IsZero() && !t.End.IsZero() {
			p.Left++
		}
		x.spread(causes, t, m.Waited, "")
		x.spread(room, t, m.WithRoom, "")
		p.WithRoomS += total(m.WithRoom).Seconds()
		if x.away(t) {
			p.Away++
		}
		if m.RepeatedFor != "" {
			p.Repeated++
			repeated[m.RepeatedFor]++
		}
		if m.Alone != "" {
			alone[m.Alone]++
		}
		if m.LocalReason != nil {
			p.Local++
			local[*m.LocalReason]++
		}
		p.CPUUsedH += float64(m.CPUMS) / 3.6e6
		p.CPUInvalidH += float64(m.InvalidMS) / 3.6e6
	}
	slices.Sort(waits)
	p.WaitP50S, p.WaitP95S, p.WaitMaxS = quantile(waits, 0.5).Seconds(), quantile(waits, 0.95).Seconds(), quantile(waits, 1).Seconds()
	p.Causes, p.WithRoom = causes.sorted(), room.sorted()
	p.RepeatedFor, p.LocalReasons, p.Alone = counts(repeated, len(repeated)), counts(local, 3), counts(alone, len(alone))
	return p
}

// away says whether another machine was given the job, even if what it did there did not count.
func (x *Material) away(t *Job) bool {
	return t.Measures.RepeatedFor != "" || !t.StartedAt.IsZero() && t.Key != "" && t.Key != cmp.Or(t.From, x.Self)
}

type tally struct {
	Share
	projects map[string]float64
	jobs     map[plan.Key]float64
	waiting  map[plan.Key]bool
}

type shares map[plan.Wait]*tally

// spread adds what a job waited to what was already there.
func (x *Material) spread(to shares, t *Job, ws []plan.Wait, except plan.Cause) {
	for _, w := range ws {
		if w.Cause == except && except != "" {
			continue
		}
		k := plan.Wait{Cause: w.Cause, Reason: w.Reason}
		s := to[k]
		if s == nil {
			s = &tally{Share: Share{Cause: w.Cause, Reason: w.Reason}, projects: map[string]float64{}, jobs: map[plan.Key]float64{}, waiting: map[plan.Key]bool{}}
			to[k] = s
		}
		n := float64(w.MS) / 1000
		s.S += n
		s.waiting[plan.Key{Origin: t.From, ID: t.ID}] = true
		if w.ID != 0 {
			// Who tells it leaves out the owner of its own jobs.
			s.projects[w.Project] += n
			s.jobs[plan.Key{Origin: cmp.Or(w.From, t.From, x.Self), ID: w.ID}] += n
		}
	}
}

func (s shares) sorted() []Share {
	r := make([]Share, 0, len(s))
	for _, t := range s {
		if t.Jobs = len(t.waiting); len(t.jobs) > 0 {
			t.Project = most(t.projects, cmp.Compare[string])
			k := most(t.jobs, func(a, b plan.Key) int { return cmp.Or(cmp.Compare(a.Origin, b.Origin), a.ID-b.ID) })
			t.From, t.ID = k.Origin, k.ID
		}
		r = append(r, t.Share)
	}
	slices.SortFunc(r, func(a, b Share) int {
		return cmp.Or(cmp.Compare(b.S, a.S), cmp.Compare(a.Cause, b.Cause), cmp.Compare(a.Reason, b.Reason))
	})
	return r
}

// most is the key with the highest value; between equals, the first one in order.
func most[K comparable](m map[K]float64, order func(a, b K) int) K {
	return slices.MaxFunc(slices.SortedFunc(maps.Keys(m), func(a, b K) int { return order(b, a) }), func(a, b K) int { return cmp.Compare(m[a], m[b]) })
}

// counts sorts from most to least and adds up what goes over the first ones.
func counts(m map[string]int, first int) []Count {
	r := []Count{}
	for k, n := range m {
		r = append(r, Count{k, n})
	}
	slices.SortFunc(r, func(a, b Count) int { return cmp.Or(b.N-a.N, cmp.Compare(a.What, b.What)) })
	if len(r) > first {
		rest := Count{What: Others}
		for _, c := range r[first:] {
			rest.N += c.N
		}
		r = append(r[:first:first], rest)
	}
	return r
}

// goals says whether each one is met. What waits because the queue is stopped does not count.
func (x *Material) goals(ts []Job) []Goal {
	wait := Goal{ID: GoalWait, Limit: waitGoalPct, Jobs: len(ts)}
	room := Goal{ID: GoalRoom, Limit: roomGoalPct, Jobs: len(ts)}
	away := Goal{ID: GoalAway, Limit: awayGoalPct}
	slow, reasons, faults := shares{}, shares{}, map[string]float64{}
	soon, their := 0, 0
	var waited, withRoom time.Duration
	for i := range ts {
		t := &ts[i]
		m := t.Measures
		w := m.Wait(plan.CauseStopped)
		if waited += w; w < waitGoal && !m.Exhausted {
			soon++
		} else {
			x.spread(slow, t, m.Waited, plan.CauseStopped)
		}
		withRoom += total(m.WithRoom)
		x.spread(reasons, t, m.WithRoom, "")
		if x.away(t) {
			away.Jobs++
			if Fault(m.RepeatedFor) {
				their++
				faults[m.RepeatedFor]++
			}
		}
	}
	wait.Pct = percent(float64(soon), float64(len(ts)))
	room.Pct = percent(float64(withRoom), float64(waited))
	away.Pct = percent(float64(their), float64(away.Jobs))
	wait.close(wait.Pct >= wait.Limit, slow.sorted())
	room.close(room.Pct < room.Limit || withRoom < roomGoalLess, reasons.sorted())
	var worst []Share
	if len(faults) > 0 {
		k := most(faults, cmp.Compare[string])
		worst = []Share{{Reason: k, Jobs: int(faults[k])}}
	}
	away.close(away.Pct < away.Limit, worst)
	return []Goal{wait, room, away}
}

func (g *Goal) close(met bool, worst []Share) {
	switch {
	case g.Jobs < FewJobs:
		g.State = TooFew
	case met:
		g.State = Met
	default:
		if g.State = Missed; len(worst) > 0 {
			g.Worst = &worst[0]
		}
	}
}

// Fault says whether a job ended up elsewhere because of the machine it was given to: not
// because of the copy, the network or a check that matched.
func Fault(why string) bool { return why == WorseThere || why == NotLoaded || why == LackedThere }

// Waited is a job that waited for something, and how long for that.
type Waited struct {
	Job
	MS int64
}

// WaitedFor are the jobs that waited because of a cause or, without it, with room and for that
// reason; from the one that waited the most (0005, R-11).
func WaitedFor(ts []Job, cause plan.Cause, room string) (r []Waited) {
	for _, t := range ts {
		if t.Measures == nil {
			continue
		}
		x := Waited{Job: t}
		if cause != "" {
			for _, w := range t.Measures.Waited {
				if w.Cause == cause {
					x.MS += w.MS
				}
			}
		} else {
			for _, w := range t.Measures.WithRoom {
				if w.Reason == room {
					x.MS += w.MS
				}
			}
		}
		if x.MS > 0 {
			r = append(r, x)
		}
	}
	slices.SortStableFunc(r, func(a, b Waited) int { return cmp.Compare(b.MS, a.MS) })
	return r
}
