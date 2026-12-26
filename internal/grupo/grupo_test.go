package grupo

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

var fab = Fabrica{"admision.cpu": "[85, 70]", "limpieza.log_ttl_days": "7"}

func solo(k string) *Doc {
	d := Nuevo(k, k, Ficha{Sistema: "linux", Nodo: "nodo-" + k})
	for a, v := range fab {
		d.Ajustes[a] = Dato[string]{V: v}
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
		r.d[k] = solo(k)
	}
	return r
}

// vincula une a y b, y solo ellos se enteran.
func (r *red) vincula(a, b string) (string, Previo) {
	r.n++
	id := fmt.Sprintf("u%d", r.n)
	d, p := Unir(r.d[a], r.d[b], a, b, id, int64(r.n), Manda([]Candidato{{a, r.d[a]}, {b, r.d[b]}}, fab))
	r.d[a], r.d[b] = d, d.Clonar()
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
	if da.Miembro(a, b) == nil {
		return
	}
	if db.Miembro(b, a) == nil {
		if q, ok := db.PorQue(b, a); ok {
			switch q.Motivo {
			case Deshecha:
				for _, u := range q.Uniones {
					da.Deshacer(u)
				}
			case Salida:
				da.Quitar(b, Salida, false)
			default:
				if q.Baja >= da.Equipos[a].Alta {
					da.Equipos[a].Baja = q.Baja
					r.d[a] = da.Vaciar(a)
				}
			}
		}
		return
	}
	db.Juntar(da)
	da.Juntar(db)
}

func (r *red) miembros(k string) string {
	var ks []string
	for _, e := range r.d[k].Miembros(k) {
		ks = append(ks, e.Clave)
	}
	return strings.Join(ks, " ")
}

func (r *red) espera(quien, esperado string) {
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
		r.espera(k, "a b c")
	}
	if !r.d["b"].Igual(r.d["c"]) {
		t.Error("las copias no convergen")
	}
}

