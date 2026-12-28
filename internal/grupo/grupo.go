// Package grupo guarda qué equipos están vinculados y lo que comparten: nombres,
// orden, pausa y ajustes. Cada equipo tiene su copia y se juntan dato a dato, con
// un contador por dato y sin mirar el reloj (0002, D-12). No tiene E/S.
package group

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// Marca ordena los cambios de un dato: gana el contador más alto y, a igualdad,
// la clave del equipo que lo cambió.
type Mark struct {
	N  int64  `json:"n"`
	De string `json:"de,omitempty"`
}

func (a Mark) gana(b Mark) bool { return a.N > b.N || a.N == b.N && a.De > b.De }

// texto compara dos valores con la misma marca: pasa con lo que cada equipo traía
// puesto antes de vincularse. Sin desempate, dos equipos se los cambiarían sin fin.
func texto(v any) string { b, _ := json.Marshal(v); return string(b) }

type Datum[T any] struct {
	V T    `json:"v"`
	M Mark `json:"m"`
}

func (d *Datum[T]) juntar(o Datum[T]) {
	if o.M.gana(d.M) || o.M == d.M && texto(o.V) > texto(d.V) {
		*d = o
	}
}

func (d *Datum[T]) poner(v T, de string) { *d = Datum[T]{v, Mark{d.M.N + 1, de}} }

// Ficha es lo que cada equipo dice de sí mismo; solo él la cambia.
type Card struct {
	System    string   `json:"sistema"` // macos, linux o windows
	Arq       string   `json:"arq"`
	Cores     int      `json:"nucleos"`
	PeerNode  string   `json:"nodo,omitempty"` // su identidad en Tailscale: sobrevive a reinstalar trun
	Addresses []string `json:"direcciones,omitempty"`
}

// Equipo está en el grupo mientras Alta > Baja. La baja iguala al alta, así que
// gana a cualquier otro cambio y solo la supera un alta nueva (R-17).
type Peer struct {
	Key     string        `json:"clave"`
	Joined  int64         `json:"alta"`
	Born    int64         `json:"nace,omitempty"` // su grupo.json: si lo pierde, el alta vuelve a empezar
	Removal int64         `json:"baja,omitempty"`
	Reason  string        `json:"motivo,omitempty"` // de la última baja
	Delete  bool          `json:"borrar,omitempty"` // la baja pidió borrar las copias de código
	TurnOf  int64         `json:"turno"`            // sitio en el orden de quien no se ha ordenado a mano
	Name    Datum[string] `json:"nombre"`
	Use     Datum[bool]   `json:"usar"`
	Card    Datum[Card]   `json:"ficha"`
}

const (
	Unlinked    = "desvinculado"
	Output      = "salida"
	Undone      = "deshecha"
	Reinstalled = "reinstalado"
)

func (e *Peer) Is() bool { return e.Joined > e.Removal }

func (e *Peer) juntar(o *Peer) {
	switch {
	case o.Removal > e.Removal:
		e.Removal, e.Reason, e.Delete = o.Removal, o.Reason, o.Delete
	case o.Removal == e.Removal:
		if o.Reason < e.Reason && o.Reason != "" || e.Reason == "" {
			e.Reason = o.Reason // «desvinculado» manda sobre «salida»
		}
		e.Delete = e.Delete || o.Delete
	}
	if o.Joined > e.Joined {
		e.Joined, e.TurnOf = o.Joined, o.TurnOf
	} else if o.Joined == e.Joined {
		e.TurnOf = max(e.TurnOf, o.TurnOf)
	}
	e.Born = max(e.Born, o.Born)
	e.Name.juntar(o.Name)
	e.Use.juntar(o.Use)
	e.Card.juntar(o.Card)
}

// Union recuerda una vinculación como el enlace entre dos equipos. El grupo es lo
// que queda unido por ellas: deshacer una separa sus dos lados (R-10).
type Union struct {
	ID       string   `json:"id"`
	Copy     int      `json:"copia,omitempty"` // la misma unión, rehecha para un alta nueva
	De       string   `json:"de"`              // desde el que se vinculó
	A        string   `json:"a"`
	JoinFrom int64    `json:"alta_de"`
	JoinTo   int64    `json:"alta_a"`
	Joining  []string `json:"entran,omitempty"` // los que cambiaron su orden y sus ajustes
	Side     []string `json:"lado,omitempty"`   // los que no la iniciaron: se les avisa
	When     int64    `json:"cuando"`
	Undone   bool     `json:"deshecha,omitempty"`
}

func (u *Union) key() string { return u.ID + "/" + strconv.Itoa(u.Copy) }

const (
	InOrder  = "orden"
	ToFreest = "libre"
)

