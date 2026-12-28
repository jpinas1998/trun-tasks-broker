package vincular

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"trun/internal/config"
	"trun/internal/grupo"
	"trun/internal/red"
)

// Aquí Tailscale es 127.0.0.1 y la wifi, [::1]; cada equipo tiene su puerto.
func TestMain(m *testing.M) {
	d, _ := os.MkdirTemp("", "trun-vincular")
	ts := filepath.Join(d, "tailscale")
	os.WriteFile(ts, []byte("#!/bin/sh\necho '{\"BackendState\":\"Running\",\"Self\":{\"ID\":\"yo\",\"UserID\":1,\"TailscaleIPs\":[\"127.0.0.1\"]}}'"), 0o755)
	os.Setenv("TRUN_TAILSCALE", ts)
	red.MiCuenta(context.Background())
	c := m.Run()
	os.RemoveAll(d)
	os.Exit(c)
}

type casa struct {
	t       *testing.T
	eq      map[string]*equipo
	nombre  []string
	ajena   atomic.Bool // las conexiones que llegan son de otra cuenta
	missing string
	raro    string // el equipo que venía con otros ajustes
}

type equipo struct {
	*Gestor
	n       red.Nodo
	parar   context.CancelFunc
	fuera   atomic.Bool // no sale como en línea
	borrado atomic.Bool
}

var ultimoPuerto atomic.Int32

func puertoLibre(t *testing.T) int {
	// Fuera del rango que el sistema reparte: una conexión de otra prueba podría quedárselo
	// entre que se elige y que se abre.
	for range 2000 {
		p := 8000 + (os.Getpid()%24*500+int(ultimoPuerto.Add(1)))%12000
		l, err := net.Listen("tcp", fmt.Sprintf(":%d", p))
		if err == nil {
			l.Close()
			return p
		}
	}
	t.Fatal("no hay puertos libres")
	return 0
}

func nueva(t *testing.T, nombres ...string) *casa { return nuevaRara(t, "", nombres...) }

// nuevaRara: el equipo raro venía con los ajustes cambiados.
func nuevaRara(t *testing.T, raro string, nombres ...string) *casa {
	c := &casa{t: t, eq: map[string]*equipo{}, nombre: nombres, raro: raro}
	for _, n := range nombres {
		c.eq[n] = &equipo{n: red.Nodo{ID: "id-" + n, Name: n, Sistema: "linux", IPs: []string{"127.0.0.1"}, EnLinea: true, Puerto: puertoLibre(t)}}
	}
	for _, n := range nombres {
		c.arrancar(n, carpeta(t))
	}
	return c
}

// carpeta se borra al acabar, aunque a un equipo ya parado le quede algo por guardar.
func carpeta(t *testing.T) string {
	d, err := os.MkdirTemp("", "trun-vincular")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for i := 0; i < 50 && os.RemoveAll(d) != nil; i++ {
			time.Sleep(20 * time.Millisecond)
		}
	})
	return d
}

func (c *casa) arrancar(n, dir string) *equipo {
	c.t.Helper()
	e := c.eq[n]
	ctx, end := context.WithCancel(context.Background())
	e.parar = end
	fab := group.Fabrica(config.PorDefecto().Compartidos())
	e.Gestor = &Gestor{Dir: dir, Version: "1", Name: n, Fabrica: fab, Log: func(f string, a ...any) {}, Borrar: func() { e.borrado.Store(true) },
		Cuenta: func(context.Context) red.Cuenta {
			if c.missing != "" {
				return red.Cuenta{Missing: c.missing}
			}
			q := red.Cuenta{Yo: e.n, Usuario: 1}
			for _, o := range c.nombre {
				if o != n {
					x := c.eq[o].n
					x.EnLinea = !c.eq[o].fuera.Load()
					q.Equipos = append(q.Equipos, x)
				}
			}
			return q
		},
		Quien: func(context.Context, string) (red.Nodo, error) {
			if c.ajena.Load() {
				return red.Nodo{}, errors.New("es de otra cuenta")
			}
			return red.Nodo{}, nil
		},
		Local: func(p int) red.Local {
			return red.Local{Direcciones: []string{"[::1]:" + strconv.Itoa(p)}, Rangos: []string{"::1/128"}, Router: "aa"}
		}}
	mios := map[string]string{}
	maps.Copy(mios, fab)
	if n == c.raro {
		mios["cpu"] = "[60,50]" // lo que ponía su config.toml la primera vez que arrancó
	}
	if err := e.Preparar(ctx, e.n.Puerto, mios, nil); err != nil {
		c.t.Fatal(err)
	}
	e.Arrancar()
	c.t.Cleanup(end)
	return e
}

