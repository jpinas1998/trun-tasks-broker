package history

import (
	"slices"
	"testing"
	"time"

	"trun/core/plan"
	"trun/core/share"
)

// 0015, R-14 and R-15: what is remembered of the files of a suite, and for how long.
func TestSuites(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	d, now := open(t), time.Now()
	of := Of{Project: "acme/api", Fingerprint: "all"}
	learn := func(when time.Time, of Of, main, helper string, r share.Result) {
		t.Helper()
		if err := d.LearnSuite(Learnt{Of: of, Main: main, Helper: helper, Result: r}, when); err != nil {
			t.Fatal(err)
		}
	}
	known := func(of Of, key string, when time.Time) share.Known {
		t.Helper()
		k, err := d.KnownSuite(of, key, when)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	took := func(file string, s float64, helper bool, skips string) share.Learnt {
		return share.Learnt{File: file, Took: time.Duration(s * float64(time.Second)), Helper: helper, Skips: skips}
	}
	if k := known(of, "a", now); k.Ran || len(k.Times)+len(k.Skips) > 0 {
		t.Errorf("of nothing: %+v", k)
	}
	learn(now.AddDate(0, 0, -61), of, "a", "", share.Result{Skips: true, Learnt: []share.Learnt{took("old.py", 9, false, "x")}})
	if k := known(of, "a", now); k.Ran || len(k.Times) > 0 {
		t.Errorf("of 61 days ago: %+v", k)
	}
	learn(now, of, "a", "", share.Result{Skips: true, Learnt: []share.Learnt{took("x.py", 4, false, "sx"), took("y.py", 6, false, ""), took("only_a.py", 10, false, "")}})
	learn(now, of, "b", "", share.Result{Skips: true, Learnt: []share.Learnt{took("x.py", 2, false, ""), took("y.py", 3, false, ""), took("only_b.py", 1, false, "sb")}})
	a, b := known(of, "a", now), known(of, "b", now)
	if a.Times["x.py"] != 4*time.Second || a.Times["only_b.py"] != 2*time.Second || !a.Ran || len(a.Skips) != 1 || a.Skips["x.py"] != "sx" {
		t.Errorf("on a, half as fast as b: %+v", a)
	}
	if b.Times["only_a.py"] != 5*time.Second || b.Skips["only_b.py"] != "sb" || len(b.Skips) != 1 {
		t.Errorf("on b: %+v", b)
	}
	// Another command has the same times, and its own skips.
	if k := known(Of{Project: "acme/api", Fingerprint: "some"}, "a", now); k.Ran || k.Times["y.py"] != 6*time.Second {
		t.Errorf("of another command: %+v", k)
	}
	if k := known(Of{Project: "acme/web", Fingerprint: "all"}, "a", now); k.Ran || len(k.Times) > 0 {
		t.Errorf("of another project: %+v", k)
	}
	// A shared one: each file on its machine, what is skipped on that of the main run, and what is not
	// given to the helper for a day. If something has no result, nothing is known of what it skips.
	learn(now, of, "a", "b", share.Result{Learnt: []share.Learnt{took("x.py", 5, false, ""), took("y.py", 4, true, "")}, Better: []string{"z.py"}})
	a, b = known(of, "a", now), known(of, "b", now)
	if a.Times["x.py"] != 5*time.Second || a.Times["y.py"] != 6*time.Second || b.Times["y.py"] != 4*time.Second || b.Times["x.py"] != 2*time.Second || a.Skips["x.py"] != "sx" {
		t.Errorf("after a shared one: %+v %+v", a, b)
	}
	for _, x := range []struct {
		project, key string
		after        time.Duration
		want         []string
	}{{"acme/api", "b", 23 * time.Hour, []string{"z.py"}}, {"acme/api", "b", 25 * time.Hour, nil}, {"acme/api", "a", 0, nil}, {"acme/web", "b", 0, nil}} {
		if got, err := d.Banned(x.project, x.key, now.Add(x.after)); err != nil || !slices.Equal(got, x.want) {
			t.Errorf("%+v: %v %v", x, got, err)
		}
	}
}

// 0015, R-13 and CA-19: a job that another machine helped says nothing of how its command is.
func TestHelpedTeachesNothing(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	d, now := open(t), time.Now()
	of := Of{Project: "acme/api", Fingerprint: "all"}
	add := func(state string, lasts time.Duration, granted int, h *Help) *Job {
		t.Helper()
		x := &Job{Project: of.Project, Fingerprint: of.Fingerprint, Runner: "pytest", Kind: "pytest", CoresRequested: 2, QueuedAt: now.Add(-time.Hour), Measures: &Measures{}}
		if err := d.Create(x); err != nil {
			t.Fatal(err)
		}
		x.State, x.CoresGranted, x.StartedAt, x.End, x.Help = state, granted, now.Add(-time.Hour), now.Add(-time.Hour).Add(lasts), h
		x.Measures.CPUMS = lasts.Milliseconds() * int64(granted)
		if err := d.Save(x); err != nil {
			t.Fatal(err)
		}
		return x
	}
	for range 3 {
		add("ok", 10*time.Minute, 2, nil)
	}
	for range 5 { // more than what is looked at
		add("ok", time.Minute, 8, &Help{Key: "b", Machine: "linux-pc", Cores: 4, Main: share.Tally{Passed: 3}, Tests: share.Tally{Passed: 6}})
	}
	x := add("failed", time.Minute, 8, &Help{Key: "b", Machine: "linux-pc", Cores: 4, Main: share.Tally{Passed: 3}, Tests: share.Tally{Passed: 5, Skipped: 1}})
	if lasts, ok := d.Usual(of.Project, of.Fingerprint); !ok || lasts != 10*time.Minute {
		t.Errorf("it usually takes %s", lasts)
	}
	if n, err := d.Passed(of); err != nil || n != 2 {
		t.Errorf("it passed with %d cores, %v", n, err)
	}
	if f, err := d.FailedWithMore(of, 2); err != nil || f != nil {
		t.Errorf("it failed with more: %+v %v", f, err)
	}
	if f, err := d.FailedWithin(of, 8); err != nil || f != nil {
		t.Errorf("it failed within: %+v %v", f, err)
	}
	if r := d.Ran(of, 2, now); len(r[""]) != 3 {
		t.Errorf("%+v", r)
	}
	if e := d.ExpectedAt(of.Project, of.Fingerprint, "pytest", 8, now); e != 0 {
		t.Errorf("it is expected to use %s", e)
	}
	if e, _ := d.Expected(of.Project, of.Fingerprint, "pytest", 2, now); e != plan.Cores(2) {
		t.Errorf("it is expected to use %s", e)
	}
	got, err := d.One(x.ID)
	if err != nil || got.Help == nil || *got.Help != *x.Help {
		t.Errorf("%+v %v", got, err)
	}
	if !d.PassedOn(of.Project, "pytest", "a", true) || d.PassedOn(of.Project, "pytest", "a", false) || d.PassedOn(of.Project, "vitest", "a", true) {
		t.Error("where the runner has passed")
	}
}

// 0015, R-18: the times of the machine that helped go with those of the job.
func TestShift(t *testing.T) {
	now := time.Now()
	x := Job{StartedAt: now, Help: &Help{Began: now.Add(time.Second)}}
	x.Shift(time.Minute)
	if !x.StartedAt.Equal(now.Add(time.Minute)) || !x.Help.Began.Equal(now.Add(61*time.Second)) || !x.QueuedAt.IsZero() || !x.Help.End.IsZero() {
		t.Errorf("%+v, %+v", x, x.Help)
	}
	x.Help = nil
	x.Shift(time.Minute)
}