// Color de un proyecto en el panel, con su último uso para saber cuál ceder.
type Color struct {
	C     int   `json:"c"`
	Usage int64 `json:"uso"`
}

type Doc struct {
	Peers  map[string]*Peer  `json:"equipos"`
	Unions map[string]*Union `json:"uniones,omitempty"`
	Order  Datum[[]string]   `json:"orden"`
	Mode   Datum[string]     `json:"modo"`
	Pause  Datum[bool]       `json:"pausa"`
	// Confirmado son los ajustes de limpieza que una persona confirmó al bajarlos.
	ConfirmedAt Datum[map[string]SeenAt] `json:"confirmado"`
	Settings    map[string]Datum[string] `json:"ajustes,omitempty"`
	Colours     map[string]Datum[Color]  `json:"colores,omitempty"`
}

// Nuevo es el grupo de un equipo solo.
func New(key, nombre string, f Card) *Doc {
	return &Doc{Peers: map[string]*Peer{key: {Key: key, Joined: 1, TurnOf: 1, Name: Datum[string]{nombre, Mark{0, key}},
		Use: Datum[bool]{true, Mark{0, key}}, Card: Datum[Card]{f, Mark{1, key}}}},
		Unions: map[string]*Union{}, Mode: Datum[string]{V: InOrder}, Settings: map[string]Datum[string]{}, Colours: map[string]Datum[Color]{}}
}

func (d *Doc) Clone() *Doc {
	b, _ := json.Marshal(d)
	c := &Doc{}
	_ = json.Unmarshal(b, c)
	return c.completo()
}

// completo evita mapas y equipos nulos en lo que llega de fuera.
func (d *Doc) completo() *Doc {
	if d.Peers == nil {
		d.Peers = map[string]*Peer{}
	}
	if d.Unions == nil {
		d.Unions = map[string]*Union{}
	}
	if d.Settings == nil {
		d.Settings = map[string]Datum[string]{}
	}
	if d.Colours == nil {
		d.Colours = map[string]Datum[Color]{}
	}
	maps.DeleteFunc(d.Peers, func(k string, e *Peer) bool { return e == nil || e.Key != k })
	maps.DeleteFunc(d.Unions, func(k string, u *Union) bool { return u == nil || u.key() != k })
	if d.Mode.V == "" {
		d.Mode.V = InOrder
	}
	return d
}

// Igual compara dos documentos por su contenido.
func (d *Doc) Same(o *Doc) bool {
	a, _ := json.Marshal(d)
	b, _ := json.Marshal(o)
	return string(a) == string(b)
}

// Juntar incorpora lo que sabe otro equipo del mismo grupo. Da lo mismo en qué
// orden se junte y cuántas veces.
func (d *Doc) Merge(o *Doc) {
	o = o.Clone()
	for k, e := range o.Peers {
		if mio := d.Peers[k]; mio != nil {
			mio.juntar(e)
		} else {
			d.Peers[k] = e
		}
	}
	for k, u := range o.Unions {
		if mia := d.Unions[k]; mia != nil {
			mia.Undone = mia.Undone || u.Undone
			mia.JoinFrom, mia.JoinTo = max(mia.JoinFrom, u.JoinFrom), max(mia.JoinTo, u.JoinTo)
		} else {
			d.Unions[k] = u
		}
	}
	d.Order.juntar(o.Order)
	d.Mode.juntar(o.Mode)
	d.Pause.juntar(o.Pause)
	d.ConfirmedAt.juntar(o.ConfirmedAt)
	juntarMapa(d.Settings, o.Settings)
	juntarMapa(d.Colours, o.Colours)
}

func juntarMapa[T any](a, b map[string]Datum[T]) {
	for k, v := range b {
		x, ok := a[k]
		if !ok {
			a[k] = v
			continue
		}
		x.juntar(v)
		a[k] = x
	}
}

type nodo struct {
	key  string
	alta int64
}

// alcanza recorre las uniones vivas desde un equipo. Pasa por los dados de baja:
// los que él unía siguen unidos entre sí.
func (d *Doc) alcanza(yo string, sin func(*Union) bool) map[nodo]bool {
	e := d.Peers[yo]
	if e == nil {
		return nil
	}
	vecinos := map[nodo][]nodo{}
	for _, u := range d.Unions {
		if u.Undone || sin != nil && sin(u) {
			continue
		}
		a, b := nodo{u.De, u.JoinFrom}, nodo{u.A, u.JoinTo}
		vecinos[a] = append(vecinos[a], b)
		vecinos[b] = append(vecinos[b], a)
	}
	inicio := nodo{yo, e.Joined}
	vistos, cola := map[nodo]bool{inicio: true}, []nodo{inicio}
	for len(cola) > 0 {
		n := cola[0]
		cola = cola[1:]
		for _, v := range vecinos[n] {
			if !vistos[v] {
				vistos[v] = true
				cola = append(cola, v)
			}
		}
	}
	return vistos
}

