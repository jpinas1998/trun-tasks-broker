package plan

import (
	"strings"
	"testing"
	"time"
)

// shares is a job that uses that in its project; without anything, nothing in common.
func shares(id int, project, folder string, n int, uses ...string) *Job {
	return &Job{ID: id, Project: project, Folder: folder, Mode: "resource", Max: 1, Requested: n, Runner: "r", Kind: "r", Uses: uses, UsesHere: uses}
}

// 0006, R-1, R-4, R-5 and R-9 (CA-1, CA-3): who gets in whose way on the machine where they are launched.
func TestClash(t *testing.T) {
	writes := func(t *Job) *Job { t.Writes = true; return t }
	tree := func(t *Job) *Job { t.Mode = "worktree"; return t }
	alone := func(t *Job) *Job { t.Alone = true; return t }
	says := func(t *Job) *Job { t.Says = true; return t }
	for _, c := range []struct {
		name string
		a, b *Job
		want Cause
		why  string
	}{
		{"nothing in common", shares(1, "o/a", "a", 1), shares(2, "o/a", "b", 1), "", ""},
		{"one of the two shares", shares(1, "o/a", "a", 1, Common), shares(2, "o/a", "b", 1), "", ""},
		{"both share", shares(1, "o/a", "a", 1, Common), shares(2, "o/a", "b", 1, Common), CauseResource, "both use what is common in a"},
		{"what is common and a name", shares(1, "o/a", "a", 1, Common), shares(2, "o/a", "b", 1, "web"), CauseResource, "what is common"},
		{"the same name", shares(1, "o/a", "a", 1, "db", "web"), shares(2, "o/a", "b", 1, "web"), CauseResource, "both use web"},
		{"two names", shares(1, "o/a", "a", 1, "db"), shares(2, "o/a", "b", 1, "web"), "", ""},
		{"of two projects", shares(1, "o/a", "a", 1, Common), shares(2, "o/b", "b", 1, Common), "", ""},
		{"the same folder", shares(1, "o/a", "a", 1), shares(2, "o/a", "a", 1), "", ""},
		{"the same folder, and one writes", writes(shares(1, "o/a", "a", 1)), shares(2, "o/a", "a", 1), CauseFolder, "one of the two writes in their folder"},
		{"two that write in two folders", writes(shares(1, "o/a", "a", 1)), writes(shares(2, "o/a", "b", 1)), "", ""},
		{"one per worktree", tree(shares(1, "o/a", "a", 1)), shares(2, "o/a", "a", 1), CauseFolder, "one per worktree"},
		{"alone", alone(shares(1, "o/a", "a", 1)), shares(2, "o/a", "b", 1), CauseResource, "runs alone"},
	} {
		p, m := newOne(8)
		if got, why := m.clash(c.a, c.b); got != c.want || !strings.Contains(why, c.why) {
			t.Errorf("%s: %q, %q", c.name, got, why)
		}
		if got, _ := m.clash(c.b, c.a); got != c.want {
			t.Errorf("%s, the other way round: %q", c.name, got)
		}
		p.Enqueue(c.a)
		p.Enqueue(c.b)
		if n := len(p.Evaluate(t0)); (n == 2) != (c.want == "") {
			t.Errorf("%s: %d start", c.name, n)
		}
	}
	_, m := newOne(8)
	a, b := shares(1, "o/a", "a", 1), shares(2, "o/a", "b", 1)
	a.Kind, b.Kind = "vitest", "pytest"
	m.Apart = []Pair{PairOf("o/a", "vitest", "", "pytest", "")}
	if c, why := m.clash(a, b); c != CauseResource || !strings.Contains(why, "clashed") {
		t.Errorf("a pair that clashed: %q %q", c, why)
	}
	b.Toml = "other"
	if c, _ := m.clash(a, b); c != "" {
		t.Error("of another configuration nothing is known")
	}
	b.Toml = ""
	if c, _ := m.clash(says(a), b); c != "" {
		t.Error("what is declared holds over what was learnt")
	}
	// On another machine the copy of a folder is for one at a time, even if nobody writes.
	_, n, _, _ := group(8, 0, 8)
	if c, why := n.clash(shares(1, "o/a", "a", 1), shares(2, "o/a", "a", 1)); c != CauseFolder || !strings.Contains(why, "copy") {
		t.Errorf("%q %q", c, why)
	}
}

