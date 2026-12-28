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
type Clave struct {
	Origen string
	ID     int
}

type Trabajo struct {
	ID       int
	Origen   string // equipo que lo lanzó; vacío = este
	Proyecto string // identidad del proyecto, igual en todos los equipos (R-28)
	Carpeta  string // carpeta concreta de un equipo concreto: su copia no se comparte (R-12)
	Modo     string // "repo" o "worktree"
	Max      int    // a la vez por proyecto en un equipo
	Pedidos  int
	Runner   string
	Encolado time.Time

	Requiere     []string          // lo que exige el proyecto o el sistema
	Herramientas []string          // lo que usa el comando
	Host         string            // clave del equipo exigido
	Aqui         string            // por qué no puede salir de este equipo; vacío = puede
	LocalReason  string            // with PorOrden, what --reason said
	SinAqui      string            // el programa que aquí falta y que los demás no dicen si tienen
	SuEspera     bool              // quien lo lanza ya cuenta lo que espera (R-7)
	Comprueba    bool              // se repite aquí para saber qué resultado vale (R-20)
	Falto        bool              // ya faltó algo en otro equipo: no se prueba en los marcados (R-7)
	Prohibir     bool              // nunca donde se lanza
	Corto        bool              // suele durar poco: se queda si hay sitio (R-4)
	Huella       string            // del comando
	Lock, Toml   string            // huellas del lockfile y de .trun.toml, para las marcas
	Evita        map[string]string // equipos en los que ya no se intenta, y por qué

	Motivo     string // por qué sigue en cola
	Concedidos int
	Maquina    string // clave del equipo elegido
	Asignado   string // por qué se eligió
	Aviso      string // lo que hay que decir a la persona aunque corra
	Ultimo     bool   // corre aquí porque ningún otro pudo (R-26)
	Antes      string // por qué no fue al primero del orden
	Reservando bool   // se le ha pedido sitio a otro equipo y no ha contestado
	Fin        string // código con el que termina sin haber corrido (SPEC 7.5)

	Cause      Wait      // why it waits right now, without the time (0005, R-4)
	Waited     []Wait    // how long it has waited so far, over all its rounds
	WithRoom   []Wait    // the part of it when some machine had room, by reason (0005, R-5)
	roomReason string    // the current reason
	since      time.Time // tallied up to here; zero when it is not in the queue
	askedAt    time.Time // when another machine was asked for room

	sinEquipo time.Time
	rechazos  map[string]rechazo
	esperaA   map[string]bool // equipos cuyo sitio está esperando
}

// PorOrden es el motivo de Aqui cuando lo pide la persona.
const PorOrden = "así lo pide --local o --host"

type rechazo struct {
	hasta  time.Time
	motivo string
	cause  Wait
}

func (t *Trabajo) clave() Clave { return Clave{t.Origen, t.ID} }

// Marca dice que un equipo no sirve para un proyecto (R-20 y R-21).
type Marca struct {
	Proyecto string    `json:"proyecto"`
	Runner   string    `json:"runner,omitempty"` // vacío: para todo el proyecto
	Huella   string    `json:"huella,omitempty"` // del comando que la puso
	Solo     bool      `json:"solo,omitempty"`   // vale solo para ese comando (RF-93)
	Motivo   string    `json:"motivo"`
	Falta    string    `json:"falta,omitempty"` // la herramienta que no estaba
	Lock     string    `json:"lock,omitempty"`
	Toml     string    `json:"toml,omitempty"`
	Caduca   time.Time `json:"caduca,omitzero"`
	Cuando   time.Time `json:"cuando"`
}

// vale dice si la marca sigue valiendo para un trabajo.
func (m Marca) vale(t *Trabajo, caps map[string]string, ahora time.Time) bool {
	switch {
	case m.Proyecto != t.Proyecto, m.Runner != "" && m.Runner != t.Runner, m.Solo && m.Huella != t.Huella:
		return false
	case !m.Caduca.IsZero() && ahora.After(m.Caduca):
		return false
	case m.Lock != t.Lock:
		return false
	case m.Falta != "":
		return !Cumple(caps, m.Falta)
	}
	return m.Runner == "" || m.Toml == t.Toml // lo que falta no depende de .trun.toml
}

