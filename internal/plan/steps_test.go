package plan

import (
	"slices"
	"testing"
	"time"
)

// ran are long runs, one a day, given as the cores of each one and the ones it used.
func ran(cu ...float64) (r []Ran) {
	for i := 0; i < len(cu); i += 2 {
		r = append(r, Ran{Cores: int(cu[i]), Used: cu[i+1], Long: true, Ended: t0.AddDate(0, 0, i/2)})
	}
	return r
}

const every = 1 << 10 // a command whose workers trun sets

// 0011, CA-1 to CA-3 and CA-6: the step of a command is where its runs leave it.
func TestStepOf(t *testing.T) {
	short := func(r []Ran) []Ran {
		for i := range r[len(r)-2:] {
			r[len(r)-2+i].Long = false
		}
		return r
	}
	fits := func(r []Ran, cores int) []Ran {
		return append(r, Ran{Cores: cores, Fits: true, Ended: r[len(r)-1].Ended})
	}
	for what, c := range map[string]struct {
		runs    []Ran
		workers int
		most    int
		later   int // days after the first run
		step    int
	}{
		"without runs":                             {nil, every, 8, 0, 2},
		"it used up its 2 cores":                   {ran(2, 2), every, 8, 0, 4},
		"and the 4 it got then":                    {ran(2, 2, 4, 3.9), every, 8, 1, 8},
		"not the 4":                                {ran(2, 2, 4, 3.1), every, 8, 1, 4},
		"1.2 of 2":                                 {ran(2, 1.2), every, 8, 0, 2},
		"twice few of 8: down":                     {ran(2, 2, 4, 3.9, 8, 5.2, 8, 5.2), every, 8, 3, 4},
		"twice in three":                           {ran(2, 2, 4, 3.9, 8, 5.2, 8, 7.9, 8, 5.2), every, 8, 4, 4},
		"once is not enough":                       {ran(2, 2, 4, 3.9, 8, 5.2, 8, 7.9), every, 8, 3, 8},
		"nor twice in four":                        {ran(2, 2, 4, 3.9, 8, 5.2, 8, 7.9, 8, 7.9, 8, 5.2), every, 8, 5, 8},
		"it does not go up again":                  {ran(2, 2, 4, 3.9, 8, 5.2, 8, 5.2, 4, 3.9, 4, 3.9), every, 8, 20, 4},
		"until 30 days later":                      {append(ran(2, 2, 4, 3.9, 8, 5.2, 8, 5.2), Ran{Cores: 4, Used: 3.9, Long: true, Ended: t0.AddDate(0, 0, 34)}), every, 8, 34, 8},
		"29 days later, not yet":                   {append(ran(2, 2, 4, 3.9, 8, 5.2, 8, 5.2), Ran{Cores: 4, Used: 3.9, Long: true, Ended: t0.AddDate(0, 0, 32)}), every, 8, 32, 4},
		"nor with one that had 8 all the same":     {ran(2, 2, 4, 3.9, 8, 5.2, 8, 5.2, 8, 7.9), every, 8, 4, 4},
		"83 % is using it up":                      {ran(2, 2, 4, 3.3), every, 8, 1, 8},
		"and 75 % is not few":                      {ran(2, 2, 4, 3.9, 8, 6, 8, 6), every, 8, 3, 8},
		"broken twice after a second":              {short(ran(2, 2, 4, 3.9, 8, 7.9, 8, 0.5, 8, 0.5)), every, 8, 4, 8},
		"all of them short":                        {short(ran(2, 2, 4, 3.9)), every, 8, 1, 2},
		"with fewer than its step it says nothing": {ran(2, 2, 4, 3.9, 2, 1, 2, 1, 3, 1), every, 8, 4, 8},
		"the ones that took it there are too old":  {ran(8, 7.9), every, 8, 0, 8},
		"up to 4 there":                            {ran(2, 2, 4, 3.9), every, 4, 1, 4},
		"few of 4, twice, there":                   {ran(2, 2, 4, 2.2, 4, 2.2), every, 4, 2, 2},
		"it cannot give more":                      {ran(2, 2), every, 2, 0, 2},
		"from an earlier version":                  {ran(2, 2), every, 0, 0, 0},
		"-n 6":                                     {ran(2, 2, 4, 3.9), 6, 8, 1, 6},
		"-n 6 using 2 of 6":                        {ran(2, 2, 4, 3.9, 6, 2, 6, 2), 6, 8, 3, 4},
		"-n 4":                                     {ran(2, 2, 4, 3.9), 4, 8, 1, 4},
		"-n 3":                                     {ran(2, 2), 3, 8, 0, 3},
		"the same code only passes with 2":         {fits(ran(2, 2, 4, 3.9, 8, 7.9), 2), every, 8, 3, 2},
		"with 3: the highest that is not above":    {fits(ran(2, 2, 4, 3.9, 8, 7.9), 3), every, 8, 3, 2},
		"with 5":                                   {fits(ran(2, 2, 4, 3.9, 8, 7.9), 5), every, 8, 3, 4},
		"a second one does not lift the first":     {append(fits(fits(ran(2, 2, 4, 3.9), 2), 4), ran(2, 2, 2, 2, 2, 2)...), every, 8, 5, 2},
		"two that are far apart":                   {append(ran(8, 5.2), Ran{Cores: 8, Used: 5.2, Long: true, Ended: t0.AddDate(0, 0, 40)}), every, 8, 41, 8},
		"and it does not go up, however much it uses up its 2": {append(fits(ran(2, 2, 4, 3.9), 2), ran(2, 2, 2, 2, 2, 2)...), every, 8, 5, 2},
	} {
		if s := StepOf(c.runs, ran(2, 2), "vitest", c.workers, &Machine{Name: "nuc", Budget: 12, TestCores: c.most}, t0.AddDate(0, 0, c.later)); c.runs != nil && s.Cores != c.step {
			t.Errorf("%s: %d (%s), and it should be %d", what, s.Cores, s.Why, c.step)
		}
	}
}

