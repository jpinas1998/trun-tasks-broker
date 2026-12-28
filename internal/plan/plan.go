// Package plan decide qué trabajo arranca, en qué equipo y con cuántos núcleos
// (SPEC 3.3 y 4.2; docs/specs/0003). No tiene E/S ni reloj propio: es todo comprobable.
package plan

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Clave de un trabajo entre equipos: el que lo lanzó («» = este) y su número allí.
type Key struct {
	Origin string
	ID     int
}

type Job struct {
	ID        int
	Origin    string // equipo que lo lanzó; vacío = este
	Project   string // identidad del proyecto, igual en todos los equipos (R-28)
	Folder    string // carpeta concreta de un equipo concreto: su copia no se comparte (R-12)
	Mode      string // "repo" o "worktree"
	Max       int    // a la vez por proyecto en un equipo
	Requested int
	Runner    string
	QueuedAt  time.Time

	Requires    []string          // lo que exige el proyecto o el sistema
	Tools       []string          // lo que usa el comando
	Host        string            // clave del equipo exigido
	Here        string            // por qué no puede salir de este equipo; vacío = puede
	LocalReason string            // with PorOrden, what --reason said
	NotHere     string            // el programa que aquí falta y que los demás no dicen si tienen
	OwnWait     bool              // quien lo lanza ya cuenta lo que espera (R-7)
	Recheck     bool              // se repite aquí para saber qué resultado vale (R-20)
	WasMissing  bool              // ya faltó algo en otro equipo: no se prueba en los marcados (R-7)
	Forbid      bool              // nunca donde se lanza
	Short       bool              // suele durar poco: se queda si hay sitio (R-4)
	Fingerprint string            // del comando
	Lock, Toml  string            // huellas del lockfile y de .trun.toml, para las marcas
	Avoid       map[string]string // equipos en los que ya no se intenta, y por qué

	Reason    string // por qué sigue en cola
	Granted   int
	Machine   string // clave del equipo elegido
	Assigned  string // por qué se eligió
	Notice    string // lo que hay que decir a la persona aunque corra
	Last      bool   // corre aquí porque ningún otro pudo (R-26)
	Before    string // por qué no fue al primero del orden
	Reserving bool   // se le ha pedido sitio a otro equipo y no ha contestado
	End       string // código con el que termina sin haber corrido (SPEC 7.5)

	Cause      Wait      // why it waits right now, without the time (0005, R-4)
	Waited     []Wait    // how long it has waited so far, over all its rounds
	WithRoom   []Wait    // the part of it when some machine had room, by reason (0005, R-5)
	roomReason string    // the current reason
	since      time.Time // tallied up to here; zero when it is not in the queue
	askedAt    time.Time // when another machine was asked for room

	noMachineSince time.Time
	refusals       map[string]refusal
	waitsFor       map[string]bool // equipos cuyo sitio está esperando
}

// PorOrden es el motivo de Aqui cuando lo pide la persona.
const ByOrder = "así lo pide --local o --host"

type refusal struct {
	until  time.Time
	reason string
	cause  Wait
}

func (t *Job) key() Key { return Key{t.Origin, t.ID} }

// Marca dice que un equipo no sirve para un proyecto (R-20 y R-21).
type Mark struct {
	Project     string    `json:"proyecto"`
	Runner      string    `json:"runner,omitempty"` // vacío: para todo el proyecto
	Fingerprint string    `json:"huella,omitempty"` // del comando que la puso
	Only        bool      `json:"solo,omitempty"`   // vale solo para ese comando (RF-93)
	Reason      string    `json:"motivo"`
	Missing     string    `json:"falta,omitempty"` // la herramienta que no estaba
	Lock        string    `json:"lock,omitempty"`
	Toml        string    `json:"toml,omitempty"`
	Expires     time.Time `json:"caduca,omitzero"`
	When        time.Time `json:"cuando"`
}

// vale dice si la marca sigue valiendo para un trabajo.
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
	return m.Runner == "" || m.Toml == t.Toml // lo que falta no depende de .trun.toml
}