// CA-7: dos grupos de dos con ajustes distintos y un nombre repetido.
func TestJuntarDosGrupos(t *testing.T) {
	r := nueva(t, "a", "b", "c", "d")
	r.vincula("a", "b")
	r.vincula("c", "d")
	r.d["c"].Ordenar("c", []string{"d", "c"})
	for i := range 5 { // el otro grupo ha cambiado más veces: su contador es mayor
		r.d["c"].Ajustar("c", "admision.cpu", fmt.Sprintf("[%d, 60]", 70+i))
	}
	r.d["a"].Ajustar("a", "admision.cpu", "[90, 80]")
	r.d["c"].Renombrar("c", "c", "B")
	r.habla()
	_, p := r.vincula("a", "c")
	if fmt.Sprint(p.Equipos) != "[a b d B 2]" || fmt.Sprint(p.Entran) != "[d B 2]" || p.AjustesDe != "a" || p.Cambios["B"] != "B 2" {
		t.Errorf("%+v", p)
	}
	r.habla()
	for _, k := range []string{"a", "b", "c", "d"} {
		r.espera(k, "a b d c")
		if v := r.d[k].Ajustes["admision.cpu"].V; v != "[90, 80]" {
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
	antes := r.d["c"].Foto()
	u, _ := r.vincula("a", "c")
	r.habla()
	r.d["a"].Quitar("d", Desvinculado, false) // desvinculado entretanto: no vuelve
	r.vincula("c", "x")                       // vinculado después desde ese lado: se queda
	r.habla("b", "d")                         // b y d, apagados
	r.d["c"].Deshacer(u)
	r.d["c"].Recuperar("c", antes)
	r.habla("b", "d")
	r.espera("c", "c x")
	r.espera("x", "c x")
	r.espera("a", "a b")
	r.habla()
	r.espera("b", "a b")
	r.espera("d", "d")
	r.espera("c", "c x")
	if q, ok := r.d["c"].PorQue("c", "a"); !ok || q.Motivo != Deshecha || len(q.Uniones) != 1 {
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
	r.espera("z", "a z b d")
	r.d["b"].Deshacer(u)
	r.habla()
	r.espera("b", "b d")
	r.espera("d", "b d")
	r.espera("a", "a z")
	r.espera("z", "a z")
}

// Volver a vincular a uno que se echó, y deshacerlo, lo deja fuera: su unión antigua
// no lo retiene.
func TestDeshacerTrasVolver(t *testing.T) {
	r := nueva(t, "a", "b", "c")
	r.vincula("a", "b")
	r.vincula("b", "c")
	r.habla()
	r.d["a"].Quitar("b", Desvinculado, false)
	r.habla()
	r.espera("a", "a c") // los que él unía siguen unidos
	r.espera("c", "a c")
	r.espera("b", "b")
	u, _ := r.vincula("a", "b")
	r.habla()
	r.espera("c", "a c b")
	r.d["b"].Deshacer(u)
	r.habla()
	r.espera("b", "b")
	r.espera("c", "a c")
}

// CA-17: reinstalado, con otra clave y el mismo nodo de Tailscale.
func TestReinstalado(t *testing.T) {
	r := nueva(t, "a", "b", "c")
	r.vincula("a", "b")
	r.vincula("a", "c")
	r.habla()
	r.d["a"].Renombrar("a", "b", "Mesa")
	r.d["a"].Ordenar("a", []string{"b", "a", "c"})
	r.d["b2"] = Nuevo("b2", "b", Ficha{Nodo: "nodo-b"})
	delete(r.d, "b")
	r.vincula("a", "b2")
	r.habla()
	r.espera("c", "b2 a c")
	if n := r.d["c"].Nombres("c")["b2"]; n != "Mesa" {
		t.Errorf("nombre %q", n)
	}
	// Y sin haber ordenado nada a mano, conserva el sitio igual.
	r = nueva(t, "a", "b", "c")
	r.vincula("a", "b")
	r.vincula("a", "c")
	r.habla()
	r.d["b2"] = Nuevo("b2", "b", Ficha{Nodo: "nodo-b"})
	r.vincula("b2", "a") // y también si se vincula desde el reinstalado
	r.espera("a", "a b2 c")
}

// CA-21: dos cambios sin conexión entre ellos se conservan, sin mirar el reloj.
func TestCambiosSinConexion(t *testing.T) {
	r := nueva(t, "a", "b", "c")
	r.vincula("a", "b")
	r.habla()
	r.d["a"].Ordenar("a", []string{"b", "a"})
	r.vincula("b", "c")
	r.habla()
	for _, k := range []string{"a", "b", "c"} {
		r.espera(k, "b a c")
	}
}

// CA-25: la baja gana a cualquier otro cambio, y una antigua no echa al que vuelve.
func TestLaBajaGana(t *testing.T) {
	r := nueva(t, "a", "b", "c")
	r.vincula("a", "b")
	r.vincula("a", "c")
	r.habla()
	r.d["a"].Quitar("c", Desvinculado, true)
	r.d["b"].Renombrar("b", "c", "uno")
	r.d["b"].Renombrar("b", "c", "dos")
	r.habla()
	r.espera("a", "a b")
	r.espera("b", "a b")
	r.espera("c", "c")
	vieja := r.d["a"].Clonar()
	r.vincula("a", "c")
	r.habla()
	r.d["b"].Juntar(vieja)
	r.espera("b", "a b c")
	r.espera("c", "a b c")
}

// CA-26: el que sale se despide; los demás siguen juntos.
func TestSalir(t *testing.T) {
	r := nueva(t, "a", "b", "c")
	r.vincula("a", "b")
	r.vincula("a", "c")
	r.habla()
	r.d["b"].Quitar("a", Salida, false)
	r.habla("a")
	r.espera("b", "b c")
	r.espera("c", "b c")
}

// CA-27: mandan los ajustes de quien los tenía cambiados.
func TestAjustesDelQueLosCambio(t *testing.T) {
	r := nueva(t, "nuevo", "viejo")
	r.d["viejo"].Ajustar("viejo", "admision.cpu", "[60, 50]")
	_, p := r.vincula("nuevo", "viejo")
	if p.AjustesDe != "viejo" || r.d["nuevo"].Ajustes["admision.cpu"].V != "[60, 50]" {
		t.Errorf("%+v %v", p, r.d["nuevo"].Ajustes)
	}
	if fmt.Sprint(p.Entran) != "[nuevo]" {
		t.Errorf("entran %v", p.Entran)
	}
}

func TestNombresRepetidosSinConexion(t *testing.T) {
	r := nueva(t, "a", "b")
	r.vincula("a", "b")
	r.d["a"].Renombrar("a", "a", "Casa")
	r.d["b"].Renombrar("b", "b", "casa")
	r.habla()
	n := r.d["a"].Nombres("a")
	if n["a"] != "Casa" || n["b"] != "casa 2" {
		t.Errorf("%v", n)
	}
	if r.d["a"].Renombrar("a", "b", "CASA") {
		t.Error("dejó repetir un nombre")
	}
	if e := r.d["a"].PorNombre("a", "CASA 2"); e == nil || e.Clave != "b" {
		t.Error("--host debe aceptar mayúsculas")
	}
}

func TestColores(t *testing.T) {
	r := nueva(t, "a", "b", "c")
	for i := range 8 {
		c, _ := r.d["a"].Colorear("a", fmt.Sprintf("p%d", i), int64(1000+i))
		if c != i {
			t.Fatalf("p%d → %d", i, c)
		}
	}
	if c, _ := r.d["a"].Colorear("a", "noveno", 9000); c != 0 || r.d["a"].Colores["p0"].V.C != SinColor {
		t.Errorf("el noveno toma el del que lleva más sin usarse: %d", c)
	}
	r.d["b"].Colorear("b", "x", 1)
	r.d["c"].Colorear("c", "a-antes", 1)
	r.d["c"].Colorear("c", "x", 1)
	r.d["b"].Ajustar("b", "admision.cpu", "[60, 50]")
	r.vincula("c", "b") // manda b: x conserva su color y el otro toma uno libre
	if x, y := r.d["c"].Colores["x"].V.C, r.d["c"].Colores["a-antes"].V.C; x != 0 || y == 0 || y == SinColor {
		t.Errorf("x=%d a-antes=%d", x, y)
	}
	// Repartidos a la vez en dos equipos sin conexión.
	r.d["b"].Colorear("b", "uno", 5)
	r.d["c"].Colorear("c", "dos", 5)
	r.habla()
	r.d["b"].SepararColores("b")
	r.d["c"].SepararColores("c")
	r.habla()
	if a, b := r.d["b"].Colores["uno"].V.C, r.d["b"].Colores["dos"].V.C; a == b || !r.d["b"].Igual(r.d["c"]) {
		t.Errorf("uno=%d dos=%d", a, b)
	}
}

// 0004, CA-23: lo confirmado vale para esa bajada en todos los del grupo, y no para la que
// venga después ni para quien entre.
func TestConfirmar(t *testing.T) {
	r := nueva(t, "a", "b", "c")
	r.vincula("a", "b")
	si := func(k string) bool { return r.d[k].Confirmada(k, "dias") == r.d[k].Ajustes["dias"].V }
	r.d["a"].Ajustar("a", "dias", "3")
	r.d["a"].Confirmar("a", map[string]string{"dias": "5"})
	if si("a") {
		t.Error("confirma otro valor")
	}
	r.d["a"].Confirmar("a", map[string]string{"dias": "3"})
	r.habla()
	if !si("a") || !si("b") {
		t.Errorf("a %v, b %v", si("a"), si("b"))
	}
	r.vincula("c", "a")
	r.habla()
	if r.d["c"].Ajustes["dias"].V != "3" || !si("a") || !si("b") || si("c") {
		t.Errorf("al entrar otro: a %v, b %v, c %v, %v", si("a"), si("b"), si("c"), r.d["c"].Ajustes)
	}
	r.d["a"].Confirmar("a", map[string]string{"dias": "3"})
	r.d["b"].Ajustar("b", "dias", "90")
	r.d["b"].Ajustar("b", "dias", "3")
	r.habla()
	if si("a") || si("b") {
		t.Error("vale para una bajada posterior")
	}
	r.d["a"].Ajustar("a", "copias", "9")
	r.d["a"].Confirmar("a", map[string]string{"dias": "3"})
	r.d["a"].Confirmar("a", map[string]string{"copias": "9"})
	if !si("a") || r.d["a"].Confirmada("a", "copias") != "9" {
		t.Errorf("confirmar otro ajuste olvida el de antes: %+v", r.d["a"].Confirmado)
	}
}

// 0004, R-25: quien pierde su grupo.json empieza con la misma alta de antes, y otro lo vuelve a
// traer a un grupo que aún contaba con él.
func TestConfirmarGrupoPerdido(t *testing.T) {
	r := nueva(t, "a", "b", "d", "z")
	r.vincula("a", "b")
	r.vincula("a", "d")
	r.habla()
	r.d["a"].Ajustar("a", "dias", "7")
	r.d["a"].Confirmar("a", map[string]string{"dias": "7"})
	r.habla()
	if r.d["d"].Confirmada("d", "dias") != "7" {
		t.Fatal("d no lo tiene confirmado")
	}
	r.d["d"] = solo("d")
	r.d["d"].Equipos["d"].Nace = 2
	r.d["d"].Ajustes["dias"] = Dato[string]{V: "90"}
	r.d["z"].Ajustes["dias"] = Dato[string]{V: "90"}
	r.vincula("z", "d")
	r.vincula("a", "z")
	r.habla()
	r.espera("d", "a b d z")
	if a, b := r.d["a"].Confirmada("a", "dias"), r.d["b"].Confirmada("b", "dias"); a != "7" || b != "7" {
		t.Errorf("a y b ya lo habían confirmado: %q %q", a, b)
	}
	for _, k := range []string{"d", "z"} {
		if v := r.d[k].Confirmada(k, "dias"); v != "" {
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
			r.d["c"].Ajustar("c", "dias", "90")
			r.d[uno].Ajustar(uno, "dias", "7")
			r.habla("c")
			// Con dos sin conexión, entra c, y d sale, cambia lo suyo y vuelve.
			r.d["d"].Quitar("d", Salida, false)
			r.d[uno].Juntar(r.d["d"])
			r.d["d"] = r.d["d"].Vaciar("d")
			r.d["d"].Ajustar("d", "dias", "90")
			r.vincula(uno, "c")
			r.vincula(uno, "d")
			for range veces {
				r.d[dos].Confirmar(dos, map[string]string{"dias": "7"})
			}
			r.habla()
			for _, k := range []string{"c", "d"} {
				if v := r.d[k].Confirmada(k, "dias"); v != "" || r.d[k].Ajustes["dias"].V != "7" {
					t.Errorf("confirma %s %d veces: en %s, %q confirmado y %v", dos, veces, k, v, r.d[k].Ajustes)
				}
			}
		}
	}
}
