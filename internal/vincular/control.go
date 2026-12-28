package vincular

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
	Local     *red.Local       `json:"local,omitempty"`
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
	tipoControl = "control"
	tipoInversa = "inversa"
)

// control es la conexión abierta con un equipo del grupo.
type control struct {
	e        *canal.Conn
	marcoYo  bool
	desde    time.Time
	version  string
	local    red.Local
	latencia time.Duration
	enviado  map[int64]time.Time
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
	c := g.controles[key]
	if c == nil || c.version == "" { // hasta su primer latido no se sabe nada de él
		return Situation{Guest: g.ajenos[key]}
	}
	s := Situation{Connected: true, Network: c.e.Network, Latency: c.latencia, Version: c.version, SameWifi: g.local.SameNetwork(c.local)}
	if e := g.m.Doc.Peers[key]; e != nil {
		for _, n := range g.cuenta.Peers {
			if n.ID == e.Card.V.PeerNode {
				s.Direct, s.Repeater = n.Direct != "", n.Repeated
			}
		}
	}
	return s
}

// perseguir mantiene la conexión con un equipo mientras esté en el grupo.
func (g *Manager) perseguir(key string, ya chan struct{}) {
	defer func() {
		g.mu.Lock()
		delete(g.persigue, key)
		delete(g.ajenos, key)
		g.mu.Unlock()
	}()
	waits := time.Second
	var mirado time.Time
	fallos := 0
	for g.ctx.Err() == nil {
		g.mu.Lock()
		e := g.m.Doc.Member(g.yo, key)
		c := g.controles[key]
		var dirs []string
		if e != nil {
			dirs = slices.Clone(e.Card.V.Addresses)
		}
		g.mu.Unlock()
		if e == nil {
			return
		}
		if c != nil {
			waits, fallos = time.Second, 0
		}
		pausa := waits
		switch {
		case c == nil:
			// Marcar bien no dice que lo acepten: el rechazo llega después.
			waits = min(waits*2, reintento)
			g.conectar(key, dirs)
			if fallos++; fallos > 1 && time.Since(mirado) > probarWifi {
				mirado = time.Now()
				g.meConoce(key, dirs)
			}
		case c.e.Network == red.Tailscale && time.Since(c.desde) > time.Second:
			// Yendo por Tailscale se vuelve a probar la wifi (R-21).
			pausa = probarWifi
			dirs = slices.DeleteFunc(dirs, red.OfTailscale)
			if len(dirs) > 0 {
				g.conectar(key, dirs)
			}
		default:
			pausa = reintento
			if c.e.Network == red.Tailscale {
				pausa = time.Second
			}
		}
		select {
		case <-g.ctx.Done():
		case <-ya:
		case <-time.After(pausa):
		}
	}
}

// meConoce distingue a un equipo apagado de uno que contesta pero no conoce a este:
// pasa si quien los presentó dejó el grupo antes de que se vieran.
func (g *Manager) meConoce(key string, dirs []string) {
	i := slices.IndexFunc(dirs, red.OfTailscale)
	if i < 0 {
		return
	}
	p, k, err := g.mirar(g.ctx, dirs[i])
	ajeno := err == nil && k == key && p.Doc.Member(key, g.yo) == nil
	g.mu.Lock()
	defer g.mu.Unlock()
	if ajeno && !g.ajenos[key] {
		g.Log("%s no conoce a este equipo: hay que volver a vincularlo", key)
	}
	g.ajenos[key] = ajeno
}

func (g *Manager) conectar(key string, dirs []string) {
	e, err := g.id.MarkIt(g.ctx, dirs, key)
	if err != nil {
		return
	}
	if e.Send(Header{Kind: tipoControl}) != nil {
		e.Close()
		return
	}
	go g.hablar(e, true)
}

