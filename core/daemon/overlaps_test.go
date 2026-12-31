package daemon

import (
	"slices"
	"testing"
	"time"

	"trun/core/plan"
	"trun/core/repo"
)

func blank(t *testing.T) *knowledge {
	t.Setenv("TRUN_HOME", t.TempDir())
	return readKnown()
}

// CA-8 (0006): a day apart the first time, and 30 if they clash again; each with its .trun.toml,
// and from all the ones it overlapped with.
func TestKeptApart(t *testing.T) {
	s, now := blank(t), time.Now()
	o := &Overlap{Project: "web", Kind: "pytest", With: []Met{{Kind: "jest"}, {Kind: "pytest", Toml: "x"}, {Kind: "tsc", Types: true}}}
	clash := Together{How: Clashed, Sign: "a port in use"}
	s.noteTogether(o, clash, now)
	of := func(now time.Time) (r []plan.Pair) { return apartOnes(s.keptApart(now)) }
	want := []plan.Pair{plan.PairOf("web", "pytest", "", "jest", ""), plan.PairOf("web", "pytest", "", "pytest", "x")}
	if got := of(now.Add(23 * time.Hour)); !slices.Equal(got, want) {
		t.Errorf("the first day: %v", got)
	}
	if got := of(now.Add(25 * time.Hour)); len(got) != 0 {
		t.Errorf("after a day: %v", got)
	}
	again := now.Add(48 * time.Hour)
	o.When = again
	s.noteTogether(o, clash, again.Add(time.Minute))
	if got := of(again.Add(29 * 24 * time.Hour)); !slices.Equal(got, want) {
		t.Errorf("the second time, 30 days: %v", got)
	}
	s.forgetPairs(again.Add(31 * 24 * time.Hour))
	if len(s.Pairs) != 0 {
		t.Errorf("then it is forgotten: %+v", s.Pairs[0])
	}
	// Several of the same runner around it, and the other one that tells the same clash, are one.
	three := &Overlap{Project: "web", Kind: "vitest", When: now, With: []Met{{Kind: "vitest", ID: 1}, {Kind: "vitest", ID: 2}}}
	s.noteTogether(three, clash, now.Add(time.Minute))
	s.noteTogether(three, clash, now.Add(2*time.Minute))
	if got := of(now.Add(25 * time.Hour)); len(got) != 0 {
		t.Errorf("a single clash, more than a day: %v", got)
	}
	s.noteTogether(o, clash, now)
	s.tryIt("web")
	if len(of(now)) != 0 {
		t.Error("\"Try again\" lets them overlap")
	}
}

// CA-10 and CA-11 (0006): three times in a row without clashing prove a pair, for 30 days.
func TestProvenPair(t *testing.T) {
	s, now := blank(t), time.Now()
	o := &Overlap{Project: "web", Kind: "pytest", With: []Met{{Kind: "vitest"}}}
	proven := func(now time.Time) bool {
		p := s.pair(o.pairWith(o.With[0]))
		return p != nil && p.proven(now)
	}
	s.noteTogether(o, Together{How: WentWell}, now)
	if len(s.Pairs) != 0 {
		t.Error("the other one has not ended yet: it says nothing")
	}
	o.With[0].Fine = true
	for i, how := range []string{WentWell, Same, Flaky, WentWell, Same} {
		if s.noteTogether(o, Together{How: how}, now); proven(now) {
			t.Fatalf("proven after %d", i+1)
		}
	}
	if s.noteTogether(o, Together{How: WentWell}, now); !proven(now) || proven(now.Add(pairTTL)) {
		t.Error("the third time in a row it is proven, for 30 days")
	}
	many := &Overlap{Project: "api", Kind: "pytest", With: []Met{{Kind: "pytest", ID: 1}, {Kind: "pytest", ID: 2}, {Kind: "pytest", ID: 3}}}
	if s.noteTogether(many, Together{How: Same}, now); s.pair(many.pairWith(many.With[0])).Streak != 1 {
		t.Error("one run counts once, however many it had around")
	}
	if s.noteTogether(o, Together{How: Flaky}, now); proven(now) || len(s.keptApart(now)) != 0 {
		t.Error("a flaky one starts the count again, and does not keep them apart")
	}
}

