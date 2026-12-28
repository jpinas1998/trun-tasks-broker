package link

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"sync"
	"time"

	"trun/internal/canal"
	"trun/internal/grupo"
	"trun/internal/red"
)

// Msj es un mensaje de la conexión de control o del primer contacto.
type Msj struct {
	T         string           `json:"t"`
	Doc       *group.Doc       `json:"doc,omitempty"`
	Rejection *group.Rejection `json:"rechazo,omitempty"`
	Card      string           `json:"ficha,omitempty"` // para reconocer la conexión que marca el otro
	Version   string           `json:"version,omitempty"`
	Local     *network.Local   `json:"local,omitempty"`
	N         int64            `json:"n,omitempty"`
	Kind      string           `json:"tipo,omitempty"`
	Body      json.RawMessage  `json:"cuerpo,omitempty"`
	Present   *Introduction    `json:"presente,omitempty"`
	Name      string           `json:"nombre,omitempty"`
	Reason    string           `json:"motivo,omitempty"`
}

// Cabecera dice para qué se abre una conexión entre equipos del grupo.
type Header struct {
	Kind string          `json:"tipo"`
	Card string          `json:"ficha,omitempty"`
	Body json.RawMessage `json:"cuerpo,omitempty"`
}

const (
	controlKind = "control"
	inverseKind = "inversa"
)

// control es la conexión abierta con un equipo del grupo.
type control struct {
	e        *channel.Conn
	dialedMe bool
	since    time.Time
	version  string
	local    network.Local
	latency  time.Duration
	sent     map[int64]time.Time
	n        int64
	end      chan struct{} // se cierra al acabar
}

// Situacion es cómo está la conexión con un equipo del grupo.
type Situation struct {
	Connected bool          `json:"conectado"`
	Network   string        `json:"red,omitempty"`
	Latency   time.Duration `json:"latencia,omitempty"`
	Version   string        `json:"version,omitempty"`
	SameWifi  bool          `json:"misma_wifi,omitempty"`
	Direct    bool          `json:"directo,omitempty"`   // Tailscale va directo
	Repeater  string        `json:"repetidor,omitempty"` // o por internet, por este
	Guest     bool          `json:"ajeno,omitempty"`     // responde, pero no sabe que este es de su grupo
}

func (g *Manager) Situation(key string) Situation {
	g.mu.Lock()
	defer g.mu.Unlock()
	c := g.controls[key]
	if c == nil || c.version == "" { // hasta su primer latido no se sabe nada de él
		return Situation{Guest: g.guests[key]}
	}
	s := Situation{Connected: true, Network: c.e.Network, Latency: c.latency, Version: c.version, SameWifi: g.local.SameNetwork(c.local)}
	if e := g.m.Doc.Peers[key]; e != nil {
		for _, n := range g.account.Peers {
			if n.ID == e.Card.V.PeerNode {
				s.Direct, s.Repeater = n.Direct != "", n.Repeated
			}
		}
	}
	return s
}

// perseguir mantiene la conexión con un equipo mientras esté en el grupo.
func (g *Manager) chase(key string, ya chan struct{}) {
	defer func() {
		g.mu.Lock()
		delete(g.chases, key)
		delete(g.guests, key)
		g.mu.Unlock()
	}()
	waits := time.Second
	var looked time.Time
	failures := 0
	for g.ctx.Err() == nil {
		g.mu.Lock()
		e := g.m.Doc.Member(g.yo, key)
		c := g.controls[key]
		var dirs []string
		if e != nil {
			dirs = slices.Clone(e.Card.V.Addresses)
		}
		g.mu.Unlock()
		if e == nil {
			return
		}
		if c != nil {
			waits, failures = time.Second, 0
		}
		pause := waits
		switch {
		case c == nil:
			// Marcar bien no dice que lo acepten: el rechazo llega después.
			waits = min(waits*2, retryAt)
			g.connect(key, dirs)
			if failures++; failures > 1 && time.Since(looked) > tryWifi {
				looked = time.Now()
				g.knowsMe(key, dirs)
			}
		case c.e.Network == network.Tailscale && time.Since(c.since) > time.Second:
			// Yendo por Tailscale se vuelve a probar la wifi (R-21).
			pause = tryWifi
			dirs = slices.DeleteFunc(dirs, network.OfTailscale)
			if len(dirs) > 0 {
				g.connect(key, dirs)
			}
		default:
			pause = retryAt
			if c.e.Network == network.Tailscale {
				pause = time.Second
			}
		}
		select {
		case <-g.ctx.Done():
		case <-ya:
		case <-time.After(pause):
		}
	}
}

