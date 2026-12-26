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
	T        string          `json:"t"`
	Doc      *grupo.Doc      `json:"doc,omitempty"`
	Rechazo  *grupo.Rechazo  `json:"rechazo,omitempty"`
	Ficha    string          `json:"ficha,omitempty"` // para reconocer la conexión que marca el otro
	Version  string          `json:"version,omitempty"`
	Local    *red.Local      `json:"local,omitempty"`
	N        int64           `json:"n,omitempty"`
	Tipo     string          `json:"tipo,omitempty"`
	Cuerpo   json.RawMessage `json:"cuerpo,omitempty"`
	Presente *Presentacion   `json:"presente,omitempty"`
	Nombre   string          `json:"nombre,omitempty"`
	Motivo   string          `json:"motivo,omitempty"`
}

// Cabecera dice para qué se abre una conexión entre equipos del grupo.
type Cabecera struct {
	Tipo   string          `json:"tipo"`
	Ficha  string          `json:"ficha,omitempty"`
	Cuerpo json.RawMessage `json:"cuerpo,omitempty"`
}

const (
	tipoControl = "control"
	tipoInversa = "inversa"
)

// control es la conexión abierta con un equipo del grupo.
type control struct {
	e        *canal.Enlace
	marcoYo  bool
	desde    time.Time
	version  string
	local    red.Local
	latencia time.Duration
	enviado  map[int64]time.Time
	n        int64
	fin      chan struct{} // se cierra al acabar
}

// Situacion es cómo está la conexión con un equipo del grupo.
type Situacion struct {
	Conectado bool          `json:"conectado"`
	Red       string        `json:"red,omitempty"`
	Latencia  time.Duration `json:"latencia,omitempty"`
	Version   string        `json:"version,omitempty"`
	MismaWifi bool          `json:"misma_wifi,omitempty"`
	Directo   bool          `json:"directo,omitempty"`   // Tailscale va directo
	Repetidor string        `json:"repetidor,omitempty"` // o por internet, por este
	Ajeno     bool          `json:"ajeno,omitempty"`     // responde, pero no sabe que este es de su grupo
}

func (g *Gestor) Situacion(clave string) Situacion {
	g.mu.Lock()
	defer g.mu.Unlock()
	c := g.controles[clave]
	if c == nil || c.version == "" { // hasta su primer latido no se sabe nada de él
		return Situacion{Ajeno: g.ajenos[clave]}
	}
	s := Situacion{Conectado: true, Red: c.e.Red, Latencia: c.latencia, Version: c.version, MismaWifi: g.local.MismaRed(c.local)}
	if e := g.m.Doc.Equipos[clave]; e != nil {
		for _, n := range g.cuenta.Equipos {
			if n.ID == e.Ficha.V.Nodo {
				s.Directo, s.Repetidor = n.Directo != "", n.Repetida
			}
		}
	}
	return s
}