type Maquina struct {
	Clave       string
	Nombre      string
	Yo          bool
	Presupuesto int
	CPU         float64
	Frenada     bool
	SinUsar     bool   // «Usar» apagado
	NoRecibe    string // por qué no recibe trabajos: sin conexión, otra versión, poco disco
	Offline     bool
	Capacidades map[string]string // lo que tiene, con su versión si se sabe
	Marcas      []Marca
	Ajenos      []*Trabajo // lo que corre allí y no se lanzó desde aquí
	ultima      time.Time
	trabajos    map[Clave]*Trabajo
}

func (m *Maquina) todos() []*Trabajo {
	ts := slices.Clone(m.Ajenos)
	for _, t := range m.trabajos {
		ts = append(ts, t)
	}
	slices.SortFunc(ts, func(a, b *Trabajo) int {
		return cmp.Or(strings.Compare(a.Origen, b.Origen), a.ID-b.ID)
	})
	return ts
}

// EnCurso son los trabajos que este equipo controla en esa máquina.
func (m *Maquina) EnCurso() []*Trabajo {
	ts := make([]*Trabajo, 0, len(m.trabajos))
	for _, t := range m.trabajos {
		ts = append(ts, t)
	}
	slices.SortFunc(ts, func(a, b *Trabajo) int {
		return cmp.Or(strings.Compare(a.Origen, b.Origen), a.ID-b.ID)
	})
	return ts
}

func (m *Maquina) EnUso() int {
	n := 0
	for _, t := range m.todos() {
		n += t.Concedidos
	}
	return n
}

type Umbrales struct {
	Alto, Bajo float64
	Separacion time.Duration
}

// Codigos con los que un trabajo termina sin haber corrido.
const (
	SinCapacidad = "NO_CAPABLE_MACHINE"
	SinRespuesta = "PEER_UNREACHABLE"
	SinVuelta    = "FALLBACK_FORBIDDEN"
	SinOtro      = "SIN_OTRO" // no queda dónde repetirlo: vale lo que ya hay
)

type Plan struct {
	U        Umbrales
	Espera   time.Duration // a los que pueden y no reciben (R-7)
	AlLibre  bool          // «Al más libre»; si no, en el orden de Maquinas
	Pausada  bool
	Cerrado  bool // trund va a reiniciarse: no arranca nada nuevo
	Faltan   bool // trund acaba de arrancar y no ha vuelto todo lo que estaba en marcha (RF-99)
	Maquinas []*Maquina
	Cola     []*Trabajo
}

func (p *Plan) Anadir(m *Maquina) {
	m.trabajos = map[Clave]*Trabajo{}
	p.Maquinas = append(p.Maquinas, m)
}

func (p *Plan) Maquina(clave string) *Maquina {
	for _, m := range p.Maquinas {
		if m.Clave == clave {
			return m
		}
	}
	return nil
}

func (p *Plan) yo() *Maquina {
	for _, m := range p.Maquinas {
		if m.Yo {
			return m
		}
	}
	return nil
}

// MedirCPU aplica la histéresis (RF-15).
func (p *Plan) MedirCPU(m *Maquina, cpu float64) {
	m.CPU = cpu
	if cpu > p.U.Alto {
		m.Frenada = true
	} else if cpu < p.U.Bajo {
		m.Frenada = false
	}
}

// Encolar queues a job by arrival time: one that comes back after a restart gets its place
// back (0005, R-3).
func (p *Plan) Encolar(t *Trabajo) {
	i := len(p.Cola)
	for i > 0 && p.Cola[i-1].Encolado.After(t.Encolado) {
		i--
	}
	p.Cola = slices.Insert(p.Cola, i, t)
}

// Devolver pone otra vez a la cola, el primero, un trabajo que ya había salido: se cortó
// o hay que repetirlo.
func (p *Plan) Devolver(t *Trabajo) {
	p.soltar(t.clave())
	t.Reservando, t.Concedidos, t.Maquina, t.sinEquipo, t.since = false, 0, "", time.Time{}, time.Time{}
	p.Cola = slices.Insert(p.Cola, 0, t)
}

func (p *Plan) soltar(c Clave) {
	for _, m := range p.Maquinas {
		delete(m.trabajos, c)
	}
}

// Adoptar vuelve a contar un trabajo que ya estaba en marcha cuando el daemon
// se reinició.
func (p *Plan) Adoptar(t *Trabajo, m *Maquina) {
	t.Maquina = m.Clave
	m.trabajos[t.clave()] = t
}