// Miembros son los equipos del grupo de yo, él incluido, en su orden.
func (d *Doc) Members(yo string) []*Peer {
	return d.ordenar(yo, d.alcanza(yo, nil))
}

func (d *Doc) ordenar(yo string, vistos map[nodo]bool) []*Peer {
	var r []*Peer
	for n := range vistos {
		if e := d.Peers[n.key]; e != nil && (n.key == yo || e.Is() && e.Joined == n.alta) && !slices.Contains(r, e) {
			r = append(r, e)
		}
	}
	roomFor := map[string]int{}
	for i, k := range d.Order.V {
		roomFor[k] = i + 1
	}
	slices.SortFunc(r, func(a, b *Peer) int {
		x, y := roomFor[a.Key], roomFor[b.Key]
		switch {
		case x > 0 && y > 0:
			return x - y
		case x > 0:
			return -1
		case y > 0:
			return 1
		case a.TurnOf != b.TurnOf:
			return int(a.TurnOf - b.TurnOf)
		}
		return strings.Compare(a.Key, b.Key)
	})
	return r
}

func (d *Doc) Member(yo, key string) *Peer {
	for _, e := range d.Members(yo) {
		if e.Key == key {
			return e
		}
	}
	return nil
}

// Nombres da a cada equipo del grupo un nombre distinto. Si dos se cambiaron al
// mismo sin conexión entre ellos, el segundo lleva un número.
func (d *Doc) Names(yo string) map[string]string {
	ms := slices.Clone(d.Members(yo))
	slices.SortFunc(ms, func(a, b *Peer) int { return strings.Compare(a.Key, b.Key) })
	r, used := map[string]string{}, map[string]bool{}
	for _, e := range ms {
		r[e.Key] = libre(e.Name.V, used)
		used[strings.ToLower(r[e.Key])] = true
	}
	return r
}

func libre(n string, used map[string]bool) string {
	if n == "" {
		n = "equipo"
	}
	for i, x := 2, n; ; i++ {
		if !used[strings.ToLower(x)] {
			return x
		}
		x = n + " " + strconv.Itoa(i)
	}
}

// PorNombre busca un equipo del grupo sin distinguir mayúsculas.
func (d *Doc) ByName(yo, nombre string) *Peer {
	for k, n := range d.Names(yo) {
		if strings.EqualFold(n, strings.TrimSpace(nombre)) {
			return d.Peers[k]
		}
	}
	return nil
}

// Renombrar cambia el nombre de un equipo; falso si ya lo usa otro del grupo.
func (d *Doc) Rename(yo, key, nombre string) bool {
	nombre = strings.TrimSpace(nombre)
	e := d.Member(yo, key)
	if e == nil || nombre == "" {
		return false
	}
	if o := d.ByName(yo, nombre); o != nil && o.Key != key {
		return false
	}
	e.Name.poner(nombre, yo)
	return true
}

func (d *Doc) Sort(yo string, claves []string) { d.Order.poner(slices.Clone(claves), yo) }
func (d *Doc) SetMode(yo, modo string)         { d.Mode.poner(modo, yo) }
func (d *Doc) PauseAll(yo string, si bool)     { d.Pause.poner(si, yo) }

// Visto es un ajuste que confirmó una persona. Vale para ese cambio y ninguno posterior, y
// para los equipos que había entonces, cada uno con su alta y su grupo.json: quien entró
// después, o salió y volvió, guarda cosas que ella no vio (0004, R-25).
type SeenAt struct {
	Datum Datum[string]       `json:"dato"`
	Were  map[string][2]int64 `json:"estaban"`
}

func (e *Peer) estancia() [2]int64 { return [2]int64{e.Joined, e.Born} }

// Confirmar apunta que una persona ha visto lo que se borra con esos valores. Si alguno ya
// no es el que hay, ese no se confirma. Lo confirmado antes sigue valiendo.
func (d *Doc) Confirm(yo string, vistos map[string]string) {
	c, estan := map[string]SeenAt{}, map[string][2]int64{}
	for k, x := range d.ConfirmedAt.V {
		if x.Datum == d.Settings[k] {
			c[k] = x
		}
	}
	for _, e := range d.Members(yo) {
		estan[e.Key] = e.estancia()
	}
	for k, v := range vistos {
		if a := d.Settings[k]; a.V == v {
			c[k] = SeenAt{a, estan}
		}
	}
	d.ConfirmedAt.poner(c, yo)
}

