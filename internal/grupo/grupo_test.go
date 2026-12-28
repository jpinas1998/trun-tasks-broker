package group

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

var fab = Factory{"admision.cpu": "[85, 70]", "limpieza.log_ttl_days": "7"}

func only(k string) *Doc {
	d := New(k, k, Card{System: "linux", PeerNode: "nodo-" + k})
	for a, v := range fab {
		d.Settings[a] = Datum[string]{V: v}
	}
	return d
}

type red struct {
	t *testing.T
	d map[string]*Doc
	n int
}

func nueva(t *testing.T, ks ...string) *red {
	r := &red{t: t, d: map[string]*Doc{}}
	for _, k := range ks {
		r.d[k] = only(k)
	}
	return r
}

// vincula une a y b, y solo ellos se enteran.
func (r *red) vincula(a, b string) (string, Previous) {
	r.n++
	id := fmt.Sprintf("u%d", r.n)
	d, p := Join(r.d[a], r.d[b], a, b, id, int64(r.n), Leads([]Candidate{{a, r.d[a]}, {b, r.d[b]}}, fab))
	r.d[a], r.d[b] = d, d.Clone()
	return id, p
}

// habla hace que cada pareja que se reconoce se cuente lo que sabe, hasta que no
// cambie nada. Los de fuera (apagados) no participan.
func (r *red) habla(apagados ...string) {
	for range 6 {
		for a := range r.d {
			for b := range r.d {
				if a == b || slices.Contains(apagados, a) || slices.Contains(apagados, b) {
					continue
				}
				r.llama(a, b)
			}
		}
	}
}

// llama hace lo que haría a al conectar con b.
func (r *red) llama(a, b string) {
	da, db := r.d[a], r.d[b]
	if da.Member(a, b) == nil {
		return
	}
	if db.Member(b, a) == nil {
		if q, ok := db.Why(b, a); ok {
			switch q.Reason {
			case Undone:
				for _, u := range q.Unions {
					da.Undo(u)
				}
			case Output:
				da.Remove(b, Output, false)
			default:
				if q.Removal >= da.Peers[a].Joined {
					da.Peers[a].Removal = q.Removal
					r.d[a] = da.Drain(a)
				}
			}
		}
		return
	}
	db.Merge(da)
	da.Merge(db)
}

func (r *red) miembros(k string) string {
	var ks []string
	for _, e := range r.d[k].Members(k) {
		ks = append(ks, e.Key)
	}
	return strings.Join(ks, " ")
}

func (r *red) waits(quien, esperado string) {
	r.t.Helper()
	if m := r.miembros(quien); m != esperado {
		r.t.Errorf("%s ve [%s], esperado [%s]", quien, m, esperado)
	}
}

func TestSeConocenTodos(t *testing.T) {
	r := nueva(t, "a", "b", "c")
	r.vincula("a", "b")
	r.vincula("a", "c")
	r.habla()
	for _, k := range []string{"a", "b", "c"} {
		r.waits(k, "a b c")
	}
	if !r.d["b"].Same(r.d["c"]) {
		t.Error("las copias no convergen")
	}
}

// CA-7: dos grupos de dos con ajustes distintos y un nombre repetido.
func TestJuntarDosGrupos(t *testing.T) {
	r := nueva(t, "a", "b", "c", "d")
	r.vincula("a", "b")
	r.vincula("c", "d")
	r.d["c"].Sort("c", []string{"d", "c"})
	for i := range 5 { // el otro grupo ha cambiado más veces: su contador es mayor
		r.d["c"].Adjust("c", "admision.cpu", fmt.Sprintf("[%d, 60]", 70+i))
	}
	r.d["a"].Adjust("a", "admision.cpu", "[90, 80]")
	r.d["c"].Rename("c", "c", "B")
	r.habla()
	_, p := r.vincula("a", "c")
	if fmt.Sprint(p.Peers) != "[a b d B 2]" || fmt.Sprint(p.Joining) != "[d B 2]" || p.SettingsOf != "a" || p.Changes["B"] != "B 2" {
		t.Errorf("%+v", p)
	}
	r.habla()
	for _, k := range []string{"a", "b", "c", "d"} {
		r.waits(k, "a b d c")
		if v := r.d[k].Settings["admision.cpu"].V; v != "[90, 80]" {
			t.Errorf("%s tiene %s", k, v)
		}
	}
}