// 0006, R-3: the terminal where it is launched may make it use more than on another machine.
func TestUsesHere(t *testing.T) {
	p, n, _, m := group(8, 0, 8)
	a, b := shares(1, "a", "a", 1), shares(2, "a", "b", 1)
	a.UsesHere, b.UsesHere = []string{Common}, []string{Common}
	if c, _ := m.clash(a, b); c != CauseResource {
		t.Error("here both use what is common")
	}
	if c, _ := n.clash(a, b); c != "" {
		t.Error("there they do not")
	}
	if goes(t, p, a) != "nuc" || goes(t, p, b) != "nuc" {
		t.Errorf("%s %s", a.Machine, b.Machine)
	}
}

// 0006, R-15 (CA-16): the caps go on top, and those of the two jobs hold.
func TestCap(t *testing.T) {
	mode := func(x *Job, m string, n int) *Job { x.Mode, x.Max = m, n; return x }
	p, _ := newOne(8)
	for i := 1; i <= 4; i++ {
		p.Enqueue(mode(shares(i, "a", string(rune('a'+i)), 1), "repo", 2))
	}
	waits(t, p.Evaluate(t0), 1, 2)
	if r := p.Queue[0].Reason; r != "waits for #1 (r) on mac: at most 2 jobs of a project at once" {
		t.Error(r)
	}
	// Changed while they wait, it holds for all of them.
	p.EachJob(func(x *Job) { x.Mode = "resource" })
	waits(t, p.Evaluate(t0), 3, 4)

	p, _ = newOne(8)
	p.Enqueue(mode(shares(1, "a", "a", 1), "repo", 1))
	p.Enqueue(shares(2, "a", "b", 1))
	waits(t, p.Evaluate(t0), 1)
	p, _ = newOne(8)
	p.Enqueue(shares(1, "a", "a", 1))
	p.Enqueue(mode(shares(2, "a", "b", 1), "repo", 1))
	waits(t, p.Evaluate(t0), 1)
}

// 0006, R-6 (CA-5): the one that waits for a resource keeps its place before the ones that get in
// its way, and only before those.
func TestOwnTurn(t *testing.T) {
	p, _ := newOne(4)
	p.Enqueue(shares(1, "a", "a", 1, "db"))
	p.Evaluate(t0)
	p.Enqueue(shares(2, "a", "b", 1, "db", "web"))
	c, d, e := shares(3, "a", "c", 1, "web"), shares(4, "a", "d", 1), shares(5, "z", "z", 1, Common)
	for _, x := range []*Job{c, d, e} {
		p.Enqueue(x)
	}
	waits(t, p.Evaluate(t0), 4, 5)
	if c.Reason != "it waits behind #2 (r)" || c.Cause != (Wait{Cause: CauseTurn, ID: 2, Project: "a"}) {
		t.Errorf("%q %+v", c.Reason, c.Cause)
	}
	p.Remove(Key{"", 1})
	waits(t, p.Evaluate(t0), 2)
	p.Remove(Key{"", 2})
	waits(t, p.Evaluate(t0), 3)
}

// 0006, R-13 (CA-15): with little memory only one gets in.
func TestMemory(t *testing.T) {
	p, m := newOne(8)
	p.U.FreeRAM, m.FreeRAM = 15, 10
	a, b := shares(1, "a", "a", 1), shares(2, "b", "b", 1)
	p.Enqueue(a)
	p.Enqueue(b)
	waits(t, p.Evaluate(t0), 1)
	if b.Reason != "mac has little memory left (10 % available)" || b.Cause.Cause != CauseMemory {
		t.Errorf("%q %+v", b.Reason, b.Cause)
	}
	m.FreeRAM = 15
	waits(t, p.Evaluate(t0), 2)
	for _, free := range []float64{-1, 0} { // it is not known, or it is not looked at
		p, m = newOne(8)
		if m.FreeRAM = free; free < 0 {
			p.U.FreeRAM = 15
		}
		p.Enqueue(shares(1, "a", "a", 1))
		p.Enqueue(shares(2, "b", "b", 1))
		waits(t, p.Evaluate(t0), 1, 2)
	}
}

