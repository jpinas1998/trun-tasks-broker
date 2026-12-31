package plan

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// This file decides which jobs get in each other's way (docs/specs/0006 and 0016) and who goes first
// when they do, also between machines.

// Common is what waits for whatever the others of its project use (0016, R-3).
const Common = "common"

// ofProject are the names trun gives to what it knows that jobs share in their project (0016, R-1).
var ofProject = []string{"database", "browser", "device", "dependencies"}

// Pair are two runners of a project, each with the configuration its job carries: what is learnt
// from them overlapping only holds for the jobs with the same ones (R-9).
type Pair struct {
	Project string `json:"project"`
	Toml    string `json:"toml,omitempty"`
	A       string `json:"a"`
	B       string `json:"b"`
}

// PairOf is the same whichever goes first.
func PairOf(project, a, tomlA, b, tomlB string) Pair {
	if b < a || b == a && tomlB < tomlA {
		a, tomlA, b, tomlB = b, tomlB, a, tomlA
	}
	if tomlB != tomlA {
		tomlA += "+" + tomlB
	}
	return Pair{project, tomlA, a, b}
}

// usesOn is what a job shares on a machine: where it was launched, its terminal may say more.
func (t *Job) usesOn(m *Machine) []string {
	if m.Self && t.Origin == "" {
		return t.UsesHere
	}
	return t.Uses
}

// shared is what two jobs both use; empty if nothing. What is common may be anything, also what
// another one calls by a name of its own (R-5).
func shared(a, b []string) string {
	switch {
	case len(a) == 0 || len(b) == 0:
		return ""
	case slices.Contains(a, Common) || slices.Contains(b, Common):
		return Common
	}
	return both(a, b)
}

// both is what two jobs have in the two lists; the zero value if nothing.
func both[T comparable](a, b []T) (r T) {
	if i := slices.IndexFunc(a, func(x T) bool { return slices.Contains(b, x) }); i >= 0 {
		return a[i]
	}
	return r
}

// bothLeave is what two jobs write in their folder: `coverage` and `coverage/` are the same.
func bothLeave(a, b []string) string {
	for _, x := range a {
		for _, y := range b {
			if strings.TrimSuffix(x, "/") == strings.TrimSuffix(y, "/") {
				return max(x, y) // the one that says it is a folder
			}
		}
	}
	return ""
}

// clash says why two jobs cannot be on a machine at once; an empty cause if they can. A port and an
// environment are of the machine, whatever the project (0016, R-2 and R-7). What they use goes before
// their folder: in another one they would wait all the same. The caps of R-15 are apart.
func (m *Machine) clash(t, o *Job) (c Cause, why string) {
	if m.Self && !t.Trial && !o.Trial {
		if n := both(t.Ports, o.Ports); n != 0 && !t.Says && !o.Says {
			return CauseResource, fmt.Sprintf("both open port %d", n)
		}
		if t.Origin == "" && o.Origin == "" && t.Folder != o.Folder && (t.Installs || o.Installs) && both(t.Environs, o.Environs) != "" {
			return CauseResource, "one of the two installs the dependencies they share"
		}
	}
	if t.Project == o.Project && !t.Trial && !o.Trial { // a trial only uses its copy
		if t.Alone || o.Alone {
			return CauseResource, "one of the two has to run alone"
		}
		if r := shared(t.usesOn(m), o.usesOn(m)); r == Common {
			return CauseResource, "both use what is common in " + Short(t.Project)
		} else if slices.Contains(ofProject, r) {
			return CauseResource, "both use the " + r + " of " + Short(t.Project)
		} else if r != "" {
			return CauseResource, "both use " + r
		}
		if !t.Says && !o.Says && slices.Contains(m.Apart, PairOf(t.Project, t.Kind, t.Toml, o.Kind, o.Toml)) {
			return CauseResource, "they clashed when they ran at once"
		}
	}
	if t.Folder == o.Folder {
		switch {
		case !m.Self || t.Origin != "" || o.Origin != "":
			return CauseFolder, "its copy on " + m.Name + " is for one job at a time"
		case t.Writes || o.Writes:
			return CauseFolder, "one of the two needs the whole folder"
		case t.Unknown && o.Unknown && t.Fingerprint != "" && t.Fingerprint == o.Fingerprint:
			return CauseFolder, "the same command is already running in this folder"
		case bothLeave(t.Leaves, o.Leaves) != "":
			return CauseFolder, "both write " + bothLeave(t.Leaves, o.Leaves)
		case t.Project == o.Project && (t.Mode == "worktree" || o.Mode == "worktree"):
			return CauseFolder, "one per worktree"
		}
	}
	return "", ""
}

