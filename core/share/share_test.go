package share

import (
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

func at(s float64) time.Time { return t0.Add(time.Duration(s * float64(time.Second))) }

// suite is one of n files with two tests each, collected at 5 s, with four workers.
func suite(n int, k Known) (*Suite, map[string]File) {
	s := New(k, Usual, t0)
	s.Hello(4, nil)
	files := map[string]File{}
	for i := range n {
		files[name(i)] = File{Tests: 2, Digest: "d"}
	}
	s.Collected(Main, files, nil, at(5))
	return s, files
}

func name(i int) string { return fmt.Sprintf("t/test_%02d.py", i) }

func (s *Suite) ran(side Side, file string, hows ...How) {
	for i, h := range hows {
		s.Done(side, Test{Name: fmt.Sprintf("%s::test_%d", file, i), How: h, Lasts: time.Second})
	}
}

func each(d time.Duration, n int) map[string]time.Duration {
	r := map[string]time.Duration{}
	for i := range n {
		r[name(i)] = d
	}
	return r
}

func TestWants(t *testing.T) {
	for what, c := range map[string]struct {
		known   time.Duration // of each file; 0, not known
		of      int           // of how many files it is known
		done    int
		at      float64
		workers int
		why     []string
		wants   bool
	}{
		"by the times of the files":                        {known: 20 * time.Second, of: 40, at: 6, workers: 4, wants: true}, // 200 s
		"too short":                                        {known: 5 * time.Second, of: 40, at: 6, workers: 4},               // 50 s
		"of half of what is left":                          {known: 20 * time.Second, of: 20, at: 6, workers: 4, wants: true},
		"of less than half, and nothing run yet":           {known: 20 * time.Second, of: 19, at: 6, workers: 4},
		"of less than half, at the pace it has":            {known: 20 * time.Second, of: 10, done: 4, at: 15, workers: 4, wants: true}, // 10 s for 4
		"at the pace it has, too short":                    {done: 20, at: 15, workers: 4},
		"it cannot be shared":                              {known: 20 * time.Second, of: 40, at: 6, workers: 4, why: []string{"option cov_source"}},
		"with one worker":                                  {known: 20 * time.Second, of: 40, at: 6, workers: 1},
		"it takes longer to collect than what is worth it": {known: 20 * time.Second, of: 40, at: 100, workers: 4},
	} {
		s := New(Known{Times: each(c.known, c.of)}, Usual, t0)
		s.Hello(c.workers, c.why)
		files := map[string]File{}
		for i := range 40 {
			files[name(i)] = File{Tests: 2, Digest: "d"}
		}
		collected := 5.0
		if c.at == 100 {
			collected = 99
		}
		s.Collected(Main, files, nil, at(collected))
		for i := range c.done {
			s.Claim(Main, name(39-i), at(5))
			s.ran(Main, name(39-i), Passed, Passed)
		}
		if got := s.Wants(at(c.at)); got != c.wants {
			left, ok := s.Left(at(c.at))
			t.Errorf("%s: %v, with %s left (%v)", what, got, left, ok)
		}
	}
}

func TestClaim(t *testing.T) {
	s, files := suite(4, Known{Times: each(10*time.Second, 4)})
	if s.Claim(Helper, name(0), at(6)) {
		t.Error("a helper that has not said what it collected gets a file")
	}
	theirs := map[string]File{name(0): files[name(0)], name(1): {Tests: 2, Digest: "other"}, name(2): files[name(2)], name(3): files[name(3)]}
	s.Joins(2, map[string]time.Duration{name(2): time.Hour}, []string{name(3)})
	s.Collected(Helper, theirs, nil, at(7))
	for i, want := range []bool{true, false, false, false} { // one to spare, another collection, too long, it failed there
		if got := s.Claim(Helper, name(i), at(8)); got != want {
			t.Errorf("the helper asks for %s: %v", name(i), got)
		}
	}
	for i, want := range []bool{false, true, true, true} {
		if got := s.Claim(Main, name(i), at(9)); got != want {
			t.Errorf("the main run asks for %s: %v", name(i), got)
		}
	}
	if !s.Claim(Helper, name(0), at(10)) || s.Claim(Helper, name(1), at(10)) {
		t.Error("a file has to be of the first one that asked")
	}
	if !s.Claim(Main, "t/not_collected.py", at(10)) || s.Claim(Helper, "t/not_collected.py", at(10)) {
		t.Error("what is not known is of the main run")
	}
	s.Lost()
	if s.Claim(Helper, name(0), at(11)) {
		t.Error("one that is over gets no file")
	}
}

// play has the main run do the first two files and the helper the other two.
func play(t *testing.T, k Known, helper [2][]How, f func(*Suite)) *Suite {
	t.Helper()
	s, files := suite(4, k)
	s.Joins(2, nil, nil)
	s.Collected(Helper, files, nil, at(7))
	for i := range 4 {
		side := Main
		if i > 1 {
			side = Helper
		}
		if !s.Claim(side, name(i), at(8)) {
			t.Fatalf("it does not get %s", name(i))
		}
		if side == Main {
			s.ran(side, name(i), Passed, Expected)
		} else {
			s.ran(side, name(i), helper[i-2]...)
		}
	}
	if f != nil {
		f(s)
	}
	s.Over(0)
	return s
}

func TestPending(t *testing.T) {
	fine := []How{Passed, Passed}
	skip := func() string {
		s, _ := suite(1, Known{})
		s.Claim(Helper, name(0), t0)
		s.ran(Helper, name(0), Passed, Skipped)
		return s.files[name(0)].skips(Helper)
	}()
	both := []string{name(2), name(3)}
	for what, c := range map[string]struct {
		known  Known
		helper [2][]How
		then   func(*Suite)
		want   []string
	}{
		"all well":                                   {helper: [2][]How{fine, {Passed, Expected}}},
		"one fails":                                  {helper: [2][]How{fine, {Passed, Failed}}, then: func(s *Suite) { s.Over(1) }, want: []string{name(3)}},
		"one is broken":                              {helper: [2][]How{fine, {Passed, Broken}}, then: func(s *Suite) { s.Over(1) }, want: both},
		"one has no result":                          {helper: [2][]How{fine, {Passed}}, want: []string{name(3)}},
		"it was lost halfway":                        {helper: [2][]How{fine, {Passed}}, then: (*Suite).Lost, want: both},
		"it ends in red with all of them passed":     {helper: [2][]How{fine, fine}, then: func(s *Suite) { s.Over(1) }, want: both},
		"it is killed":                               {helper: [2][]How{fine, fine}, then: func(s *Suite) { s.Over(137) }, want: both},
		"something fails on being torn down":         {helper: [2][]How{fine, fine}, then: (*Suite).Torn, want: both},
		"its code was not the same":                  {helper: [2][]How{fine, fine}, then: (*Suite).Void, want: both},
		"it skips, and nothing is known here":        {helper: [2][]How{fine, {Passed, Skipped}}, want: []string{name(3)}},
		"it skips what is skipped here":              {known: Known{Ran: true, Skips: map[string]string{name(3): skip}}, helper: [2][]How{fine, fine}, want: []string{name(3)}},
		"it skips, and here nothing was":             {known: Known{Ran: true}, helper: [2][]How{fine, {Passed, Skipped}}, want: []string{name(3)}},
		"each one skips another test":                {known: Known{Ran: true, Skips: map[string]string{name(3): skip}}, helper: [2][]How{fine, {Skipped, Passed}}, want: []string{name(3)}},
		"a file of the main run has no result, too":  {helper: [2][]How{fine, fine}, then: func(s *Suite) { delete(s.files[name(0)].results[Main], name(0)+"::test_1") }, want: []string{name(0)}},
		"the main run did not wait for the answer":   {helper: [2][]How{fine, {Passed, Failed}}, then: func(s *Suite) { s.ran(Main, name(3), Passed, Passed) }},
		"it is stopped before tearing down the rest": {helper: [2][]How{fine, fine}, then: (*Suite).Lost, want: both},
	} {
		s := play(t, c.known, c.helper, c.then)
		if got := s.Pending(); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v", what, got)
		}
		if got := s.Complete(); got != (len(c.want) == 0) {
			t.Errorf("%s: complete, %v", what, got)
		}
	}
	// And the same digest on both, when it was skipped the last time in that file.
	s, files := suite(1, Known{Ran: true, Skips: map[string]string{name(0): skip}})
	s.Joins(1, nil, nil)
	s.Collected(Helper, files, nil, t0)
	s.Claim(Helper, name(0), t0)
	s.ran(Helper, name(0), Passed, Skipped)
	s.Over(0)
	if got := s.Pending(); len(got) != 0 {
		t.Errorf("it skips the same ones as here: %v", got)
	}
}

