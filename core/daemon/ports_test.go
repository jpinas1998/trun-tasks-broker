package daemon

import (
	"os"
	"slices"
	"testing"
	"time"

	"trun/core/outcome"
	"trun/core/plan"
	"trun/core/proc"
)

// The runs of a command, as the daemon notes them: what each one opened, next to which others.
type game struct {
	*testing.T
	s   *knowledge
	now time.Time
}

func (g *game) begins(command string, with ...*run) *run {
	r := &run{project: "web", command: command, looks: enough, seen: map[int]int64{}}
	for _, o := range with {
		r.with, o.with = append(r.with, o), append(o.with, r)
	}
	return r
}

func (g *game) opens(r *run, ns ...int) *run {
	g.s.sees(r, ns, g.now)
	return r
}

func (g *game) ends(r *run, x Ran) {
	g.now = g.now.Add(time.Minute)
	g.s.noteRun(r, x, g.now)
}

func (g *game) want(what, command string, ns ...int) {
	g.Helper()
	if got := g.s.ports("web", command, g.now); !slices.Equal(got, ns) {
		g.Errorf("%s: %v, and not %v", what, got, ns)
	}
}

func newGame(t *testing.T) *game { return &game{t, blank(t), time.Now()} }

var well, badly = Ran{OK: true}, Ran{}

