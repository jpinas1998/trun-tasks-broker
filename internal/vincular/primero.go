package vincular

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"trun/internal/canal"
	"trun/internal/grupo"
	"trun/internal/red"
)

// Presentacion es lo que un equipo de tu cuenta dice de sí mismo en el primer
// contacto, antes del «sí».
type Presentacion struct {
	Protocolo int        `json:"protocolo"`
	Version   string     `json:"version"`
	Nombre    string     `json:"nombre"`
	Doc       *grupo.Doc `json:"doc"`
	Local     red.Local  `json:"local"`
	Cerrado   bool       `json:"cerrado,omitempty"`
}

// Situación de un equipo de la cuenta (R-4).
const (
	EnWifi       = "wifi"
	EnTailscale  = "tailscale"
	SinTrun      = "sin_trun"
	Apagado      = "apagado"
	Vinculado    = "vinculado"
	SinRespuesta = "sin_respuesta"
	MuyVieja     = "version"
	Cerrado      = "cerrado"
)

// Vecino es un equipo de tu cuenta que se puede vincular.
type Vecino struct {
	ID      string   `json:"id"` // en Tailscale
	Nombre  string   `json:"nombre"`
	Sistema string   `json:"sistema"`
	Estado  string   `json:"estado"`
	Clave   string   `json:"clave,omitempty"`
	Version string   `json:"version,omitempty"`
	Con     []string `json:"con,omitempty"` // los que ya tiene vinculados: entrarían también
	pres    *Presentacion
	nodo    red.Nodo
}

func (v Vecino) SePuede() bool { return v.Estado == EnWifi || v.Estado == EnTailscale }

// Vecinos mira qué equipos tienes y cómo está cada uno. falta dice el paso que hay que
// dar antes, si lo hay (R-5).
func (g *Gestor) Vecinos(ctx context.Context) (vs []Vecino, falta string) {
	c := g.Cuenta(ctx)
	if c.Falta != "" {
		return nil, c.Falta
	}
	g.mu.Lock()
	doc, nombres, aqui := g.m.Doc.Clonar(), g.m.Doc.Nombres(g.yo), g.local
	g.mu.Unlock()
	vs = make([]Vecino, len(c.Equipos))
	var w sync.WaitGroup
	for i, n := range c.Equipos {
		vs[i] = Vecino{ID: n.ID, Nombre: n.Nombre, Sistema: n.Sistema, Estado: Apagado, nodo: n}
		v := &vs[i]
		for _, e := range doc.Miembros(g.yo) {
			// Uno reinstalado contesta con otra clave: entonces se puede volver a vincular.
			if n.ID != "" && e.Ficha.V.Nodo == n.ID {
				v.Estado, v.Clave, v.Nombre = Vinculado, e.Clave, nombres[e.Clave]
			}
		}
		if !n.EnLinea {
			continue
		}
		w.Go(func() {
			p, clave, err := g.mirar(ctx, g.dirDe(n))
			switch {
			case err != nil:
				if v.Estado != Vinculado {
					v.Estado = situacion(err)
				}
				return
			case clave == v.Clave && p.Doc.Miembro(clave, g.yo) != nil:
				return
			case clave == g.yo:
				v.Estado = Apagado
				return
			}
			// O ya no lo tiene, y este equipo aún no se había enterado: también se puede
			// volver a vincular.
			v.Clave, v.Version, v.pres = clave, p.Version, p
			if v.Estado != Vinculado {
				v.Nombre = p.Nombre
			}
			switch {
			case p.Protocolo < Protocolo:
				v.Estado = MuyVieja
			case p.Cerrado:
				v.Estado = Cerrado
			case aqui.MismaRed(p.Local) || n.Directo != "" && (aqui.Router == "" || p.Local.Router == "") && aqui.EnRangoLocal(n.Directo):
				v.Estado = EnWifi
			default:
				v.Estado = EnTailscale
			}
			ns := p.Doc.Nombres(clave)
			for _, e := range p.Doc.Miembros(clave) {
				if e.Clave != clave && doc.Miembro(g.yo, e.Clave) == nil {
					v.Con = append(v.Con, ns[e.Clave])
				}
			}
		})
	}
	w.Wait()
	return vs, ""
}