// InTheWay says whether a job running here keeps another one out.
func (m *Machine) InTheWay(t *Job, k Key) bool {
	o := m.jobs[k]
	if o == nil {
		return false
	}
	if c, _ := m.clash(t, o); c != "" {
		return true
	}
	x, _ := m.capped(t)
	return x != nil && t.Project == o.Project
}

// Knocks says that the job asks for room where there seems to be none, only to keep its turn.
func (t *Job) Knocks() bool { return t.knocks }

// EachJob goes through all the ones there are.
func (p *Plan) EachJob(f func(*Job)) {
	for _, t := range p.Queue {
		f(t)
	}
	for _, m := range p.Machines {
		for _, t := range m.jobs {
			f(t)
		}
	}
	for _, u := range p.Turns {
		f(u.Job)
	}
}

// capped is the job that fills the limit of its project on a machine (R-15): between two with
// different settings, both limits are met.
func (m *Machine) capped(t *Job, also ...*Job) (o *Job, limit int) {
	n := 0
	for _, x := range slices.Concat(m.every(), also) {
		if x.Project != t.Project || x.Trial {
			continue
		}
		n++
		if o == nil {
			o = x
		}
		if x.Mode == "repo" && (limit == 0 || x.Max < limit) {
			limit = max(1, x.Max)
		}
	}
	if t.Mode == "repo" && (limit == 0 || t.Max < limit) {
		limit = max(1, t.Max)
	}
	if limit == 0 || n < limit {
		return nil, 0
	}
	return o, limit
}

// occupies is the job that keeps another one out of a machine even with free cores, and why.
func (m *Machine) occupies(t *Job) (o *Job, c Cause, why string) {
	for _, x := range m.every() {
		if c, why := m.clash(t, x); c != "" {
			return x, c, why
		}
	}
	if o, n := m.capped(t); o != nil {
		if why = "one job per project"; n > 1 {
			why = fmt.Sprintf("at most %d jobs of a project at once", n)
		}
		return o, CauseResource, why
	}
	return nil, "", ""
}

// ofAnother says of which project is the one in the way, if it is not of the same one: whoever looks
// at the jobs of a project does not see it.
func (t *Job) ofAnother(o *Job) string {
	if o.Project == t.Project || o.Project == "" {
		return ""
	}
	return " of " + Short(o.Project)
}

// Short is the name of a project without its owner.
func Short(project string) string { return project[strings.LastIndexByte(project, '/')+1:] }

// Everything is what runs on a machine, also what others launched there.
func (m *Machine) Everything() []*Job { return m.every() }

// Name says which job it is, for the reasons.
func (t *Job) Name() string {
	r := cmp.Or(t.Kind, t.Runner)
	switch {
	case t.Origin == "" && t.Helps:
		return fmt.Sprintf("the help for #%d", -t.ID)
	case t.Origin == "" && r == "":
		return fmt.Sprintf("#%d", t.ID)
	case t.Origin == "":
		return fmt.Sprintf("#%d (%s)", t.ID, r)
	case r == "":
		return "another job"
	}
	return "another job (" + r + ")"
}

// Turn is the place a job from another machine keeps here from the first time it asks for room,
// whatever is missing (R-6).
type Turn struct {
	*Job
	Since, last time.Time
	unlisted    time.Time // since when its machine does not say that it has it in the queue
	held        bool      // something other than the pause has kept it out (0011, R-4)
}

const (
	turnLasts = 10 * time.Second // without asking again: it got in somewhere else, or it is gone
	justAsked = time.Second      // what its machine says may be from before it asked
	// AloneWait is how long a job that has to be repeated alone waits for its turn, at most (0014, R-12).
	AloneWait  = 3 * time.Minute
	aloneHolds = 5 * time.Minute // how long the one that has to run alone holds back the others of its project (R-8)
)

// askAgain is how often a machine that is seen busy is asked for room, to keep the turn there.
const askAgain = 3 * time.Second

// turn notes that a job from another machine asks for room.
func (p *Plan) turn(t *Job, now time.Time) *Turn {
	i := slices.IndexFunc(p.Turns, func(u *Turn) bool { return u.key() == t.key() })
	if i < 0 {
		i = len(p.Turns)
		p.Turns = append(p.Turns, &Turn{Since: now})
	}
	u := p.Turns[i]
	u.Job, u.last, u.unlisted = t, now, time.Time{}
	return u
}

