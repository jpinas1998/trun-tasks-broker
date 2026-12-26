package panel

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"trun/internal/daemon"
)

// Lo que cambia llega al navegador por una sola conexión (R-17): «estado», con la foto
// entera, y un evento por cada cosa que ha pasado, para otros programas.

const (
	cadaCuanto = 250 * time.Millisecond // lo que se tarda en ver un cambio
	latido     = 15 * time.Second
	maxTrozo   = 2 << 20 // lo que se manda de golpe de una salida: el resto, al descargarla
)

type evento struct {
	tipo string
	dato []byte
}

type conexion struct {
	ch    chan evento
	corta context.CancelFunc
	ctx   context.Context
	mu    sync.Mutex
	sigue map[string]context.CancelFunc // salidas en directo, por el nombre que les da la página
}

// mandar no espera a un navegador que no lee: se corta, y al volver recibe la foto entera.
func (c *conexion) mandar(e evento) {
	select {
	case c.ch <- e:
	default:
		c.corta()
	}
}

type enVivo struct {
	d     *daemon.Daemon
	mu    sync.Mutex
	cs    map[string]*conexion
	foto  *daemon.Foto
	dato  []byte
	toca  chan struct{}
	entra chan struct{}
}

func nuevoEnVivo(ctx context.Context, d *daemon.Daemon) *enVivo {
	v := &enVivo{d: d, cs: map[string]*conexion{}, toca: make(chan struct{}, 1), entra: make(chan struct{}, 1)}
	go v.vigilar(ctx)
	return v
}