// sinConfirmar quita de lo confirmado a los que llegan, aunque el grupo aún contara con ellos.
func (d *Doc) sinConfirmar(llegan []string, de string) {
	c, cambia := map[string]SeenAt{}, false
	for k, x := range d.ConfirmedAt.V {
		c[k] = SeenAt{x.Datum, map[string][2]int64{}}
		for e, est := range x.Were {
			if slices.Contains(llegan, e) {
				cambia = true
			} else {
				c[k].Were[e] = est
			}
		}
	}
	if cambia {
		d.ConfirmedAt.poner(c, de)
	}
}

// Confirmada es el valor que tiene ahora un ajuste, si una persona lo confirmó para ese
// equipo; si no, vacío.
func (d *Doc) Confirmed(key, k string) string {
	x, e := d.ConfirmedAt.V[k], d.Peers[key]
	if est, estaba := x.Were[key]; !estaba || x.Datum != d.Settings[k] || e == nil || e.estancia() != est {
		return ""
	}
	return x.Datum.V
}

func (d *Doc) Use(yo, key string, si bool) {
	if e := d.Member(yo, key); e != nil {
		e.Use.poner(si, yo)
	}
}

func (d *Doc) Adjust(yo, key, valor string) {
	a := d.Settings[key]
	a.poner(valor, yo)
	d.Settings[key] = a
}

// Anunciar pone al día la ficha propia; dice si cambió algo.
func (d *Doc) Announce(yo string, f Card) bool {
	e := d.Peers[yo]
	a, _ := json.Marshal(e.Card.V)
	b, _ := json.Marshal(f)
	if string(a) == string(b) {
		return false
	}
	e.Card.poner(f, yo)
	return true
}

// Quitar da de baja a un equipo del grupo.
func (d *Doc) Remove(key, reason string, borrar bool) {
	if e := d.Peers[key]; e != nil && e.Is() {
		e.Removal, e.Reason, e.Delete = e.Joined, reason, borrar
	}
}

// Vaciar deja solo a yo, con sus ajustes y su orden. Conserva su contador de altas
// para que una vinculación nueva supere a la baja.
func (d *Doc) Drain(yo string) *Doc {
	c := d.Clone()
	mio := c.Peers[yo]
	c.Peers, c.Unions, c.Order = map[string]*Peer{yo: mio}, map[string]*Union{}, Datum[[]string]{V: nil, M: c.Order.M}
	return c
}

// Rechazo es lo que se le dice a un equipo que ya no está (R-27).
type Rejection struct {
	Reason  string   `json:"motivo"`
	Removal int64    `json:"baja,omitempty"`
	Delete  bool     `json:"borrar,omitempty"`
	Unions  []string `json:"uniones,omitempty"`
}

// PorQue dice por qué una clave no es del grupo de yo. ok es falso si no se la
// conoce de nada: entonces no se le contesta.
func (d *Doc) Why(yo, key string) (r Rejection, ok bool) {
	e := d.Peers[key]
	switch {
	case e == nil || d.Member(yo, key) != nil:
		return r, false
	case !e.Is():
		return Rejection{Reason: e.Reason, Removal: e.Removal, Delete: e.Delete}, true
	}
	r.Reason = Undone
	for _, u := range d.Unions {
		if u.Undone && !slices.Contains(r.Unions, u.ID) {
			r.Unions = append(r.Unions, u.ID)
		}
	}
	slices.Sort(r.Unions)
	return r, true
}

// Deshacer quita una vinculación entera.
func (d *Doc) Undo(id string) (habia bool) {
	for _, u := range d.Unions {
		if u.ID == id && !u.Undone {
			u.Undone, habia = true, true
		}
	}
	return habia
}

// Antes es lo que un equipo recupera si se deshace la vinculación por la que entró.
type Before struct {
	Order    []string          `json:"orden"`
	Mode     string            `json:"modo"`
	Pause    bool              `json:"pausa"`
	Settings map[string]string `json:"ajustes"`
}

func (d *Doc) Snapshot() Before {
	// El orden, solo si alguien lo puso: devolver uno que nadie eligió contaría luego
	// como un cambio suyo.
	a := Before{Order: slices.Clone(d.Order.V), Mode: d.Mode.V, Pause: d.Pause.V, Settings: map[string]string{}}
	for k, v := range d.Settings {
		a.Settings[k] = v.V
	}
	return a
}

func (d *Doc) Recover(yo string, a Before) {
	d.Sort(yo, a.Order)
	d.SetMode(yo, a.Mode)
	d.PauseAll(yo, a.Pause)
	for k, v := range a.Settings {
		d.Adjust(yo, k, v)
	}
}