// llega recibe una conexión ya comprobada.
func (g *Manager) llega(e *canal.Conn) {
	if e.New {
		g.first(e)
		return
	}
	var c Header
	if e.Receive(&c, canal.Silence) != nil {
		e.Close()
		return
	}
	if e.Treatment == canal.OfRemoval {
		g.mu.Lock()
		r, ok := g.refusal(e.Key)
		adios := g.baja(r)
		g.mu.Unlock()
		if ok && e.Send(adios) == nil {
			var m Msj
			if e.Receive(&m, 5*time.Second) == nil && m.T == "enterado" && r.Reason == group.Output {
				g.despedido(e.Key)
			}
		}
		e.Close()
		return
	}
	switch c.Kind {
	case tipoControl:
		g.hablar(e, false)
	case tipoInversa:
		g.mu.Lock()
		ch := g.esperan[c.Card]
		delete(g.esperan, c.Card)
		g.mu.Unlock()
		if ch == nil {
			e.Close()
			return
		}
		ch <- e
	default:
		g.abre(e, c)
	}
}

// apuntar lleva la cuenta de lo que se abre para un trabajo o una copia, para cortarlo
// si se desvincula al otro. Falso si ya no está en el grupo.
func (g *Manager) apuntar(e *canal.Conn) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.m.Doc.Member(g.yo, e.Key) == nil || g.ctx.Err() != nil {
		return false
	}
	g.abiertos[e] = true
	e.OnClose = sync.OnceFunc(func() {
		g.mu.Lock()
		delete(g.abiertos, e)
		g.mu.Unlock()
	})
	return true
}

// baja es lo que se le manda a quien ya no está.
func (g *Manager) baja(r group.Rejection) *Msj {
	m := &Msj{T: "baja", Rejection: &r}
	if r.Reason == group.Output {
		m.Doc = g.m.Last
	}
	return m
}

func (g *Manager) abre(e *canal.Conn, c Header) {
	if g.Serve == nil || !g.apuntar(e) {
		e.Close()
		return
	}
	g.Serve(e, c)
}

// mejor decide cuál se queda cuando hay dos conexiones con el mismo equipo. Los dos
// lados llegan a lo mismo: la wifi antes que Tailscale; si no, la que marcó el de
// clave menor; y si no, la última.
func (g *Manager) mejor(nueva, vieja *control) bool {
	if nueva.e.Network != vieja.e.Network {
		return nueva.e.Network == red.Wifi
	}
	marcaMenor := func(c *control) bool { return c.marcoYo == (g.yo < c.e.Key) }
	if a, b := marcaMenor(nueva), marcaMenor(vieja); a != b {
		return a
	}
	return true
}

