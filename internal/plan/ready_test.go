package plan

import (
	"strings"
	"testing"
	"time"
)

// needs is a job that uses a recipe with pytest.
func needs(id int, recipe string) *Job {
	x := tr(id, "a", 1)
	x.Needs, x.Setting, x.Around = []Need{{recipe, "pytest"}}, "s", "a"
	return x
}

// prepares says that a machine tries recipes, and how they are on it.
func prepares(m *Machine, rs ...Ready) {
	m.ByRecipe = true
	for i := range rs {
		rs[i].Project, rs[i].Setting, rs[i].Around = "a", "s", "a"
	}
	m.Recipes = rs
}

// 0007, R-8, R-9, R-15, R-16 and CA-16: where a job goes by how its recipe is on each machine.
func TestStages(t *testing.T) {
	ready, broken := Ready{Recipe: "r", Runner: "pytest", State: Prepared}, Ready{Recipe: "r", Runner: "pytest", State: Broken, Cause: "KeyError"}
	installs := Ready{Recipe: "r", State: Broken, Install: true, Cause: "pip: no matching distribution"}
	missing := Ready{Recipe: "r", State: Broken, Install: true, Missing: "python3.14", Cause: "it lacks Python 3.14"}
	for name, c := range map[string]struct {
		nuc, pc []Ready
		job     func(x *Job)
		q       string
	}{
		"not tried anywhere: here":                 {nil, nil, nil, "mac"},
		"ready on one":                             {[]Ready{ready}, nil, nil, "nuc"},
		"not known counts as ready":                {nil, []Ready{{Recipe: "r", Runner: "pytest", State: Unchecked}}, nil, "pc"},
		"broken on one, ready on the other":        {[]Ready{broken}, []Ready{ready}, nil, "pc"},
		"the state of another recipe says nothing": {[]Ready{{Recipe: "x", Runner: "pytest", State: Broken}, ready}, nil, nil, "nuc"},
		"nor that of another runner":               {[]Ready{{Recipe: "r", Runner: "django", State: Broken}, ready}, nil, nil, "nuc"},
		"an installation is for all the runners":   {[]Ready{installs}, []Ready{installs}, nil, "mac"},
		"--host does not look at it":               {[]Ready{installs}, nil, func(x *Job) { x.Host = "nuc" }, "nuc"},
		"only they can: it waits for the trial":    {nil, nil, func(x *Job) { x.Requires = []string{"flutter"} }, "wait"},
		"only they can, and it did not install":    {nil, []Ready{installs}, func(x *Job) { x.Requires = []string{"flutter"} }, NotInstalled},
		"only they can, and a program is missing":  {nil, []Ready{missing}, func(x *Job) { x.Requires = []string{"flutter"} }, NoProgram},
		"only the check failed: it goes there":     {nil, []Ready{broken}, func(x *Job) { x.Requires = []string{"flutter"} }, "pc"},
		"nothing installed here, being tried":      {nil, nil, func(x *Job) { x.NotHere, x.Bare = "its dependencies", true }, "wait"},
		"nothing installed here, ready there":      {[]Ready{ready}, nil, func(x *Job) { x.NotHere, x.Bare = "its dependencies", true }, "nuc"},
		"it tries nothing and only they can":       {nil, nil, func(x *Job) { x.Requires, x.NoTrial = []string{"flutter"}, true }, "pc"},
		"it tries nothing: here":                   {nil, nil, func(x *Job) { x.NoTrial = true }, "mac"},
		"the Python of here is not announced":      {nil, nil, func(x *Job) { x.Tools = []string{"python3.14"} }, "mac"},
		"nothing installed here, broken there":     {[]Ready{broken}, []Ready{installs}, func(x *Job) { x.NotHere, x.Bare = "its dependencies", true }, "mac"},
	} {
		p, n, pc, _ := group(6, 6, 6)
		prepares(n, c.nuc...)
		prepares(pc, c.pc...)
		x := needs(1, "r")
		if c.job != nil {
			c.job(x)
		}
		if got := goes(t, p, x); got != c.q {
			t.Errorf("%s: %s, %s", name, got, x.Reason)
		}
	}
	p, n, _, _ := group(6, 0, 6) // an earlier version installs on its own
	if x := needs(1, "r"); goes(t, p, x) != "nuc" || n.ByRecipe {
		t.Error("an earlier version of trun is not asked for trials")
	}
}

// R-14: a state stops holding when what it depends on changes.
func TestStageHolds(t *testing.T) {
	for name, c := range map[string]struct {
		r Ready
		q stage
	}{
		"ready":                         {Ready{State: Prepared, Setting: "s"}, prepared},
		"other test values":             {Ready{State: Prepared, Setting: "x"}, pending},
		"broken, other files":           {Ready{State: Broken, Setting: "s", Around: "x"}, pending},
		"ready, other files":            {Ready{State: Prepared, Setting: "s", Around: "x"}, prepared},
		"expired":                       {Ready{State: Broken, Setting: "s", Around: "a", Expires: t0.Add(-1)}, pending},
		"installing depends on neither": {Ready{State: Broken, Install: true}, broken},
		"what was missing is there now": {Ready{State: Broken, Install: true, Missing: "node"}, pending},
		"it is still missing":           {Ready{State: Broken, Install: true, Missing: "python3.14"}, broken},
		"cancelled":                     {Ready{State: Cancelled}, cancelled},
	} {
		_, n, _, _ := group(6, 6, 6)
		c.r.Project, c.r.Recipe = "a", "r"
		n.ByRecipe, n.Recipes = true, []Ready{c.r}
		if s, _ := needs(1, "r").stage(n, t0); s != c.q {
			t.Errorf("%s: %d", name, s)
		}
	}
	_, n, _, _ := group(6, 6, 6)
	prepares(n, Ready{Recipe: "r", Runner: "pytest", State: Broken}, Ready{Recipe: "r", State: Trying})
	if s, r := needs(1, "r").stage(n, t0); s != pending || r.State != Trying {
		t.Error("a trial says more than what was known before it")
	}
}

