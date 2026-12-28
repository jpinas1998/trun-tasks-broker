package group

import (
	"maps"
	"slices"
	"strings"
)

// Fabrica dice si un ajuste sigue como viene de fábrica.
type Factory map[string]string

// Previo es lo que se enseña antes del «sí» (R-9).
type Previous struct {
	Peers      []string          `json:"equipos"`         // todos, en el orden que quedará
	Joining    []string          `json:"entran"`          // los que cambian de ajustes
	Away       []string          `json:"fuera,omitempty"` // los que un lado desvinculó y el otro aún tenía: no entran
	SettingsOf string            `json:"ajustes_de"`      // de quién son los que quedan
	keys       []string          // los de Equipos
	Changes    map[string]string `json:"cambios,omitempty"` // nombre repetido → el que tendrá
}

// cambiado: alguien tocó el orden, el modo o un ajuste.
func (d *Doc) changed(f Factory) bool {
	if d.Order.M.N > 0 && len(d.Order.V) > 0 || d.Mode.V != InOrder {
		return true
	}
	for k, v := range d.Settings {
		if x, ok := f[k]; ok && v.V != x {
			return true
		}
	}
	return false
}

// Candidato es un grupo que se va a unir, visto desde uno de sus equipos.
type Candidate struct {
	Key string
	Doc *Doc
}

// Manda decide de quién quedan el orden y los ajustes: del grupo que ya existe; si no lo
// hay, del equipo que haya cambiado algo; en la duda, del que vincula, que va el primero
// (D-13). Se decide para todos los elegidos a la vez: no depende de quién acepte antes.
func Leads(cs []Candidate, f Factory) string {
	for _, c := range cs {
		if len(c.Doc.Members(c.Key)) > 1 {
			return c.Key
		}
	}
	for _, c := range cs {
		if c.Doc.changed(f) {
			return c.Key
		}
	}
	return cs[0].Key
}

// Previsto da el orden en el que se enseñaron los equipos antes del «sí».
func (p Previous) Expected() []string { return p.keys }

// Colocar pone en este orden a los equipos que nadie ha ordenado a mano: según quién
// acepte antes, entran en otro. El turno solo sube, así que al juntar copias no se pierde.
func (d *Doc) Place(yo string, order []string) {
	now := slices.DeleteFunc(keys(d.Members(yo)), func(k string) bool { return !slices.Contains(order, k) })
	iWant := slices.DeleteFunc(slices.Clone(order), func(k string) bool { return !slices.Contains(now, k) })
	if slices.Equal(now, iWant) {
		return
	}
	turn := int64(0)
	for _, k := range iWant {
		turn = max(turn, d.Peers[k].TurnOf) + 1
		d.Peers[k].TurnOf = turn
	}
}

// Unir junta el grupo desde el que se vincula (ini) y el que recibe (rec) en uno
// solo. quien es el que da Manda; si no es de rec, valen los ajustes de ini. Es una
// función pura: la ejecuta un lado y el otro guarda el resultado.
func Join(ini, collected *Doc, startKey, receiveKey, id string, when int64, who string) (*Doc, Previous) {
	ini, collected = ini.Clone(), collected.Clone()
	// Si uno salió y el otro aún no lo sabe, vuelve a entrar como nuevo.
	collected.Remove(whoStays(collected, receiveKey, startKey), Output, false)
	ini.Remove(whoStays(ini, startKey, receiveKey), Output, false)
	mStart, mRec := ini.Members(startKey), collected.Members(receiveKey)
	return join(ini, collected, mStart, mRec, startKey, receiveKey, id, when, collected.Member(receiveKey, who) != nil && ini.Member(startKey, who) == nil)
}

