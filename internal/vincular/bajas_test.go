package link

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

func pair(t *testing.T) *homeDir {
	c := newer(t, "a", "b")
	if r := c.linkTo("a", "b"); r[0].Phase != PhaseDone {
		t.Fatalf("%+v", r)
	}
	c.waits("b", "a b")
	return c
}

func (c *homeDir) drops(n, seenOne string) {
	c.t.Helper()
	k := c.eq[n].Yo()
	c.eq[n].stop()
	c.until(seenOne+" ve caer a "+n, 5*time.Second, func() bool { return !c.eq[seenOne].Situation(k).Connected })
}

func (c *homeDir) dir(n string) []string {
	return []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(c.eq[n].n.Port))}
}

// suplanta para el gestor de n y habla con su clave a mano, como un programa modificado.
func (c *homeDir) impersonates(n, con string) (*channel.Conn, *channel.Identity) {
	c.t.Helper()
	c.drops(n, con)
	id, err := channel.Identify(filepath.Join(c.eq[n].Dir, "clave"))
	if err != nil {
		c.t.Fatal(err)
	}
	e, err := id.MarkIt(context.Background(), c.dir(con), c.eq[con].Yo())
	if err != nil {
		c.t.Fatal(err)
	}
	e.Send(Header{Kind: controlKind})
	e.Send(Msj{T: "latido", N: 1, Version: "1"})
	c.until("entra", 5*time.Second, func() bool { return c.eq[con].Situation(c.eq[n].Yo()).Connected })
	return e, id
}

// R-17: a quien se desvincula no le basta con decir que sigue dentro.
func TestEchadoNoVuelveSolo(t *testing.T) {
	t.Parallel()
	c := pair(t)
	a, kb := c.eq["a"], c.eq["b"].Yo()
	e, _ := c.impersonates("b", "a")
	a.Remove(kb, false)
	for m := (Msj{}); m.T != "baja"; {
		if err := e.Receive(&m, 5*time.Second); err != nil {
			t.Fatal(err)
		}
	}
	d := a.Doc()
	d.Peers[kb].Joined = d.Peers[kb].Removal + 1
	d.Unions["x/0"] = &group.Union{ID: "x", De: a.Yo(), A: kb, JoinFrom: d.Peers[a.Yo()].Joined, JoinTo: d.Peers[kb].Joined}
	e.Send(Msj{T: "grupo", Doc: d})
	time.Sleep(700 * time.Millisecond)
	if ve := c.ve("a"); ve != "a" {
		t.Errorf("a ve [%s]", ve)
	}
}

// CA-14 y CA-22: lo que estaba abierto se corta, y lo que pida después no se atiende.
func TestLaBajaCortaLoAbierto(t *testing.T) {
	t.Parallel()
	c := pair(t)
	a, kb := c.eq["a"], c.eq["b"].Yo()
	var served atomic.Int64
	a.Serve = func(e *channel.Conn, _ Header) { served.Add(1); _, _ = io.Copy(e, e); e.Close() }
	one := make([]byte, 1)
	_, id := c.impersonates("b", "a")
	open := func() *channel.Conn {
		e, err := id.MarkIt(context.Background(), c.dir("a"), a.Yo())
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	e, late := open(), open() // la segunda saluda antes de la baja y pide después
	e.Send(Header{Kind: "trabajo"})
	e.Write([]byte("0"))
	if _, err := io.ReadFull(e, one); err != nil {
		t.Fatal(err)
	}
	a.Remove(kb, false)
	e.SetDeadline(time.Now().Add(2 * time.Second))
	e.Write([]byte("x"))
	if _, err := io.ReadFull(e, one); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("el trabajo abierto sigue: %v", err)
	}
	late.Send(Header{Kind: "trabajo"})
	var m Msj // si a no había terminado el saludo, le contesta que ya no está
	if err := late.Receive(&m, 2*time.Second); err == nil && m.T != "baja" || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("la conexión que ya había saludado sigue: %+v %v", m, err)
	}
	if n := served.Load(); n != 1 {
		t.Errorf("se atendieron %d", n)
	}
}