func situacion(err error) string {
	if errors.Is(err, canal.ErrRechazo) {
		return SinRespuesta
	}
	var plazo net.Error
	switch {
	case errors.Is(err, syscall.ECONNREFUSED):
		return SinTrun
	case errors.As(err, &plazo) && plazo.Timeout():
		return SinRespuesta
	}
	return SinRespuesta
}

func (g *Gestor) dirDe(n red.Nodo) string {
	puerto := n.Puerto
	if puerto == 0 {
		puerto = g.puerto
	}
	for _, ip := range n.IPs {
		if strings.Contains(ip, ".") {
			return net.JoinHostPort(ip, strconv.Itoa(puerto))
		}
	}
	return ""
}

func (g *Gestor) mirar(ctx context.Context, dir string) (*Presentacion, string, error) {
	ctx, fin := context.WithTimeout(ctx, 5*time.Second)
	defer fin()
	e, err := g.id.MarcarNuevo(ctx, dir)
	if err != nil {
		return nil, "", err
	}
	defer e.Close()
	if err := e.Enviar(Msj{T: "mirar"}); err != nil {
		return nil, "", err
	}
	var m Msj
	if err := e.Recibir(&m, 4*time.Second); err != nil {
		return nil, "", err
	}
	if m.Presente == nil || m.Presente.Doc == nil {
		return nil, "", errors.New("contesta algo que no se entiende")
	}
	m.Presente.Doc = m.Presente.Doc.Clonar()
	if m.Presente.Doc.Equipos[e.Clave] == nil {
		return nil, "", errors.New("contesta algo que no se entiende")
	}
	return m.Presente, e.Clave, nil
}

func (g *Gestor) presentarse() *Presentacion {
	g.mu.Lock()
	defer g.mu.Unlock()
	return &Presentacion{Protocolo: Protocolo, Version: g.Version, Nombre: g.m.Doc.Nombres(g.yo)[g.yo], Doc: g.m.Doc.Clonar(), Local: g.local, Cerrado: g.m.Cerrado}
}

// Previo dice quiénes quedarán juntos y de quién serán los ajustes, sin cambiar nada
// (R-9).
func (g *Gestor) Previo(vs []Vecino) grupo.Previo {
	d := g.Doc()
	p, _ := g.previo(d, vs)
	return p
}

// manda dice de quién quedarán el orden y los ajustes.
func (g *Gestor) manda(d *grupo.Doc, vs []Vecino) string {
	cs := []grupo.Candidato{{Clave: g.yo, Doc: d}}
	for _, v := range vs {
		if v.pres != nil {
			cs = append(cs, grupo.Candidato{Clave: v.Clave, Doc: v.pres.Doc})
		}
	}
	return grupo.Manda(cs, g.Fabrica)
}

func (g *Gestor) previo(d *grupo.Doc, vs []Vecino) (grupo.Previo, []string) {
	quien, orden := g.manda(d, vs), []string(nil)
	r := grupo.Previo{AjustesDe: d.Nombres(g.yo)[quien], Cambios: map[string]string{}}
	for i, v := range vs {
		if v.pres == nil || d.Miembro(g.yo, v.Clave) != nil && v.pres.Doc.Miembro(v.Clave, g.yo) != nil {
			continue
		}
		if v.Clave == quien {
			r.AjustesDe = v.pres.Nombre
		}
		n, p := grupo.Unir(d, v.pres.Doc, g.yo, v.Clave, fmt.Sprint("previo", i), 0, quien)
		d = n
		r.Equipos, orden = p.Equipos, p.Previsto()
		r.Fuera = append(r.Fuera, p.Fuera...)
		for a, b := range p.Cambios {
			r.Cambios[a] = b
		}
		for _, k := range p.Entran {
			if !slices.Contains(r.Entran, k) {
				r.Entran = append(r.Entran, k)
			}
		}
	}
	return r, orden
}

// Fases por las que pasa cada equipo al vincularlo.
const (
	FaseConectando = "conectando"
	FaseEspera     = "espera" // alguien tiene que aceptarlo allí
	FaseVinculando = "vinculando"
	FaseProbando   = "probando"
	FaseHecho      = "hecho"
	FaseFallo      = "fallo"
)

