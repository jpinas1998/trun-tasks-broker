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

type Dato[T any] struct {
	V T    `json:"v"`
	M Mark `json:"m"`
}

func (d *Dato[T]) juntar(o Dato[T]) {
	if o.M.gana(d.M) || o.M == d.M && texto(o.V) > texto(d.V) {
		*d = o
	}
}

func (d *Dato[T]) poner(v T, de string) { *d = Dato[T]{v, Mark{d.M.N + 1, de}} }

// Ficha es lo que cada equipo dice de sí mismo; solo él la cambia.
type Ficha struct {
	Sistema     string   `json:"sistema"` // macos, linux o windows
	Arq         string   `json:"arq"`
	Nucleos     int      `json:"nucleos"`
	Nodo        string   `json:"nodo,omitempty"` // su identidad en Tailscale: sobrevive a reinstalar trun
	Direcciones []string `json:"direcciones,omitempty"`
}

// Equipo está en el grupo mientras Alta > Baja. La baja iguala al alta, así que
// gana a cualquier otro cambio y solo la supera un alta nueva (R-17).
type Equipo struct {
	Key    string       `json:"clave"`
	Alta   int64        `json:"alta"`
	Nace   int64        `json:"nace,omitempty"` // su grupo.json: si lo pierde, el alta vuelve a empezar
	Baja   int64        `json:"baja,omitempty"`
	Reason string       `json:"motivo,omitempty"` // de la última baja
	Borrar bool         `json:"borrar,omitempty"` // la baja pidió borrar las copias de código
	Turno  int64        `json:"turno"`            // sitio en el orden de quien no se ha ordenado a mano
	Name   Dato[string] `json:"nombre"`
	Usar   Dato[bool]   `json:"usar"`
	Ficha  Dato[Ficha]  `json:"ficha"`
}

const (
	Desvinculado = "desvinculado"
	Salida       = "salida"
	Deshecha     = "deshecha"
	Reinstalado  = "reinstalado"
)

func (e *Equipo) Esta() bool { return e.Alta > e.Baja }

func (e *Equipo) juntar(o *Equipo) {
	switch {
	case o.Baja > e.Baja:
		e.Baja, e.Reason, e.Borrar = o.Baja, o.Reason, o.Borrar
	case o.Baja == e.Baja:
		if o.Reason < e.Reason && o.Reason != "" || e.Reason == "" {
			e.Reason = o.Reason // «desvinculado» manda sobre «salida»
		}
		e.Borrar = e.Borrar || o.Borrar
	}
	if o.Alta > e.Alta {
		e.Alta, e.Turno = o.Alta, o.Turno
	} else if o.Alta == e.Alta {
		e.Turno = max(e.Turno, o.Turno)
	}
	e.Nace = max(e.Nace, o.Nace)
	e.Name.juntar(o.Name)
	e.Usar.juntar(o.Usar)
	e.Ficha.juntar(o.Ficha)
}

// Union recuerda una vinculación como el enlace entre dos equipos. El grupo es lo
// que queda unido por ellas: deshacer una separa sus dos lados (R-10).
type Union struct {
	ID       string   `json:"id"`
	Copia    int      `json:"copia,omitempty"` // la misma unión, rehecha para un alta nueva
	De       string   `json:"de"`              // desde el que se vinculó
	A        string   `json:"a"`
	AltaDe   int64    `json:"alta_de"`
	AltaA    int64    `json:"alta_a"`
	Entran   []string `json:"entran,omitempty"` // los que cambiaron su orden y sus ajustes
	Lado     []string `json:"lado,omitempty"`   // los que no la iniciaron: se les avisa
	When     int64    `json:"cuando"`
	Deshecha bool     `json:"deshecha,omitempty"`
}

func (u *Union) key() string { return u.ID + "/" + strconv.Itoa(u.Copia) }

const (
	EnOrden  = "orden"
	ToFreest = "libre"
)

// Color de un proyecto en el panel, con su último uso para saber cuál ceder.
type Color struct {
	C   int   `json:"c"`
	Uso int64 `json:"uso"`
}

