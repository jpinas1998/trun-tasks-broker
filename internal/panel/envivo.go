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
	howOften  = 250 * time.Millisecond // lo que se tarda en ver un cambio
	heartbeat = 15 * time.Second
	maxChunk  = 2 << 20 // lo que se manda de golpe de una salida: el resto, al descargarla
)

type event struct {
	kind  string
	datum []byte
}

type connection struct {
	ch   chan event
	cuts context.CancelFunc
	ctx  context.Context
	mu   sync.Mutex
	goOn map[string]context.CancelFunc // salidas en directo, por el nombre que les da la página
}

// mandar no espera a un navegador que no lee: se corta, y al volver recibe la foto entera.
func (c *connection) sendTo(e event) {
	select {
	case c.ch <- e:
	default:
		c.cuts()
	}
}

type liveView struct {
	d        *daemon.Daemon
	mu       sync.Mutex
	cs       map[string]*connection
	snapshot *daemon.Snapshot
	datum    []byte
	touches  chan struct{}
	enters   chan struct{}
}

func newLiveView(ctx context.Context, d *daemon.Daemon) *liveView {
	v := &liveView{d: d, cs: map[string]*connection{}, touches: make(chan struct{}, 1), enters: make(chan struct{}, 1)}
	go v.watch(ctx)
	return v
}

func warn(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// mirar adelanta la siguiente foto: alguien acaba de cambiar algo desde aquí.
func (v *liveView) look() { warn(v.touches) }

func (v *liveView) tellOthers(kind string, x any) {
	b, _ := json.Marshal(x)
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, c := range v.cs {
		c.sendTo(event{kind, b})
	}
}

// vigilar saca fotos mientras haya alguien mirando, y cuenta las diferencias.
func (v *liveView) watch(ctx context.Context) {
	for {
		v.mu.Lock()
		n := len(v.cs)
		if n == 0 {
			v.snapshot, v.datum = nil, nil
		}
		v.mu.Unlock()
		if n == 0 {
			select {
			case <-ctx.Done():
				return
			case <-v.enters:
			}
		}
		v.lookNow()
		select {
		case <-ctx.Done():
			return
		case <-v.touches:
		case <-time.After(howOften):
		}
	}
}

func (v *liveView) lookNow() {
	f := v.d.Snapshot()
	b, _ := json.Marshal(f)
	v.mu.Lock()
	defer v.mu.Unlock()
	if bytes.Equal(b, v.datum) {
		return
	}
	var es []event
	if v.snapshot != nil {
		es = differences(v.snapshot, f)
	}
	v.snapshot, v.datum = f, b
	es = append(es, event{"estado", b})
	for _, c := range v.cs {
		for _, e := range es {
			c.sendTo(e)
		}
	}
}

// diferencias entre dos fotos, con los nombres de 7.3.
func differences(a, b *daemon.Snapshot) (r []event) {
	add := func(kind string, x any) {
		d, _ := json.Marshal(x)
		r = append(r, event{kind, d})
	}
	k := func(l daemon.Launched) string { return fmt.Sprintf("%s/%d", l.De, l.ID) }
	before, now := map[string]daemon.Launched{}, map[string]bool{}
	for _, l := range a.Jobs {
		before[k(l)] = l
	}
	for _, l := range b.Jobs {
		now[k(l)] = true
		x, had := before[k(l)]
		switch {
		case !had && l.State == "en_cola", had && x.State != "en_cola" && l.State == "en_cola":
			add("job.queued", l)
		case !had || x.State == "en_cola" && l.State != "en_cola":
			add("job.admitted", l)
		case x.State != l.State:
			add("job.phase", l)
		}
	}
	state := map[string]string{}
	for _, m := range b.Peers {
		state[m.Key] = m.State
	}
	for _, l := range a.Jobs {
		if !now[k(l)] && state[l.De] != daemon.Down { // de uno que se fue no se sabe
			add("job.finished", l)
		}
	}
	was := map[string]daemon.MachineState{}
	for _, m := range a.Peers {
		was[m.Key] = m
	}
	for _, m := range b.Peers {
		x, had := was[m.Key]
		switch {
		case had && x.State != daemon.Down && m.State == daemon.Down:
			add("machine.down", m)
		case m.State != daemon.Down && (!had || x.State == daemon.Down):
			add("machine.up", m)
		default:
			if p, _ := json.Marshal(x); true {
				if q, _ := json.Marshal(m); !bytes.Equal(p, q) {
					add("machine.update", m)
				}
			}
		}
	}
	if a.Paused != b.Paused {
		add("queue.paused", object{"pausada": b.Paused})
	}
	x, _ := json.Marshal(a.Settings)
	if y, _ := json.Marshal(b.Settings); !bytes.Equal(x, y) || a.Config != b.Config {
		add("config.changed", object{"ajustes": b.Settings, "error": b.Config})
	}
	return r
}

// eventos es la conexión abierta de un navegador.
func (p *panel) events(w http.ResponseWriter, r *http.Request) {
	ctx, cuts := context.WithCancel(r.Context())
	defer cuts()
	if token := r.Header.Get(HeaderSession); token != "" && p.l.de(r) == person {
		c, forget := p.l.onLeave(token)
		defer forget()
		go func() {
			select {
			case <-c:
				cuts()
			case <-ctx.Done():
			}
		}()
	}
	c := &connection{ch: make(chan event, 256), cuts: cuts, ctx: ctx, goOn: map[string]context.CancelFunc{}}
	id := rand.Text()
	hello, _ := json.Marshal(object{"conexion": id})
	c.ch <- event{"hola", hello}
	v, _ := json.Marshal(p.v.snapshot())
	c.ch <- event{"link.update", v}
	p.inV.mu.Lock()
	if p.inV.datum != nil {
		c.ch <- event{"estado", p.inV.datum}
	}
	p.inV.cs[id] = c
	p.inV.mu.Unlock()
	warn(p.inV.enters)
	defer func() {
		p.inV.mu.Lock()
		delete(p.inV.cs, id)
		p.inV.mu.Unlock()
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	x := http.NewResponseController(w)
	write := func(s string) bool {
		_ = x.SetWriteDeadline(time.Now().Add(10 * time.Second))
		_, err := io.WriteString(w, s)
		return err == nil && x.Flush() == nil
	}
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-c.ch:
			if !write("event: " + e.kind + "\ndata: " + string(e.datum) + "\n\n") {
				return
			}
		case <-time.After(heartbeat):
			if !write(": sigo\n\n") {
				return
			}
		}
	}
}

