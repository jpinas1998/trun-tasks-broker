package group

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// adoptar hace lo que Gestor.adoptar.
func adoptar(mio, own *Doc) *Doc { d := own.Clone(); d.Merge(mio); return d }

type eq struct {
	d       *Doc
	before  map[string]Before
	desp    map[string]bool
	last    *Doc
	apagado bool
}

type mundo struct {
	limpia limpia
	e      map[string]*eq
	n      int
	log    []string
}

func (m *mundo) recuperar(k string) {
	e := m.e[k]
	for _, u := range e.d.Unions {
		if a, ok := e.before[u.ID]; ok && u.Undone {
			e.d.Recover(k, a)
			delete(e.before, u.ID)
		}
	}
}

func (m *mundo) adopta(k string, own *Doc) {
	e := m.e[k]
	for id, u := range own.Unions {
		if e.d.Unions[id] == nil && !u.Undone && slices.Contains(u.Joining, k) {
			e.before[u.ID] = e.d.Snapshot()
		}
	}
	e.d = adoptar(e.d, own)
	for _, x := range e.d.Members(k) {
		delete(e.desp, x.Key)
	}
}

func (m *mundo) only(k string, baja int64) {
	e := m.e[k]
	e.d = e.d.Drain(k)
	x := e.d.Peers[k]
	x.Removal = max(x.Joined, baja)
	e.before = map[string]Before{}
}

func (m *mundo) quitado(k, por string, r Rejection) {
	e := m.e[k]
	if e.d.Member(k, por) == nil || r.Removal < e.d.Peers[k].Joined {
		return
	}
	m.only(k, r.Removal)
}

// adios: b le dice a k que ha salido del grupo, y lo que sabía de él.
func (m *mundo) adios(k, b string) {
	e := m.e[k]
	if e.d.Member(k, b) == nil {
		return
	}
	if u := m.e[b].last; u != nil && u.Member(k, b) != nil {
		m.adopta(k, u.Clone())
	}
	e.d.Remove(b, Output, false)
	m.recuperar(k)
}

func (m *mundo) recibe(k, por string, own *Doc) {
	if mio := own.Peers[k]; mio != nil && !mio.Is() && mio.Removal >= m.e[k].d.Peers[k].Joined {
		m.quitado(k, por, Rejection{Removal: mio.Removal})
		return
	}
	if m.e[k].d.Same(own) {
		return
	}
	m.adopta(k, own)
	m.e[k].d.SplitColours(k)
	m.recuperar(k)
}

func (m *mundo) rechaza(a, b string) bool { // a llama a b, que ya no lo tiene
	eb := m.e[b]
	var r Rejection
	ok := false
	if eb.desp[a] {
		r, ok = Rejection{Reason: Output}, true
		delete(eb.desp, a)
	} else {
		r, ok = eb.d.Why(b, a)
	}
	if !ok {
		return false
	}
	ea := m.e[a]
	switch r.Reason {
	case Output:
		m.adios(a, b)
	case Undone:
		for _, u := range r.Unions {
			ea.d.Undo(u)
		}
	default:
		m.quitado(a, b, r)
	}
	m.recuperar(a)
	return true
}

func (m *mundo) llama(a, b string) {
	ea, eb := m.e[a], m.e[b]
	if ea.apagado || eb.apagado || ea.d.Member(a, b) == nil && !ea.desp[b] {
		return
	}
	if ea.desp[b] && ea.d.Member(a, b) == nil {
		m.adios(b, a)
		delete(ea.desp, b)
		return
	}
	if eb.d.Member(b, a) == nil {
		m.rechaza(a, b)
		return
	}
	// Los dos mandan su documento al conectar, a la vez.
	da, db := ea.d.Clone(), eb.d.Clone()
	m.recibe(a, b, db)
	m.recibe(b, a, da)
}

func (m *mundo) foto() string {
	var b strings.Builder
	for _, k := range m.claves() {
		fmt.Fprintf(&b, "%s: %v apagado=%v cpu=%v orden=%v\n", k, claves(m.e[k].d.Members(k)), m.e[k].apagado, m.e[k].d.Settings["admision.cpu"], m.e[k].d.Order)
	}
	return b.String()
}