// meConoce distingue a un equipo apagado de uno que contesta pero no conoce a este:
// pasa si quien los presentó dejó el grupo antes de que se vieran.
func (g *Manager) knowsMe(key string, dirs []string) {
	i := slices.IndexFunc(dirs, network.OfTailscale)
	if i < 0 {
		return
	}
	p, k, err := g.look(g.ctx, dirs[i])
	guest := err == nil && k == key && p.Doc.Member(key, g.yo) == nil
	g.mu.Lock()
	defer g.mu.Unlock()
	if guest && !g.guests[key] {
		g.Log("%s no conoce a este equipo: hay que volver a vincularlo", key)
	}
	g.guests[key] = guest
}

func (g *Manager) connect(key string, dirs []string) {
	e, err := g.id.MarkIt(g.ctx, dirs, key)
	if err != nil {
		return
	}
	if e.Send(Header{Kind: controlKind}) != nil {
		e.Close()
		return
	}
	go g.speak(e, true)
}

// llega recibe una conexión ya comprobada.
func (g *Manager) arrives(e *channel.Conn) {
	if e.New {
		g.first(e)
		return
	}
	var c Header
	if e.Receive(&c, channel.Silence) != nil {
		e.Close()
		return
	}
	if e.Treatment == channel.OfRemoval {
		g.mu.Lock()
		r, ok := g.refusal(e.Key)
		bye := g.removal(r)
		g.mu.Unlock()
		if ok && e.Send(bye) == nil {
			var m Msj
			if e.Receive(&m, 5*time.Second) == nil && m.T == "enterado" && r.Reason == group.Output {
				g.dismissedPeer(e.Key)
			}
		}
		e.Close()
		return
	}
	switch c.Kind {
	case controlKind:
		g.speak(e, false)
	case inverseKind:
		g.mu.Lock()
		ch := g.areWaiting[c.Card]
		delete(g.areWaiting, c.Card)
		g.mu.Unlock()
		if ch == nil {
			e.Close()
			return
		}
		ch <- e
	default:
		g.opens(e, c)
	}
}

// apuntar lleva la cuenta de lo que se abre para un trabajo o una copia, para cortarlo
// si se desvincula al otro. Falso si ya no está en el grupo.
func (g *Manager) note(e *channel.Conn) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.m.Doc.Member(g.yo, e.Key) == nil || g.ctx.Err() != nil {
		return false
	}
	g.openedOnes[e] = true
	e.OnClose = sync.OnceFunc(func() {
		g.mu.Lock()
		delete(g.openedOnes, e)
		g.mu.Unlock()
	})
	return true
}

// baja es lo que se le manda a quien ya no está.
func (g *Manager) removal(r group.Rejection) *Msj {
	m := &Msj{T: "baja", Rejection: &r}
	if r.Reason == group.Output {
		m.Doc = g.m.Last
	}
	return m
}

func (g *Manager) opens(e *channel.Conn, c Header) {
	if g.Serve == nil || !g.note(e) {
		e.Close()
		return
	}
	g.Serve(e, c)
}

// mejor decide cuál se queda cuando hay dos conexiones con el mismo equipo. Los dos
// lados llegan a lo mismo: la wifi antes que Tailscale; si no, la que marcó el de
// clave menor; y si no, la última.
func (g *Manager) better(newer, oldOne *control) bool {
	if newer.e.Network != oldOne.e.Network {
		return newer.e.Network == network.Wifi
	}
	lesserMark := func(c *control) bool { return c.dialedMe == (g.yo < c.e.Key) }
	if a, b := lesserMark(newer), lesserMark(oldOne); a != b {
		return a
	}
	return true
}