// DropTurn lets go of the place of a job that is already running somewhere, or that is gone.
func (p *Plan) DropTurn(c Key) {
	p.Turns = slices.DeleteFunc(p.Turns, func(u *Turn) bool { return u.key() == c })
}

// KeepTurns lets go of the turns of a machine that says which jobs it has in the queue. One that
// has just asked may not be in what it said: it goes a moment later, unless it asks or is named.
func (p *Plan) KeepTurns(origin string, queued []int, now time.Time) {
	for _, u := range p.Turns {
		switch {
		case u.Origin != origin:
		case slices.Contains(queued, u.ID):
			u.unlisted = time.Time{}
		case u.unlisted.IsZero():
			u.unlisted = now
		}
	}
	p.dropTurns(now)
}

func (p *Plan) dropTurns(now time.Time) {
	p.Turns = slices.DeleteFunc(p.Turns, func(u *Turn) bool {
		return now.Sub(u.last) > turnLasts || !u.unlisted.IsZero() && now.Sub(u.last) > justAsked
	})
}

// holds says whether a job that waits for the ones in its way still keeps back those that arrive
// later. since is when it began to wait.
func (t *Job) holds(since, now time.Time) bool {
	return !t.Alone || since.IsZero() || now.Sub(since) <= aloneHolds
}

// ahead is what the jobs in front leave to the ones behind, by machine.
type ahead struct {
	room map[string]*Job   // it waits for any room there: nobody goes in before
	own  map[string][]*Job // it only stops the ones that get in its way
	kept map[string]share  // what the turns are about to take
	who  map[string]*Job   // the first one that is about to take them
	now  time.Time
}

func newAhead(now time.Time) *ahead {
	return &ahead{map[string]*Job{}, map[string][]*Job{}, map[string]share{}, map[string]*Job{}, now}
}

// waits notes down what a queued job is waiting for.
func (a *ahead) waits(t *Job) {
	for k := range t.waitsFor {
		if a.room[k] == nil {
			a.room[k] = t
		}
	}
	if !t.holds(t.aloneSince, a.now) {
		return
	}
	for k := range t.inTurn {
		a.own[k] = append(a.own[k], t)
	}
}

// keeps notes down the turn of a job from another machine: with room for it, it will take it as
// soon as it asks again. If it goes behind another one, those cores are still for anybody.
func (a *ahead) keeps(p *Plan, u *Turn) {
	here := p.self()
	switch h := p.roomFor(here, u.Job); {
	case h.why == "":
		o, _ := a.before(here, u.Job, &h)
		if a.own[here.Key] = append(a.own[here.Key], u.Job); o != nil {
			return
		}
		a.kept[here.Key] = a.kept[here.Key].plus(h.share)
		if a.who[here.Key] == nil {
			a.who[here.Key] = u.Job
		}
	case h.own && !u.holds(u.Since, a.now):
	case h.own:
		a.own[here.Key] = append(a.own[here.Key], u.Job)
	case a.room[here.Key] == nil:
		a.room[here.Key] = u.Job
	}
}

// before is the job in front that keeps t out of m although there is room; in h stays what is
// left to it. any says that the one in front waits for any room, and not only for its own.
func (a *ahead) before(m *Machine, t *Job, h *room) (o *Job, any bool) {
	if o := a.room[m.Key]; o != nil {
		return o, true
	}
	for _, o := range a.own[m.Key] {
		if c, _ := m.clash(t, o); c != "" {
			return o, false
		}
		if t.Project == o.Project {
			if x, _ := m.capped(o); x != nil { // it waits for the limit: one more would delay it
				return o, false
			}
		}
	}
	if k := a.kept[m.Key]; k.cores > 0 {
		if h.share = m.gives(t, k); h.alone || h.cores < 1 {
			return a.who[m.Key], true
		}
	}
	return nil, false
}

// line goes through the ones waiting for this machine in the order they arrived: its own queue
// and, between them, the turns of the others.
func (p *Plan) line(now time.Time, own func(*Job) bool, turn func(*Turn) bool) {
	p.dropTurns(now)
	us := slices.Clone(p.Turns)
	slices.SortStableFunc(us, func(a, b *Turn) int { return a.Since.Compare(b.Since) })
	for _, t := range slices.Clone(p.Queue) {
		for len(us) > 0 && us[0].Since.Before(t.QueuedAt) && !t.first {
			if !turn(us[0]) {
				return
			}
			us = us[1:]
		}
		if !own(t) {
			return
		}
	}
	for _, u := range us {
		if !turn(u) {
			return
		}
	}
}