// Quitar saca un trabajo de la cola o libera sus núcleos.
func (p *Plan) Quitar(c Clave) {
	p.Cola = slices.DeleteFunc(p.Cola, func(t *Trabajo) bool { return t.clave() == c })
	p.soltar(c)
}

// Subir pone un trabajo el primero de la cola (RF-22).
func (p *Plan) Subir(id int) bool {
	i := slices.IndexFunc(p.Cola, func(t *Trabajo) bool { return t.ID == id })
	if i < 0 {
		return false
	}
	t := p.Cola[i]
	p.Cola = slices.Insert(slices.Delete(p.Cola, i, i+1), 0, t)
	return true
}

// Evaluar reparte todo lo que quepa ahora y anota el motivo de espera de los demás.
// Devuelve los que arrancan aquí, los que hay que pedir a otro equipo (Reservando) y
// los que ya no pueden correr (Fin).
func (p *Plan) Evaluar(ahora time.Time) []*Trabajo {
	var salen []*Trabajo
	for _, t := range p.Cola {
		t.tally(ahora)
	}
	for {
		t := p.siguiente(ahora)
		if t == nil {
			return salen
		}
		salen = append(salen, t)
	}
}

// Probar dice qué pasaría ahora con un trabajo, sin encolarlo (RF-09).
func (p *Plan) Probar(t *Trabajo, ahora time.Time) (m *Maquina, nucleos int, motivo string) {
	if p.Pausada {
		return nil, 0, "la cola está en pausa"
	}
	tomadas := map[string]*Trabajo{}
	for _, c := range p.Cola {
		for k := range c.esperaA {
			tomadas[k] = c
		}
	}
	d := p.decidir(t, tomadas, ahora)
	if d.antes != "" {
		d.motivo += "; " + d.antes
	}
	return d.m, d.n, d.motivo
}

// Confirmar: the other machine gave room, after holding the request for the reasons it reports.
func (p *Plan) Confirmar(t *Trabajo, nucleos int, held []Wait, ahora time.Time) {
	t.answered(ahora, held)
	t.Reservando, t.Concedidos, t.Motivo = false, nucleos, ""
	p.Cola = slices.DeleteFunc(p.Cola, func(o *Trabajo) bool { return o == t })
}

// Refusal is the answer of a machine that gives no room.
type Refusal struct {
	Reason string
	Cause  Wait      // empty if it gives none or does not answer
	Held   []Wait    // why it took so long to answer
	Until  time.Time // it is not asked again before this
}

// Rechazar: the other machine said no.
func (p *Plan) Rechazar(t *Trabajo, no Refusal, ahora time.Time) {
	if t.answered(ahora, no.Held); no.Cause.Cause == "" {
		no.Cause = Wait{Cause: CauseReply}
	}
	if t.rechazos == nil {
		t.rechazos = map[string]rechazo{}
	}
	t.rechazos[t.Maquina] = rechazo{no.Until, no.Reason, no.Cause}
	p.soltar(t.clave())
	t.Reservando, t.Concedidos, t.Maquina = false, 0, ""
}

const acabaDeArrancar = "trun acaba de arrancar y espera a lo que ya estaba en marcha"

func (p *Plan) siguiente(ahora time.Time) *Trabajo {
	if p.Pausada || p.Cerrado || p.Faltan {
		motivo := "la cola está en pausa"
		if p.Cerrado {
			motivo = "trun se está actualizando"
		} else if p.Faltan {
			motivo = acabaDeArrancar
		}
		for _, t := range p.Cola {
			if !t.Reservando {
				t.Motivo, t.Cause, t.roomReason = motivo, Wait{Cause: CauseStopped}, ""
			}
		}
		return nil
	}
	tomadas := map[string]*Trabajo{} // equipos a los que ya espera otro que va delante (RF-19)
	for i, t := range p.Cola {
		if t.Reservando {
			continue
		}
		d := p.decidir(t, tomadas, ahora)
		t.Motivo, t.Aviso, t.Ultimo, t.Antes, t.esperaA = d.motivo, d.aviso, d.ultimo, d.antes, nil
		switch {
		case d.fin != "":
			t.Fin = d.fin
			p.Cola = slices.Delete(p.Cola, i, i+1)
			return t
		case d.m != nil:
			t.Maquina, t.Concedidos, t.Asignado, t.Motivo = d.m.Clave, d.n, d.motivo, ""
			d.m.trabajos[t.clave()] = t
			if d.m.Yo {
				p.Cola = slices.Delete(p.Cola, i, i+1)
				d.m.ultima = ahora
			} else {
				t.Reservando, t.Motivo = true, "pide sitio a "+d.m.Nombre
				t.Cause, t.roomReason, t.askedAt = Wait{Cause: CauseReply}, "", ahora
			}
			return t
		}
		t.Cause = d.cause
		t.roomReason = p.wasted(t, tomadas, ahora)
		t.esperaA = map[string]bool{}
		for _, m := range d.espera {
			t.esperaA[m.Clave] = true
			if tomadas[m.Clave] == nil {
				tomadas[m.Clave] = t
			}
		}
	}
	return nil
}

