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
	m := &Machine{Key: "mac", Name: "mac", Yo: true, Budget: budget}
	p.Add(m)
	return p, m
}

// grupo: nuc, pc y este (mac), en ese orden.
func group(nuc, pc, mac int) (p *Plan, n, c, m *Machine) {
	p = &Plan{U: Thresholds{High: 85, Low: 70}, Waits: 10 * time.Minute}
	n = &Machine{Key: "nuc", Name: "nuc", Budget: nuc, Capabilities: map[string]string{"linux": "", "node": "20.9.0"}}
	c = &Machine{Key: "pc", Name: "pc", Budget: pc, Capabilities: map[string]string{"linux": "", "node": "22.1.0", "flutter": ""}}
	m = &Machine{Key: "mac", Name: "mac", Yo: true, Budget: mac, Capabilities: map[string]string{"macos": "", "node": ""}}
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
		t.Fatalf("salen %v, esperado %v", ids(got), want)
	}
}

// va encola y dice a qué equipo se manda; los de fuera contestan que sí.
func va(t *testing.T, p *Plan, x *Job) string {
	t.Helper()
	p.Enqueue(x)
	for _, s := range p.Evaluate(t0) {
		if s.Reserving {
			p.Confirm(s, s.Granted, nil, t0)
		}
	}
	if x.End != "" {
		return x.End
	}
	if x.Machine == "" {
		return "espera"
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
	if a.Granted != 4 || b.Granted != 2 || m.InUse() != 6 {
		t.Fatalf("concedidos %d y %d", a.Granted, b.Granted)
	}
	if !strings.Contains(c.Reason, "sin núcleos libres") {
		t.Error(c.Reason)
	}
	p.Remove(Key{"", 1})
	waits(t, p.Evaluate(t0), 3)
}

func TestHysteresis(t *testing.T) { // RF-15 y RF-17
	p, m := newOne(6)
	p.Enqueue(tr(1, "a", 2))
	waits(t, p.Evaluate(t0), 1)
	p.MeasureCPU(m, 90)
	b := tr(2, "b", 2)
	p.Enqueue(b)
	waits(t, p.Evaluate(t0))
	p.MeasureCPU(m, 75) // entre umbrales: sigue frenada
	waits(t, p.Evaluate(t0))
	if !strings.Contains(b.Reason, "CPU frenada") {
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
	waits(t, p.Evaluate(t0), 3) // sin nada en marcha entra uno, con 1 núcleo
	if c.Granted != 1 {
		t.Errorf("concedidos %d", c.Granted)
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

func TestProject(t *testing.T) { // RF-18 y RF-19
	p, _ := newOne(6)
	a, b := tr(1, "a", 2), tr(2, "a", 2)
	b.Folder = "a-2"
	p.Enqueue(a)
	p.Enqueue(b)
	p.Enqueue(tr(3, "c", 2))
	waits(t, p.Evaluate(t0), 1, 3)
	if b.Reason != "otro trabajo del mismo proyecto en mac (#1)" {
		t.Error(b.Reason)
	}
	b.Mode = "worktree"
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
		t.Errorf("subir no adelantó: %v", ids(e))
	}
	p, _ = newOne(2) // el primero espera a que pase la separación: el segundo, detrás
	p.U.Spacing = time.Second
	p.Enqueue(tr(1, "a", 1))
	p.Evaluate(t0)
	b := tr(2, "b", 1)
	c = tr(3, "c", 1)
	p.Enqueue(b)
	p.Enqueue(c)
	waits(t, p.Evaluate(t0))
	if c.Reason != "espera detrás de #2" {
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

// CA-1: en mi orden, el primero que puede dárselo todo.
func TestInMyOrder(t *testing.T) {
	p, _, _, _ := group(12, 6, 6)
	p.U.Spacing = 1500 * time.Millisecond // la pausa no cambia el orden
	for i, q := range []string{"nuc", "nuc", "nuc", "pc", "mac"} {
		if m := va(t, p, tr(i+1, string(rune('a'+i)), 4)); m != q {
			t.Errorf("el %d va a %s, no a %s", i+1, m, q)
		}
	}
	p, _, _, _ = group(4, 4, 4)
	for i, q := range []string{"nuc", "pc", "mac", "espera"} {
		if m := va(t, p, tr(i+1, string(rune('a'+i)), 4)); m != q {
			t.Errorf("el %d va a %s, no a %s", i+1, m, q)
		}
	}
	// Si ninguno puede con todo, el primero con algo libre.
	p, _, _, _ = group(2, 3, 3)
	if m := va(t, p, tr(1, "a", 4)); m != "nuc" {
		t.Error(m)
	}
	// El primero está ocupado con cosas suyas: va al segundo.
	p, n, _, _ := group(4, 4, 4)
	n.Guests = []*Job{{Origin: "pc", ID: 9, Project: "z", Folder: "pc:z", Granted: 3}}
	if m := va(t, p, tr(1, "a", 4)); m != "pc" {
		t.Error(m)
	}
	p, n, _, _ = group(4, 4, 4)
	n.HeldBack, n.CPU = true, 99
	if m := va(t, p, tr(1, "a", 4)); m != "pc" {
		t.Errorf("con la CPU ocupada: %s", m)
	}
}

// CA-2
func TestToFreest(t *testing.T) {
	p, _, _, _ := group(4, 8, 6)
	p.ToFreest = true
	for i, q := range []string{"pc", "pc", "mac", "pc", "nuc"} { // libres: 4/8/6, 4/7/6, 4/5/6, 4/5/3, 4/4/3
		n := []int{1, 2, 3, 1, 1}[i]
		if m := va(t, p, tr(i+1, string(rune('a'+i)), n)); m != q {
			t.Errorf("el %d va a %s, no a %s", i+1, m, q)
		}
	}
}

// CA-8: en otro equipo, una copia no se comparte aunque el proyecto admita varios.
func TestOneAtATimePerCopy(t *testing.T) {
	p, n, _, _ := group(8, 0, 8)
	a, b, c := tr(1, "a", 1), tr(2, "a", 1), tr(3, "a", 1)
	c.Folder = "a-2"
	for _, x := range []*Job{a, b, c} {
		x.Max = 3
	}
	if va(t, p, a) != "nuc" || va(t, p, b) != "mac" || va(t, p, c) != "nuc" {
		t.Errorf("%s %s %s", a.Machine, b.Machine, c.Machine)
	}
	if n.InUse() != 2 {
		t.Error(n.InUse())
	}
}

// CA-10, CA-40: herramientas, marcas y qué pasa si todos están marcados.
func TestToolsAndMarks(t *testing.T) {
	p, n, c, _ := group(8, 8, 8)
	f := tr(1, "app", 2)
	f.Tools, f.Runner = []string{"flutter"}, "flutter"
	if m := va(t, p, f); m != "pc" {
		t.Error(m)
	}
	x := tr(2, "otra", 2) // nadie la tiene: corre aquí y falla como sin trun
	x.Tools = []string{"ruby"}
	if m := va(t, p, x); m != "mac" {
		t.Error(m)
	}
	n.Marks = []Mark{{Project: "web", Runner: "vitest", Reason: "falla solo allí", Lock: "L", Toml: "T", Expires: t0.Add(time.Hour)}}
	web := func(id int) *Job { w := tr(id, "web", 1); w.Lock, w.Toml, w.Max = "L", "T", 9; return w }
	w := web(3)
	if m := va(t, p, w); m != "pc" {
		t.Errorf("no respeta la marca: %s", m)
	}
	for what, changes := range map[string]func(*Job){"otro runner": func(w *Job) { w.Runner = "tsc" }, "otro lockfile": func(w *Job) { w.Lock = "M" },
		"otro .trun.toml": func(w *Job) { w.Toml = "U" }} {
		p.Remove(Key{"", 4})
		w := web(4)
		w.Folder = what
		changes(w)
		if m := va(t, p, w); m != "nuc" {
			t.Errorf("%s: la marca seguía valiendo (%s)", what, m)
		}
	}
	if n.Marks[0].holds(web(5), nil, t0.Add(2*time.Hour)) {
		t.Error("la marca no caduca")
	}
	// Todos los que pueden están marcados: al primero, no aquí ni a esperar.
	c.Marks = []Mark{{Project: "app", Reason: "flutter pub get falla", Lock: ""}}
	p.Remove(Key{"", 1})
	g := tr(6, "app", 2)
	g.Tools = []string{"flutter"}
	if m := va(t, p, g); m != "pc" {
		t.Error(m)
	}
	// La herramienta que faltaba aparece: la marca se va sola.
	mk := Mark{Project: "a", Missing: "uv"}
	if y := tr(7, "a", 1); !mk.holds(y, nil, t0) || mk.holds(y, map[string]string{"uv": ""}, t0) {
		t.Error("marca de herramienta")
	}
}

func TestVersions(t *testing.T) { // RF-46
	caps := map[string]string{"python": "3.12.4", "node": "20.9.0", "docker": ""}
	for q, si := range map[string]bool{"python": true, "python>=3.12": true, "python >= 3.13": false, "python>3.12": false, "python<3.13,>=3.11": true, "python==3.12": true,
		"python==3.1": false, "python~=3.12.1": true, "python~=3.11.1": false, "python~=3.9": true, "python!=3.12": false, "python<=3.12": true, "node<20": false, "docker>=20": true, "uv>=1": false} {
		if Meets(caps, q) != si {
			t.Errorf("%s: %v", q, !si)
		}
	}
	p, _, _, _ := group(4, 4, 4)
	x := tr(1, "a", 1)
	x.Requires = []string{"node>=22"}
	if q := va(t, p, x); q != "pc" {
		t.Error(q)
	}
}

// CA-17 y CA-35: «Usar» apagado.
func TestUse(t *testing.T) {
	p, n, c, m := group(4, 4, 4)
	m.SwitchedOff, n.SwitchedOff = true, true
	if q := va(t, p, tr(1, "a", 1)); q != "pc" {
		t.Error(q)
	}
	c.NotTaking = "sin conexión"
	x := tr(2, "b", 1)
	if q := va(t, p, x); q != "mac" || x.Notice == "" || !x.Last {
		t.Errorf("%s %q", q, x.Notice)
	}
	// El único que puede tiene «Usar» apagado y no es este: se espera y se dice.
	p, _, c, _ = group(4, 4, 4)
	c.SwitchedOff = true
	y := tr(3, "c", 1)
	y.Requires = []string{"flutter"}
	if q := va(t, p, y); q != "espera" || !strings.Contains(y.Reason, "pc («Usar» está apagado)") {
		t.Errorf("%s %q", q, y.Reason)
	}
	p.Enqueue(tr(4, "d", 1)) // los demás avanzan
	if s := p.Evaluate(t0.Add(time.Minute)); !slices.Equal(ids(s), []int{4}) {
		t.Error(ids(s))
	}
	if s := p.Evaluate(t0.Add(11 * time.Minute)); len(s) != 1 || s[0].End != NoReply {
		t.Errorf("%+v", s)
	}
	// Pero con --host va igual.
	z := tr(5, "e", 1)
	z.Host = "pc"
	if q := va(t, p, z); q != "pc" {
		t.Error(q)
	}
}

// CA-18 y CA-22: los demás sin conexión.
func TestOffline(t *testing.T) {
	p, n, c, _ := group(4, 4, 4)
	n.NotTaking, c.NotTaking = "sin conexión", "otra versión de trun"
	if q := va(t, p, tr(1, "a", 1)); q != "mac" {
		t.Error(q)
	}
	x := tr(2, "b", 1)
	x.Requires = []string{"linux"}
	if q := va(t, p, x); q != "espera" || x.Reason != "espera a nuc (sin conexión) o a pc (otra versión de trun)" {
		t.Errorf("%s %q", q, x.Reason)
	}
	n.NotTaking = "" // vuelve a tiempo
	if s := p.Evaluate(t0.Add(9 * time.Minute)); len(s) != 1 || s[0].Machine != "nuc" {
		t.Errorf("%+v", s)
	}
	y := tr(3, "c", 1)
	y.Requires = []string{"docker"}
	if q := va(t, p, y); q != NoCapable || !strings.Contains(y.Reason, "docker") {
		t.Errorf("%s %q", q, y.Reason)
	}
}

// CA-21
func TestShortStays(t *testing.T) {
	p, _, _, _ := group(8, 8, 4)
	a, b := tr(1, "a", 4), tr(2, "b", 4)
	a.Short, b.Short = true, true
	if q := va(t, p, a); q != "mac" {
		t.Error(q)
	}
	if q := va(t, p, b); q != "nuc" { // aquí ya no hay sitio
		t.Error(q)
	}
}

// CA-28
func TestForbidAndWarn(t *testing.T) {
	p, n, c, m := group(4, 4, 4)
	p.Machines = []*Machine{m, n, c}
	a := tr(1, "a", 1)
	a.Forbid = true
	if q := va(t, p, a); q != "nuc" {
		t.Error(q)
	}
	b := tr(2, "b", 1)
	if q := va(t, p, b); q != "mac" || b.Last {
		t.Errorf("por orden no es «porque nadie más pudo»: %s %v", q, b.Last)
	}
	n.NotTaking, c.NotTaking = "sin conexión", "sin conexión"
	d := tr(3, "d", 1)
	d.Forbid = true
	if q := va(t, p, d); q != "espera" {
		t.Error(q)
	}
	e := tr(4, "e", 1)
	if q := va(t, p, e); q != "mac" || e.Last {
		t.Error("es el primero de la lista: iba a él igual")
	}
	p.Machines = []*Machine{n, c, m}
	e = tr(5, "f", 1)
	if q := va(t, p, e); q != "mac" || !e.Last || e.Before != "nuc: sin conexión" {
		t.Errorf("solo quedaba este: %s %v %q", q, e.Last, e.Before)
	}
	if s := p.Evaluate(t0.Add(time.Hour)); len(s) != 1 || s[0].End != NoFallback {
		t.Errorf("%+v", s)
	}
}

// CA-20: cada equipo decide sobre sí mismo; el que recibe un no pasa al siguiente.
func TestCede(t *testing.T) {
	p, m := newOne(4)
	m.Key = "nuc"
	p.U.Spacing = time.Second
	de := func(o string, id, n int) *Job {
		x := tr(id, o+"-p", n)
		x.Origin, x.Folder = o, o+":/p"
		return x
	}
	if c := p.Cede(de("a", 1, 3), t0); c.Cores != 3 {
		t.Fatal(c)
	}
	if c := p.Cede(de("b", 1, 3), t0); c.Cores != 0 || !c.Retry || c.Cause.Cause != CausePause {
		t.Errorf("%+v", c)
	}
	if c := p.Cede(de("b", 1, 3), t0.Add(time.Second)); c.Cores != 1 {
		t.Error(c)
	}
	if c := p.Cede(de("c", 1, 1), t0.Add(2*time.Second)); c.Cores != 0 || c.Retry || !strings.Contains(c.Reason, "sin núcleos") ||
		c.Cause != (Wait{Cause: CauseCores, From: "a", ID: 1, Project: "a-p"}) {
		t.Errorf("%+v", c)
	}
	p.Remove(Key{"a", 1})
	p.Enqueue(tr(1, "mío", 4)) // lo suyo, que ya esperaba, va antes
	p.Evaluate(t0.Add(1500 * time.Millisecond))
	if c := p.Cede(de("c", 1, 1), t0.Add(1600*time.Millisecond)); c.Cores != 0 || c.Cause.Cause != CauseTurn {
		t.Errorf("%+v", c)
	}
	p.Remove(Key{"", 1})
	m.SwitchedOff = true
	x := de("c", 2, 1)
	if c := p.Cede(x, t0.Add(time.Minute)); c.Cores != 0 || c.Cause.Cause != CauseMachine {
		t.Error("con «Usar» apagado")
	}
	x.Host = "nuc"
	if c := p.Cede(x, t0.Add(time.Minute)); c.Cores != 1 {
		t.Error("--host manda sobre «Usar»")
	}

	q, _, _, _ := group(4, 4, 4)
	y := tr(1, "a", 2)
	q.Enqueue(y)
	s := q.Evaluate(t0)
	if len(s) != 1 || s[0].Machine != "nuc" || !y.Reserving {
		t.Fatalf("%+v", s)
	}
	q.Refuse(y, Refusal{Reason: "sin núcleos libres en nuc", Until: t0.Add(2 * time.Second)}, t0)
	if s = q.Evaluate(t0); len(s) != 1 || s[0].Machine != "pc" {
		t.Errorf("%+v", s)
	}
}

// R-24: lo que se corta vuelve a la cola el primero y no va al mismo sitio.
func TestRequeue(t *testing.T) {
	p, _, _, _ := group(2, 2, 2)
	a := tr(1, "a", 2)
	va(t, p, a)
	va(t, p, tr(2, "b", 2))
	va(t, p, tr(3, "c", 2))
	d := tr(4, "d", 1)
	va(t, p, d)
	a.Avoid = map[string]string{"nuc": "se cortó"}
	p.Requeue(a)
	p.Remove(Key{"", 2})
	if s := p.Evaluate(t0); len(s) != 2 || s[0] != a || a.Machine != "pc" || d.Machine != "nuc" {
		t.Errorf("%v a=%s d=%s", ids(s), a.Machine, d.Machine)
	}
}

// CA-40: si todos están marcados se prueba en el primero, y si allí vuelve a faltar algo
// se acaba; y CA-27: comprobar aquí lo que aquí no se puede, tampoco.
func TestNoOtherLeft(t *testing.T) {
	p, n, c, m := group(4, 4, 4)
	c.Marks = []Mark{{Project: "a", Reason: "falla la instalación"}}
	a := tr(1, "a", 1)
	a.Tools = []string{"flutter"}
	if q := va(t, p, a); q != "pc" {
		t.Fatal(q)
	}
	a.Avoid, a.WasMissing = map[string]string{"pc": "falta algo"}, true
	p.Requeue(a)
	if s := p.Evaluate(t0); len(s) != 1 || s[0].End != NoOther {
		t.Errorf("%+v", s)
	}
	// Falta algo en uno sin marcar y el otro está marcado: no se va a él. Aquí sí, si se puede.
	n.Marks, c.Marks = nil, []Mark{{Project: "b"}}
	m.Marks = []Mark{{Project: "b"}}
	b := tr(2, "b", 1)
	if q := va(t, p, b); q != "nuc" {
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
	if q := va(t, p, x); q != NoOther {
		t.Error(q)
	}
	y := tr(4, "d", 1)
	y.Recheck, m.SwitchedOff = true, true // con «Usar» apagado se comprueba igual, y se avisa
	if q := va(t, p, y); q != "mac" || y.Notice == "" || y.Last {
		t.Errorf("%s %q %v", q, y.Notice, y.Last)
	}
	m.SwitchedOff = false // con la CPU ocupada, también: con un núcleo, si no hay nada más en marcha
	p.Remove(y.key())
	p.MeasureCPU(m, 100)
	z := tr(5, "e", 4)
	z.Recheck = true
	if q := va(t, p, z); q != "mac" || !m.HeldBack || z.Granted != 1 {
		t.Errorf("con la CPU ocupada: %q, frenada %v, %d núcleos", q, m.HeldBack, z.Granted)
	}
}

// Con cualquier secuencia: nunca se pasa del presupuesto, nunca hay dos
// trabajos del mismo proyecto en un equipo y todo termina ejecutándose.
func TestInvariants(t *testing.T) {
	for seed := range 200 {
		r := rand.New(rand.NewSource(int64(seed)))
		p, a, b, c := group(1+r.Intn(8), 1+r.Intn(8), 1+r.Intn(8))
		ms := []*Machine{a, b, c}
		p.ToFreest = r.Intn(2) == 0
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
				p.Enqueue(tr(id, string(rune('a'+r.Intn(5))), 1+r.Intn(8)))
				for _, m := range ms {
					p.MeasureCPU(m, r.Float64()*100)
				}
			}
			now = now.Add(time.Second)
			if id <= 60 {
				arrived[id] = now
			}
			for _, s := range p.Evaluate(now) {
				switch {
				case s.Reserving && r.Intn(3) == 0:
					p.Refuse(s, Refusal{Reason: "no", Until: now.Add(2 * time.Second)}, now)
				case s.Reserving:
					p.Confirm(s, s.Granted, nil, now)
				}
				if e, c := total(s.Waited), total(s.WithRoom); s.Machine != "" && e != now.Sub(arrived[s.ID]) || c > e { // 0005, R-4
					t.Fatalf("semilla %d: #%d waited %s but the causes are %+v", seed, s.ID, now.Sub(arrived[s.ID]), s.Waited)
				}
			}
			for _, m := range ms {
				repos := map[string]bool{}
				for _, x := range m.jobs {
					if repos[x.Project] || x.Granted < 1 || x.Granted > x.Requested || x.Machine != m.Key {
						t.Fatalf("semilla %d: %+v", seed, x)
					}
					repos[x.Project] = true
				}
				if m.InUse() > m.Budget {
					t.Fatalf("semilla %d: %d núcleos de %d", seed, m.InUse(), m.Budget)
				}
				for k := range m.jobs {
					if r.Intn(2) == 0 {
						p.Remove(k)
						done++
					}
				}
			}
			if id > 5000 {
				t.Fatalf("semilla %d: la cola se quedó parada", seed)
			}
		}
		if done != 60 {
			t.Fatalf("semilla %d: %d trabajos", seed, done)
		}
	}
}

// Quien lanza sabe por qué no fue al primero de su orden.
func TestWhyNotTheFirst(t *testing.T) {
	for what, c := range map[string]struct {
		add    func(p *Plan, n *Machine, x *Job)
		before string
	}{
		"va al primero": {func(*Plan, *Machine, *Job) {}, ""},
		"sin conexión":  {func(_ *Plan, n *Machine, _ *Job) { n.NotTaking = "sin conexión" }, "nuc: sin conexión"},
		"apagado":       {func(_ *Plan, n *Machine, _ *Job) { n.SwitchedOff = true }, "nuc: no recibe trabajos"},
		"herramienta": {func(_ *Plan, n *Machine, x *Job) {
			x.Tools, n.Capabilities = []string{"uv"}, map[string]string{"node": ""}
		}, "nuc: no tiene uv"},
		"marcado": {func(_ *Plan, n *Machine, x *Job) {
			n.Marks = []Mark{{Project: x.Project, Reason: "allí falla 1 test y aquí pasa"}}
		}, "nuc: allí falla 1 test y aquí pasa"},
		"no cabe entero": {func(_ *Plan, _ *Machine, x *Job) { x.Requested = 4 }, "nuc no tenía sitio para todos los núcleos"},
	} {
		p, n, pc, m := group(3, 4, 4)
		pc.Capabilities = map[string]string{"uv": "", "node": ""}
		m.Capabilities = pc.Capabilities
		x := tr(1, "a", 1)
		c.add(p, n, x)
		if va(t, p, x); x.Before != c.before {
			t.Errorf("%s: %q y no %q", what, x.Before, c.before)
		}
	}
}

// R-7 y R-20: las marcas son para mandar trabajo a otro equipo. En el que lo lanza vale lo
// que salga, y si solo queda él, corre en él.
func TestOwnMark(t *testing.T) {
	p, n, c, m := group(8, 8, 8)
	for _, x := range []*Machine{n, c, m} {
		x.Marks = []Mark{{Project: "a", Runner: "vitest", Reason: "falla"}}
	}
	if x := tr(1, "a", 2); va(t, p, x) != "mac" || !strings.Contains(x.Before, "falla") {
		t.Errorf("%s: %s", x.Machine, x.Before)
	}
}

// R-7: un programa que aquí falta y nadie anuncia puede estar en otro.
func TestProgramMissingHere(t *testing.T) {
	p, n, c, _ := group(8, 8, 8)
	x := tr(1, "a", 2)
	x.NotHere = "cargo-nextest"
	if va(t, p, x) != "nuc" {
		t.Errorf("%s: %s", x.Machine, x.Reason)
	}
	p.Remove(Key{ID: 1})
	n.NotTaking, c.SwitchedOff = "sin conexión", true
	y := tr(2, "a", 2) // nadie que probar: falla aquí y ahora, como sin trun
	y.NotHere = "pyetst"
	if va(t, p, y) != "mac" || !strings.Contains(y.Assigned, "aquí falta pyetst") {
		t.Errorf("%s: %s", y.Machine, y.Assigned)
	}
	z := tr(3, "b", 2) // ya se probó en otro
	z.NotHere, z.Avoid = "pyetst", map[string]string{"nuc": "no tiene pyetst"}
	if va(t, p, z) != NoOther {
		t.Errorf("%s: %s", z.Machine, z.Reason)
	}
	p.Remove(Key{ID: 2})
	k := tr(4, "c", 2)
	k.NotHere, k.Recheck = "pytest", true
	if va(t, p, k) != NoOther || k.Reason != "aquí falta pytest" {
		t.Errorf("aquí no se puede comprobar: %s, %s", k.End, k.Reason)
	}
}

// R-7: con --max-wait, el máximo es el suyo.
func TestOwnLimit(t *testing.T) {
	for _, own := range []bool{false, true} {
		p, n, c, _ := group(8, 8, 8)
		n.NotTaking, c.NotTaking = "sin conexión", "sin conexión"
		x := tr(1, "a", 2)
		x.Requires, x.OwnWait = []string{"linux"}, own
		if va(t, p, x) != "espera" {
			t.Fatal(x.End)
		}
		p.Evaluate(t0.Add(11 * time.Minute))
		if (x.End == "") != own {
			t.Errorf("suyo %v: %q", own, x.End)
		}
	}
}

// R-5 y R-8: lo que no puede salir corre aquí aunque «Usar» esté apagado, y se dice.
func TestCannotLeave(t *testing.T) {
	p, _, _, m := group(8, 8, 8)
	m.SwitchedOff = true
	x := tr(1, "a", 2)
	x.Here = "reescribe ficheros del proyecto (-u)"
	if va(t, p, x) != "mac" || !strings.Contains(x.Notice, "no puede salir de él: reescribe") {
		t.Errorf("%s: %q", x.Machine, x.Notice)
	}
	y := tr(2, "b", 2)
	y.Here = ByOrder
	if va(t, p, y) != "mac" || y.Notice != "" {
		t.Errorf("con --local no hace falta decirlo: %q", y.Notice)
	}
	z := tr(3, "c", 2)
	z.Here, z.Requires = "recibe datos", []string{"linux"}
	if va(t, p, z) != NoCapable || !strings.Contains(z.Reason, "aquí falta linux y no puede salir: recibe datos") {
		t.Errorf("%s: %s", z.End, z.Reason)
	}
}

// R-22: si falló la copia, el motivo es ese y no el sitio.
func TestWhyAvoided(t *testing.T) {
	p, _, _, _ := group(8, 8, 8)
	x := tr(1, "a", 2)
	x.Avoid = map[string]string{"nuc": "falló la copia"}
	if va(t, p, x) != "pc" || x.Before != "nuc: falló la copia" {
		t.Errorf("%s: %q", x.Machine, x.Before)
	}
}
