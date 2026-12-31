package plan

import (
	"strings"
	"testing"
	"time"

	"trun/core/profile"
)

// shares is a job that uses that in its project; without anything, nothing in common.
func shares(id int, project, folder string, n int, uses ...string) *Job {
	return &Job{ID: id, Project: project, Folder: folder, Mode: "resource", Max: 1, Requested: n, Runner: "r", Kind: "r", Uses: uses, UsesHere: uses}
}

// 0006, R-1, R-5 and R-9, and 0016, R-1 to R-3 and R-7 (CA-1 to CA-3, CA-5, CA-13): who gets in whose way on the machine where they are launched.
func TestClash(t *testing.T) {
	writes := func(t *Job) *Job { t.Writes = true; return t }
	tree := func(t *Job) *Job { t.Mode = "worktree"; return t }
	alone := func(t *Job) *Job { t.Alone = true; return t }
	says := func(t *Job) *Job { t.Says = true; return t }
	script := func(t *Job, words string) *Job { t.Unknown, t.Fingerprint = true, words; return t }
	leaves := func(t *Job, fs ...string) *Job { t.Leaves = fs; return t }
	opens := func(t *Job, ns ...int) *Job { t.Ports = ns; return t }
	installs := func(t *Job) *Job { t.Installs, t.Writes = true, true; return t }
	with := func(t *Job, es ...string) *Job { t.Environs = es; return t }
	trial := func(t *Job) *Job { t.Trial = true; return t }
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
		{"the same folder, and one writes", writes(shares(1, "o/a", "a", 1)), shares(2, "o/a", "a", 1), CauseFolder, "one of the two needs their folder for itself"},
		{"two that write in two folders", writes(shares(1, "o/a", "a", 1)), writes(shares(2, "o/a", "b", 1)), "", ""},
		{"one per worktree", tree(shares(1, "o/a", "a", 1)), shares(2, "o/a", "a", 1), CauseFolder, "one per worktree"},
		// 0016, CA-1: what trun does not know waits for nobody of its project.
		{"two scripts of two worktrees", script(shares(1, "o/a", "a", 1), "make test"), script(shares(2, "o/a", "b", 1), "make test"), "", ""},
		{"a script and a build", script(shares(1, "o/a", "a", 1), "make test"), writes(shares(2, "o/a", "b", 1)), "", ""},
		// CA-2: each one waits for its own kind.
		{"two databases", shares(1, "o/a", "a", 1, profile.Database), shares(2, "o/a", "b", 1, profile.Database), CauseResource, "both use the database of a"},
		{"two browsers", shares(1, "o/a", "a", 1, profile.Browser), shares(2, "o/a", "b", 1, profile.Browser), CauseResource, "both use the browser of a"},
		{"two devices", shares(1, "o/a", "a", 1, profile.Device), shares(2, "o/a", "b", 1, profile.Device), CauseResource, "both use the device of a"},
		{"two installations", shares(1, "o/a", "a", 1, profile.Dependencies), shares(2, "o/a", "b", 1, profile.Dependencies), CauseResource, "both use the dependencies of a"},
		{"a database and a browser", shares(1, "o/a", "a", 1, profile.Database), shares(2, "o/a", "b", 1, profile.Browser), "", ""},
		{"a database and a script", shares(1, "o/a", "a", 1, profile.Database), script(shares(2, "o/a", "b", 1), "make test"), "", ""},
		{"an environment that is the same one", installs(with(shares(1, "o/a", "a", 1), "a/node_modules")), with(shares(2, "o/a", "b", 1), "b/venv", "a/node_modules"), CauseResource, "one of the two installs the dependencies they share"},
		{"of another project too", installs(with(shares(1, "o/a", "a", 1), "a/venv")), with(shares(2, "o/b", "b", 1), "a/venv"), CauseResource, "installs"},
		{"two environments", installs(with(shares(1, "o/a", "a", 1), "a/node_modules")), with(shares(2, "o/a", "b", 1), "b/node_modules"), "", ""},
		{"nobody installs", with(shares(1, "o/a", "a", 1), "a/node_modules"), with(shares(2, "o/a", "b", 1), "a/node_modules"), "", ""},
		// CA-3: in one folder.
		{"two scripts of a folder", script(shares(1, "o/a", "a", 1), "make test"), script(shares(2, "o/a", "a", 1), "make lint"), "", ""},
		{"a script and a test of a folder", script(shares(1, "o/a", "a", 1), "make test"), shares(2, "o/a", "a", 1), "", ""},
		{"the same script twice", script(shares(1, "o/a", "a", 1), "make test"), script(shares(2, "o/a", "a", 1), "make test"), CauseFolder, "the same command is already running in this folder"},
		{"the same report", leaves(shares(1, "o/a", "a", 1), "x.xml", "coverage/"), leaves(shares(2, "o/a", "a", 1), "coverage/"), CauseFolder, "both write coverage/"},
		{"the same report and output", leaves(shares(1, "o/a", "a", 1), "coverage"), leaves(shares(2, "o/a", "a", 1), "coverage/"), CauseFolder, "both write coverage/"},
		{"two reports", leaves(shares(1, "o/a", "a", 1), "x.xml"), leaves(shares(2, "o/a", "a", 1), "coverage/"), "", ""},
		{"the same report of two folders", leaves(shares(1, "o/a", "a", 1), "coverage/"), leaves(shares(2, "o/a", "b", 1), "coverage/"), "", ""},
		{"it needs its folder whole", writes(shares(1, "o/a", "a", 1)), script(shares(2, "o/a", "a", 1), "make test"), CauseFolder, "needs their folder for itself"},
		// CA-5: one of an earlier version.
		{"an earlier version and a database", writes(shares(1, "o/a", "a", 1, Common)), shares(2, "o/a", "b", 1, profile.Database), CauseResource, "both use what is common in a"},
		{"an earlier version and a script", writes(shares(1, "o/a", "a", 1, Common)), script(shares(2, "o/a", "b", 1), "make test"), "", ""},
		// CA-7: a port is of the machine.
		{"the same port", opens(shares(1, "o/a", "a", 1), 3000, 9099), opens(shares(2, "o/a", "b", 1), 9099), CauseResource, "both open port 9099"},
		{"the same port of two projects", opens(shares(1, "o/a", "a", 1), 9099), opens(shares(2, "o/b", "b", 1), 9099), CauseResource, "both open port 9099"},
		{"two ports", opens(shares(1, "o/a", "a", 1), 3001), opens(shares(2, "o/a", "b", 1), 3002), "", ""},
		{"the project says what it shares", says(opens(shares(1, "o/a", "a", 1), 9099)), opens(shares(2, "o/a", "b", 1), 9099), "", ""},
		{"a trial opens nothing", trial(opens(shares(1, "o/a", "a", 1), 9099)), opens(shares(2, "o/a", "b", 1), 9099), "", ""},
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
	// 0016, R-7: which ports are open somewhere else is for that machine to say.
	_, other, _, _ := group(8, 0, 8)
	if c, why := other.clash(opens(shares(1, "o/a", "a", 1), 9099), opens(shares(2, "o/a", "b", 1), 9099)); c != "" {
		t.Errorf("%q %q", c, why)
	}
	// On another machine the copy of a folder is for one at a time, even if nobody writes.
	_, n, _, _ := group(8, 0, 8)
	if c, why := n.clash(shares(1, "o/a", "a", 1), shares(2, "o/a", "a", 1)); c != CauseFolder || !strings.Contains(why, "copy") {
		t.Errorf("%q %q", c, why)
	}
}