func (c *casa) until(what string, max time.Duration, f func() bool) {
	c.t.Helper()
	for t0 := time.Now(); !f(); time.Sleep(20 * time.Millisecond) {
		if time.Since(t0) > max {
			c.t.Fatalf("%s: no ocurrió en %s", what, max)
		}
	}
}

// vincula desde a los equipos que se digan y acepta en ellos.
func (c *casa) vincula(a string, others ...string) []Paso {
	c.t.Helper()
	end := make(chan struct{})
	defer close(end)
	for _, o := range others {
		go func() {
			for {
				select {
				case <-end:
					return
				case <-time.After(20 * time.Millisecond):
				}
				if c.eq[o].Gestor == nil {
					continue
				}
				for _, v := range c.eq[o].Avisos() {
					if v.Tipo == AvisoSolicitud {
						c.eq[o].Responder(v.ID, true)
					}
				}
			}
		}()
	}
	return c.eq[a].Vincular(context.Background(), c.elegir(a, others...), func(Paso) {})
}

func (c *casa) elegir(a string, others ...string) []Vecino {
	c.t.Helper()
	vs, missing := c.eq[a].Vecinos(context.Background())
	if missing != "" {
		c.t.Fatal(missing)
	}
	return slices.DeleteFunc(vs, func(v Vecino) bool { return !slices.Contains(others, strings.TrimPrefix(v.ID, "id-")) })
}

func (c *casa) ve(a string) string {
	d := c.eq[a].Doc()
	var r []string
	for _, e := range d.Miembros(c.eq[a].Yo()) {
		r = append(r, d.Nombres(c.eq[a].Yo())[e.Key])
	}
	return strings.Join(r, " ")
}

