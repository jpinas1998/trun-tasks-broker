package simulate

import (
	"slices"
	"testing"
	"time"
)

// 0006, CA-20: with only those that use the same waiting for each other, the wait goes down by
// half or more, the longest one does not grow, and no project with more than 25 jobs waits 2
// minutes more per job.
func TestTheWaitGoesDown(t *testing.T) {
	h, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	was, before := run(h, "repo")
	is, after := run(h, "resource")
	t.Logf("%s → %s; the 95th percentile, %.0f → %.0f s", time.Duration(was.WaitS*1e9).Round(time.Minute), time.Duration(is.WaitS*1e9).Round(time.Minute), was.P95S, is.P95S)
	if is.WaitS > was.WaitS/2 {
		t.Errorf("it goes from %.0f to %.0f s", was.WaitS, is.WaitS)
	}
	if a, b := slices.Max(before), slices.Max(after); b > a {
		t.Errorf("the longest wait goes from %.0f to %.0f s", a, b)
	}
	type sum struct {
		n       int
		was, is float64
	}
	ps := map[int]sum{}
	for i, x := range h.Jobs {
		s := ps[x.Project]
		ps[x.Project] = sum{s.n + 1, s.was + before[i], s.is + after[i]}
	}
	for p, s := range ps {
		if s.n > 25 && s.is-s.was > 120*float64(s.n) {
			t.Errorf("project %d, with %d jobs, goes from %.0f to %.0f s", p, s.n, s.was, s.is)
		}
	}
}