// CA-9 (0006): a sign that also comes out when alone does not count for that command.
func TestMutedSign(t *testing.T) {
	s, now := blank(t), time.Now()
	o := &Overlap{Project: "web", Command: "f1", Kind: "pytest", With: []Met{{Kind: "vitest"}}}
	s.noteTogether(o, Together{How: Same, Mute: []string{"a port in use"}}, now)
	for _, c := range []struct {
		command string
		when    time.Time
		want    int
	}{{"f1", now, 1}, {"f2", now, 0}, {"f1", now.Add(pairTTL), 0}} {
		if got := s.muted("web", c.command, c.when); len(got) != c.want {
			t.Errorf("%s: %v", c.command, got)
		}
	}
}

// CA-15 (0006): it does not wait to be alone if one of those running usually needs longer.
func TestNoGap(t *testing.T) {
	m := &plan.Machine{Key: "b", Guests: []*plan.Job{
		{Origin: "c", ID: 1, Project: "web", Kind: "gate", Usual: 30 * time.Minute, Started: time.Now().Add(-10 * time.Minute)},
		{Origin: "c", ID: 2, Project: "other", Usual: time.Hour, Started: time.Now()},
	}}
	d := &Daemon{}
	job := &plan.Job{ID: 7, Project: "web"}
	if d.noGap(job, m, false) == "" {
		t.Error("20 minutes are left")
	}
	m.Guests[0].Started = time.Now().Add(-26 * time.Minute)
	if d.noGap(job, m, false) == "" { // 0014, R-12
		t.Error("4 minutes are left")
	}
	m.Guests[0].Started = time.Now().Add(-28 * time.Minute)
	if s := d.noGap(job, m, false); s != "" {
		t.Errorf("2 minutes are left: %s", s)
	}
	m.Guests[0].Started, m.Guests[0].Folder, job.Folder = time.Now(), "other", "mine" // 0016, R-5: a check only waits for its folder
	if s := d.noGap(job, m, true); s != "" {
		t.Errorf("it is in another folder: %s", s)
	}
	if m.Guests[0].Folder = "mine"; d.noGap(job, m, true) == "" {
		t.Error("it is in its folder")
	}
	m.Guests[0].Usual, m.Guests[0].Started = 0, time.Now()
	if s := d.noGap(job, m, false); s != "" {
		t.Errorf("it is not known: %s", s)
	}
}

// 0006, R-7: who overlapped with whom, from both sides, also after a restart and when it runs a
// second time.
func TestWhoOverlapped(t *testing.T) {
	d := serving(t)
	d.knowledge, d.overlaps, d.names = readKnown(), readOverlaps(), repo.ReadNames()
	job := func(id int, project, kind string) *plan.Job {
		return &plan.Job{ID: id, Project: project, Kind: kind, Requested: 1}
	}
	gets := func(j *plan.Job) {
		d.plan.Adopt(j, d.local)
		d.getsIn(j, false)
	}
	gets(job(1, "web", "pytest"))
	gets(job(2, "web", "vitest"))
	gets(job(3, "api", "go"))
	d.overlaps = readOverlaps()
	for id, want := range map[int]int{1: 2, 2: 1} {
		o := d.overlapOf("", id)
		if len(o.With) != 1 || o.With[0].ID != want || !o.Others || o.With[0].Proven {
			t.Errorf("#%d: %+v", id, o)
		}
	}
	was := d.overlaps["/2"].When
	d.getsIn(&plan.Job{ID: 2, Project: "web", Kind: "vitest"}, true)
	if o := d.overlaps["/2"]; was.IsZero() || !o.When.Equal(was) {
		t.Errorf("one that is taken back is the same run: from %s to %s", was, o.When)
	}
	d.nameIt("web", "github.com/acme/web", time.Now())
	d.nameIt("web", "web", time.Now()) // another one, without an origin
	if ns := d.names.Of("web"); len(ns) != 2 {
		t.Errorf("two projects are called web: %v", ns)
	}
	d.getsIn(&plan.Job{ID: 2, Project: "web", Kind: "vitest"}, false) // still next to #1
	d.overlaps["/9"] = &Overlap{When: time.Now().Add(-2 * keepOverlaps)}
	d.getsIn(job(5, "alone", "go"), false)
	if d.overlaps["/9"] != nil {
		t.Error("what no longer matters is still in memory")
	}
	d.together(Together{ID: 2, How: Clashed, Sign: "a port in use", Before: true})
	if len(d.knowledge.keptApart(time.Now())) != 1 {
		t.Error("what is learnt is about the run before")
	}
}