// 0006, R-6 (CA-6): between machines, whoever asks keeps its turn from the first time.
func TestTurnBetweenMachines(t *testing.T) {
	p, m := newOne(4)
	m.Key = "nuc"
	from := func(id int, project string, n int, uses ...string) *Job {
		x := shares(id, project, "mac:/"+project, n, uses...)
		x.Origin = "mac"
		return x
	}
	at := func(s float64) time.Time { return t0.Add(time.Duration(s * float64(time.Second))) }
	own := func(x *Job, s float64) *Job { x.QueuedAt = at(s); p.Enqueue(x); return x }
	own(shares(1, "a", "a", 3), 0)
	p.Evaluate(at(0))
	g := from(1, "z", 3)
	if c := p.Cede(g, at(1)); c.Cores != 1 { // it takes what is left
		t.Fatalf("%+v", c)
	}
	p.Remove(Key{"mac", 1})

	// Nothing free: it is told no, and the one of here that arrives later does not overtake it.
	p.Remove(Key{"", 1})
	own(shares(2, "a", "a", 4), 2)
	p.Evaluate(at(2))
	if c := p.Cede(from(2, "z", 2), at(3)); c.Cores != 0 || c.Cause.Cause != CauseCores {
		t.Fatalf("%+v", c)
	}
	late := own(shares(3, "b", "b", 4), 4)
	p.Remove(Key{"", 2})
	if e := p.Evaluate(at(5)); len(e) != 1 || late.Granted != 2 { // two cores are kept
		t.Fatalf("%v %d", ids(e), late.Granted)
	}
	if c := p.Cede(from(2, "z", 2), at(6)); c.Cores != 2 {
		t.Errorf("%+v", c)
	}
	if len(p.Turns) != 0 {
		t.Error("the turn is still there")
	}
	p.Remove(Key{"mac", 2})
	p.Remove(Key{"", 3})

	// The same with what they share; and without asking for 10 s, the turn is lost.
	own(shares(4, "z", "z", 1, Common), 10)
	p.Evaluate(at(10))
	if c := p.Cede(from(3, "z", 1, Common), at(11)); c.Cores != 0 || c.Cause != (Wait{Cause: CauseResource, ID: 4, Project: "z"}) {
		t.Fatalf("%+v", c)
	}
	after, free := own(shares(5, "z", "y", 1, Common), 12), own(shares(6, "z", "x", 1), 12)
	p.Remove(Key{"", 4})
	if e := p.Evaluate(at(13)); len(e) != 1 || e[0] != free {
		t.Fatalf("%v start", ids(e))
	}
	if after.Reason != "it waits behind another job (r)" || after.Cause.Cause != CauseTurn {
		t.Errorf("%q %+v", after.Reason, after.Cause)
	}
	waits(t, p.Evaluate(at(20.9)))
	waits(t, p.Evaluate(at(21.1)), 5)

	// The one that was already waiting here goes before the one that asks later.
	p.Remove(Key{"", 5})
	own(shares(7, "z", "z", 1, Common), 30)
	p.Evaluate(at(30))
	own(shares(8, "z", "y", 1, Common), 31)
	p.Evaluate(at(31))
	p.Cede(from(4, "z", 1, Common), at(32))
	p.Remove(Key{"", 7})
	if c := p.Cede(from(4, "z", 1, Common), at(33)); c.Cores != 0 || c.Cause.Cause != CauseTurn {
		t.Errorf("%+v", c)
	}
	waits(t, p.Evaluate(at(33)), 8)
	p.DropTurn(Key{"mac", 4})
	if len(p.Turns) != 0 {
		t.Error("it has got in elsewhere and it still keeps its place")
	}
	p.Cede(from(5, "z", 1, Common), at(34))
	p.Cede(from(6, "z", 1, Common), at(34))
	p.KeepTurns("other", nil, at(36))
	p.KeepTurns("mac", []int{6}, at(34.5)) // what it says may be from before asking
	if len(p.Turns) != 2 {
		t.Errorf("%d turns", len(p.Turns))
	}
	if p.KeepTurns("mac", []int{6}, at(36)); len(p.Turns) != 1 || p.Turns[0].ID != 6 { // the other one was cancelled
		t.Errorf("%d turns", len(p.Turns))
	}
}

