package grupo

import (
	"maps"
	"slices"
	"strings"
)

// Fabrica dice si un ajuste sigue como viene de fábrica.
type Fabrica map[string]string

// Previo es lo que se enseña antes del «sí» (R-9).
type Previo struct {
	Equipos   []string          `json:"equipos"`         // todos, en el orden que quedará
	Entran    []string          `json:"entran"`          // los que cambian de ajustes
	Fuera     []string          `json:"fuera,omitempty"` // los que un lado desvinculó y el otro aún tenía: no entran
	AjustesDe string            `json:"ajustes_de"`      // de quién son los que quedan
	claves    []string          // los de Equipos
	Cambios   map[string]string `json:"cambios,omitempty"` // nombre repetido → el que tendrá
}

// cambiado: alguien tocó el orden, el modo o un ajuste.
func (d *Doc) cambiado(f Fabrica) bool {
	if d.Orden.M.N > 0 && len(d.Orden.V) > 0 || d.Modo.V != EnOrden {
		return true
	}
	for k, v := range d.Ajustes {
		if x, ok := f[k]; ok && v.V != x {
			return true
		}
	}
	return false
}

// Candidato es un grupo que se va a unir, visto desde uno de sus equipos.
type Candidato struct {
	Clave string
	Doc   *Doc
}

// Manda decide de quién quedan el orden y los ajustes: del grupo que ya existe; si no lo
// hay, del equipo que haya cambiado algo; en la duda, del que vincula, que va el primero
// (D-13). Se decide para todos los elegidos a la vez: no depende de quién acepte antes.
func Manda(cs []Candidato, f Fabrica) string {
	for _, c := range cs {
		if len(c.Doc.Miembros(c.Clave)) > 1 {
			return c.Clave
		}
	}
	for _, c := range cs {
		if c.Doc.cambiado(f) {
			return c.Clave
		}
	}
	return cs[0].Clave
}

// Previsto da el orden en el que se enseñaron los equipos antes del «sí».
func (p Previo) Previsto() []string { return p.claves }

// Colocar pone en este orden a los equipos que nadie ha ordenado a mano: según quién
// acepte antes, entran en otro. El turno solo sube, así que al juntar copias no se pierde.
func (d *Doc) Colocar(yo string, orden []string) {
	ahora := slices.DeleteFunc(claves(d.Miembros(yo)), func(k string) bool { return !slices.Contains(orden, k) })
	quiero := slices.DeleteFunc(slices.Clone(orden), func(k string) bool { return !slices.Contains(ahora, k) })
	if slices.Equal(ahora, quiero) {
		return
	}
	turno := int64(0)
	for _, k := range quiero {
		turno = max(turno, d.Equipos[k].Turno) + 1
		d.Equipos[k].Turno = turno
	}
}

// Unir junta el grupo desde el que se vincula (ini) y el que recibe (rec) en uno
// solo. quien es el que da Manda; si no es de rec, valen los ajustes de ini. Es una
// función pura: la ejecuta un lado y el otro guarda el resultado.
func Unir(ini, rec *Doc, claveIni, claveRec, id string, cuando int64, quien string) (*Doc, Previo) {
	ini, rec = ini.Clonar(), rec.Clonar()
	// Si uno salió y el otro aún no lo sabe, vuelve a entrar como nuevo.
	rec.Quitar(quienSiga(rec, claveRec, claveIni), Salida, false)
	ini.Quitar(quienSiga(ini, claveIni, claveRec), Salida, false)
	mIni, mRec := ini.Miembros(claveIni), rec.Miembros(claveRec)
	return unir(ini, rec, mIni, mRec, claveIni, claveRec, id, cuando, rec.Miembro(claveRec, quien) != nil && ini.Miembro(claveIni, quien) == nil)
}

