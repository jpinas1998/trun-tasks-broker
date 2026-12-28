package plan

import (
	"slices"
	"testing"
	"time"
)

func total(rs []Wait) (d time.Duration) {
	for _, r := range rs {
		d += time.Duration(r.MS) * time.Millisecond
	}
	return d
}

// run evaluates every half second, as trund does, from one second to another.
func run(p *Plan, from, to float64) (out []*Trabajo) {
	for s := from; s <= to; s += 0.5 {
		out = append(out, p.Evaluar(t0.Add(time.Duration(s*float64(time.Second))))...)
	}
	return out
}

func same(t *testing.T, what string, got []Wait, want ...Wait) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s: %+v, want %+v", what, got, want)
	}
}

// 0005, CA-4: each second goes to its cause, with the job that made it wait.
func TestCauses(t *testing.T) {
	p, _ := nuevo(6)
	a, b := tr(1, "a", 2), tr(2, "a", 2)
	b.Carpeta = "a-2"
	p.Encolar(a)
	p.Encolar(b)
	espera(t, run(p, 0, 3.5), 1)
	p.Quitar(Clave{"", 1})
	p.Encolar(tr(3, "c", 6))
	p.Cola[0], p.Cola[1] = p.Cola[1], p.Cola[0]
	espera(t, run(p, 4, 6.5), 3)
	p.Quitar(Clave{"", 3})
	espera(t, run(p, 7, 7), 2)
	same(t, "waited", b.Waited, Wait{Cause: CauseResource, ID: 1, Project: "a", MS: 4000}, Wait{Cause: CauseCores, ID: 3, Project: "c", MS: 3000})
	same(t, "with room", b.WithRoom, Wait{Reason: "uses the same as another job", MS: 4000})

	// Same folder, and behind another one that waits for cores.
	p, m := nuevo(6)
	x, y, z := tr(1, "a", 6), tr(2, "a", 2), tr(3, "b", 2)
	w := tr(4, "d", 2)
	x.Modo, y.Modo = "worktree", "worktree"
	for _, t := range []*Trabajo{x, y, z, w} {
		p.Encolar(t)
	}
	run(p, 0, 1)
	if y.Cause != (Wait{Cause: CauseFolder, ID: 1, Project: "a"}) || z.Cause != (Wait{Cause: CauseCores, ID: 1, Project: "a"}) || w.Cause != z.Cause {
		t.Errorf("%+v %+v %+v", y.Cause, z.Cause, w.Cause)
	}
	p.MedirCPU(m, 95)
	run(p, 1, 1)
	if z.Cause.Cause != CauseCPU {
		t.Errorf("%+v", z.Cause)
	}
}

// 0005, R-4: a stopped queue wins over any other cause, and a machine that takes no jobs is one.
func TestCauseStopped(t *testing.T) {
	p, n, c, _ := grupo(4, 4, 4)
	x := tr(1, "a", 2)
	p.Pausada = true
	p.Encolar(x)
	run(p, 0, 2)
	p.Pausada, n.NoRecibe, n.Offline, c.NoRecibe = false, "sin conexión", true, "tiene poco disco"
	x.Prohibir = true
	run(p, 2, 5)
	same(t, "waited", x.Waited, Wait{Cause: CauseStopped, MS: 2000}, Wait{Cause: CauseMachine, MS: 3000})
	same(t, "with room", x.WithRoom, Wait{Reason: "tiene poco disco", MS: 3000}) // the one that is offline does not count
}

// 0005, CA-6 and CA-13: all at once and with room for everyone, only the pause is waited for.
func TestCausePause(t *testing.T) {
	p, _ := nuevo(6)
	p.U.Separacion = 1500 * time.Millisecond
	var ts []*Trabajo
	for i, pr := range []string{"a", "b", "c"} {
		ts = append(ts, tr(i+1, pr, 1))
		p.Encolar(ts[i])
	}
	espera(t, run(p, 0, 3), 1, 2, 3)
	same(t, "the second", ts[1].Waited, Wait{Cause: CausePause, MS: 1500})
	same(t, "the third, right behind", ts[2].Waited, Wait{Cause: CausePause, MS: 3000})
	same(t, "with room", ts[2].WithRoom)
}

// 0005, CA-6: the time another machine holds the request goes to the cause it reports; the rest, to the reply.
func TestCauseFromAnotherMachine(t *testing.T) {
	p, _, _, _ := grupo(4, 0, 4)
	x := tr(1, "a", 2)
	p.Encolar(x)
	espera(t, p.Evaluar(t0), 1)
	p.Confirmar(x, 2, []Wait{{Cause: CausePause, MS: 1400}}, t0.Add(1500*time.Millisecond))
	same(t, "room in the end", x.Waited, Wait{Cause: CauseReply, MS: 100}, Wait{Cause: CausePause, MS: 1400})

	y := tr(2, "b", 2)
	p.Encolar(y)
	p.Evaluar(t0)
	p.Evaluar(t0.Add(2 * time.Second))
	p.Rechazar(y, Refusal{Reason: "nuc no contesta", Until: t0.Add(15 * time.Second)}, t0.Add(5*time.Second))
	espera(t, p.Evaluar(t0.Add(5*time.Second)), 2)
	if same(t, "no answer", y.Waited, Wait{Cause: CauseReply, MS: 5000}); y.Maquina != "mac" {
		t.Error(y.Maquina)
	}

	// If it says why not, that is the cause until it is asked again.
	z := tr(3, "c", 2)
	z.Prohibir = true
	p.Encolar(z)
	other := Wait{Cause: CauseResource, From: "pc", ID: 7, Project: "c"}
	p.Evaluar(t0)
	p.Rechazar(z, Refusal{Reason: "no", Cause: other, Until: t0.Add(3 * time.Second), Held: []Wait{{Cause: CauseResource, MS: 99999}}}, t0.Add(time.Second))
	run(p, 1, 3)
	other.MS = 2000
	same(t, "the cause it gives", z.Waited, Wait{Cause: CauseResource, MS: 1000}, other)
}

// 0005, CA-7: waiting with room looks at the cores the job would have got, even if that machine
// could not run it.
func TestWaitWithRoom(t *testing.T) {
	wait := func(nuc int, full ...string) *Trabajo {
		p, n, _, _ := grupo(nuc, 0, 4)
		for _, k := range full {
			o := p.Maquina(k)
			o.Ajenos = []*Trabajo{{ID: 9, Origen: "x", Proyecto: "x", Carpeta: "x", Concedidos: o.Presupuesto}}
		}
		x := tr(1, "a", 4)
		x.Aqui, x.LocalReason = PorOrden, "uses localhost:3000"
		p.Encolar(x)
		run(p, 0, 5)
		n.Frenada = true // and a held-back one does not count
		run(p, 5, 8)
		return x
	}
	reason := Wait{Reason: "can only run here: uses localhost:3000", MS: 5000}
	same(t, "the other one free", wait(4, "mac").WithRoom, reason)
	same(t, "the other one, smaller than the request", wait(3, "mac").WithRoom, reason)
	same(t, "both full", wait(4, "mac", "nuc").WithRoom)
}

// 0005, R-3: a job that comes back after a restart gets its place in the queue back.
func TestBackToItsPlace(t *testing.T) {
	p, _ := nuevo(6)
	p.Pausada = true
	for _, i := range []int{1, 4, 2, 5, 3} {
		x := tr(i, "a", 1)
		x.Encolado = t0.Add(time.Duration(i) * time.Second)
		p.Encolar(x)
	}
	if got := ids(p.Cola); !slices.Equal(got, []int{1, 2, 3, 4, 5}) {
		t.Error(got)
	}
}
