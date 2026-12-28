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
	claves     []string          // los de Equipos
	Changes    map[string]string `json:"cambios,omitempty"` // nombre repetido → el que tendrá
}

// cambiado: alguien tocó el orden, el modo o un ajuste.
func (d *Doc) cambiado(f Factory) bool {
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
		if c.Doc.cambiado(f) {
			return c.Key
		}
	}
	return cs[0].Key
}

// Previsto da el orden en el que se enseñaron los equipos antes del «sí».
func (p Previous) Expected() []string { return p.claves }

// Colocar pone en este orden a los equipos que nadie ha ordenado a mano: según quién
// acepte antes, entran en otro. El turno solo sube, así que al juntar copias no se pierde.
func (d *Doc) Place(yo string, orden []string) {
	now := slices.DeleteFunc(claves(d.Members(yo)), func(k string) bool { return !slices.Contains(orden, k) })
	quiero := slices.DeleteFunc(slices.Clone(orden), func(k string) bool { return !slices.Contains(now, k) })
	if slices.Equal(now, quiero) {
		return
	}
	turno := int64(0)
	for _, k := range quiero {
		turno = max(turno, d.Peers[k].TurnOf) + 1
		d.Peers[k].TurnOf = turno
	}
}

// Unir junta el grupo desde el que se vincula (ini) y el que recibe (rec) en uno
// solo. quien es el que da Manda; si no es de rec, valen los ajustes de ini. Es una
// función pura: la ejecuta un lado y el otro guarda el resultado.
func Join(ini, rec *Doc, claveIni, claveRec, id string, cuando int64, quien string) (*Doc, Previous) {
	ini, rec = ini.Clone(), rec.Clone()
	// Si uno salió y el otro aún no lo sabe, vuelve a entrar como nuevo.
	rec.Remove(quienSiga(rec, claveRec, claveIni), Output, false)
	ini.Remove(quienSiga(ini, claveIni, claveRec), Output, false)
	mIni, mRec := ini.Members(claveIni), rec.Members(claveRec)
	return unir(ini, rec, mIni, mRec, claveIni, claveRec, id, cuando, rec.Member(claveRec, quien) != nil && ini.Member(claveIni, quien) == nil)
}