// hablar atiende la conexión de control hasta que se corta.
func (g *Manager) speak(e *channel.Conn, dialedMe bool) {
	c := &control{e: e, dialedMe: dialedMe, since: time.Now(), sent: map[int64]time.Time{}, end: make(chan struct{})}
	if dialedMe { // el primer mensaje dice si sigue en el grupo
		if e.Send(g.heartbeat(c)) != nil {
			e.Close()
			return
		}
	}
	entered := false
	defer func() {
		close(c.end)
		e.Close()
		g.mu.Lock()
		myOne := g.controls[e.Key] == c
		if myOne {
			delete(g.controls, e.Key)
			if ch := g.chases[e.Key]; ch != nil {
				warn(ch)
			}
		}
		g.mu.Unlock()
		if myOne && entered {
			g.Log("sin conexión con %s", e.Key)
			if g.OnDrop != nil {
				g.OnDrop(e.Key)
			}
		}
	}()
	enter := func() bool {
		g.mu.Lock()
		if g.m.Doc.Member(g.yo, e.Key) == nil {
			g.mu.Unlock()
			return false
		}
		if v := g.controls[e.Key]; v != nil {
			if !g.better(c, v) {
				g.mu.Unlock()
				return false
			}
			defer v.e.Close()
			c.version, c.local = v.version, v.local // es el mismo equipo, por otra red
		}
		g.controls[e.Key] = c
		delete(g.guests, e.Key)
		doc := g.m.Doc.Clone()
		g.mu.Unlock()
		entered = true
		g.Log("conectado con %s por %s", e.Key, e.Network)
		if !dialedMe && e.Send(g.heartbeat(c)) != nil {
			return false
		}
		if e.Send(Msj{T: "grupo", Doc: doc}) != nil {
			return false
		}
		go func() {
			t := time.NewTicker(channel.Heartbeat)
			defer t.Stop()
			for {
				select {
				case <-c.end:
					return
				case <-t.C:
					if e.Send(g.heartbeat(c)) != nil {
						e.Close()
						return
					}
				}
			}
		}()
		return true
	}
	for {
		var m Msj
		if err := e.Receive(&m, channel.Silence); err != nil {
			return
		}
		if m.T == "baja" {
			if m.Rejection != nil {
				_ = e.Send(Msj{T: "enterado"})
				g.rejected(e.Key, *m.Rejection, m.Doc)
			}
			return
		}
		if !entered {
			if !enter() {
				return
			}
		}
		// Quien ha dejado el grupo ya no cuenta nada: solo que se ha enterado.
		g.mu.Lock()
		goOn := g.goOn(c)
		g.mu.Unlock()
		if !goOn {
			if m.T == "enterado" {
				g.dismissedPeer(e.Key)
				return
			}
			continue
		}
		switch m.T {
		case "latido":
			g.mu.Lock()
			c.version = m.Version
			if m.Local != nil {
				c.local = *m.Local
			}
			g.mu.Unlock()
			_ = e.Send(Msj{T: "eco", N: m.N})
			if g.OnHeartbeat != nil && len(m.Body) > 0 {
				g.OnHeartbeat(e.Key, m.Body)
			}
		case "eco":
			g.mu.Lock()
			if t, ok := c.sent[m.N]; ok {
				c.latency = time.Since(t)
				delete(c.sent, m.N)
			}
			g.mu.Unlock()
		case "grupo":
			if m.Doc != nil {
				g.merge(c, m.Doc.Clone())
			}
		case "marca":
			go g.dialBack(e.Key, m.Card)
		case "mensaje":
			if g.OnMessage != nil {
				g.OnMessage(e.Key, m.Kind, m.Body)
			}
		}
	}
}

