// Package plan decides which job starts, on which machine and with how many cores (SPEC 3.3 and
// 4.2; docs/specs/0003). It has no I/O and no clock of its own: all of it can be tested.
package plan

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"trun/core/commands"
)

// Key identifies a job across machines: the one that launched it ("" = this one) and its number
// there.
type Key struct {
	Origin string
	ID     int
}

type Job struct {
	ID        int
	Origin    string // machine that launched it; empty = this one
	Project   string // identity of the project, the same on every machine (R-28)
	Folder    string // a specific folder of a specific machine: its copy is not shared (R-12)
	Mode      string // "resource", and on top of it "repo" or "worktree" (0006, R-15)
	Max       int    // with "repo", how many of its project at once on a machine
	Requested int
	Expected  Tenths          // what it is expected to use; 0, it is not known: what it is granted (0009, R-2)
	Steps     map[string]Step // by machine, of a test that may be given more than it asks for (0011)
	Fewer     string          // why it got fewer than its step (0011, R-10)
	Runner    string
	QueuedAt  time.Time

	Uses     []string // what it has in common with others of its project (0006, R-1)
	UsesHere []string // the same, where it was launched: there it sees its terminal
	OwnMode  bool     // Mode is its project's, and not the common setting
	Says     bool     // the project says so: what was learnt does not hold over it
	Writes   bool     // it needs the whole folder (0016, R-2)
	Leaves   []string // what it writes in its folder, if another one could write the same
	Unknown  bool     // trun does not know what it does
	Environs []string // the folders with its dependencies, where they really are
	Installs bool     // and it changes them
	Ports    []int    // the ones it opens on this machine, as learnt from its earlier runs (0016, R-7)
	Alone    bool     // with no other of its project on that machine (0006, R-8)
	Kind     string   // the runners of all its parts, for the pairs (0006, R-7)
	Types    bool     // it only checks types, or the code: it clashes with nobody

	Usual   time.Duration // how long it usually takes; 0, it is not known
	Started time.Time     // when it got in

	Requires    []string          // what the project or the system requires
	Tools       []string          // what the command uses
	Host        string            // key of the required machine
	Here        string            // why it cannot leave this machine; empty = it can
	LocalReason string            // with ByOrder, what --reason said
	NotHere     string            // the program that is missing here and that the others do not say whether they have
	OwnWait     bool              // whoever launches it already counts the time it waits (R-7)
	Recheck     bool              // repeated here to know which result is the right one (R-20)
	WasMissing  bool              // something was already missing on another machine: marked ones are not tried (R-7)
	Forbid      bool              // never where it is launched
	Short       bool              // it is usually short: it stays if there is room (R-4)
	Fingerprint string            // of the command
	Command     string            // the same, with other variables (0016, R-6)
	Lock, Toml  string            // fingerprints of the lockfile and of .trun.toml, for the marks
	Avoid       map[string]string // machines that are no longer tried, and why

	Needs   []Need // recipes, and who uses them (0007)
	Setting string // fingerprint of its test values and its checks
	Around  string // and of the rest of what its project says
	Bare    bool   // NotHere is only that its dependencies are not installed here
	NoTrial bool   // it names something that does not travel: it would say nothing of the recipe
	Trial   bool   // it is not a job: it only tries a recipe
	Helps   bool   // it runs files of a test suite that is already running on another machine: its ID is that one's, negative (0015, R-4)

	Reason    string // why it is still queued
	Granted   int
	Takes     Tenths // from the budget of its machine, until it ends (0009, R-1)
	Machine   string // key of the chosen machine
	Assigned  string // why it was chosen
	Notice    string // what the person has to be told even if it runs
	Last      bool   // it runs here because no other one could (R-26)
	Before    string // why it did not go to the first one of the order
	Reserving bool   // another machine has been asked for room and has not answered
	End       string // code it ends with when it never ran (SPEC 7.5)
	At        string // key of the machine that says so, if it is one

	Cause         Wait      // why it waits right now, without the time (0005, R-4)
	Waited        []Wait    // how long it has waited so far, over all its rounds
	WithRoom      []Wait    // the part of it when some machine had room, by reason (0005, R-5)
	roomReason    string    // the current reason
	since         time.Time // tallied up to here; zero when it is not in the queue
	repliesBefore int64     // what it had waited for answers when it asked

	noMachineSince time.Time
	noTrialSince   time.Time // since when nobody tries what it needs
	trialRefused   map[string]string
	refusals       map[string]refusal
	waitsFor       map[string]bool // machines whose room it is waiting for
	inTurn         map[string]bool // machines where it only waits for the ones that get in its way
	knocks         bool            // it asks for room where there seems to be none, to keep its turn
	first          bool            // a person put it first, or it had already left the queue
	aloneSince     time.Time       // when it began to wait to run alone
}

