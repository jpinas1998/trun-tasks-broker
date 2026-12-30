package suite

import (
	"context"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"trun/core/share"
)

var limits = share.Limits{Worth: 200 * time.Millisecond, Hands: 300 * time.Millisecond, Least: 50 * time.Millisecond}

// played is a suite of n files with two tests each, with its two runs linked as whoever launches them does.
type played struct {
	*Main
	h      *Helper
	files  map[string]share.File
	wants  atomic.Int32
	stops  atomic.Int32
	onStop func()
}

func play(t *testing.T, n int) *played {
	t.Helper()
	p := &played{files: map[string]share.File{}}
	for i := range n {
		p.files[name(i)] = share.File{Tests: 2, Digest: "d"}
	}
	var err error
	if p.h, err = NewHelper(Order{}, func(x Message) { p.Main.Hear(x) }); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.h.Close)
	p.Main, err = NewMain(Order{Limits: limits}, func(x Message) {
		switch x.T {
		case Wants:
			p.wants.Add(1)
		case Stop:
			p.stops.Add(1)
			if p.onStop != nil {
				p.onStop()
			}
		default:
			p.h.Hear(x)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Main.Close)
	p.Main.Hello(2, nil)
	p.Main.Collected(p.files, nil)
	return p
}

func name(i int) string { return fmt.Sprintf("t/test_%02d.py", i) }

// joins, and says what it has collected.
func (p *played) joins(files map[string]share.File) {
	p.Hear(Message{T: Joins, Workers: 2})
	p.h.Collected(files, nil)
}

type run interface {
	Claim(string) bool
	Done(share.Test)
}

// runs a file, if it is given it.
func runs(r run, file string, how share.How) bool {
	if !r.Claim(file) {
		return false
	}
	r.Done(share.Test{Name: file + "::test_a", How: share.Passed})
	r.Done(share.Test{Name: file + "::test_b", How: how})
	return true
}

func none() bool { return false }

func (p *played) again(t *testing.T, code int, want ...string) func() int {
	return func() int {
		t.Helper()
		var did []string
		how := map[bool]share.How{true: share.Failed, false: share.Passed}[code == 1]
		for _, f := range p.order() {
			if runs(p.Main, f, how) {
				did = append(did, f)
			}
		}
		if !slices.Equal(did, want) {
			t.Errorf("the repeat runs %v, and not %v", did, want)
		}
		return code
	}
}

func (p *played) order() (ns []string) {
	for i := range p.files {
		ns = append(ns, i)
	}
	slices.Sort(ns)
	return ns
}

func never(t *testing.T) func() int {
	return func() int {
		t.Error("something is repeated")
		return 0
	}
}

func TestShared(t *testing.T) {
	p := play(t, 4)
	runs(p.Main, name(0), share.Passed)
	p.joins(p.files)
	if runs(p.h, name(0), share.Passed) {
		t.Error("the helper is given a file of the main run")
	}
	runs(p.h, name(1), share.Passed)
	if runs(p.Main, name(1), share.Passed) {
		t.Error("the main run is given a file of the helper")
	}
	runs(p.Main, name(2), share.Passed)
	runs(p.h, name(3), share.Expected)
	p.h.Over(0)
	o := p.End(context.Background(), 0, none, never(t))
	if o.Code != 0 || !o.Helped || o.Unproven || o.Result.Main != (share.Tally{Passed: 4}) || o.Result.Helper != (share.Tally{Passed: 3, Skipped: 1}) || len(o.Result.Learnt) != 4 {
		t.Errorf("%+v", o)
	}
}

func TestAsks(t *testing.T) {
	p := play(t, 40)
	runs(p.Main, name(0), share.Passed)
	time.Sleep(300 * time.Millisecond)
	if p.wants.Load() == 0 {
		t.Error("nobody is asked for")
	}
	p.joins(p.files)
	time.Sleep(20 * time.Millisecond)
	n := p.wants.Load()
	time.Sleep(200 * time.Millisecond)
	if p.wants.Load() != n {
		t.Error("it asks for another one")
	}
}

// R-10 to R-12: what is repeated, and with which code it ends.
func TestRepeats(t *testing.T) {
	for what, c := range map[string]struct {
		helper        share.How
		over, code    int
		changed       bool
		again         int
		repeats       string
		files         []int
		want          int
		better        bool
		helped, holds bool
	}{
		"it failed on the helper":                     {helper: share.Failed, over: 1, repeats: Pending, files: []int{1}, better: true, helped: true},
		"and here too":                                {helper: share.Failed, over: 1, again: 1, repeats: Pending, files: []int{1}, want: 1, helped: true},
		"the main run is in red":                      {helper: share.Failed, over: 1, code: 1, repeats: Pending, files: []int{1}, want: 1, better: true, helped: true},
		"in red, and the code has changed":            {helper: share.Failed, over: 1, code: 1, changed: true, want: 1, helped: true},
		"the code has changed":                        {helper: share.Failed, over: 1, changed: true, again: 3, repeats: Everything, files: []int{0, 1}, want: 3},
		"the code has changed and nothing is pending": {helper: share.Passed, changed: true, helped: true},
		"it ended in red with everything passed":      {helper: share.Passed, over: 1, repeats: Pending, files: []int{1}, helped: true},
	} {
		t.Run(what, func(t *testing.T) {
			p := play(t, 2)
			runs(p.Main, name(0), share.Passed)
			p.joins(p.files)
			runs(p.h, name(1), c.helper)
			p.h.Over(c.over)
			var want []string
			for _, i := range c.files {
				want = append(want, name(i))
			}
			again := p.again(t, c.again, want...)
			if c.repeats == "" {
				again = never(t)
			} else if c.repeats == Everything {
				was := again
				again = func() int {
					p.Main.Hello(2, nil)
					p.Main.Collected(p.files, nil)
					return was()
				}
			}
			o := p.End(context.Background(), c.code, func() bool { return c.changed }, again)
			if o.Code != c.want || o.Repeats != c.repeats || o.Helped != c.helped || o.Unproven || (len(o.Result.Better) == 1) != c.better {
				t.Errorf("%+v", o)
			}
		})
	}
}

// R-10, R-11 and CA-17: the helper is given a time to end what it has in hand. Then it is ended, and as nobody
// knows what it would have said on tearing down, all it did is repeated.
func TestHangs(t *testing.T) {
	p := play(t, 3)
	runs(p.Main, name(0), share.Passed)
	p.joins(p.files)
	runs(p.h, name(1), share.Passed)
	p.h.Claim(name(2))
	p.h.Done(share.Test{Name: name(2) + "::test_a", How: share.Passed})
	time.Sleep(20 * time.Millisecond)
	p.onStop = func() { p.Hear(Message{T: Lost}) }
	t0 := time.Now()
	o := p.End(context.Background(), 0, none, p.again(t, 0, name(1), name(2)))
	if d := time.Since(t0); d < limits.Hands || d > limits.Hands+2*time.Second {
		t.Errorf("it is given %s", d)
	}
	if o.Code != 0 || p.stops.Load() != 1 || o.Result.Main.Passed != 6 || o.Result.Helper.Passed != 0 {
		t.Errorf("%+v", o)
	}
}

// R-13: a main run that was cut off ends the helper, and nothing is waited for nor repeated.
func TestCutOff(t *testing.T) {
	p := play(t, 3)
	runs(p.Main, name(0), share.Passed)
	p.joins(p.files)
	runs(p.h, name(1), share.Passed)
	p.h.Claim(name(2))
	t0 := time.Now()
	o := p.End(context.Background(), 2, none, never(t))
	time.Sleep(20 * time.Millisecond)
	if d := time.Since(t0); d > limits.Hands || o.Code != 2 || !o.Took || o.Helped || o.Unproven || p.stops.Load() != 1 {
		t.Errorf("in %s, %d stops: %+v", d, p.stops.Load(), o)
	}
}

// R-9: with other code, nothing of what the helper did counts.
func TestVoid(t *testing.T) {
	p := play(t, 2)
	runs(p.Main, name(0), share.Passed)
	p.joins(p.files)
	runs(p.h, name(1), share.Passed)
	p.h.empty()
	p.Hear(Message{T: Void})
	p.h.Over(0)
	if o := p.End(context.Background(), 0, none, p.again(t, 0, name(1))); o.Code != 0 || o.Result.Helper.Passed != 0 || o.Result.Main.Passed != 4 {
		t.Errorf("%+v", o)
	}
}

// R-10: a reason not to share that only the helper has, and that comes after what it collected.
func TestLateReason(t *testing.T) {
	p := play(t, 2)
	runs(p.Main, name(0), share.Passed)
	p.joins(p.files)
	runs(p.h, name(1), share.Passed)
	p.h.Hello(2, []string{"plugin other"})
	p.h.Over(0)
	if o := p.End(context.Background(), 0, none, p.again(t, 0, name(1))); o.Code != 0 || o.Result.Helper.Passed != 0 || o.Result.Main.Passed != 4 {
		t.Errorf("%+v", o)
	}
}

// R-13: green only if each test has a result, and nothing is repeated of a job that is cancelled.
func TestNoResult(t *testing.T) {
	part := func(p *played) {
		runs(p.Main, name(0), share.Passed)
		p.joins(p.files)
		p.h.Claim(name(1))
		p.Hear(Message{T: Lost})
	}
	p := play(t, 2)
	part(p)
	if o := p.End(context.Background(), 0, none, func() int { return 0 }); !o.Unproven || o.Code != 0 {
		t.Errorf("a repeat that ran nothing: %+v", o)
	}
	p = play(t, 2)
	part(p)
	ctx, stop := context.WithCancel(context.Background())
	stop()
	if o := p.End(ctx, 0, none, never(t)); !o.Unproven {
		t.Errorf("cancelled: %+v", o)
	}
	// A helper that was never given anything takes no part, and it is not waited for.
	p = play(t, 1)
	runs(p.Main, name(0), share.Passed)
	p.joins(p.files)
	time.Sleep(20 * time.Millisecond)
	t0 := time.Now()
	if o := p.End(context.Background(), 0, none, never(t)); o.Helped || o.Unproven || o.Result.Main.Passed != 2 || time.Since(t0) > time.Second {
		t.Errorf("with nothing to do: %+v after %s", o, time.Since(t0))
	}
}