// CA-8: deshacer la vinculación separa los dos lados, con sus ajustes de antes.
func TestNoHeSidoYo(t *testing.T) {
	r := nueva(t, "a", "b", "c", "d", "x")
	r.vincula("a", "b")
	r.vincula("c", "d")
	r.habla()
	before := r.d["c"].Snapshot()
	u, _ := r.vincula("a", "c")
	r.habla()
	r.d["a"].Remove("d", Unlinked, false) // desvinculado entretanto: no vuelve
	r.vincula("c", "x")                   // vinculado después desde ese lado: se queda
	r.habla("b", "d")                     // b y d, apagados
	r.d["c"].Undo(u)
	r.d["c"].Recover("c", before)
	r.habla("b", "d")
	r.waits("c", "c x")
	r.waits("x", "c x")
	r.waits("a", "a b")
	r.habla()
	r.waits("b", "a b")
	r.waits("d", "d")
	r.waits("c", "c x")
	if q, ok := r.d["c"].Why("c", "a"); !ok || q.Reason != Undone || len(q.Unions) != 1 {
		t.Errorf("%+v %v", q, ok)
	}
}

// Con otra vinculación antes: A–B, B–D; al deshacer A–B, B y D siguen juntos y A
// conserva a los que ya tenía.
func TestDeshacerConservaLosLados(t *testing.T) {
	r := nueva(t, "a", "b", "d", "z")
	r.vincula("a", "z")
	u, _ := r.vincula("a", "b")
	r.vincula("b", "d")
	r.habla()
	r.waits("z", "a z b d")
	r.d["b"].Undo(u)
	r.habla()
	r.waits("b", "b d")
	r.waits("d", "b d")
	r.waits("a", "a z")
	r.waits("z", "a z")
}

// Volver a vincular a uno que se echó, y deshacerlo, lo deja fuera: su unión antigua
// no lo retiene.
func TestDeshacerTrasVolver(t *testing.T) {
	r := nueva(t, "a", "b", "c")
	r.vincula("a", "b")
	r.vincula("b", "c")
	r.habla()
	r.d["a"].Remove("b", Unlinked, false)
	r.habla()
	r.waits("a", "a c") // los que él unía siguen unidos
	r.waits("c", "a c")
	r.waits("b", "b")
	u, _ := r.vincula("a", "b")
	r.habla()
	r.waits("c", "a c b")
	r.d["b"].Undo(u)
	r.habla()
	r.waits("b", "b")
	r.waits("c", "a c")
}

// CA-17: reinstalado, con otra clave y el mismo nodo de Tailscale.
func TestReinstalado(t *testing.T) {
	r := nueva(t, "a", "b", "c")
	r.vincula("a", "b")
	r.vincula("a", "c")
	r.habla()
	r.d["a"].Rename("a", "b", "Mesa")
	r.d["a"].Sort("a", []string{"b", "a", "c"})
	r.d["b2"] = New("b2", "b", Card{PeerNode: "nodo-b"})
	delete(r.d, "b")
	r.vincula("a", "b2")
	r.habla()
	r.waits("c", "b2 a c")
	if n := r.d["c"].Names("c")["b2"]; n != "Mesa" {
		t.Errorf("nombre %q", n)
	}
	// Y sin haber ordenado nada a mano, conserva el sitio igual.
	r = nueva(t, "a", "b", "c")
	r.vincula("a", "b")
	r.vincula("a", "c")
	r.habla()
	r.d["b2"] = New("b2", "b", Card{PeerNode: "nodo-b"})
	r.vincula("b2", "a") // y también si se vincula desde el reinstalado
	r.waits("a", "a b2 c")
}

// CA-21: dos cambios sin conexión entre ellos se conservan, sin mirar el reloj.
func TestCambiosSinConexion(t *testing.T) {
	r := nueva(t, "a", "b", "c")
	r.vincula("a", "b")
	r.habla()
	r.d["a"].Sort("a", []string{"b", "a"})
	r.vincula("b", "c")
	r.habla()
	for _, k := range []string{"a", "b", "c"} {
		r.waits(k, "b a c")
	}
}

