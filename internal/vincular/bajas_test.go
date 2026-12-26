package vincular

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"trun/internal/canal"
	"trun/internal/grupo"
	"trun/internal/red"
)

func pareja(t *testing.T) *casa {
	c := nueva(t, "a", "b")
	if r := c.vincula("a", "b"); r[0].Fase != FaseHecho {
		t.Fatalf("%+v", r)
	}
	c.espera("b", "a b")
	return c
}

func (c *casa) cae(n, visto string) {
	c.t.Helper()
	k := c.eq[n].Yo()
	c.eq[n].parar()
	c.hasta(visto+" ve caer a "+n, 5*time.Second, func() bool { return !c.eq[visto].Situacion(k).Conectado })
}

func (c *casa) dir(n string) []string {
	return []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(c.eq[n].n.Puerto))}
}

// suplanta para el gestor de n y habla con su clave a mano, como un programa modificado.
func (c *casa) suplanta(n, con string) (*canal.Enlace, *canal.Identidad) {
	c.t.Helper()
	c.cae(n, con)
	id, err := canal.Identificar(filepath.Join(c.eq[n].Dir, "clave"))
	if err != nil {
		c.t.Fatal(err)
	}
	e, err := id.Marcar(context.Background(), c.dir(con), c.eq[con].Yo())
	if err != nil {
		c.t.Fatal(err)
	}
	e.Enviar(Cabecera{Tipo: tipoControl})
	e.Enviar(Msj{T: "latido", N: 1, Version: "1"})
	c.hasta("entra", 5*time.Second, func() bool { return c.eq[con].Situacion(c.eq[n].Yo()).Conectado })
	return e, id
}

// R-17: a quien se desvincula no le basta con decir que sigue dentro.
func TestEchadoNoVuelveSolo(t *testing.T) {
	t.Parallel()
	c := pareja(t)
	a, kb := c.eq["a"], c.eq["b"].Yo()
	e, _ := c.suplanta("b", "a")
	a.Quitar(kb, false)
	for m := (Msj{}); m.T != "baja"; {
		if err := e.Recibir(&m, 5*time.Second); err != nil {
			t.Fatal(err)
		}
	}
	d := a.Doc()
	d.Equipos[kb].Alta = d.Equipos[kb].Baja + 1
	d.Uniones["x/0"] = &grupo.Union{ID: "x", De: a.Yo(), A: kb, AltaDe: d.Equipos[a.Yo()].Alta, AltaA: d.Equipos[kb].Alta}
	e.Enviar(Msj{T: "grupo", Doc: d})
	time.Sleep(700 * time.Millisecond)
	if ve := c.ve("a"); ve != "a" {
		t.Errorf("a ve [%s]", ve)
	}
}

// CA-14 y CA-22: lo que estaba abierto se corta, y lo que pida después no se atiende.
func TestLaBajaCortaLoAbierto(t *testing.T) {
	t.Parallel()
	c := pareja(t)
	a, kb := c.eq["a"], c.eq["b"].Yo()
	var atendidas atomic.Int64
	a.Atender = func(e *canal.Enlace, _ Cabecera) { atendidas.Add(1); _, _ = io.Copy(e, e); e.Close() }
	uno := make([]byte, 1)
	_, id := c.suplanta("b", "a")
	abrir := func() *canal.Enlace {
		e, err := id.Marcar(context.Background(), c.dir("a"), a.Yo())
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	e, tarde := abrir(), abrir() // la segunda saluda antes de la baja y pide después
	e.Enviar(Cabecera{Tipo: "trabajo"})
	e.Write([]byte("0"))
	if _, err := io.ReadFull(e, uno); err != nil {
		t.Fatal(err)
	}
	a.Quitar(kb, false)
	e.SetDeadline(time.Now().Add(2 * time.Second))
	e.Write([]byte("x"))
	if _, err := io.ReadFull(e, uno); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("el trabajo abierto sigue: %v", err)
	}
	tarde.Enviar(Cabecera{Tipo: "trabajo"})
	var m Msj // si a no había terminado el saludo, le contesta que ya no está
	if err := tarde.Recibir(&m, 2*time.Second); err == nil && m.T != "baja" || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("la conexión que ya había saludado sigue: %+v %v", m, err)
	}
	if n := atendidas.Load(); n != 1 {
		t.Errorf("se atendieron %d", n)
	}
}