// Paso es el progreso de un equipo.
type Paso struct {
	ID       string `json:"id"`
	Nombre   string `json:"nombre"`
	Fase     string `json:"fase"`
	Detalle  string `json:"detalle,omitempty"` // por qué falló y qué hacer
	Red      string `json:"red,omitempty"`
	MS       int64  `json:"ms,omitempty"`
	Aviso    string `json:"aviso,omitempty"`
	Clave    string `json:"clave,omitempty"`
	Distinta bool   `json:"distinta,omitempty"` // otra versión de trun
}

// Vincular une los equipos elegidos, cada uno por su cuenta (R-11). Vuelve cuando
// todos han terminado; cancelar ctx deja los que ya lo hicieron.
func (g *Gestor) Vincular(ctx context.Context, vs []Vecino, progreso func(Paso)) []Paso {
	r := make([]Paso, len(vs))
	d := g.Doc()
	dicho := eleccion{d, vs, g.manda(d, vs)}
	_, orden := g.previo(d, vs)
	var w sync.WaitGroup
	for i, v := range vs {
		w.Go(func() {
			p := Paso{ID: v.ID, Nombre: v.Nombre, Clave: v.Clave}
			err := g.vincularUno(ctx, v, dicho, &p, progreso)
			if err != nil {
				p.Fase, p.Detalle = FaseFallo, err.Error()
			}
			r[i] = p
			progreso(p)
		})
	}
	w.Wait()
	if len(vs) > 1 && len(orden) > 0 {
		g.cambiar(func(m *memoria) { m.Doc.Colocar(g.yo, orden) })
	}
	return r
}

// eleccion es lo que se confirmó con el «sí».
type eleccion struct {
	doc   *grupo.Doc
	vs    []Vecino
	manda string
}

var errCancelado = errors.New("cancelado: no se ha vinculado")

func explicar(ctx context.Context, err error, nombre string) error {
	if ctx.Err() != nil {
		return errCancelado
	}
	if errors.Is(err, canal.ErrRechazo) {
		return fmt.Errorf("%s contesta, pero no acepta la conexión: comprueba que los dos equipos usan la misma cuenta de Tailscale y que trun está al día en ellos", nombre)
	}
	switch situacion(err) {
	case SinTrun:
		return fmt.Errorf("%s no tiene trun, o no está en marcha: instálalo allí con la línea de instalación", nombre)
	default:
		return fmt.Errorf("%s no contesta: comprueba que está encendido y que su cortafuegos y las reglas de Tailscale dejan pasar el puerto de trun", nombre)
	}
}