type Doc struct {
	Equipos map[string]*Equipo `json:"equipos"`
	Uniones map[string]*Union  `json:"uniones,omitempty"`
	Orden   Dato[[]string]     `json:"orden"`
	Mode    Dato[string]       `json:"modo"`
	Pausa   Dato[bool]         `json:"pausa"`
	// Confirmado son los ajustes de limpieza que una persona confirmó al bajarlos.
	Confirmado Dato[map[string]Visto]  `json:"confirmado"`
	Ajustes    map[string]Dato[string] `json:"ajustes,omitempty"`
	Colores    map[string]Dato[Color]  `json:"colores,omitempty"`
}

// Nuevo es el grupo de un equipo solo.
func Nuevo(key, nombre string, f Ficha) *Doc {
	return &Doc{Equipos: map[string]*Equipo{key: {Key: key, Alta: 1, Turno: 1, Name: Dato[string]{nombre, Mark{0, key}},
		Usar: Dato[bool]{true, Mark{0, key}}, Ficha: Dato[Ficha]{f, Mark{1, key}}}},
		Uniones: map[string]*Union{}, Mode: Dato[string]{V: EnOrden}, Ajustes: map[string]Dato[string]{}, Colores: map[string]Dato[Color]{}}
}

func (d *Doc) Clonar() *Doc {
	b, _ := json.Marshal(d)
	c := &Doc{}
	_ = json.Unmarshal(b, c)
	return c.completo()
}

// completo evita mapas y equipos nulos en lo que llega de fuera.
func (d *Doc) completo() *Doc {
	if d.Equipos == nil {
		d.Equipos = map[string]*Equipo{}
	}
	if d.Uniones == nil {
		d.Uniones = map[string]*Union{}
	}
	if d.Ajustes == nil {
		d.Ajustes = map[string]Dato[string]{}
	}
	if d.Colores == nil {
		d.Colores = map[string]Dato[Color]{}
	}
	maps.DeleteFunc(d.Equipos, func(k string, e *Equipo) bool { return e == nil || e.Key != k })
	maps.DeleteFunc(d.Uniones, func(k string, u *Union) bool { return u == nil || u.key() != k })
	if d.Mode.V == "" {
		d.Mode.V = EnOrden
	}
	return d
}

// Igual compara dos documentos por su contenido.
func (d *Doc) Igual(o *Doc) bool {
	a, _ := json.Marshal(d)
	b, _ := json.Marshal(o)
	return string(a) == string(b)
}

// Juntar incorpora lo que sabe otro equipo del mismo grupo. Da lo mismo en qué
// orden se junte y cuántas veces.
func (d *Doc) Juntar(o *Doc) {
	o = o.Clonar()
	for k, e := range o.Equipos {
		if mio := d.Equipos[k]; mio != nil {
			mio.juntar(e)
		} else {
			d.Equipos[k] = e
		}
	}
	for k, u := range o.Uniones {
		if mia := d.Uniones[k]; mia != nil {
			mia.Deshecha = mia.Deshecha || u.Deshecha
			mia.AltaDe, mia.AltaA = max(mia.AltaDe, u.AltaDe), max(mia.AltaA, u.AltaA)
		} else {
			d.Uniones[k] = u
		}
	}
	d.Orden.juntar(o.Orden)
	d.Mode.juntar(o.Mode)
	d.Pausa.juntar(o.Pausa)
	d.Confirmado.juntar(o.Confirmado)
	juntarMapa(d.Ajustes, o.Ajustes)
	juntarMapa(d.Colores, o.Colores)
}