// 0011, CA-8: a command nobody has seen has the step of its runner in the project, up to 4.
func TestStepOfItsRunner(t *testing.T) {
	for what, c := range map[string]struct {
		mine, alike []Ran
		step        int
		why         string
	}{
		"the last one used them up":    {nil, ran(2, 1.9), 4, "the last long pytest of this project used up 2"},
		"all of them at 8":             {nil, ran(8, 7.9), 4, "the last long pytest of this project used 7.9 of 8"},
		"never 8":                      {nil, ran(2, 2, 4, 3.9), 4, "the last long pytest of this project used 3.9 of 4"},
		"none has":                     {nil, nil, 2, "it has had no run of more than a minute yet"},
		"it only has short runs":       {[]Ran{{Cores: 2, Used: 2, Ended: t0}}, ran(2, 2), 2, "it has had no run of more than a minute yet"},
		"its own":                      {ran(2, 2, 4, 3.8), ran(2, 1), 8, "it used up 4 the last time"},
		"few, twice":                   {ran(4, 2, 4, 2), nil, 2, "it used only 2 of 4; it stays there until " + t0.AddDate(0, 0, 31).Format("2 Jan")},
		"it failed there with more":    {append(ran(4, 4), Ran{Cores: 2, Fits: true, Ended: t0}), nil, 2, "it went worse with more than 2; it stays there until " + t0.AddDate(0, 0, 30).Format("2 Jan")},
		"it only got the cores left":   {ran(3, 2.9), ran(2, 2), 4, "the last long pytest of this project used up 2"},
		"and it already had its own":   {ran(2, 1.2, 3, 2.9), ran(2, 2), 2, "it used 1.2 of 2 the last time"},
		"another one failed with 8":    {nil, append(ran(2, 2, 4, 3.9), Ran{Cores: 4, Fits: true, Ended: t0.AddDate(0, 0, 2)}), 4, "another pytest of this project went worse with more than 4 on " + t0.AddDate(0, 0, 2).Format("2 Jan")},
		"another one failed with more": {nil, append(ran(2, 2), Ran{Cores: 2, Fits: true, Ended: t0}), 2, "another pytest of this project went worse with more than 2; it stays there until " + t0.AddDate(0, 0, 30).Format("2 Jan")},
	} {
		if s := StepOf(c.mine, c.alike, "pytest", every, &Machine{Name: "nuc", Budget: 12, TestCores: 8}, t0.AddDate(0, 0, 3)); s.Cores != c.step || s.Why != c.why {
			t.Errorf("%s: %+v", what, s)
		}
	}
}