// ByOrder is the reason for Here when the person asks for it.
const ByOrder = "--local or --host asks for it"

type refusal struct {
	until  time.Time
	reason string
	cause  Wait
	seen   bool // it already seemed taken when it was asked: as soon as it does not, it is asked again
}

func (t *Job) key() Key { return Key{t.Origin, t.ID} }

// Mark says that a machine is no good for a project (R-20 and R-21).
type Mark struct {
	Project     string    `json:"project"`
	Runner      string    `json:"runner,omitempty"`      // empty: for the whole project
	Fingerprint string    `json:"fingerprint,omitempty"` // of the command that set it
	Only        bool      `json:"only,omitempty"`        // holds only for that command (RF-93)
	Reason      string    `json:"reason"`
	Missing     string    `json:"missing,omitempty"` // the tool that was not there
	Lock        string    `json:"lock,omitempty"`
	Toml        string    `json:"toml,omitempty"`
	Expires     time.Time `json:"expires,omitzero"`
	When        time.Time `json:"when"`
}

// holds says whether the mark still holds for a job.
func (m Mark) holds(t *Job, caps map[string]string, now time.Time) bool {
	switch {
	case m.Project != t.Project, m.Runner != "" && m.Runner != t.Runner, m.Only && m.Fingerprint != t.Fingerprint:
		return false
	case !m.Expires.IsZero() && now.After(m.Expires):
		return false
	case m.Lock != t.Lock:
		return false
	case m.Missing != "":
		return !Meets(caps, m.Missing)
	}
	return m.Runner == "" || m.Toml == t.Toml // what is missing does not depend on .trun.toml
}

type Machine struct {
	Key          string
	Name         string
	Self         bool
	Budget       int
	ByUse        bool // reserve = "used": a job takes from the budget what it is expected to use (0009, R-6)
	TestCores    int  // test_cores_max; 0 in an earlier version: none gets more than it asks for (0011, R-9)
	CPU          float64
	HeldBack     bool
	FreeRAM      float64 // % of its memory available; negative, not known
	Apart        []Pair  // of runners that clashed there
	SwitchedOff  bool    // "Use" switched off
	NotTaking    string  // why it takes no jobs: offline, another version, low disk
	Offline      bool
	Capabilities map[string]string // what it has, with its version if known
	Marks        []Mark
	ByRecipe     bool    // it tries recipes before taking jobs (0007)
	ByFile       bool    // it can run some files of a suite of another machine (0015)
	Recipes      []Ready // the ones it has tried
	Guests       []*Job  // what runs there and was not launched from here
	lastAt       time.Time
	jobs         map[Key]*Job
}

func (m *Machine) every() []*Job {
	ts := slices.Clone(m.Guests)
	for _, t := range m.jobs {
		ts = append(ts, t)
	}
	slices.SortFunc(ts, func(a, b *Job) int {
		return cmp.Or(strings.Compare(a.Origin, b.Origin), a.ID-b.ID)
	})
	return ts
}

// Running are the jobs this machine controls on that one.
func (m *Machine) Running() []*Job {
	ts := make([]*Job, 0, len(m.jobs))
	for _, t := range m.jobs {
		ts = append(ts, t)
	}
	slices.SortFunc(ts, func(a, b *Job) int {
		return cmp.Or(strings.Compare(a.Origin, b.Origin), a.ID-b.ID)
	})
	return ts
}

type Thresholds struct {
	High, Low float64
	Spacing   time.Duration
	FreeRAM   float64 // % of the memory below which no other job gets in (0006, R-13)
}

// Codes a job ends with when it never ran.
var (
	NoCapable    = commands.NoCapableMachine.Name
	NoReply      = commands.PeerUnreachable.Name
	NoFallback   = commands.FallbackForbidden.Name
	NoProgram    = commands.CommandNotFound.Name   // a program is missing on all of them (0007, R-16)
	NotInstalled = commands.DepsInstallFailed.Name // on the machine of At
)

// NoOther is between trund and whoever launched the job, and is not shown: there is nowhere left to
// repeat it, so what there is counts.
const NoOther = "NO_OTHER"

type Plan struct {
	U            Thresholds
	Waits        time.Duration // for the ones that can and are not taking jobs (R-7)
	ToFreest     bool          // "To the most idle"; if not, in the order of Machines
	Paused       bool
	Closed       bool // trund is about to restart: it starts nothing new
	StillMissing bool // trund has just started and not everything that was running has come back (RF-99)
	Machines     []*Machine
	Queue        []*Job
	Turns        []*Turn // of jobs from other machines that have asked for room here
}

