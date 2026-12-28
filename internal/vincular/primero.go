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
type Introduction struct {
	Protocol int        `json:"protocolo"`
	Version  string     `json:"version"`
	Name     string     `json:"nombre"`
	Doc      *group.Doc `json:"doc"`
	Local    red.Local  `json:"local"`
	Closed   bool       `json:"cerrado,omitempty"`
}

// Situación de un equipo de la cuenta (R-4).
const (
	InWifi      = "wifi"
	InTailscale = "tailscale"
	NoTrun      = "sin_trun"
	Off         = "apagado"
	Linked      = "vinculado"
	NoReply     = "sin_respuesta"
	TooOld      = "version"
	Closed      = "cerrado"
)

// Vecino es un equipo de tu cuenta que se puede vincular.
type Neighbour struct {
	ID         string   `json:"id"` // en Tailscale
	Name       string   `json:"nombre"`
	System     string   `json:"sistema"`
	State      string   `json:"estado"`
	Key        string   `json:"clave,omitempty"`
	Version    string   `json:"version,omitempty"`
	WithNotice []string `json:"con,omitempty"` // los que ya tiene vinculados: entrarían también
	pres       *Introduction
	nodo       red.PeerNode
}

func (v Neighbour) CanBe() bool { return v.State == InWifi || v.State == InTailscale }

// Vecinos mira qué equipos tienes y cómo está cada uno. falta dice el paso que hay que
// dar antes, si lo hay (R-5).
func (g *Manager) Neighbours(ctx context.Context) (vs []Neighbour, missing string) {
	c := g.Account(ctx)
	if c.Missing != "" {
		return nil, c.Missing
	}
	g.mu.Lock()
	doc, nombres, aqui := g.m.Doc.Clone(), g.m.Doc.Names(g.yo), g.local
	g.mu.Unlock()
	vs = make([]Neighbour, len(c.Peers))
	var w sync.WaitGroup
	for i, n := range c.Peers {
		vs[i] = Neighbour{ID: n.ID, Name: n.Name, System: n.System, State: Off, nodo: n}
		v := &vs[i]
		for _, e := range doc.Members(g.yo) {
			// Uno reinstalado contesta con otra clave: entonces se puede volver a vincular.
			if n.ID != "" && e.Card.V.PeerNode == n.ID {
				v.State, v.Key, v.Name = Linked, e.Key, nombres[e.Key]
			}
		}
		if !n.OnlineState {
			continue
		}
		w.Go(func() {
			p, key, err := g.mirar(ctx, g.dirDe(n))
			switch {
			case err != nil:
				if v.State != Linked {
					v.State = situacion(err)
				}
				return
			case key == v.Key && p.Doc.Member(key, g.yo) != nil:
				return
			case key == g.yo:
				v.State = Off
				return
			}
			// O ya no lo tiene, y este equipo aún no se había enterado: también se puede
			// volver a vincular.
			v.Key, v.Version, v.pres = key, p.Version, p
			if v.State != Linked {
				v.Name = p.Name
			}
			switch {
			case p.Protocol < Protocol:
				v.State = TooOld
			case p.Closed:
				v.State = Closed
			case aqui.SameNetwork(p.Local) || n.Direct != "" && (aqui.Router == "" || p.Local.Router == "") && aqui.InLocalRange(n.Direct):
				v.State = InWifi
			default:
				v.State = InTailscale
			}
			ns := p.Doc.Names(key)
			for _, e := range p.Doc.Members(key) {
				if e.Key != key && doc.Member(g.yo, e.Key) == nil {
					v.WithNotice = append(v.WithNotice, ns[e.Key])
				}
			}
		})
	}
	w.Wait()
	return vs, ""
}

func situacion(err error) string {
	if errors.Is(err, canal.ErrRefused) {
		return NoReply
	}
	var plazo net.Error
	switch {
	case errors.Is(err, syscall.ECONNREFUSED):
		return NoTrun
	case errors.As(err, &plazo) && plazo.Timeout():
		return NoReply
	}
	return NoReply
}