// CA-25: la baja gana a cualquier otro cambio, y una antigua no echa al que vuelve.
func TestLaBajaGana(t *testing.T) {
	r := nueva(t, "a", "b", "c")
	r.vincula("a", "b")
	r.vincula("a", "c")
	r.habla()
	r.d["a"].Remove("c", Unlinked, true)
	r.d["b"].Rename("b", "c", "uno")
	r.d["b"].Rename("b", "c", "dos")
	r.habla()
	r.waits("a", "a b")
	r.waits("b", "a b")
	r.waits("c", "c")
	vieja := r.d["a"].Clone()
	r.vincula("a", "c")
	r.habla()
	r.d["b"].Merge(vieja)
	r.waits("b", "a b c")
	r.waits("c", "a b c")
}

// CA-26: el que sale se despide; los demás siguen juntos.
func TestSalir(t *testing.T) {
	r := nueva(t, "a", "b", "c")
	r.vincula("a", "b")
	r.vincula("a", "c")
	r.habla()
	r.d["b"].Remove("a", Output, false)
	r.habla("a")
	r.waits("b", "b c")
	r.waits("c", "b c")
}

// CA-27: mandan los ajustes de quien los tenía cambiados.
func TestAjustesDelQueLosCambio(t *testing.T) {
	r := nueva(t, "nuevo", "viejo")
	r.d["viejo"].Adjust("viejo", "admision.cpu", "[60, 50]")
	_, p := r.vincula("nuevo", "viejo")
	if p.SettingsOf != "viejo" || r.d["nuevo"].Settings["admision.cpu"].V != "[60, 50]" {
		t.Errorf("%+v %v", p, r.d["nuevo"].Settings)
	}
	if fmt.Sprint(p.Joining) != "[nuevo]" {
		t.Errorf("entran %v", p.Joining)
	}
}

func TestNombresRepetidosSinConexion(t *testing.T) {
	r := nueva(t, "a", "b")
	r.vincula("a", "b")
	r.d["a"].Rename("a", "a", "Casa")
	r.d["b"].Rename("b", "b", "casa")
	r.habla()
	n := r.d["a"].Names("a")
	if n["a"] != "Casa" || n["b"] != "casa 2" {
		t.Errorf("%v", n)
	}
	if r.d["a"].Rename("a", "b", "CASA") {
		t.Error("dejó repetir un nombre")
	}
	if e := r.d["a"].ByName("a", "CASA 2"); e == nil || e.Key != "b" {
		t.Error("--host debe aceptar mayúsculas")
	}
}

func TestColores(t *testing.T) {
	r := nueva(t, "a", "b", "c")
	for i := range 8 {
		c, _ := r.d["a"].Colour("a", fmt.Sprintf("p%d", i), int64(1000+i))
		if c != i {
			t.Fatalf("p%d → %d", i, c)
		}
	}
	if c, _ := r.d["a"].Colour("a", "noveno", 9000); c != 0 || r.d["a"].Colours["p0"].V.C != NoColour {
		t.Errorf("el noveno toma el del que lleva más sin usarse: %d", c)
	}
	r.d["b"].Colour("b", "x", 1)
	r.d["c"].Colour("c", "a-antes", 1)
	r.d["c"].Colour("c", "x", 1)
	r.d["b"].Adjust("b", "admision.cpu", "[60, 50]")
	r.vincula("c", "b") // manda b: x conserva su color y el otro toma uno libre
	if x, y := r.d["c"].Colours["x"].V.C, r.d["c"].Colours["a-antes"].V.C; x != 0 || y == 0 || y == NoColour {
		t.Errorf("x=%d a-antes=%d", x, y)
	}
	// Repartidos a la vez en dos equipos sin conexión.
	r.d["b"].Colour("b", "uno", 5)
	r.d["c"].Colour("c", "dos", 5)
	r.habla()
	r.d["b"].SplitColours("b")
	r.d["c"].SplitColours("c")
	r.habla()
	if a, b := r.d["b"].Colours["uno"].V.C, r.d["b"].Colours["dos"].V.C; a == b || !r.d["b"].Same(r.d["c"]) {
		t.Errorf("uno=%d dos=%d", a, b)
	}
}

