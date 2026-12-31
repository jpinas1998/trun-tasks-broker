package plan

import (
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func newOne(budget int) (*Plan, *Machine) {
	p := &Plan{U: Thresholds{High: 85, Low: 70}, Waits: 10 * time.Minute}
	m := &Machine{Key: "mac", Name: "mac", Self: true, Budget: budget}
	p.Add(m)
	return p, m
}

// group: nuc, pc and this one (mac), in that order.
func group(nuc, pc, mac int) (p *Plan, n, c, m *Machine) {
	p = &Plan{U: Thresholds{High: 85, Low: 70}, Waits: 10 * time.Minute}
	n = &Machine{Key: "nuc", Name: "nuc", Budget: nuc, Capabilities: map[string]string{"linux": "", "node": "20.9.0"}}
	c = &Machine{Key: "pc", Name: "pc", Budget: pc, Capabilities: map[string]string{"linux": "", "node": "22.1.0", "flutter": ""}}
	m = &Machine{Key: "mac", Name: "mac", Self: true, Budget: mac, Capabilities: map[string]string{"macos": "", "node": ""}}
	p.Add(n)
	p.Add(c)
	p.Add(m)
	return p, n, c, m
}

func tr(id int, project string, n int) *Job {
	return &Job{ID: id, Project: project, Folder: project, Mode: "repo", Max: 1, Requested: n, Runner: "vitest"}
}

func ids(ts []*Job) (r []int) {
	for _, t := range ts {
		r = append(r, t.ID)
	}
	return
}

func waits(t *testing.T, got []*Job, want ...int) {
	t.Helper()
	if !slices.Equal(ids(got), want) {
		t.Fatalf("%v start, expected %v", ids(got), want)
	}
}

// evaluate hands out what fits. The machines that are asked although they are seen busy, to keep
// the turn there, say no, as they would.
func evaluate(p *Plan, now time.Time) (out []*Job) {
	for _, s := range p.Evaluate(now) {
		if s.knocks {
			p.Refuse(s, Refusal{Reason: s.Reason, Cause: s.Cause, Until: now.Add(askAgain)}, now)
		} else {
			out = append(out, s)
		}
	}
	return out
}

// queues a job and says which machine it is sent to; the others always accept.
func goes(t *testing.T, p *Plan, x *Job) string {
	t.Helper()
	p.Enqueue(x)
	for _, s := range evaluate(p, t0) {
		if s.Reserving {
			p.Confirm(s, s.Granted, 0, nil, t0)
		}
	}
	if x.End != "" {
		return x.End
	}
	if x.Machine == "" {
		return "wait"
	}
	return x.Machine
}

func TestCores(t *testing.T) { // RF-14
	p, m := newOne(6)
	a, b, c := tr(1, "a", 4), tr(2, "b", 4), tr(3, "c", 1)
	p.Enqueue(a)
	p.Enqueue(b)
	p.Enqueue(c)
	waits(t, p.Evaluate(t0), 1, 2)
	if a.Granted != 4 || b.Granted != 2 || m.granted() != 6 {
		t.Fatalf("granted %d and %d", a.Granted, b.Granted)
	}
	if !strings.Contains(c.Reason, "not enough cores free") {
		t.Error(c.Reason)
	}
	p.Remove(Key{"", 1})
	waits(t, p.Evaluate(t0), 3)
}

func TestHysteresis(t *testing.T) { // RF-15 and RF-17
	p, m := newOne(6)
	p.Enqueue(tr(1, "a", 2))
	waits(t, p.Evaluate(t0), 1)
	p.MeasureCPU(m, 90)
	b := tr(2, "b", 2)
	p.Enqueue(b)
	waits(t, p.Evaluate(t0))
	p.MeasureCPU(m, 75) // between thresholds: it is still held back
	waits(t, p.Evaluate(t0))
	if !strings.Contains(b.Reason, "CPU held back") {
		t.Error(b.Reason)
	}
	p.MeasureCPU(m, 69)
	waits(t, p.Evaluate(t0), 2)
	p.MeasureCPU(m, 95)
	p.Remove(Key{"", 1})
	p.Remove(Key{"", 2})
	c := tr(3, "c", 4)
	p.Enqueue(c)
	p.Enqueue(tr(4, "d", 4))
	waits(t, p.Evaluate(t0), 3) // with nothing running one gets in, with 1 core
	if c.Granted != 1 {
		t.Errorf("granted %d", c.Granted)
	}
}

func TestSpacing(t *testing.T) { // RF-16
	p, _ := newOne(6)
	p.U.Spacing = 1500 * time.Millisecond
	p.Enqueue(tr(1, "a", 1))
	p.Enqueue(tr(2, "b", 1))
	waits(t, p.Evaluate(t0), 1)
	waits(t, p.Evaluate(t0.Add(1400*time.Millisecond)))
	waits(t, p.Evaluate(t0.Add(1500*time.Millisecond)), 2)
}

func TestProject(t *testing.T) { // RF-18 and RF-19
	p, _ := newOne(6)
	a, b := tr(1, "a", 2), tr(2, "a", 2)
	b.Folder = "a-2"
	p.Enqueue(a)
	p.Enqueue(b)
	p.Enqueue(tr(3, "c", 2))
	waits(t, p.Evaluate(t0), 1, 3)
	if b.Reason != "waits for #1 (vitest) on mac: one job per project" {
		t.Error(b.Reason)
	}
	b.Mode = "worktree"
	waits(t, p.Evaluate(t0)) // the other one still says one per project, and both limits are met
	a.Mode = "worktree"
	waits(t, p.Evaluate(t0), 2)

	p, _ = newOne(6)
	for i := 1; i <= 3; i++ {
		x := tr(i, "a", 1)
		x.Max = 2
		p.Enqueue(x)
	}
	waits(t, p.Evaluate(t0), 1, 2)
}

func TestNobodyOvertakesByCapacity(t *testing.T) {
	p, _ := newOne(2)
	p.Enqueue(tr(1, "a", 2))
	p.Evaluate(t0)
	p.Enqueue(tr(2, "b", 2))
	c := tr(3, "c", 1)
	p.Enqueue(c)
	waits(t, p.Evaluate(t0))
	p.Bump(3)
	p.Remove(Key{"", 1})
	if e := p.Evaluate(t0); len(e) != 2 || e[0].ID != 3 {
		t.Errorf("moving up did not get ahead: %v", ids(e))
	}
	p, _ = newOne(2) // the first one waits for the spacing to pass: the second, behind it
	p.U.Spacing = time.Second
	p.Enqueue(tr(1, "a", 1))
	p.Evaluate(t0)
	b := tr(2, "b", 1)
	c = tr(3, "c", 1)
	p.Enqueue(b)
	p.Enqueue(c)
	waits(t, p.Evaluate(t0))
	if c.Reason != "it waits behind #2 (vitest) of b" {
		t.Error(c.Reason)
	}
}

func TestPause(t *testing.T) { // RF-21
	p, _ := newOne(4)
	p.Enqueue(tr(2, "b", 1))
	p.Paused = true
	waits(t, p.Evaluate(t0))
	p.Paused = false
	waits(t, p.Evaluate(t0), 2)
}

// CA-1: in my order, the first one that can give it everything.
func TestInMyOrder(t *testing.T) {
	p, _, _, _ := group(12, 6, 6)
	p.U.Spacing = 1500 * time.Millisecond // the pause does not change the order
	for i, q := range []string{"nuc", "nuc", "nuc", "pc", "mac"} {
		if m := goes(t, p, tr(i+1, string(rune('a'+i)), 4)); m != q {
			t.Errorf("%d goes to %s, not to %s", i+1, m, q)
		}
	}
	p, _, _, _ = group(4, 4, 4)
	for i, q := range []string{"nuc", "pc", "mac", "wait"} {
		if m := goes(t, p, tr(i+1, string(rune('a'+i)), 4)); m != q {
			t.Errorf("%d goes to %s, not to %s", i+1, m, q)
		}
	}
	// If none can give it everything, the first one with something free.
	p, _, _, _ = group(2, 3, 3)
	if m := goes(t, p, tr(1, "a", 4)); m != "nuc" {
		t.Error(m)
	}
	// The first one is busy with its own work: it goes to the second.
	p, n, _, _ := group(4, 4, 4)
	n.Guests = []*Job{{Origin: "pc", ID: 9, Project: "z", Folder: "pc:z", Granted: 3}}
	if m := goes(t, p, tr(1, "a", 4)); m != "pc" {
		t.Error(m)
	}
	p, n, _, _ = group(4, 4, 4)
	n.HeldBack, n.CPU = true, 99
	if m := goes(t, p, tr(1, "a", 4)); m != "pc" {
		t.Errorf("with the CPU busy: %s", m)
	}
}

// CA-2
func TestToFreest(t *testing.T) {
	p, _, _, _ := group(4, 8, 6)
	p.ToFreest = true
	for i, q := range []string{"pc", "pc", "mac", "pc", "nuc"} { // free: 4/8/6, 4/7/6, 4/5/6, 4/5/3, 4/4/3
		n := []int{1, 2, 3, 1, 1}[i]
		if m := goes(t, p, tr(i+1, string(rune('a'+i)), n)); m != q {
			t.Errorf("%d goes to %s, not to %s", i+1, m, q)
		}
	}
}

// CA-8: on another machine a copy is not shared, even if the project allows several at once.
func TestOneAtATimePerCopy(t *testing.T) {
	p, n, _, _ := group(8, 0, 8)
	a, b, c := tr(1, "a", 1), tr(2, "a", 1), tr(3, "a", 1)
	c.Folder = "a-2"
	for _, x := range []*Job{a, b, c} {
		x.Max = 3
	}
	if goes(t, p, a) != "nuc" || goes(t, p, b) != "mac" || goes(t, p, c) != "nuc" {
		t.Errorf("%s %s %s", a.Machine, b.Machine, c.Machine)
	}
	if n.granted() != 2 {
		t.Error(n.granted())
	}
}

// CA-10, CA-40: tools, marks and what happens when every machine is marked.
func TestToolsAndMarks(t *testing.T) {
	p, n, c, _ := group(8, 8, 8)
	f := tr(1, "app", 2)
	f.Tools, f.Runner = []string{"flutter"}, "flutter"
	if m := goes(t, p, f); m != "pc" {
		t.Error(m)
	}
	x := tr(2, "another", 2) // nobody has it: it runs here and fails as it would without trun
	x.Tools = []string{"ruby"}
	if m := goes(t, p, x); m != "mac" {
		t.Error(m)
	}
	n.Marks = []Mark{{Project: "web", Runner: "vitest", Reason: "it fails only there", Lock: "L", Toml: "T", Expires: t0.Add(time.Hour)}}
	web := func(id int) *Job { w := tr(id, "web", 1); w.Lock, w.Toml, w.Max = "L", "T", 9; return w }
	w := web(3)
	if m := goes(t, p, w); m != "pc" {
		t.Errorf("it does not respect the mark: %s", m)
	}
	for what, changes := range map[string]func(*Job){"another runner": func(w *Job) { w.Runner = "tsc" }, "another lockfile": func(w *Job) { w.Lock = "M" },
		"another .trun.toml": func(w *Job) { w.Toml = "U" }} {
		p.Remove(Key{"", 4})
		w := web(4)
		w.Folder = what
		changes(w)
		if m := goes(t, p, w); m != "nuc" {
			t.Errorf("%s: the mark was still valid (%s)", what, m)
		}
	}
	if n.Marks[0].holds(web(5), nil, t0.Add(2*time.Hour)) {
		t.Error("the mark does not expire")
	}
	// Every machine that can is marked: to the first one, not here and not waiting.
	c.Marks = []Mark{{Project: "app", Reason: "flutter pub get fails", Lock: ""}}
	p.Remove(Key{"", 1})
	g := tr(6, "app", 2)
	g.Tools = []string{"flutter"}
	if m := goes(t, p, g); m != "pc" {
		t.Error(m)
	}
	// The missing tool shows up: the mark goes away on its own.
	mk := Mark{Project: "a", Missing: "uv"}
	if y := tr(7, "a", 1); !mk.holds(y, nil, t0) || mk.holds(y, map[string]string{"uv": ""}, t0) {
		t.Error("mark of a tool")
	}
	// And it only holds back the ones that use it (0003, R-21).
	mk.Runner = "vue-cli-service"
	y, z := tr(8, "a", 1), tr(9, "a", 1)
	y.Runner, z.Runner = "vue-cli-service", "go"
	if !mk.holds(y, nil, t0) || mk.holds(z, nil, t0) {
		t.Error("mark of a tool, by runner")
	}
}

func TestVersions(t *testing.T) { // RF-46
	caps := map[string]string{"python": "3.12.4", "node": "20.9.0", "docker": ""}
	for q, want := range map[string]bool{"python": true, "python>=3.12": true, "python >= 3.13": false, "python>3.12": false, "python<3.13,>=3.11": true, "python==3.12": true,
		"python==3.1": false, "python~=3.12.1": true, "python~=3.11.1": false, "python~=3.9": true, "python!=3.12": false, "python<=3.12": true, "node<20": false, "docker>=20": true, "uv>=1": false} {
		if Meets(caps, q) != want {
			t.Errorf("%s: %v", q, !want)
		}
	}
	p, _, _, _ := group(4, 4, 4)
	x := tr(1, "a", 1)
	x.Requires = []string{"node>=22"}
	if q := goes(t, p, x); q != "pc" {
		t.Error(q)
	}
}

// CA-17 and CA-35: "Use" switched off.
func TestUse(t *testing.T) {
	p, n, c, m := group(4, 4, 4)
	m.SwitchedOff, n.SwitchedOff = true, true
	if q := goes(t, p, tr(1, "a", 1)); q != "pc" {
		t.Error(q)
	}
	c.NotTaking = "offline"
	x := tr(2, "b", 1)
	if q := goes(t, p, x); q != "mac" || x.Notice == "" || !x.Last {
		t.Errorf("%s %q", q, x.Notice)
	}
	// The only one that can has "Use" switched off and is not this one: it waits and says so.
	p, _, c, _ = group(4, 4, 4)
	c.SwitchedOff = true
	y := tr(3, "c", 1)
	y.Requires = []string{"flutter"}
	if q := goes(t, p, y); q != "wait" || !strings.Contains(y.Reason, "pc (\"Use\" is switched off)") {
		t.Errorf("%s %q", q, y.Reason)
	}
	p.Enqueue(tr(4, "d", 1)) // the others move on
	if s := p.Evaluate(t0.Add(time.Minute)); !slices.Equal(ids(s), []int{4}) {
		t.Error(ids(s))
	}
	if s := p.Evaluate(t0.Add(11 * time.Minute)); len(s) != 1 || s[0].End != NoReply {
		t.Errorf("%+v", s)
	}
	// But with --host it goes anyway.
	z := tr(5, "e", 1)
	z.Host = "pc"
	if q := goes(t, p, z); q != "pc" {
		t.Error(q)
	}
}

// CA-18 and CA-22: the others offline.
func TestOffline(t *testing.T) {
	p, n, c, _ := group(4, 4, 4)
	n.NotTaking, c.NotTaking = "offline", "it has another version of trun"
	if q := goes(t, p, tr(1, "a", 1)); q != "mac" {
		t.Error(q)
	}
	x := tr(2, "b", 1)
	x.Requires = []string{"linux"}
	if q := goes(t, p, x); q != "wait" || x.Reason != "waits for nuc (offline) or pc (it has another version of trun)" {
		t.Errorf("%s %q", q, x.Reason)
	}
	n.NotTaking = "" // it comes back in time
	if s := p.Evaluate(t0.Add(9 * time.Minute)); len(s) != 1 || s[0].Machine != "nuc" {
		t.Errorf("%+v", s)
	}
	for need, says := range map[string]string{"macos": "it does not run macOS", "arm64": "it does not run arm64"} { // 0014, CA-8
		z := tr(4, "d", 1)
		z.Requires = []string{need}
		if s := p.skipped(z, nil, true, &ahead{}, t0); !strings.Contains(s, says) {
			t.Errorf("%s: %q", need, s)
		}
	}
	y := tr(3, "c", 1)
	y.Requires = []string{"docker"}
	if q := goes(t, p, y); q != NoCapable || !strings.Contains(y.Reason, "docker") {
		t.Errorf("%s %q", q, y.Reason)
	}
}

// CA-21
func TestShortStays(t *testing.T) {
	p, _, _, _ := group(8, 8, 4)
	a, b := tr(1, "a", 4), tr(2, "b", 4)
	a.Short, b.Short = true, true
	if q := goes(t, p, a); q != "mac" {
		t.Error(q)
	}
	if q := goes(t, p, b); q != "nuc" { // no room left here
		t.Error(q)
	}
}

// CA-28
func TestForbidAndWarn(t *testing.T) {
	p, n, c, m := group(4, 4, 4)
	p.Machines = []*Machine{m, n, c}
	a := tr(1, "a", 1)
	a.Forbid = true
	if q := goes(t, p, a); q != "nuc" {
		t.Error(q)
	}
	b := tr(2, "b", 1)
	if q := goes(t, p, b); q != "mac" || b.Last {
		t.Errorf("by order is not \"because nobody else could\": %s %v", q, b.Last)
	}
	n.NotTaking, c.NotTaking = "offline", "offline"
	d := tr(3, "d", 1)
	d.Forbid = true
	if q := goes(t, p, d); q != "wait" {
		t.Error(q)
	}
	e := tr(4, "e", 1)
	if q := goes(t, p, e); q != "mac" || e.Last {
		t.Error("it is the first of the list: it was going to it anyway")
	}
	p.Machines = []*Machine{n, c, m}
	e = tr(5, "f", 1)
	if q := goes(t, p, e); q != "mac" || !e.Last || e.Before != "nuc: offline" {
		t.Errorf("only this one was left: %s %v %q", q, e.Last, e.Before)
	}
	if s := p.Evaluate(t0.Add(time.Hour)); len(s) != 1 || s[0].End != NoFallback {
		t.Errorf("%+v", s)
	}
}

// CA-20: each machine decides about itself; the job that gets a no moves on to the next one.
func TestCede(t *testing.T) {
	p, m := newOne(4)
	m.Key = "nuc"
	p.U.Spacing = time.Second
	by := func(o string, id, n int) *Job {
		x := tr(id, o+"-p", n)
		x.Origin, x.Folder = o, o+":/p"
		return x
	}
	if c := p.Cede(by("a", 1, 3), t0); c.Cores != 3 {
		t.Fatal(c)
	}
	if c := p.Cede(by("b", 1, 3), t0); c.Cores != 0 || !c.Retry || c.Cause.Cause != CausePause {
		t.Errorf("%+v", c)
	}
	if c := p.Cede(by("b", 1, 3), t0.Add(time.Second)); c.Cores != 1 {
		t.Error(c)
	}
	if c := p.Cede(by("c", 1, 1), t0.Add(2*time.Second)); c.Cores != 0 || c.Retry || !strings.Contains(c.Reason, "not enough cores free") ||
		c.Cause != (Wait{Cause: CauseCores, From: "a", ID: 1, Project: "a-p"}) {
		t.Errorf("%+v", c)
	}
	p.Remove(Key{"a", 1})
	p.Enqueue(tr(1, "mine", 4)) // its own job, which was already waiting, goes first
	p.Evaluate(t0.Add(1500 * time.Millisecond))
	if c := p.Cede(by("c", 1, 1), t0.Add(1600*time.Millisecond)); c.Cores != 0 || c.Cause.Cause != CauseTurn {
		t.Errorf("%+v", c)
	}
	p.Remove(Key{"", 1})
	m.SwitchedOff = true
	x := by("c", 2, 1)
	if c := p.Cede(x, t0.Add(time.Minute)); c.Cores != 0 || c.Cause.Cause != CauseMachine {
		t.Error("with \"Use\" switched off")
	}
	x.Host = "nuc"
	if c := p.Cede(x, t0.Add(time.Minute)); c.Cores != 1 {
		t.Error("--host takes precedence over \"Use\"")
	}

	q, _, _, _ := group(4, 4, 4)
	y := tr(1, "a", 2)
	q.Enqueue(y)
	s := q.Evaluate(t0)
	if len(s) != 1 || s[0].Machine != "nuc" || !y.Reserving {
		t.Fatalf("%+v", s)
	}
	q.Refuse(y, Refusal{Reason: "no free cores on nuc", Until: t0.Add(2 * time.Second)}, t0)
	if s = q.Evaluate(t0); len(s) != 1 || s[0].Machine != "pc" {
		t.Errorf("%+v", s)
	}
}

// R-24: a job that was cut off goes back to the front of the queue and not to the same place.
func TestRequeue(t *testing.T) {
	p, _, _, _ := group(2, 2, 2)
	a := tr(1, "a", 2)
	goes(t, p, a)
	goes(t, p, tr(2, "b", 2))
	goes(t, p, tr(3, "c", 2))
	d := tr(4, "d", 1)
	goes(t, p, d)
	a.Avoid = map[string]string{"nuc": "it was cut off"}
	p.Requeue(a)
	p.Remove(Key{"", 2})
	if s := evaluate(p, t0); len(s) != 2 || s[0] != a || a.Machine != "pc" || d.Machine != "nuc" {
		t.Errorf("%v a=%s d=%s", ids(s), a.Machine, d.Machine)
	}
}

// CA-40: if every machine is marked it is tried on the first, and if something is missing there
// again it ends; and CA-27: nor is it checked here when it cannot run here.
func TestNoOtherLeft(t *testing.T) {
	p, n, c, m := group(4, 4, 4)
	c.Marks = []Mark{{Project: "a", Reason: "the installation fails"}}
	a := tr(1, "a", 1)
	a.Tools = []string{"flutter"}
	if q := goes(t, p, a); q != "pc" {
		t.Fatal(q)
	}
	a.Avoid, a.WasMissing = map[string]string{"pc": "something is missing"}, true
	p.Requeue(a)
	if s := p.Evaluate(t0); len(s) != 1 || s[0].End != NoOther {
		t.Errorf("%+v", s)
	}
	// Something is missing on an unmarked one and the other is marked: it does not go there.
	// Here it does, if it can.
	n.Marks, c.Marks = nil, []Mark{{Project: "b"}}
	m.Marks = []Mark{{Project: "b"}}
	b := tr(2, "b", 1)
	if q := goes(t, p, b); q != "nuc" {
		t.Fatal(q)
	}
	b.Avoid, b.WasMissing = map[string]string{"nuc": "x"}, true
	p.Requeue(b)
	if s := p.Evaluate(t0); len(s) != 1 || s[0].Machine != "mac" {
		t.Errorf("%+v", s)
	}
	p.Remove(b.key())
	b.Forbid = true
	p.Requeue(b)
	if s := p.Evaluate(t0); len(s) != 1 || s[0].End != NoOther {
		t.Errorf("%+v", s)
	}
	x := tr(3, "c", 1)
	x.Tools, x.Recheck = []string{"flutter"}, true
	if q := goes(t, p, x); q != NoOther {
		t.Error(q)
	}
	y := tr(4, "d", 1)
	y.Recheck, m.SwitchedOff = true, true // with "Use" switched off it is checked anyway, with a warning
	if q := goes(t, p, y); q != "mac" || y.Notice == "" || y.Last {
		t.Errorf("%s %q %v", q, y.Notice, y.Last)
	}
	m.SwitchedOff = false // with a busy CPU too: with one core, if nothing else is running
	p.Remove(y.key())
	p.MeasureCPU(m, 100)
	z := tr(5, "e", 4)
	z.Recheck = true
	if q := goes(t, p, z); q != "mac" || !m.HeldBack || z.Granted != 1 {
		t.Errorf("with the CPU busy: %q, held back %v, %d cores", q, m.HeldBack, z.Granted)
	}
}

// With any sequence: the budget is never exceeded, nor twice of it by the cores granted (0009, R-4);
// a machine never runs two jobs of the same project and everything ends up running.
func TestInvariants(t *testing.T) {
	for seed := range 200 {
		r := rand.New(rand.NewSource(int64(seed)))
		p, a, b, c := group(1+r.Intn(8), 1+r.Intn(8), 1+r.Intn(8))
		ms := []*Machine{a, b, c}
		p.ToFreest = r.Intn(2) == 0
		for _, m := range ms {
			m.ByUse = r.Intn(3) > 0
		}
		remain := func() (n int) {
			for _, m := range ms {
				n += len(m.jobs)
			}
			return n + len(p.Queue)
		}
		now, done, arrived := t0, 0, map[int]time.Time{}
		for id := 1; id <= 60 || remain() > 0; id++ {
			for _, m := range ms {
				p.MeasureCPU(m, 10)
			}
			if id <= 60 {
				x := tr(id, string(rune('a'+r.Intn(5))), 1+r.Intn(8))
				x.Expected = Tenths(r.Intn(40)) // often, not known
				p.Enqueue(x)
				for _, m := range ms {
					p.MeasureCPU(m, r.Float64()*100)
				}
			}
			now = now.Add(time.Second)
			if id <= 60 {
				arrived[id] = now
			}
			for rounds, out := 0, p.Evaluate(now); len(out) > 0; rounds, out = rounds+1, append(out[1:], p.Evaluate(now)...) {
				if rounds > 500 {
					t.Fatalf("seed %d: #%d asks without end", seed, out[0].ID)
				}
				s := out[0]
				switch {
				case s.knocks:
					p.Refuse(s, Refusal{Reason: s.Reason, Cause: s.Cause, Until: now.Add(askAgain)}, now)
				case s.Reserving && r.Intn(3) == 0:
					p.Refuse(s, Refusal{Reason: "no", Until: now.Add(2 * time.Second)}, now)
				case s.Reserving:
					p.Confirm(s, s.Granted, s.Takes, nil, now)
				}
				if e, c := total(s.Waited), total(s.WithRoom); s.Machine != "" && e != now.Sub(arrived[s.ID]) || c > e { // 0005, R-4
					t.Fatalf("seed %d: #%d waited %s but the causes are %+v", seed, s.ID, now.Sub(arrived[s.ID]), s.Waited)
				}
			}
			for _, m := range ms {
				repos := map[string]bool{}
				for _, x := range m.jobs {
					if repos[x.Project] || x.Granted < 1 || x.Granted > x.Requested || x.Takes > Cores(x.Granted) || x.Machine != m.Key {
						t.Fatalf("seed %d: %+v", seed, x)
					}
					repos[x.Project] = true
				}
				if m.Taken() > Cores(m.Budget) || m.granted() > 2*m.Budget {
					t.Fatalf("seed %d: %s cores taken and %d granted of %d", seed, m.Taken(), m.granted(), m.Budget)
				}
				for k := range m.jobs {
					if r.Intn(2) == 0 {
						p.Remove(k)
						done++
					}
				}
			}
			if id > 5000 {
				t.Fatalf("seed %d: the queue got stuck", seed)
			}
		}
		if done != 60 {
			t.Fatalf("seed %d: %d jobs", seed, done)
		}
	}
}

// Whoever launches it knows why it did not go to the first machine of their order.
func TestWhyNotTheFirst(t *testing.T) {
	for what, c := range map[string]struct {
		add    func(p *Plan, n *Machine, x *Job)
		before string
	}{
		"it goes to the first one": {func(*Plan, *Machine, *Job) {}, ""},
		"offline":                  {func(_ *Plan, n *Machine, _ *Job) { n.NotTaking = "offline" }, "nuc: offline"},
		"off":                      {func(_ *Plan, n *Machine, _ *Job) { n.SwitchedOff = true }, "nuc: it takes no jobs"},
		"tool": {func(_ *Plan, n *Machine, x *Job) {
			x.Tools, n.Capabilities = []string{"uv"}, map[string]string{"node": ""}
		}, "nuc: it does not have uv"},
		"marked": {func(_ *Plan, n *Machine, x *Job) {
			n.Marks = []Mark{{Project: x.Project, Reason: "there it fails 1 test and here it passes"}}
		}, "nuc: there it fails 1 test and here it passes"},
		"it does not fit whole": {func(_ *Plan, _ *Machine, x *Job) { x.Requested = 4 }, "nuc had no room for all the cores"},
	} {
		p, n, pc, m := group(3, 4, 4)
		pc.Capabilities = map[string]string{"uv": "", "node": ""}
		m.Capabilities = pc.Capabilities
		x := tr(1, "a", 1)
		c.add(p, n, x)
		if goes(t, p, x); x.Before != c.before {
			t.Errorf("%s: %q and not %q", what, x.Before, c.before)
		}
	}
}

// R-7 and R-20: marks are for sending work to another machine. On the one that launches it the
// result counts, and if it is the only one left, it runs there.
func TestOwnMark(t *testing.T) {
	p, n, c, m := group(8, 8, 8)
	for _, x := range []*Machine{n, c, m} {
		x.Marks = []Mark{{Project: "a", Runner: "vitest", Reason: "it fails"}}
	}
	if x := tr(1, "a", 2); goes(t, p, x) != "mac" || !strings.Contains(x.Before, "it fails") {
		t.Errorf("%s: %s", x.Machine, x.Before)
	}
}

// R-7: a program that is missing here and that nobody announces may be on another machine.
func TestProgramMissingHere(t *testing.T) {
	p, n, c, _ := group(8, 8, 8)
	x := tr(1, "a", 2)
	x.NotHere = "cargo-nextest"
	if goes(t, p, x) != "nuc" {
		t.Errorf("%s: %s", x.Machine, x.Reason)
	}
	p.Remove(Key{ID: 1})
	n.NotTaking, c.SwitchedOff = "offline", true
	y := tr(2, "a", 2) // nobody to try: it fails here and now, as it would without trun
	y.NotHere = "pyetst"
	if goes(t, p, y) != "mac" || !strings.Contains(y.Assigned, "missing here: pyetst") {
		t.Errorf("%s: %s", y.Machine, y.Assigned)
	}
	z := tr(3, "b", 2) // already tried on another one
	z.NotHere, z.Avoid = "pyetst", map[string]string{"nuc": "it does not have pyetst"}
	if goes(t, p, z) != NoOther {
		t.Errorf("%s: %s", z.Machine, z.Reason)
	}
	p.Remove(Key{ID: 2})
	k := tr(4, "c", 2)
	k.NotHere, k.Recheck = "pytest", true
	if goes(t, p, k) != NoOther || k.Reason != "missing here: pytest" {
		t.Errorf("it cannot be checked here: %s, %s", k.End, k.Reason)
	}
}

// R-7: with --max-wait, the maximum is the job's own.
func TestOwnLimit(t *testing.T) {
	for _, own := range []bool{false, true} {
		p, n, c, _ := group(8, 8, 8)
		n.NotTaking, c.NotTaking = "offline", "offline"
		x := tr(1, "a", 2)
		x.Requires, x.OwnWait = []string{"linux"}, own
		if goes(t, p, x) != "wait" {
			t.Fatal(x.End)
		}
		p.Evaluate(t0.Add(11 * time.Minute))
		if (x.End == "") != own {
			t.Errorf("its own %v: %q", own, x.End)
		}
	}
}

// R-5 and R-8: what cannot leave runs here even with "Use" switched off, and it is said.
func TestCannotLeave(t *testing.T) {
	p, _, _, m := group(8, 8, 8)
	m.SwitchedOff = true
	x := tr(1, "a", 2)
	x.Here = "it rewrites files of the project (-u)"
	if goes(t, p, x) != "mac" || !strings.Contains(x.Notice, "this one cannot leave it: it rewrites") {
		t.Errorf("%s: %q", x.Machine, x.Notice)
	}
	y := tr(2, "b", 2)
	y.Here = ByOrder
	if goes(t, p, y) != "mac" || y.Notice != "" {
		t.Errorf("with --local there is no need to say it: %q", y.Notice)
	}
	z := tr(3, "c", 2)
	z.Here, z.Requires = "it receives data", []string{"linux"}
	if goes(t, p, z) != NoCapable || !strings.Contains(z.Reason, "missing here: linux and it cannot leave: it receives data") {
		t.Errorf("%s: %s", z.End, z.Reason)
	}
}

// R-22: if the copy failed, that is the reason, not the lack of room.
func TestWhyAvoided(t *testing.T) {
	p, _, _, _ := group(8, 8, 8)
	x := tr(1, "a", 2)
	x.Avoid = map[string]string{"nuc": "the copy failed"}
	if goes(t, p, x) != "pc" || x.Before != "nuc: the copy failed" {
		t.Errorf("%s: %q", x.Machine, x.Before)
	}
}

// 0008, R-3: a version of Flutter is asked for as one of Python; where the job is launched, only fvm is
// looked at.
func TestFlutterVersion(t *testing.T) {
	x := &Job{Tools: []string{"fvm", "flutter3.47.9"}}
	for _, c := range []struct {
		self  bool
		has   string
		lacks string
	}{{false, "fvm flutter3.47.9", ""}, {false, "fvm flutter3.40.0 flutter", "flutter3.47.9"}, {false, "flutter", "fvm"}, {true, "fvm", ""}, {true, "flutter3.47.9", "fvm"}} {
		m := &Machine{Self: c.self, Capabilities: map[string]string{}}
		for _, h := range strings.Fields(c.has) {
			m.Capabilities[h] = ""
		}
		if f := x.Missing(m); f != c.lacks {
			t.Errorf("%+v: it lacks %q", c, f)
		}
	}
	for what, q := range map[string]string{"flutter3.47.9": "it lacks Flutter 3.47.9 in fvm", "flutter": "it does not have flutter", "python3.12": "it lacks Python 3.12"} {
		if Lacks(what) != q || IsVersion(what) == (what == "flutter") {
			t.Errorf("%s: %s", what, Lacks(what))
		}
	}
}