func (p *Plan) Add(m *Machine) {
	m.jobs = map[Key]*Job{}
	p.Machines = append(p.Machines, m)
}

func (p *Plan) Machine(key string) *Machine {
	for _, m := range p.Machines {
		if m.Key == key {
			return m
		}
	}
	return nil
}

func (p *Plan) self() *Machine {
	for _, m := range p.Machines {
		if m.Self {
			return m
		}
	}
	return nil
}

// MeasureCPU applies the hysteresis (RF-15).
func (p *Plan) MeasureCPU(m *Machine, cpu float64) {
	m.CPU = cpu
	if cpu > p.U.High {
		m.HeldBack = true
	} else if cpu < p.U.Low {
		m.HeldBack = false
	}
}

// Enqueue queues a job by arrival time: one that comes back after a restart gets its place
// back (0005, R-3).
func (p *Plan) Enqueue(t *Job) {
	i := len(p.Queue)
	for i > 0 && p.Queue[i-1].QueuedAt.After(t.QueuedAt) {
		i--
	}
	p.Queue = slices.Insert(p.Queue, i, t)
}

// Requeue puts a job that had already left at the front of the queue again: it was cut off or
// has to be repeated.
func (p *Plan) Requeue(t *Job) {
	p.release(t.key())
	t.Reserving, t.Granted, t.Takes, t.Machine, t.noMachineSince, t.since = false, 0, 0, "", time.Time{}, time.Time{}
	t.waitsFor, t.inTurn, t.knocks, t.first, t.aloneSince = nil, nil, false, true, time.Time{}
	p.Queue = slices.Insert(p.Queue, 0, t)
}

func (p *Plan) release(c Key) {
	for _, m := range p.Machines {
		delete(m.jobs, c)
	}
}

// Adopt counts again a job that was already running when the daemon restarted.
func (p *Plan) Adopt(t *Job, m *Machine) {
	t.Machine = m.Key
	m.jobs[t.key()] = t
}

// Settle counts what a job has waited up to now, before it leaves the queue or is written down.
func (p *Plan) Settle(t *Job, now time.Time) {
	if slices.Contains(p.Queue, t) {
		t.tally(now)
	}
}

// Remove takes a job out of the queue or frees its cores.
func (p *Plan) Remove(c Key) {
	p.Queue = slices.DeleteFunc(p.Queue, func(t *Job) bool { return t.key() == c })
	p.release(c)
}

// Bump puts a job at the front of the queue (RF-22).
func (p *Plan) Bump(id int) bool {
	i := slices.IndexFunc(p.Queue, func(t *Job) bool { return t.ID == id })
	if i < 0 {
		return false
	}
	t := p.Queue[i]
	t.first = true
	p.Queue = slices.Insert(slices.Delete(p.Queue, i, i+1), 0, t)
	return true
}

// Evaluate hands out everything that fits now and records why the rest wait. It returns the ones
// that start here, the ones another machine has to be asked for and the ones that can no longer
// run (End).
func (p *Plan) Evaluate(now time.Time) []*Job {
	var leaving []*Job
	for _, t := range p.Queue {
		t.tally(now)
	}
	for {
		t := p.next(now)
		if t == nil {
			return leaving
		}
		leaving = append(leaving, t)
	}
}

// Try says what would happen now to a job, without queuing it (RF-09).
func (p *Plan) Try(t *Job, now time.Time) (m *Machine, cores int, reason string) {
	if p.Paused {
		return nil, 0, "the queue is paused"
	}
	a := newAhead(now)
	p.line(now, func(c *Job) bool { a.waits(c); return true }, func(u *Turn) bool { a.keeps(p, u); return true })
	d := p.decide(t, a, now)
	t.Takes = d.takes
	if d.knock != nil {
		d.m = nil
	}
	if d.before != "" {
		d.reason += "; " + d.before
	}
	return d.m, d.n, d.reason
}

// Confirm: the other machine gave room, after holding the request for the reasons it reports.
func (p *Plan) Confirm(t *Job, cores int, takes Tenths, held []Wait, now time.Time) {
	t.answered(now, held)
	t.Started = now
	if m := p.Machine(t.Machine); m != nil {
		m.jobs[t.key()] = t
	}
	t.Reserving, t.Granted, t.Takes, t.Reason, t.knocks = false, cores, takes, "", false
	p.Queue = slices.DeleteFunc(p.Queue, func(o *Job) bool { return o == t })
}