// R-16: a sale mientras b está dormido con la conexión abierta: se entera al volver.
func TestSalirConElOtroDormido(t *testing.T) {
	t.Parallel()
	c := pair(t)
	a, dir := c.eq["a"], c.eq["b"].Dir
	e, _ := c.impersonates("b", "a") // conectado, pero ya no contesta
	a.Remove(a.Yo(), false)
	time.Sleep(300 * time.Millisecond)
	e.Close()
	c.start("b", dir)
	c.waits("b", "b")
}

// R-28: a no se enteró de que echaron a b. Se puede volver a vincular desde a.
func TestRevincularSinEnterarse(t *testing.T) {
	t.Parallel()
	c := threeOf(t)
	dirA := c.eq["a"].Dir
	c.drops("a", "c")
	c.eq["c"].Remove(c.eq["b"].Yo(), false)
	c.waits("b", "b")
	c.eq["c"].stop()
	c.eq["c"].away.Store(true)
	c.start("a", dirA)
	c.until("a se entera", 10*time.Second, func() bool { return c.eq["a"].Situation(c.eq["b"].Yo()).Guest })
	if vs := c.choose("a", "b"); !vs[0].CanBe() {
		t.Fatalf("%+v", vs)
	}
	if r := c.linkTo("a", "b"); r[0].Phase != PhaseDone {
		t.Fatalf("%+v", r)
	}
	if len(strings.Fields(c.ve("b"))) != 3 {
		t.Errorf("b ve [%s]", c.ve("b"))
	}
}

// R-9: si lo que va a entrar ya no es lo que se enseñó, no se vincula.
func TestNoEntranOtros(t *testing.T) {
	t.Parallel()
	c := newer(t, "a", "b", "c")
	vs := c.choose("a", "b")
	c.linkTo("b", "c")
	go func() {
		for len(c.eq["b"].Notices()) == 0 {
			time.Sleep(20 * time.Millisecond)
		}
		c.eq["b"].Answer(c.eq["b"].Notices()[0].ID, true)
	}()
	r := c.eq["a"].Link(context.Background(), vs, func(Step) {})
	if r[0].Phase != PhaseFailed || !strings.Contains(r[0].Detail, "vuelve a mirar la lista") || c.ve("a") != "a" || len(strings.Fields(c.ve("b"))) != 2 {
		t.Errorf("%+v; a ve [%s], b ve [%s]", r, c.ve("a"), c.ve("b"))
	}
}

// R-19: con Tailscale parado en los dos, ninguno olvida cómo llegar al otro por él.
func TestTailscaleParadoEnLosDos(t *testing.T) {
	t.Parallel()
	c := pair(t)
	c.missing = network.NeedsStart
	for _, x := range [][2]string{{"a", "b"}, {"b", "a"}} {
		c.eq[x[0]].lookNetwork(true)
	}
	time.Sleep(300 * time.Millisecond)
	for _, x := range [][2]string{{"a", "b"}, {"b", "a"}} {
		if ds := c.eq[x[0]].Doc().Peers[c.eq[x[1]].Yo()].Card.V.Addresses; !slices.ContainsFunc(ds, network.OfTailscale) {
			t.Errorf("%s ya solo sabe %v", x[0], ds)
		}
	}
}