func avisar(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// mirar adelanta la siguiente foto: alguien acaba de cambiar algo desde aquí.
func (v *enVivo) mirar() { avisar(v.toca) }

func (v *enVivo) contar(tipo string, x any) {
	b, _ := json.Marshal(x)
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, c := range v.cs {
		c.mandar(evento{tipo, b})
	}
}

// vigilar saca fotos mientras haya alguien mirando, y cuenta las diferencias.
func (v *enVivo) vigilar(ctx context.Context) {
	for {
		v.mu.Lock()
		n := len(v.cs)
		if n == 0 {
			v.foto, v.dato = nil, nil
		}
		v.mu.Unlock()
		if n == 0 {
			select {
			case <-ctx.Done():
				return
			case <-v.entra:
			}
		}
		v.mirarAhora()
		select {
		case <-ctx.Done():
			return
		case <-v.toca:
		case <-time.After(cadaCuanto):
		}
	}
}

func (v *enVivo) mirarAhora() {
	f := v.d.Foto()
	b, _ := json.Marshal(f)
	v.mu.Lock()
	defer v.mu.Unlock()
	if bytes.Equal(b, v.dato) {
		return
	}
	var es []evento
	if v.foto != nil {
		es = diferencias(v.foto, f)
	}
	v.foto, v.dato = f, b
	es = append(es, evento{"estado", b})
	for _, c := range v.cs {
		for _, e := range es {
			c.mandar(e)
		}
	}
}

// diferencias entre dos fotos, con los nombres de 7.3.
func diferencias(a, b *daemon.Foto) (r []evento) {
	pon := func(tipo string, x any) {
		d, _ := json.Marshal(x)
		r = append(r, evento{tipo, d})
	}
	k := func(l daemon.Lanzado) string { return fmt.Sprintf("%s/%d", l.De, l.ID) }
	antes, ahora := map[string]daemon.Lanzado{}, map[string]bool{}
	for _, l := range a.Trabajos {
		antes[k(l)] = l
	}
	for _, l := range b.Trabajos {
		ahora[k(l)] = true
		x, habia := antes[k(l)]
		switch {
		case !habia && l.Estado == "en_cola", habia && x.Estado != "en_cola" && l.Estado == "en_cola":
			pon("job.queued", l)
		case !habia || x.Estado == "en_cola" && l.Estado != "en_cola":
			pon("job.admitted", l)
		case x.Estado != l.Estado:
			pon("job.phase", l)
		}
	}
	estado := map[string]string{}
	for _, m := range b.Equipos {
		estado[m.Clave] = m.Estado
	}
	for _, l := range a.Trabajos {
		if !ahora[k(l)] && estado[l.De] != daemon.Caida { // de uno que se fue no se sabe
			pon("job.finished", l)
		}
	}
	era := map[string]daemon.EstadoMaquina{}
	for _, m := range a.Equipos {
		era[m.Clave] = m
	}
	for _, m := range b.Equipos {
		x, habia := era[m.Clave]
		switch {
		case habia && x.Estado != daemon.Caida && m.Estado == daemon.Caida:
			pon("machine.down", m)
		case m.Estado != daemon.Caida && (!habia || x.Estado == daemon.Caida):
			pon("machine.up", m)
		default:
			if p, _ := json.Marshal(x); true {
				if q, _ := json.Marshal(m); !bytes.Equal(p, q) {
					pon("machine.update", m)
				}
			}
		}
	}
	if a.Pausada != b.Pausada {
		pon("queue.paused", mapa{"pausada": b.Pausada})
	}
	x, _ := json.Marshal(a.Ajustes)
	if y, _ := json.Marshal(b.Ajustes); !bytes.Equal(x, y) || a.Config != b.Config {
		pon("config.changed", mapa{"ajustes": b.Ajustes, "error": b.Config})
	}
	return r
}

// eventos es la conexión abierta de un navegador.
func (p *panel) eventos(w http.ResponseWriter, r *http.Request) {
	ctx, corta := context.WithCancel(r.Context())
	defer corta()
	if llave := r.Header.Get(CabeceraSesion); llave != "" && p.l.de(r) == persona {
		c, olvidar := p.l.alSalir(llave)
		defer olvidar()
		go func() {
			select {
			case <-c:
				corta()
			case <-ctx.Done():
			}
		}()
	}
	c := &conexion{ch: make(chan evento, 256), corta: corta, ctx: ctx, sigue: map[string]context.CancelFunc{}}
	id := rand.Text()
	hola, _ := json.Marshal(mapa{"conexion": id})
	c.ch <- evento{"hola", hola}
	v, _ := json.Marshal(p.v.foto())
	c.ch <- evento{"link.update", v}
	p.enV.mu.Lock()
	if p.enV.dato != nil {
		c.ch <- evento{"estado", p.enV.dato}
	}
	p.enV.cs[id] = c
	p.enV.mu.Unlock()
	avisar(p.enV.entra)
	defer func() {
		p.enV.mu.Lock()
		delete(p.enV.cs, id)
		p.enV.mu.Unlock()
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	x := http.NewResponseController(w)
	escribir := func(s string) bool {
		_ = x.SetWriteDeadline(time.Now().Add(10 * time.Second))
		_, err := io.WriteString(w, s)
		return err == nil && x.Flush() == nil
	}
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-c.ch:
			if !escribir("event: " + e.tipo + "\ndata: " + string(e.dato) + "\n\n") {
				return
			}
		case <-time.After(latido):
			if !escribir(": sigo\n\n") {
				return
			}
		}
	}
}

// trozo es lo nuevo de una salida en directo.
type trozo struct {
	N       string `json:"n"`                 // el nombre que le puso la página
	Texto   string `json:"texto,omitempty"`   // líneas enteras
	Resto   string `json:"resto"`             // la última, a medias: sustituye a la anterior
	Lineas  int    `json:"lineas,omitempty"`  // cuántas van en Texto
	Salta   int    `json:"salta,omitempty"`   // líneas que no se mandan: van demasiado deprisa
	Termina bool   `json:"termina,omitempty"` // no hay más
	Falla   bool   `json:"falla,omitempty"`   // se ha cortado: hay que volver a pedirla
}

func (p *panel) conexion(w http.ResponseWriter, r *http.Request) *conexion {
	p.enV.mu.Lock()
	c := p.enV.cs[r.PathValue("conexion")]
	p.enV.mu.Unlock()
	if c == nil {
		fallar(w, http.StatusNotFound, daemon.NoEsta, "esa conexión ya no está abierta")
	}
	return c
}