// 0006, R-8 (CA-15): the one that has to run alone waits for the others of its project and holds
// back the ones that come later, for 5 minutes.
func TestAlone(t *testing.T) {
	at := func(m float64) time.Time { return t0.Add(time.Duration(m * float64(time.Minute))) }
	p, _ := newOne(8)
	p.Enqueue(shares(1, "a", "a", 1))
	p.Evaluate(t0)
	a := shares(2, "a", "b", 1)
	a.Alone = true
	p.Enqueue(a)
	p.Enqueue(shares(3, "a", "c", 1))
	waits(t, p.Evaluate(t0))
	waits(t, p.Evaluate(at(4.9)))
	waits(t, p.Evaluate(at(5.1)), 3)
	p.Remove(Key{"", 1})
	waits(t, p.Evaluate(at(6)))
	p.Remove(Key{"", 3})
	waits(t, p.Evaluate(at(7)), 2)
	p.Enqueue(shares(4, "a", "d", 1))
	p.Enqueue(shares(5, "b", "d", 1))
	waits(t, p.Evaluate(at(7)), 5)

	// The same for one that comes from another machine.
	p, m := newOne(8)
	m.Key = "nuc"
	own := func(id int, s float64) { x := shares(id, "a", "a", 1); x.QueuedAt = at(s); p.Enqueue(x) }
	own(1, 0)
	p.Evaluate(at(0))
	g := func() *Job { x := shares(1, "a", "mac:/a", 1); x.Origin, x.Alone = "mac", true; return x }
	for i := 1.0; i < 6; i += 0.1 {
		if p.Cede(g(), at(i)); i == 1 {
			own(2, 1.05)
		}
		if n := len(p.Evaluate(at(i))); n != 0 { // they do not get in each other's way, but the first has to be alone
			t.Fatalf("at %.1f, %d start", i, n)
		}
	}
	p.Cede(g(), at(6.1))
	waits(t, p.Evaluate(at(6.1)), 2)
}

// 0006, R-6: whoever launches goes on asking a machine that seems to be full, every 3 s, and
// meanwhile it can go to another one.
func TestKnock(t *testing.T) {
	p, n, c, _ := group(4, 4, 4)
	n.Guests, c.Guests = []*Job{{ID: 9, Origin: "x", Project: "x", Folder: "x", Granted: 4}}, []*Job{{ID: 8, Origin: "x", Project: "y", Folder: "y", Granted: 4}}
	p.Enqueue(shares(1, "m", "m", 4))
	x := shares(2, "a", "a", 4)
	p.Evaluate(t0)
	p.Remove(Key{"", 1})
	mac := p.self()
	mac.Guests = []*Job{{ID: 7, Origin: "x", Project: "w", Folder: "w", Granted: 4}}
	p.Enqueue(x)
	e := p.Evaluate(t0)
	if len(e) != 1 || !x.Reserving || !x.Knocks() || x.Machine != "nuc" || n.InUse() != 4 {
		t.Fatalf("%+v", x)
	}
	if x.Cause.Cause != CauseCores {
		t.Errorf("meanwhile it waits for %+v", x.Cause)
	}
	p.Refuse(x, Refusal{Reason: "nuc cannot now: no free cores", Cause: Wait{Cause: CauseCores}, Until: t0.Add(askAgain)}, t0)
	if e = p.Evaluate(t0); len(e) != 1 || x.Machine != "pc" { // the other one too
		t.Fatalf("%+v", x)
	}
	p.Refuse(x, Refusal{Reason: "pc cannot now: no free cores", Cause: Wait{Cause: CauseCores}, Until: t0.Add(askAgain)}, t0)
	if e = p.Evaluate(t0.Add(time.Second)); len(e) != 0 {
		t.Fatalf("it asks before its time: %+v", x)
	}
	n.Guests = nil // it is seen to be free: there is nothing to wait for
	if e = p.Evaluate(t0.Add(time.Second)); len(e) != 1 || x.Machine != "nuc" || x.Knocks() {
		t.Fatalf("%+v", x)
	}
	if p.Confirm(x, 4, nil, t0.Add(time.Second)); x.Granted != 4 || len(n.Running()) != 1 {
		t.Errorf("%+v", x)
	}
}
