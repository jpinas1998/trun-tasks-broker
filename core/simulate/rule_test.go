package simulate

import (
	"slices"
	"sync"
	"testing"
	"time"

	"trun/core/plan"
)

// games are played at once, and each one only the first time: they take most of the time of these
// tests.
var games = sync.OnceValue(func() map[rules]func() played {
	h, _, err := Load()
	if err != nil {
		panic(err)
	}
	r := map[rules]func() played{}
	for _, x := range []rules{{mode: "repo"}, {mode: "resource"}, {mode: "resource", byUse: true}, byDefault, {mode: "worktree"}, {mode: "worktree", byUse: true}} {
		one := sync.OnceValue(func() played { return run(h, x) })
		r[x] = one
		go one()
	}
	return r
})

// 0006, CA-20: with only those that use the same waiting for each other, the wait goes down by
// half or more, the longest one does not grow, and no project with more than 25 jobs waits 2
// minutes more per job.
func TestTheWaitGoesDown(t *testing.T) {
	was, is := games()[rules{mode: "repo"}](), games()[rules{mode: "resource"}]()
	if says(t, was, is); is.WaitS > was.WaitS/2 {
		t.Errorf("it goes from %.0f to %.0f s", was.WaitS, is.WaitS)
	}
	if a, b := slices.Max(was.waits), slices.Max(is.waits); b > a {
		t.Errorf("the longest wait goes from %.0f to %.0f s", a, b)
	}
	nobodyPays(t, was, is)
}

// 0009, CA-8: with each job taking what it is expected to use, by what was known when it was
// launched, the wait goes down, and nobody pays for it.
func TestReservingWhatIsUsed(t *testing.T) {
	for _, mode := range []string{"resource", "worktree"} {
		was, is := games()[rules{mode: mode}](), games()[rules{mode: mode, byUse: true}]()
		if says(t, was, is); is.WaitS >= was.WaitS {
			t.Errorf("%s: it goes from %.0f to %.0f s", mode, was.WaitS, is.WaitS)
		}
		nobodyPays(t, was, is)
	}
}

// 0016, CA-11: with what trun does not know waiting only for cores, the wait goes down by a quarter or
// more, the longest one does not grow, and no project pays for it.
func TestOnlyForCores(t *testing.T) {
	h, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	was, is := run(earlier(h), byDefault), games()[byDefault]()
	if says(t, was, is); is.WaitS > 0.75*was.WaitS {
		t.Errorf("it goes from %.0f to %.0f s", was.WaitS, is.WaitS)
	}
	if a, b := slices.Max(was.waits), slices.Max(is.waits); b > a {
		t.Errorf("the longest wait goes from %.0f to %.0f s", a, b)
	}
	nobodyPays(t, was, is)
}

// earlier is the history with what 0006 made of each command (R-2 and R-4): all that is not a test
// or a check it knew uses what is common, and has its folder for itself.
func earlier(h History) History {
	h.Jobs = slices.Clone(h.Jobs)
	for i := range h.Jobs {
		x := &h.Jobs[i]
		common, whole := true, true
		switch x.Runner {
		case "vitest", "jest", "pytest", "dart", "tsc", "vue-tsc", "eslint":
			common, whole = false, false
		case "flutter":
			common, whole = x.Whole, x.Whole || len(x.Writes) > 0
		case "django", "playwright":
			whole = false
		case "go":
			common = x.Unknown || x.Whole || len(x.Uses) > 0
			whole = common
		}
		if x.Uses, x.Writes, x.Whole, x.Unknown = nil, nil, whole, false; common {
			x.Uses = []string{plan.Common}
		}
	}
	return h
}

func says(t *testing.T, was, is played) {
	t.Helper()
	t.Logf("%s → %s; the 95th percentile, %.0f → %.0f s", time.Duration(was.WaitS*1e9).Round(time.Minute), time.Duration(is.WaitS*1e9).Round(time.Minute), was.P95S, is.P95S)
}

func nobodyPays(t *testing.T, before, after played) {
	t.Helper()
	h, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	type sum struct {
		n       int
		was, is float64
	}
	ps := map[int]sum{}
	for i, x := range h.Jobs {
		s := ps[x.Project]
		ps[x.Project] = sum{s.n + 1, s.was + before.waits[i], s.is + after.waits[i]}
	}
	for p, s := range ps {
		if s.n > 25 && s.is-s.was > 120*float64(s.n) {
			t.Errorf("project %d, with %d jobs, goes from %.0f to %.0f s", p, s.n, s.was, s.is)
		}
	}
}
