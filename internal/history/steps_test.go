package history

import (
	"testing"
	"time"

	"trun/internal/plan"
)

// 0011, R-2, R-3 and R-7: which runs say the step of a command, and that of its runner.
func TestRan(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	d, now := open(t), time.Now()
	add := func(command, key string, granted int, lasts time.Duration, used float64, change func(*Job)) *Job {
		t.Helper()
		x := &Job{Project: "acme/web", Fingerprint: command, Runner: "vitest", Kind: "vitest", CoresRequested: 2, QueuedAt: now.Add(-time.Hour), Measures: &Measures{}}
		if err := d.Create(x); err != nil {
			t.Fatal(err)
		}
		x.State, x.Key, x.CoresGranted, x.StartedAt, x.End = "ok", key, granted, now.Add(-time.Hour), now.Add(-time.Hour).Add(lasts)
		x.Measures.CPUMS = int64(used * float64(lasts.Milliseconds()))
		if change != nil {
			change(x)
		}
		if err := d.Save(x); err != nil {
			t.Fatal(err)
		}
		return x
	}
	add("a", "", 2, 5*time.Minute, 2, nil)
	add("a", "mac", 4, 2*time.Minute, 3.9, nil)
	add("a", "", 2, 10*time.Second, 2, nil)
	add("b", "", 4, 3*time.Minute, 3, func(x *Job) { x.State = "failed" })
	for _, no := range []func(*Job){
		func(x *Job) { x.State = "cancelled" }, func(x *Job) { x.State = "timeout" }, func(x *Job) { x.Measures = nil }, func(x *Job) { x.CoresGranted = 1 },
		func(x *Job) { x.StartedAt, x.End = x.StartedAt.AddDate(0, 0, -61), x.End.AddDate(0, 0, -61) },
	} {
		add("a", "", 2, 5*time.Minute, 0.1, no)
	}
	asked := add("a", "", 8, 5*time.Minute, 8, nil)
	if _, err := d.db.Exec(`UPDATE jobs SET cores_requested=8 WHERE id=?`, asked.ID); err != nil { // with --cores 8
		t.Fatal(err)
	}
	a, runner := Of{Project: "acme/web", Fingerprint: "a"}, Of{Project: "acme/web", Runner: "vitest"}
	got := d.Ran(a, 2, now)
	if here, there := got[""], got["mac"]; len(here) != 2 || !here[1].Long || here[0].Long || here[1].Used != 2 || len(there) != 1 || there[0].Cores != 4 {
		t.Errorf("of the command: %+v", got)
	}
	if got := d.Ran(runner, 2, now); len(got[""]) != 2 || got[""][0].Cores != 4 || got[""][1].Cores != 2 || len(got["mac"]) != 1 {
		t.Errorf("of its runner, only the long ones and in order: %+v", got)
	}
	if got := d.Ran(Of{Project: "acme/web"}, 2, now); got != nil {
		t.Errorf("of nothing: %+v", got)
	}

	b := Of{Project: "acme/web", Fingerprint: "b", Runner: "vitest"}
	if n, err := d.Passed(a); n < 4 || err != nil {
		t.Errorf("it passed with 4: %v %v", n, err)
	}
	if n, err := d.Passed(b); n != 0 || err != nil {
		t.Errorf("it never passed: %v %v", n, err)
	}
	if x, err := d.FailedWithFewer(b, 8); err != nil || x == nil || x.CoresGranted != 4 {
		t.Errorf("with 4 it failed: %+v %v", x, err)
	}
	if x, err := d.FailedWithFewer(b, 4); err != nil || x != nil {
		t.Errorf("with fewer than 4 it has not run: %+v %v", x, err)
	}
	if x, err := d.FailedWithFewer(a, 8); err != nil || x != nil {
		t.Errorf("the last one passed: %+v %v", x, err)
	}
	if x, err := d.FailedWithMore(b, 2); err != nil || x == nil || x.CoresGranted != 4 {
		t.Errorf("the one that failed: %+v %v", x, err)
	}
	if x, err := d.FailedWithMore(b, 4); err != nil || x != nil {
		t.Errorf("not with more than 4: %+v %v", x, err)
	}
	if x, err := d.FailedWithMore(a, 2); err != nil || x != nil {
		t.Errorf("the last one with more passed, or it was asked for with --cores: %+v %v", x, err)
	}
	if err := d.Fits(b, "", 2, now); err != nil {
		t.Fatal(err)
	}
	if x, _ := d.FailedWithMore(b, 2); x != nil {
		t.Errorf("it was noted already: %+v", x)
	}
	for _, of := range []Of{{Project: "acme/web", Fingerprint: "b"}, runner} {
		if r := d.Ran(of, 2, now.Add(time.Second))[""]; len(r) == 0 || !r[len(r)-1].Fits || r[len(r)-1].Cores != 2 {
			t.Errorf("%+v: %+v", of, r)
		}
	}
}

// 0011, R-5: what a test uses with some cores is known by the runs that got just those.
func TestExpectedAt(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	d, now := open(t), time.Now()
	for _, r := range [][2]float64{{4, 3.3}, {4, 3.1}, {8, 5}, {2, 2}} {
		x := &Job{Project: "p", Fingerprint: "f", CoresRequested: 2, QueuedAt: now, Measures: &Measures{}}
		if err := d.Create(x); err != nil {
			t.Fatal(err)
		}
		x.State, x.CoresGranted, x.StartedAt, x.End, x.Measures.CPUMS = "ok", int(r[0]), now.Add(-100*time.Second), now, int64(r[1]*100_000)
		if err := d.Save(x); err != nil {
			t.Fatal(err)
		}
	}
	for cores, uses := range map[int]float64{4: 3.3, 8: 0, 2: 0, 6: 0} { // one is not enough
		if n := d.ExpectedAt("p", "f", "", cores, now); n != plan.TenthsOf(uses) {
			t.Errorf("with %d: %s", cores, n)
		}
	}
}