func (c *casa) waits(quien, esperado string) {
	c.t.Helper()
	t0 := time.Now()
	for c.ve(quien) != esperado {
		if time.Since(t0) > 15*time.Second {
			c.t.Fatalf("%s ve [%s], esperado [%s]", quien, c.ve(quien), esperado)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestVincularYConocerse(t *testing.T) {
	t.Parallel()
	c := nueva(t, "a", "b", "c")
	r := c.vincula("a", "b")
	if r[0].Fase != FaseHecho || r[0].Red != red.Wifi || r[0].MS < 1 {
		t.Fatalf("%+v", r)
	}
	if r = c.vincula("a", "c"); r[0].Fase != FaseHecho {
		t.Fatalf("%+v", r)
	}
	for _, n := range []string{"a", "b", "c"} {
		c.waits(n, "a b c")
	}
	c.until("b y c hablan", 10*time.Second, func() bool { return c.eq["b"].Situacion(c.eq["c"].Yo()).Conectado })
	if s := c.eq["b"].Situacion(c.eq["c"].Yo()); s.Red != red.Wifi || !s.MismaWifi {
		t.Errorf("%+v", s)
	}
	vs, _ := c.eq["a"].Vecinos(context.Background())
	if len(vs) != 2 || vs[0].Estado != Vinculado {
		t.Errorf("%+v", vs)
	}
	// Todos los que no la iniciaron lo saben; quien la inició, no.
	if n := len(c.eq["b"].Avisos()); n != 1 || len(c.eq["a"].Avisos()) != 0 || len(c.eq["c"].Avisos()) != 1 {
		t.Errorf("avisos: b=%d", n)
	}
	av := c.eq["b"].Avisos()[0]
	c.eq["b"].CerrarAviso(av.ID)
	if len(c.eq["b"].Avisos()) != 0 {
		t.Error("el aviso cerrado vuelve")
	}
	// El orden puesto en uno llega a todos.
	c.eq["c"].Ordenar([]string{c.eq["c"].Yo(), c.eq["a"].Yo(), c.eq["b"].Yo()}, "")
	for _, n := range []string{"a", "b", "c"} {
		c.waits(n, "c a b")
	}
}

// CA-5: de otra cuenta, o por la wifi, no entra ni deja rastro.
func TestDeOtraCuenta(t *testing.T) {
	t.Parallel()
	c := nueva(t, "a", "b")
	vs := c.elegir("a", "b")
	c.ajena.Store(true)
	r := c.eq["a"].Vincular(context.Background(), vs, func(Paso) {})
	if r[0].Fase != FaseFallo || c.ve("a") != "a" || c.ve("b") != "b" || len(c.eq["b"].Avisos()) != 0 {
		t.Errorf("%+v a=%s b=%s", r, c.ve("a"), c.ve("b"))
	}
	if d := c.eq["b"].Doc(); len(d.Equipos) != 1 {
		t.Errorf("quedó rastro: %+v", d.Equipos)
	}
}

// CA-9: el que falla no arrastra a los demás y dice qué hacer.
func TestUnoNoContesta(t *testing.T) {
	t.Parallel()
	c := nueva(t, "a", "b", "c", "d")
	vs := c.elegir("a", "b", "c", "d")
	c.eq["d"].parar()
	c.until("d deja de escuchar", 5*time.Second, func() bool {
		x, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(c.eq["d"].n.Puerto))
		if err == nil {
			x.Close()
		}
		return err != nil
	})
	end := make(chan struct{})
	defer close(end)
	for _, n := range []string{"b", "c"} {
		go func() {
			for {
				select {
				case <-end:
					return
				case <-time.After(20 * time.Millisecond):
					for _, v := range c.eq[n].Avisos() {
						c.eq[n].Responder(v.ID, true)
					}
				}
			}
		}()
	}
	r := c.eq["a"].Vincular(context.Background(), vs, func(Paso) {})
	if r[0].Fase != FaseHecho || r[1].Fase != FaseHecho || r[2].Fase != FaseFallo || !strings.Contains(r[2].Detalle, "instálalo") {
		t.Errorf("%+v", r)
	}
	if ve := c.ve("a"); len(strings.Fields(ve)) != 3 || strings.Contains(ve, "d") {
		t.Errorf("a ve %s", ve)
	}
}

// CA-11
func TestSinTailscale(t *testing.T) {
	t.Parallel()
	c := nueva(t, "a", "b")
	c.missing = red.FaltaSesion
	if vs, missing := c.eq["a"].Vecinos(context.Background()); missing != red.FaltaSesion || vs != nil {
		t.Errorf("%v %q", vs, missing)
	}
}

// CA-20: al equipo que lo instaló se le acepta sin preguntar; a otro, no.
func TestAceptar(t *testing.T) {
	t.Parallel()
	c := nueva(t, "a", "b", "c")
	c.eq["b"].parar()
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "instalador"), []byte(c.eq["a"].Yo()+"\n"), 0o600)
	c.eq["b"].n.Puerto = puertoLibre(t)
	c.arrancar("b", d)

	var fases []string
	ctx, cancelar := context.WithCancel(context.Background())
	r := c.eq["c"].Vincular(ctx, c.elegir("c", "b"), func(p Paso) {
		fases = append(fases, p.Fase)
		if p.Fase == FaseEspera {
			if a := c.eq["b"].Avisos(); len(a) != 1 || a[0].Tipo != AvisoSolicitud {
				t.Errorf("%+v", a)
			}
			cancelar()
		}
	})
	if r[0].Fase != FaseFallo || !slices.Contains(fases, FaseEspera) || c.ve("b") != "b" || c.ve("c") != "c" {
		t.Errorf("%v %+v", fases, r)
	}
	c.until("se retira la pregunta", 5*time.Second, func() bool { return len(c.eq["b"].Avisos()) == 0 })

	r = c.eq["a"].Vincular(context.Background(), c.elegir("a", "b"), func(p Paso) {
		if p.Fase == FaseEspera {
			t.Error("preguntó por el equipo que lo instaló")
		}
	})
	if r[0].Fase != FaseHecho {
		t.Fatalf("%+v", r)
	}
	// Ya estrenado: aunque vuelva a quedar solo, tiene que aceptarlo una persona.
	c.eq["a"].Remove(c.eq["b"].Yo(), false)
	c.waits("b", "b")
	r = c.vincula("a", "b")
	if r[0].Fase != FaseHecho {
		t.Fatalf("%+v", r)
	}
	c.waits("b", "a b")
	// Rechazado por la persona.
	go func() {
		for len(c.eq["a"].Avisos()) == 0 {
			time.Sleep(20 * time.Millisecond)
		}
		c.eq["a"].Responder(c.eq["a"].Avisos()[0].ID, false)
	}()
	if r = c.eq["c"].Vincular(context.Background(), c.elegir("c", "a"), func(Paso) {}); r[0].Fase != FaseFallo || !strings.Contains(r[0].Detalle, "no se ha aceptado") {
		t.Errorf("%+v", r)
	}
}

func trio(t *testing.T) *casa {
	c := nueva(t, "a", "b", "c")
	c.vincula("a", "b", "c")
	for _, n := range []string{"a", "b", "c"} {
		c.until("los tres juntos", 15*time.Second, func() bool { return len(strings.Fields(c.ve(n))) == 3 && c.ve(n) == c.ve("a") })
	}
	return c
}