// CA-27: los ajustes cambiados que ya traía un equipo llegan también a quien estaba
// apagado, y los equipos no se los cambian unos a otros sin fin.
func TestAjustesQueTraia(t *testing.T) {
	t.Parallel()
	c := oddNew(t, "a", "a", "b", "c", "d")
	c.linkTo("a", "b")
	c.linkTo("c", "d")
	c.waits("d", "c d")
	dir := c.eq["d"].Dir
	c.drops("d", "c")
	c.linkTo("a", "c")
	c.start("d", dir)
	c.until("todos con los de a", 10*time.Second, func() bool {
		return !slices.ContainsFunc([]string{"a", "b", "c", "d"}, func(n string) bool { return c.eq[n].Doc().Settings["cpu"].V != "[60,50]" })
	})
	time.Sleep(500 * time.Millisecond)
	var n atomic.Int64
	c.eq["a"].mu.Lock()
	c.eq["a"].OnChange = func() { n.Add(1) }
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
	c := newer(t, "a", "b", "c")
	c.linkTo("a", "c")
	c.waits("c", "a c")
	dir, kc := c.eq["c"].Dir, c.eq["c"].Yo()
	c.drops("c", "a")
	c.linkTo("a", "b")
	c.waits("b", "a c b")
	c.eq["b"].Remove(c.eq["a"].Yo(), false)
	c.waits("a", "a")
	c.eq["a"].stop()
	c.start("c", dir)
	c.until("b se da cuenta", 40*time.Second, func() bool { return c.eq["b"].Situation(kc).Guest })
	if r := c.linkTo("b", "c"); r[0].Phase != PhaseDone {
		t.Fatalf("%+v", r)
	}
	c.waits("c", c.ve("b"))
	if c.eq["c"].recognizes(c.eq["a"].Yo()) != channel.OfRemoval || c.eq["b"].Situation(kc).Guest {
		t.Error("c sigue aceptando al echado")
	}
}

// Quien sale cuenta lo que sabe: b y c, que no se conocían, siguen juntos.
func TestSalirPresentando(t *testing.T) {
	t.Parallel()
	c := newer(t, "a", "b", "c")
	c.linkTo("a", "c")
	c.waits("c", "a c")
	dir := c.eq["c"].Dir
	c.drops("c", "a")
	c.linkTo("a", "b")
	c.waits("b", "a c b")
	c.eq["a"].Remove(c.eq["a"].Yo(), false)
	c.waits("b", "c b")
	if av := c.eq["b"].Notices(); len(av) != 1 || av[0].Who != "a" { // quien lo vinculó ya no está
		t.Errorf("%+v", av)
	}
	c.start("c", dir)
	c.waits("c", "c b")
}

func TestGrupoPerdido(t *testing.T) {
	t.Parallel()
	c := pair(t)
	dir := c.eq["b"].Dir
	c.drops("b", "a")
	os.WriteFile(filepath.Join(dir, "grupo.json"), []byte("{roto"), 0o600)
	c.start("b", dir)
	if r := c.linkTo("a", "b"); r[0].Phase != PhaseDone {
		t.Fatalf("%+v", r)
	}
	c.waits("b", "a b")
	if _, err := os.Stat(filepath.Join(dir, "grupo.roto.json")); err != nil {
		t.Error(err)
	}
	// Un fallo del disco no es lo mismo: no se empieza de cero.
	c.drops("b", "a")
	os.Remove(filepath.Join(dir, "grupo.json"))
	os.Mkdir(filepath.Join(dir, "grupo.json"), 0o700)
	if err := (&Manager{Dir: dir, Name: "b", Log: func(string, ...any) {}}).Prepare(context.Background(), 1, nil, nil); err == nil {
		t.Error("empieza solo aunque no pueda leer su grupo")
	}
}

// CA-25: una baja de antes de volver a vincularse no echa a quien volvió.
func TestBajaAntigua(t *testing.T) {
	t.Parallel()
	c := pair(t)
	b := c.eq["b"]
	c.eq["a"].Remove(b.Yo(), false)
	c.waits("b", "b")
	oldOne := group.Rejection{Reason: group.Unlinked, Removal: b.Doc().Peers[b.Yo()].Removal}
	c.linkTo("a", "b")
	c.waits("b", "a b")
	e, _ := c.impersonates("a", "b")
	e.Send(Msj{T: "baja", Rejection: &oldOne})
	time.Sleep(500 * time.Millisecond)
	if c.ve("b") != "a b" {
		t.Errorf("b ve [%s]", c.ve("b"))
	}
	if b.deleted.Load() { // CA-22: solo si se marcó
		t.Error("borró las copias sin que se lo pidieran")
	}
}

