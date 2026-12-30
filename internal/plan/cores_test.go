package plan

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

// using is a job of a project of its own that asks for some cores and is expected to use fewer.
func using(id, asks int, expected float64) *Job {
	t := tr(id, "p"+string(rune('a'+id%26))+string(rune('a'+id/26)), asks)
	t.Expected = TenthsOf(expected)
	return t
}

// machineTaking has some cores of its budget taken by one job.
func machineTaking(budget int, taken float64) (*Plan, *Machine) {
	p, m := newOne(budget)
	m.ByUse = true
	if taken > 0 {
		p.Adopt(&Job{ID: 900, Project: "there", Folder: "there", Granted: int(taken + 0.99), Takes: TenthsOf(taken)}, m)
	}
	return p, m
}

// 0009, CA-1: what it is expected to use is what has to fit, and then it gets all it asks for.
func TestTakesWhatItUses(t *testing.T) {
	for _, c := range []struct {
		what            string
		budget          int
		taken           float64
		asks            int
		expected        float64
		granted         int
		takes, leftThen float64
	}{
		{"0.8 fit in 1", 6, 5, 2, 0.8, 2, 0.8, 0.2},
		{"3 do not fit in 1.5: the whole core that is left", 6, 4.5, 4, 3, 1, 1, 0.5},
		{"3 do not fit in 2.7", 6, 3.3, 4, 3, 2, 2, 0.7},
		{"not known: what it asks for", 6, 2, 4, 0, 4, 4, 0},
		{"not known, and it does not fit", 6, 2.5, 4, 0, 3, 3, 0.5},
		{"never more than it is granted", 6, 0, 2, 5, 2, 2, 4},
		{"less than a core is left, and it fits", 6, 5.5, 2, 0.5, 2, 0.5, 0},
		{"less than a core is left, and it does not", 6, 5.5, 2, 0.6, 0, 0, 0.5},
		{"it asks for more than the budget", 4, 0, 9, 1, 4, 1, 3},
	} {
		p, m := machineTaking(c.budget, c.taken)
		x := using(1, c.asks, c.expected)
		p.Enqueue(x)
		p.Evaluate(t0)
		if x.Granted != c.granted || x.Takes != TenthsOf(c.takes) || Cores(m.Budget)-m.Taken() != TenthsOf(c.leftThen) {
			t.Errorf("%s: %d cores, takes %s, %s left", c.what, x.Granted, x.Takes, Cores(m.Budget)-m.Taken())
		}
		if c.granted == 0 && !strings.Contains(x.Reason, "not enough cores free on mac (5.5 of 6 taken)") {
			t.Errorf("%s: %q", c.what, x.Reason)
		}
	}
}

// 0009, CA-4: however little they use, the jobs of a machine never hold more than twice its budget.
func TestNeverMoreThanTwice(t *testing.T) {
	p, m := machineTaking(12, 0)
	for i := range 7 {
		p.Enqueue(using(i+1, 4, 0.5))
	}
	if out := p.Evaluate(t0); len(out) != 6 || m.Taken() != Cores(3) {
		t.Fatalf("%d get in and take %s", len(out), m.Taken())
	}
	x := p.Queue[0]
	if x.Cause.Cause != CauseCores || x.Reason != "the jobs on mac already have 24 cores, twice its budget: the next one gets in when one ends" {
		t.Errorf("%q %+v", x.Reason, x.Cause)
	}
	p.Remove(Key{ID: 1})
	p.Enqueue(using(8, 2, 0.5))
	x.Requested = 3
	if out := p.Evaluate(t0); len(out) != 2 || x.Granted != 3 || out[1].Granted != 1 || out[1].Takes != TenthsOf(0.5) {
		t.Errorf("up to twice: %+v", out)
	}
}

