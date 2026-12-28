package plan

import (
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func nuevo(presupuesto int) (*Plan, *Maquina) {
	p := &Plan{U: Umbrales{Alto: 85, Bajo: 70}, Espera: 10 * time.Minute}
	m := &Maquina{Clave: "mac", Nombre: "mac", Yo: true, Presupuesto: presupuesto}
	p.Anadir(m)
	return p, m
}

// grupo: nuc, pc y este (mac), en ese orden.
func grupo(nuc, pc, mac int) (p *Plan, n, c, m *Maquina) {
	p = &Plan{U: Umbrales{Alto: 85, Bajo: 70}, Espera: 10 * time.Minute}
	n = &Maquina{Clave: "nuc", Nombre: "nuc", Presupuesto: nuc, Capacidades: map[string]string{"linux": "", "node": "20.9.0"}}
	c = &Maquina{Clave: "pc", Nombre: "pc", Presupuesto: pc, Capacidades: map[string]string{"linux": "", "node": "22.1.0", "flutter": ""}}
	m = &Maquina{Clave: "mac", Nombre: "mac", Yo: true, Presupuesto: mac, Capacidades: map[string]string{"macos": "", "node": ""}}
	p.Anadir(n)
	p.Anadir(c)
	p.Anadir(m)
	return p, n, c, m
}

func tr(id int, proyecto string, n int) *Trabajo {
	return &Trabajo{ID: id, Proyecto: proyecto, Carpeta: proyecto, Modo: "repo", Max: 1, Pedidos: n, Runner: "vitest"}
}

func ids(ts []*Trabajo) (r []int) {
	for _, t := range ts {
		r = append(r, t.ID)
	}
	return
}

func espera(t *testing.T, got []*Trabajo, quiere ...int) {
	t.Helper()
	if !slices.Equal(ids(got), quiere) {
		t.Fatalf("salen %v, esperado %v", ids(got), quiere)
	}
}

// va encola y dice a qué equipo se manda; los de fuera contestan que sí.
func va(t *testing.T, p *Plan, x *Trabajo) string {
	t.Helper()
	p.Encolar(x)
	for _, s := range p.Evaluar(t0) {
		if s.Reservando {
			p.Confirmar(s, s.Concedidos, nil, t0)
		}
	}
	if x.Fin != "" {
		return x.Fin
	}
	if x.Maquina == "" {
		return "espera"
	}
	return x.Maquina
}

func TestNucleos(t *testing.T) { // RF-14
	p, m := nuevo(6)
	a, b, c := tr(1, "a", 4), tr(2, "b", 4), tr(3, "c", 1)
	p.Encolar(a)
	p.Encolar(b)
	p.Encolar(c)
	espera(t, p.Evaluar(t0), 1, 2)
	if a.Concedidos != 4 || b.Concedidos != 2 || m.EnUso() != 6 {
		t.Fatalf("concedidos %d y %d", a.Concedidos, b.Concedidos)
	}
	if !strings.Contains(c.Motivo, "sin núcleos libres") {
		t.Error(c.Motivo)
	}
	p.Quitar(Clave{"", 1})
	espera(t, p.Evaluar(t0), 3)
}

func TestHisteresis(t *testing.T) { // RF-15 y RF-17
	p, m := nuevo(6)
	p.Encolar(tr(1, "a", 2))
	espera(t, p.Evaluar(t0), 1)
	p.MedirCPU(m, 90)
	b := tr(2, "b", 2)
	p.Encolar(b)
	espera(t, p.Evaluar(t0))
	p.MedirCPU(m, 75) // entre umbrales: sigue frenada
	espera(t, p.Evaluar(t0))
	if !strings.Contains(b.Motivo, "CPU frenada") {
		t.Error(b.Motivo)
	}
	p.MedirCPU(m, 69)
	espera(t, p.Evaluar(t0), 2)
	p.MedirCPU(m, 95)
	p.Quitar(Clave{"", 1})
	p.Quitar(Clave{"", 2})
	c := tr(3, "c", 4)
	p.Encolar(c)
	p.Encolar(tr(4, "d", 4))
	espera(t, p.Evaluar(t0), 3) // sin nada en marcha entra uno, con 1 núcleo
	if c.Concedidos != 1 {
		t.Errorf("concedidos %d", c.Concedidos)
	}
}

func TestSeparacion(t *testing.T) { // RF-16
	p, _ := nuevo(6)
	p.U.Separacion = 1500 * time.Millisecond
	p.Encolar(tr(1, "a", 1))
	p.Encolar(tr(2, "b", 1))
	espera(t, p.Evaluar(t0), 1)
	espera(t, p.Evaluar(t0.Add(1400*time.Millisecond)))
	espera(t, p.Evaluar(t0.Add(1500*time.Millisecond)), 2)
}

func TestProyecto(t *testing.T) { // RF-18 y RF-19
	p, _ := nuevo(6)
	a, b := tr(1, "a", 2), tr(2, "a", 2)
	b.Carpeta = "a-2"
	p.Encolar(a)
	p.Encolar(b)
	p.Encolar(tr(3, "c", 2))
	espera(t, p.Evaluar(t0), 1, 3)
	if b.Motivo != "otro trabajo del mismo proyecto en mac (#1)" {
		t.Error(b.Motivo)
	}
	b.Modo = "worktree"
	espera(t, p.Evaluar(t0), 2)

	p, _ = nuevo(6)
	for i := 1; i <= 3; i++ {
		x := tr(i, "a", 1)
		x.Max = 2
		p.Encolar(x)
	}
	espera(t, p.Evaluar(t0), 1, 2)
}

func TestNadieAdelantaPorCapacidad(t *testing.T) {
	p, _ := nuevo(2)
	p.Encolar(tr(1, "a", 2))
	p.Evaluar(t0)
	p.Encolar(tr(2, "b", 2))
	c := tr(3, "c", 1)
	p.Encolar(c)
	espera(t, p.Evaluar(t0))
	p.Subir(3)
	p.Quitar(Clave{"", 1})
	if e := p.Evaluar(t0); len(e) != 2 || e[0].ID != 3 {
		t.Errorf("subir no adelantó: %v", ids(e))
	}
	p, _ = nuevo(2) // el primero espera a que pase la separación: el segundo, detrás
	p.U.Separacion = time.Second
	p.Encolar(tr(1, "a", 1))
	p.Evaluar(t0)
	b := tr(2, "b", 1)
	c = tr(3, "c", 1)
	p.Encolar(b)
	p.Encolar(c)
	espera(t, p.Evaluar(t0))
	if c.Motivo != "espera detrás de #2" {
		t.Error(c.Motivo)
	}
}

func TestPausa(t *testing.T) { // RF-21
	p, _ := nuevo(4)
	p.Encolar(tr(2, "b", 1))
	p.Pausada = true
	espera(t, p.Evaluar(t0))
	p.Pausada = false
	espera(t, p.Evaluar(t0), 2)
}

// CA-1: en mi orden, el primero que puede dárselo todo.
func TestEnMiOrden(t *testing.T) {
	p, _, _, _ := grupo(12, 6, 6)
	p.U.Separacion = 1500 * time.Millisecond // la pausa no cambia el orden
	for i, q := range []string{"nuc", "nuc", "nuc", "pc", "mac"} {
		if m := va(t, p, tr(i+1, string(rune('a'+i)), 4)); m != q {
			t.Errorf("el %d va a %s, no a %s", i+1, m, q)
		}
	}
	p, _, _, _ = grupo(4, 4, 4)
	for i, q := range []string{"nuc", "pc", "mac", "espera"} {
		if m := va(t, p, tr(i+1, string(rune('a'+i)), 4)); m != q {
			t.Errorf("el %d va a %s, no a %s", i+1, m, q)
		}
	}
	// Si ninguno puede con todo, el primero con algo libre.
	p, _, _, _ = grupo(2, 3, 3)
	if m := va(t, p, tr(1, "a", 4)); m != "nuc" {
		t.Error(m)
	}
	// El primero está ocupado con cosas suyas: va al segundo.
	p, n, _, _ := grupo(4, 4, 4)
	n.Ajenos = []*Trabajo{{Origen: "pc", ID: 9, Proyecto: "z", Carpeta: "pc:z", Concedidos: 3}}
	if m := va(t, p, tr(1, "a", 4)); m != "pc" {
		t.Error(m)
	}
	p, n, _, _ = grupo(4, 4, 4)
	n.Frenada, n.CPU = true, 99
	if m := va(t, p, tr(1, "a", 4)); m != "pc" {
		t.Errorf("con la CPU ocupada: %s", m)
	}
}

// CA-2
func TestAlMasLibre(t *testing.T) {
	p, _, _, _ := grupo(4, 8, 6)
	p.AlLibre = true
	for i, q := range []string{"pc", "pc", "mac", "pc", "nuc"} { // libres: 4/8/6, 4/7/6, 4/5/6, 4/5/3, 4/4/3
		n := []int{1, 2, 3, 1, 1}[i]
		if m := va(t, p, tr(i+1, string(rune('a'+i)), n)); m != q {
			t.Errorf("el %d va a %s, no a %s", i+1, m, q)
		}
	}
}

// CA-8: en otro equipo, una copia no se comparte aunque el proyecto admita varios.
func TestCopiaDeUnoEnUno(t *testing.T) {
	p, n, _, _ := grupo(8, 0, 8)
	a, b, c := tr(1, "a", 1), tr(2, "a", 1), tr(3, "a", 1)
	c.Carpeta = "a-2"
	for _, x := range []*Trabajo{a, b, c} {
		x.Max = 3
	}
	if va(t, p, a) != "nuc" || va(t, p, b) != "mac" || va(t, p, c) != "nuc" {
		t.Errorf("%s %s %s", a.Maquina, b.Maquina, c.Maquina)
	}
	if n.EnUso() != 2 {
		t.Error(n.EnUso())
	}
}

// CA-10, CA-40: herramientas, marcas y qué pasa si todos están marcados.
func TestHerramientasYMarcas(t *testing.T) {
	p, n, c, _ := grupo(8, 8, 8)
	f := tr(1, "app", 2)
	f.Herramientas, f.Runner = []string{"flutter"}, "flutter"
	if m := va(t, p, f); m != "pc" {
		t.Error(m)
	}
	x := tr(2, "otra", 2) // nadie la tiene: corre aquí y falla como sin trun
	x.Herramientas = []string{"ruby"}
	if m := va(t, p, x); m != "mac" {
		t.Error(m)
	}
	n.Marcas = []Marca{{Proyecto: "web", Runner: "vitest", Motivo: "falla solo allí", Lock: "L", Toml: "T", Caduca: t0.Add(time.Hour)}}
	web := func(id int) *Trabajo { w := tr(id, "web", 1); w.Lock, w.Toml, w.Max = "L", "T", 9; return w }
	w := web(3)
	if m := va(t, p, w); m != "pc" {
		t.Errorf("no respeta la marca: %s", m)
	}
	for que, cambia := range map[string]func(*Trabajo){"otro runner": func(w *Trabajo) { w.Runner = "tsc" }, "otro lockfile": func(w *Trabajo) { w.Lock = "M" },
		"otro .trun.toml": func(w *Trabajo) { w.Toml = "U" }} {
		p.Quitar(Clave{"", 4})
		w := web(4)
		w.Carpeta = que
		cambia(w)
		if m := va(t, p, w); m != "nuc" {
			t.Errorf("%s: la marca seguía valiendo (%s)", que, m)
		}
	}
	if n.Marcas[0].vale(web(5), nil, t0.Add(2*time.Hour)) {
		t.Error("la marca no caduca")
	}
	// Todos los que pueden están marcados: al primero, no aquí ni a esperar.
	c.Marcas = []Marca{{Proyecto: "app", Motivo: "flutter pub get falla", Lock: ""}}
	p.Quitar(Clave{"", 1})
	g := tr(6, "app", 2)
	g.Herramientas = []string{"flutter"}
	if m := va(t, p, g); m != "pc" {
		t.Error(m)
	}
	// La herramienta que faltaba aparece: la marca se va sola.
	mk := Marca{Proyecto: "a", Falta: "uv"}
	if y := tr(7, "a", 1); !mk.vale(y, nil, t0) || mk.vale(y, map[string]string{"uv": ""}, t0) {
		t.Error("marca de herramienta")
	}
}

func TestVersiones(t *testing.T) { // RF-46
	caps := map[string]string{"python": "3.12.4", "node": "20.9.0", "docker": ""}
	for q, si := range map[string]bool{"python": true, "python>=3.12": true, "python >= 3.13": false, "python>3.12": false, "python<3.13,>=3.11": true, "python==3.12": true,
		"python==3.1": false, "python~=3.12.1": true, "python~=3.11.1": false, "python~=3.9": true, "python!=3.12": false, "python<=3.12": true, "node<20": false, "docker>=20": true, "uv>=1": false} {
		if Cumple(caps, q) != si {
			t.Errorf("%s: %v", q, !si)
		}
	}
	p, _, _, _ := grupo(4, 4, 4)
	x := tr(1, "a", 1)
	x.Requiere = []string{"node>=22"}
	if q := va(t, p, x); q != "pc" {
		t.Error(q)
	}
}

// CA-17 y CA-35: «Usar» apagado.
func TestUsar(t *testing.T) {
	p, n, c, m := grupo(4, 4, 4)
	m.SinUsar, n.SinUsar = true, true
	if q := va(t, p, tr(1, "a", 1)); q != "pc" {
		t.Error(q)
	}
	c.NoRecibe = "sin conexión"
	x := tr(2, "b", 1)
	if q := va(t, p, x); q != "mac" || x.Aviso == "" || !x.Ultimo {
		t.Errorf("%s %q", q, x.Aviso)
	}
	// El único que puede tiene «Usar» apagado y no es este: se espera y se dice.
	p, _, c, _ = grupo(4, 4, 4)
	c.SinUsar = true
	y := tr(3, "c", 1)
	y.Requiere = []string{"flutter"}
	if q := va(t, p, y); q != "espera" || !strings.Contains(y.Motivo, "pc («Usar» está apagado)") {
		t.Errorf("%s %q", q, y.Motivo)
	}
	p.Encolar(tr(4, "d", 1)) // los demás avanzan
	if s := p.Evaluar(t0.Add(time.Minute)); !slices.Equal(ids(s), []int{4}) {
		t.Error(ids(s))
	}
	if s := p.Evaluar(t0.Add(11 * time.Minute)); len(s) != 1 || s[0].Fin != SinRespuesta {
		t.Errorf("%+v", s)
	}
	// Pero con --host va igual.
	z := tr(5, "e", 1)
	z.Host = "pc"
	if q := va(t, p, z); q != "pc" {
		t.Error(q)
	}
}

// CA-18 y CA-22: los demás sin conexión.
func TestSinConexion(t *testing.T) {
	p, n, c, _ := grupo(4, 4, 4)
	n.NoRecibe, c.NoRecibe = "sin conexión", "otra versión de trun"
	if q := va(t, p, tr(1, "a", 1)); q != "mac" {
		t.Error(q)
	}
	x := tr(2, "b", 1)
	x.Requiere = []string{"linux"}
	if q := va(t, p, x); q != "espera" || x.Motivo != "espera a nuc (sin conexión) o a pc (otra versión de trun)" {
		t.Errorf("%s %q", q, x.Motivo)
	}
	n.NoRecibe = "" // vuelve a tiempo
	if s := p.Evaluar(t0.Add(9 * time.Minute)); len(s) != 1 || s[0].Maquina != "nuc" {
		t.Errorf("%+v", s)
	}
	y := tr(3, "c", 1)
	y.Requiere = []string{"docker"}
	if q := va(t, p, y); q != SinCapacidad || !strings.Contains(y.Motivo, "docker") {
		t.Errorf("%s %q", q, y.Motivo)
	}
}

// CA-21
func TestCortoSeQueda(t *testing.T) {
	p, _, _, _ := grupo(8, 8, 4)
	a, b := tr(1, "a", 4), tr(2, "b", 4)
	a.Corto, b.Corto = true, true
	if q := va(t, p, a); q != "mac" {
		t.Error(q)
	}
	if q := va(t, p, b); q != "nuc" { // aquí ya no hay sitio
		t.Error(q)
	}
}

// CA-28
func TestProhibirYAvisar(t *testing.T) {
	p, n, c, m := grupo(4, 4, 4)
	p.Maquinas = []*Maquina{m, n, c}
	a := tr(1, "a", 1)
	a.Prohibir = true
	if q := va(t, p, a); q != "nuc" {
		t.Error(q)
	}
	b := tr(2, "b", 1)
	if q := va(t, p, b); q != "mac" || b.Ultimo {
		t.Errorf("por orden no es «porque nadie más pudo»: %s %v", q, b.Ultimo)
	}
	n.NoRecibe, c.NoRecibe = "sin conexión", "sin conexión"
	d := tr(3, "d", 1)
	d.Prohibir = true
	if q := va(t, p, d); q != "espera" {
		t.Error(q)
	}
	e := tr(4, "e", 1)
	if q := va(t, p, e); q != "mac" || e.Ultimo {
		t.Error("es el primero de la lista: iba a él igual")
	}
	p.Maquinas = []*Maquina{n, c, m}
	e = tr(5, "f", 1)
	if q := va(t, p, e); q != "mac" || !e.Ultimo || e.Antes != "nuc: sin conexión" {
		t.Errorf("solo quedaba este: %s %v %q", q, e.Ultimo, e.Antes)
	}
	if s := p.Evaluar(t0.Add(time.Hour)); len(s) != 1 || s[0].Fin != SinVuelta {
		t.Errorf("%+v", s)
	}
}

// CA-20: cada equipo decide sobre sí mismo; el que recibe un no pasa al siguiente.
func TestCeder(t *testing.T) {
	p, m := nuevo(4)
	m.Clave = "nuc"
	p.U.Separacion = time.Second
	de := func(o string, id, n int) *Trabajo {
		x := tr(id, o+"-p", n)
		x.Origen, x.Carpeta = o, o+":/p"
		return x
	}
	if c := p.Ceder(de("a", 1, 3), t0); c.Cores != 3 {
		t.Fatal(c)
	}
	if c := p.Ceder(de("b", 1, 3), t0); c.Cores != 0 || !c.Retry || c.Cause.Cause != CausePause {
		t.Errorf("%+v", c)
	}
	if c := p.Ceder(de("b", 1, 3), t0.Add(time.Second)); c.Cores != 1 {
		t.Error(c)
	}
	if c := p.Ceder(de("c", 1, 1), t0.Add(2*time.Second)); c.Cores != 0 || c.Retry || !strings.Contains(c.Reason, "sin núcleos") ||
		c.Cause != (Wait{Cause: CauseCores, From: "a", ID: 1, Project: "a-p"}) {
		t.Errorf("%+v", c)
	}
	p.Quitar(Clave{"a", 1})
	p.Encolar(tr(1, "mío", 4)) // lo suyo, que ya esperaba, va antes
	p.Evaluar(t0.Add(1500 * time.Millisecond))
	if c := p.Ceder(de("c", 1, 1), t0.Add(1600*time.Millisecond)); c.Cores != 0 || c.Cause.Cause != CauseTurn {
		t.Errorf("%+v", c)
	}
	p.Quitar(Clave{"", 1})
	m.SinUsar = true
	x := de("c", 2, 1)
	if c := p.Ceder(x, t0.Add(time.Minute)); c.Cores != 0 || c.Cause.Cause != CauseMachine {
		t.Error("con «Usar» apagado")
	}
	x.Host = "nuc"
	if c := p.Ceder(x, t0.Add(time.Minute)); c.Cores != 1 {
		t.Error("--host manda sobre «Usar»")
	}

	q, _, _, _ := grupo(4, 4, 4)
	y := tr(1, "a", 2)
	q.Encolar(y)
	s := q.Evaluar(t0)
	if len(s) != 1 || s[0].Maquina != "nuc" || !y.Reservando {
		t.Fatalf("%+v", s)
	}
	q.Rechazar(y, Refusal{Reason: "sin núcleos libres en nuc", Until: t0.Add(2 * time.Second)}, t0)
	if s = q.Evaluar(t0); len(s) != 1 || s[0].Maquina != "pc" {
		t.Errorf("%+v", s)
	}
}

// R-24: lo que se corta vuelve a la cola el primero y no va al mismo sitio.
func TestDevolver(t *testing.T) {
	p, _, _, _ := grupo(2, 2, 2)
	a := tr(1, "a", 2)
	va(t, p, a)
	va(t, p, tr(2, "b", 2))
	va(t, p, tr(3, "c", 2))
	d := tr(4, "d", 1)
	va(t, p, d)
	a.Evita = map[string]string{"nuc": "se cortó"}
	p.Devolver(a)
	p.Quitar(Clave{"", 2})
	if s := p.Evaluar(t0); len(s) != 2 || s[0] != a || a.Maquina != "pc" || d.Maquina != "nuc" {
		t.Errorf("%v a=%s d=%s", ids(s), a.Maquina, d.Maquina)
	}
}

// CA-40: si todos están marcados se prueba en el primero, y si allí vuelve a faltar algo
// se acaba; y CA-27: comprobar aquí lo que aquí no se puede, tampoco.
func TestNoQuedaOtro(t *testing.T) {
	p, n, c, m := grupo(4, 4, 4)
	c.Marcas = []Marca{{Proyecto: "a", Motivo: "falla la instalación"}}
	a := tr(1, "a", 1)
	a.Herramientas = []string{"flutter"}
	if q := va(t, p, a); q != "pc" {
		t.Fatal(q)
	}
	a.Evita, a.Falto = map[string]string{"pc": "falta algo"}, true
	p.Devolver(a)
	if s := p.Evaluar(t0); len(s) != 1 || s[0].Fin != SinOtro {
		t.Errorf("%+v", s)
	}
	// Falta algo en uno sin marcar y el otro está marcado: no se va a él. Aquí sí, si se puede.
	n.Marcas, c.Marcas = nil, []Marca{{Proyecto: "b"}}
	m.Marcas = []Marca{{Proyecto: "b"}}
	b := tr(2, "b", 1)
	if q := va(t, p, b); q != "nuc" {
		t.Fatal(q)
	}
	b.Evita, b.Falto = map[string]string{"nuc": "x"}, true
	p.Devolver(b)
	if s := p.Evaluar(t0); len(s) != 1 || s[0].Maquina != "mac" {
		t.Errorf("%+v", s)
	}
	p.Quitar(b.clave())
	b.Prohibir = true
	p.Devolver(b)
	if s := p.Evaluar(t0); len(s) != 1 || s[0].Fin != SinOtro {
		t.Errorf("%+v", s)
	}
	x := tr(3, "c", 1)
	x.Herramientas, x.Comprueba = []string{"flutter"}, true
	if q := va(t, p, x); q != SinOtro {
		t.Error(q)
	}
	y := tr(4, "d", 1)
	y.Comprueba, m.SinUsar = true, true // con «Usar» apagado se comprueba igual, y se avisa
	if q := va(t, p, y); q != "mac" || y.Aviso == "" || y.Ultimo {
		t.Errorf("%s %q %v", q, y.Aviso, y.Ultimo)
	}
	m.SinUsar = false // con la CPU ocupada, también: con un núcleo, si no hay nada más en marcha
	p.Quitar(y.clave())
	p.MedirCPU(m, 100)
	z := tr(5, "e", 4)
	z.Comprueba = true
	if q := va(t, p, z); q != "mac" || !m.Frenada || z.Concedidos != 1 {
		t.Errorf("con la CPU ocupada: %q, frenada %v, %d núcleos", q, m.Frenada, z.Concedidos)
	}
}

// Con cualquier secuencia: nunca se pasa del presupuesto, nunca hay dos
// trabajos del mismo proyecto en un equipo y todo termina ejecutándose.
func TestInvariantes(t *testing.T) {
	for semilla := range 200 {
		r := rand.New(rand.NewSource(int64(semilla)))
		p, a, b, c := grupo(1+r.Intn(8), 1+r.Intn(8), 1+r.Intn(8))
		ms := []*Maquina{a, b, c}
		p.AlLibre = r.Intn(2) == 0
		quedan := func() (n int) {
			for _, m := range ms {
				n += len(m.trabajos)
			}
			return n + len(p.Cola)
		}
		ahora, hechos, arrived := t0, 0, map[int]time.Time{}
		for id := 1; id <= 60 || quedan() > 0; id++ {
			for _, m := range ms {
				p.MedirCPU(m, 10)
			}
			if id <= 60 {
				p.Encolar(tr(id, string(rune('a'+r.Intn(5))), 1+r.Intn(8)))
				for _, m := range ms {
					p.MedirCPU(m, r.Float64()*100)
				}
			}
			ahora = ahora.Add(time.Second)
			if id <= 60 {
				arrived[id] = ahora
			}
			for _, s := range p.Evaluar(ahora) {
				switch {
				case s.Reservando && r.Intn(3) == 0:
					p.Rechazar(s, Refusal{Reason: "no", Until: ahora.Add(2 * time.Second)}, ahora)
				case s.Reservando:
					p.Confirmar(s, s.Concedidos, nil, ahora)
				}
				if e, c := total(s.Waited), total(s.WithRoom); s.Maquina != "" && e != ahora.Sub(arrived[s.ID]) || c > e { // 0005, R-4
					t.Fatalf("semilla %d: #%d waited %s but the causes are %+v", semilla, s.ID, ahora.Sub(arrived[s.ID]), s.Waited)
				}
			}
			for _, m := range ms {
				repos := map[string]bool{}
				for _, x := range m.trabajos {
					if repos[x.Proyecto] || x.Concedidos < 1 || x.Concedidos > x.Pedidos || x.Maquina != m.Clave {
						t.Fatalf("semilla %d: %+v", semilla, x)
					}
					repos[x.Proyecto] = true
				}
				if m.EnUso() > m.Presupuesto {
					t.Fatalf("semilla %d: %d núcleos de %d", semilla, m.EnUso(), m.Presupuesto)
				}
				for k := range m.trabajos {
					if r.Intn(2) == 0 {
						p.Quitar(k)
						hechos++
					}
				}
			}
			if id > 5000 {
				t.Fatalf("semilla %d: la cola se quedó parada", semilla)
			}
		}
		if hechos != 60 {
			t.Fatalf("semilla %d: %d trabajos", semilla, hechos)
		}
	}
}

// Quien lanza sabe por qué no fue al primero de su orden.
func TestPorQueNoElPrimero(t *testing.T) {
	for que, c := range map[string]struct {
		pon   func(p *Plan, n *Maquina, x *Trabajo)
		antes string
	}{
		"va al primero": {func(*Plan, *Maquina, *Trabajo) {}, ""},
		"sin conexión":  {func(_ *Plan, n *Maquina, _ *Trabajo) { n.NoRecibe = "sin conexión" }, "nuc: sin conexión"},
		"apagado":       {func(_ *Plan, n *Maquina, _ *Trabajo) { n.SinUsar = true }, "nuc: no recibe trabajos"},
		"herramienta": {func(_ *Plan, n *Maquina, x *Trabajo) {
			x.Herramientas, n.Capacidades = []string{"uv"}, map[string]string{"node": ""}
		}, "nuc: no tiene uv"},
		"marcado": {func(_ *Plan, n *Maquina, x *Trabajo) {
			n.Marcas = []Marca{{Proyecto: x.Proyecto, Motivo: "allí falla 1 test y aquí pasa"}}
		}, "nuc: allí falla 1 test y aquí pasa"},
		"no cabe entero": {func(_ *Plan, _ *Maquina, x *Trabajo) { x.Pedidos = 4 }, "nuc no tenía sitio para todos los núcleos"},
	} {
		p, n, pc, m := grupo(3, 4, 4)
		pc.Capacidades = map[string]string{"uv": "", "node": ""}
		m.Capacidades = pc.Capacidades
		x := tr(1, "a", 1)
		c.pon(p, n, x)
		if va(t, p, x); x.Antes != c.antes {
			t.Errorf("%s: %q y no %q", que, x.Antes, c.antes)
		}
	}
}

// R-7 y R-20: las marcas son para mandar trabajo a otro equipo. En el que lo lanza vale lo
// que salga, y si solo queda él, corre en él.
func TestMarcaPropia(t *testing.T) {
	p, n, c, m := grupo(8, 8, 8)
	for _, x := range []*Maquina{n, c, m} {
		x.Marcas = []Marca{{Proyecto: "a", Runner: "vitest", Motivo: "falla"}}
	}
	if x := tr(1, "a", 2); va(t, p, x) != "mac" || !strings.Contains(x.Antes, "falla") {
		t.Errorf("%s: %s", x.Maquina, x.Antes)
	}
}

// R-7: un programa que aquí falta y nadie anuncia puede estar en otro.
func TestProgramaQueFaltaAqui(t *testing.T) {
	p, n, c, _ := grupo(8, 8, 8)
	x := tr(1, "a", 2)
	x.SinAqui = "cargo-nextest"
	if va(t, p, x) != "nuc" {
		t.Errorf("%s: %s", x.Maquina, x.Motivo)
	}
	p.Quitar(Clave{ID: 1})
	n.NoRecibe, c.SinUsar = "sin conexión", true
	y := tr(2, "a", 2) // nadie que probar: falla aquí y ahora, como sin trun
	y.SinAqui = "pyetst"
	if va(t, p, y) != "mac" || !strings.Contains(y.Asignado, "aquí falta pyetst") {
		t.Errorf("%s: %s", y.Maquina, y.Asignado)
	}
	z := tr(3, "b", 2) // ya se probó en otro
	z.SinAqui, z.Evita = "pyetst", map[string]string{"nuc": "no tiene pyetst"}
	if va(t, p, z) != SinOtro {
		t.Errorf("%s: %s", z.Maquina, z.Motivo)
	}
	p.Quitar(Clave{ID: 2})
	k := tr(4, "c", 2)
	k.SinAqui, k.Comprueba = "pytest", true
	if va(t, p, k) != SinOtro || k.Motivo != "aquí falta pytest" {
		t.Errorf("aquí no se puede comprobar: %s, %s", k.Fin, k.Motivo)
	}
}

// R-7: con --max-wait, el máximo es el suyo.
func TestMaximoPropio(t *testing.T) {
	for _, suyo := range []bool{false, true} {
		p, n, c, _ := grupo(8, 8, 8)
		n.NoRecibe, c.NoRecibe = "sin conexión", "sin conexión"
		x := tr(1, "a", 2)
		x.Requiere, x.SuEspera = []string{"linux"}, suyo
		if va(t, p, x) != "espera" {
			t.Fatal(x.Fin)
		}
		p.Evaluar(t0.Add(11 * time.Minute))
		if (x.Fin == "") != suyo {
			t.Errorf("suyo %v: %q", suyo, x.Fin)
		}
	}
}

// R-5 y R-8: lo que no puede salir corre aquí aunque «Usar» esté apagado, y se dice.
func TestNoPuedeSalir(t *testing.T) {
	p, _, _, m := grupo(8, 8, 8)
	m.SinUsar = true
	x := tr(1, "a", 2)
	x.Aqui = "reescribe ficheros del proyecto (-u)"
	if va(t, p, x) != "mac" || !strings.Contains(x.Aviso, "no puede salir de él: reescribe") {
		t.Errorf("%s: %q", x.Maquina, x.Aviso)
	}
	y := tr(2, "b", 2)
	y.Aqui = PorOrden
	if va(t, p, y) != "mac" || y.Aviso != "" {
		t.Errorf("con --local no hace falta decirlo: %q", y.Aviso)
	}
	z := tr(3, "c", 2)
	z.Aqui, z.Requiere = "recibe datos", []string{"linux"}
	if va(t, p, z) != SinCapacidad || !strings.Contains(z.Motivo, "aquí falta linux y no puede salir: recibe datos") {
		t.Errorf("%s: %s", z.Fin, z.Motivo)
	}
}

// R-22: si falló la copia, el motivo es ese y no el sitio.
func TestPorQueSeEvita(t *testing.T) {
	p, _, _, _ := grupo(8, 8, 8)
	x := tr(1, "a", 2)
	x.Evita = map[string]string{"nuc": "falló la copia"}
	if va(t, p, x) != "pc" || x.Antes != "nuc: falló la copia" {
		t.Errorf("%s: %q", x.Maquina, x.Antes)
	}
}