type decision struct {
	m      *Maquina
	n      int
	motivo string
	cause  Wait // from the first machine of the list that takes jobs and can run this one
	aviso  string
	ultimo bool
	antes  string
	fin    string
	espera []*Maquina
}

func (d *decision) setCause(c Wait) {
	if d.cause.Cause == "" {
		d.cause = c
	}
}

// Cumple compara lo que se exige («docker», «python>=3.12») con lo que hay. Una versión
// que no se conoce no descarta a nadie.
func Cumple(caps map[string]string, exige string) bool {
	i := strings.IndexAny(exige, "<>=!~ ")
	if i < 0 {
		_, ok := caps[exige]
		return ok
	}
	v, ok := caps[exige[:i]]
	if !ok || v == "" {
		return ok
	}
	for _, c := range strings.Split(exige[i:], ",") {
		c = strings.ReplaceAll(c, " ", "")
		n := strings.TrimLeft(c, "<>=!~")
		op := c[:len(c)-len(n)]
		d := comparar(v, n)
		prefijo := v == n || strings.HasPrefix(v, n+".")
		if n != "" && (op == ">=" && d < 0 || op == ">" && (d <= 0 || prefijo) || op == "<" && d >= 0 || op == "<=" && d > 0 && !prefijo ||
			(op == "==" || op == "=" || op == "") && !prefijo || op == "!=" && prefijo ||
			op == "~=" && (d < 0 || !strings.HasPrefix(v+".", n[:strings.LastIndexByte("."+n, '.')]))) {
			return false
		}
	}
	return true
}