// 0009, CA-5: the CPU and the memory still say no, however little it is expected to use.
func TestStillHeldBack(t *testing.T) {
	for what, held := range map[string]func(p *Plan, m *Machine){
		"cpu":    func(p *Plan, m *Machine) { p.MeasureCPU(m, 90) },
		"memory": func(p *Plan, m *Machine) { p.U.FreeRAM, m.FreeRAM = 15, 10 },
	} {
		p, m := machineTaking(6, 1)
		held(p, m)
		x := using(1, 2, 0.5)
		p.Enqueue(x)
		if out := p.Evaluate(t0); len(out) != 0 || string(x.Cause.Cause) != what {
			t.Errorf("%s: %v %+v", what, ids(out), x.Cause)
		}
	}
}

// 0009, CA-6: with "asked", a job takes all it asks for; the ones running keep what they took.
func TestByAsked(t *testing.T) {
	p, m := machineTaking(6, 0)
	p.Enqueue(using(1, 4, 0.5))
	waits(t, p.Evaluate(t0), 1)
	m.ByUse = false
	a, b := using(2, 5, 0.5), using(3, 2, 0.5)
	p.Enqueue(a)
	p.Enqueue(b)
	waits(t, p.Evaluate(t0), 2)
	if a.Takes != Cores(5) || m.Taken() != TenthsOf(5.5) || !strings.Contains(b.Reason, "(5.5 of 6 taken)") {
		t.Errorf("%s, %s in all, %q", a.Takes, m.Taken(), b.Reason)
	}
	m.ByUse = true
	waits(t, p.Evaluate(t0), 3)
}

// 0009, CA-7: a machine can give it all if what it is expected to use fits; the most idle one is
// the one with the most left.
func TestWhichMachineByUse(t *testing.T) {
	for _, c := range []struct {
		what          string
		freest, byUse bool
		first, second float64 // left on each one
		asks          int
		expected      float64
		goes          string
		cores         int
	}{
		{"in order, the first one", false, true, 1.5, 4, 4, 0.8, "nuc", 4},
		{"the most idle, the second one", true, true, 1.5, 4, 4, 0.8, "pc", 4},
		{"in order, by what is asked for", false, false, 1, 4, 4, 0.8, "pc", 4},
		{"none can give it all: the only one that gives something", true, true, 1, 0.9, 4, 3, "nuc", 1},
		{"none can give it all: the one that gives the most", true, true, 1, 2.5, 4, 3, "pc", 2},
	} {
		p, n, o, m := group(6, 6, 0)
		p.ToFreest, m.SwitchedOff = c.freest, true
		for i, x := range []struct {
			m    *Machine
			left float64
		}{{n, c.first}, {o, c.second}} {
			x.m.ByUse = c.byUse
			taken := Cores(6) - TenthsOf(x.left)
			x.m.Guests = []*Job{{ID: 900 + i, Origin: "x", Project: "there", Folder: "there", Granted: taken.Up(), Takes: taken}}
		}
		x := using(1, c.asks, c.expected)
		if r := goes(t, p, x); r != c.goes || x.Granted != c.cores {
			t.Errorf("%s: %s with %d cores", c.what, r, x.Granted)
		}
	}
}

// 0009, R-5: the most idle one is looked for among those that can give it all: one that has already
// granted almost twice its budget cannot, however little that takes.
func TestMostIdleGivesAll(t *testing.T) {
	p, n, o, m := group(6, 6, 0)
	p.ToFreest, m.SwitchedOff = true, true
	n.ByUse, o.ByUse = true, true
	n.Guests = []*Job{{ID: 900, Origin: "x", Project: "there", Folder: "there", Granted: 11, Takes: TenthsOf(0.5)}}
	o.Guests = []*Job{{ID: 901, Origin: "x", Project: "there", Folder: "there", Granted: 4, Takes: Cores(4)}}
	if x := using(1, 4, 0.8); goes(t, p, x) != "pc" || x.Granted != 4 {
		t.Errorf("%s with %d cores", x.Machine, x.Granted)
	}
}