// 0011, R-10: why one that uses up its cores gets no more on a machine.
func TestWhyNoMore(t *testing.T) {
	for what, c := range map[string]struct {
		runs    []Ran
		workers int
		m       Machine
		why     string
	}{
		"its setting":             {ran(2, 2), every, Machine{Budget: 12, TestCores: 2}, "it is the most nuc gives a test (admission.test_cores_max)"},
		"also of a new one":       {nil, every, Machine{Budget: 12, TestCores: 2}, "it is the most nuc gives a test (admission.test_cores_max)"},
		"its budget":              {ran(2, 2, 4, 3.9), every, Machine{Budget: 6, TestCores: 8}, "it is the most that fits in two thirds of the 6 cores nuc has for trun"},
		"a budget between two":    {ran(2, 2, 4, 3.9), every, Machine{Budget: 9, TestCores: 8}, "it is the most that fits in two thirds of the 9 cores nuc has for trun"},
		"it failed long ago":      {[]Ran{{Cores: 2, Fits: true, Ended: t0}}, every, Machine{Budget: 12, TestCores: 8}, "it went worse with more than 2 on " + t0.Format("2 Jan")},
		"its command":             {ran(2, 2, 4, 3.9), 4, Machine{Budget: 12, TestCores: 8}, "its command says 4 workers"},
		"it does not use them up": {ran(2, 2, 4, 3.1), every, Machine{Budget: 6, TestCores: 8}, "it used 3.1 of 4 the last time"},
		"nor would it use more":   {ran(2, 2, 4, 3.9, 8, 7.9), every, Machine{Budget: 12, TestCores: 8}, "it used 7.9 of 8 the last time"},
		"30 days have passed":     {append(ran(4, 2, 4, 2), Ran{Cores: 2, Used: 1.5, Long: true, Ended: t0.AddDate(0, 0, 40)}), every, Machine{Budget: 12, TestCores: 8}, "it used 1.5 of 2 the last time"},
	} {
		if c.m.Name = "nuc"; StepOf(c.runs, nil, "pytest", c.workers, &c.m, t0.AddDate(0, 0, 41)).Why != c.why {
			t.Errorf("%s: %+v", what, StepOf(c.runs, nil, "pytest", c.workers, &c.m, t0.AddDate(0, 0, 41)))
		}
	}
}

// 0011, R-7: what it is said that it gets is a step, and not the cores it passed with.
func TestDown(t *testing.T) {
	for _, c := range [][3]int{{every, 2, 2}, {every, 3, 2}, {every, 1, 2}, {every, 5, 4}, {6, 7, 6}, {3, 2, 2}} {
		if n := Down(c[0], c[1]); n != c[2] {
			t.Errorf("%v: %d", c, n)
		}
	}
}

func TestIsLong(t *testing.T) { // 0011, R-2 and CA-3
	for _, c := range []struct {
		lasts, cpu time.Duration
		long       bool
	}{{20 * time.Second, 30 * time.Second, false}, {5 * time.Minute, 10 * time.Minute, true}, {55 * time.Second, 121 * time.Second, true}, {61 * time.Second, time.Second, true}} {
		if IsLong(c.lasts, c.cpu) != c.long {
			t.Errorf("%+v", c)
		}
	}
}

// climbing is a test of a project of its own that asks for 2 cores and may get more.
func climbing(id, step int, expected float64) *Job {
	x := using(id, 2, 0)
	x.Steps = map[string]Step{AnyMachine: {Cores: step, Expected: TenthsOf(expected)}}
	return x
}

func roomy(budget int, taken float64) (*Plan, *Machine) {
	p, m := machineTaking(budget, taken)
	m.TestCores, m.FreeRAM, p.U.FreeRAM = 8, 60, 15
	return p, m
}

