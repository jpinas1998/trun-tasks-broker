package simulate

import (
	"testing"
)

// 0015, CA-14: the suites that a second machine helps with are over sooner, and the rest do not wait for it.
func TestSharedSuites(t *testing.T) {
	_, n := schedules(t)
	h, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	with, without := rules{"resource", true, true, true}, rules{"resource", true, true, false}
	was, is := play(h, max(n/2, 1), func(x Job, lasts float64) bool { return x.splits() && lasts > 60 }, without, with)
	suites, sureSuites := change(was, is, 0)
	rest, sureRest := change(was, is, 1)
	t.Logf("%d times: the suites wait and run %.2f h instead of %.2f h (%+.1f %% ± %.1f); the rest wait %.2f h instead of %.2f h (%+.1f %% ± %.1f)",
		len(was), mean(is, 0), mean(was, 0), 100*suites, 100*sureSuites, mean(is, 1), mean(was, 1), 100*rest, 100*sureRest)
	if suites+sureSuites > 0 || rest-sureRest > 0 {
		t.Error("it is not worth it")
	}
}