// 0016, CA-7: what a command opens is learnt from its earlier runs.
func TestPortsLearnt(t *testing.T) {
	t.Run("a low one at once, also if it fails", func(t *testing.T) {
		g := newGame(t)
		r := g.opens(g.begins("e2e"), 18099)
		g.want("while it runs", "e2e", 18099)
		g.ends(r, badly)
		g.want("then", "e2e", 18099)
		g.want("another command", "lint")
	})
	t.Run("one at random, never", func(t *testing.T) {
		g := newGame(t)
		for _, n := range []int{41001, 52002, 60003} {
			g.ends(g.opens(g.begins("e2e"), n), well)
			g.want("a port of the system", "e2e")
		}
	})
	t.Run("a high one that is always the same", func(t *testing.T) {
		g := newGame(t)
		g.ends(g.opens(g.begins("e2e"), 45000), well)
		g.want("once", "e2e")
		g.ends(g.opens(g.begins("e2e"), 45000, 51000), well)
		g.want("twice", "e2e", 45000)
	})
	t.Run("PORT=3001 and PORT=3002", func(t *testing.T) {
		g := newGame(t)
		g.ends(g.opens(g.begins("e2e"), 3001), well)
		g.want("the first", "e2e", 3001)
		g.ends(g.opens(g.begins("e2e"), 3002), well)
		g.want("the second", "e2e")
		for _, n := range []int{3001, 3002, 3002, 3001, 3002} {
			g.ends(g.opens(g.begins("e2e"), n), well)
		}
		g.want("later", "e2e")
		g.now = g.now.Add(29 * 24 * time.Hour)
		g.ends(g.opens(g.begins("e2e"), 3001), well)
		g.now = g.now.Add(2 * 24 * time.Hour)
		g.want("while it goes on changing", "e2e")
	})
	t.Run("the same, at once", func(t *testing.T) {
		g := newGame(t)
		a := g.begins("e2e")
		b := g.begins("e2e", a)
		g.opens(a, 3001)
		g.opens(b, 3002)
		g.ends(a, well)
		g.ends(b, well)
		g.want("each may have used the one of the other", "e2e", 3001, 3002)
		g.ends(g.opens(g.begins("e2e"), 3001), well)
		g.want("after one on its own", "e2e", 3001, 3002)
		g.ends(g.opens(g.begins("e2e"), 3002), well)
		g.want("after one of each", "e2e")
		c, d := g.begins("e2e"), g.begins("e2e")
		c.with, d.with = []*run{d}, []*run{c}
		g.ends(g.opens(c, 3001), well)
		g.ends(g.opens(d, 3002), well)
		g.want("and at once from then on", "e2e")
	})
	t.Run("two at once, and the second one takes the next port", func(t *testing.T) {
		g := newGame(t)
		a := g.begins("e2e")
		b := g.begins("e2e", a) // it uses the server of the other one at 18099, and does not say it
		g.opens(a, 18099, 5173)
		g.opens(b, 5174)
		g.ends(a, well)
		g.ends(b, well)
		g.want("the next two wait", "e2e", 5173, 5174, 18099)
		g.ends(g.opens(g.begins("e2e"), 18099, 5173), well)
		g.want("after one on its own too", "e2e", 5173, 5174, 18099)
		g.ends(g.opens(g.begins("e2e"), 18099, 5173), well)
		g.want("what it is after two on its own", "e2e", 5173, 18099)
	})
	t.Run("another command has its port, and it takes the next one", func(t *testing.T) {
		g := newGame(t)
		g.ends(g.opens(g.begins("e2e"), 5173), well)
		for range 2 {
			g.ends(g.opens(g.begins("e2e", g.opens(g.begins("smoke"), 5173)), 5174), well)
			g.ends(g.opens(g.begins("e2e"), 5173), well)
			g.want("it has not changed", "e2e", 5173, 5174)
		}
		g.ends(g.opens(g.begins("e2e"), 5173), well)
		g.want("twice in a row without the other one", "e2e", 5173)
	})
	t.Run("one of the system next to one of its own", func(t *testing.T) {
		g := newGame(t)
		g.ends(g.opens(g.begins("e2e"), 3000, 45000), well)
		g.ends(g.opens(g.begins("e2e"), 3000, 45000), well)
		g.want("twice", "e2e", 3000, 45000)
		g.ends(g.opens(g.begins("e2e"), 3000), well)
		g.want("once without it", "e2e", 3000, 45000)
	})
	t.Run("PORT=3002 fails the first time", func(t *testing.T) {
		g := newGame(t)
		g.ends(g.opens(g.begins("e2e"), 3001), well)
		g.ends(g.opens(g.begins("e2e"), 3002), badly)
		g.ends(g.opens(g.begins("e2e"), 3001), well)
		g.ends(g.opens(g.begins("e2e"), 3002), well)
		g.want("it changes", "e2e")
	})
	t.Run("one that is always the same, and another at random", func(t *testing.T) {
		g := newGame(t)
		for i := range 3 {
			a := g.begins("e2e")
			b := g.begins("e2e", a) // it uses the server of the other one, and does not say it
			g.opens(a, 18099, 41000+i)
			g.opens(b, 51000+i)
			g.ends(a, well)
			g.ends(b, well)
			g.want("two at once", "e2e", 18099)
		}
		g.ends(g.opens(g.begins("e2e"), 45000), well)
		g.want("once without seeing it", "e2e", 18099)
		g.ends(g.opens(g.begins("e2e"), 18099, 46000), well)
		g.ends(g.opens(g.begins("e2e"), 47000), well)
		g.want("not in a row", "e2e", 18099)
		g.ends(g.opens(g.begins("e2e"), 48000), well)
		g.want("twice in a row", "e2e")
	})
	t.Run("one that has changed, and then another at random", func(t *testing.T) {
		g := newGame(t)
		for _, n := range []int{3000, 4000, 4000} {
			g.ends(g.opens(g.begins("e2e"), n), well)
		}
		g.want("the new one", "e2e", 4000)
		g.ends(g.opens(g.begins("e2e"), 45000), well)
		g.want("once without seeing it", "e2e", 4000)
		early := g.opens(g.begins("e2e"), 46000)
		early.looks = 1
		g.ends(early, well)
		g.want("nor if it was looked at too early", "e2e", 4000)
		g.ends(g.opens(g.begins("e2e"), 47000), well)
		g.want("twice", "e2e")
		g.ends(g.opens(g.begins("e2e"), 4000), well)
		g.want("again", "e2e", 4000)
	})
	t.Run("one of its two ports is not seen", func(t *testing.T) {
		g := newGame(t)
		g.ends(g.opens(g.begins("e2e"), 5173, 8000), well)
		g.ends(g.opens(g.begins("e2e"), 45000), well)
		early := g.opens(g.begins("e2e"), 5173)
		early.looks = 1
		g.ends(early, well)
		g.want("it does not change", "e2e", 5173, 8000)
		g.ends(g.opens(g.begins("e2e"), 5173), well)
		g.want("twice without the second, and the one looked at too early does not count", "e2e", 5173)
	})
	t.Run("each time one of the two", func(t *testing.T) {
		g := newGame(t)
		g.ends(g.opens(g.begins("e2e"), 3000, 8000), well)
		for range 3 {
			g.ends(g.opens(g.begins("e2e"), 8000), well)
			g.ends(g.opens(g.begins("e2e"), 3000), well)
			g.want("they have been seen together", "e2e", 3000, 8000)
		}
		g.ends(g.opens(g.begins("lint"), 3000, 8000), badly)
		g.ends(g.opens(g.begins("lint"), 8000), well)
		g.ends(g.opens(g.begins("lint"), 3000), well)
		g.want("also if that run failed", "lint", 3000, 8000)
	})
	t.Run("it changes, and cannot open the one of another", func(t *testing.T) {
		g := newGame(t)
		g.ends(g.opens(g.begins("e2e"), 3001), well)
		g.ends(g.opens(g.begins("e2e"), 3002), well)
		a := g.opens(g.begins("smoke"), 18099)
		g.ends(g.begins("e2e", a), Ran{OK: true, Busy: true})
		g.want("from then on", "e2e", 18099)
		g.ends(g.opens(g.begins("e2e"), 3001), well)
		g.want("until it opens another", "e2e")
		g.ends(g.opens(g.begins("e2e"), 4000), well)
		g.ends(g.opens(g.begins("e2e"), 4000), well)
		g.want("it settles", "e2e", 4000)
		g.ends(g.begins("e2e", a), Ran{OK: true, Busy: true})
		g.want("its own too", "e2e", 4000, 18099)
	})
	t.Run("it moves for good", func(t *testing.T) {
		g := newGame(t)
		g.ends(g.opens(g.begins("e2e"), 3000), well)
		g.ends(g.opens(g.begins("e2e"), 4000), well)
		g.want("the first with another", "e2e")
		g.ends(g.opens(g.begins("e2e"), 4000), well)
		g.want("the second", "e2e", 4000)
		g.now = g.now.Add(portTTL - time.Hour)
		g.ends(g.opens(g.begins("e2e"), 4000), well)
		g.now = g.now.Add(2 * time.Hour)
		g.want("after 30 days", "e2e", 4000)
	})
	t.Run("without its command, nothing", func(t *testing.T) {
		g := newGame(t)
		g.ends(&run{project: "web", looks: enough, open: []int{3000}}, well)
		if len(g.s.Ports) != 0 {
			t.Errorf("%+v", g.s.Ports[0])
		}
	})
}