// trozo es lo nuevo de una salida en directo.
type chunk struct {
	N        string `json:"n"`                 // el nombre que le puso la página
	TextLine string `json:"texto,omitempty"`   // líneas enteras
	Rest     string `json:"resto"`             // la última, a medias: sustituye a la anterior
	Lines    int    `json:"lineas,omitempty"`  // cuántas van en Texto
	Skips    int    `json:"salta,omitempty"`   // líneas que no se mandan: van demasiado deprisa
	Ends     bool   `json:"termina,omitempty"` // no hay más
	Fails    bool   `json:"falla,omitempty"`   // se ha cortado: hay que volver a pedirla
}

func (p *panel) connection(w http.ResponseWriter, r *http.Request) *connection {
	p.inV.mu.Lock()
	c := p.inV.cs[r.PathValue("conexion")]
	p.inV.mu.Unlock()
	if c == nil {
		failWith(w, http.StatusNotFound, daemon.NotThere, "esa conexión ya no está abierta")
	}
	return c
}

// seguir manda por una conexión lo que va escribiendo un trabajo.
func (p *panel) follow(w http.ResponseWriter, r *http.Request) {
	var q struct {
		N     string
		Peer  string `json:"equipo"`
		ID    int
		Since int64 `json:"desde"`
	}
	c := p.connection(w, r)
	if c == nil || !read(w, r, &q) {
		return
	}
	k, err := p.d.Peer(q.Peer)
	if err != nil {
		fails(w, err)
		return
	}
	ctx, cuts := context.WithCancel(c.ctx)
	_, f, err := p.d.QueryPeer(ctx, k, daemon.Query{What: "seguir", ID: q.ID, Since: q.Since})
	if err != nil {
		cuts()
		fails(w, err)
		return
	}
	c.mu.Lock()
	if x := c.goOn[q.N]; x != nil {
		x()
	}
	c.goOn[q.N] = cuts
	c.mu.Unlock()
	go func() {
		defer cuts()
		defer f.Close()
		tail(ctx, f, func(t chunk) {
			t.N = q.N
			b, _ := json.Marshal(t)
			c.sendTo(event{"job.output", b})
		})
	}()
	reply(w, nil)
}

func (p *panel) giveUp(w http.ResponseWriter, r *http.Request) {
	var q struct{ N string }
	c := p.connection(w, r)
	if c == nil || !read(w, r, &q) {
		return
	}
	c.mu.Lock()
	if x := c.goOn[q.N]; x != nil {
		x()
		delete(c.goOn, q.N)
	}
	c.mu.Unlock()
	reply(w, nil)
}

// enDirecto junta lo que llega cada décima y lo manda como se vería en un terminal.
func tail(ctx context.Context, f io.Reader, leads func(chunk)) {
	arrives := make(chan []byte)
	var cutting error
	go func() {
		defer close(arrives)
		b := make([]byte, 64<<10)
		for {
			n, err := f.Read(b)
			if n > 0 {
				select {
				case arrives <- bytes.Clone(b[:n]):
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				if err != io.EOF {
					cutting = err
				}
				return
			}
		}
	}()
	var together []byte
	skips, rest := 0, ""
	release := func(end bool) {
		i := bytes.LastIndexByte(together, '\n') + 1
		t := chunk{Skips: skips, Ends: end, Lines: bytes.Count(together[:i], []byte{'\n'})}
		if i > 0 {
			t.TextLine = daemon.Clean(strings.ToValidUTF8(string(together[:i-1]), "�"))
		}
		queue := together[i:]
		for n := 0; n < utf8.UTFMax-1 && len(queue) > 0 && !end; n++ { // una letra a medias espera a la siguiente vez
			if r, _ := utf8.DecodeLastRune(queue); r != utf8.RuneError {
				break
			}
			queue = queue[:len(queue)-1]
		}
		t.Rest = daemon.Clean(strings.ToValidUTF8(string(queue[max(0, len(queue)-4000):]), "�"))
		if t.Lines == 0 && t.Rest == rest && !end && skips == 0 {
			return
		}
		together, rest, skips = bytes.Clone(together[i:]), t.Rest, 0
		leads(t)
	}
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	newOne := false
	for {
		select {
		case <-ctx.Done():
			return
		case b, ok := <-arrives:
			if !ok && cutting != nil {
				leads(chunk{Fails: true})
				return
			}
			if !ok {
				release(true)
				return
			}
			together, newOne = append(together, b...), true
			if len(together) > maxChunk { // nadie lee tan deprisa: queda el final
				i := bytes.IndexByte(together[len(together)-maxChunk/2:], '\n') + 1 + len(together) - maxChunk/2
				skips += bytes.Count(together[:i], []byte{'\n'})
				together = bytes.Clone(together[i:])
			}
		case <-t.C:
			if newOne {
				release(false)
				newOne = false
			}
		}
	}
}
