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
	"trun/internal/version"
)

// What changes reaches the browser through a single connection (R-17): "state", with the whole
// snapshot, and one event for each thing that has happened, for other programs.

const (
	howOften  = 250 * time.Millisecond // how long it takes to see a change
	heartbeat = 15 * time.Second
	maxChunk  = 2 << 20 // how much of an output is sent in one go: the rest, by downloading it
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
	goOn map[string]context.CancelFunc // live outputs, by the name the page gives them
}

// sendTo does not wait for a browser that does not read: it is cut off, and on coming back it
// gets the whole snapshot.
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

// look brings the next snapshot forward: somebody has just changed something from here.
func (v *liveView) look() { warn(v.touches) }

func (v *liveView) tellOthers(kind string, x any) {
	b, _ := json.Marshal(x)
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, c := range v.cs {
		c.sendTo(event{kind, b})
	}
}

// watch takes snapshots while someone is looking, and tells the differences.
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
	es = append(es, event{"state", b})
	for _, c := range v.cs {
		for _, e := range es {
			c.sendTo(e)
		}
	}
}

// differences between two snapshots, with the names of 7.3.
func differences(a, b *daemon.Snapshot) (r []event) {
	add := func(kind string, x any) {
		d, _ := json.Marshal(x)
		r = append(r, event{kind, d})
	}
	k := func(l daemon.Launched) string { return fmt.Sprintf("%s/%d", l.From, l.ID) }
	before, now := map[string]daemon.Launched{}, map[string]bool{}
	for _, l := range a.Jobs {
		before[k(l)] = l
	}
	for _, l := range b.Jobs {
		now[k(l)] = true
		x, had := before[k(l)]
		switch {
		case !had && l.State == "queued", had && x.State != "queued" && l.State == "queued":
			add("job.queued", l)
		case !had || x.State == "queued" && l.State != "queued":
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
		if !now[k(l)] && state[l.From] != daemon.Down { // nothing is known about one that left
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
		add("queue.paused", object{"paused": b.Paused})
	}
	x, _ := json.Marshal(a.Settings)
	if y, _ := json.Marshal(b.Settings); !bytes.Equal(x, y) || a.Config != b.Config {
		add("config.changed", object{"settings": b.Settings, "error": b.Config})
	}
	return r
}

// events is the open connection of a browser.
func (p *panel) events(w http.ResponseWriter, r *http.Request) {
	ctx, cuts := context.WithCancel(r.Context())
	defer cuts()
	if token := sessionOf(r); token != "" && p.l.from(r) == person {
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
	hello, _ := json.Marshal(object{"connection": id})
	c.ch <- event{"hello", hello}
	if r.Header.Get(oldSession) != "" { // that page reloads itself on seeing another version
		again, _ := json.Marshal(object{"version": version.Full()})
		c.ch <- event{"estado", again}
	}
	v, _ := json.Marshal(p.v.snapshot())
	c.ch <- event{"link.update", v}
	p.inV.mu.Lock()
	if p.inV.datum != nil {
		c.ch <- event{"state", p.inV.datum}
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
			if !write(": still here\n\n") {
				return
			}
		}
	}
}

// chunk is what is new in a live output.
type chunk struct {
	N        string `json:"n"`               // the name the page gave it
	TextLine string `json:"text,omitempty"`  // whole lines
	Rest     string `json:"rest"`            // the last one, unfinished: it replaces the previous one
	Lines    int    `json:"lines,omitempty"` // how many there are in Text
	Skips    int    `json:"skips,omitempty"` // lines that are not sent: they go too fast
	Ends     bool   `json:"ends,omitempty"`  // there is no more
	Fails    bool   `json:"fails,omitempty"` // it was cut off: it has to be asked for again
}

func (p *panel) connection(w http.ResponseWriter, r *http.Request) *connection {
	p.inV.mu.Lock()
	c := p.inV.cs[r.PathValue("connection")]
	p.inV.mu.Unlock()
	if c == nil {
		failWith(w, http.StatusNotFound, daemon.NotThere, "that connection is no longer open")
	}
	return c
}

// follow sends over a connection whatever a job writes.
func (p *panel) follow(w http.ResponseWriter, r *http.Request) {
	var q struct {
		N     string
		Peer  string `json:"peer"`
		ID    int
		Since int64 `json:"since"`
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
	_, f, err := p.d.QueryPeer(ctx, k, daemon.Query{What: "follow", ID: q.ID, Since: q.Since})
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

// tail gathers what arrives every tenth of a second and sends it as it would look on a terminal.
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
		for n := 0; n < utf8.UTFMax-1 && len(queue) > 0 && !end; n++ { // a letter cut in half waits for the next time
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
			if len(together) > maxChunk { // nobody reads that fast: the end is kept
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