// R-16: a sale mientras b está dormido con la conexión abierta: se entera al volver.
func TestSalirConElOtroDormido(t *testing.T) {
	t.Parallel()
	c := pareja(t)
	a, dir := c.eq["a"], c.eq["b"].Dir
	e, _ := c.suplanta("b", "a") // conectado, pero ya no contesta
	a.Quitar(a.Yo(), false)
	time.Sleep(300 * time.Millisecond)
	e.Close()
	c.arrancar("b", dir)
	c.espera("b", "b")
}

// R-28: a no se enteró de que echaron a b. Se puede volver a vincular desde a.
func TestRevincularSinEnterarse(t *testing.T) {
	t.Parallel()
	c := trio(t)
	dirA := c.eq["a"].Dir
	c.cae("a", "c")
	c.eq["c"].Quitar(c.eq["b"].Yo(), false)
	c.espera("b", "b")
	c.eq["c"].parar()
	c.eq["c"].fuera.Store(true)
	c.arrancar("a", dirA)
	c.hasta("a se entera", 10*time.Second, func() bool { return c.eq["a"].Situacion(c.eq["b"].Yo()).Ajeno })
	if vs := c.elegir("a", "b"); !vs[0].SePuede() {
		t.Fatalf("%+v", vs)
	}
	if r := c.vincula("a", "b"); r[0].Fase != FaseHecho {
		t.Fatalf("%+v", r)
	}
	if len(strings.Fields(c.ve("b"))) != 3 {
		t.Errorf("b ve [%s]", c.ve("b"))
	}
}

// R-9: si lo que va a entrar ya no es lo que se enseñó, no se vincula.
func TestNoEntranOtros(t *testing.T) {
	t.Parallel()
	c := nueva(t, "a", "b", "c")
	vs := c.elegir("a", "b")
	c.vincula("b", "c")
	go func() {
		for len(c.eq["b"].Avisos()) == 0 {
			time.Sleep(20 * time.Millisecond)
		}
		c.eq["b"].Responder(c.eq["b"].Avisos()[0].ID, true)
	}()
	r := c.eq["a"].Vincular(context.Background(), vs, func(Paso) {})
	if r[0].Fase != FaseFallo || !strings.Contains(r[0].Detalle, "vuelve a mirar la lista") || c.ve("a") != "a" || len(strings.Fields(c.ve("b"))) != 2 {
		t.Errorf("%+v; a ve [%s], b ve [%s]", r, c.ve("a"), c.ve("b"))
	}
}

// R-19: con Tailscale parado en los dos, ninguno olvida cómo llegar al otro por él.
func TestTailscaleParadoEnLosDos(t *testing.T) {
	t.Parallel()
	c := pareja(t)
	c.falta = red.FaltaArrancar
	for _, x := range [][2]string{{"a", "b"}, {"b", "a"}} {
		c.eq[x[0]].mirarRed(true)
	}
	time.Sleep(300 * time.Millisecond)
	for _, x := range [][2]string{{"a", "b"}, {"b", "a"}} {
		if ds := c.eq[x[0]].Doc().Equipos[c.eq[x[1]].Yo()].Ficha.V.Direcciones; !slices.ContainsFunc(ds, red.DeTailscale) {
			t.Errorf("%s ya solo sabe %v", x[0], ds)
		}
	}
}

// CA-27: los ajustes cambiados que ya traía un equipo llegan también a quien estaba
// apagado, y los equipos no se los cambian unos a otros sin fin.
func TestAjustesQueTraia(t *testing.T) {
	t.Parallel()
	c := nuevaRara(t, "a", "a", "b", "c", "d")
	c.vincula("a", "b")
	c.vincula("c", "d")
	c.espera("d", "c d")
	dir := c.eq["d"].Dir
	c.cae("d", "c")
	c.vincula("a", "c")
	c.arrancar("d", dir)
	c.hasta("todos con los de a", 10*time.Second, func() bool {
		return !slices.ContainsFunc([]string{"a", "b", "c", "d"}, func(n string) bool { return c.eq[n].Doc().Ajustes["cpu"].V != "[60,50]" })
	})
	time.Sleep(500 * time.Millisecond)
	var n atomic.Int64
	c.eq["a"].mu.Lock()
	c.eq["a"].AlCambiar = func() { n.Add(1) }
	c.eq["a"].mu.Unlock()
	time.Sleep(1500 * time.Millisecond)
	if n.Load() > 0 {
		t.Errorf("%d cambios sin que nadie tocara nada", n.Load())
	}
}