// hablar atiende la conexión de control hasta que se corta.
func (g *Manager) hablar(e *canal.Conn, marcoYo bool) {
	c := &control{e: e, marcoYo: marcoYo, desde: time.Now(), enviado: map[int64]time.Time{}, end: make(chan struct{})}
	if marcoYo { // el primer mensaje dice si sigue en el grupo
		if e.Send(g.latido(c)) != nil {
			e.Close()
			return
		}
	}
	entro := false
	defer func() {
		close(c.end)
		e.Close()
		g.mu.Lock()
		mio := g.controles[e.Key] == c
		if mio {
			delete(g.controles, e.Key)
			if ch := g.persigue[e.Key]; ch != nil {
				avisar(ch)
			}
		}
		g.mu.Unlock()
		if mio && entro {
			g.Log("sin conexión con %s", e.Key)
			if g.OnDrop != nil {
				g.OnDrop(e.Key)
			}
		}
	}()
	entrar := func() bool {
		g.mu.Lock()
		if g.m.Doc.Member(g.yo, e.Key) == nil {
			g.mu.Unlock()
			return false
		}
		if v := g.controles[e.Key]; v != nil {
			if !g.mejor(c, v) {
				g.mu.Unlock()
				return false
			}
			defer v.e.Close()
			c.version, c.local = v.version, v.local // es el mismo equipo, por otra red
		}
		g.controles[e.Key] = c
		delete(g.ajenos, e.Key)
		doc := g.m.Doc.Clone()
		g.mu.Unlock()
		entro = true
		g.Log("conectado con %s por %s", e.Key, e.Network)
		if !marcoYo && e.Send(g.latido(c)) != nil {
			return false
		}
		if e.Send(Msj{T: "grupo", Doc: doc}) != nil {
			return false
		}
		go func() {
			t := time.NewTicker(canal.Heartbeat)
			defer t.Stop()
			for {
				select {
				case <-c.end:
					return
				case <-t.C:
					if e.Send(g.latido(c)) != nil {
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
		if err := e.Receive(&m, canal.Silence); err != nil {
			return
		}
		if m.T == "baja" {
			if m.Rejection != nil {
				_ = e.Send(Msj{T: "enterado"})
				g.rechazado(e.Key, *m.Rejection, m.Doc)
			}
			return
		}
		if !entro {
			if !entrar() {
				return
			}
		}
		// Quien ha dejado el grupo ya no cuenta nada: solo que se ha enterado.
		g.mu.Lock()
		sigue := g.sigue(c)
		g.mu.Unlock()
		if !sigue {
			if m.T == "enterado" {
				g.despedido(e.Key)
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
			if t, ok := c.enviado[m.N]; ok {
				c.latencia = time.Since(t)
				delete(c.enviado, m.N)
			}
			g.mu.Unlock()
		case "grupo":
			if m.Doc != nil {
				g.juntar(c, m.Doc.Clone())
			}
		case "marca":
			go g.marcarDeVuelta(e.Key, m.Card)
		case "mensaje":
			if g.OnMessage != nil {
				g.OnMessage(e.Key, m.Kind, m.Body)
			}
		}
	}
}

func (g *Manager) latido(c *control) Msj {
	var b json.RawMessage
	if g.State != nil {
		b, _ = json.Marshal(g.State())
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	c.n++
	clear(c.enviado)
	c.enviado[c.n] = time.Now()
	l := g.local
	l.Addresses = nil
	return Msj{T: "latido", N: c.n, Version: g.Version, Local: &l, Body: b}
}

// Latir manda ahora el estado a todos, sin esperar al siguiente latido.
func (g *Manager) Beat() {
	g.mu.Lock()
	cs := make([]*control, 0, len(g.controles))
	for _, c := range g.controles {
		cs = append(cs, c)
	}
	g.mu.Unlock()
	for _, c := range cs {
		go c.e.Send(g.latido(c))
	}
}

// Enviar manda un mensaje propio de quien usa el gestor.
func (g *Manager) Send(key, tipo string, cuerpo any) error {
	b, err := json.Marshal(cuerpo)
	if err != nil {
		return err
	}
	g.mu.Lock()
	c := g.controles[key]
	g.mu.Unlock()
	if c == nil {
		return ErrOffline
	}
	return c.e.Send(Msj{T: "mensaje", Kind: tipo, Body: b})
}

// ErrSinConexion: el equipo está en el grupo, pero ahora no responde.
var ErrOffline = errors.New("no está conectado")

// sigue dice si una conexión es la que vale de un equipo del grupo. Con g.mu tomado.
func (g *Manager) sigue(c *control) bool {
	return g.controles[c.e.Key] == c && g.m.Doc.Member(g.yo, c.e.Key) != nil
}

func (g *Manager) juntar(c *control, own *group.Doc) {
	if mio := own.Peers[g.yo]; mio != nil && !mio.Is() {
		g.mu.Lock()
		fuera := mio.Removal >= g.m.Doc.Peers[g.yo].Joined
		g.mu.Unlock()
		if fuera {
			g.quitado(c.e.Key, group.Rejection{Removal: mio.Removal, Delete: mio.Delete})
			return
		}
	}
	igual := false
	g.mu.Lock()
	igual = g.m.Doc.Same(own)
	g.mu.Unlock()
	if igual {
		return
	}
	sigue := false
	g.cambiar(func(m *memoria) {
		if sigue = g.sigue(c); sigue { // pudo dejar el grupo mientras se leía esto
			g.adoptar(own)
			m.Doc.SplitColours(g.yo)
		}
	})
	if d := g.Doc(); sigue && !d.Same(own) {
		_ = c.e.Send(Msj{T: "grupo", Doc: d})
	}
}

// rechazado: el otro dice que este equipo ya no está con él (R-27).
func (g *Manager) rechazado(key string, r group.Rejection, doc *group.Doc) {
	switch r.Reason {
	case group.Output:
		g.Log("%s ha salido del grupo", key)
		g.cambiar(func(m *memoria) {
			if m.Doc.Member(g.yo, key) == nil {
				return
			}
			if doc != nil && doc.Clone().Member(g.yo, key) != nil {
				g.adoptar(doc.Clone())
			}
			m.Doc.Remove(key, group.Output, false)
		})
	case group.Undone:
		g.cambiar(func(m *memoria) {
			if m.Doc.Member(g.yo, key) == nil {
				return
			}
			for _, u := range r.Unions {
				m.Doc.Undo(u)
			}
			g.ajenos[key] = m.Doc.Member(g.yo, key) != nil
		})
	default:
		g.quitado(key, r)
	}
}

// Abrir abre una conexión nueva con un equipo del grupo, por la mejor red. Si este no
// puede marcar, pide al otro que marque él (R-22).
func (g *Manager) Open(ctx context.Context, key string, c Header) (*canal.Conn, error) {
	g.mu.Lock()
	m := g.m.Doc.Member(g.yo, key)
	ctl := g.controles[key]
	g.mu.Unlock()
	if m == nil {
		return nil, errors.New("no está vinculado")
	}
	e, err := g.id.MarkIt(ctx, m.Card.V.Addresses, key)
	if ctl != nil && (err != nil || e.Network == red.Tailscale && ctl.e.Network == red.Wifi) {
		if o := g.pedirMarca(ctx, ctl); o != nil && (err != nil || o.Network == red.Wifi) {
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
	if !g.apuntar(e) {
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
	type medida struct {
		red string
		t   time.Duration
	}
	ch := make(chan medida, len(m.Card.V.Addresses))
	for _, d := range m.Card.V.Addresses {
		go func() {
			x := medida{}
			for range 3 { // la mejor de tres: la primera puede pillar dormida la wifi de un portátil
				t0 := time.Now()
				c, err := (&net.Dialer{}).DialContext(ctx, "tcp", d)
				if err != nil {
					break
				}
				c.Close()
				if t := time.Since(t0); x.red == "" || t < x.t {
					x = medida{red.Name(d), t}
				}
			}
			ch <- x
		}()
	}
	r := map[string]time.Duration{}
	for range m.Card.V.Addresses {
		if x := <-ch; x.red != "" && (r[x.red] == 0 || x.t < r[x.red]) {
			r[x.red] = x.t
		}
	}
	return r
}

func (g *Manager) pedirMarca(ctx context.Context, c *control) *canal.Conn {
	f, ch := azar(16), make(chan *canal.Conn, 1)
	g.mu.Lock()
	g.esperan[f] = ch
	g.mu.Unlock()
	olvidar := func() *canal.Conn {
		g.mu.Lock()
		delete(g.esperan, f)
		g.mu.Unlock()
		select {
		case e := <-ch:
			return e
		default:
			return nil
		}
	}
	if c.e.Send(Msj{T: "marca", Card: f}) != nil {
		return olvidar()
	}
	select {
	case e := <-ch:
		return e
	case <-ctx.Done():
	case <-time.After(7 * time.Second):
	}
	return olvidar()
}

func (g *Manager) marcarDeVuelta(key, ficha string) {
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
	if e.Send(Header{Kind: tipoInversa, Card: ficha}) != nil || e.Receive(&c, canal.Silence) != nil {
		e.Close()
		return
	}
	g.abre(e, c)
}

// despedirse avisa de que este equipo salió a los que entonces no contestaban.
func (g *Manager) despedirse() {
	for {
		g.mu.Lock()
		faltan := map[string][]string{}
		for k, d := range g.m.Farewells {
			if g.controles[k] == nil {
				faltan[k] = d
			}
		}
		adios := g.baja(group.Rejection{Reason: group.Output})
		g.mu.Unlock()
		for k, dirs := range faltan {
			e, err := g.id.MarkIt(g.ctx, dirs, k)
			if err != nil {
				continue
			}
			var m Msj
			if e.Send(Header{Kind: tipoControl}) == nil && e.Send(adios) == nil && enterado(e, &m) {
				g.despedido(k)
			}
			e.Close()
		}
		select {
		case <-g.ctx.Done():
			return
		case <-time.After(reintento):
		}
	}
}

func (g *Manager) despedido(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.m.Farewells[key]; ok {
		delete(g.m.Farewells, key)
		if len(g.m.Farewells) == 0 {
			g.m.Last = nil
		}
		g.guardar()
	}
}

// enterado espera la respuesta a una despedida, y pasa por alto lo demás que llegue.
func enterado(e *canal.Conn, m *Msj) bool {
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
