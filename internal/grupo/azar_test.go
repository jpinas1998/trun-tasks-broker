package grupo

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
func adoptar(mio, suyo *Doc) *Doc { d := suyo.Clonar(); d.Juntar(mio); return d }

type eq struct {
	d       *Doc
	antes   map[string]Antes
	desp    map[string]bool
	ultimo  *Doc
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
	for _, u := range e.d.Uniones {
		if a, ok := e.antes[u.ID]; ok && u.Deshecha {
			e.d.Recuperar(k, a)
			delete(e.antes, u.ID)
		}
	}
}

func (m *mundo) adopta(k string, suyo *Doc) {
	e := m.e[k]
	for id, u := range suyo.Uniones {
		if e.d.Uniones[id] == nil && !u.Deshecha && slices.Contains(u.Entran, k) {
			e.antes[u.ID] = e.d.Foto()
		}
	}
	e.d = adoptar(e.d, suyo)
	for _, x := range e.d.Miembros(k) {
		delete(e.desp, x.Clave)
	}
}

func (m *mundo) solo(k string, baja int64) {
	e := m.e[k]
	e.d = e.d.Vaciar(k)
	x := e.d.Equipos[k]
	x.Baja = max(x.Alta, baja)
	e.antes = map[string]Antes{}
}

func (m *mundo) quitado(k, por string, r Rechazo) {
	e := m.e[k]
	if e.d.Miembro(k, por) == nil || r.Baja < e.d.Equipos[k].Alta {
		return
	}
	m.solo(k, r.Baja)
}

// adios: b le dice a k que ha salido del grupo, y lo que sabía de él.
func (m *mundo) adios(k, b string) {
	e := m.e[k]
	if e.d.Miembro(k, b) == nil {
		return
	}
	if u := m.e[b].ultimo; u != nil && u.Miembro(k, b) != nil {
		m.adopta(k, u.Clonar())
	}
	e.d.Quitar(b, Salida, false)
	m.recuperar(k)
}

func (m *mundo) recibe(k, por string, suyo *Doc) {
	if mio := suyo.Equipos[k]; mio != nil && !mio.Esta() && mio.Baja >= m.e[k].d.Equipos[k].Alta {
		m.quitado(k, por, Rechazo{Baja: mio.Baja})
		return
	}
	if m.e[k].d.Igual(suyo) {
		return
	}
	m.adopta(k, suyo)
	m.e[k].d.SepararColores(k)
	m.recuperar(k)
}

func (m *mundo) rechaza(a, b string) bool { // a llama a b, que ya no lo tiene
	eb := m.e[b]
	var r Rechazo
	ok := false
	if eb.desp[a] {
		r, ok = Rechazo{Motivo: Salida}, true
		delete(eb.desp, a)
	} else {
		r, ok = eb.d.PorQue(b, a)
	}
	if !ok {
		return false
	}
	ea := m.e[a]
	switch r.Motivo {
	case Salida:
		m.adios(a, b)
	case Deshecha:
		for _, u := range r.Uniones {
			ea.d.Deshacer(u)
		}
	default:
		m.quitado(a, b, r)
	}
	m.recuperar(a)
	return true
}

func (m *mundo) llama(a, b string) {
	ea, eb := m.e[a], m.e[b]
	if ea.apagado || eb.apagado || ea.d.Miembro(a, b) == nil && !ea.desp[b] {
		return
	}
	if ea.desp[b] && ea.d.Miembro(a, b) == nil {
		m.adios(b, a)
		delete(ea.desp, b)
		return
	}
	if eb.d.Miembro(b, a) == nil {
		m.rechaza(a, b)
		return
	}
	// Los dos mandan su documento al conectar, a la vez.
	da, db := ea.d.Clonar(), eb.d.Clonar()
	m.recibe(a, b, db)
	m.recibe(b, a, da)
}