// 0016, CA-8: the one that could not open its port learns it from the others, and when it is forgotten.
func TestPortsInUse(t *testing.T) {
	busy := Ran{OK: true, Busy: true}
	for _, first := range []string{"the one that has it", "the one that could not"} {
		for _, other := range []string{"e2e", "smoke"} {
			t.Run(first+" ends first, "+other, func(t *testing.T) {
				g := newGame(t)
				a := g.begins("e2e")
				b := g.begins(other, a)
				g.opens(a, 18099)
				if first == "the one that has it" {
					g.ends(a, well)
					g.ends(b, busy)
				} else {
					g.ends(b, busy)
					g.ends(a, well)
				}
				g.want("the first", "e2e", 18099)
				g.want("the second", other, 18099)

				g.ends(g.begins(other), badly)
				g.ends(g.begins(other), badly)
				g.want("it fails before opening it", other, 18099)
				for looks := range enough { // with only the first look, it may open it later
					for range forgotten {
						blind := g.begins(other)
						blind.looks = looks
						g.ends(blind, well)
					}
				}
				back := g.begins(other)
				back.half = true
				g.ends(back, well)
				g.want("nobody looked at it", other, 18099)
				c := g.opens(g.begins("third"), 18099)
				g.ends(g.begins(other, c), well)
				g.ends(g.begins(other, c), well)
				g.want("somebody else had it open", other, 18099)
				g.ends(g.begins(other), well)
				g.want("once without opening it", other, 18099)
				g.ends(g.opens(g.begins(other), 18099), well)
				g.ends(g.begins(other), well)
				g.want("not in a row", other, 18099)
				g.ends(g.begins(other), well)
				g.want("twice in a row", other)
			})
		}
	}
	t.Run("30 days and try again", func(t *testing.T) {
		g := newGame(t)
		g.ends(g.opens(g.begins("e2e"), 3000), well)
		g.now = g.now.Add(portTTL)
		g.want("it is not seen for 30 days", "e2e")
		if g.s.forgetPorts(g.now); len(g.s.Ports) != 0 {
			t.Errorf("%+v", g.s.Ports[0])
		}
		g.ends(g.opens(g.begins("e2e"), 3000), well)
		g.s.tryIt("api")
		g.want("\"Try again\" of another project", "e2e", 3000)
		g.s.tryIt("web")
		g.want("\"Try again\"", "e2e")
	})
	t.Run("it always says it", func(t *testing.T) {
		g := newGame(t)
		g.ends(g.begins("e2e"), busy) // with nobody around
		if !slices.Equal(g.s.muted("web", "e2e", g.now), []string{outcome.PortInUse}) {
			t.Error("it still counts")
		}
		a := g.opens(g.begins("smoke"), 3000)
		g.ends(g.begins("e2e", a), busy)
		g.want("within 30 days", "e2e")
		g.now = g.now.Add(portTTL)
		a = g.opens(g.begins("smoke"), 3000)
		g.ends(g.begins("e2e", a), busy)
		g.want("later", "e2e", 3000)
	})
	t.Run("after a restart it is not known who was around", func(t *testing.T) {
		g := newGame(t)
		r := g.begins("e2e")
		r.half = true
		if g.ends(r, busy); len(g.s.muted("web", "e2e", g.now)) != 0 {
			t.Error("it no longer counts")
		}
	})
	t.Run("a trial, or the help for a suite, may have it", func(t *testing.T) {
		g := newGame(t)
		r := g.begins("e2e")
		r.beside = true
		if g.ends(r, busy); len(g.s.muted("web", "e2e", g.now)) != 0 {
			t.Error("it was not alone")
		}
		g.ends(g.opens(g.begins("e2e"), 3000), well)
		for range 3 {
			r = g.begins("e2e")
			r.beside = true
			g.ends(r, well)
		}
		g.want("it may have used that one", "e2e", 3000)
	})
	t.Run("those around had nothing open", func(t *testing.T) {
		g := newGame(t)
		g.ends(g.begins("e2e", g.begins("smoke")), busy)
		if g.want("nothing", "e2e"); len(g.s.muted("web", "e2e", g.now)) != 0 {
			t.Error("it was not alone")
		}
	})
}