type Machine struct {
	Key          string
	Name         string
	Yo           bool
	Budget       int
	CPU          float64
	HeldBack     bool
	SwitchedOff  bool   // «Usar» apagado
	NotTaking    string // por qué no recibe trabajos: sin conexión, otra versión, poco disco
	Offline      bool
	Capabilities map[string]string // lo que tiene, con su versión si se sabe
	Marks        []Mark
	Guests       []*Job // lo que corre allí y no se lanzó desde aquí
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

// EnCurso son los trabajos que este equipo controla en esa máquina.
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

func (m *Machine) InUse() int {
	n := 0
	for _, t := range m.every() {
		n += t.Granted
	}
	return n
}

type Thresholds struct {
	High, Low float64
	Spacing   time.Duration
}

// Codigos con los que un trabajo termina sin haber corrido.
const (
	NoCapable  = "NO_CAPABLE_MACHINE"
	NoReply    = "PEER_UNREACHABLE"
	NoFallback = "FALLBACK_FORBIDDEN"
	NoOther    = "SIN_OTRO" // no queda dónde repetirlo: vale lo que ya hay
)

type Plan struct {
	U            Thresholds
	Waits        time.Duration // a los que pueden y no reciben (R-7)
	ToFreest     bool          // «Al más libre»; si no, en el orden de Maquinas
	Paused       bool
	Closed       bool // trund va a reiniciarse: no arranca nada nuevo
	StillMissing bool // trund acaba de arrancar y no ha vuelto todo lo que estaba en marcha (RF-99)
	Machines     []*Machine
	Queue        []*Job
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

func (p *Plan) yo() *Machine {
	for _, m := range p.Machines {
		if m.Yo {
			return m
		}
	}
	return nil
}

// MedirCPU aplica la histéresis (RF-15).
func (p *Plan) MeasureCPU(m *Machine, cpu float64) {
	m.CPU = cpu
	if cpu > p.U.High {
		m.HeldBack = true
	} else if cpu < p.U.Low {
		m.HeldBack = false
	}
}

// Encolar queues a job by arrival time: one that comes back after a restart gets its place
// back (0005, R-3).
func (p *Plan) Enqueue(t *Job) {
	i := len(p.Queue)
	for i > 0 && p.Queue[i-1].QueuedAt.After(t.QueuedAt) {
		i--
	}
	p.Queue = slices.Insert(p.Queue, i, t)
}

// Devolver pone otra vez a la cola, el primero, un trabajo que ya había salido: se cortó
// o hay que repetirlo.
func (p *Plan) Requeue(t *Job) {
	p.release(t.key())
	t.Reserving, t.Granted, t.Machine, t.noMachineSince, t.since = false, 0, "", time.Time{}, time.Time{}
	p.Queue = slices.Insert(p.Queue, 0, t)
}

func (p *Plan) release(c Key) {
	for _, m := range p.Machines {
		delete(m.jobs, c)
	}
}

// Adoptar vuelve a contar un trabajo que ya estaba en marcha cuando el daemon
// se reinició.
func (p *Plan) Adopt(t *Job, m *Machine) {
	t.Machine = m.Key
	m.jobs[t.key()] = t
}

// Quitar saca un trabajo de la cola o libera sus núcleos.
func (p *Plan) Remove(c Key) {
	p.Queue = slices.DeleteFunc(p.Queue, func(t *Job) bool { return t.key() == c })
	p.release(c)
}

// Subir pone un trabajo el primero de la cola (RF-22).
func (p *Plan) Bump(id int) bool {
	i := slices.IndexFunc(p.Queue, func(t *Job) bool { return t.ID == id })
	if i < 0 {
		return false
	}
	t := p.Queue[i]
	p.Queue = slices.Insert(slices.Delete(p.Queue, i, i+1), 0, t)
	return true
}

// Evaluar reparte todo lo que quepa ahora y anota el motivo de espera de los demás.
// Devuelve los que arrancan aquí, los que hay que pedir a otro equipo (Reservando) y
// los que ya no pueden correr (Fin).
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

// Probar dice qué pasaría ahora con un trabajo, sin encolarlo (RF-09).
func (p *Plan) Try(t *Job, now time.Time) (m *Machine, cores int, reason string) {
	if p.Paused {
		return nil, 0, "la cola está en pausa"
	}
	taken := map[string]*Job{}
	for _, c := range p.Queue {
		for k := range c.waitsFor {
			taken[k] = c
		}
	}
	d := p.decide(t, taken, now)
	if d.before != "" {
		d.reason += "; " + d.before
	}
	return d.m, d.n, d.reason
}

// Confirmar: the other machine gave room, after holding the request for the reasons it reports.
func (p *Plan) Confirm(t *Job, cores int, held []Wait, now time.Time) {
	t.answered(now, held)
	t.Reserving, t.Granted, t.Reason = false, cores, ""
	p.Queue = slices.DeleteFunc(p.Queue, func(o *Job) bool { return o == t })
}

// Refusal is the answer of a machine that gives no room.
type Refusal struct {
	Reason string
	Cause  Wait      // empty if it gives none or does not answer
	Held   []Wait    // why it took so long to answer
	Until  time.Time // it is not asked again before this
}

// Rechazar: the other machine said no.
func (p *Plan) Refuse(t *Job, no Refusal, now time.Time) {
	if t.answered(now, no.Held); no.Cause.Cause == "" {
		no.Cause = Wait{Cause: CauseReply}
	}
	if t.refusals == nil {
		t.refusals = map[string]refusal{}
	}
	t.refusals[t.Machine] = refusal{no.Until, no.Reason, no.Cause}
	p.release(t.key())
	t.Reserving, t.Granted, t.Machine = false, 0, ""
}

const justStarted = "trun acaba de arrancar y espera a lo que ya estaba en marcha"

func (p *Plan) next(now time.Time) *Job {
	if p.Paused || p.Closed || p.StillMissing {
		reason := "la cola está en pausa"
		if p.Closed {
			reason = "trun se está actualizando"
		} else if p.StillMissing {
			reason = justStarted
		}
		for _, t := range p.Queue {
			if !t.Reserving {
				t.Reason, t.Cause, t.roomReason = reason, Wait{Cause: CauseStopped}, ""
			}
		}
		return nil
	}
	taken := map[string]*Job{} // equipos a los que ya espera otro que va delante (RF-19)
	for i, t := range p.Queue {
		if t.Reserving {
			continue
		}
		d := p.decide(t, taken, now)
		t.Reason, t.Notice, t.Last, t.Before, t.waitsFor = d.reason, d.notice, d.last, d.before, nil
		switch {
		case d.end != "":
			t.End = d.end
			p.Queue = slices.Delete(p.Queue, i, i+1)
			return t
		case d.m != nil:
			t.Machine, t.Granted, t.Assigned, t.Reason = d.m.Key, d.n, d.reason, ""
			d.m.jobs[t.key()] = t
			if d.m.Yo {
				p.Queue = slices.Delete(p.Queue, i, i+1)
				d.m.lastAt = now
			} else {
				t.Reserving, t.Reason = true, "pide sitio a "+d.m.Name
				t.Cause, t.roomReason, t.askedAt = Wait{Cause: CauseReply}, "", now
			}
			return t
		}
		t.Cause = d.cause
		t.roomReason = p.wasted(t, taken, now)
		t.waitsFor = map[string]bool{}
		for _, m := range d.waits {
			t.waitsFor[m.Key] = true
			if taken[m.Key] == nil {
				taken[m.Key] = t
			}
		}
	}
	return nil
}

type decision struct {
	m      *Machine
	n      int
	reason string
	cause  Wait // from the first machine of the list that takes jobs and can run this one
	notice string
	last   bool
	before string
	end    string
	waits  []*Machine
}

func (d *decision) setCause(c Wait) {
	if d.cause.Cause == "" {
		d.cause = c
	}
}

// Cumple compara lo que se exige («docker», «python>=3.12») con lo que hay. Una versión
// que no se conoce no descarta a nadie.
func Meets(caps map[string]string, needs string) bool {
	i := strings.IndexAny(needs, "<>=!~ ")
	if i < 0 {
		_, ok := caps[needs]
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

// Falta dice qué le falta a un equipo para un trabajo; vacío si nada.
func (t *Job) Missing(m *Machine) string {
	if f := cmp.Or(lacks(m, t.Requires), lacks(m, t.Tools)); f != "" || !m.Yo {
		return f
	}
	return t.NotHere
}

// marca busca por qué un equipo no sirve. Donde se lanza no cuenta: lo que falle allí es
// el resultado.
func (t *Job) mark(m *Machine, now time.Time) *Mark {
	if m.Yo {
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

// candidatas son los equipos que pueden hacer el trabajo, reciban ahora o no (R-3, R-7).
func (p *Plan) candidates(t *Job, now time.Time) (ms []*Machine, reason, end string) {
	yo := p.yo()
	switch {
	case t.Recheck:
		if f := t.Missing(yo); f != "" {
			return nil, "aquí falta " + f, NoOther
		}
		return []*Machine{yo}, "se comprueba donde se lanzó", ""
	case t.Host != "":
		ms = filter(p.Machines, func(m *Machine) bool { return m.Key == t.Host && t.Avoid[m.Key] == "" })
	case t.Here != "":
		ms, reason = []*Machine{yo}, t.Here
	default:
		ms = filter(p.Machines, func(m *Machine) bool { return !(t.Forbid && m.Yo) && t.Avoid[m.Key] == "" })
	}
	all := ms
	if len(all) == 0 && len(t.Avoid) > 0 {
		return nil, "no queda otro equipo", NoOther
	}
	switch {
	case len(all) == 0 && t.Host != "":
		return nil, "ese equipo ya no está vinculado", NoCapable
	case len(all) == 0:
		return nil, "no hay otro equipo y este trabajo no puede correr donde se lanza", NoFallback
	}
	ms = filter(all, func(m *Machine) bool { return lacks(m, t.Requires) == "" })
	if len(ms) == 0 {
		missing := ""
		for _, m := range all {
			missing = lacks(m, t.Requires)
		}
		if t.Here != "" && t.Here != ByOrder {
			return nil, "aquí falta " + missing + " y no puede salir: " + t.Here, NoCapable
		}
		return nil, "ningún equipo tiene " + missing, NoCapable
	}
	if t.Host != "" || t.Here != "" {
		return ms, reason, ""
	}
	con := filter(ms, func(m *Machine) bool { return lacks(m, t.Tools) == "" })
	if len(con) == 0 && len(t.Avoid) > 0 {
		return nil, "ningún otro equipo tiene " + lacks(ms[0], t.Tools), NoOther
	}
	if len(con) == 0 {
		missing := lacks(ms[0], t.Tools)
		if t.Forbid {
			return nil, "ningún equipo tiene " + missing, NoCapable
		}
		return []*Machine{yo}, "ningún equipo tiene " + missing, "" // falla como fallaría sin trun
	}
	if t.NotHere != "" && !t.Forbid {
		others := filter(con, func(m *Machine) bool { return !m.Yo && m.NotTaking == "" && !m.SwitchedOff })
		switch {
		case len(others) > 0:
			con = others
		case len(t.Avoid) > 0:
			return nil, "aquí tampoco está " + t.NotHere, NoOther
		default:
			return []*Machine{yo}, "aquí falta " + t.NotHere, ""
		}
	}
	if free := filter(con, func(m *Machine) bool { return t.mark(m, now) == nil }); len(free) > 0 {
		return free, "", ""
	}
	if t.WasMissing {
		return nil, "los demás equipos ya no podían con esto", NoOther
	}
	return con[:1], "", "" // todos marcados: al primero, y vale lo que diga
}

func (p *Plan) decide(t *Job, taken map[string]*Job, now time.Time) decision {
	ms, reason, end := p.candidates(t, now)
	if end != "" {
		return decision{reason: reason, end: end}
	}
	forced := t.Host != "" || t.Here != "" || t.Recheck
	takers := filter(ms, func(m *Machine) bool { return m.NotTaking == "" && (!m.SwitchedOff || forced) })
	d := decision{}
	if len(takers) == 0 {
		i := slices.IndexFunc(ms, func(m *Machine) bool { return m.Yo })
		if i < 0 {
			return p.await(t, ms, now)
		}
		// Nadie más puede: aquí, aunque «Usar» esté apagado. trun no impide trabajar (R-5).
		takers = ms[i : i+1]
	}
	t.noMachineSince = time.Time{}
	onlyMe := len(takers) == 1 && takers[0].Yo
	if onlyMe && takers[0].SwitchedOff {
		switch t.Here {
		case "":
			d.notice = "este equipo no recibe trabajos, pero ningún otro puede con este"
		case ByOrder:
		default:
			d.notice = "este equipo no recibe trabajos, pero este no puede salir de él: " + t.Here
		}
	}

	type option struct {
		m    *Machine
		free int
		only bool // la CPU está ocupada por otros, pero trun no tiene nada: entra uno
	}
	var ops []option
	for _, m := range takers {
		if r, ok := t.refusals[m.Key]; ok && now.Before(r.until) {
			d.reason = r.reason
			d.setCause(r.cause)
			d.waits = append(d.waits, m)
			continue
		}
		h := p.roomFor(m, t)
		if h.why != "" {
			if d.reason == "" || len(d.waits) == 0 {
				d.reason = h.why
			}
			if d.setCause(h.cause); !h.own {
				d.waits = append(d.waits, m)
			}
			continue
		}
		if o := taken[m.Key]; o != nil {
			d.reason = fmt.Sprintf("espera detrás de #%d", o.ID)
			if d.waits = append(d.waits, m); o.Cause.Cause.inherited() {
				d.setCause(o.Cause)
			} else {
				d.setCause(waitFor(CauseTurn, o))
			}
			continue
		}
		ops = append(ops, option{m, h.free, h.alone})
	}
	if len(ops) == 0 {
		if reason != "" && d.reason == "" {
			d.reason = reason
		}
		return d
	}
	e, stays, why := ops[0], false, ""
	switch {
	case t.Short && slices.ContainsFunc(ops, func(o option) bool { return o.m.Yo }):
		e = ops[slices.IndexFunc(ops, func(o option) bool { return o.m.Yo })]
		stays, why = true, "suele durar poco y aquí hay sitio"
	case p.ToFreest:
		for _, o := range ops[1:] {
			if !o.only && (e.only || o.free > e.free) {
				e = o
			}
		}
		why = "el más libre"
	default: // el primero que puede dárselo todo; si no, el primero con algo (R-2)
		con := slices.IndexFunc(ops, func(o option) bool { return !o.only })
		every := slices.IndexFunc(ops, func(o option) bool { return !o.only && o.free >= t.Requested })
		if why = "el primero de tu lista con sitio"; every > con {
			why = "el primero de tu lista con todos los núcleos que pide"
		}
		if i := max(con, every); i >= 0 {
			e = ops[i]
		}
	}
	if e.m.Yo && now.Sub(e.m.lastAt) < p.U.Spacing {
		return decision{reason: "separación entre admisiones", cause: Wait{Cause: CausePause}, waits: []*Machine{e.m}} // se le espera
	}
	d.m, d.n, d.waits = e.m, min(t.Requested, e.free), nil
	d.reason = fmt.Sprintf("%d de %d núcleos libres, CPU al %.0f %%", e.free, e.m.Budget, e.m.CPU)
	if len(p.Machines) > 1 {
		d.reason = why + ": " + d.reason
	}
	if e.only {
		d.reason = fmt.Sprintf("CPU al %.0f %% sin trabajos de trun: se admite uno con 1 núcleo", e.m.CPU)
	}
	if reason != "" {
		d.reason = reason
	}
	if !forced && !stays {
		d.before = p.skipped(t, e.m, onlyMe, taken, now)
		d.last = onlyMe && d.before != ""
	}
	return d
}

// saltado dice por qué no va al primero del orden, con su nombre: sin eso, quien lo lanza
// no entiende que acabe en otro. Al más libre, solo si no podía ninguno más.
func (p *Plan) skipped(t *Job, chosen *Machine, nobodyElse bool, taken map[string]*Job, now time.Time) string {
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
		if so, ok := map[string]string{"macos": "macOS", "linux": "Linux", "windows": "Windows"}[why]; ok {
			why = "no usa " + so
		} else if why != "" && why == t.Missing(m) && why != m.NotTaking {
			why = "no tiene " + why
		}
		if why == "" && m.SwitchedOff {
			why = "no recibe trabajos"
		}
		if k := t.mark(m, now); why == "" && k != nil {
			why = k.Reason
		}
		if why != "" {
			return m.Name + ": " + why
		}
		if r, ok := t.refusals[m.Key]; ok && now.Before(r.until) {
			return r.reason
		}
		if h := p.roomFor(m, t); h.why != "" {
			return h.why
		}
		if o := taken[m.Key]; o != nil {
			return fmt.Sprintf("%s: lo espera antes #%d", m.Name, o.ID)
		}
		return m.Name + " no tenía sitio para todos los núcleos"
	}
	return ""
}

// room is the free cores a machine has for a job, or why it has none.
type room struct {
	free  int
	alone bool // others keep the CPU busy but trun runs nothing: one gets in
	why   string
	cause Wait
	own   bool // the obstacle is only this job's and others may overtake it
}

func (p *Plan) roomFor(m *Machine, t *Job) room {
	if o := occupies(m, t); o != nil {
		c, what := occupiedCause(t, o), "del mismo proyecto"
		if c == CauseFolder {
			what = "de la misma carpeta"
		}
		return room{why: fmt.Sprintf("otro trabajo %s en %s%s", what, m.Name, number(o)), cause: waitFor(c, o), own: true}
	}
	used, present := m.InUse(), len(m.every()) > 0
	switch {
	case m.HeldBack && present:
		return room{why: fmt.Sprintf("CPU frenada en %s (%.0f %%)", m.Name, m.CPU), cause: Wait{Cause: CauseCPU}}
	case m.HeldBack:
		return room{free: 1, alone: true} // RF-17
	case m.Budget-used < 1:
		return room{why: fmt.Sprintf("sin núcleos libres en %s (%d de %d en uso)", m.Name, used, m.Budget), cause: waitFor(CauseCores, m.busiest())}
	}
	return room{free: m.Budget - used}
}

func occupiedCause(t, o *Job) Cause {
	if t.Mode == "worktree" || o.Folder == t.Folder && o.Project != t.Project {
		return CauseFolder
	}
	return CauseResource
}

func number(t *Job) string {
	if t.Origin == "" {
		return fmt.Sprintf(" (#%d)", t.ID)
	}
	return ""
}

// esperar cuenta el tiempo de R-7: los que pueden no reciben trabajos ahora.
func (p *Plan) await(t *Job, ms []*Machine, now time.Time) decision {
	if t.noMachineSince.IsZero() {
		t.noMachineSince = now
	}
	var ns []string
	for _, m := range ms {
		why := m.NotTaking
		if why == "" {
			why = "«Usar» está apagado"
		}
		ns = append(ns, fmt.Sprintf("%s (%s)", m.Name, why))
	}
	d := decision{reason: "espera a " + strings.Join(ns, " o a "), cause: Wait{Cause: CauseMachine}}
	if p.Waits > 0 && !t.OwnWait && now.Sub(t.noMachineSince) >= p.Waits {
		d.end = NoReply
		if t.Forbid && t.Host == "" {
			d.end = NoFallback
		}
	}
	return d
}

func occupies(m *Machine, t *Job) *Job {
	var first *Job
	n := 0
	for _, o := range m.every() {
		sameOne := o.Folder == t.Folder
		if sameOne && !(m.Yo && t.Origin == "") {
			return o // allí las dos usarían la misma copia
		}
		if o.Project != t.Project || t.Mode == "worktree" && !sameOne {
			continue
		}
		n++
		if first == nil {
			first = o
		}
	}
	if n >= max(1, t.Max) {
		return first
	}
	return nil
}

// Grant is what this machine answers to another one that asks for room (R-6).
type Grant struct {
	Cores  int
	Reason string
	Cause  Wait
	Retry  bool // only the pause between two jobs is missing
}

// Ceder decides whether this machine makes room for a job from another one.
func (p *Plan) Cede(t *Job, now time.Time) Grant {
	yo := p.yo()
	switch {
	case p.Closed:
		return Grant{Reason: "se está actualizando", Cause: Wait{Cause: CauseStopped}}
	case p.Paused:
		return Grant{Reason: "la cola está en pausa", Cause: Wait{Cause: CauseStopped}}
	case p.StillMissing:
		return Grant{Reason: justStarted, Cause: Wait{Cause: CauseStopped}, Retry: true}
	case yo.NotTaking != "":
		return Grant{Reason: yo.NotTaking, Cause: Wait{Cause: CauseMachine}}
	case yo.SwitchedOff && t.Host == "":
		return Grant{Reason: "«Usar» está apagado", Cause: Wait{Cause: CauseMachine}}
	}
	for _, o := range p.Queue {
		if o.waitsFor[yo.Key] {
			return Grant{Reason: "tiene trabajos suyos esperando", Cause: waitFor(CauseTurn, o)}
		}
	}
	h := p.roomFor(yo, t)
	if h.why != "" {
		return Grant{Reason: h.why, Cause: h.cause}
	}
	if now.Sub(yo.lastAt) < p.U.Spacing {
		return Grant{Reason: "separación entre admisiones", Cause: Wait{Cause: CausePause}, Retry: true}
	}
	t.Granted, t.Machine = min(t.Requested, h.free), yo.Key
	yo.jobs[t.key()], yo.lastAt = t, now
	return Grant{Cores: t.Granted}
}