func (g *Gestor) vincularUno(ctx context.Context, v Vecino, dicho eleccion, p *Paso, progreso func(Paso)) error {
	fase := func(f string) { p.Fase = f; progreso(*p) }
	fase(FaseConectando)
	if !v.nodo.EnLinea {
		return fmt.Errorf("%s está apagado o sin red: enciéndelo y vuelve a intentarlo", v.Nombre)
	}
	e, err := g.id.MarcarNuevo(ctx, g.dirDe(v.nodo))
	if err != nil {
		return explicar(ctx, err, v.Nombre)
	}
	defer e.Close()
	defer context.AfterFunc(ctx, func() { e.Close() })()
	p.Clave = e.Clave
	if g.juntos(ctx, e.Clave, v) { // ya entró con otro de los marcados, o se repite para probar
		return g.probar(ctx, e.Clave, p, progreso)
	}
	pr := g.presentarse()
	if err := e.Enviar(Msj{T: "vincular", Presente: pr}); err != nil {
		return explicar(ctx, err, v.Nombre)
	}
	fin := make(chan struct{})
	defer close(fin)
	go seguir(e, fin)
	limite := time.Now().Add(g.Plazo + 10*time.Second)
	var suyo *grupo.Doc
	yaEsta := g.entraConOtro(e)
	defer yaEsta()
	for suyo == nil {
		var m Msj
		if err := e.Recibir(&m, canal.Silencio); err != nil || m.T == "no" {
			if yaEsta() {
				return g.probar(ctx, e.Clave, p, progreso)
			}
			if err != nil {
				return explicar(ctx, err, v.Nombre)
			}
		}
		switch m.T {
		case "sigo":
			if time.Now().After(limite) {
				return fmt.Errorf("nadie lo ha aceptado en %s: vuelve a intentarlo y acéptalo allí", v.Nombre)
			}
		case "espera":
			fase(FaseEspera)
		case "no":
			return errors.New(m.Motivo)
		case "acepto":
			if m.Presente == nil || m.Presente.Doc == nil {
				return errors.New("contesta algo que no se entiende")
			}
			if m.Presente.Protocolo < Protocolo {
				return fmt.Errorf("la versión de trun de %s es demasiado vieja: vuelve a instalarlo allí con la línea de instalación", v.Nombre)
			}
			suyo = m.Presente.Doc.Clonar()
			if yaEsta() {
				return g.probar(ctx, e.Clave, p, progreso)
			}
		}
	}
	if suyo.Equipos[e.Clave] == nil {
		return errors.New("contesta algo que no se entiende")
	}
	if err := g.loDicho(v, dicho, suyo); err != nil {
		return err
	}
	fase(FaseVinculando)
	select { // de una en una: cada una parte del grupo que dejó la anterior
	case g.uno <- struct{}{}:
	case <-ctx.Done():
		return errCancelado
	}
	soltar := sync.OnceFunc(func() { <-g.uno })
	defer soltar()
	if g.Doc().Miembro(g.yo, e.Clave) == nil || suyo.Miembro(e.Clave, g.yo) == nil {
		id := azar(8)
		var unido *grupo.Doc
		g.mu.Lock()
		unido, _ = grupo.Unir(g.m.Doc, suyo, g.yo, e.Clave, id, time.Now().UnixMilli(), dicho.manda)
		g.adoptar(unido)
		g.m.Cerrado = false // vincular desde aquí vuelve a abrirlo (R-10)
		g.guardar()
		g.mu.Unlock()
		var m Msj
		err := e.Enviar(Msj{T: "hecho", Doc: unido})
		for err == nil && m.T != "ok" {
			err = e.Recibir(&m, canal.Silencio)
		}
		if err != nil {
			// No se sabe si el otro llegó a guardarlo: se deshace, y si lo hizo se
			// enterará al hablar (R-11: el que falla no deja nada a medias).
			g.cambiar(func(m *memoria) { m.Doc.Deshacer(id) })
			return explicar(ctx, err, v.Nombre)
		}
		g.Log("vinculado con %s (%s)", v.Nombre, e.Clave)
		g.repartir(true)
	}
	soltar()
	return g.probar(ctx, e.Clave, p, progreso)
}

// juntos dice si los dos se tienen ya en su grupo. Si solo lo cree este, hay que volver
// a vincularlo; antes se da un momento a que le llegue lo que se acaba de vincular.
func (g *Gestor) juntos(ctx context.Context, clave string, v Vecino) bool {
	for i := 0; g.Doc().Miembro(g.yo, clave) != nil; i++ {
		if g.Situacion(clave).Conectado {
			return true
		}
		p, k, err := g.mirar(ctx, g.dirDe(v.nodo))
		if err != nil || k != clave || p.Doc.Miembro(clave, g.yo) != nil {
			return true
		}
		if i == 6 || ctx.Err() != nil {
			return false
		}
		time.Sleep(500 * time.Millisecond)
	}
	return false
}

// entraConOtro vigila si el equipo al que se espera entra mientras tanto con otro de los
// elegidos: entonces ya no hay que aceptarlo allí. La función que devuelve deja de
// vigilar y dice si ha pasado.
func (g *Gestor) entraConOtro(e *canal.Enlace) func() bool {
	fin, esta, acaba := make(chan struct{}), false, make(chan struct{})
	go func() {
		defer close(acaba)
		t := time.NewTicker(200 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-fin:
				return
			case <-t.C:
				if g.Doc().Miembro(g.yo, e.Clave) != nil && g.Situacion(e.Clave).Conectado {
					esta = true
					e.Close() // al cortar, allí se retira la pregunta
					return
				}
			}
		}
	}()
	una := sync.OnceFunc(func() { close(fin) })
	return func() bool { una(); <-acaba; return esta }
}