// Refusal is the answer of a machine that gives no room.
type Refusal struct {
	Reason string
	Cause  Wait      // empty if it gives none or does not answer
	Held   []Wait    // why it took so long to answer
	Until  time.Time // it is not asked again before this
}

// Refuse: the other machine said no.
func (p *Plan) Refuse(t *Job, no Refusal, now time.Time) {
	if t.answered(now, no.Held); no.Cause.Cause == "" {
		no.Cause = Wait{Cause: CauseReply}
	}
	if t.refusals == nil {
		t.refusals = map[string]refusal{}
	}
	t.refusals[t.Machine] = refusal{no.Until, no.Reason, no.Cause, t.knocks}
	p.release(t.key())
	t.Reserving, t.Granted, t.Takes, t.Machine, t.knocks = false, 0, 0, "", false
}

const justStarted = "trun has just started and waits for what was already running"

func (p *Plan) next(now time.Time) *Job {
	if p.Paused || p.Closed || p.StillMissing {
		reason := "the queue is paused"
		if p.Closed {
			reason = "trun is being updated"
		} else if p.StillMissing {
			reason = justStarted
		}
		for _, t := range p.Queue {
			t.Cause, t.roomReason = Wait{Cause: CauseStopped}, ""
			if !t.Reserving {
				t.Reason = reason
			}
		}
		return nil
	}
	a := newAhead(now) // what the ones in front leave (RF-19 and 0006, R-6)
	var out *Job
	p.line(now, func(t *Job) bool {
		out = p.look(t, a, now)
		return out == nil
	}, func(u *Turn) bool {
		a.keeps(p, u)
		return true
	})
	return out
}

// look decides on one job of the queue. It returns it if it leaves it, or if another machine has
// to be asked for room.
func (p *Plan) look(t *Job, a *ahead, now time.Time) *Job {
	if t.Reserving && !t.knocks {
		t.Cause = Wait{Cause: CauseReply}
		return nil
	}
	if t.Alone && t.aloneSince.IsZero() {
		t.aloneSince = now
	}
	d := p.decide(t, a, now)
	if t.Reserving { // it only asked to keep its turn there: meanwhile it may get in here
		if d.m == nil || !d.m.Self {
			a.waits(t)
			return nil
		}
		t.answered(now, nil)
		t.Reserving, t.knocks = false, false
	}
	t.Reason, t.Notice, t.Last, t.Before, t.waitsFor, t.inTurn = d.reason, d.notice, d.last, d.before, nil, nil
	switch {
	case d.end != "":
		t.End = d.end
		p.Queue = slices.DeleteFunc(p.Queue, func(o *Job) bool { return o == t })
		return t
	case d.m != nil:
		t.Machine, t.Granted, t.Takes, t.Assigned, t.Reason = d.m.Key, d.n, d.takes, d.reason, ""
		d.m.jobs[t.key()] = t
		if d.m.Self {
			p.Queue = slices.DeleteFunc(p.Queue, func(o *Job) bool { return o == t })
			d.m.lastAt, t.Started = now, now
		} else {
			t.Reserving, t.Reason = true, "asks for room on "+d.m.Name
			t.Cause, t.roomReason, t.repliesBefore = Wait{Cause: CauseReply}, "", t.replies()
		}
		return t
	}
	t.Cause = d.cause
	t.roomReason = p.wasted(t, a, now)
	t.waitsFor, t.inTurn = map[string]bool{}, map[string]bool{}
	for _, m := range d.waits {
		t.waitsFor[m.Key] = true
	}
	for _, m := range d.turns {
		t.inTurn[m.Key] = true
	}
	a.waits(t)
	if d.knock != nil {
		t.Reserving, t.knocks, t.Machine, t.repliesBefore = true, true, d.knock.Key, t.replies()
		return t
	}
	return nil
}

type decision struct {
	m      *Machine
	n      int
	takes  Tenths
	reason string
	cause  Wait // from the first machine of the list that takes jobs and can run this one
	notice string
	last   bool
	before string
	end    string
	waits  []*Machine // whose room it waits for
	turns  []*Machine // where only some jobs get in its way
	knock  *Machine   // seen busy, and asked all the same to keep the turn there (0006, R-6)
}

func (d *decision) setCause(c Wait) {
	if d.cause.Cause == "" {
		d.cause = c
	}
}