// 0011, CA-1, CA-4, CA-6, CA-7 and CA-14: how many it gets when its turn comes.
func TestClimbs(t *testing.T) {
	for what, c := range map[string]struct {
		budget   int
		taken    float64
		step     int
		expected float64
		change   func(p *Plan, m *Machine)
		granted  int
		takes    float64
	}{
		"an idle machine":                   {12, 0, 4, 0, nil, 4, 4},
		"8 of 12":                           {12, 0, 8, 0, nil, 8, 8},
		"what it is known to use":           {12, 0, 4, 3.3, nil, 4, 3.3},
		"only that has to fit":              {12, 6, 8, 5.5, nil, 8, 5.5},
		"3 left":                            {12, 9, 8, 0, nil, 3, 3},
		"3 left, and it uses 5.2":           {12, 9, 8, 5.2, nil, 3, 3},
		"3.5 left: whole cores":             {12, 8.5, 8, 0, nil, 3, 3},
		"2 left":                            {12, 10, 8, 0, nil, 2, 2},
		"1 left":                            {12, 11, 8, 0, nil, 1, 1},
		"never more than two thirds":        {6, 0, 8, 0, nil, 4, 4},
		"nor with a budget of 9":            {9, 0, 6, 0, nil, 6, 6},
		"little memory":                     {12, 0, 8, 0, func(p *Plan, m *Machine) { m.FreeRAM = 29 }, 2, 2},
		"enough":                            {12, 0, 8, 0, func(p *Plan, m *Machine) { m.FreeRAM = 30 }, 8, 8},
		"it is not known how much there is": {12, 0, 8, 0, func(p *Plan, m *Machine) { m.FreeRAM = -1 }, 8, 8},
		"the CPU at 75 %":                   {12, 0, 8, 0, func(p *Plan, m *Machine) { p.MeasureCPU(m, 75) }, 2, 2},
		"above the limit and idle":          {12, 0, 8, 0, func(p *Plan, m *Machine) { p.MeasureCPU(m, 95) }, 1, 1},
		"test_cores_max = 4":                {12, 0, 8, 7, func(p *Plan, m *Machine) { m.TestCores = 4 }, 4, 4},
		"test_cores_max = 2":                {12, 0, 8, 7, func(p *Plan, m *Machine) { m.TestCores = 2 }, 2, 2},
		"an earlier version":                {12, 0, 8, 7, func(p *Plan, m *Machine) { m.TestCores = 0 }, 2, 2},
		"reserving what it is granted":      {12, 0, 8, 5, func(p *Plan, m *Machine) { m.ByUse = false }, 8, 8},
		"its jobs hold almost twice":        {12, 0, 8, 1, func(p *Plan, m *Machine) { m.Guests = []*Job{{ID: 7, Origin: "x", Granted: 19, Takes: 10}} }, 5, 5},
	} {
		p, m := roomy(c.budget, c.taken)
		p.U.High, p.U.Low = 85, 70
		if c.change != nil {
			c.change(p, m)
		}
		x := climbing(1, c.step, c.expected)
		p.Enqueue(x)
		p.Evaluate(t0)
		if x.Granted != c.granted || x.Takes != TenthsOf(c.takes) {
			t.Errorf("%s: %d cores, takes %s", what, x.Granted, x.Takes)
		}
		why := map[string]string{"little memory": "less than 30 % of its memory is available", "the CPU at 75 %": "its CPU is at 75 %", "3 left": noRoom, "3 left, and it uses 5.2": noRoom,
			"3.5 left: whole cores": noRoom, "2 left": noRoom, "1 left": noRoom, "its jobs hold almost twice": noRoom}[what]
		if x.Fewer != why {
			t.Errorf("%s: %q", what, x.Fewer)
		}
	}
}