// R-28: b echa a quien lo presentó a c antes de que c lo conociera. b lo dice, y
// volviéndolo a vincular c deja de aceptar al echado.
func TestSinPresentar(t *testing.T) {
	t.Parallel()
	c := nueva(t, "a", "b", "c")
	c.vincula("a", "c")
	c.espera("c", "a c")
	dir, kc := c.eq["c"].Dir, c.eq["c"].Yo()
	c.cae("c", "a")
	c.vincula("a", "b")
	c.espera("b", "a c b")
	c.eq["b"].Quitar(c.eq["a"].Yo(), false)
	c.espera("a", "a")
	c.eq["a"].parar()
	c.arrancar("c", dir)
	c.hasta("b se da cuenta", 40*time.Second, func() bool { return c.eq["b"].Situacion(kc).Ajeno })
	if r := c.vincula("b", "c"); r[0].Fase != FaseHecho {
		t.Fatalf("%+v", r)
	}
	c.espera("c", c.ve("b"))
	if c.eq["c"].reconoce(c.eq["a"].Yo()) != canal.DeBaja || c.eq["b"].Situacion(kc).Ajeno {
		t.Error("c sigue aceptando al echado")
	}
}

// Quien sale cuenta lo que sabe: b y c, que no se conocían, siguen juntos.
func TestSalirPresentando(t *testing.T) {
	t.Parallel()
	c := nueva(t, "a", "b", "c")
	c.vincula("a", "c")
	c.espera("c", "a c")
	dir := c.eq["c"].Dir
	c.cae("c", "a")
	c.vincula("a", "b")
	c.espera("b", "a c b")
	c.eq["a"].Quitar(c.eq["a"].Yo(), false)
	c.espera("b", "c b")
	if av := c.eq["b"].Avisos(); len(av) != 1 || av[0].Quien != "a" { // quien lo vinculó ya no está
		t.Errorf("%+v", av)
	}
	c.arrancar("c", dir)
	c.espera("c", "c b")
}

func TestGrupoPerdido(t *testing.T) {
	t.Parallel()
	c := pareja(t)
	dir := c.eq["b"].Dir
	c.cae("b", "a")
	os.WriteFile(filepath.Join(dir, "grupo.json"), []byte("{roto"), 0o600)
	c.arrancar("b", dir)
	if r := c.vincula("a", "b"); r[0].Fase != FaseHecho {
		t.Fatalf("%+v", r)
	}
	c.espera("b", "a b")
	if _, err := os.Stat(filepath.Join(dir, "grupo.roto.json")); err != nil {
		t.Error(err)
	}
	// Un fallo del disco no es lo mismo: no se empieza de cero.
	c.cae("b", "a")
	os.Remove(filepath.Join(dir, "grupo.json"))
	os.Mkdir(filepath.Join(dir, "grupo.json"), 0o700)
	if err := (&Gestor{Dir: dir, Nombre: "b", Log: func(string, ...any) {}}).Preparar(context.Background(), 1, nil, nil); err == nil {
		t.Error("empieza solo aunque no pueda leer su grupo")
	}
}

// CA-25: una baja de antes de volver a vincularse no echa a quien volvió.
func TestBajaAntigua(t *testing.T) {
	t.Parallel()
	c := pareja(t)
	b := c.eq["b"]
	c.eq["a"].Quitar(b.Yo(), false)
	c.espera("b", "b")
	vieja := grupo.Rechazo{Motivo: grupo.Desvinculado, Baja: b.Doc().Equipos[b.Yo()].Baja}
	c.vincula("a", "b")
	c.espera("b", "a b")
	e, _ := c.suplanta("a", "b")
	e.Enviar(Msj{T: "baja", Rechazo: &vieja})
	time.Sleep(500 * time.Millisecond)
	if c.ve("b") != "a b" {
		t.Errorf("b ve [%s]", c.ve("b"))
	}
	if b.borrado.Load() { // CA-22: solo si se marcó
		t.Error("borró las copias sin que se lo pidieran")
	}
}