// Meets compares what is required ("docker", "python>=3.12") with what there is. An unknown
// version does not rule anyone out.
func Meets(caps map[string]string, needs string) bool {
	i := strings.IndexAny(needs, "<>=!~ ")
	if i < 0 {
		_, ok := caps[needs]
		if v, specific := strings.CutPrefix(needs, "python3."); !ok && specific { // an earlier version of trun does not announce each one
			return strings.HasPrefix(caps["python"]+".", "3."+v+".")
		}
		return ok
	}
	v, ok := caps[needs[:i]]
	if !ok || v == "" {
		return ok
	}
	for _, c := range strings.Split(needs[i:], ",") {
		c = strings.ReplaceAll(c, " ", "")
		n := strings.TrimLeft(c, "<>=!~")
		op := c[:len(c)-len(n)]
		d := compare(v, n)
		prefix := v == n || strings.HasPrefix(v, n+".")
		if n != "" && (op == ">=" && d < 0 || op == ">" && (d <= 0 || prefix) || op == "<" && d >= 0 || op == "<=" && d > 0 && !prefix ||
			(op == "==" || op == "=" || op == "") && !prefix || op == "!=" && prefix ||
			op == "~=" && (d < 0 || !strings.HasPrefix(v+".", n[:strings.LastIndexByte("."+n, '.')]))) {
			return false
		}
	}
	return true
}

func compare(a, b string) int {
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := range max(len(x), len(y)) {
		n, m := 0, 0
		if i < len(x) {
			n, _ = strconv.Atoi(x[i])
		}
		if i < len(y) {
			m, _ = strconv.Atoi(y[i])
		}
		if n != m {
			return cmp.Compare(n, m)
		}
	}
	return 0
}

func lacks(m *Machine, what []string) string {
	for _, r := range what {
		if !Meets(m.Capabilities, r) {
			return r
		}
	}
	return ""
}

// Missing says what a machine lacks for a job; empty if nothing.
func (t *Job) Missing(m *Machine) string {
	if f := cmp.Or(lacks(m, t.Requires), t.lacksTool(m)); f != "" || !m.Self {
		return f
	}
	return t.NotHere
}

// lacksTool says which program of the job a machine lacks. The version of Python is that of the
// environment there is where it is launched, which works even if nobody announces it (0007, R-5); that of
// Flutter, fvm sees to it there (0008, R-3).
func (t *Job) lacksTool(m *Machine) string {
	if m.Self {
		return lacks(m, slices.DeleteFunc(slices.Clone(t.Tools), IsVersion))
	}
	return lacks(m, t.Tools)
}

// mark looks for why a machine is no good. Where it is launched does not count: whatever fails
// there is the result.
func (t *Job) mark(m *Machine, now time.Time) *Mark {
	if m.Self {
		return nil
	}
	for i := range m.Marks {
		if m.Marks[i].holds(t, m.Capabilities, now) {
			return &m.Marks[i]
		}
	}
	return nil
}

func filter(ms []*Machine, f func(*Machine) bool) (r []*Machine) {
	for _, m := range ms {
		if f(m) {
			r = append(r, m)
		}
	}
	return r
}

// candidates are the machines that can do the job, whether or not they are taking jobs now (R-3,
// R-7).
func (p *Plan) candidates(t *Job, now time.Time) (ms []*Machine, reason, end string) {
	here := p.self()
	switch {
	case t.Recheck:
		if f := t.Missing(here); f != "" {
			return nil, "missing here: " + f, NoOther
		}
		return []*Machine{here}, "it is checked where it was launched", ""
	case t.Host != "":
		ms = filter(p.Machines, func(m *Machine) bool { return m.Key == t.Host && t.Avoid[m.Key] == "" })
	case t.Here != "":
		ms, reason = []*Machine{here}, t.Here
	default:
		ms = filter(p.Machines, func(m *Machine) bool { return !(t.Forbid && m.Self) && t.Avoid[m.Key] == "" })
	}
	all := ms
	if len(all) == 0 && len(t.Avoid) > 0 {
		return nil, "there is no other machine left", NoOther
	}
	switch {
	case len(all) == 0 && t.Host != "":
		return nil, "that machine is no longer linked", NoCapable
	case len(all) == 0:
		return nil, "there is no other machine and this job cannot run where it is launched", NoFallback
	}
	ms = filter(all, func(m *Machine) bool { return lacks(m, t.Requires) == "" })
	if len(ms) == 0 {
		missing := ""
		for _, m := range all {
			missing = lacks(m, t.Requires)
		}
		if t.Here != "" && t.Here != ByOrder {
			return nil, "missing here: " + missing + " and it cannot leave: " + t.Here, NoCapable
		}
		return nil, "no machine has " + missing, NoCapable
	}
	if t.Host != "" || t.Here != "" {
		return ms, reason, ""
	}
	able := filter(ms, func(m *Machine) bool { return t.lacksTool(m) == "" })
	if len(able) == 0 && len(t.Avoid) > 0 {
		return nil, "no other machine has " + t.lacksTool(ms[0]), NoOther
	}
	if len(able) == 0 {
		missing := t.lacksTool(ms[0])
		if t.Forbid {
			return nil, "no machine has " + missing, NoCapable
		}
		return []*Machine{here}, "no machine has " + missing, "" // it fails as it would without trun
	}
	if t.NotHere != "" && !t.Forbid {
		others := filter(able, func(m *Machine) bool {
			s, _ := t.stage(m, now)
			return !m.Self && m.takes() && (!t.Bare || s <= pending && t.mark(m, now) == nil)
		})
		switch {
		case len(others) > 0:
			able = others
		case len(t.Avoid) > 0 && !t.Bare:
			return nil, "not here either: " + t.NotHere, NoOther
		default:
			return []*Machine{here}, "missing here: " + t.NotHere, ""
		}
	}
	if free := filter(able, func(m *Machine) bool { return t.mark(m, now) == nil }); len(free) > 0 {
		return p.fit(t, free, now)
	}
	if t.WasMissing {
		return nil, "the other machines could no longer do this", NoOther
	}
	return able[:1], "", "" // all marked: to the first one, and what it says counts
}