// loDicho comprueba que lo que va a entrar es lo que se enseñó antes del «sí» (R-9): el
// otro pudo vincularse o cambiar mientras tanto.
func (g *Gestor) loDicho(v Vecino, dicho eleccion, suyo *grupo.Doc) error {
	if v.pres == nil {
		return nil
	}
	if suyo.Equipos[v.Clave] == nil {
		return fmt.Errorf("%s contesta con otra clave que hace un momento: vuelve a mirar la lista y repítelo", v.Nombre)
	}
	d, antes := g.Doc(), v.pres.Doc
	otra := fmt.Errorf("%s ha cambiado mientras tanto y entrarían otros equipos o quedarían otros ajustes: vuelve a mirar la lista y repítelo", v.Nombre)
	for _, e := range suyo.Miembros(v.Clave) {
		if antes.Miembro(v.Clave, e.Clave) == nil && d.Miembro(g.yo, e.Clave) == nil {
			return otra
		}
	}
	vs := slices.Clone(dicho.vs)
	for i := range vs {
		if vs[i].ID == v.ID {
			p := *v.pres
			p.Doc = suyo
			vs[i].pres = &p
		}
	}
	if g.manda(dicho.doc, vs) != dicho.manda {
		return otra
	}
	return nil
}

func seguir(e *canal.Enlace, fin chan struct{}) {
	t := time.NewTicker(canal.Latido)
	defer t.Stop()
	for {
		select {
		case <-fin:
			return
		case <-t.C:
			if e.Enviar(Msj{T: "sigo"}) != nil {
				return
			}
		}
	}
}