// CA-9: si el otro se cae a mitad de la unión, no queda nada a medias.
func TestSeCortaAMitad(t *testing.T) {
	t.Parallel()
	c := nueva(t, "a", "b")
	vs := c.elegir("a", "b")
	dir, doc, nombre := c.eq["b"].Dir, c.eq["b"].presentarse(), c.eq["b"].Yo()
	c.eq["b"].parar()
	id, _ := canal.Identificar(filepath.Join(dir, "clave"))
	s := &canal.Servidor{ID: id, Reconoce: func(string) canal.Trato { return canal.Desconocida }, Quien: c.eq["b"].Quien,
		Atender: func(e *canal.Enlace) {
			var m Msj
			for e.Recibir(&m, time.Second) == nil && m.T != "hecho" {
				if m.T == "vincular" {
					e.Enviar(Msj{T: "acepto", Presente: doc})
				}
			}
			e.Close()
		}}
	defer s.Escuchar(nil)
	c.hasta("ocupa su sitio", 5*time.Second, func() bool { return s.Escuchar(c.dir("b")) == nil })
	if r := c.eq["a"].Vincular(context.Background(), vs, func(Paso) {}); r[0].Fase != FaseFallo || c.ve("a") != "a" {
		t.Errorf("%+v; a ve [%s] (b es %s)", r, c.ve("a"), nombre)
	}
}

// CA-20: a los cinco minutos se deja de esperar a que lo acepten.
func TestNadieAcepta(t *testing.T) {
	t.Parallel()
	c := nueva(t, "a", "b")
	if c.eq["b"].Plazo != 5*time.Minute {
		t.Errorf("espera %s", c.eq["b"].Plazo)
	}
	c.eq["b"].Plazo = 300 * time.Millisecond
	r := c.eq["a"].Vincular(context.Background(), c.elegir("a", "b"), func(Paso) {})
	if r[0].Fase != FaseFallo || len(c.eq["b"].Avisos()) != 0 || c.ve("a") != "a" {
		t.Errorf("%+v", r)
	}
}

// R-22 y CA-12: a solo llega a b por Tailscale; b marca por la wifi y se usa esa.
func TestMarcaElOtro(t *testing.T) {
	t.Parallel()
	c := pareja(t)
	a, b := c.eq["a"], c.eq["b"]
	l := b.Local
	b.mu.Lock()
	b.Local = func(p int) red.Local {
		r := l(p)
		r.Direcciones = []string{"[::1]:1"}
		return r
	}
	b.mu.Unlock()
	b.mirarRed(true)
	c.hasta("a sabe la nueva", 5*time.Second, func() bool {
		return slices.Contains(a.Doc().Equipos[b.Yo()].Ficha.V.Direcciones, "[::1]:1")
	})
	c.hasta("control por la wifi", 5*time.Second, func() bool { return a.Situacion(b.Yo()).Red == red.Wifi })
	visto := make(chan string, 1)
	b.Atender = func(e *canal.Enlace, h Cabecera) { visto <- e.Red + " " + h.Tipo; e.Close() }
	e, err := a.Abrir(context.Background(), b.Yo(), Cabecera{Tipo: "copia"})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if v := <-visto; e.Red != red.Wifi || v != red.Wifi+" copia" {
		t.Errorf("por %s; allí, %s", e.Red, v)
	}
}

// R-9 y CA-27: al marcar varios, los ajustes que quedan son los que se dijeron, acepte
// quien acepte antes, y el orden también.
func TestVariosALaVez(t *testing.T) {
	t.Parallel()
	for _, primero := range []string{"b", "c", "d"} {
		t.Run("acepta antes "+primero, func(t *testing.T) {
			t.Parallel()
			c := nuevaRara(t, "c", "a", "b", "c", "d")
			vs := c.elegir("a", "b", "c", "d")
			p := c.eq["a"].Previo(vs)
			if p.AjustesDe != "c" {
				t.Errorf("dice que serán los de %s", p.AjustesDe)
			}
			fin := make(chan []Paso)
			go func() { fin <- c.eq["a"].Vincular(context.Background(), vs, func(Paso) {}) }()
			acepta := func(n string) {
				c.hasta(n+" pregunta", 5*time.Second, func() bool { return len(c.eq[n].Avisos()) > 0 })
				c.eq[n].Responder(c.eq[n].Avisos()[0].ID, true)
			}
			acepta(primero)
			c.hasta("entra el primero", 5*time.Second, func() bool { return len(strings.Fields(c.ve("a"))) == 2 })
			for _, n := range []string{"d", "c", "b"} {
				if n != primero {
					acepta(n)
				}
			}
			<-fin
			for _, n := range []string{"a", "b", "c", "d"} {
				c.espera(n, strings.Join(p.Equipos, " "))
				if v := c.eq[n].Doc().Ajustes["cpu"].V; v != "[60,50]" {
					t.Errorf("%s tiene %s", n, v)
				}
			}
		})
	}
}