func (p *Plan) decide(t *Job, a *ahead, now time.Time) decision {
	ms, reason, end := p.candidates(t, now)
	if end != "" {
		return decision{reason: reason, end: end}
	}
	forced := t.Host != "" || t.Here != "" || t.Recheck
	// What tries nothing is installed for when it runs, as with --host (0007, R-13).
	if s, _ := t.stage(ms[0], now); s == pending && !forced && !t.NoTrial && t.mark(ms[0], now) == nil {
		return p.trial(t, ms, now)
	}
	t.noTrialSince = time.Time{}
	takers := filter(ms, func(m *Machine) bool { return m.NotTaking == "" && (!m.SwitchedOff || forced) })
	d := decision{}
	if len(takers) == 0 {
		i := slices.IndexFunc(ms, func(m *Machine) bool { return m.Self })
		if i < 0 {
			return p.await(t, ms, now)
		}
		// Nobody else can: here, even with "Use" switched off. trun does not get in the way of
		// work (R-5).
		takers = ms[i : i+1]
	}
	t.noMachineSince = time.Time{}
	onlyMe := len(takers) == 1 && takers[0].Self
	if onlyMe && takers[0].SwitchedOff {
		switch t.Here {
		case "":
			d.notice = "this machine takes no jobs, but no other one can do this"
		case ByOrder:
		default:
			d.notice = "this machine takes no jobs, but this one cannot leave it: " + t.Here
		}
	}

	type option struct {
		m *Machine
		room
	}
	var ops []option
	for _, m := range takers {
		h := p.roomFor(m, t)
		var o *Job // the one it goes behind, if there is room
		any := false
		if h.why == "" {
			o, any = a.before(m, t, &h)
		}
		if r, ok := t.refusals[m.Key]; ok && now.Before(r.until) && !(r.seen && h.why == "" && o == nil) {
			d.reason = r.reason
			d.setCause(r.cause)
			if h.own || o != nil && !any || r.cause.Cause == CauseResource || r.cause.Cause == CauseFolder {
				d.turns = append(d.turns, m)
			} else {
				d.waits = append(d.waits, m)
			}
			continue
		}
		if h.why != "" {
			if d.reason == "" || len(d.waits) == 0 {
				d.reason = h.why
			}
			if d.setCause(h.cause); h.own {
				d.turns = append(d.turns, m)
			} else {
				d.waits = append(d.waits, m)
			}
			if !m.Self && d.knock == nil {
				d.knock = m
			}
			continue
		}
		if o != nil {
			d.reason = "it waits behind " + o.Name() + t.ofAnother(o)
			if any {
				d.waits = append(d.waits, m)
			} else {
				d.turns = append(d.turns, m)
			}
			if o.Cause.Cause.inherited() {
				d.setCause(o.Cause)
			} else {
				d.setCause(waitFor(CauseTurn, o))
			}
			if !m.Self && d.knock == nil {
				d.knock = m
			}
			continue
		}
		ops = append(ops, option{m, h})
	}
	if len(ops) == 0 {
		if reason != "" && d.reason == "" {
			d.reason = reason
		}
		return d
	}
	e, stays, why := ops[0], false, ""
	switch {
	case t.Short && slices.ContainsFunc(ops, func(o option) bool { return o.m.Self }):
		e = ops[slices.IndexFunc(ops, func(o option) bool { return o.m.Self })]
		stays, why = true, "it is usually short and there is room here"
	case p.ToFreest:
		gives := func(o option) int {
			if o.alone {
				return 0
			}
			return o.cores
		}
		// Of the ones that give the most, all it asks for if they can, the one with the most left.
		e = slices.MaxFunc(ops, func(a, b option) int { return cmp.Or(gives(a)-gives(b), int(a.left-b.left)) })
		why = "the most idle one"
	default: // the first one that can give it everything; if not, the first one with something (R-2)
		free := slices.IndexFunc(ops, func(o option) bool { return !o.alone })
		every := slices.IndexFunc(ops, func(o option) bool { return !o.alone && o.cores >= t.Requested })
		if why = "the first one of your list with room"; every > free {
			why = "the first one of your list with all the cores it asks for"
		}
		if i := max(free, every); i >= 0 {
			e = ops[i]
		}
	}
	if e.m.Self && now.Sub(e.m.lastAt) < p.U.Spacing {
		return decision{reason: "spacing between admissions", cause: Wait{Cause: CausePause}, waits: []*Machine{e.m}} // it is worth waiting for
	}
	if !e.alone {
		e.share = p.climbs(e.m, t, e.share, now)
	}
	d.m, d.n, d.takes, d.waits, d.turns, d.knock = e.m, e.cores, e.takes, nil, nil, nil
	d.reason = fmt.Sprintf("%s of %d cores free, CPU at %.0f %%", e.left, e.m.Budget, e.m.CPU)
	if e.takes < Cores(e.cores) {
		d.reason = fmt.Sprintf("%s of %d cores free and it is expected to use %s, CPU at %.0f %%", e.left, e.m.Budget, e.takes, e.m.CPU)
	}
	if len(p.Machines) > 1 {
		d.reason = why + ": " + d.reason
	}
	if e.alone {
		d.reason = fmt.Sprintf("CPU at %.0f %% without trun jobs: one is admitted with 1 core", e.m.CPU)
	}
	if reason != "" {
		d.reason = reason
	}
	if !forced && !stays {
		d.before = p.skipped(t, e.m, onlyMe, a, now)
		d.last = onlyMe && d.before != ""
	}
	return d
}