func (g *Manager) dirDe(n red.PeerNode) string {
	puerto := n.Port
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

func (g *Manager) mirar(ctx context.Context, dir string) (*Introduction, string, error) {
	ctx, end := context.WithTimeout(ctx, 5*time.Second)
	defer end()
	e, err := g.id.DialNew(ctx, dir)
	if err != nil {
		return nil, "", err
	}
	defer e.Close()
	if err := e.Send(Msj{T: "mirar"}); err != nil {
		return nil, "", err
	}
	var m Msj
	if err := e.Receive(&m, 4*time.Second); err != nil {
		return nil, "", err
	}
	if m.Present == nil || m.Present.Doc == nil {
		return nil, "", errors.New("contesta algo que no se entiende")
	}
	m.Present.Doc = m.Present.Doc.Clone()
	if m.Present.Doc.Peers[e.Key] == nil {
		return nil, "", errors.New("contesta algo que no se entiende")
	}
	return m.Present, e.Key, nil
}

func (g *Manager) presentarse() *Introduction {
	g.mu.Lock()
	defer g.mu.Unlock()
	return &Introduction{Protocol: Protocol, Version: g.Version, Name: g.m.Doc.Names(g.yo)[g.yo], Doc: g.m.Doc.Clone(), Local: g.local, Closed: g.m.Closed}
}

// Previo dice quiénes quedarán juntos y de quién serán los ajustes, sin cambiar nada
// (R-9).
func (g *Manager) Previous(vs []Neighbour) group.Previous {
	d := g.Doc()
	p, _ := g.previo(d, vs)
	return p
}

// manda dice de quién quedarán el orden y los ajustes.
func (g *Manager) manda(d *group.Doc, vs []Neighbour) string {
	cs := []group.Candidate{{Key: g.yo, Doc: d}}
	for _, v := range vs {
		if v.pres != nil {
			cs = append(cs, group.Candidate{Key: v.Key, Doc: v.pres.Doc})
		}
	}
	return group.Leads(cs, g.Factory)
}

func (g *Manager) previo(d *group.Doc, vs []Neighbour) (group.Previous, []string) {
	quien, orden := g.manda(d, vs), []string(nil)
	r := group.Previous{SettingsOf: d.Names(g.yo)[quien], Changes: map[string]string{}}
	for i, v := range vs {
		if v.pres == nil || d.Member(g.yo, v.Key) != nil && v.pres.Doc.Member(v.Key, g.yo) != nil {
			continue
		}
		if v.Key == quien {
			r.SettingsOf = v.pres.Name
		}
		n, p := group.Join(d, v.pres.Doc, g.yo, v.Key, fmt.Sprint("previo", i), 0, quien)
		d = n
		r.Peers, orden = p.Peers, p.Expected()
		r.Away = append(r.Away, p.Away...)
		for a, b := range p.Changes {
			r.Changes[a] = b
		}
		for _, k := range p.Joining {
			if !slices.Contains(r.Joining, k) {
				r.Joining = append(r.Joining, k)
			}
		}
	}
	return r, orden
}

// Fases por las que pasa cada equipo al vincularlo.
const (
	PhaseConnecting = "conectando"
	PhaseWaiting    = "espera" // alguien tiene que aceptarlo allí
	PhaseLinking    = "vinculando"
	PhaseTrying     = "probando"
	PhaseDone       = "hecho"
	PhaseFailed     = "fallo"
)

// Paso es el progreso de un equipo.
type Step struct {
	ID        string `json:"id"`
	Name      string `json:"nombre"`
	Phase     string `json:"fase"`
	Detail    string `json:"detalle,omitempty"` // por qué falló y qué hacer
	Network   string `json:"red,omitempty"`
	MS        int64  `json:"ms,omitempty"`
	Notice    string `json:"aviso,omitempty"`
	Key       string `json:"clave,omitempty"`
	Different bool   `json:"distinta,omitempty"` // otra versión de trun
}

// Vincular une los equipos elegidos, cada uno por su cuenta (R-11). Vuelve cuando
// todos han terminado; cancelar ctx deja los que ya lo hicieron.
func (g *Manager) Link(ctx context.Context, vs []Neighbour, progreso func(Step)) []Step {
	r := make([]Step, len(vs))
	d := g.Doc()
	dicho := eleccion{d, vs, g.manda(d, vs)}
	_, orden := g.previo(d, vs)
	var w sync.WaitGroup
	for i, v := range vs {
		w.Go(func() {
			p := Step{ID: v.ID, Name: v.Name, Key: v.Key}
			err := g.vincularUno(ctx, v, dicho, &p, progreso)
			if err != nil {
				p.Phase, p.Detail = PhaseFailed, err.Error()
			}
			r[i] = p
			progreso(p)
		})
	}
	w.Wait()
	if len(vs) > 1 && len(orden) > 0 {
		g.cambiar(func(m *memoria) { m.Doc.Place(g.yo, orden) })
	}
	return r
}

// eleccion es lo que se confirmó con el «sí».
type eleccion struct {
	doc   *group.Doc
	vs    []Neighbour
	manda string
}

var errCancelado = errors.New("cancelado: no se ha vinculado")

func explicar(ctx context.Context, err error, nombre string) error {
	if ctx.Err() != nil {
		return errCancelado
	}
	if errors.Is(err, canal.ErrRefused) {
		return fmt.Errorf("%s contesta, pero no acepta la conexión: comprueba que los dos equipos usan la misma cuenta de Tailscale y que trun está al día en ellos", nombre)
	}
	switch situacion(err) {
	case NoTrun:
		return fmt.Errorf("%s no tiene trun, o no está en marcha: instálalo allí con la línea de instalación", nombre)
	default:
		return fmt.Errorf("%s no contesta: comprueba que está encendido y que su cortafuegos y las reglas de Tailscale dejan pasar el puerto de trun", nombre)
	}
}

func (g *Manager) vincularUno(ctx context.Context, v Neighbour, dicho eleccion, p *Step, progreso func(Step)) error {
	fase := func(f string) { p.Phase = f; progreso(*p) }
	fase(PhaseConnecting)
	if !v.nodo.OnlineState {
		return fmt.Errorf("%s está apagado o sin red: enciéndelo y vuelve a intentarlo", v.Name)
	}
	e, err := g.id.DialNew(ctx, g.dirDe(v.nodo))
	if err != nil {
		return explicar(ctx, err, v.Name)
	}
	defer e.Close()
	defer context.AfterFunc(ctx, func() { e.Close() })()
	p.Key = e.Key
	if g.juntos(ctx, e.Key, v) { // ya entró con otro de los marcados, o se repite para probar
		return g.probar(ctx, e.Key, p, progreso)
	}
	pr := g.presentarse()
	if err := e.Send(Msj{T: "vincular", Present: pr}); err != nil {
		return explicar(ctx, err, v.Name)
	}
	end := make(chan struct{})
	defer close(end)
	go seguir(e, end)
	limite := time.Now().Add(g.Deadline + 10*time.Second)
	var own *group.Doc
	yaEsta := g.entraConOtro(e)
	defer yaEsta()
	for own == nil {
		var m Msj
		if err := e.Receive(&m, canal.Silence); err != nil || m.T == "no" {
			if yaEsta() {
				return g.probar(ctx, e.Key, p, progreso)
			}
			if err != nil {
				return explicar(ctx, err, v.Name)
			}
		}
		switch m.T {
		case "sigo":
			if time.Now().After(limite) {
				return fmt.Errorf("nadie lo ha aceptado en %s: vuelve a intentarlo y acéptalo allí", v.Name)
			}
		case "espera":
			fase(PhaseWaiting)
		case "no":
			return errors.New(m.Reason)
		case "acepto":
			if m.Present == nil || m.Present.Doc == nil {
				return errors.New("contesta algo que no se entiende")
			}
			if m.Present.Protocol < Protocol {
				return fmt.Errorf("la versión de trun de %s es demasiado vieja: vuelve a instalarlo allí con la línea de instalación", v.Name)
			}
			own = m.Present.Doc.Clone()
			if yaEsta() {
				return g.probar(ctx, e.Key, p, progreso)
			}
		}
	}
	if own.Peers[e.Key] == nil {
		return errors.New("contesta algo que no se entiende")
	}
	if err := g.loDicho(v, dicho, own); err != nil {
		return err
	}
	fase(PhaseLinking)
	select { // de una en una: cada una parte del grupo que dejó la anterior
	case g.uno <- struct{}{}:
	case <-ctx.Done():
		return errCancelado
	}
	release := sync.OnceFunc(func() { <-g.uno })
	defer release()
	if g.Doc().Member(g.yo, e.Key) == nil || own.Member(e.Key, g.yo) == nil {
		id := azar(8)
		var unido *group.Doc
		g.mu.Lock()
		unido, _ = group.Join(g.m.Doc, own, g.yo, e.Key, id, time.Now().UnixMilli(), dicho.manda)
		g.adoptar(unido)
		g.m.Closed = false // vincular desde aquí vuelve a abrirlo (R-10)
		g.guardar()
		g.mu.Unlock()
		var m Msj
		err := e.Send(Msj{T: "hecho", Doc: unido})
		for err == nil && m.T != "ok" {
			err = e.Receive(&m, canal.Silence)
		}
		if err != nil {
			// No se sabe si el otro llegó a guardarlo: se deshace, y si lo hizo se
			// enterará al hablar (R-11: el que falla no deja nada a medias).
			g.cambiar(func(m *memoria) { m.Doc.Undo(id) })
			return explicar(ctx, err, v.Name)
		}
		g.Log("vinculado con %s (%s)", v.Name, e.Key)
		g.repartir(true)
	}
	release()
	return g.probar(ctx, e.Key, p, progreso)
}

// juntos dice si los dos se tienen ya en su grupo. Si solo lo cree este, hay que volver
// a vincularlo; antes se da un momento a que le llegue lo que se acaba de vincular.
func (g *Manager) juntos(ctx context.Context, key string, v Neighbour) bool {
	for i := 0; g.Doc().Member(g.yo, key) != nil; i++ {
		if g.Situation(key).Connected {
			return true
		}
		p, k, err := g.mirar(ctx, g.dirDe(v.nodo))
		if err != nil || k != key || p.Doc.Member(key, g.yo) != nil {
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
func (g *Manager) entraConOtro(e *canal.Conn) func() bool {
	end, esta, acaba := make(chan struct{}), false, make(chan struct{})
	go func() {
		defer close(acaba)
		t := time.NewTicker(200 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-end:
				return
			case <-t.C:
				if g.Doc().Member(g.yo, e.Key) != nil && g.Situation(e.Key).Connected {
					esta = true
					e.Close() // al cortar, allí se retira la pregunta
					return
				}
			}
		}
	}()
	una := sync.OnceFunc(func() { close(end) })
	return func() bool { una(); <-acaba; return esta }
}

// loDicho comprueba que lo que va a entrar es lo que se enseñó antes del «sí» (R-9): el
// otro pudo vincularse o cambiar mientras tanto.
func (g *Manager) loDicho(v Neighbour, dicho eleccion, own *group.Doc) error {
	if v.pres == nil {
		return nil
	}
	if own.Peers[v.Key] == nil {
		return fmt.Errorf("%s contesta con otra clave que hace un momento: vuelve a mirar la lista y repítelo", v.Name)
	}
	d, before := g.Doc(), v.pres.Doc
	otra := fmt.Errorf("%s ha cambiado mientras tanto y entrarían otros equipos o quedarían otros ajustes: vuelve a mirar la lista y repítelo", v.Name)
	for _, e := range own.Members(v.Key) {
		if before.Member(v.Key, e.Key) == nil && d.Member(g.yo, e.Key) == nil {
			return otra
		}
	}
	vs := slices.Clone(dicho.vs)
	for i := range vs {
		if vs[i].ID == v.ID {
			p := *v.pres
			p.Doc = own
			vs[i].pres = &p
		}
	}
	if g.manda(dicho.doc, vs) != dicho.manda {
		return otra
	}
	return nil
}

func seguir(e *canal.Conn, end chan struct{}) {
	t := time.NewTicker(canal.Heartbeat)
	defer t.Stop()
	for {
		select {
		case <-end:
			return
		case <-t.C:
			if e.Send(Msj{T: "sigo"}) != nil {
				return
			}
		}
	}
}

// probar espera a la conexión de verdad, la del servicio, y dice por qué red va (R-12).
func (g *Manager) probar(ctx context.Context, key string, p *Step, progreso func(Step)) error {
	p.Phase, p.Name = PhaseTrying, g.Doc().Names(g.yo)[key]
	progreso(*p)
	limite := time.Now().Add(12 * time.Second)
	for {
		s := g.Situation(key)
		// Si sale por Tailscale, se da un momento a que el otro lado abra por la wifi.
		if s.Connected && s.Latency > 0 && (s.Network == red.Wifi || time.Until(limite) < 8*time.Second) {
			p.Phase, p.Network, p.MS, p.Notice, p.Different = PhaseDone, s.Network, max(1, s.Latency.Milliseconds()), TailscaleCause(s), s.Version != g.Version
			return nil
		}
		if time.Now().After(limite) {
			p.Phase, p.Notice = PhaseDone, "Vinculado, pero todavía no contesta. trun lo seguirá intentando solo."
			return nil
		}
		select {
		case <-ctx.Done(): // ya está vinculado: cancelar solo deja de esperar
			p.Phase = PhaseDone
			return nil
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// CausaTailscale explica por qué no se va por la wifi estando los dos en ella.
func TailscaleCause(s Situation) string {
	if s.Network != red.Tailscale || !s.SameWifi {
		return ""
	}
	if red.System() == "macos" {
		return "Los dos están en la misma wifi y aun así va por Tailscale. Mira si trun tiene permiso en Ajustes del Sistema › Privacidad y seguridad › Red local, el cortafuegos del otro equipo, o si la wifi aísla a sus equipos."
	}
	return "Los dos están en la misma wifi y aun así va por Tailscale. Mira el cortafuegos de los dos equipos, el permiso «Red local» si uno es un Mac, o si la wifi aísla a sus equipos."
}

// primero atiende el primer contacto de un equipo de la misma cuenta, por Tailscale.
func (g *Manager) first(e *canal.Conn) {
	defer e.Close()
	var m Msj
	if e.Receive(&m, canal.Silence) != nil {
		return
	}
	switch {
	case m.T == "mirar":
		_ = e.Send(Msj{T: "soy", Present: g.presentarse()})
	case m.T == "vincular" && m.Present != nil && m.Present.Doc != nil:
		g.recibirVinculo(e, m.Present)
	}
}

func (g *Manager) recibirVinculo(e *canal.Conn, p *Introduction) {
	no := func(f string, a ...any) { _ = e.Send(Msj{T: "no", Reason: fmt.Sprintf(f, a...)}) }
	g.mu.Lock()
	yo := g.m.Doc.Names(g.yo)[g.yo]
	directo := g.m.Installer != "" && e.Key == g.m.Installer && !g.m.Tried
	cerrado := g.m.Closed
	g.mu.Unlock()
	switch {
	case cerrado:
		no("%s no acepta vinculaciones: alguien pulsó allí «No he sido yo». Vincúlalo desde ese equipo", yo)
		return
	case p.Protocol != Protocol:
		no("%s lleva una versión de trun que no se entiende con esta: actualiza la más vieja con la línea de instalación", yo)
		return
	}
	end := make(chan struct{})
	defer close(end)
	go seguir(e, end)
	nombre := e.PeerNode.Name // el de Tailscale: no se puede fingir
	if nombre == "" {
		nombre = p.Name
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
	if e.Send(Msj{T: "acepto", Present: g.presentarse()}) != nil {
		return
	}
	var m Msj
	limite := time.Now().Add(30 * time.Second)
	for m.T != "hecho" {
		if e.Receive(&m, canal.Silence) != nil || time.Now().After(limite) {
			return
		}
	}
	if m.Doc == nil {
		return
	}
	d := m.Doc.Clone()
	if d.Member(g.yo, e.Key) == nil || !d.Peers[g.yo].Is() {
		no("la vinculación que llega no se entiende")
		return
	}
	g.mu.Lock()
	g.adoptar(d)
	g.guardar()
	g.mu.Unlock()
	_ = e.Send(Msj{T: "ok"})
	g.Log("vinculado por %s (%s)", nombre, e.Key)
	g.repartir(true)
}

// preguntar espera a que una persona lo acepte en este equipo.
func (g *Manager) preguntar(e *canal.Conn, nombre string) bool {
	id, s := azar(6), &LinkRequest{Key: e.Key, Name: nombre, desde: time.Now(), respuesta: make(chan bool, 1)}
	g.mu.Lock()
	for k, v := range g.pedidas { // la misma, repetida: vale la última
		if v.Key == e.Key {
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
	if e.Send(Msj{T: "espera"}) != nil {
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
			if !sigue || e.Receive(&m, canal.Silence) != nil {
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
	case <-time.After(g.Deadline):
	}
	return false
}

func (g *Manager) avisarCambio() {
	if g.OnChange != nil {
		g.OnChange()
	}
}