func TestResult(t *testing.T) {
	s := play(t, Known{}, [2][]How{{Passed, Passed}, {Failed, Passed}}, func(s *Suite) { s.Over(1) })
	if p := s.Pending(); !slices.Equal(p, []string{name(3)}) {
		t.Fatal(p)
	}
	if !s.Claim(Again, name(3), at(20)) || s.Claim(Again, name(2), at(20)) {
		t.Error("the repeat only runs what is pending")
	}
	s.ran(Again, name(3), Passed, Passed)
	r := s.Result()
	if want := (Tally{Passed: 4, Skipped: 2}); r.Main != want || r.Helper != (Tally{Passed: 2}) || !s.Complete() {
		t.Errorf("%+v", r)
	}
	if !slices.Equal(r.Repeated, []string{name(3)}) || !slices.Equal(r.Better, r.Repeated) || !r.Skips {
		t.Errorf("%+v", r)
	}
	want := []Learnt{{File: name(0), Took: 2 * time.Second}, {File: name(1), Took: 2 * time.Second}, {File: name(2), Took: 2 * time.Second, Helper: true}, {File: name(3), Took: 2 * time.Second}}
	if !reflect.DeepEqual(r.Learnt, want) {
		t.Errorf("%+v", r.Learnt)
	}
	// If it fails here too, the machine is not to blame.
	s = play(t, Known{}, [2][]How{{Passed, Passed}, {Failed, Passed}}, func(s *Suite) { s.Over(1) })
	s.Pending()
	s.ran(Again, name(3), Failed, Passed)
	if r := s.Result(); len(r.Better) != 0 || r.Main.Failed != 1 {
		t.Errorf("%+v", r)
	}
}

func TestGrace(t *testing.T) {
	s, files := suite(4, Known{Times: map[string]time.Duration{name(0): 2 * time.Second, name(1): 30 * time.Second, name(2): 28 * time.Second}})
	s.Joins(2, map[string]time.Duration{name(2): 34 * time.Second}, nil)
	s.Collected(Helper, files, nil, at(7))
	for i, want := range []time.Duration{10 * time.Second, 30 * time.Second, 34 * time.Second, time.Minute} {
		s.files[name(i)].claimed, s.files[name(i)].owner = true, Helper
		if got := s.Grace(); got != want {
			t.Errorf("with %d in hand it has %s", i+1, got)
		}
		s.ran(Helper, name(i), Passed)
	}
	for i := range 4 {
		s.ran(Helper, name(i), Passed, Passed)
	}
	if got := s.Grace(); got != Usual.Least {
		t.Errorf("with nothing in hand it has %s", got)
	}
	s.Done(Helper, Test{Name: name(0) + "::test_long", How: Passed, Lasts: 10 * time.Minute}) // with 4 workers here
	if got := s.Grace(); got < 150*time.Second || got > 152*time.Second {
		t.Errorf("ending it costs two and a half minutes, and it has %s", got)
	}
}
