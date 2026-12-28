package plan

import (
	"cmp"
	"slices"
	"time"
)

// This file keeps track of how long each job waits and why (0005, R-4 and R-5).

// Cause is why a job waits.
type Cause string

const (
	CauseResource Cause = "resource" // another job uses the same, or there is a limit per project
	CauseFolder   Cause = "folder"   // another job uses its folder, or its copy on that machine
	CauseCores    Cause = "cores"    // none left
	CauseCPU      Cause = "cpu"      // above the limit
	CausePause    Cause = "pause"    // the one between two jobs
	CauseTurn     Cause = "turn"     // another job ahead waits for the same room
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

func waitFor(c Cause, o *Trabajo) Wait {
	if o == nil {
		return Wait{Cause: c}
	}
	return Wait{Cause: c, From: o.Origen, ID: o.ID, Project: o.Proyecto}
}

// inherited tells whether the job ahead is not waiting for room: the one behind waits for the
// same thing.
func (c Cause) inherited() bool { return c == CausePause || c == CauseReply || c == CauseStopped }

// tally adds the time since the last call to the cause it had then.
func (t *Trabajo) tally(now time.Time) {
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

// answered closes a request to another machine: the time it was held for is not reply time.
func (t *Trabajo) answered(now time.Time, held []Wait) {
	t.tally(now)
	left := now.Sub(t.askedAt).Milliseconds()
	for _, w := range held {
		if w.MS = min(w.MS, left); w.MS > 0 {
			left -= w.MS
			t.Waited = AddWait(AddWait(t.Waited, Wait{Cause: CauseReply, MS: -w.MS}), w)
		}
	}
}

// busiest is the job with the most cores on a machine.
func (m *Maquina) busiest() *Trabajo {
	ts := m.todos()
	if len(ts) == 0 {
		return nil
	}
	return slices.MaxFunc(ts, func(a, b *Trabajo) int { return cmp.Compare(a.Concedidos, b.Concedidos) })
}

// wasted tells why a waiting job does not run on the first machine that has free the cores it
// would give it. Empty if none has.
func (p *Plan) wasted(t *Trabajo, taken map[string]*Trabajo, now time.Time) string {
	if t.Cause.Cause.inherited() {
		return ""
	}
	for _, m := range p.Maquinas {
		n := min(t.Pedidos, m.Presupuesto)
		if m.Offline || m.SinUsar || m.Frenada || n < 1 || m.Presupuesto-m.EnUso() < n {
			continue
		}
		return t.whyNot(m, taken[m.Clave] != nil, now)
	}
	return ""
}

var causeText = map[Cause]string{CauseResource: "uses the same as another job", CauseFolder: "uses the same folder as another job"}

// whyNot is the reason without names or numbers: it is added up with that of other jobs.
func (t *Trabajo) whyNot(m *Maquina, taken bool, now time.Time) string {
	switch {
	case t.Comprueba && !m.Yo:
		return "repeated where it was launched"
	case t.Host != "" && m.Clave != t.Host:
		return "asked for a machine with --host"
	case t.Aqui == PorOrden && !m.Yo:
		return "can only run here: " + cmp.Or(t.LocalReason, "--local")
	case t.Aqui != "" && !m.Yo:
		return "can only run here: " + t.Aqui
	case t.Prohibir && m.Yo:
		return "cannot run where it was launched"
	case t.Evita[m.Clave] != "":
		return t.Evita[m.Clave]
	case m.NoRecibe != "":
		return m.NoRecibe
	}
	if f := t.Falta(m); f != "" {
		return "missing " + f
	}
	if k := t.marca(m, now); k != nil {
		return k.Motivo
	}
	c := CauseTurn
	if o := ocupa(m, t); o != nil {
		c = occupiedCause(t, o)
	} else if r, ok := t.rechazos[m.Clave]; ok && !taken && now.Before(r.hasta) {
		c = r.cause.Cause
	}
	return cmp.Or(causeText[c], "waits behind another job")
}