// 0011, R-4: twice the budget counts the ones that are about to get in too, and a job behind that uses
// the same as the one that gets in does not get in with it.
func TestClimbsWithinTheLimit(t *testing.T) {
	p, m := roomy(12, 0)
	m.Guests = []*Job{{ID: 7, Origin: "x", Granted: 14, Takes: 10}}
	first := using(8, 4, 0.5)
	first.Origin = "x"
	p.Turns = []*Turn{{Job: first, Since: t0, last: t0.Add(time.Second)}}
	x := climbing(1, 8, 1)
	x.QueuedAt = t0.Add(time.Millisecond)
	p.Enqueue(x)
	if p.Evaluate(t0.Add(time.Second)); x.Granted != 6 {
		t.Errorf("%d cores: 24 at once are the most, 14 are granted and 4 are kept", x.Granted)
	}

	p, _ = roomy(12, 3)
	x, y := climbing(1, 8, 0), using(2, 2, 0)
	y.Project, y.Folder, y.Waited = x.Project, "copy", []Wait{{Cause: CauseCores, MS: 900}}
	x.Mode, y.Mode, x.UsesHere, y.UsesHere = "", "", []string{"db"}, []string{"db"}
	p.Enqueue(x)
	p.Enqueue(y)
	if p.Evaluate(t0); x.Granted != 8 {
		t.Errorf("%d cores: the one behind would wait for it all the same", x.Granted)
	}

	p, m = roomy(12, 0)
	m.Guests = []*Job{{ID: 7, Origin: "x", Granted: 14, Takes: 10}}
	x, y = climbing(1, 8, 1), using(2, 4, 0.5)
	y.Waited = []Wait{{Cause: CauseCores, MS: 900}}
	p.Enqueue(x)
	p.Enqueue(y)
	p.U.Spacing = time.Second
	if p.Evaluate(t0); x.Granted != 6 {
		t.Errorf("%d cores: of the 10 there are up to 24, 4 are for the one behind", x.Granted)
	}
}

// 0011, R-4: the ones that wait for room on this machine do not matter to a job that goes to another one.
func TestClimbsElsewhere(t *testing.T) {
	p, n, c, m := group(12, 1, 1)
	c.NotTaking, n.TestCores, n.FreeRAM, m.FreeRAM = "busy", 8, 60, 60
	other := using(9, 8, 0)
	other.Origin = "x"
	p.turn(other, t0.Add(time.Second)).held = true
	x := climbing(1, 8, 0)
	x.QueuedAt = t0
	if on := goes(t, p, x); on != "nuc" || x.Granted != 8 {
		t.Errorf("%s with %d cores", on, x.Granted)
	}
}

// 0011, CA-4: the room of those behind that have been waiting is theirs.
func TestClimbsAndThoseBehind(t *testing.T) {
	for what, c := range map[string]struct {
		behind  func(x *Job)
		granted int
	}{
		"it waits for cores":         {func(x *Job) { x.Waited = []Wait{{Cause: CauseCores, MS: 900}} }, 6},
		"it is waiting for them now": {func(x *Job) { x.Cause = Wait{Cause: CauseCores} }, 6},
		"and for the pause now":      {func(x *Job) { x.Cause = Wait{Cause: CausePause} }, 8},
		"it is asking another machine for room": {func(x *Job) {
			x.Waited, x.Reserving = []Wait{{Cause: CauseCores, MS: 900}}, true
		}, 8},
		"it is expected to use 1.5":        {func(x *Job) { x.Waited, x.Expected = []Wait{{Cause: CauseTurn, MS: 900}}, 15 }, 8},
		"it has only waited for the pause": {func(x *Job) { x.Waited = []Wait{{Cause: CausePause, MS: 900}} }, 8},
		"it has just arrived":              {func(x *Job) {}, 8},
		"it waits for something in use": {func(x *Job) {
			x.Waited, x.Project, x.Mode, x.Max = []Wait{{Cause: CauseResource, MS: 900}}, "there", "repo", 1
		}, 8},
		"this very job fills the limit of its project": {func(x *Job) {
			x.Waited, x.Project, x.Mode, x.Max = []Wait{{Cause: CauseCores, MS: 900}}, climbing(1, 8, 0).Project, "repo", 1
		}, 8},
		"it cannot run here": {func(x *Job) { x.Waited, x.Requires = []Wait{{Cause: CauseCores, MS: 900}}, []string{"docker"} }, 8},
	} {
		p, m := roomy(12, 2)
		p.Machines[0].Guests = nil
		m.every()[0].Mode, m.every()[0].Max = "repo", 1
		x, y := climbing(1, 8, 0), using(2, 4, 0)
		c.behind(y)
		p.Enqueue(x)
		p.Enqueue(y)
		p.U.Spacing = time.Second // the other one cannot get in at the same time
		p.Evaluate(t0)
		if x.Granted != c.granted || (x.Fewer == "others are waiting for the rest") != (c.granted < 8) {
			t.Errorf("%s: %d, %s", what, x.Granted, x.Fewer)
		}
	}
}