// seguir manda por una conexión lo que va escribiendo un trabajo.
func (p *panel) seguir(w http.ResponseWriter, r *http.Request) {
	var q struct {
		N      string
		Equipo string
		ID     int
		Desde  int64
	}
	c := p.conexion(w, r)
	if c == nil || !leer(w, r, &q) {
		return
	}
	k, err := p.d.Equipo(q.Equipo)
	if err != nil {
		falla(w, err)
		return
	}
	ctx, corta := context.WithCancel(c.ctx)
	_, f, err := p.d.Preguntar(ctx, k, daemon.Consulta{Que: "seguir", ID: q.ID, Desde: q.Desde})
	if err != nil {
		corta()
		falla(w, err)
		return
	}
	c.mu.Lock()
	if x := c.sigue[q.N]; x != nil {
		x()
	}
	c.sigue[q.N] = corta
	c.mu.Unlock()
	go func() {
		defer corta()
		defer f.Close()
		enDirecto(ctx, f, func(t trozo) {
			t.N = q.N
			b, _ := json.Marshal(t)
			c.mandar(evento{"job.output", b})
		})
	}()
	responder(w, nil)
}

func (p *panel) dejar(w http.ResponseWriter, r *http.Request) {
	var q struct{ N string }
	c := p.conexion(w, r)
	if c == nil || !leer(w, r, &q) {
		return
	}
	c.mu.Lock()
	if x := c.sigue[q.N]; x != nil {
		x()
		delete(c.sigue, q.N)
	}
	c.mu.Unlock()
	responder(w, nil)
}

// enDirecto junta lo que llega cada décima y lo manda como se vería en un terminal.
func enDirecto(ctx context.Context, f io.Reader, manda func(trozo)) {
	llega := make(chan []byte)
	var corte error
	go func() {
		defer close(llega)
		b := make([]byte, 64<<10)
		for {
			n, err := f.Read(b)
			if n > 0 {
				select {
				case llega <- bytes.Clone(b[:n]):
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				if err != io.EOF {
					corte = err
				}
				return
			}
		}
	}()
	var junto []byte
	salta, resto := 0, ""
	soltar := func(fin bool) {
		i := bytes.LastIndexByte(junto, '\n') + 1
		t := trozo{Salta: salta, Termina: fin, Lineas: bytes.Count(junto[:i], []byte{'\n'})}
		if i > 0 {
			t.Texto = daemon.Limpia(strings.ToValidUTF8(string(junto[:i-1]), "�"))
		}
		cola := junto[i:]
		for n := 0; n < utf8.UTFMax-1 && len(cola) > 0 && !fin; n++ { // una letra a medias espera a la siguiente vez
			if r, _ := utf8.DecodeLastRune(cola); r != utf8.RuneError {
				break
			}
			cola = cola[:len(cola)-1]
		}
		t.Resto = daemon.Limpia(strings.ToValidUTF8(string(cola[max(0, len(cola)-4000):]), "�"))
		if t.Lineas == 0 && t.Resto == resto && !fin && salta == 0 {
			return
		}
		junto, resto, salta = bytes.Clone(junto[i:]), t.Resto, 0
		manda(t)
	}
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	nuevo := false
	for {
		select {
		case <-ctx.Done():
			return
		case b, ok := <-llega:
			if !ok && corte != nil {
				manda(trozo{Falla: true})
				return
			}
			if !ok {
				soltar(true)
				return
			}
			junto, nuevo = append(junto, b...), true
			if len(junto) > maxTrozo { // nadie lee tan deprisa: queda el final
				i := bytes.IndexByte(junto[len(junto)-maxTrozo/2:], '\n') + 1 + len(junto) - maxTrozo/2
				salta += bytes.Count(junto[:i], []byte{'\n'})
				junto = bytes.Clone(junto[i:])
			}
		case <-t.C:
			if nuevo {
				soltar(false)
				nuevo = false
			}
		}
	}
}