// 0016, R-6 and R-7: what is known reaches the planner, and stays after a restart.
func TestPortsInThePlan(t *testing.T) {
	d := &Daemon{knowledge: blank(t), plan: &plan.Plan{}, jobs: map[int]*job{}, guests: map[plan.Key]*guest{}, reg: &logFile{path: t.TempDir() + "/x"}}
	d.local = &plan.Machine{Self: true}
	d.plan.Add(d.local)
	p := (&Request{Project: "web", Command: "e2e"}).plan(1)
	d.plan.Enqueue(p)
	d.knowledge.portsFrom("web", "e2e").knows(3000, time.Now())
	if d.portsChange(); !slices.Equal(p.Ports, []int{3000}) {
		t.Errorf("in the queue: %v", p.Ports)
	}
	d.saveKnown()
	if got := readKnown().ports("web", "e2e", time.Now()); !slices.Equal(got, []int{3000}) {
		t.Errorf("after a restart: %v", got)
	}
}

// 0016, R-6: who is looked at and when, and that a look that fails is not a look.
func TestLookPorts(t *testing.T) {
	fails, ports := false, []int{}
	defer func(f func([]int) (map[int][]int, bool)) { listening = f }(listening)
	asked, me := 0, os.Getpid()
	listening = func(pids []int) (map[int][]int, bool) {
		if asked++; fails {
			return nil, false
		}
		return map[int][]int{me: ports}, true
	}
	d := &Daemon{knowledge: blank(t), plan: &plan.Plan{}, jobs: map[int]*job{}, guests: map[plan.Key]*guest{}, reg: &logFile{path: t.TempDir() + "/x"}}
	d.local = &plan.Machine{Self: true, Budget: 4}
	d.plan.Add(d.local)
	p := &plan.Job{ID: 1, Project: "web", Command: "e2e", Requested: 1}
	d.plan.Adopt(p, d.local)
	d.jobs[1] = &job{plan: p}
	d.startsRun(p, false)
	r := d.runs[plan.Key{ID: 1}]
	now := time.Now()
	look := func(what string, after time.Duration, looks, times int, open ...int) {
		t.Helper()
		now = now.Add(after)
		if d.lookPorts(now, false); r.looks != looks || asked != times || !slices.Equal(r.open, open) {
			t.Errorf("%s: %d looks, asked %d times, %v", what, r.looks, asked, r.open)
		}
	}
	look("it has not started", time.Second, 0, 0)
	d.jobs[1].pid = me
	look("it has just started", time.Second, 0, 0)
	look("the first one", time.Second, 1, 1)
	look("too soon", time.Second, 1, 1)
	d.besideAll()
	if !r.beside {
		t.Error("a trial that starts later is next to it too")
	}
	fails, ports = true, []int{3000}
	look("it cannot look", 5*time.Second, 1, 2)
	fails = false
	look("not at once", time.Second, 1, 2)
	look("it tries again", 4*time.Second, 2, 3, 3000)
	if got := d.knowledge.ports("web", "e2e", now); !slices.Equal(got, []int{3000}) || !slices.Equal(p.Ports, got) {
		t.Errorf("%v, and in the plan %v", got, p.Ports)
	}
}