// 0011, R-4 and R-5: the machine where it runs is the one that says how many, with its own queue.
func TestCedeClimbs(t *testing.T) {
	guest := func(id int) *Job {
		x := climbing(id, 8, 5.5)
		x.Origin = "nuc"
		return x
	}
	p, m := roomy(12, 0)
	if g := p.Cede(guest(1), t0); g.Cores != 8 || g.Takes != TenthsOf(5.5) || m.Taken() != TenthsOf(5.5) {
		t.Errorf("%+v", g)
	}
	p, _ = roomy(12, 10.5)
	if g := p.Cede(guest(1), t0); g.Cores != 1 {
		t.Errorf("what it asks for does not fit: %+v", g)
	}
	p, _ = roomy(12, 2)
	x := using(3, 4, 0)
	x.Waited = []Wait{{Cause: CauseCores, MS: 900}}
	x.QueuedAt = t0.Add(time.Second)
	p.Enqueue(x)
	if g := p.Cede(guest(1), t0); g.Cores != 8 { // it uses 5.5, and 6 are left to it
		t.Errorf("%+v", g)
	}
	// The ones ahead are not behind: they get what is theirs, and it is not taken twice.
	p, m = roomy(12, 2)
	m.TestCores = 8
	ahead := using(4, 2, 0)
	ahead.Origin = "nuc"
	p.turn(ahead, t0).held = true
	all := func() *Job { // it uses all it is given
		x := guest(1)
		x.Steps = map[string]Step{AnyMachine: {Cores: 8}}
		return x
	}
	if g := p.Cede(all(), t0.Add(time.Second)); g.Cores != 8 {
		t.Errorf("with one ahead: %+v", g)
	}
	// What keeps it out is noted, and then it does not lose its room to one that climbs.
	for what, keep := range map[string]func(p *Plan, m *Machine){
		"no cores": func(p *Plan, m *Machine) { m.Guests = []*Job{{ID: 9, Origin: "x", Granted: 12, Takes: Cores(12)}} },
		"another ahead": func(p *Plan, m *Machine) {
			p.turn(ahead, t0).held = true
			m.Guests = []*Job{{ID: 9, Origin: "x", Granted: 10, Takes: Cores(10)}}
		},
	} {
		p, m = roomy(12, 0)
		m.Guests = nil
		x := using(5, 4, 0)
		x.Origin = "nuc"
		keep(p, m)
		if g := p.Cede(x, t0.Add(time.Second)); g.Cores != 0 || !p.turn(x, t0.Add(time.Second)).held {
			t.Errorf("%s: %+v, and it is not noted", what, g)
		}
	}
	// A turn that has only waited for the pause does not count; one that found no cores does.
	for _, held := range []bool{false, true} {
		p, m = roomy(12, 2)
		m.TestCores = 8
		one := guest(1)
		one.Steps = map[string]Step{AnyMachine: {Cores: 8}}
		p.turn(one, t0)
		other := using(2, 4, 0)
		other.Origin = "nuc"
		p.turn(other, t0.Add(time.Second)).held = held
		if g := p.Cede(one, t0.Add(2*time.Second)); g.Cores != map[bool]int{false: 8, true: 6}[held] {
			t.Errorf("held %v: %+v", held, g)
		}
	}
}

// 0011, R-4: its machine is chosen by the 2 it asks for.
func TestChosenByWhatItAsks(t *testing.T) {
	p, n, c, _ := group(3, 12, 6)
	for _, m := range p.Machines {
		m.TestCores = 8
	}
	x := climbing(1, 8, 0)
	if m := goes(t, p, x); m != "nuc" || n.TestCores != 8 || c.TestCores != 8 {
		t.Error(m)
	}
	if on := StepsOn(6, 8); !slices.Equal(on, []int{2, 4, 6}) {
		t.Error(on)
	}
}