// 0009, R-5: the other rules that speak of free cores count what is taken too.
func TestRoomByUse(t *testing.T) {
	p, m := machineTaking(6, 0)
	p.Adopt(&Job{ID: 900, Project: "there", Folder: "there", Granted: 6, Takes: Cores(1)}, m)
	x := needs(9, "r")
	x.Folder = "copy"
	if g := p.CedeTrial(x, t0); g.Cores != trialCores {
		t.Errorf("a trial: %+v", g)
	}

	p, _ = machineTaking(6, 5) // and the time waiting with room
	x = using(1, 4, 0.8)
	x.Project, x.Folder, x.Mode = "there", "elsewhere", "repo"
	p.Enqueue(x)
	run(p, 0, 3)
	if x.Machine != "" || total(x.WithRoom) != 3*time.Second {
		t.Errorf("on %q, with room %v", x.Machine, x.WithRoom)
	}
}

// 0009, R-5: a turn keeps what its job is expected to take, and no more.
func TestTurnKeepsWhatIsUsed(t *testing.T) {
	p, m := machineTaking(6, 4)
	p.U.Spacing = time.Second
	m.lastAt = t0
	guest := using(1, 4, 1.5)
	guest.Origin = "other"
	if g := p.Cede(guest, t0); !g.Retry {
		t.Fatalf("%+v", g)
	}
	a, b := using(2, 2, 0.5), using(3, 2, 0.5)
	a.QueuedAt, b.QueuedAt = t0.Add(time.Millisecond), t0.Add(2*time.Millisecond)
	p.Enqueue(a)
	p.Enqueue(b)
	p.U.Spacing = 0
	waits(t, p.Evaluate(t0.Add(10*time.Millisecond)), 2)
	if !strings.HasPrefix(b.Reason, "it waits behind another job") {
		t.Errorf("%q", b.Reason)
	}
	if g := p.Cede(guest, t0.Add(20*time.Millisecond)); g.Cores != 4 || g.Takes != TenthsOf(1.5) || m.Taken() != Cores(6) {
		t.Errorf("%+v, %s in all", g, m.Taken())
	}
}

// 0009, CA-2 and R-2.
func TestExpect(t *testing.T) {
	alike := append(slices.Repeat([]float64{0.9}, 17), 0.3, 3, 4)
	for _, c := range []struct {
		what        string
		same, alike []float64
		uses        float64
		ofCommand   bool
	}{
		{"the most of its own runs", []float64{0.72, 0.8, 0.61}, alike, 0.8, true},
		{"only one run: those of its runner", []float64{4}, alike, 0.9, false},
		{"not enough of any", []float64{4}, []float64{1, 1, 1, 1}, 0, false},
		{"five: the most", nil, []float64{1, 2, 1, 1.1, 1}, 2, false},
		{"rounded up", []float64{1.11, 1.11}, nil, 1.2, true},
		{"but not for a rounding error", []float64{1.1, 1.1}, nil, 1.1, true},
		{"never less than half a core", []float64{0.01, 0.02}, nil, 0.5, true},
	} {
		if uses, own := Expect(c.same, c.alike); uses != TenthsOf(c.uses) || own != c.ofCommand {
			t.Errorf("%s: %s %v", c.what, uses, own)
		}
	}
}

// R-8: between machines and in --json they are cores.
func TestTenthsAsTheyAreWritten(t *testing.T) {
	for n, want := range map[Tenths]string{12: "1.2", 40: "4", 5: "0.5", 0: "0"} {
		b, err := json.Marshal(n)
		var is Tenths
		if err != nil || string(b) != want || json.Unmarshal(b, &is) != nil || is != n {
			t.Errorf("%s %v, back %d", b, err, is)
		}
	}
	if n := TenthsOf(5.7); n.Up() != 6 || Cores(5).Up() != 5 || Tenths(0).Up() != 0 {
		t.Error("rounded up")
	}
	var x Tenths
	if json.Unmarshal([]byte(`"a"`), &x) == nil {
		t.Error("what is not a number is not taken as one")
	}
}