// CA-9: si el otro se cae a mitad de la unión, no queda nada a medias.
func TestSeCortaAMitad(t *testing.T) {
	t.Parallel()
	c := newer(t, "a", "b")
	vs := c.choose("a", "b")
	dir, doc, name := c.eq["b"].Dir, c.eq["b"].introduceItself(), c.eq["b"].Yo()
	c.eq["b"].stop()
	id, _ := channel.Identify(filepath.Join(dir, "clave"))
	s := &channel.Server{ID: id, Recognizes: func(string) channel.Treatment { return channel.Unknown }, Who: c.eq["b"].Who,
		Serve: func(e *channel.Conn) {
			var m Msj
			for e.Receive(&m, time.Second) == nil && m.T != "hecho" {
				if m.T == "vincular" {
					e.Send(Msj{T: "acepto", Present: doc})
				}
			}
			e.Close()
		}}
	defer s.Listen(nil)
	c.until("ocupa su sitio", 5*time.Second, func() bool { return s.Listen(c.dir("b")) == nil })
	if r := c.eq["a"].Link(context.Background(), vs, func(Step) {}); r[0].Phase != PhaseFailed || c.ve("a") != "a" {
		t.Errorf("%+v; a ve [%s] (b es %s)", r, c.ve("a"), name)
	}
}

// CA-20: a los cinco minutos se deja de esperar a que lo acepten.
func TestNadieAcepta(t *testing.T) {
	t.Parallel()
	c := newer(t, "a", "b")
	if c.eq["b"].Deadline != 5*time.Minute {
		t.Errorf("espera %s", c.eq["b"].Deadline)
	}
	c.eq["b"].Deadline = 300 * time.Millisecond
	r := c.eq["a"].Link(context.Background(), c.choose("a", "b"), func(Step) {})
	if r[0].Phase != PhaseFailed || len(c.eq["b"].Notices()) != 0 || c.ve("a") != "a" {
		t.Errorf("%+v", r)
	}
}

// R-22 y CA-12: a solo llega a b por Tailscale; b marca por la wifi y se usa esa.
func TestMarcaElOtro(t *testing.T) {
	t.Parallel()
	c := pair(t)
	a, b := c.eq["a"], c.eq["b"]
	l := b.Local
	b.mu.Lock()
	b.Local = func(p int) network.Local {
		r := l(p)
		r.Addresses = []string{"[::1]:1"}
		return r
	}
	b.mu.Unlock()
	b.lookNetwork(true)
	c.until("a sabe la nueva", 5*time.Second, func() bool {
		return slices.Contains(a.Doc().Peers[b.Yo()].Card.V.Addresses, "[::1]:1")
	})
	c.until("control por la wifi", 5*time.Second, func() bool { return a.Situation(b.Yo()).Network == network.Wifi })
	seenOne := make(chan string, 1)
	b.Serve = func(e *channel.Conn, h Header) { seenOne <- e.Network + " " + h.Kind; e.Close() }
	e, err := a.Open(context.Background(), b.Yo(), Header{Kind: "copia"})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if v := <-seenOne; e.Network != network.Wifi || v != network.Wifi+" copia" {
		t.Errorf("por %s; allí, %s", e.Network, v)
	}
}

// R-9 y CA-27: al marcar varios, los ajustes que quedan son los que se dijeron, acepte
// quien acepte antes, y el orden también.
func TestVariosALaVez(t *testing.T) {
	t.Parallel()
	for _, first := range []string{"b", "c", "d"} {
		t.Run("acepta antes "+first, func(t *testing.T) {
			t.Parallel()
			c := oddNew(t, "c", "a", "b", "c", "d")
			vs := c.choose("a", "b", "c", "d")
			p := c.eq["a"].Previous(vs)
			if p.SettingsOf != "c" {
				t.Errorf("dice que serán los de %s", p.SettingsOf)
			}
			end := make(chan []Step)
			go func() { end <- c.eq["a"].Link(context.Background(), vs, func(Step) {}) }()
			accepts := func(n string) {
				c.until(n+" pregunta", 5*time.Second, func() bool { return len(c.eq[n].Notices()) > 0 })
				c.eq[n].Answer(c.eq[n].Notices()[0].ID, true)
			}
			accepts(first)
			c.until("entra el primero", 5*time.Second, func() bool { return len(strings.Fields(c.ve("a"))) == 2 })
			for _, n := range []string{"d", "c", "b"} {
				if n != first {
					accepts(n)
				}
			}
			<-end
			for _, n := range []string{"a", "b", "c", "d"} {
				c.waits(n, strings.Join(p.Peers, " "))
				if v := c.eq[n].Doc().Settings["cpu"].V; v != "[60,50]" {
					t.Errorf("%s tiene %s", n, v)
				}
			}
		})
	}
}