// skipped says why it does not go to the first one of the order, by name: without that, whoever
// launches it does not understand why it ends up on another. To the most idle, only if no other
// one could.
func (p *Plan) skipped(t *Job, chosen *Machine, nobodyElse bool, a *ahead, now time.Time) string {
	for _, m := range p.Machines {
		if m == chosen {
			if p.ToFreest {
				continue
			}
			break
		}
		if p.ToFreest && !nobodyElse {
			break
		}
		why := cmp.Or(t.Avoid[m.Key], m.NotTaking, t.Missing(m))
		if name, ok := map[string]string{"macos": "macOS", "linux": "Linux", "windows": "Windows", "arm64": "arm64", "amd64": "amd64"}[why]; ok {
			why = "it does not run " + name
		} else if why != "" && why == t.Missing(m) && why != m.NotTaking {
			why = Lacks(why)
		}
		if why == "" && m.SwitchedOff {
			why = "it takes no jobs"
		}
		if k := t.mark(m, now); why == "" && k != nil {
			why = k.Reason
		}
		if s, r := t.stage(m, now); why == "" && s != prepared && t.Host == "" {
			if why = "its environment is not ready yet"; s == broken {
				why = r.Cause
			}
		}
		if why != "" {
			return m.Name + ": " + why
		}
		if r, ok := t.refusals[m.Key]; ok && now.Before(r.until) {
			return r.reason
		}
		h := p.roomFor(m, t)
		if h.why != "" {
			return h.why
		}
		if o, _ := a.before(m, t, &h); o != nil {
			return fmt.Sprintf("%s: %s is waiting for it first", m.Name, o.Name())
		}
		return m.Name + " had no room for all the cores"
	}
	return ""
}

// room is what a machine would give a job, or why it has nothing for it.
type room struct {
	share
	alone bool // others keep the CPU busy but trun runs nothing: one gets in
	why   string
	cause Wait
	own   bool // the obstacle is only this job's and others may overtake it
}

