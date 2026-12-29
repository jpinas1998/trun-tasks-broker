package simulate

import (
	"slices"
	"sync"
	"testing"
	"time"
)

// played is the whole history with some rules.
type played struct {
	Result
	waits []float64
}

type rules struct {
	mode  string
	byUse bool
}

// games are played at once, and each one only the first time: they take most of the time of these
// tests.
var games = sync.OnceValue(func() map[rules]func() played {
	h, _, err := Load()
	if err != nil {
		panic(err)
	}
	r := map[rules]func() played{}
	for _, x := range []rules{{"repo", false}, {"resource", false}, {"resource", true}, {"worktree", false}, {"worktree", true}} {
		one := sync.OnceValue(func() played {
			is, waits := run(h, x.mode, x.byUse)
			return played{is, waits}
		})
		r[x] = one
		go one()
	}
	return r
})

// 0006, CA-20: with only those that use the same waiting for each other, the wait goes down by
// half or more, the longest one does not grow, and no project with more than 25 jobs waits 2
// minutes more per job.
func TestTheWaitGoesDown(t *testing.T) {
	was, is := games()[rules{"repo", false}](), games()[rules{"resource", false}]()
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
		was, is := games()[rules{mode, false}](), games()[rules{mode, true}]()
		if says(t, was, is); is.WaitS >= was.WaitS {
			t.Errorf("%s: it goes from %.0f to %.0f s", mode, was.WaitS, is.WaitS)
		}
		nobodyPays(t, was, is)
	}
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
