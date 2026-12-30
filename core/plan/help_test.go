package plan

import (
	"testing"
	"time"
)

// suite is a test suite of a project that shares nothing.
func suite(id int, project string, n int) *Job {
	return &Job{ID: id, Project: project, Folder: project, Mode: "resource", Requested: n, Runner: "pytest", Kind: "pytest"}
}

func keys(ms []*Machine) (r string) {
	for _, m := range ms {
		r += m.Key + " "
	}
	return r
}

// 0015, R-4: which machines are asked for help, and in which order.
func TestHelpers(t *testing.T) {
	for what, c := range map[string]struct {
		change func(p *Plan, x *Job, n, c, m *Machine)
		want   string
	}{
		"the other two, in order":            {func(*Plan, *Job, *Machine, *Machine, *Machine) {}, "pc mac "},
		"one takes no jobs":                  {func(_ *Plan, _ *Job, _, c, _ *Machine) { c.NotTaking = "offline" }, "mac "},
		"one is not used":                    {func(_ *Plan, _ *Job, _, c, _ *Machine) { c.SwitchedOff = true }, "mac "},
		"one is of an earlier version":       {func(_ *Plan, _ *Job, _, c, _ *Machine) { c.ByFile = false }, "mac "},
		"one lacks a program":                {func(_ *Plan, x *Job, _, _, _ *Machine) { x.Tools = []string{"flutter"} }, "pc "},
		"it is no good there":                {func(_ *Plan, x *Job, _, c, _ *Machine) { c.Marks = []Mark{{Project: x.Project, Runner: "pytest"}} }, "mac "},
		"it has already failed there":        {func(_ *Plan, x *Job, _, _, _ *Machine) { x.Avoid = map[string]string{"pc": "cut off"} }, "mac "},
		"nothing is installed where it runs": {func(_ *Plan, x *Job, _, _, _ *Machine) { x.NotHere, x.Bare = "its dependencies", true }, "pc "},
		"its environment is not ready": {func(_ *Plan, x *Job, n, c, _ *Machine) {
			x.Needs, n.ByRecipe, c.ByRecipe = []Need{{Recipe: "r", Runner: "pytest"}}, true, true
			n.Recipes = []Ready{{Project: x.Project, Recipe: "r", Runner: "pytest", State: Prepared}}
		}, "mac "},
		"somebody is waiting for one": {func(p *Plan, _ *Job, _, _, _ *Machine) {
			o := suite(9, "b", 2)
			o.waitsFor = map[string]bool{"pc": true}
			p.Queue = append(p.Queue, o)
		}, "mac "},
		"and one waits for another job of its project": {func(p *Plan, _ *Job, _, _, _ *Machine) {
			o := suite(9, "b", 2)
			o.inTurn = map[string]bool{"pc": true}
			p.Queue = append(p.Queue, o)
		}, "pc mac "},
	} {
		p, n, pc, m := group(4, 4, 4)
		x := suite(1, "a", 2)
		if goes(t, p, x) != "nuc" {
			t.Fatal(what, x.Machine)
		}
		n.ByFile, pc.ByFile = true, true
		c.change(p, x, n, pc, m)
		if got := keys(p.Helpers(x, t0)); got != c.want {
			t.Errorf("%s: %q", what, got)
		}
	}
}

// 0015, R-4 and CA-4: a helper only gets in with room that nobody waits for, and keeps no turn.
func TestHelp(t *testing.T) {
	if w := waitFor(CauseTurn, &Job{ID: -5, Helps: true, Origin: "b"}); w.ID != 5 || w.From != "b" {
		t.Errorf("whoever waits for a helper waits for the job it helps with: %+v", w)
	}
	helper := func() *Job {
		x := suite(-1, "a", 2)
		x.Origin, x.Helps = "nuc", true
		return x
	}
	for what, c := range map[string]struct {
		change func(p *Plan, m *Machine)
		cores  int
		reason string
	}{
		"with room": {func(*Plan, *Machine) {}, 2, ""},
		"with less": {func(p *Plan, m *Machine) { goes(t, p, suite(5, "b", 3)) }, 1, ""},
		"full":      {func(p *Plan, m *Machine) { goes(t, p, suite(5, "b", 4)) }, 0, "not enough cores free on mac (4 of 4 taken)"},
		"one of here waits for room": {func(p *Plan, m *Machine) {
			goes(t, p, suite(5, "b", 4))
			goes(t, p, suite(6, "c", 2))
			p.Remove(Key{ID: 5}) // it has just ended, and nobody has been given its room yet
		}, 0, "#6 (pytest) is waiting for room"},
		"one of another machine waits for room": {func(p *Plan, m *Machine) {
			goes(t, p, suite(5, "b", 4))
			o := suite(6, "c", 2)
			o.Origin = "pc"
			p.Cede(o, t0)
			p.Remove(Key{ID: 5})
		}, 0, "another job (pytest) is waiting for room"},
		"one waits for another job of its project": {func(p *Plan, m *Machine) {
			a, b := suite(5, "b", 1), suite(6, "b", 1)
			a.Uses, a.UsesHere, b.Uses, b.UsesHere = []string{Common}, []string{Common}, []string{Common}, []string{Common}
			goes(t, p, a)
			goes(t, p, b)
		}, 2, ""},
		"its CPU is busy with something else": {func(p *Plan, m *Machine) { m.CPU, m.HeldBack = 99, true }, 0, "CPU held back on mac"},
		"the queue is paused":                 {func(p *Plan, m *Machine) { p.Paused = true }, 0, "the queue is paused"},
		"one has just got in":                 {func(p *Plan, m *Machine) { p.U.Spacing, m.lastAt = time.Second, t0 }, 0, "spacing between admissions"},
	} {
		p, m := newOne(4)
		c.change(p, m)
		x, turns := helper(), len(p.Turns)
		g := p.Help(x, t0)
		if g.Cores != c.cores || g.Reason != c.reason {
			t.Errorf("%s: %d cores, %q", what, g.Cores, g.Reason)
		}
		if len(p.Turns) != turns {
			t.Errorf("%s: it keeps a turn", what)
		}
		if in := m.jobs[x.key()] != nil; in != (c.cores > 0) {
			t.Errorf("%s: it is in, %v", what, in)
		}
	}
	// A machine that helps has those cores taken for the others too.
	p, n, _, _ := group(4, 4, 4)
	x := suite(-1, "a", 2)
	x.Helps = true
	p.Joins(x, "nuc", 3, Cores(3), t0)
	if n.Taken() != Cores(3) || x.Name() != "the help for #1" {
		t.Errorf("%s taken by %s", n.Taken(), x.Name())
	}
}