func (m *mundo) claves() []string {
	var ks []string
	for k := range m.e {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}

// limpia comprueba que nadie borre por una bajada que no se confirmó para él: lleva la
// cuenta, en la ficha, de cada vez que un equipo empieza de nuevo, y de lo que ve quien confirma.
type limpia struct {
	n      int64
	vistos []visto
}

type visto struct {
	dato  Datum[string]
	vidas map[string]string
}

func (l *limpia) empieza(d *Doc, k string) {
	l.n++
	e := d.Peers[k]
	e.Card.V.System, e.Card.M = fmt.Sprint(l.n), Mark{l.n, k}
}

func (l *limpia) confirma(d *Doc, yo string) {
	v := visto{d.Settings["dias"], map[string]string{}}
	for _, x := range d.Members(yo) {
		v.vidas[x.Key] = x.Card.V.System
	}
	l.vistos = append(l.vistos, v)
	d.Confirm(yo, map[string]string{"dias": v.dato.V})
}

func (l *limpia) mal(d *Doc, k string) bool {
	return d.Confirmed(k, "dias") != "" && !slices.ContainsFunc(l.vistos, func(v visto) bool {
		return v.dato == d.Settings["dias"] && v.vidas[k] == d.Peers[k].Card.V.System
	})
}

// pierde: a k se le estropea grupo.json y empieza otra vez, con otros días.
func (m *mundo) pierde(k, dias string) {
	d := only(k)
	m.limpia.empieza(d, k)
	d.Peers[k].Born = m.limpia.n
	d.Settings["dias"] = Datum[string]{V: dias}
	m.e[k] = &eq{d: d, before: map[string]Before{}, desp: map[string]bool{}, apagado: m.e[k].apagado}
}

// Historias al azar en las que se bajan días, se confirma, y hay quien sale, vuelve o pierde
// su grupo.json: nadie borra sin que se confirmara para él, tal como estaba (0004, R-25).
func TestAzarLimpieza(t *testing.T) {
	n := int64(6000)
	if s := os.Getenv("TRUN_AZAR"); s != "" {
		n, _ = strconv.ParseInt(s, 10, 64)
	}
	valen := 0
	for s := range n {
		r := rand.New(rand.NewSource(s))
		m, ks, dias := &mundo{e: map[string]*eq{}}, []string{"a", "b", "c", "d"}, []string{"3", "7", "90"}
		for _, k := range ks {
			m.e[k] = &eq{}
			m.pierde(k, "7")
		}
		for range 30 {
			a, b := ks[r.Intn(4)], ks[r.Intn(4)]
			ea, eb := m.e[a], m.e[b]
			what := ""
			switch r.Intn(12) {
			case 0, 1, 2:
				if a == b || ea.apagado || eb.apagado || ea.d.Member(a, b) != nil {
					continue
				}
				m.n++
				what = "vincula " + a + "→" + b
				id := fmt.Sprintf("u%d", m.n)
				u, _ := Join(ea.d, eb.d, a, b, id, int64(m.n), Leads([]Candidate{{a, ea.d}, {b, eb.d}}, fab))
				if es := u.Unions[id+"/0"].Joining; len(es) == 1 { // entra ahora, aunque estuviera antes
					m.limpia.empieza(u, es[0])
				}
				m.adopta(a, u)
				m.adopta(b, u)
			case 3:
				ea.apagado = !ea.apagado
				what = fmt.Sprintf("%s apagado=%v", a, ea.apagado)
			case 4:
				v := dias[r.Intn(3)]
				what = a + " pone " + v
				ea.d.Adjust(a, "dias", v)
			case 5, 6:
				what = a + " confirma " + ea.d.Settings["dias"].V
				m.limpia.confirma(ea.d, a)
			case 7:
				v := dias[r.Intn(3)]
				what = a + " pierde su grupo y guarda " + v
				m.pierde(a, v)
			case 8:
				if a == b || ea.d.Member(a, b) == nil {
					continue
				}
				what = a + " quita " + b
				ea.d.Remove(b, Unlinked, false)
			case 9:
				for id, u := range ea.d.Unions {
					if m.n > 0 && !u.Undone && slices.Contains(u.Side, a) && u.When == int64(m.n) {
						what = a + " deshace " + id
						ea.d.Undo(id)
						m.recuperar(a)
						break
					}
				}
			default:
				if a != b {
					what = a + " habla con " + b
					m.llama(a, b)
				}
			}
			m.log = append(m.log, what)
			for _, k := range ks {
				if d := m.e[k].d; m.limpia.mal(d, k) {
					t.Fatalf("semilla %d: %s borraría con %s días sin que se confirmara para él\n%s", s, k, d.Settings["dias"].V, strings.Join(m.log, "\n"))
				} else if d.Confirmed(k, "dias") != "" {
					valen++
				}
			}
		}
	}
	if valen == 0 {
		t.Error("nunca valió ninguna confirmación: no se ha probado nada")
	}
}

func correr(seed int64, distintos bool) (string, []string) {
	r := rand.New(rand.NewSource(seed))
	m := &mundo{e: map[string]*eq{}}
	ks := []string{"a", "b", "c", "d", "e"}
	for i, k := range ks {
		d := only(k)
		if distintos && i%2 == 0 {
			d.Settings["admision.cpu"] = Datum[string]{V: "[" + fmt.Sprint(50+i) + ",40]"}
		}
		m.e[k] = &eq{d: d, before: map[string]Before{}, desp: map[string]bool{}}
	}
	fuera := map[string]bool{} // echados y no vueltos a vincular desde entonces
	for range 4 + r.Intn(14) {
		a, b := ks[r.Intn(5)], ks[r.Intn(5)]
		ea, eb := m.e[a], m.e[b]
		switch r.Intn(9) {
		case 0, 1:
			if a == b || ea.apagado || eb.apagado || ea.d.Member(a, b) != nil {
				continue
			}
			m.n++
			id := fmt.Sprintf("u%d", m.n)
			m.log = append(m.log, "vincula "+a+"→"+b+" "+id)
			for _, x := range append(claves(ea.d.Members(a)), claves(eb.d.Members(b))...) {
				delete(fuera, x)
			}
			u, _ := Join(ea.d, eb.d, a, b, id, int64(m.n), Leads([]Candidate{{a, ea.d}, {b, eb.d}}, fab))
			m.adopta(a, u)
			m.adopta(b, u)
		case 2:
			if a == b || ea.d.Member(a, b) == nil || ea.apagado {
				continue
			}
			m.log = append(m.log, a+" quita "+b)
			ea.d.Remove(b, Unlinked, false)
			fuera[b] = true
		case 3:
			ea.apagado = !ea.apagado
			m.log = append(m.log, fmt.Sprintf("%s apagado=%v", a, ea.apagado))
		case 4:
			if ms := claves(ea.d.Members(a)); len(ms) > 1 {
				r.Shuffle(len(ms), func(i, j int) { ms[i], ms[j] = ms[j], ms[i] })
				m.log = append(m.log, a+" ordena")
				ea.d.Sort(a, ms)
			}
		case 5:
			if len(ea.d.Members(a)) > 1 {
				m.log = append(m.log, a+" sale")
				for _, x := range ea.d.Members(a) {
					if x.Key != a {
						ea.desp[x.Key] = true
					}
				}
				ea.last = ea.d.Clone()
				m.only(a, 0)
			}
		case 6:
			for _, id := range slices.Sorted(func(y func(string) bool) {
				for _, u := range ea.d.Unions {
					if !u.Undone && slices.Contains(u.Side, a) && !y(u.ID) {
						return
					}
				}
			}) {
				m.log = append(m.log, a+" deshace "+id)
				ea.d.Undo(id)
				m.recuperar(a)
				break
			}
		default:
			for range 1 + r.Intn(3) {
				x, y := ks[r.Intn(5)], ks[r.Intn(5)]
				if x != y {
					m.llama(x, y)
				}
			}
			m.log = append(m.log, "hablan algunos")
		}
	}
	for _, e := range m.e {
		e.apagado = false
	}
	m.log = append(m.log, "-- todos encendidos\n"+m.foto())
	for range 40 {
		for _, a := range ks {
			for _, b := range ks {
				if a != b {
					m.llama(a, b)
				}
			}
		}
	}
	for _, a := range ks {
		for _, x := range m.e[a].d.Members(a) {
			b := x.Key
			if a == b {
				continue
			}
			if m.e[b].d.Member(b, a) == nil {
				q, ok := m.e[b].d.Why(b, a)
				tipo := "desconocida"
				if ok {
					tipo = fmt.Sprintf("rechazada-%s", q.Reason)
				}
				return fmt.Sprintf("asim-%s: %s ve a %s y no al revés %+v alta de %s en sí mismo %d\n%s", tipo, a, b, q, a, m.e[a].d.Peers[a].Joined, m.foto()), m.log
			}
			if !m.e[a].d.Same(m.e[b].d) {
				ja, _ := json.Marshal(m.e[a].d)
				jb, _ := json.Marshal(m.e[b].d)
				i := 0
				for i < min(len(ja), len(jb)) && ja[i] == jb[i] {
					i++
				}
				de := max(0, i-200)
				what := "otro"
				if q := m.e[b].d.Clone(); true {
					q.Settings = m.e[a].d.Settings
					if q.Same(m.e[a].d) {
						what = "ajustes"
					}
					q = m.e[b].d.Clone()
					q.Order = m.e[a].d.Order
					if q.Same(m.e[a].d) {
						what = "orden"
					}
				}
				return fmt.Sprintf("noconv-%s: %s y %s\n%s\n%s\n%s", what, a, b, ja[de:min(len(ja), i+200)], jb[de:min(len(jb), i+200)], m.foto()), m.log
			}
			if fuera[b] && fuera[a] == false {
				return fmt.Sprintf("%s, echado, sigue con %s\n%s", b, a, m.foto()), m.log
			}
		}
	}
	return "", nil
}

// Historias al azar con cinco equipos: al hablar todos con todos, los que se ven tienen
// que acabar sabiendo lo mismo. Lo único que se admite es que uno no conozca al otro,
// porque quien los presentó dejó el grupo antes: entonces se dice (R-28).
func TestAzar(t *testing.T) {
	n := int64(600)
	if s := os.Getenv("TRUN_AZAR"); s != "" {
		n, _ = strconv.ParseInt(s, 10, 64)
	}
	for _, distintos := range []bool{false, true} {
		t.Run(fmt.Sprint("ajustes distintos ", distintos), func(t *testing.T) {
			t.Parallel()
			for s := range n {
				f, log := correr(s, distintos)
				if strings.HasPrefix(f, "noconv") || strings.HasPrefix(f, "asim") && !strings.HasPrefix(f, "asim-desconocida") && !strings.HasPrefix(f, "asim-rechazada-deshecha") {
					t.Fatalf("semilla %d: %s\n%s", s, f, strings.Join(log, "\n"))
				}
			}
		})
	}
}