// R-9: dos que ya son un grupo: basta con aceptar en uno.
func TestDosQueYaEstabanJuntos(t *testing.T) {
	t.Parallel()
	c := nueva(t, "a", "b", "d")
	c.vincula("b", "d")
	c.espera("d", "b d")
	c.eq["d"].CerrarAviso(c.eq["d"].Avisos()[0].ID)
	go func() {
		for len(c.eq["b"].Avisos()) == 0 || len(c.eq["d"].Avisos()) == 0 {
			time.Sleep(20 * time.Millisecond)
		}
		c.eq["b"].Responder(c.eq["b"].Avisos()[0].ID, true)
	}()
	r := c.eq["a"].Vincular(context.Background(), c.elegir("a", "b", "d"), func(Paso) {})
	if r[0].Fase != FaseHecho || r[1].Fase != FaseHecho {
		t.Fatalf("%+v", r)
	}
	c.hasta("se retira la pregunta", 5*time.Second, func() bool {
		return !slices.ContainsFunc(c.eq["d"].Avisos(), func(x Aviso) bool { return x.Tipo == AvisoSolicitud })
	})
}

// CA-8 y CA-27: quien deshace una vinculación vuelve a sus ajustes, y si eran los de
// fábrica no cuentan como suyos al vincular otra vez.
func TestDeshacerDevuelveLosAjustes(t *testing.T) {
	t.Parallel()
	c := nuevaRara(t, "a", "a", "b")
	cpu := func(n string) string { return c.eq[n].Doc().Ajustes["cpu"].V }
	suyos := cpu("b")
	c.vincula("a", "b")
	c.hasta("b con los de a", 5*time.Second, func() bool { return cpu("b") == "[60,50]" })
	c.eq["b"].NoHeSidoYo(c.eq["b"].Avisos()[0].Union)
	c.espera("a", "a")
	if cpu("b") != suyos || cpu("a") != "[60,50]" {
		t.Errorf("b=%s a=%s", cpu("b"), cpu("a"))
	}
	c.eq["a"].parar() // un intento que falla no lo vuelve a abrir
	c.eq["b"].Vincular(context.Background(), []Vecino{{ID: "id-a", Nombre: "a", nodo: red.Nodo{EnLinea: true, IPs: []string{"127.0.0.1"}, Puerto: 1}}}, func(Paso) {})
	if !c.eq["b"].presentarse().Cerrado {
		t.Error("un intento fallido lo ha vuelto a abrir")
	}
	c.arrancar("a", c.eq["a"].Dir)
	if r := c.vincula("b", "a"); r[0].Fase != FaseHecho {
		t.Fatalf("%+v", r)
	}
	if cpu("b") != "[60,50]" || c.eq["b"].presentarse().Cerrado {
		t.Errorf("quedan %s", cpu("b"))
	}
}

// Al cambiar de red se vuelve a probar ya, sin esperar al siguiente intento.
func TestVolverAProbar(t *testing.T) { // R-21
	t.Parallel()
	c := pareja(t)
	a, kb := c.eq["a"], c.eq["b"].Yo()
	dir := c.eq["b"].Dir
	c.cae("b", "a")
	time.Sleep(4 * time.Second) // la espera entre intentos ya es larga
	c.arrancar("b", dir)
	a.mu.Lock()
	avisar(a.persigue[kb])
	a.mu.Unlock()
	c.hasta("vuelve", 3*time.Second, func() bool { return a.Situacion(kb).Conectado })
}
