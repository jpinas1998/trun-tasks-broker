package history

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"testing"
	"time"

	"trun/internal/plan"
)

func waited(c plan.Cause, d time.Duration) []plan.Wait {
	if d == 0 {
		return nil
	}
	return []plan.Wait{{Cause: c, MS: d.Milliseconds()}}
}

// newJob stores a job that waited and, if it ran, for how long.
func newJob(t *testing.T, d *DB, state string, end time.Time, ran time.Duration, m Measures) *Job {
	t.Helper()
	x := &Job{Project: "acme/api", Repo: "api", Runner: "pytest", CmdOriginal: "pytest -k secret", QueuedAt: end.Add(-ran - m.Wait("")), State: "queued", Measures: &Measures{LocalReason: m.LocalReason}}
	if err := d.Create(x); err != nil {
		t.Fatal(err)
	}
	x.State, x.End, x.Measures, x.CoresGranted, x.Key = state, end, &m, 2, "self"
	if ran > 0 {
		x.StartedAt = end.Add(-ran)
	}
	if err := d.Save(x); err != nil {
		t.Fatal(err)
	}
	return x
}

// CA-1 and CA-10: what leaves the queue is told to the other machines with its wait, and they
// end up with the same figures; also when they had only the digests of the earlier version.
func TestMeasuresOfOthers(t *testing.T) {
	now := time.Now().Truncate(time.Millisecond)
	t.Setenv("TRUN_HOME", t.TempDir())
	a := open(t)
	why := "uses localhost:3000"
	ran := newJob(t, a, "ok", now.Add(-time.Hour), 10*time.Second, Measures{Waited: waited(plan.CauseCores, 3*time.Second), CPUMS: 20_000, RAMMB: 500, LocalReason: &why})
	gone := newJob(t, a, "cancelled", now.Add(-time.Minute), 0, Measures{Waited: []plan.Wait{{Cause: plan.CauseResource, ID: ran.ID, Project: "acme/api", MS: 5000}}})
	if r := a; r.AddUsage([]Usage{{Day: now.Format(Day), OnMS: 1000, BudgetMS: 6000, ReservedMS: 3000, ByTaken: true}}) != nil {
		t.Fatal("usage")
	}
	digests, _ := a.ClosedSince(0, now.AddDate(0, 0, -7), 10)
	if len(digests) != 1 || digests[0].Measures != nil {
		t.Fatalf("a digest does not change: %+v", digests)
	}
	ms, err := a.MeasuredSince(0, now.AddDate(0, 0, -7), 10)
	if err != nil || len(ms) != 2 || ms[1].ID != gone.ID || ms[1].CmdOriginal != "" {
		t.Fatalf("%+v %v", ms, err)
	}
	b, _ := json.Marshal(ms)
	var arrived []Job
	if err := json.Unmarshal(b, &arrived); err != nil {
		t.Fatal(err)
	}
	us, _ := a.UsageOf("", "")
	own, err := a.Summary(now, 7, "self", []Member{{"self", "a"}}, nil)
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("TRUN_HOME", t.TempDir())
	c := open(t)
	if c.Receive("self", digests) != nil || c.MeasuredTurnOf("self") != 0 {
		t.Fatal("the earlier version did not tell the measures")
	}
	for range 2 {
		if err := c.ReceiveMeasures("self", arrived, us); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := c.UsageOf("self", ""); err != nil || !slices.Equal(got, us) || !got[0].ByTaken { // 0009, R-9
		t.Errorf("%+v, and it told %+v: %v", got, us, err)
	}
	if n := c.MeasuredTurnOf("self"); n != gone.Turn {
		t.Errorf("turn %d", n)
	}
	there, err := c.Summary(now, 7, "other", []Member{{"self", "a"}}, nil)
	if x, y := fmt.Sprintf("%+v", own), fmt.Sprintf("%+v", there); err != nil || x != y {
		t.Errorf("%v\n%s\n%s", err, x, y)
	}
	if p := own.Now; p.Jobs != 2 || p.Left != 1 || p.WaitS != 8 || p.Causes[0].Cause != plan.CauseResource || p.Causes[0].ID != ran.ID || p.Causes[0].From != "self" ||
		p.Local != 1 || p.LocalReasons[0].What != why || own.Machines[0].UsedPct != 50 {
		t.Errorf("%+v", own)
	}
	rows, _ := c.Stats(now.AddDate(0, 0, -7))
	if len(rows) != 1 || rows[0].Runs != 1 || rows[0].Left != 1 || rows[0].WaitS != 3 || rows[0].WaitP95S != 5 || *rows[0].UsedHours*3600 != 20 || rows[0].MaxRAMMB != 500 {
		t.Errorf("%+v", rows)
	}
	if ts, _ := c.Finished(Filter{}); len(ts) != 1 {
		t.Errorf("what never started is not in the history: %+v", ts)
	}
	// One that was taken as gone comes back: it stops counting as gone here too.
	gone.State, gone.End = "queued", time.Time{}
	t.Setenv("TRUN_HOME", t.TempDir())
	if err := a.Save(gone); err != nil {
		t.Fatal(err)
	}
	if ms, _ = a.MeasuredSince(c.MeasuredTurnOf("self"), now.AddDate(0, 0, -7), 10); len(ms) != 1 {
		t.Fatalf("%+v", ms)
	}
	if err := c.ReceiveMeasures("self", ms, nil); err != nil {
		t.Fatal(err)
	}
	if s, _ := c.Summary(now, 7, "other", nil, nil); s.Now.Jobs != 1 || s.Now.Left != 0 {
		t.Errorf("%+v", s.Now)
	}
	if err := c.Forget("self"); err != nil {
		t.Fatal(err)
	}
	if s, _ := c.Summary(now, 7, "other", []Member{{"self", "a"}}, nil); s.Now.Jobs != 0 || !s.Machines[0].NotMeasured {
		t.Errorf("%+v", s)
	}
}

// R-3: what trund lost when it died is closed at the last time it was known, and its turn goes
// up again if it comes back.
func TestOrphans(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	d := open(t)
	now := time.Now().Truncate(time.Millisecond)
	add := func() *Job {
		x := &Job{QueuedAt: now.Add(-time.Hour), State: "queued", Measures: &Measures{}}
		if err := d.Create(x); err != nil {
			t.Fatal(err)
		}
		return x
	}
	queued, running, goesOn, repeats := add(), add(), add(), add()
	repeats.StartedAt = now.Add(-50 * time.Minute) // it ran elsewhere and waits to be repeated
	_ = d.Save(repeats)
	repeats.Measures.Waited = waited(plan.CauseCPU, 50*time.Minute-10*time.Second)
	if err := d.SaveWaits([]*Job{repeats}, now.Add(-10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	queued.Measures.Waited = waited(plan.CauseCPU, 40*time.Minute)
	if err := d.SaveWaits([]*Job{queued}, now.Add(-20*time.Minute)); err != nil {
		t.Fatal(err)
	}
	running.State, running.StartedAt = "running", now.Add(-30*time.Minute)
	_ = d.Save(running)
	if n, err := d.Orphans([]int{goesOn.ID}); n != 3 || err != nil {
		t.Fatal(n, err)
	}
	if x, _ := d.One(repeats.ID); x.State != "abandoned" || x.End.Sub(x.StartedAt) != 10*time.Second {
		t.Errorf("%+v", x)
	}
	q, _ := d.One(queued.ID)
	r, _ := d.One(running.ID)
	if q.State != "abandoned" || !q.End.Equal(now.Add(-20*time.Minute)) || q.Measures.Wait("") != 40*time.Minute || q.Turn == 0 {
		t.Errorf("%+v", q)
	}
	if r.State != "cancelled" || r.Bad() || len(r.Journey) != 1 || r.Journey[0].TextLine != TrundStopped || r.Turn <= q.Turn {
		t.Errorf("%+v", r)
	}
	if g, _ := d.One(goesOn.ID); !g.End.IsZero() || g.Turn != 0 {
		t.Errorf("%+v", g)
	}
	before := r.Turn
	r.State, r.End = "running", time.Time{}
	if _ = d.Save(r); r.Turn <= before {
		t.Error("opening it again does not raise the turn")
	}
	before = r.Turn
	r.State, r.End = "ok", now
	if _ = d.Save(r); r.Turn <= before {
		t.Error("closing it does not raise the turn")
	}
}

// days on which a machine was on and gave half of its cores.
func daysOn(now time.Time, ns ...int) (us []Usage) {
	for _, n := range ns {
		us = append(us, Usage{Day: now.AddDate(0, 0, -n).Format(Day), OnMS: 3_600_000, BudgetMS: 7_200_000, ReservedMS: 3_600_000})
	}
	return us
}

func upTo(n int) (r []int) {
	for i := range n {
		r = append(r, i)
	}
	return r
}

func material(now time.Time, n int, f func(i int, t *Job)) Material {
	x := Material{Now: now, Days: 7, Self: "a", Since: now.AddDate(0, 0, -20), Members: []Member{{"a", "mac"}}, Usage: map[string][]Usage{"a": daysOn(now, upTo(14)...)}}
	for i := range n {
		t := Job{ID: i + 1, Key: "a", State: "ok", StartedAt: now.Add(-2 * time.Minute), End: now.Add(-time.Minute), Measures: &Measures{}}
		f(i, &t)
		x.Jobs = append(x.Jobs, t)
	}
	return x
}

// CA-11: the figures are the ones worked out by hand.
func TestSummary(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.Local)
	x := material(now, 100, func(i int, t *Job) { // 1 to 100 s, half and half
		d := time.Duration(i+1) * time.Second
		if t.Measures.Waited = waited(plan.CauseCPU, d); i%2 == 0 {
			t.Measures.Waited = []plan.Wait{{Cause: plan.CauseResource, ID: 7, Project: "p", MS: d.Milliseconds()}}
		}
	})
	s := Summarise(x)
	p := s.Now
	if p.Jobs != 100 || p.WaitP50S != 50 || p.WaitP95S != 95 || p.WaitMaxS != 100 || p.WaitS != 5050 || len(p.Causes) != 2 {
		t.Errorf("%+v", p)
	}
	if c := p.Causes; c[0].Cause != plan.CauseCPU || c[0].S != 2550 || c[0].Jobs != 50 || c[0].ID != 0 || c[1].S != 2500 || c[1].ID != 7 || c[1].From != "a" || c[1].Project != "p" {
		t.Errorf("%+v", c)
	}
	if s.Before == nil || s.Before.Jobs != 0 {
		t.Errorf("with everything known it is compared: %+v", s.Before)
	}
	if m := s.Machines[0]; m.OnH != 7 || m.UsedPct != 50 || *m.BeforePct != 50 || m.MissingDays != nil {
		t.Errorf("%+v", m)
	}
	// Some days are counted by what was granted and others by what was taken: the wait is compared, and
	// what is reserved is not (0009, CA-13).
	for i := range 3 {
		x.Usage["a"][i].ByTaken = true
	}
	if s := Summarise(x); s.Before == nil || s.Machines[0].BeforePct != nil || s.Machines[0].ReservedSince != "2026-12-26" {
		t.Errorf("%+v", s.Machines)
	}
	last := x.Usage["a"][13] // also if there is nothing to compare with yet: what is shown is a mixture
	x.Usage["a"] = x.Usage["a"][:13]
	if s := Summarise(x); s.Machines[0].BeforePct != nil || s.Machines[0].ReservedSince != "2026-12-26" {
		t.Errorf("without the days before: %+v", s.Machines)
	}
	x.Usage["a"] = append(x.Usage["a"], last)
	for i := range x.Usage["a"] { // all of them alike again
		x.Usage["a"][i].ByTaken = true
	}
	if s := Summarise(x); s.Machines[0].BeforePct == nil || s.Machines[0].ReservedSince != "" {
		t.Errorf("%+v", s.Machines)
	}
	// Off for a day: it is known, with zeros, and compared.
	x.Usage["a"][3] = Usage{Day: x.Usage["a"][3].Day}
	if s := Summarise(x); s.Before == nil || s.Machines[0].OnH != 6 || s.Machines[0].BeforePct == nil {
		t.Errorf("%+v", s.Machines)
	}
	// Its data has not arrived: it is said, and neither its use nor the totals are compared.
	x.Usage["a"] = daysOn(now, slices.Delete(upTo(14), 3, 4)...)
	if s := Summarise(x); s.Before != nil || s.Machines[0].BeforePct != nil || fmt.Sprint(s.Machines[0].MissingDays) != "[2026-12-25]" {
		t.Errorf("%+v", s.Machines)
	}
	// The same if what is missing is of the days before.
	x.Usage["a"] = daysOn(now, slices.Delete(upTo(14), 9, 10)...)
	if s := Summarise(x); s.Before != nil || fmt.Sprint(s.Machines[0].MissingDays) != "[2026-12-19]" {
		t.Errorf("%+v", s.Machines)
	}
	// Just after midnight what the others did today has not been told yet, and that is normal.
	y := x
	y.Now = time.Date(2026, 12, 28, 0, 5, 0, 0, time.Local)
	y.Usage = map[string][]Usage{"a": daysOn(now, upTo(14)[1:]...)}
	if s := Summarise(y); s.Before == nil || s.Machines[0].MissingDays != nil {
		t.Errorf("%+v", s.Machines)
	}
	y.Now = now // at midday it is not
	if s := Summarise(y); s.Before != nil || fmt.Sprint(s.Machines[0].MissingDays) != "[2026-12-28]" {
		t.Errorf("%+v", s.Machines)
	}
	// A machine that has just been linked was not there in the days before.
	y = x
	y.Members, y.Usage = append(y.Members, Member{"b", "nuc"}), map[string][]Usage{"a": daysOn(now, upTo(14)...), "b": daysOn(now, 0, 1, 2)}
	if s := Summarise(y); s.Before != nil || s.Machines[1].MissingDays != nil || s.Machines[1].OnH != 3 {
		t.Errorf("%+v", s.Machines)
	}
	// Measured for less than two periods: there is nothing to compare with.
	x.Usage["a"], x.Since = daysOn(now, upTo(14)...), now.AddDate(0, 0, -10)
	if s := Summarise(x); s.Before != nil {
		t.Errorf("%+v", s.Before)
	}
	if s := Summarise(Material{Now: now, Days: 7}); s.Now.Jobs != 0 || s.Goals[0].State != TooFew {
		t.Errorf("%+v", s)
	}
	ran, gave := x.Jobs[0], x.Jobs[1] // one of ours away and one from another machine that ran here
	ran.Key, gave.From, gave.Key = "b", "b", "a"
	x.Jobs = []Job{ran, gave}
	if s := Summarise(x); s.Now.Away != 2 {
		t.Errorf("%d away", s.Now.Away)
	}
}

// CA-12 and CA-13: when each goal is met.
func TestGoals(t *testing.T) {
	now := time.Now()
	leaves := func(j *Job, why string) { j.Key, j.Measures.RepeatedFor = "b", why }
	for _, c := range []struct {
		name   string
		n      int
		f      func(i int, t *Job)
		states [3]string
		worst  string
	}{
		{"nobody waits", 50, func(int, *Job) {}, [3]string{Met, Met, TooFew}, ""},
		{"49 jobs", 49, func(_ int, t *Job) { t.Measures.Waited = waited(plan.CauseCPU, time.Hour) }, [3]string{TooFew, TooFew, TooFew}, ""},
		{"10 of 100 cancelled after 20 minutes", 100, func(i int, t *Job) {
			if i < 10 {
				t.State, t.StartedAt = "cancelled", time.Time{}
				t.Measures.Waited = []plan.Wait{{Cause: plan.CauseResource, From: "a", ID: 3, Project: "p", MS: 1_200_000}}
			}
		}, [3]string{Missed, Met, TooFew}, "resource"},
		{"10 of 100 use up 30 s of --max-wait", 100, func(i int, t *Job) {
			if i < 10 {
				t.State, t.StartedAt, t.Measures.Exhausted = "abandoned", time.Time{}, true
				t.Measures.Waited = waited(plan.CauseCores, 30*time.Second)
			}
		}, [3]string{Missed, Met, TooFew}, "cores"},
		{"the queue was stopped", 100, func(_ int, t *Job) { t.Measures.Waited = waited(plan.CauseStopped, time.Hour) }, [3]string{Met, Met, TooFew}, ""},
		{"50 at once only wait for the pause", 50, func(i int, t *Job) { t.Measures.Waited = waited(plan.CausePause, time.Duration(i)*time.Second) }, [3]string{Met, Met, TooFew}, ""},
		{"30 minutes of 60 with room", 60, func(_ int, t *Job) {
			t.Measures.Waited, t.Measures.WithRoom = waited(plan.CauseCPU, time.Minute-time.Millisecond), []plan.Wait{{Reason: "r", MS: 30_000}}
		}, [3]string{Met, Missed, TooFew}, "r"},
		{"40 of 2000 wait 20 minutes with another one free", 2000, func(i int, t *Job) {
			if i < 40 {
				t.Measures.Waited, t.Measures.WithRoom = waited(plan.CauseCores, 20*time.Minute), []plan.Wait{{Reason: "r", MS: 1_200_000}}
			}
		}, [3]string{Met, Missed, TooFew}, "r"},
		{"6 of 100 end up here because something is missing there", 100, func(i int, t *Job) {
			if leaves(t, ""); i < 6 {
				t.Key, t.Measures.RepeatedFor = "a", LackedThere
			}
		}, [3]string{Met, Met, Missed}, LackedThere},
		{"6 of 100 are cut off", 100, func(i int, t *Job) {
			if leaves(t, ""); i < 6 {
				leaves(t, CutOff)
			}
		}, [3]string{Met, Met, Met}, ""},
	} {
		x := material(now, c.n, c.f)
		check := func(how string, x Material) {
			t.Helper()
			if w := Summarise(x).Goals[0].Worst; c.worst == "resource" && (w == nil || w.ID != 3 || w.From != "a" || w.Project != "p") {
				t.Errorf("%s, %s: the job is %+v", c.name, how, w)
			}
			gs, worst := Summarise(x).Goals, ""
			for i, g := range gs {
				if g.State != c.states[i] {
					t.Errorf("%s, %s: %s is %s (%.1f %%)", c.name, how, g.ID, g.State, g.Pct)
				}
				if g.Worst != nil {
					worst += string(g.Worst.Cause) + g.Worst.Reason
				}
			}
			if worst != c.worst {
				t.Errorf("%s, %s: because of %q", c.name, how, worst)
			}
		}
		check("done", x)
		y := x // the same ones while they are still in the queue
		y.Jobs = nil
		for _, j := range x.Jobs {
			if j.StartedAt.IsZero() && !j.Measures.Exhausted {
				j.End, j.State = time.Time{}, "queued"
				if j.ID%2 == 0 { // half of them, launched on the other one
					j.From = "b"
				}
				y.Queued = append(y.Queued, j)
			} else {
				y.Jobs = append(y.Jobs, j)
			}
		}
		check("queued", y)
	}
}

// R-8: the three most common reasons for --local, and the rest together.
func TestLocalReasons(t *testing.T) {
	rs := []string{"a", "a", "a", "b", "b", "c", "c", "d", "e", ""}
	x := material(time.Now(), len(rs), func(i int, t *Job) { t.Measures.LocalReason = &rs[i] })
	if p := Summarise(x).Now; p.Local != 10 || fmt.Sprint(p.LocalReasons) != "[{a 3} {b 2} {c 2} {others 3}]" {
		t.Errorf("%+v", p)
	}
}

// R-8: the days a machine was off are zeros; before its first one it was not measured.
func TestUsage(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	d := open(t)
	now := time.Date(2026, 3, 30, 1, 0, 0, 0, time.Local) // with a change of the clock in between
	fill := func(at time.Time) []Usage {
		if err := d.FillUsage(at); err != nil {
			t.Fatal(err)
		}
		us, err := d.UsageOf("", "")
		if err != nil {
			t.Fatal(err)
		}
		return us
	}
	if us := fill(now.AddDate(0, 0, -4)); len(us) != 1 {
		t.Fatalf("%+v", us)
	}
	for range 2 {
		if err := d.AddUsage([]Usage{{Day: now.AddDate(0, 0, -4).Format(Day), OnMS: 10, BudgetMS: 20, ReservedMS: 5}}); err != nil {
			t.Fatal(err)
		}
	}
	us := fill(now)
	if len(us) != 5 || us[0].OnMS != 20 || us[0].BudgetMS != 40 || us[0].ReservedMS != 10 || us[4].Day != "2026-03-30" || us[2] != (Usage{Day: "2026-03-28", ByTaken: true}) {
		t.Errorf("%+v", us)
	}
	if us := fill(now); len(us) != 5 {
		t.Errorf("twice: %+v", us)
	}
	if us := fill(now.AddDate(1, 0, 0)); len(us) != 5+MeasuredDays+1 {
		t.Errorf("a year later: %d", len(us))
	}
}

func TestQuantile(t *testing.T) {
	if quantile(nil, 0.5) != 0 || quantile([]time.Duration{7}, 0.95) != 7 || math.IsNaN(percent(0, 0)) {
		t.Error("the edges")
	}
}

// R-11: the jobs that waited because of something, whoever launched them, from the one that did the
// most; and only with what they waited for that.
func TestWaitedFor(t *testing.T) {
	job := func(id int, from string, room string, ws ...plan.Wait) Job {
		x := Job{ID: id, From: from, Measures: &Measures{Waited: ws}}
		if room != "" {
			x.Measures.WithRoom = []plan.Wait{{Reason: room, MS: 5}}
		}
		return x
	}
	ts := []Job{
		job(1, "", "", plan.Wait{Cause: plan.CauseResource, ID: 7, MS: 100}, plan.Wait{Cause: plan.CauseResource, ID: 8, MS: 50}, plan.Wait{Cause: plan.CauseCPU, MS: 9000}),
		job(1, "b", "it is low on disk", plan.Wait{Cause: plan.CauseResource, ID: 7, MS: 200}),
		job(2, "", "", plan.Wait{Cause: plan.CauseCPU, MS: 1}),
		{ID: 3},
	}
	says := func(r []Waited) (s string) {
		for _, x := range r {
			s += fmt.Sprintf("%s%d:%d ", x.From, x.ID, x.MS)
		}
		return s
	}
	for want, r := range map[string][]Waited{
		"b1:200 1:150 ": WaitedFor(ts, plan.CauseResource, ""),
		"1:9000 2:1 ":   WaitedFor(ts, plan.CauseCPU, ""),
		"b1:5 ":         WaitedFor(ts, "", "it is low on disk"),
		"":              WaitedFor(ts, "", "another one"),
	} {
		if s := says(r); s != want {
			t.Errorf("%q instead of %q", s, want)
		}
	}
}