// R-9 and R-16: the reason says who prepares it and since when, and it ends if nobody does.
func TestWaitsForTheTrial(t *testing.T) {
	p, n, pc, _ := group(6, 6, 6)
	prepares(n)
	prepares(pc, Ready{Recipe: "r", State: Trying, When: t0.Add(-47 * time.Second)})
	x := needs(1, "r")
	x.Requires = []string{"flutter"}
	if goes(t, p, x) != "wait" || x.Reason != "pc is preparing a's environment, 40 s" || x.Cause.Cause != CauseTrial {
		t.Fatalf("%q %+v", x.Reason, x.Cause)
	}
	evaluate(p, t0.Add(time.Hour))
	if x.End != "" {
		t.Fatal("while it is being tried, it waits")
	}
	pc.Recipes = nil
	x.TrialRefused("pc", "its CPU is at 95 %")
	evaluate(p, t0.Add(time.Hour))
	if x.Reason != "pc has to prepare a's environment first: its CPU is at 95 %" || x.End != "" {
		t.Fatal(x.Reason)
	}
	evaluate(p, t0.Add(time.Hour+p.Waits))
	if x.End != NoReply {
		t.Fatalf("%q %s", x.End, x.Reason)
	}
}

// R-8: where a trial is asked for.
func TestWants(t *testing.T) {
	p, n, pc, _ := group(6, 6, 6)
	prepares(n)
	prepares(pc)
	want := func(x *Job, q string) {
		t.Helper()
		var r []string
		for _, m := range p.Wants(x, t0) {
			r = append(r, m.Key)
		}
		if s := strings.Join(r, " "); s != q {
			t.Errorf("%s: %q", q, s)
		}
	}
	want(needs(1, "r"), "nuc pc")
	n.HeldBack = true // when to start is for that machine to say
	want(needs(1, "r"), "nuc pc")
	n.SwitchedOff = true
	want(needs(1, "r"), "pc")
	prepares(pc, Ready{Recipe: "r", Runner: "pytest", State: Unchecked})
	want(needs(1, "r"), "")
	there, here := needs(1, "r"), needs(1, "r")
	there.Machine, there.Granted, here.Machine, here.Granted = "pc", 1, "mac", 1
	want(there, "")
	want(here, "pc")
	for _, s := range []string{Trying, Prepared, Broken, Cancelled} {
		prepares(pc, Ready{Recipe: "r", Runner: "pytest", State: s})
		want(needs(1, "r"), "")
	}
	prepares(pc)
	for _, f := range []func(x *Job){func(x *Job) { x.Host = "pc" }, func(x *Job) { x.NoTrial = true }, func(x *Job) { x.Needs = nil }, func(x *Job) { x.Requires = []string{"macos"} },
		func(x *Job) { x.Avoid = map[string]string{"pc": "cut off"} }} {
		x := needs(1, "r")
		f(x)
		want(x, "")
	}
}

// R-10, CA-15 and CA-17: when a machine starts a trial, and with how much.
func TestCedeTrial(t *testing.T) {
	for name, c := range map[string]struct {
		set    func(p *Plan, m *Machine)
		cores  int
		reason string
	}{
		"free":                            {nil, 2, ""},
		"held back, with nothing of trun": {func(_ *Plan, m *Machine) { m.HeldBack, m.CPU = true, 95 }, 1, ""},
		"held back, with a job":           {func(p *Plan, m *Machine) { goes(t, p, tr(1, "b", 1)); m.HeldBack, m.CPU = true, 95 }, 0, "its CPU is at 95 %"},
		"little memory, with a job":       {func(p *Plan, m *Machine) { goes(t, p, tr(1, "b", 1)); p.U.FreeRAM, m.FreeRAM = 10, 5 }, 0, "it has little memory left"},
		"one core left":                   {func(p *Plan, _ *Machine) { goes(t, p, tr(1, "b", 5)) }, 1, ""},
		"full":                            {func(p *Plan, _ *Machine) { goes(t, p, tr(1, "b", 6)) }, 0, "it does not have enough free cores"},
		"another job of the project":      {func(p *Plan, _ *Machine) { goes(t, p, tr(1, "a", 1)) }, 2, ""},
		"its copy is in use":              {func(p *Plan, _ *Machine) { x := tr(1, "b", 1); x.Folder = "copy"; goes(t, p, x) }, 0, "another job uses its copy"},
		"another trial":                   {func(p *Plan, _ *Machine) { p.CedeTrial(tr(1, "b", 1), t0) }, 0, "it is preparing b's environment"},
		"low on disk":                     {func(_ *Plan, m *Machine) { m.NotTaking = "it is low on disk" }, 0, "it is low on disk"},
		"switched off":                    {func(_ *Plan, m *Machine) { m.SwitchedOff = true }, 0, "\"Use\" is switched off"},
		"paused":                          {func(p *Plan, _ *Machine) { p.Paused = true }, 0, "the queue is paused"},
	} {
		p, m := newOne(6)
		m.FreeRAM = -1
		if c.set != nil {
			c.set(p, m)
		}
		x := needs(9, "r")
		x.Folder = "copy"
		before := m.granted()
		if g := p.CedeTrial(x, t0); g.Cores != c.cores || g.Reason != c.reason || m.granted() != before+c.cores || m.granted() > m.Budget {
			t.Errorf("%s: %+v, %d in use", name, g, m.granted())
		}
	}
}