func join(ini, collected *Doc, mStart, mRec []*Peer, startKey, receiveKey, id string, when int64, sendReceive bool) (*Doc, Previous) {
	leads, enters, mLeads, mJoins, kLeads := ini, collected, mStart, mRec, startKey
	if sendReceive {
		leads, enters, mLeads, mJoins, kLeads = collected, ini, mRec, mStart, receiveKey
	}
	orderLeading, orderJoining := keys(mLeads), keys(mJoins)
	side := keys(mRec)
	namesLeading, namesJoining := leads.Names(orderLeading[0]), enters.Names(orderJoining[0])

	// Un equipo reinstalado tiene otra clave, pero es el mismo en Tailscale: sustituye
	// al anterior con su nombre y su sitio (R-15). El que habla ahora es el bueno.
	replaces := map[string]string{} // vieja → nueva
	oldOnes := func(alive string, d *Doc, ownFiles []string, others *Doc) {
		n := d.Peers[alive].Card.V.PeerNode
		for _, k := range ownFiles {
			if e := others.Peers[k]; n != "" && k != alive && k != startKey && k != receiveKey && e.Card.V.PeerNode == n {
				replaces[k] = alive
			}
		}
	}
	oldOnes(startKey, ini, keys(mRec), collected)
	oldOnes(receiveKey, collected, keys(mStart), ini)
	oldOnes(startKey, ini, keys(mStart), ini)
	oldOnes(receiveKey, collected, keys(mRec), collected)

	d := leads.Clone()
	d.Merge(enters)

	// Lo que se confirma cuenta como cambio nuevo donde lo del otro lado habría ganado.
	remainAs(&d.Order, leads.Order, enters.Order, kLeads)
	remainAs(&d.Mode, leads.Mode, enters.Mode, kLeads)
	remainAs(&d.Pause, leads.Pause, enters.Pause, kLeads)
	remainAs(&d.ConfirmedAt, leads.ConfirmedAt, enters.ConfirmedAt, kLeads)
	d.unconfirmed(orderJoining, kLeads)
	for k, v := range leads.Settings {
		x := d.Settings[k]
		remainAs(&x, v, enters.Settings[k], kLeads)
		d.Settings[k] = x
	}
	joinColours(d, leads, enters, kLeads)
	// Uno que estuvo antes pudo dejar su sitio en el orden: si vuelve, va detrás.
	if o := slices.DeleteFunc(slices.Clone(d.Order.V), func(k string) bool {
		return slices.Contains(orderJoining, k) && !slices.Contains(orderLeading, k)
	}); len(o) != len(d.Order.V) {
		d.Order.putInto(o, kLeads)
	}

	// Los dos que se vinculan están, aunque antes los echaran. Los demás, no: si uno de
	// los lados desvinculó a alguien del otro, la baja gana (R-17).
	revives := map[string]bool{}
	for _, k := range []string{startKey, receiveKey} {
		if e := d.Peers[k]; !e.Is() {
			e.Joined, e.Reason, e.Delete = e.Removal+1, "", false
			revives[k] = true
		}
	}
	for _, u := range slices.Collect(maps.Values(d.Unions)) {
		if u.Undone || !revives[u.De] && !revives[u.A] {
			continue
		}
		// Solo las uniones del lado en el que el equipo seguía vivo: las de donde lo
		// echaron se quedan atrás.
		ownOne := func(l *Doc, ks []string) bool {
			v := l.Unions[u.key()]
			return v != nil && !v.Undone && slices.Contains(ks, u.De) && slices.Contains(ks, u.A) &&
				l.Peers[u.De].Joined == u.JoinFrom && l.Peers[u.A].Joined == u.JoinTo
		}
		if !ownOne(leads, orderLeading) && !ownOne(enters, orderJoining) {
			continue
		}
		c := *u
		for c.Copy++; d.Unions[c.key()] != nil; c.Copy++ {
		}
		c.JoinFrom, c.JoinTo = d.Peers[u.De].Joined, d.Peers[u.A].Joined
		d.Unions[c.key()] = &c
	}

	turn := int64(0)
	for _, k := range orderLeading {
		turn = max(turn, d.Peers[k].TurnOf)
	}
	for _, k := range orderJoining {
		if !slices.Contains(orderLeading, k) {
			turn = max(turn, d.Peers[k].TurnOf) + 1 // sube siempre: al juntar copias gana el mayor
			d.Peers[k].TurnOf = turn
		}
	}

	u := &Union{ID: id, De: startKey, A: receiveKey, JoinFrom: d.Peers[startKey].Joined, JoinTo: d.Peers[receiveKey].Joined,
		Joining: orderJoining, Side: side, When: when}
	d.Unions[u.key()] = u

	// El que entra con un nombre ya usado lleva un número.
	p := Previous{SettingsOf: namesLeading[kLeads], Changes: map[string]string{}}
	used := map[string]bool{}
	for _, k := range orderLeading {
		if replaces[k] == "" {
			used[strings.ToLower(namesLeading[k])] = true
		}
	}
	for oldOne, newer := range replaces {
		v := d.Peers[oldOne]
		name := namesLeading[oldOne]
		if name == "" {
			name = namesJoining[oldOne]
		}
		d.Peers[newer].Name.putInto(name, kLeads)
		d.Peers[newer].TurnOf = v.TurnOf
		used[strings.ToLower(name)] = true
		if i := slices.Index(d.Order.V, oldOne); i >= 0 {
			o := slices.DeleteFunc(slices.Clone(d.Order.V), func(k string) bool { return k == newer })
			o[slices.Index(o, oldOne)] = newer
			d.Order.putInto(o, kLeads)
		}
		d.Remove(oldOne, Reinstalled, false)
	}
	for _, k := range orderJoining {
		if slices.Contains(orderLeading, k) || replaces[k] != "" || isValue(replaces, k) {
			continue
		}
		n := freePort(namesJoining[k], used)
		if n != d.Peers[k].Name.V {
			if n != namesJoining[k] {
				p.Changes[namesJoining[k]] = n
			}
			d.Peers[k].Name.putInto(n, kLeads)
		}
		used[strings.ToLower(n)] = true
	}

	names := d.Names(startKey)
	for _, e := range d.Members(startKey) {
		p.Peers, p.keys = append(p.Peers, names[e.Key]), append(p.keys, e.Key)
		if slices.Contains(orderJoining, e.Key) {
			p.Joining = append(p.Joining, names[e.Key])
		}
	}
	for i, ks := range [][]string{orderLeading, orderJoining} {
		for _, k := range ks {
			if n := []map[string]string{namesLeading, namesJoining}[i][k]; names[k] == "" && replaces[k] == "" && !slices.Contains(p.Away, n) {
				p.Away = append(p.Away, n)
			}
		}
	}
	return d, p
}

func whoStays(d *Doc, yo, key string) string {
	if d.Member(yo, key) != nil {
		return key
	}
	return ""
}

func isValue(m map[string]string, v string) bool {
	for _, x := range m {
		if x == v {
			return true
		}
	}
	return false
}

func keys(es []*Peer) []string {
	r := make([]string, len(es))
	for i, e := range es {
		r[i] = e.Key
	}
	return r
}

// quedar deja el valor del que manda. Solo sube su contador si el del otro lado le
// habría ganado: así no pisa un cambio hecho a la vez en su propio grupo.
func remainAs[T any](d *Datum[T], leads, enters Datum[T], de string) {
	*d = leads
	if enters.M.wins(leads.M) || enters.M == leads.M && text(enters.V) != text(leads.V) {
		d.M = Mark{enters.M.N + 1, de}
	}
}