// probar espera a la conexión de verdad, la del servicio, y dice por qué red va (R-12).
func (g *Gestor) probar(ctx context.Context, clave string, p *Paso, progreso func(Paso)) error {
	p.Fase, p.Nombre = FaseProbando, g.Doc().Nombres(g.yo)[clave]
	progreso(*p)
	limite := time.Now().Add(12 * time.Second)
	for {
		s := g.Situacion(clave)
		// Si sale por Tailscale, se da un momento a que el otro lado abra por la wifi.
		if s.Conectado && s.Latencia > 0 && (s.Red == red.Wifi || time.Until(limite) < 8*time.Second) {
			p.Fase, p.Red, p.MS, p.Aviso, p.Distinta = FaseHecho, s.Red, max(1, s.Latencia.Milliseconds()), CausaTailscale(s), s.Version != g.Version
			return nil
		}
		if time.Now().After(limite) {
			p.Fase, p.Aviso = FaseHecho, "Vinculado, pero todavía no contesta. trun lo seguirá intentando solo."
			return nil
		}
		select {
		case <-ctx.Done(): // ya está vinculado: cancelar solo deja de esperar
			p.Fase = FaseHecho
			return nil
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// CausaTailscale explica por qué no se va por la wifi estando los dos en ella.
func CausaTailscale(s Situacion) string {
	if s.Red != red.Tailscale || !s.MismaWifi {
		return ""
	}
	if red.Sistema() == "macos" {
		return "Los dos están en la misma wifi y aun así va por Tailscale. Mira si trun tiene permiso en Ajustes del Sistema › Privacidad y seguridad › Red local, el cortafuegos del otro equipo, o si la wifi aísla a sus equipos."
	}
	return "Los dos están en la misma wifi y aun así va por Tailscale. Mira el cortafuegos de los dos equipos, el permiso «Red local» si uno es un Mac, o si la wifi aísla a sus equipos."
}

// primero atiende el primer contacto de un equipo de la misma cuenta, por Tailscale.
func (g *Gestor) primero(e *canal.Enlace) {
	defer e.Close()
	var m Msj
	if e.Recibir(&m, canal.Silencio) != nil {
		return
	}
	switch {
	case m.T == "mirar":
		_ = e.Enviar(Msj{T: "soy", Presente: g.presentarse()})
	case m.T == "vincular" && m.Presente != nil && m.Presente.Doc != nil:
		g.recibirVinculo(e, m.Presente)
	}
}

func (g *Gestor) recibirVinculo(e *canal.Enlace, p *Presentacion) {
	no := func(f string, a ...any) { _ = e.Enviar(Msj{T: "no", Motivo: fmt.Sprintf(f, a...)}) }
	g.mu.Lock()
	yo := g.m.Doc.Nombres(g.yo)[g.yo]
	directo := g.m.Instalador != "" && e.Clave == g.m.Instalador && !g.m.Estrenado
	cerrado := g.m.Cerrado
	g.mu.Unlock()
	switch {
	case cerrado:
		no("%s no acepta vinculaciones: alguien pulsó allí «No he sido yo». Vincúlalo desde ese equipo", yo)
		return
	case p.Protocolo != Protocolo:
		no("%s lleva una versión de trun que no se entiende con esta: actualiza la más vieja con la línea de instalación", yo)
		return
	}
	fin := make(chan struct{})
	defer close(fin)
	go seguir(e, fin)
	nombre := e.Nodo.Nombre // el de Tailscale: no se puede fingir
	if nombre == "" {
		nombre = p.Nombre
	}
	if !directo && !g.preguntar(e, nombre) {
		no("no se ha aceptado en %s", yo)
		return
	}
	select {
	case g.uno <- struct{}{}:
	case <-time.After(20 * time.Second):
		no("%s está ocupado con otra vinculación: inténtalo otra vez", yo)
		return
	}
	defer func() { <-g.uno }()
	if e.Enviar(Msj{T: "acepto", Presente: g.presentarse()}) != nil {
		return
	}
	var m Msj
	limite := time.Now().Add(30 * time.Second)
	for m.T != "hecho" {
		if e.Recibir(&m, canal.Silencio) != nil || time.Now().After(limite) {
			return
		}
	}
	if m.Doc == nil {
		return
	}
	d := m.Doc.Clonar()
	if d.Miembro(g.yo, e.Clave) == nil || !d.Equipos[g.yo].Esta() {
		no("la vinculación que llega no se entiende")
		return
	}
	g.mu.Lock()
	g.adoptar(d)
	g.guardar()
	g.mu.Unlock()
	_ = e.Enviar(Msj{T: "ok"})
	g.Log("vinculado por %s (%s)", nombre, e.Clave)
	g.repartir(true)
}

// preguntar espera a que una persona lo acepte en este equipo.
func (g *Gestor) preguntar(e *canal.Enlace, nombre string) bool {
	id, s := azar(6), &Solicitud{Clave: e.Clave, Nombre: nombre, desde: time.Now(), respuesta: make(chan bool, 1)}
	g.mu.Lock()
	for k, v := range g.pedidas { // la misma, repetida: vale la última
		if v.Clave == e.Clave {
			delete(g.pedidas, k)
			v.respuesta <- false
		}
	}
	g.pedidas[id] = s
	g.mu.Unlock()
	g.Log("%s pide vincularse con este equipo", nombre)
	quitar := func() {
		g.mu.Lock()
		delete(g.pedidas, id)
		g.mu.Unlock()
		g.avisarCambio()
	}
	defer quitar()
	g.avisarCambio()
	if e.Enviar(Msj{T: "espera"}) != nil {
		return false
	}
	// Mientras tanto el otro manda señales de vida: si cancela, se retira la pregunta.
	se := make(chan struct{})
	go func() {
		defer close(se)
		for {
			var m Msj
			g.mu.Lock()
			sigue := g.pedidas[id] != nil
			g.mu.Unlock()
			if !sigue || e.Recibir(&m, canal.Silencio) != nil {
				return
			}
		}
	}()
	select {
	case si := <-s.respuesta:
		_ = e.SetReadDeadline(time.Now()) // que el lector suelte la conexión
		<-se
		_ = e.SetReadDeadline(time.Time{})
		return si
	case <-se:
	case <-time.After(g.Plazo):
	}
	return false
}

func (g *Gestor) avisarCambio() {
	if g.AlCambiar != nil {
		g.AlCambiar()
	}
}