// 0016, CA-12: without cores or memory for it, a script waits for that, and not for its project.
func TestOnlyForCores(t *testing.T) {
	script := func(id int, folder string) *Job {
		x := shares(id, "o/a", folder, 4)
		x.Unknown, x.Fingerprint = true, "make test"
		return x
	}
	p, m := newOne(8)
	p.Enqueue(script(1, "a"))
	p.Enqueue(script(2, "b"))
	x := script(3, "c")
	p.Enqueue(x)
	waits(t, p.Evaluate(t0), 1, 2)
	if x.Cause.Cause != CauseCores || strings.Contains(x.Reason, "both") {
		t.Errorf("%q %+v", x.Reason, x.Cause)
	}
	p.Remove(Key{"", 1})
	p.U.FreeRAM, m.FreeRAM = 15, 10
	waits(t, p.Evaluate(t0))
	if x.Cause.Cause != CauseMemory {
		t.Errorf("%q %+v", x.Reason, x.Cause)
	}
	m.FreeRAM = 20
	waits(t, p.Evaluate(t0), 3)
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
	if len(e) != 1 || !x.Reserving || !x.Knocks() || x.Machine != "nuc" || n.granted() != 4 {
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
	if p.Confirm(x, 4, 0, nil, t0.Add(time.Second)); x.Granted != 4 || len(n.Running()) != 1 {
		t.Errorf("%+v", x)
	}
}

// One that goes behind another on a machine asks for its turn there, and not again before its time.
func TestKnockBehind(t *testing.T) {
	p, n, c, m := group(4, 4, 4)
	c.NotTaking, m.SwitchedOff = "offline", true
	n.Guests = []*Job{{ID: 9, Origin: "x", Project: "z", Folder: "x", Granted: 1}}
	first := shares(1, "z", "a", 1)
	first.Alone, first.Host = true, "nuc"
	x := shares(2, "z", "b", 1)
	p.Enqueue(first)
	p.Enqueue(x)
	no := func(j *Job) {
		p.Refuse(j, Refusal{Reason: "nuc cannot now", Cause: Wait{Cause: CauseTurn}, Until: t0.Add(askAgain)}, t0)
	}
	for _, j := range p.Evaluate(t0) {
		no(j)
	}
	if e := p.Evaluate(t0); len(e) != 0 {
		t.Fatalf("#%d asks again at once: %+v", e[0].ID, e[0])
	}
	other := shares(3, "w", "c", 1) // of another project: it does not stop
	p.Enqueue(other)
	if e := p.Evaluate(t0.Add(time.Second)); len(e) != 1 || e[0] != other || other.Knocks() {
		t.Fatalf("%v %+v", ids(e), other)
	}
}

// While it asks for its turn somewhere else, it gets in here as soon as there is room.
func TestKnockMeanwhile(t *testing.T) {
	p, n, c, mac := group(4, 4, 4)
	c.NotTaking = "offline"
	n.Guests = []*Job{{ID: 9, Origin: "x", Project: "x", Folder: "x", Granted: 4}}
	mac.Guests = []*Job{{ID: 7, Origin: "x", Project: "w", Folder: "w", Granted: 4}}
	x := shares(1, "a", "a", 2)
	p.Enqueue(x)
	if e := p.Evaluate(t0); len(e) != 1 || !x.Knocks() {
		t.Fatalf("%+v", x)
	}
	if e := p.Evaluate(t0.Add(time.Second)); len(e) != 0 || !x.Reserving {
		t.Fatalf("%v %+v", ids(e), x)
	}
	mac.Guests = nil
	if e := p.Evaluate(t0.Add(2 * time.Second)); len(e) != 1 || x.Machine != "mac" || x.Reserving || x.Knocks() || len(p.Queue) != 0 {
		t.Fatalf("%+v", x)
	}
}

// A turn that goes behind another job does not keep cores that nobody would use.
func TestTurnBehind(t *testing.T) {
	p, m := newOne(6)
	m.Key = "nuc"
	p.Enqueue(shares(1, "z", "a", 1))
	p.Evaluate(t0)
	alone := shares(2, "z", "b", 1)
	alone.Alone, alone.QueuedAt = true, t0
	p.Enqueue(alone)
	p.Evaluate(t0)
	u := shares(1, "z", "mac:/z", 5)
	u.Origin = "mac"
	if c := p.Cede(u, t0.Add(time.Second)); c.Cores != 0 || c.Cause.ID != 2 {
		t.Fatalf("%+v", c)
	}
	other := shares(3, "w", "c", 5)
	other.QueuedAt = t0.Add(2 * time.Second)
	p.Enqueue(other)
	if e := p.Evaluate(t0.Add(2 * time.Second)); len(e) != 1 || other.Granted != 5 {
		t.Fatalf("%v: %q", ids(e), other.Reason)
	}
}

// The one that keeps the cores is the one named.
func TestWhoKeeps(t *testing.T) {
	p, m := newOne(4)
	m.Key = "nuc"
	p.Enqueue(shares(1, "z", "a", 3, Common))
	p.Evaluate(t0)
	waits := shares(2, "z", "b", 1, Common)
	waits.QueuedAt = t0
	p.Enqueue(waits)
	p.Evaluate(t0)
	u := shares(5, "w", "mac:/w", 4)
	u.Origin, u.Kind = "mac", "jest"
	m.lastAt = t0.Add(time.Second)
	p.U.Spacing = time.Minute // it has room, and only the pause is missing
	if c := p.Cede(u, t0.Add(time.Second)); !c.Retry {
		t.Fatalf("%+v", c)
	}
	x := shares(3, "y", "c", 1)
	x.QueuedAt = t0.Add(2 * time.Second)
	p.Enqueue(x)
	if p.Evaluate(t0.Add(2 * time.Second)); x.Reason != "it waits behind another job (jest)" {
		t.Errorf("%q", x.Reason)
	}
}

// One that is cancelled right after asking does not keep its turn.
func TestTurnUnlisted(t *testing.T) {
	p, _ := newOne(4)
	p.Enqueue(shares(1, "a", "a", 4))
	p.Evaluate(t0)
	u := shares(1, "z", "mac:/z", 1)
	u.Origin = "mac"
	at := func(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }
	p.Cede(u, at(0))
	p.KeepTurns("mac", nil, at(100)) // said before it asked, or after it was cancelled
	if len(p.Turns) != 1 {
		t.Fatal("it lost its turn at once")
	}
	p.KeepTurns("mac", []int{1}, at(200))
	p.Evaluate(at(2000))
	if len(p.Turns) != 1 {
		t.Fatal("it is in the queue there, and it lost its turn")
	}
	p.Cede(u, at(3000))
	p.KeepTurns("mac", nil, at(3100))
	if p.Evaluate(at(4200)); len(p.Turns) != 0 {
		t.Error("the turn is still there")
	}
}

// What goes back to the queue goes first, also before the turns of others.
func TestRequeuedBeforeTurns(t *testing.T) {
	p, _ := newOne(4)
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	x := shares(1, "a", "a", 4)
	x.QueuedAt = at(10)
	p.Enqueue(x)
	p.Evaluate(at(10))
	u := shares(1, "z", "mac:/z", 4)
	u.Origin = "mac"
	p.Cede(u, at(7))
	p.Requeue(x)
	if e := p.Evaluate(at(11)); len(e) != 1 || e[0] != x || x.Granted != 4 {
		t.Errorf("%v %+v", ids(e), x)
	}
}