func (m *mundo) foto() string {
	var b strings.Builder
	for _, k := range m.claves() {
		fmt.Fprintf(&b, "%s: %v apagado=%v cpu=%v orden=%v\n", k, claves(m.e[k].d.Miembros(k)), m.e[k].apagado, m.e[k].d.Ajustes["admision.cpu"], m.e[k].d.Orden)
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
	dato  Dato[string]
	vidas map[string]string
}

func (l *limpia) empieza(d *Doc, k string) {
	l.n++
	e := d.Equipos[k]
	e.Ficha.V.Sistema, e.Ficha.M = fmt.Sprint(l.n), Marca{l.n, k}
}

func (l *limpia) confirma(d *Doc, yo string) {
	v := visto{d.Ajustes["dias"], map[string]string{}}
	for _, x := range d.Miembros(yo) {
		v.vidas[x.Clave] = x.Ficha.V.Sistema
	}
	l.vistos = append(l.vistos, v)
	d.Confirmar(yo, map[string]string{"dias": v.dato.V})
}

func (l *limpia) mal(d *Doc, k string) bool {
	return d.Confirmada(k, "dias") != "" && !slices.ContainsFunc(l.vistos, func(v visto) bool {
		return v.dato == d.Ajustes["dias"] && v.vidas[k] == d.Equipos[k].Ficha.V.Sistema
	})
}

// pierde: a k se le estropea grupo.json y empieza otra vez, con otros días.
func (m *mundo) pierde(k, dias string) {
	d := solo(k)
	m.limpia.empieza(d, k)
	d.Equipos[k].Nace = m.limpia.n
	d.Ajustes["dias"] = Dato[string]{V: dias}
	m.e[k] = &eq{d: d, antes: map[string]Antes{}, desp: map[string]bool{}, apagado: m.e[k].apagado}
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
			que := ""
			switch r.Intn(12) {
			case 0, 1, 2:
				if a == b || ea.apagado || eb.apagado || ea.d.Miembro(a, b) != nil {
					continue
				}
				m.n++
				que = "vincula " + a + "→" + b
				id := fmt.Sprintf("u%d", m.n)
				u, _ := Unir(ea.d, eb.d, a, b, id, int64(m.n), Manda([]Candidato{{a, ea.d}, {b, eb.d}}, fab))
				if es := u.Uniones[id+"/0"].Entran; len(es) == 1 { // entra ahora, aunque estuviera antes
					m.limpia.empieza(u, es[0])
				}
				m.adopta(a, u)
				m.adopta(b, u)
			case 3:
				ea.apagado = !ea.apagado
				que = fmt.Sprintf("%s apagado=%v", a, ea.apagado)
			case 4:
				v := dias[r.Intn(3)]
				que = a + " pone " + v
				ea.d.Ajustar(a, "dias", v)
			case 5, 6:
				que = a + " confirma " + ea.d.Ajustes["dias"].V
				m.limpia.confirma(ea.d, a)
			case 7:
				v := dias[r.Intn(3)]
				que = a + " pierde su grupo y guarda " + v
				m.pierde(a, v)
			case 8:
				if a == b || ea.d.Miembro(a, b) == nil {
					continue
				}
				que = a + " quita " + b
				ea.d.Quitar(b, Desvinculado, false)
			case 9:
				for id, u := range ea.d.Uniones {
					if m.n > 0 && !u.Deshecha && slices.Contains(u.Lado, a) && u.Cuando == int64(m.n) {
						que = a + " deshace " + id
						ea.d.Deshacer(id)
						m.recuperar(a)
						break
					}
				}
			default:
				if a != b {
					que = a + " habla con " + b
					m.llama(a, b)
				}
			}
			m.log = append(m.log, que)
			for _, k := range ks {
				if d := m.e[k].d; m.limpia.mal(d, k) {
					t.Fatalf("semilla %d: %s borraría con %s días sin que se confirmara para él\n%s", s, k, d.Ajustes["dias"].V, strings.Join(m.log, "\n"))
				} else if d.Confirmada(k, "dias") != "" {
					valen++
				}
			}
		}
	}
	if valen == 0 {
		t.Error("nunca valió ninguna confirmación: no se ha probado nada")
	}
}