func comparar(a, b string) int {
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

func tiene(m *Maquina, que []string) string {
	for _, r := range que {
		if !Cumple(m.Capacidades, r) {
			return r
		}
	}
	return ""
}

// Falta dice qué le falta a un equipo para un trabajo; vacío si nada.
func (t *Trabajo) Falta(m *Maquina) string {
	if f := cmp.Or(tiene(m, t.Requiere), tiene(m, t.Herramientas)); f != "" || !m.Yo {
		return f
	}
	return t.SinAqui
}

// marca busca por qué un equipo no sirve. Donde se lanza no cuenta: lo que falle allí es
// el resultado.
func (t *Trabajo) marca(m *Maquina, ahora time.Time) *Marca {
	if m.Yo {
		return nil
	}
	for i := range m.Marcas {
		if m.Marcas[i].vale(t, m.Capacidades, ahora) {
			return &m.Marcas[i]
		}
	}
	return nil
}

func filtrar(ms []*Maquina, f func(*Maquina) bool) (r []*Maquina) {
	for _, m := range ms {
		if f(m) {
			r = append(r, m)
		}
	}
	return r
}

// candidatas son los equipos que pueden hacer el trabajo, reciban ahora o no (R-3, R-7).
func (p *Plan) candidatas(t *Trabajo, ahora time.Time) (ms []*Maquina, motivo, fin string) {
	yo := p.yo()
	switch {
	case t.Comprueba:
		if f := t.Falta(yo); f != "" {
			return nil, "aquí falta " + f, SinOtro
		}
		return []*Maquina{yo}, "se comprueba donde se lanzó", ""
	case t.Host != "":
		ms = filtrar(p.Maquinas, func(m *Maquina) bool { return m.Clave == t.Host && t.Evita[m.Clave] == "" })
	case t.Aqui != "":
		ms, motivo = []*Maquina{yo}, t.Aqui
	default:
		ms = filtrar(p.Maquinas, func(m *Maquina) bool { return !(t.Prohibir && m.Yo) && t.Evita[m.Clave] == "" })
	}
	todas := ms
	if len(todas) == 0 && len(t.Evita) > 0 {
		return nil, "no queda otro equipo", SinOtro
	}
	switch {
	case len(todas) == 0 && t.Host != "":
		return nil, "ese equipo ya no está vinculado", SinCapacidad
	case len(todas) == 0:
		return nil, "no hay otro equipo y este trabajo no puede correr donde se lanza", SinVuelta
	}
	ms = filtrar(todas, func(m *Maquina) bool { return tiene(m, t.Requiere) == "" })
	if len(ms) == 0 {
		falta := ""
		for _, m := range todas {
			falta = tiene(m, t.Requiere)
		}
		if t.Aqui != "" && t.Aqui != PorOrden {
			return nil, "aquí falta " + falta + " y no puede salir: " + t.Aqui, SinCapacidad
		}
		return nil, "ningún equipo tiene " + falta, SinCapacidad
	}
	if t.Host != "" || t.Aqui != "" {
		return ms, motivo, ""
	}
	con := filtrar(ms, func(m *Maquina) bool { return tiene(m, t.Herramientas) == "" })
	if len(con) == 0 && len(t.Evita) > 0 {
		return nil, "ningún otro equipo tiene " + tiene(ms[0], t.Herramientas), SinOtro
	}
	if len(con) == 0 {
		falta := tiene(ms[0], t.Herramientas)
		if t.Prohibir {
			return nil, "ningún equipo tiene " + falta, SinCapacidad
		}
		return []*Maquina{yo}, "ningún equipo tiene " + falta, "" // falla como fallaría sin trun
	}
	if t.SinAqui != "" && !t.Prohibir {
		otros := filtrar(con, func(m *Maquina) bool { return !m.Yo && m.NoRecibe == "" && !m.SinUsar })
		switch {
		case len(otros) > 0:
			con = otros
		case len(t.Evita) > 0:
			return nil, "aquí tampoco está " + t.SinAqui, SinOtro
		default:
			return []*Maquina{yo}, "aquí falta " + t.SinAqui, ""
		}
	}
	if libres := filtrar(con, func(m *Maquina) bool { return t.marca(m, ahora) == nil }); len(libres) > 0 {
		return libres, "", ""
	}
	if t.Falto {
		return nil, "los demás equipos ya no podían con esto", SinOtro
	}
	return con[:1], "", "" // todos marcados: al primero, y vale lo que diga
}

func (p *Plan) decidir(t *Trabajo, tomadas map[string]*Trabajo, ahora time.Time) decision {
	ms, motivo, fin := p.candidatas(t, ahora)
	if fin != "" {
		return decision{motivo: motivo, fin: fin}
	}
	forzado := t.Host != "" || t.Aqui != "" || t.Comprueba
	reciben := filtrar(ms, func(m *Maquina) bool { return m.NoRecibe == "" && (!m.SinUsar || forzado) })
	d := decision{}
	if len(reciben) == 0 {
		i := slices.IndexFunc(ms, func(m *Maquina) bool { return m.Yo })
		if i < 0 {
			return p.esperar(t, ms, ahora)
		}
		// Nadie más puede: aquí, aunque «Usar» esté apagado. trun no impide trabajar (R-5).
		reciben = ms[i : i+1]
	}
	t.sinEquipo = time.Time{}
	soloYo := len(reciben) == 1 && reciben[0].Yo
	if soloYo && reciben[0].SinUsar {
		switch t.Aqui {
		case "":
			d.aviso = "este equipo no recibe trabajos, pero ningún otro puede con este"
		case PorOrden:
		default:
			d.aviso = "este equipo no recibe trabajos, pero este no puede salir de él: " + t.Aqui
		}
	}

	type opcion struct {
		m      *Maquina
		libres int
		solo   bool // la CPU está ocupada por otros, pero trun no tiene nada: entra uno
	}
	var ops []opcion
	for _, m := range reciben {
		if r, ok := t.rechazos[m.Clave]; ok && ahora.Before(r.hasta) {
			d.motivo = r.motivo
			d.setCause(r.cause)
			d.espera = append(d.espera, m)
			continue
		}
		h := p.sitio(m, t)
		if h.why != "" {
			if d.motivo == "" || len(d.espera) == 0 {
				d.motivo = h.why
			}
			if d.setCause(h.cause); !h.own {
				d.espera = append(d.espera, m)
			}
			continue
		}
		if o := tomadas[m.Clave]; o != nil {
			d.motivo = fmt.Sprintf("espera detrás de #%d", o.ID)
			if d.espera = append(d.espera, m); o.Cause.Cause.inherited() {
				d.setCause(o.Cause)
			} else {
				d.setCause(waitFor(CauseTurn, o))
			}
			continue
		}
		ops = append(ops, opcion{m, h.free, h.alone})
	}
	if len(ops) == 0 {
		if motivo != "" && d.motivo == "" {
			d.motivo = motivo
		}
		return d
	}
	e, queda, porque := ops[0], false, ""
	switch {
	case t.Corto && slices.ContainsFunc(ops, func(o opcion) bool { return o.m.Yo }):
		e = ops[slices.IndexFunc(ops, func(o opcion) bool { return o.m.Yo })]
		queda, porque = true, "suele durar poco y aquí hay sitio"
	case p.AlLibre:
		for _, o := range ops[1:] {
			if !o.solo && (e.solo || o.libres > e.libres) {
				e = o
			}
		}
		porque = "el más libre"
	default: // el primero que puede dárselo todo; si no, el primero con algo (R-2)
		con := slices.IndexFunc(ops, func(o opcion) bool { return !o.solo })
		todos := slices.IndexFunc(ops, func(o opcion) bool { return !o.solo && o.libres >= t.Pedidos })
		if porque = "el primero de tu lista con sitio"; todos > con {
			porque = "el primero de tu lista con todos los núcleos que pide"
		}
		if i := max(con, todos); i >= 0 {
			e = ops[i]
		}
	}
	if e.m.Yo && ahora.Sub(e.m.ultima) < p.U.Separacion {
		return decision{motivo: "separación entre admisiones", cause: Wait{Cause: CausePause}, espera: []*Maquina{e.m}} // se le espera
	}
	d.m, d.n, d.espera = e.m, min(t.Pedidos, e.libres), nil
	d.motivo = fmt.Sprintf("%d de %d núcleos libres, CPU al %.0f %%", e.libres, e.m.Presupuesto, e.m.CPU)
	if len(p.Maquinas) > 1 {
		d.motivo = porque + ": " + d.motivo
	}
	if e.solo {
		d.motivo = fmt.Sprintf("CPU al %.0f %% sin trabajos de trun: se admite uno con 1 núcleo", e.m.CPU)
	}
	if motivo != "" {
		d.motivo = motivo
	}
	if !forzado && !queda {
		d.antes = p.saltado(t, e.m, soloYo, tomadas, ahora)
		d.ultimo = soloYo && d.antes != ""
	}
	return d
}

// saltado dice por qué no va al primero del orden, con su nombre: sin eso, quien lo lanza
// no entiende que acabe en otro. Al más libre, solo si no podía ninguno más.
func (p *Plan) saltado(t *Trabajo, elegida *Maquina, nadieMas bool, tomadas map[string]*Trabajo, ahora time.Time) string {
	for _, m := range p.Maquinas {
		if m == elegida {
			if p.AlLibre {
				continue
			}
			break
		}
		if p.AlLibre && !nadieMas {
			break
		}
		porque := cmp.Or(t.Evita[m.Clave], m.NoRecibe, t.Falta(m))
		if so, ok := map[string]string{"macos": "macOS", "linux": "Linux", "windows": "Windows"}[porque]; ok {
			porque = "no usa " + so
		} else if porque != "" && porque == t.Falta(m) && porque != m.NoRecibe {
			porque = "no tiene " + porque
		}
		if porque == "" && m.SinUsar {
			porque = "no recibe trabajos"
		}
		if k := t.marca(m, ahora); porque == "" && k != nil {
			porque = k.Motivo
		}
		if porque != "" {
			return m.Nombre + ": " + porque
		}
		if r, ok := t.rechazos[m.Clave]; ok && ahora.Before(r.hasta) {
			return r.motivo
		}
		if h := p.sitio(m, t); h.why != "" {
			return h.why
		}
		if o := tomadas[m.Clave]; o != nil {
			return fmt.Sprintf("%s: lo espera antes #%d", m.Nombre, o.ID)
		}
		return m.Nombre + " no tenía sitio para todos los núcleos"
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

func (p *Plan) sitio(m *Maquina, t *Trabajo) room {
	if o := ocupa(m, t); o != nil {
		c, que := occupiedCause(t, o), "del mismo proyecto"
		if c == CauseFolder {
			que = "de la misma carpeta"
		}
		return room{why: fmt.Sprintf("otro trabajo %s en %s%s", que, m.Nombre, numero(o)), cause: waitFor(c, o), own: true}
	}
	usados, hay := m.EnUso(), len(m.todos()) > 0
	switch {
	case m.Frenada && hay:
		return room{why: fmt.Sprintf("CPU frenada en %s (%.0f %%)", m.Nombre, m.CPU), cause: Wait{Cause: CauseCPU}}
	case m.Frenada:
		return room{free: 1, alone: true} // RF-17
	case m.Presupuesto-usados < 1:
		return room{why: fmt.Sprintf("sin núcleos libres en %s (%d de %d en uso)", m.Nombre, usados, m.Presupuesto), cause: waitFor(CauseCores, m.busiest())}
	}
	return room{free: m.Presupuesto - usados}
}

func occupiedCause(t, o *Trabajo) Cause {
	if t.Modo == "worktree" || o.Carpeta == t.Carpeta && o.Proyecto != t.Proyecto {
		return CauseFolder
	}
	return CauseResource
}

func numero(t *Trabajo) string {
	if t.Origen == "" {
		return fmt.Sprintf(" (#%d)", t.ID)
	}
	return ""
}

// esperar cuenta el tiempo de R-7: los que pueden no reciben trabajos ahora.
func (p *Plan) esperar(t *Trabajo, ms []*Maquina, ahora time.Time) decision {
	if t.sinEquipo.IsZero() {
		t.sinEquipo = ahora
	}
	var ns []string
	for _, m := range ms {
		porque := m.NoRecibe
		if porque == "" {
			porque = "«Usar» está apagado"
		}
		ns = append(ns, fmt.Sprintf("%s (%s)", m.Nombre, porque))
	}
	d := decision{motivo: "espera a " + strings.Join(ns, " o a "), cause: Wait{Cause: CauseMachine}}
	if p.Espera > 0 && !t.SuEspera && ahora.Sub(t.sinEquipo) >= p.Espera {
		d.fin = SinRespuesta
		if t.Prohibir && t.Host == "" {
			d.fin = SinVuelta
		}
	}
	return d
}

func ocupa(m *Maquina, t *Trabajo) *Trabajo {
	var primero *Trabajo
	n := 0
	for _, o := range m.todos() {
		misma := o.Carpeta == t.Carpeta
		if misma && !(m.Yo && t.Origen == "") {
			return o // allí las dos usarían la misma copia
		}
		if o.Proyecto != t.Proyecto || t.Modo == "worktree" && !misma {
			continue
		}
		n++
		if primero == nil {
			primero = o
		}
	}
	if n >= max(1, t.Max) {
		return primero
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
func (p *Plan) Ceder(t *Trabajo, ahora time.Time) Grant {
	yo := p.yo()
	switch {
	case p.Cerrado:
		return Grant{Reason: "se está actualizando", Cause: Wait{Cause: CauseStopped}}
	case p.Pausada:
		return Grant{Reason: "la cola está en pausa", Cause: Wait{Cause: CauseStopped}}
	case p.Faltan:
		return Grant{Reason: acabaDeArrancar, Cause: Wait{Cause: CauseStopped}, Retry: true}
	case yo.NoRecibe != "":
		return Grant{Reason: yo.NoRecibe, Cause: Wait{Cause: CauseMachine}}
	case yo.SinUsar && t.Host == "":
		return Grant{Reason: "«Usar» está apagado", Cause: Wait{Cause: CauseMachine}}
	}
	for _, o := range p.Cola {
		if o.esperaA[yo.Clave] {
			return Grant{Reason: "tiene trabajos suyos esperando", Cause: waitFor(CauseTurn, o)}
		}
	}
	h := p.sitio(yo, t)
	if h.why != "" {
		return Grant{Reason: h.why, Cause: h.cause}
	}
	if ahora.Sub(yo.ultima) < p.U.Separacion {
		return Grant{Reason: "separación entre admisiones", Cause: Wait{Cause: CausePause}, Retry: true}
	}
	t.Concedidos, t.Maquina = min(t.Pedidos, h.free), yo.Clave
	yo.trabajos[t.clave()], yo.ultima = t, ahora
	return Grant{Cores: t.Concedidos}
}