// 0016, R-8: what is said with nobody around is kept by command, whatever its variables, and reaches
// the summary.
func TestMutedByWords(t *testing.T) {
	d := &Daemon{knowledge: blank(t), overlaps: map[string]*Overlap{"/1": {Project: "web", Command: "f1", Words: "e2e"}, "/2": {Project: "web", Command: "f2", Words: "other"}}}
	(&game{t, d.knowledge, time.Now()}).ends(&run{project: "web", command: "e2e"}, Ran{Busy: true})
	if got := d.overlapOf("", 1).Muted; !slices.Equal(got, []string{outcome.PortInUse}) {
		t.Errorf("%v", got)
	}
	if got := d.overlapOf("", 2).Muted; len(got) != 0 {
		t.Errorf("another command: %v", got)
	}
}

// How a run went is for the run that says it, even if the same number has started again meanwhile.
func TestToldOnce(t *testing.T) {
	d := &Daemon{knowledge: blank(t), plan: &plan.Plan{}}
	d.local = &plan.Machine{Self: true}
	d.plan.Add(d.local)
	first := &run{project: "web", command: "e2e", looks: enough}
	d.knowledge.sees(first, []int{3000}, time.Now())
	k := plan.Key{ID: 7}
	d.runs = map[plan.Key]*run{k: first}
	x := &Ran{ID: 7, OK: true}
	if r := d.told(x); r != first {
		t.Errorf("%+v", r)
	}
	if r := d.told(x); r != nil {
		t.Errorf("twice: %+v", r)
	}
	again := &run{project: "web", command: "e2e"}
	d.runs[k] = again
	if d.ran(first, x); len(d.knowledge.portsOf("web", "e2e").Last) != 1 || again.told {
		t.Errorf("%+v", again)
	}
	if d.told(nil) != nil || d.told(&Ran{ID: 8}) != nil {
		t.Error("one that was not here")
	}
}