// CA-14: b, apagado, se entera al volver, y borra las copias porque se pidió.
func TestDesvincularApagado(t *testing.T) {
	t.Parallel()
	c := trio(t)
	dir, kb := c.eq["b"].Dir, c.eq["b"].Yo()
	c.eq["b"].parar()
	c.until("a ve caer a b", 5*time.Second, func() bool { return !c.eq["a"].Situacion(kb).Conectado })
	c.eq["a"].Remove(kb, true)
	c.waits("c", "a c")
	c.arrancar("b", dir)
	c.waits("b", "b")
	c.until("borra", 2*time.Second, c.eq["b"].borrado.Load)
	if a := c.eq["b"].Avisos(); !slices.ContainsFunc(a, func(x Notice) bool { return x.Tipo == AvisoDesvinculado }) {
		t.Errorf("%+v", a)
	}
	if r := c.vincula("a", "b"); r[0].Fase != FaseHecho {
		t.Fatalf("%+v", r)
	}
	c.waits("c", "a c b")
}

// CA-8: desaparece de todos y no acepta más hasta que se vincule desde él.
func TestNoHeSidoYo(t *testing.T) {
	t.Parallel()
	c := nueva(t, "a", "b", "c")
	c.vincula("a", "c")
	c.vincula("a", "b")
	c.waits("c", "a c b")
	c.waits("b", "a c b")
	c.eq["b"].NoHeSidoYo(c.eq["b"].Avisos()[0].Union)
	c.waits("b", "b")
	c.waits("a", "a c")
	c.waits("c", "a c")
	if vs := c.elegir("a", "b"); vs[0].Estado != Closed {
		t.Errorf("%+v", vs)
	}
	if r := c.vincula("a", "b"); r[0].Fase != FaseFallo || !strings.Contains(r[0].Detalle, "No he sido yo") {
		t.Errorf("%+v", r)
	}
	if r := c.vincula("b", "a"); r[0].Fase != FaseHecho {
		t.Errorf("vincular desde él lo vuelve a abrir: %+v", r)
	}
	c.waits("c", c.ve("a"))
}

// CA-26: a sale con los demás apagados; al volver lo quitan y siguen juntos.
func TestSalirDelGrupo(t *testing.T) {
	t.Parallel()
	c := trio(t)
	dirs := map[string]string{"b": c.eq["b"].Dir, "c": c.eq["c"].Dir}
	c.eq["b"].parar()
	c.eq["c"].parar()
	c.until("a los ve caer", 5*time.Second, func() bool {
		return !c.eq["a"].Situacion(c.eq["b"].Yo()).Conectado && !c.eq["a"].Situacion(c.eq["c"].Yo()).Conectado
	})
	c.eq["a"].Remove(c.eq["a"].Yo(), false)
	c.waits("a", "a")
	c.arrancar("b", dirs["b"])
	c.arrancar("c", dirs["c"])
	c.until("b y c siguen juntos sin a", 25*time.Second, func() bool {
		return len(strings.Fields(c.ve("b"))) == 2 && len(strings.Fields(c.ve("c"))) == 2 && !strings.Contains(c.ve("b")+c.ve("c"), "a")
	})
	c.until("a deja de recordarlos", 15*time.Second, func() bool {
		c.eq["a"].mu.Lock()
		defer c.eq["a"].mu.Unlock()
		return len(c.eq["a"].m.Despedidas) == 0
	})
}

// 0004, R-18: recién conectado, y al pasar de una red a otra, no parece de otra versión.
func TestVersionAlConectar(t *testing.T) {
	t.Parallel()
	c := trio(t)
	a, kb := c.eq["a"], c.eq["b"].Yo()
	end, mal := make(chan struct{}), make(chan int)
	go func() {
		n := 0
		for {
			select {
			case <-end:
				mal <- n
				return
			default:
				if s := a.Situacion(kb); s.Conectado && s.Version != a.Version {
					n++
				}
			}
		}
	}()
	for range 5 {
		a.mu.Lock()
		x := a.controles[kb]
		a.mu.Unlock()
		if x != nil {
			x.e.Close()
		}
		time.Sleep(100 * time.Millisecond)
		c.until("vuelve", 10*time.Second, func() bool { return a.Situacion(kb).Conectado })
	}
	close(end)
	if n := <-mal; n > 0 {
		t.Errorf("parece de otra versión %d veces", n)
	}
}