func (p *Plan) roomFor(m *Machine, t *Job) room {
	if o, c, why := m.occupies(t); o != nil {
		return room{why: fmt.Sprintf("waits for %s%s on %s: %s", o.Name(), t.ofAnother(o), m.Name, why), cause: waitFor(c, o), own: true}
	}
	s, present := m.gives(t, share{}), len(m.every()) > 0
	switch {
	case present && m.FreeRAM >= 0 && m.FreeRAM < p.U.FreeRAM:
		return room{why: fmt.Sprintf("%s has little memory left (%.0f %% available)", m.Name, m.FreeRAM), cause: Wait{Cause: CauseMemory}}
	case m.HeldBack && present:
		return room{why: fmt.Sprintf("CPU held back on %s (%.0f %%)", m.Name, m.CPU), cause: Wait{Cause: CauseCPU}}
	case m.HeldBack:
		return room{share: share{cores: 1, takes: m.Reserves(t, 1), left: Cores(1)}, alone: true} // RF-17
	case s.cores >= 1:
		return room{share: s}
	case m.full():
		return room{why: fmt.Sprintf("the jobs on %s already have %d cores, twice its budget: the next one gets in when one ends", m.Name, m.granted()), cause: waitFor(CauseCores, m.busiest((*Job).granted))}
	}
	return room{why: fmt.Sprintf("not enough cores free on %s (%s of %d taken)", m.Name, m.Taken(), m.Budget), cause: waitFor(CauseCores, m.busiest((*Job).Taken))}
}

// await counts the time of R-7: the ones that can are not taking jobs now.
func (p *Plan) await(t *Job, ms []*Machine, now time.Time) decision {
	if t.noMachineSince.IsZero() {
		t.noMachineSince = now
	}
	var ns []string
	for _, m := range ms {
		why := m.NotTaking
		if why == "" {
			why = "\"Use\" is switched off"
		}
		ns = append(ns, fmt.Sprintf("%s (%s)", m.Name, why))
	}
	d := decision{reason: "waits for " + strings.Join(ns, " or "), cause: Wait{Cause: CauseMachine}}
	if p.Waits > 0 && !t.OwnWait && now.Sub(t.noMachineSince) >= p.Waits {
		d.end = NoReply
		if t.Forbid && t.Host == "" {
			d.end = NoFallback
		}
	}
	return d
}

// Grant is what this machine answers to another one that asks for room (R-6).
type Grant struct {
	Cores  int
	Takes  Tenths
	Reason string
	Cause  Wait
	Retry  bool // only the pause between two jobs is missing
}

// shut says why this machine takes no job at all now; nil if it does.
func (p *Plan) shut(t *Job) *Grant {
	here := p.self()
	switch {
	case p.Closed:
		return &Grant{Reason: "it is being updated", Cause: Wait{Cause: CauseStopped}}
	case p.Paused:
		return &Grant{Reason: "the queue is paused", Cause: Wait{Cause: CauseStopped}}
	case p.StillMissing:
		return &Grant{Reason: justStarted, Cause: Wait{Cause: CauseStopped}, Retry: true}
	case here.NotTaking != "":
		return &Grant{Reason: here.NotTaking, Cause: Wait{Cause: CauseMachine}}
	case here.SwitchedOff && t.Host == "":
		return &Grant{Reason: "\"Use\" is switched off", Cause: Wait{Cause: CauseMachine}}
	}
	return nil
}

// Cede decides whether this machine makes room for a job from another one.
func (p *Plan) Cede(t *Job, now time.Time) Grant {
	here := p.self()
	if no := p.shut(t); no != nil {
		return *no
	}
	mine := p.turn(t, now)
	a := newAhead(now)
	p.line(now, func(o *Job) bool { a.waits(o); return true }, func(u *Turn) bool {
		if u != mine {
			a.keeps(p, u)
		}
		return u != mine
	})
	h := p.roomFor(here, t)
	if h.why != "" {
		mine.held = true
		return Grant{Reason: h.why, Cause: h.cause}
	}
	if o, _ := a.before(here, t, &h); o != nil {
		mine.held = true
		return Grant{Reason: "it waits behind " + o.Name() + t.ofAnother(o), Cause: waitFor(CauseTurn, o)}
	}
	if now.Sub(here.lastAt) < p.U.Spacing {
		return Grant{Reason: "spacing between admissions", Cause: Wait{Cause: CausePause}, Retry: true}
	}
	if !h.alone {
		h.share = p.climbs(here, t, h.share, now)
	}
	p.lets(t, h, now)
	p.DropTurn(t.key())
	return Grant{Cores: t.Granted, Takes: t.Takes}
}

// lets a job in on this machine.
func (p *Plan) lets(t *Job, h room, now time.Time) {
	here := p.self()
	t.Granted, t.Takes, t.Machine = h.cores, h.takes, here.Key
	here.jobs[t.key()], here.lastAt, t.Started = t, now, now
}