func unir(ini, rec *Doc, mIni, mRec []*Peer, claveIni, claveRec, id string, cuando int64, mandaRec bool) (*Doc, Previous) {
	manda, entra, mManda, mEntra, kManda := ini, rec, mIni, mRec, claveIni
	if mandaRec {
		manda, entra, mManda, mEntra, kManda = rec, ini, mRec, mIni, claveRec
	}
	ordenManda, ordenEntra := claves(mManda), claves(mEntra)
	lado := claves(mRec)
	nombresManda, nombresEntra := manda.Names(ordenManda[0]), entra.Names(ordenEntra[0])

	// Un equipo reinstalado tiene otra clave, pero es el mismo en Tailscale: sustituye
	// al anterior con su nombre y su sitio (R-15). El que habla ahora es el bueno.
	sustituye := map[string]string{} // vieja → nueva
	viejas := func(vivo string, d *Doc, propios []string, others *Doc) {
		n := d.Peers[vivo].Card.V.PeerNode
		for _, k := range propios {
			if e := others.Peers[k]; n != "" && k != vivo && k != claveIni && k != claveRec && e.Card.V.PeerNode == n {
				sustituye[k] = vivo
			}
		}
	}
	viejas(claveIni, ini, claves(mRec), rec)
	viejas(claveRec, rec, claves(mIni), ini)
	viejas(claveIni, ini, claves(mIni), ini)
	viejas(claveRec, rec, claves(mRec), rec)

	d := manda.Clone()
	d.Merge(entra)

	// Lo que se confirma cuenta como cambio nuevo donde lo del otro lado habría ganado.
	quedar(&d.Order, manda.Order, entra.Order, kManda)
	quedar(&d.Mode, manda.Mode, entra.Mode, kManda)
	quedar(&d.Pause, manda.Pause, entra.Pause, kManda)
	quedar(&d.ConfirmedAt, manda.ConfirmedAt, entra.ConfirmedAt, kManda)
	d.sinConfirmar(ordenEntra, kManda)
	for k, v := range manda.Settings {
		x := d.Settings[k]
		quedar(&x, v, entra.Settings[k], kManda)
		d.Settings[k] = x
	}
	unirColores(d, manda, entra, kManda)
	// Uno que estuvo antes pudo dejar su sitio en el orden: si vuelve, va detrás.
	if o := slices.DeleteFunc(slices.Clone(d.Order.V), func(k string) bool {
		return slices.Contains(ordenEntra, k) && !slices.Contains(ordenManda, k)
	}); len(o) != len(d.Order.V) {
		d.Order.poner(o, kManda)
	}

	// Los dos que se vinculan están, aunque antes los echaran. Los demás, no: si uno de
	// los lados desvinculó a alguien del otro, la baja gana (R-17).
	revive := map[string]bool{}
	for _, k := range []string{claveIni, claveRec} {
		if e := d.Peers[k]; !e.Is() {
			e.Joined, e.Reason, e.Delete = e.Removal+1, "", false
			revive[k] = true
		}
	}
	for _, u := range slices.Collect(maps.Values(d.Unions)) {
		if u.Undone || !revive[u.De] && !revive[u.A] {
			continue
		}
		// Solo las uniones del lado en el que el equipo seguía vivo: las de donde lo
		// echaron se quedan atrás.
		propia := func(l *Doc, ks []string) bool {
			v := l.Unions[u.key()]
			return v != nil && !v.Undone && slices.Contains(ks, u.De) && slices.Contains(ks, u.A) &&
				l.Peers[u.De].Joined == u.JoinFrom && l.Peers[u.A].Joined == u.JoinTo
		}
		if !propia(manda, ordenManda) && !propia(entra, ordenEntra) {
			continue
		}
		c := *u
		for c.Copy++; d.Unions[c.key()] != nil; c.Copy++ {
		}
		c.JoinFrom, c.JoinTo = d.Peers[u.De].Joined, d.Peers[u.A].Joined
		d.Unions[c.key()] = &c
	}

	turno := int64(0)
	for _, k := range ordenManda {
		turno = max(turno, d.Peers[k].TurnOf)
	}
	for _, k := range ordenEntra {
		if !slices.Contains(ordenManda, k) {
			turno = max(turno, d.Peers[k].TurnOf) + 1 // sube siempre: al juntar copias gana el mayor
			d.Peers[k].TurnOf = turno
		}
	}

	u := &Union{ID: id, De: claveIni, A: claveRec, JoinFrom: d.Peers[claveIni].Joined, JoinTo: d.Peers[claveRec].Joined,
		Joining: ordenEntra, Side: lado, When: cuando}
	d.Unions[u.key()] = u

	// El que entra con un nombre ya usado lleva un número.
	p := Previous{SettingsOf: nombresManda[kManda], Changes: map[string]string{}}
	used := map[string]bool{}
	for _, k := range ordenManda {
		if sustituye[k] == "" {
			used[strings.ToLower(nombresManda[k])] = true
		}
	}
	for vieja, nueva := range sustituye {
		v := d.Peers[vieja]
		nombre := nombresManda[vieja]
		if nombre == "" {
			nombre = nombresEntra[vieja]
		}
		d.Peers[nueva].Name.poner(nombre, kManda)
		d.Peers[nueva].TurnOf = v.TurnOf
		used[strings.ToLower(nombre)] = true
		if i := slices.Index(d.Order.V, vieja); i >= 0 {
			o := slices.DeleteFunc(slices.Clone(d.Order.V), func(k string) bool { return k == nueva })
			o[slices.Index(o, vieja)] = nueva
			d.Order.poner(o, kManda)
		}
		d.Remove(vieja, Reinstalled, false)
	}
	for _, k := range ordenEntra {
		if slices.Contains(ordenManda, k) || sustituye[k] != "" || esValor(sustituye, k) {
			continue
		}
		n := libre(nombresEntra[k], used)
		if n != d.Peers[k].Name.V {
			if n != nombresEntra[k] {
				p.Changes[nombresEntra[k]] = n
			}
			d.Peers[k].Name.poner(n, kManda)
		}
		used[strings.ToLower(n)] = true
	}

	nombres := d.Names(claveIni)
	for _, e := range d.Members(claveIni) {
		p.Peers, p.claves = append(p.Peers, nombres[e.Key]), append(p.claves, e.Key)
		if slices.Contains(ordenEntra, e.Key) {
			p.Joining = append(p.Joining, nombres[e.Key])
		}
	}
	for i, ks := range [][]string{ordenManda, ordenEntra} {
		for _, k := range ks {
			if n := []map[string]string{nombresManda, nombresEntra}[i][k]; nombres[k] == "" && sustituye[k] == "" && !slices.Contains(p.Away, n) {
				p.Away = append(p.Away, n)
			}
		}
	}
	return d, p
}

func quienSiga(d *Doc, yo, key string) string {
	if d.Member(yo, key) != nil {
		return key
	}
	return ""
}

func esValor(m map[string]string, v string) bool {
	for _, x := range m {
		if x == v {
			return true
		}
	}
	return false
}

func claves(es []*Peer) []string {
	r := make([]string, len(es))
	for i, e := range es {
		r[i] = e.Key
	}
	return r
}

// quedar deja el valor del que manda. Solo sube su contador si el del otro lado le
// habría ganado: así no pisa un cambio hecho a la vez en su propio grupo.
func quedar[T any](d *Datum[T], manda, entra Datum[T], de string) {
	*d = manda
	if entra.M.gana(manda.M) || entra.M == manda.M && texto(entra.V) != texto(manda.V) {
		d.M = Mark{entra.M.N + 1, de}
	}
}