func unir(ini, rec *Doc, mIni, mRec []*Equipo, claveIni, claveRec, id string, cuando int64, mandaRec bool) (*Doc, Previo) {
	manda, entra, mManda, mEntra, kManda := ini, rec, mIni, mRec, claveIni
	if mandaRec {
		manda, entra, mManda, mEntra, kManda = rec, ini, mRec, mIni, claveRec
	}
	ordenManda, ordenEntra := claves(mManda), claves(mEntra)
	lado := claves(mRec)
	nombresManda, nombresEntra := manda.Nombres(ordenManda[0]), entra.Nombres(ordenEntra[0])

	// Un equipo reinstalado tiene otra clave, pero es el mismo en Tailscale: sustituye
	// al anterior con su nombre y su sitio (R-15). El que habla ahora es el bueno.
	sustituye := map[string]string{} // vieja → nueva
	viejas := func(vivo string, d *Doc, propios []string, otros *Doc) {
		n := d.Equipos[vivo].Ficha.V.Nodo
		for _, k := range propios {
			if e := otros.Equipos[k]; n != "" && k != vivo && k != claveIni && k != claveRec && e.Ficha.V.Nodo == n {
				sustituye[k] = vivo
			}
		}
	}
	viejas(claveIni, ini, claves(mRec), rec)
	viejas(claveRec, rec, claves(mIni), ini)
	viejas(claveIni, ini, claves(mIni), ini)
	viejas(claveRec, rec, claves(mRec), rec)

	d := manda.Clonar()
	d.Juntar(entra)

	// Lo que se confirma cuenta como cambio nuevo donde lo del otro lado habría ganado.
	quedar(&d.Orden, manda.Orden, entra.Orden, kManda)
	quedar(&d.Modo, manda.Modo, entra.Modo, kManda)
	quedar(&d.Pausa, manda.Pausa, entra.Pausa, kManda)
	quedar(&d.Confirmado, manda.Confirmado, entra.Confirmado, kManda)
	d.sinConfirmar(ordenEntra, kManda)
	for k, v := range manda.Ajustes {
		x := d.Ajustes[k]
		quedar(&x, v, entra.Ajustes[k], kManda)
		d.Ajustes[k] = x
	}
	unirColores(d, manda, entra, kManda)
	// Uno que estuvo antes pudo dejar su sitio en el orden: si vuelve, va detrás.
	if o := slices.DeleteFunc(slices.Clone(d.Orden.V), func(k string) bool {
		return slices.Contains(ordenEntra, k) && !slices.Contains(ordenManda, k)
	}); len(o) != len(d.Orden.V) {
		d.Orden.poner(o, kManda)
	}

	// Los dos que se vinculan están, aunque antes los echaran. Los demás, no: si uno de
	// los lados desvinculó a alguien del otro, la baja gana (R-17).
	revive := map[string]bool{}
	for _, k := range []string{claveIni, claveRec} {
		if e := d.Equipos[k]; !e.Esta() {
			e.Alta, e.Motivo, e.Borrar = e.Baja+1, "", false
			revive[k] = true
		}
	}
	for _, u := range slices.Collect(maps.Values(d.Uniones)) {
		if u.Deshecha || !revive[u.De] && !revive[u.A] {
			continue
		}
		// Solo las uniones del lado en el que el equipo seguía vivo: las de donde lo
		// echaron se quedan atrás.
		propia := func(l *Doc, ks []string) bool {
			v := l.Uniones[u.clave()]
			return v != nil && !v.Deshecha && slices.Contains(ks, u.De) && slices.Contains(ks, u.A) &&
				l.Equipos[u.De].Alta == u.AltaDe && l.Equipos[u.A].Alta == u.AltaA
		}
		if !propia(manda, ordenManda) && !propia(entra, ordenEntra) {
			continue
		}
		c := *u
		for c.Copia++; d.Uniones[c.clave()] != nil; c.Copia++ {
		}
		c.AltaDe, c.AltaA = d.Equipos[u.De].Alta, d.Equipos[u.A].Alta
		d.Uniones[c.clave()] = &c
	}

	turno := int64(0)
	for _, k := range ordenManda {
		turno = max(turno, d.Equipos[k].Turno)
	}
	for _, k := range ordenEntra {
		if !slices.Contains(ordenManda, k) {
			turno = max(turno, d.Equipos[k].Turno) + 1 // sube siempre: al juntar copias gana el mayor
			d.Equipos[k].Turno = turno
		}
	}

	u := &Union{ID: id, De: claveIni, A: claveRec, AltaDe: d.Equipos[claveIni].Alta, AltaA: d.Equipos[claveRec].Alta,
		Entran: ordenEntra, Lado: lado, Cuando: cuando}
	d.Uniones[u.clave()] = u

	// El que entra con un nombre ya usado lleva un número.
	p := Previo{AjustesDe: nombresManda[kManda], Cambios: map[string]string{}}
	usados := map[string]bool{}
	for _, k := range ordenManda {
		if sustituye[k] == "" {
			usados[strings.ToLower(nombresManda[k])] = true
		}
	}
	for vieja, nueva := range sustituye {
		v := d.Equipos[vieja]
		nombre := nombresManda[vieja]
		if nombre == "" {
			nombre = nombresEntra[vieja]
		}
		d.Equipos[nueva].Nombre.poner(nombre, kManda)
		d.Equipos[nueva].Turno = v.Turno
		usados[strings.ToLower(nombre)] = true
		if i := slices.Index(d.Orden.V, vieja); i >= 0 {
			o := slices.DeleteFunc(slices.Clone(d.Orden.V), func(k string) bool { return k == nueva })
			o[slices.Index(o, vieja)] = nueva
			d.Orden.poner(o, kManda)
		}
		d.Quitar(vieja, Reinstalado, false)
	}
	for _, k := range ordenEntra {
		if slices.Contains(ordenManda, k) || sustituye[k] != "" || esValor(sustituye, k) {
			continue
		}
		n := libre(nombresEntra[k], usados)
		if n != d.Equipos[k].Nombre.V {
			if n != nombresEntra[k] {
				p.Cambios[nombresEntra[k]] = n
			}
			d.Equipos[k].Nombre.poner(n, kManda)
		}
		usados[strings.ToLower(n)] = true
	}

	nombres := d.Nombres(claveIni)
	for _, e := range d.Miembros(claveIni) {
		p.Equipos, p.claves = append(p.Equipos, nombres[e.Clave]), append(p.claves, e.Clave)
		if slices.Contains(ordenEntra, e.Clave) {
			p.Entran = append(p.Entran, nombres[e.Clave])
		}
	}
	for i, ks := range [][]string{ordenManda, ordenEntra} {
		for _, k := range ks {
			if n := []map[string]string{nombresManda, nombresEntra}[i][k]; nombres[k] == "" && sustituye[k] == "" && !slices.Contains(p.Fuera, n) {
				p.Fuera = append(p.Fuera, n)
			}
		}
	}
	return d, p
}

func quienSiga(d *Doc, yo, clave string) string {
	if d.Miembro(yo, clave) != nil {
		return clave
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

func claves(es []*Equipo) []string {
	r := make([]string, len(es))
	for i, e := range es {
		r[i] = e.Clave
	}
	return r
}

// quedar deja el valor del que manda. Solo sube su contador si el del otro lado le
// habría ganado: así no pisa un cambio hecho a la vez en su propio grupo.
func quedar[T any](d *Dato[T], manda, entra Dato[T], de string) {
	*d = manda
	if entra.M.gana(manda.M) || entra.M == manda.M && texto(entra.V) != texto(manda.V) {
		d.M = Marca{entra.M.N + 1, de}
	}
}