// R-9: dos que ya son un grupo: basta con aceptar en uno.
func TestDosQueYaEstabanJuntos(t *testing.T) {
	t.Parallel()
	c := newer(t, "a", "b", "d")
	c.linkTo("b", "d")
	c.waits("d", "b d")
	c.eq["d"].DismissNotice(c.eq["d"].Notices()[0].ID)
	go func() {
		for len(c.eq["b"].Notices()) == 0 || len(c.eq["d"].Notices()) == 0 {
			time.Sleep(20 * time.Millisecond)
		}
		c.eq["b"].Answer(c.eq["b"].Notices()[0].ID, true)
	}()
	r := c.eq["a"].Link(context.Background(), c.choose("a", "b", "d"), func(Step) {})
	if r[0].Phase != PhaseDone || r[1].Phase != PhaseDone {
		t.Fatalf("%+v", r)
	}
	c.until("se retira la pregunta", 5*time.Second, func() bool {
		return !slices.ContainsFunc(c.eq["d"].Notices(), func(x Notice) bool { return x.Kind == NoticeRequest })
	})
}

// CA-8 y CA-27: quien deshace una vinculación vuelve a sus ajustes, y si eran los de
// fábrica no cuentan como suyos al vincular otra vez.
func TestDeshacerDevuelveLosAjustes(t *testing.T) {
	t.Parallel()
	c := oddNew(t, "a", "a", "b")
	cpu := func(n string) string { return c.eq[n].Doc().Settings["cpu"].V }
	hisOnes := cpu("b")
	c.linkTo("a", "b")
	c.until("b con los de a", 5*time.Second, func() bool { return cpu("b") == "[60,50]" })
	c.eq["b"].WasNotMe(c.eq["b"].Notices()[0].Union)
	c.waits("a", "a")
	if cpu("b") != hisOnes || cpu("a") != "[60,50]" {
		t.Errorf("b=%s a=%s", cpu("b"), cpu("a"))
	}
	c.eq["a"].stop() // un intento que falla no lo vuelve a abrir
	c.eq["b"].Link(context.Background(), []Neighbour{{ID: "id-a", Name: "a", peerNode: network.PeerNode{OnlineState: true, IPs: []string{"127.0.0.1"}, Port: 1}}}, func(Step) {})
	if !c.eq["b"].introduceItself().Closed {
		t.Error("un intento fallido lo ha vuelto a abrir")
	}
	c.start("a", c.eq["a"].Dir)
	if r := c.linkTo("b", "a"); r[0].Phase != PhaseDone {
		t.Fatalf("%+v", r)
	}
	if cpu("b") != "[60,50]" || c.eq["b"].introduceItself().Closed {
		t.Errorf("quedan %s", cpu("b"))
	}
}

// Al cambiar de red se vuelve a probar ya, sin esperar al siguiente intento.
func TestVolverAProbar(t *testing.T) { // R-21
	t.Parallel()
	c := pair(t)
	a, kb := c.eq["a"], c.eq["b"].Yo()
	dir := c.eq["b"].Dir
	c.drops("b", "a")
	time.Sleep(4 * time.Second) // la espera entre intentos ya es larga
	c.start("b", dir)
	a.mu.Lock()
	warn(a.chases[kb])
	a.mu.Unlock()
	c.until("vuelve", 3*time.Second, func() bool { return a.Situation(kb).Connected })
}
