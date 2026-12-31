package plan

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// This file keeps track of how long each job waits and why (0005, R-4 and R-5).

// Cause is why a job waits.
type Cause string

const (
	CauseResource Cause = "resource" // another job uses the same, or there is a limit per project
	CauseFolder   Cause = "folder"   // another job needs its whole folder, writes the same in it or uses its copy on that machine
	CauseCores    Cause = "cores"    // none left
	CauseCPU      Cause = "cpu"      // above the limit
	CauseMemory   Cause = "memory"   // little left (0006, R-13)
	CausePause    Cause = "pause"    // the one between two jobs
	CauseTurn     Cause = "turn"     // another job ahead waits for the same room
	CauseTrial    Cause = "trial"    // another machine has to try its recipe first (0007, R-9)
	CauseReply    Cause = "reply"    // room was asked for and there is no answer, or a no without a cause
	CauseMachine  Cause = "machine"  // it takes no jobs
	CauseStopped  Cause = "stopped"  // the queue is paused, or trun is starting or updating
)

// Wait is the time spent on one thing: a cause, with the job behind it if there is one; or a
// reason, for the time when some machine had room.
type Wait struct {
	Cause   Cause  `json:"cause,omitempty"`
	From    string `json:"from,omitempty"` // machine that launched that job; empty, the same as this one
	ID      int    `json:"id,omitempty"`
	Project string `json:"project,omitempty"`
	Reason  string `json:"reason,omitempty"`
	MS      int64  `json:"ms"`
}

func (w Wait) same(o Wait) bool {
	w.MS, o.MS = 0, 0
	return w == o
}

// AddWait adds some time to what is already there.
func AddWait(ws []Wait, w Wait) []Wait {
	if w.MS == 0 {
		return ws
	}
	i := slices.IndexFunc(ws, w.same)
	if i < 0 {
		return append(ws, w)
	}
	if ws[i].MS += w.MS; ws[i].MS <= 0 {
		ws = slices.Delete(ws, i, i+1)
	}
	return ws
}

func waitFor(c Cause, o *Job) Wait {
	if o == nil {
		return Wait{Cause: c}
	}
	id := o.ID
	if o.Helps { // the number of the job it helps with
		id = -id
	}
	return Wait{Cause: c, From: o.Origin, ID: id, Project: o.Project}
}

// inherited tells whether the job ahead is not waiting for room: the one behind waits for the
// same thing.
func (c Cause) inherited() bool { return c == CausePause || c == CauseReply || c == CauseStopped }

// tally adds the time since the last call to the cause it had then.
func (t *Job) tally(now time.Time) {
	if t.since.IsZero() {
		t.since = now
		return
	}
	n := now.Sub(t.since).Milliseconds()
	if n <= 0 {
		return
	}
	t.since = t.since.Add(time.Duration(n) * time.Millisecond) // keeps what does not make a full ms
	w := t.Cause
	w.MS = n
	t.Waited = AddWait(t.Waited, w)
	if t.roomReason != "" {
		t.WithRoom = AddWait(t.WithRoom, Wait{Reason: t.roomReason, MS: n})
	}
}

// replies is what it has waited for answers, in ms.
func (t *Job) replies() int64 {
	if i := slices.IndexFunc(t.Waited, Wait{Cause: CauseReply}.same); i >= 0 {
		return t.Waited[i].MS
	}
	return 0
}

// answered closes a request to another machine: the time it was held for is not reply time.
func (t *Job) answered(now time.Time, held []Wait) {
	t.tally(now)
	left := t.replies() - t.repliesBefore // less than since it was asked, if the queue was stopped meanwhile
	for _, w := range held {
		if w.MS = min(w.MS, left); w.MS > 0 {
			left -= w.MS
			t.Waited = AddWait(AddWait(t.Waited, Wait{Cause: CauseReply, MS: -w.MS}), w)
		}
	}
}

// busiest is the job that has the most of something on a machine.
func (m *Machine) busiest(what func(*Job) Tenths) *Job {
	ts := m.every()
	if len(ts) == 0 {
		return nil
	}
	return slices.MaxFunc(ts, func(a, b *Job) int { return cmp.Compare(what(a), what(b)) })
}

// wasted tells why a waiting job does not run on the first machine that has free the cores it
// would give it. Empty if none has.
func (p *Plan) wasted(t *Job, a *ahead, now time.Time) string {
	if t.Cause.Cause.inherited() {
		return ""
	}
	for _, m := range p.Machines {
		if m.Offline || m.SwitchedOff || m.HeldBack || !m.GivesAll(t) {
			continue
		}
		return t.whyNot(m, a, now)
	}
	return ""
}

var causeText = map[Cause]string{CauseResource: "uses the same as another job", CauseFolder: "uses the same folder as another job", CauseMemory: "it is low on memory"}

// kind is a reason without what is only of that job, which goes after a colon or in brackets.
func kind(reason string) string {
	if i := strings.IndexAny(reason, ":("); i > 0 {
		reason = reason[:i]
	}
	return strings.TrimSpace(reason)
}

// whyNot is the reason without names or numbers: it is added up with that of other jobs.
func (t *Job) whyNot(m *Machine, a *ahead, now time.Time) string {
	switch {
	case t.Recheck && !m.Self:
		return "repeated where it was launched"
	case t.Host != "" && m.Key != t.Host:
		return "asked for a machine with --host"
	case t.Here == ByOrder && !m.Self:
		return "can only run where it was launched: " + cmp.Or(t.LocalReason, "--local")
	case t.Here != "" && !m.Self:
		return "can only run where it was launched: " + kind(t.Here)
	case t.Forbid && m.Self:
		return "cannot run where it was launched"
	case t.Avoid[m.Key] != "":
		return kind(t.Avoid[m.Key])
	case m.NotTaking != "":
		return m.NotTaking
	}
	if f := t.Missing(m); f != "" {
		return "missing " + f
	}
	if k := t.mark(m, now); k != nil {
		if k.Fingerprint != "" { // its reason says how many tests fail
			return "it comes out worse there"
		}
		return kind(k.Reason)
	}
	if s, _ := t.stage(m, now); s != prepared && t.Host == "" {
		return map[stage]string{pending: "its environment is not ready yet", broken: "its environment does not work there", cancelled: "its environment is not ready yet"}[s]
	}
	c := CauseTurn
	h := room{share: m.gives(t, share{})}
	if o, why, _ := m.occupies(t); o != nil {
		c = why
	} else if o, _ := a.before(m, t, &h); o != nil {
		c = CauseTurn
	} else if r, ok := t.refusals[m.Key]; ok && now.Before(r.until) {
		c = r.cause.Cause
	}
	return cmp.Or(causeText[c], "waits behind another job")
}