func juntarMapa[T any](a, b map[string]Dato[T]) {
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
	e := d.Equipos[yo]
	if e == nil {
		return nil
	}
	vecinos := map[nodo][]nodo{}
	for _, u := range d.Uniones {
		if u.Deshecha || sin != nil && sin(u) {
			continue
		}
		a, b := nodo{u.De, u.AltaDe}, nodo{u.A, u.AltaA}
		vecinos[a] = append(vecinos[a], b)
		vecinos[b] = append(vecinos[b], a)
	}
	inicio := nodo{yo, e.Alta}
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
func (d *Doc) Miembros(yo string) []*Equipo {
	return d.ordenar(yo, d.alcanza(yo, nil))
}

func (d *Doc) ordenar(yo string, vistos map[nodo]bool) []*Equipo {
	var r []*Equipo
	for n := range vistos {
		if e := d.Equipos[n.key]; e != nil && (n.key == yo || e.Esta() && e.Alta == n.alta) && !slices.Contains(r, e) {
			r = append(r, e)
		}
	}
	roomFor := map[string]int{}
	for i, k := range d.Orden.V {
		roomFor[k] = i + 1
	}
	slices.SortFunc(r, func(a, b *Equipo) int {
		x, y := roomFor[a.Key], roomFor[b.Key]
		switch {
		case x > 0 && y > 0:
			return x - y
		case x > 0:
			return -1
		case y > 0:
			return 1
		case a.Turno != b.Turno:
			return int(a.Turno - b.Turno)
		}
		return strings.Compare(a.Key, b.Key)
	})
	return r
}

func (d *Doc) Miembro(yo, key string) *Equipo {
	for _, e := range d.Miembros(yo) {
		if e.Key == key {
			return e
		}
	}
	return nil
}

// Nombres da a cada equipo del grupo un nombre distinto. Si dos se cambiaron al
// mismo sin conexión entre ellos, el segundo lleva un número.
func (d *Doc) Nombres(yo string) map[string]string {
	ms := slices.Clone(d.Miembros(yo))
	slices.SortFunc(ms, func(a, b *Equipo) int { return strings.Compare(a.Key, b.Key) })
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
func (d *Doc) PorNombre(yo, nombre string) *Equipo {
	for k, n := range d.Nombres(yo) {
		if strings.EqualFold(n, strings.TrimSpace(nombre)) {
			return d.Equipos[k]
		}
	}
	return nil
}

// Renombrar cambia el nombre de un equipo; falso si ya lo usa otro del grupo.
func (d *Doc) Renombrar(yo, key, nombre string) bool {
	nombre = strings.TrimSpace(nombre)
	e := d.Miembro(yo, key)
	if e == nil || nombre == "" {
		return false
	}
	if o := d.PorNombre(yo, nombre); o != nil && o.Key != key {
		return false
	}
	e.Name.poner(nombre, yo)
	return true
}

func (d *Doc) Ordenar(yo string, claves []string) { d.Orden.poner(slices.Clone(claves), yo) }
func (d *Doc) PonerModo(yo, modo string)          { d.Mode.poner(modo, yo) }
func (d *Doc) Pausar(yo string, si bool)          { d.Pausa.poner(si, yo) }

// Visto es un ajuste que confirmó una persona. Vale para ese cambio y ninguno posterior, y
// para los equipos que había entonces, cada uno con su alta y su grupo.json: quien entró
// después, o salió y volvió, guarda cosas que ella no vio (0004, R-25).
type Visto struct {
	Dato    Dato[string]        `json:"dato"`
	Estaban map[string][2]int64 `json:"estaban"`
}

func (e *Equipo) estancia() [2]int64 { return [2]int64{e.Alta, e.Nace} }

// Confirmar apunta que una persona ha visto lo que se borra con esos valores. Si alguno ya
// no es el que hay, ese no se confirma. Lo confirmado antes sigue valiendo.
func (d *Doc) Confirm(yo string, vistos map[string]string) {
	c, estan := map[string]Visto{}, map[string][2]int64{}
	for k, x := range d.Confirmado.V {
		if x.Dato == d.Ajustes[k] {
			c[k] = x
		}
	}
	for _, e := range d.Miembros(yo) {
		estan[e.Key] = e.estancia()
	}
	for k, v := range vistos {
		if a := d.Ajustes[k]; a.V == v {
			c[k] = Visto{a, estan}
		}
	}
	d.Confirmado.poner(c, yo)
}

// sinConfirmar quita de lo confirmado a los que llegan, aunque el grupo aún contara con ellos.
func (d *Doc) sinConfirmar(llegan []string, de string) {
	c, cambia := map[string]Visto{}, false
	for k, x := range d.Confirmado.V {
		c[k] = Visto{x.Dato, map[string][2]int64{}}
		for e, est := range x.Estaban {
			if slices.Contains(llegan, e) {
				cambia = true
			} else {
				c[k].Estaban[e] = est
			}
		}
	}
	if cambia {
		d.Confirmado.poner(c, de)
	}
}

// Confirmada es el valor que tiene ahora un ajuste, si una persona lo confirmó para ese
// equipo; si no, vacío.
func (d *Doc) Confirmada(key, k string) string {
	x, e := d.Confirmado.V[k], d.Equipos[key]
	if est, estaba := x.Estaban[key]; !estaba || x.Dato != d.Ajustes[k] || e == nil || e.estancia() != est {
		return ""
	}
	return x.Dato.V
}

func (d *Doc) Usar(yo, key string, si bool) {
	if e := d.Miembro(yo, key); e != nil {
		e.Usar.poner(si, yo)
	}
}

func (d *Doc) Ajustar(yo, key, valor string) {
	a := d.Ajustes[key]
	a.poner(valor, yo)
	d.Ajustes[key] = a
}

// Anunciar pone al día la ficha propia; dice si cambió algo.
func (d *Doc) Anunciar(yo string, f Ficha) bool {
	e := d.Equipos[yo]
	a, _ := json.Marshal(e.Ficha.V)
	b, _ := json.Marshal(f)
	if string(a) == string(b) {
		return false
	}
	e.Ficha.poner(f, yo)
	return true
}

// Quitar da de baja a un equipo del grupo.
func (d *Doc) Remove(key, reason string, borrar bool) {
	if e := d.Equipos[key]; e != nil && e.Esta() {
		e.Baja, e.Reason, e.Borrar = e.Alta, reason, borrar
	}
}

// Vaciar deja solo a yo, con sus ajustes y su orden. Conserva su contador de altas
// para que una vinculación nueva supere a la baja.
func (d *Doc) Vaciar(yo string) *Doc {
	c := d.Clonar()
	mio := c.Equipos[yo]
	c.Equipos, c.Uniones, c.Orden = map[string]*Equipo{yo: mio}, map[string]*Union{}, Dato[[]string]{V: nil, M: c.Orden.M}
	return c
}

// Rechazo es lo que se le dice a un equipo que ya no está (R-27).
type Rechazo struct {
	Reason  string   `json:"motivo"`
	Baja    int64    `json:"baja,omitempty"`
	Borrar  bool     `json:"borrar,omitempty"`
	Uniones []string `json:"uniones,omitempty"`
}

// PorQue dice por qué una clave no es del grupo de yo. ok es falso si no se la
// conoce de nada: entonces no se le contesta.
func (d *Doc) PorQue(yo, key string) (r Rechazo, ok bool) {
	e := d.Equipos[key]
	switch {
	case e == nil || d.Miembro(yo, key) != nil:
		return r, false
	case !e.Esta():
		return Rechazo{Reason: e.Reason, Baja: e.Baja, Borrar: e.Borrar}, true
	}
	r.Reason = Deshecha
	for _, u := range d.Uniones {
		if u.Deshecha && !slices.Contains(r.Uniones, u.ID) {
			r.Uniones = append(r.Uniones, u.ID)
		}
	}
	slices.Sort(r.Uniones)
	return r, true
}

// Deshacer quita una vinculación entera.
func (d *Doc) Deshacer(id string) (habia bool) {
	for _, u := range d.Uniones {
		if u.ID == id && !u.Deshecha {
			u.Deshecha, habia = true, true
		}
	}
	return habia
}

// Antes es lo que un equipo recupera si se deshace la vinculación por la que entró.
type Before struct {
	Orden   []string          `json:"orden"`
	Mode    string            `json:"modo"`
	Pausa   bool              `json:"pausa"`
	Ajustes map[string]string `json:"ajustes"`
}

func (d *Doc) Foto() Before {
	// El orden, solo si alguien lo puso: devolver uno que nadie eligió contaría luego
	// como un cambio suyo.
	a := Before{Orden: slices.Clone(d.Orden.V), Mode: d.Mode.V, Pausa: d.Pausa.V, Ajustes: map[string]string{}}
	for k, v := range d.Ajustes {
		a.Ajustes[k] = v.V
	}
	return a
}

func (d *Doc) Recuperar(yo string, a Before) {
	d.Ordenar(yo, a.Orden)
	d.PonerModo(yo, a.Mode)
	d.Pausar(yo, a.Pausa)
	for k, v := range a.Ajustes {
		d.Ajustar(yo, k, v)
	}
}