func correr(semilla int64, distintos bool) (string, []string) {
	r := rand.New(rand.NewSource(semilla))
	m := &mundo{e: map[string]*eq{}}
	ks := []string{"a", "b", "c", "d", "e"}
	for i, k := range ks {
		d := solo(k)
		if distintos && i%2 == 0 {
			d.Ajustes["admision.cpu"] = Dato[string]{V: "[" + fmt.Sprint(50+i) + ",40]"}
		}
		m.e[k] = &eq{d: d, antes: map[string]Antes{}, desp: map[string]bool{}}
	}
	fuera := map[string]bool{} // echados y no vueltos a vincular desde entonces
	for range 4 + r.Intn(14) {
		a, b := ks[r.Intn(5)], ks[r.Intn(5)]
		ea, eb := m.e[a], m.e[b]
		switch r.Intn(9) {
		case 0, 1:
			if a == b || ea.apagado || eb.apagado || ea.d.Miembro(a, b) != nil {
				continue
			}
			m.n++
			id := fmt.Sprintf("u%d", m.n)
			m.log = append(m.log, "vincula "+a+"→"+b+" "+id)
			for _, x := range append(claves(ea.d.Miembros(a)), claves(eb.d.Miembros(b))...) {
				delete(fuera, x)
			}
			u, _ := Unir(ea.d, eb.d, a, b, id, int64(m.n), Manda([]Candidato{{a, ea.d}, {b, eb.d}}, fab))
			m.adopta(a, u)
			m.adopta(b, u)
		case 2:
			if a == b || ea.d.Miembro(a, b) == nil || ea.apagado {
				continue
			}
			m.log = append(m.log, a+" quita "+b)
			ea.d.Quitar(b, Desvinculado, false)
			fuera[b] = true
		case 3:
			ea.apagado = !ea.apagado
			m.log = append(m.log, fmt.Sprintf("%s apagado=%v", a, ea.apagado))
		case 4:
			if ms := claves(ea.d.Miembros(a)); len(ms) > 1 {
				r.Shuffle(len(ms), func(i, j int) { ms[i], ms[j] = ms[j], ms[i] })
				m.log = append(m.log, a+" ordena")
				ea.d.Ordenar(a, ms)
			}
		case 5:
			if len(ea.d.Miembros(a)) > 1 {
				m.log = append(m.log, a+" sale")
				for _, x := range ea.d.Miembros(a) {
					if x.Clave != a {
						ea.desp[x.Clave] = true
					}
				}
				ea.ultimo = ea.d.Clonar()
				m.solo(a, 0)
			}
		case 6:
			for _, id := range slices.Sorted(func(y func(string) bool) {
				for _, u := range ea.d.Uniones {
					if !u.Deshecha && slices.Contains(u.Lado, a) && !y(u.ID) {
						return
					}
				}
			}) {
				m.log = append(m.log, a+" deshace "+id)
				ea.d.Deshacer(id)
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
		for _, x := range m.e[a].d.Miembros(a) {
			b := x.Clave
			if a == b {
				continue
			}
			if m.e[b].d.Miembro(b, a) == nil {
				q, ok := m.e[b].d.PorQue(b, a)
				tipo := "desconocida"
				if ok {
					tipo = fmt.Sprintf("rechazada-%s", q.Motivo)
				}
				return fmt.Sprintf("asim-%s: %s ve a %s y no al revés %+v alta de %s en sí mismo %d\n%s", tipo, a, b, q, a, m.e[a].d.Equipos[a].Alta, m.foto()), m.log
			}
			if !m.e[a].d.Igual(m.e[b].d) {
				ja, _ := json.Marshal(m.e[a].d)
				jb, _ := json.Marshal(m.e[b].d)
				i := 0
				for i < min(len(ja), len(jb)) && ja[i] == jb[i] {
					i++
				}
				de := max(0, i-200)
				que := "otro"
				if q := m.e[b].d.Clonar(); true {
					q.Ajustes = m.e[a].d.Ajustes
					if q.Igual(m.e[a].d) {
						que = "ajustes"
					}
					q = m.e[b].d.Clonar()
					q.Orden = m.e[a].d.Orden
					if q.Igual(m.e[a].d) {
						que = "orden"
					}
				}
				return fmt.Sprintf("noconv-%s: %s y %s\n%s\n%s\n%s", que, a, b, ja[de:min(len(ja), i+200)], jb[de:min(len(jb), i+200)], m.foto()), m.log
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