func (g *Manager) heartbeat(c *control) Msj {
	var b json.RawMessage
	if g.State != nil {
		b, _ = json.Marshal(g.State())
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	c.n++
	clear(c.sent)
	c.sent[c.n] = time.Now()
	l := g.local
	l.Addresses = nil
	return Msj{T: "latido", N: c.n, Version: g.Version, Local: &l, Body: b}
}

// Latir manda ahora el estado a todos, sin esperar al siguiente latido.
func (g *Manager) Beat() {
	g.mu.Lock()
	cs := make([]*control, 0, len(g.controls))
	for _, c := range g.controls {
		cs = append(cs, c)
	}
	g.mu.Unlock()
	for _, c := range cs {
		go c.e.Send(g.heartbeat(c))
	}
}

// Enviar manda un mensaje propio de quien usa el gestor.
func (g *Manager) Send(key, kind string, body any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	g.mu.Lock()
	c := g.controls[key]
	g.mu.Unlock()
	if c == nil {
		return ErrOffline
	}
	return c.e.Send(Msj{T: "mensaje", Kind: kind, Body: b})
}

// ErrSinConexion: el equipo está en el grupo, pero ahora no responde.
var ErrOffline = errors.New("no está conectado")

// sigue dice si una conexión es la que vale de un equipo del grupo. Con g.mu tomado.
func (g *Manager) goOn(c *control) bool {
	return g.controls[c.e.Key] == c && g.m.Doc.Member(g.yo, c.e.Key) != nil
}

func (g *Manager) merge(c *control, own *group.Doc) {
	if myOne := own.Peers[g.yo]; myOne != nil && !myOne.Is() {
		g.mu.Lock()
		away := myOne.Removal >= g.m.Doc.Peers[g.yo].Joined
		g.mu.Unlock()
		if away {
			g.removed(c.e.Key, group.Rejection{Removal: myOne.Removal, Delete: myOne.Delete})
			return
		}
	}
	equal := false
	g.mu.Lock()
	equal = g.m.Doc.Same(own)
	g.mu.Unlock()
	if equal {
		return
	}
	goOn := false
	g.replace(func(m *memory) {
		if goOn = g.goOn(c); goOn { // pudo dejar el grupo mientras se leía esto
			g.adopt(own)
			m.Doc.SplitColours(g.yo)
		}
	})
	if d := g.Doc(); goOn && !d.Same(own) {
		_ = c.e.Send(Msj{T: "grupo", Doc: d})
	}
}

// rechazado: el otro dice que este equipo ya no está con él (R-27).
func (g *Manager) rejected(key string, r group.Rejection, doc *group.Doc) {
	switch r.Reason {
	case group.Output:
		g.Log("%s ha salido del grupo", key)
		g.replace(func(m *memory) {
			if m.Doc.Member(g.yo, key) == nil {
				return
			}
			if doc != nil && doc.Clone().Member(g.yo, key) != nil {
				g.adopt(doc.Clone())
			}
			m.Doc.Remove(key, group.Output, false)
		})
	case group.Undone:
		g.replace(func(m *memory) {
			if m.Doc.Member(g.yo, key) == nil {
				return
			}
			for _, u := range r.Unions {
				m.Doc.Undo(u)
			}
			g.guests[key] = m.Doc.Member(g.yo, key) != nil
		})
	default:
		g.removed(key, r)
	}
}

// Abrir abre una conexión nueva con un equipo del grupo, por la mejor red. Si este no
// puede marcar, pide al otro que marque él (R-22).
func (g *Manager) Open(ctx context.Context, key string, c Header) (*channel.Conn, error) {
	g.mu.Lock()
	m := g.m.Doc.Member(g.yo, key)
	ctl := g.controls[key]
	g.mu.Unlock()
	if m == nil {
		return nil, errors.New("no está vinculado")
	}
	e, err := g.id.MarkIt(ctx, m.Card.V.Addresses, key)
	if ctl != nil && (err != nil || e.Network == network.Tailscale && ctl.e.Network == network.Wifi) {
		if o := g.askMark(ctx, ctl); o != nil && (err != nil || o.Network == network.Wifi) {
			if err == nil {
				e.Close()
			}
			e, err = o, nil
		} else if o != nil {
			o.Close()
		}
	}
	if err != nil {
		return nil, err
	}
	if !g.note(e) {
		e.Close()
		return nil, errors.New("ya no está vinculado")
	}
	if err := e.Send(c); err != nil {
		e.Close()
		return nil, err
	}
	return e, nil
}

// Medir dice cuánto tarda en abrirse una conexión con un equipo por cada red. La que no
// contesta no está (0004, R-13).
func (g *Manager) Measure(ctx context.Context, key string) map[string]time.Duration {
	g.mu.Lock()
	m := g.m.Doc.Member(g.yo, key)
	g.mu.Unlock()
	if m == nil {
		return nil
	}
	ctx, end := context.WithTimeout(ctx, 2*time.Second)
	defer end()
	type measured struct {
		network string
		t       time.Duration
	}
	ch := make(chan measured, len(m.Card.V.Addresses))
	for _, d := range m.Card.V.Addresses {
		go func() {
			x := measured{}
			for range 3 { // la mejor de tres: la primera puede pillar dormida la wifi de un portátil
				t0 := time.Now()
				c, err := (&net.Dialer{}).DialContext(ctx, "tcp", d)
				if err != nil {
					break
				}
				c.Close()
				if t := time.Since(t0); x.network == "" || t < x.t {
					x = measured{network.Name(d), t}
				}
			}
			ch <- x
		}()
	}
	r := map[string]time.Duration{}
	for range m.Card.V.Addresses {
		if x := <-ch; x.network != "" && (r[x.network] == 0 || x.t < r[x.network]) {
			r[x.network] = x.t
		}
	}
	return r
}

func (g *Manager) askMark(ctx context.Context, c *control) *channel.Conn {
	f, ch := random(16), make(chan *channel.Conn, 1)
	g.mu.Lock()
	g.areWaiting[f] = ch
	g.mu.Unlock()
	forget := func() *channel.Conn {
		g.mu.Lock()
		delete(g.areWaiting, f)
		g.mu.Unlock()
		select {
		case e := <-ch:
			return e
		default:
			return nil
		}
	}
	if c.e.Send(Msj{T: "marca", Card: f}) != nil {
		return forget()
	}
	select {
	case e := <-ch:
		return e
	case <-ctx.Done():
	case <-time.After(7 * time.Second):
	}
	return forget()
}

func (g *Manager) dialBack(key, card string) {
	g.mu.Lock()
	m := g.m.Doc.Member(g.yo, key)
	g.mu.Unlock()
	if m == nil {
		return
	}
	e, err := g.id.MarkIt(g.ctx, m.Card.V.Addresses, key)
	if err != nil {
		return
	}
	var c Header
	if e.Send(Header{Kind: inverseKind, Card: card}) != nil || e.Receive(&c, channel.Silence) != nil {
		e.Close()
		return
	}
	g.opens(e, c)
}

// despedirse avisa de que este equipo salió a los que entonces no contestaban.
func (g *Manager) sayGoodbye() {
	for {
		g.mu.Lock()
		stillMissing := map[string][]string{}
		for k, d := range g.m.Farewells {
			if g.controls[k] == nil {
				stillMissing[k] = d
			}
		}
		bye := g.removal(group.Rejection{Reason: group.Output})
		g.mu.Unlock()
		for k, dirs := range stillMissing {
			e, err := g.id.MarkIt(g.ctx, dirs, k)
			if err != nil {
				continue
			}
			var m Msj
			if e.Send(Header{Kind: controlKind}) == nil && e.Send(bye) == nil && told(e, &m) {
				g.dismissedPeer(k)
			}
			e.Close()
		}
		select {
		case <-g.ctx.Done():
			return
		case <-time.After(retryAt):
		}
	}
}

func (g *Manager) dismissedPeer(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.m.Farewells[key]; ok {
		delete(g.m.Farewells, key)
		if len(g.m.Farewells) == 0 {
			g.m.Last = nil
		}
		g.save()
	}
}

// enterado espera la respuesta a una despedida, y pasa por alto lo demás que llegue.
func told(e *channel.Conn, m *Msj) bool {
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); {
		if e.Receive(m, 5*time.Second) != nil {
			return false
		}
		if m.T == "enterado" || m.T == "baja" { // «baja»: ya sabía que no estaban juntos
			return true
		}
	}
	return false
}