// 0016, R-6: the processes of a run are the ones it launched, also if they detach, and never the ones
// that have its numbers later. Those of a guest are not its executor.
func TestProcessesOfARun(t *testing.T) {
	list := []proc.Proc{{PID: 10, PPID: 1, PGID: 10, StartedAt: 100}, {PID: 11, PPID: 10, PGID: 11, StartedAt: 101}, {PID: 12, PPID: 11, PGID: 11, StartedAt: 102}, {PID: 20, PPID: 1, PGID: 20, StartedAt: 50}}
	r, g := &run{seen: map[int]int64{}}, &run{seen: map[int]int64{}}
	is := func(what string, got []int, want ...int) {
		t.Helper()
		if slices.Sort(got); !slices.Equal(got, want) {
			t.Errorf("%s: %v, and not %v", what, got, want)
		}
	}
	is("its own", r.processes(list, 10, false), 10, 11, 12)
	is("of a guest", g.processes(list, 10, true), 11, 12)
	is("while it copies the code", (&run{seen: map[int]int64{}}).processes(list[:1], 10, true))
	list[1].Zombie, list[2].PPID = true, 1
	is("one that detaches", r.processes(list, 10, false), 10, 12)
	list[2].StartedAt, list[2].PGID = 900, 12
	is("a number that is now of another one", r.processes(list, 10, false), 10)
	list[0].StartedAt = 901
	is("its own number too", r.processes(list, 10, false))
}

// 0016, CA-16: a clash with something trun does not know keeps nobody apart.
func TestUnknownIsNotKeptApart(t *testing.T) {
	clash := Together{How: Clashed, Sign: outcome.DatabaseInUse}
	now := time.Now()
	for name, o := range map[string]*Overlap{
		"the other one is unknown": {Project: "web", Kind: "django", With: []Met{{Kind: "make", Unknown: true}}},
		"it is itself":             {Project: "web", Kind: "make", Unknown: true, With: []Met{{Kind: "django"}}},
	} {
		s := blank(t)
		if s.noteTogether(o, clash, now); len(s.keptApart(now)) != 0 {
			t.Errorf("%s: %+v", name, s.keptApart(now))
		}
	}
	s := blank(t)
	s.noteTogether(&Overlap{Project: "web", Kind: "django", With: []Met{{Kind: "make", Unknown: true}, {Kind: "pytest"}}}, clash, now)
	if got := s.keptApart(now); len(got) != 1 || got[0].Pair != plan.PairOf("web", "django", "", "pytest", "") {
		t.Errorf("the known one is: %+v", got)
	}
}

// 0016, R-5: only something unknown of its own folder may have left a file half written.
func TestMetInItsFolder(t *testing.T) {
	o := &Overlap{}
	for i, c := range []struct {
		x    plan.Job
		here bool
	}{{plan.Job{Folder: "a", Unknown: true}, true}, {plan.Job{Folder: "b", Unknown: true}, false}, {plan.Job{Folder: "a"}, false}} {
		c.x.ID = i + 1
		if o.meets(&c.x, "a"); o.With[i].Here != c.here || o.With[i].Unknown != c.x.Unknown || o.With[i].Says != c.x.Says {
			t.Errorf("%+v: %+v", c.x, o.With[i])
		}
	}
}