// perseguir mantiene la conexión con un equipo mientras esté en el grupo.
func (g *Gestor) perseguir(clave string, ya chan struct{}) {
	defer func() {
		g.mu.Lock()
		delete(g.persigue, clave)
		delete(g.ajenos, clave)
		g.mu.Unlock()
	}()
	espera := time.Second
	var mirado time.Time
	fallos := 0
	for g.ctx.Err() == nil {
		g.mu.Lock()
		e := g.m.Doc.Miembro(g.yo, clave)
		c := g.controles[clave]
		var dirs []string
		if e != nil {
			dirs = slices.Clone(e.Ficha.V.Direcciones)
		}
		g.mu.Unlock()
		if e == nil {
			return
		}
		if c != nil {
			espera, fallos = time.Second, 0
		}
		pausa := espera
		switch {
		case c == nil:
			// Marcar bien no dice que lo acepten: el rechazo llega después.
			espera = min(espera*2, reintento)
			g.conectar(clave, dirs)
			if fallos++; fallos > 1 && time.Since(mirado) > probarWifi {
				mirado = time.Now()
				g.meConoce(clave, dirs)
			}
		case c.e.Red == red.Tailscale && time.Since(c.desde) > time.Second:
			// Yendo por Tailscale se vuelve a probar la wifi (R-21).
			pausa = probarWifi
			dirs = slices.DeleteFunc(dirs, red.DeTailscale)
			if len(dirs) > 0 {
				g.conectar(clave, dirs)
			}
		default:
			pausa = reintento
			if c.e.Red == red.Tailscale {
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
func (g *Gestor) meConoce(clave string, dirs []string) {
	i := slices.IndexFunc(dirs, red.DeTailscale)
	if i < 0 {
		return
	}
	p, k, err := g.mirar(g.ctx, dirs[i])
	ajeno := err == nil && k == clave && p.Doc.Miembro(clave, g.yo) == nil
	g.mu.Lock()
	defer g.mu.Unlock()
	if ajeno && !g.ajenos[clave] {
		g.Log("%s no conoce a este equipo: hay que volver a vincularlo", clave)
	}
	g.ajenos[clave] = ajeno
}

func (g *Gestor) conectar(clave string, dirs []string) {
	e, err := g.id.Marcar(g.ctx, dirs, clave)
	if err != nil {
		return
	}
	if e.Enviar(Cabecera{Tipo: tipoControl}) != nil {
		e.Close()
		return
	}
	go g.hablar(e, true)
}

// llega recibe una conexión ya comprobada.
func (g *Gestor) llega(e *canal.Enlace) {
	if e.Nuevo {
		g.primero(e)
		return
	}
	var c Cabecera
	if e.Recibir(&c, canal.Silencio) != nil {
		e.Close()
		return
	}
	if e.Trato == canal.DeBaja {
		g.mu.Lock()
		r, ok := g.rechazo(e.Clave)
		adios := g.baja(r)
		g.mu.Unlock()
		if ok && e.Enviar(adios) == nil {
			var m Msj
			if e.Recibir(&m, 5*time.Second) == nil && m.T == "enterado" && r.Motivo == grupo.Salida {
				g.despedido(e.Clave)
			}
		}
		e.Close()
		return
	}
	switch c.Tipo {
	case tipoControl:
		g.hablar(e, false)
	case tipoInversa:
		g.mu.Lock()
		ch := g.esperan[c.Ficha]
		delete(g.esperan, c.Ficha)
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
func (g *Gestor) apuntar(e *canal.Enlace) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.m.Doc.Miembro(g.yo, e.Clave) == nil || g.ctx.Err() != nil {
		return false
	}
	g.abiertos[e] = true
	e.AlCerrar = sync.OnceFunc(func() {
		g.mu.Lock()
		delete(g.abiertos, e)
		g.mu.Unlock()
	})
	return true
}

// baja es lo que se le manda a quien ya no está.
func (g *Gestor) baja(r grupo.Rechazo) *Msj {
	m := &Msj{T: "baja", Rechazo: &r}
	if r.Motivo == grupo.Salida {
		m.Doc = g.m.Ultimo
	}
	return m
}

func (g *Gestor) abre(e *canal.Enlace, c Cabecera) {
	if g.Atender == nil || !g.apuntar(e) {
		e.Close()
		return
	}
	g.Atender(e, c)
}

// mejor decide cuál se queda cuando hay dos conexiones con el mismo equipo. Los dos
// lados llegan a lo mismo: la wifi antes que Tailscale; si no, la que marcó el de
// clave menor; y si no, la última.
func (g *Gestor) mejor(nueva, vieja *control) bool {
	if nueva.e.Red != vieja.e.Red {
		return nueva.e.Red == red.Wifi
	}
	marcaMenor := func(c *control) bool { return c.marcoYo == (g.yo < c.e.Clave) }
	if a, b := marcaMenor(nueva), marcaMenor(vieja); a != b {
		return a
	}
	return true
}

// hablar atiende la conexión de control hasta que se corta.
func (g *Gestor) hablar(e *canal.Enlace, marcoYo bool) {
	c := &control{e: e, marcoYo: marcoYo, desde: time.Now(), enviado: map[int64]time.Time{}, fin: make(chan struct{})}
	if marcoYo { // el primer mensaje dice si sigue en el grupo
		if e.Enviar(g.latido(c)) != nil {
			e.Close()
			return
		}
	}
	entro := false
	defer func() {
		close(c.fin)
		e.Close()
		g.mu.Lock()
		mio := g.controles[e.Clave] == c
		if mio {
			delete(g.controles, e.Clave)
			if ch := g.persigue[e.Clave]; ch != nil {
				avisar(ch)
			}
		}
		g.mu.Unlock()
		if mio && entro {
			g.Log("sin conexión con %s", e.Clave)
			if g.AlCaer != nil {
				g.AlCaer(e.Clave)
			}
		}
	}()
	entrar := func() bool {
		g.mu.Lock()
		if g.m.Doc.Miembro(g.yo, e.Clave) == nil {
			g.mu.Unlock()
			return false
		}
		if v := g.controles[e.Clave]; v != nil {
			if !g.mejor(c, v) {
				g.mu.Unlock()
				return false
			}
			defer v.e.Close()
			c.version, c.local = v.version, v.local // es el mismo equipo, por otra red
		}
		g.controles[e.Clave] = c
		delete(g.ajenos, e.Clave)
		doc := g.m.Doc.Clonar()
		g.mu.Unlock()
		entro = true
		g.Log("conectado con %s por %s", e.Clave, e.Red)
		if !marcoYo && e.Enviar(g.latido(c)) != nil {
			return false
		}
		if e.Enviar(Msj{T: "grupo", Doc: doc}) != nil {
			return false
		}
		go func() {
			t := time.NewTicker(canal.Latido)
			defer t.Stop()
			for {
				select {
				case <-c.fin:
					return
				case <-t.C:
					if e.Enviar(g.latido(c)) != nil {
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
		if err := e.Recibir(&m, canal.Silencio); err != nil {
			return
		}
		if m.T == "baja" {
			if m.Rechazo != nil {
				_ = e.Enviar(Msj{T: "enterado"})
				g.rechazado(e.Clave, *m.Rechazo, m.Doc)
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
				g.despedido(e.Clave)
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
			_ = e.Enviar(Msj{T: "eco", N: m.N})
			if g.AlLatido != nil && len(m.Cuerpo) > 0 {
				g.AlLatido(e.Clave, m.Cuerpo)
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
				g.juntar(c, m.Doc.Clonar())
			}
		case "marca":
			go g.marcarDeVuelta(e.Clave, m.Ficha)
		case "mensaje":
			if g.AlMensaje != nil {
				g.AlMensaje(e.Clave, m.Tipo, m.Cuerpo)
			}
		}
	}
}

func (g *Gestor) latido(c *control) Msj {
	var b json.RawMessage
	if g.Estado != nil {
		b, _ = json.Marshal(g.Estado())
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	c.n++
	clear(c.enviado)
	c.enviado[c.n] = time.Now()
	l := g.local
	l.Direcciones = nil
	return Msj{T: "latido", N: c.n, Version: g.Version, Local: &l, Cuerpo: b}
}

// Latir manda ahora el estado a todos, sin esperar al siguiente latido.
func (g *Gestor) Latir() {
	g.mu.Lock()
	cs := make([]*control, 0, len(g.controles))
	for _, c := range g.controles {
		cs = append(cs, c)
	}
	g.mu.Unlock()
	for _, c := range cs {
		go c.e.Enviar(g.latido(c))
	}
}

// Enviar manda un mensaje propio de quien usa el gestor.
func (g *Gestor) Enviar(clave, tipo string, cuerpo any) error {
	b, err := json.Marshal(cuerpo)
	if err != nil {
		return err
	}
	g.mu.Lock()
	c := g.controles[clave]
	g.mu.Unlock()
	if c == nil {
		return ErrSinConexion
	}
	return c.e.Enviar(Msj{T: "mensaje", Tipo: tipo, Cuerpo: b})
}

// ErrSinConexion: el equipo está en el grupo, pero ahora no responde.
var ErrSinConexion = errors.New("no está conectado")

// sigue dice si una conexión es la que vale de un equipo del grupo. Con g.mu tomado.
func (g *Gestor) sigue(c *control) bool {
	return g.controles[c.e.Clave] == c && g.m.Doc.Miembro(g.yo, c.e.Clave) != nil
}

func (g *Gestor) juntar(c *control, suyo *grupo.Doc) {
	if mio := suyo.Equipos[g.yo]; mio != nil && !mio.Esta() {
		g.mu.Lock()
		fuera := mio.Baja >= g.m.Doc.Equipos[g.yo].Alta
		g.mu.Unlock()
		if fuera {
			g.quitado(c.e.Clave, grupo.Rechazo{Baja: mio.Baja, Borrar: mio.Borrar})
			return
		}
	}
	igual := false
	g.mu.Lock()
	igual = g.m.Doc.Igual(suyo)
	g.mu.Unlock()
	if igual {
		return
	}
	sigue := false
	g.cambiar(func(m *memoria) {
		if sigue = g.sigue(c); sigue { // pudo dejar el grupo mientras se leía esto
			g.adoptar(suyo)
			m.Doc.SepararColores(g.yo)
		}
	})
	if d := g.Doc(); sigue && !d.Igual(suyo) {
		_ = c.e.Enviar(Msj{T: "grupo", Doc: d})
	}
}

// rechazado: el otro dice que este equipo ya no está con él (R-27).
func (g *Gestor) rechazado(clave string, r grupo.Rechazo, doc *grupo.Doc) {
	switch r.Motivo {
	case grupo.Salida:
		g.Log("%s ha salido del grupo", clave)
		g.cambiar(func(m *memoria) {
			if m.Doc.Miembro(g.yo, clave) == nil {
				return
			}
			if doc != nil && doc.Clonar().Miembro(g.yo, clave) != nil {
				g.adoptar(doc.Clonar())
			}
			m.Doc.Quitar(clave, grupo.Salida, false)
		})
	case grupo.Deshecha:
		g.cambiar(func(m *memoria) {
			if m.Doc.Miembro(g.yo, clave) == nil {
				return
			}
			for _, u := range r.Uniones {
				m.Doc.Deshacer(u)
			}
			g.ajenos[clave] = m.Doc.Miembro(g.yo, clave) != nil
		})
	default:
		g.quitado(clave, r)
	}
}

// Abrir abre una conexión nueva con un equipo del grupo, por la mejor red. Si este no
// puede marcar, pide al otro que marque él (R-22).
func (g *Gestor) Abrir(ctx context.Context, clave string, c Cabecera) (*canal.Enlace, error) {
	g.mu.Lock()
	m := g.m.Doc.Miembro(g.yo, clave)
	ctl := g.controles[clave]
	g.mu.Unlock()
	if m == nil {
		return nil, errors.New("no está vinculado")
	}
	e, err := g.id.Marcar(ctx, m.Ficha.V.Direcciones, clave)
	if ctl != nil && (err != nil || e.Red == red.Tailscale && ctl.e.Red == red.Wifi) {
		if o := g.pedirMarca(ctx, ctl); o != nil && (err != nil || o.Red == red.Wifi) {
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
	if err := e.Enviar(c); err != nil {
		e.Close()
		return nil, err
	}
	return e, nil
}

// Medir dice cuánto tarda en abrirse una conexión con un equipo por cada red. La que no
// contesta no está (0004, R-13).
func (g *Gestor) Medir(ctx context.Context, clave string) map[string]time.Duration {
	g.mu.Lock()
	m := g.m.Doc.Miembro(g.yo, clave)
	g.mu.Unlock()
	if m == nil {
		return nil
	}
	ctx, fin := context.WithTimeout(ctx, 2*time.Second)
	defer fin()
	type medida struct {
		red string
		t   time.Duration
	}
	ch := make(chan medida, len(m.Ficha.V.Direcciones))
	for _, d := range m.Ficha.V.Direcciones {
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
					x = medida{red.Nombre(d), t}
				}
			}
			ch <- x
		}()
	}
	r := map[string]time.Duration{}
	for range m.Ficha.V.Direcciones {
		if x := <-ch; x.red != "" && (r[x.red] == 0 || x.t < r[x.red]) {
			r[x.red] = x.t
		}
	}
	return r
}

func (g *Gestor) pedirMarca(ctx context.Context, c *control) *canal.Enlace {
	f, ch := azar(16), make(chan *canal.Enlace, 1)
	g.mu.Lock()
	g.esperan[f] = ch
	g.mu.Unlock()
	olvidar := func() *canal.Enlace {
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
	if c.e.Enviar(Msj{T: "marca", Ficha: f}) != nil {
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

func (g *Gestor) marcarDeVuelta(clave, ficha string) {
	g.mu.Lock()
	m := g.m.Doc.Miembro(g.yo, clave)
	g.mu.Unlock()
	if m == nil {
		return
	}
	e, err := g.id.Marcar(g.ctx, m.Ficha.V.Direcciones, clave)
	if err != nil {
		return
	}
	var c Cabecera
	if e.Enviar(Cabecera{Tipo: tipoInversa, Ficha: ficha}) != nil || e.Recibir(&c, canal.Silencio) != nil {
		e.Close()
		return
	}
	g.abre(e, c)
}

// despedirse avisa de que este equipo salió a los que entonces no contestaban.
func (g *Gestor) despedirse() {
	for {
		g.mu.Lock()
		faltan := map[string][]string{}
		for k, d := range g.m.Despedidas {
			if g.controles[k] == nil {
				faltan[k] = d
			}
		}
		adios := g.baja(grupo.Rechazo{Motivo: grupo.Salida})
		g.mu.Unlock()
		for k, dirs := range faltan {
			e, err := g.id.Marcar(g.ctx, dirs, k)
			if err != nil {
				continue
			}
			var m Msj
			if e.Enviar(Cabecera{Tipo: tipoControl}) == nil && e.Enviar(adios) == nil && enterado(e, &m) {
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

func (g *Gestor) despedido(clave string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.m.Despedidas[clave]; ok {
		delete(g.m.Despedidas, clave)
		if len(g.m.Despedidas) == 0 {
			g.m.Ultimo = nil
		}
		g.guardar()
	}
}

// enterado espera la respuesta a una despedida, y pasa por alto lo demás que llegue.
func enterado(e *canal.Enlace, m *Msj) bool {
	for fin := time.Now().Add(5 * time.Second); time.Now().Before(fin); {
		if e.Recibir(m, 5*time.Second) != nil {
			return false
		}
		if m.T == "enterado" || m.T == "baja" { // «baja»: ya sabía que no estaban juntos
			return true
		}
	}
	return false
}