// 0004, CA-23: lo confirmado vale para esa bajada en todos los del grupo, y no para la que
// venga después ni para quien entre.
func TestConfirmar(t *testing.T) {
	r := nueva(t, "a", "b", "c")
	r.vincula("a", "b")
	si := func(k string) bool { return r.d[k].Confirmed(k, "dias") == r.d[k].Settings["dias"].V }
	r.d["a"].Adjust("a", "dias", "3")
	r.d["a"].Confirm("a", map[string]string{"dias": "5"})
	if si("a") {
		t.Error("confirma otro valor")
	}
	r.d["a"].Confirm("a", map[string]string{"dias": "3"})
	r.habla()
	if !si("a") || !si("b") {
		t.Errorf("a %v, b %v", si("a"), si("b"))
	}
	r.vincula("c", "a")
	r.habla()
	if r.d["c"].Settings["dias"].V != "3" || !si("a") || !si("b") || si("c") {
		t.Errorf("al entrar otro: a %v, b %v, c %v, %v", si("a"), si("b"), si("c"), r.d["c"].Settings)
	}
	r.d["a"].Confirm("a", map[string]string{"dias": "3"})
	r.d["b"].Adjust("b", "dias", "90")
	r.d["b"].Adjust("b", "dias", "3")
	r.habla()
	if si("a") || si("b") {
		t.Error("vale para una bajada posterior")
	}
	r.d["a"].Adjust("a", "copias", "9")
	r.d["a"].Confirm("a", map[string]string{"dias": "3"})
	r.d["a"].Confirm("a", map[string]string{"copias": "9"})
	if !si("a") || r.d["a"].Confirmed("a", "copias") != "9" {
		t.Errorf("confirmar otro ajuste olvida el de antes: %+v", r.d["a"].ConfirmedAt)
	}
}

// 0004, R-25: quien pierde su grupo.json empieza con la misma alta de antes, y otro lo vuelve a
// traer a un grupo que aún contaba con él.
func TestConfirmarGrupoPerdido(t *testing.T) {
	r := nueva(t, "a", "b", "d", "z")
	r.vincula("a", "b")
	r.vincula("a", "d")
	r.habla()
	r.d["a"].Adjust("a", "dias", "7")
	r.d["a"].Confirm("a", map[string]string{"dias": "7"})
	r.habla()
	if r.d["d"].Confirmed("d", "dias") != "7" {
		t.Fatal("d no lo tiene confirmado")
	}
	r.d["d"] = only("d")
	r.d["d"].Peers["d"].Born = 2
	r.d["d"].Settings["dias"] = Datum[string]{V: "90"}
	r.d["z"].Settings["dias"] = Datum[string]{V: "90"}
	r.vincula("z", "d")
	r.vincula("a", "z")
	r.habla()
	r.waits("d", "a b d z")
	if a, b := r.d["a"].Confirmed("a", "dias"), r.d["b"].Confirmed("b", "dias"); a != "7" || b != "7" {
		t.Errorf("a y b ya lo habían confirmado: %q %q", a, b)
	}
	for _, k := range []string{"d", "z"} {
		if v := r.d[k].Confirmed(k, "dias"); v != "" {
			t.Errorf("%s borraría sin preguntar, con %s días", k, v)
		}
	}
}

// 0004, R-25: lo que se confirma en un equipo sin conexión no vale para quien haya entrado
// mientras, ni para quien haya salido y vuelto.
func TestConfirmarSinConexion(t *testing.T) {
	for _, veces := range []int{1, 2} {
		for _, ks := range [][2]string{{"a", "b"}, {"b", "a"}} {
			uno, dos := ks[0], ks[1]
			r := nueva(t, "a", "b", "c", "d")
			r.vincula(uno, dos)
			r.vincula(uno, "d")
			r.habla()
			r.d["c"].Adjust("c", "dias", "90")
			r.d[uno].Adjust(uno, "dias", "7")
			r.habla("c")
			// Con dos sin conexión, entra c, y d sale, cambia lo suyo y vuelve.
			r.d["d"].Remove("d", Output, false)
			r.d[uno].Merge(r.d["d"])
			r.d["d"] = r.d["d"].Drain("d")
			r.d["d"].Adjust("d", "dias", "90")
			r.vincula(uno, "c")
			r.vincula(uno, "d")
			for range veces {
				r.d[dos].Confirm(dos, map[string]string{"dias": "7"})
			}
			r.habla()
			for _, k := range []string{"c", "d"} {
				if v := r.d[k].Confirmed(k, "dias"); v != "" || r.d[k].Settings["dias"].V != "7" {
					t.Errorf("confirma %s %d veces: en %s, %q confirmado y %v", dos, veces, k, v, r.d[k].Settings)
				}
			}
		}
	}
}
