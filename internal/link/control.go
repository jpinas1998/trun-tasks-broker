package link

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"sync"
	"time"

	"trun/internal/channel"
	"trun/internal/group"
	"trun/internal/network"
)

// Message is a message of the control connection or of the first contact.
type Message struct {
	T         string           `json:"t"`
	Doc       *group.Doc       `json:"doc,omitempty"`
	Rejection *group.Rejection `json:"rejection,omitempty"`
	Card      string           `json:"card,omitempty"` // to recognise the connection the other one dials
	Version   string           `json:"version,omitempty"`
	Local     *network.Local   `json:"local,omitempty"`
	N         int64            `json:"n,omitempty"`
	Kind      string           `json:"kind,omitempty"`
	Body      json.RawMessage  `json:"body,omitempty"`
	Present   *Introduction    `json:"introduction,omitempty"`
	Name      string           `json:"name,omitempty"`
	Reason    string           `json:"reason,omitempty"`
}

// Header says what a connection between machines of the group is opened for.
type Header struct {
	Kind string          `json:"kind"`
	Card string          `json:"card,omitempty"`
	Body json.RawMessage `json:"body,omitempty"`
}

const (
	controlKind = "control"
	inverseKind = "inverse"
)

// control is the open connection with a machine of the group.
type control struct {
	e        *channel.Conn
	dialedMe bool
	since    time.Time
	version  string
	local    network.Local
	latency  time.Duration
	sent     map[int64]time.Time
	n        int64
	end      chan struct{} // it is closed at the end
}

// Situation is how the connection with a machine of the group is.
type Situation struct {
	Connected bool          `json:"connected"`
	Network   string        `json:"network,omitempty"`
	Latency   time.Duration `json:"latency,omitempty"`
	Version   string        `json:"version,omitempty"`
	SameWifi  bool          `json:"same_wifi,omitempty"`
	Direct    bool          `json:"direct,omitempty"` // Tailscale goes direct
	Repeater  string        `json:"relay,omitempty"`  // or over the internet, through this one
	Guest     bool          `json:"guest,omitempty"`  // it answers, but does not know that this one belongs to its group
}

func (g *Manager) Situation(key string) Situation {
	g.mu.Lock()
	defer g.mu.Unlock()
	c := g.controls[key]
	if c == nil || c.version == "" { // until its first heartbeat nothing is known about it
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

// chase keeps the connection with a machine as long as it is in the group.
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
		e := g.m.Doc.Member(g.self, key)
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
			// Dialling fine does not mean it is accepted: the refusal comes later.
			waits = min(waits*2, retryAt)
			g.connect(key, dirs)
			if failures++; failures > 1 && time.Since(looked) > tryWifi {
				looked = time.Now()
				g.knowsMe(key, dirs)
			}
		case c.e.Network == network.Tailscale && time.Since(c.since) > time.Second:
			// When going over Tailscale the Wi-Fi is tried again (R-21).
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

// knowsMe tells a machine that is off from one that answers but does not know this one: it
// happens if whoever introduced them left the group before they met.
func (g *Manager) knowsMe(key string, dirs []string) {
	i := slices.IndexFunc(dirs, network.OfTailscale)
	if i < 0 {
		return
	}
	p, k, err := g.look(g.ctx, dirs[i])
	guest := err == nil && k == key && p.Doc.Member(key, g.self) == nil
	g.mu.Lock()
	defer g.mu.Unlock()
	if guest && !g.guests[key] {
		g.Log("%s does not know this machine: it has to be linked again", key)
	}
	g.guests[key] = guest
}

func (g *Manager) connect(key string, dirs []string) {
	e, err := g.id.Dial(g.ctx, dirs, key)
	if err != nil {
		return
	}
	if e.Send(Header{Kind: controlKind}) != nil {
		e.Close()
		return
	}
	go g.speak(e, true)
}

// arrives receives a connection that is already checked.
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
			var m Message
			if e.Receive(&m, 5*time.Second) == nil && m.T == "understood" && r.Reason == group.Left {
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

// note keeps count of what is opened for a job or a copy, to cut it off if the other one is
// unlinked. False if it is no longer in the group.
func (g *Manager) note(e *channel.Conn) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.m.Doc.Member(g.self, e.Key) == nil || g.ctx.Err() != nil {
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

// removal is what is sent to one that no longer belongs.
func (g *Manager) removal(r group.Rejection) *Message {
	m := &Message{T: "removal", Rejection: &r}
	if r.Reason == group.Left {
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

// better decides which one stays when there are two connections with the same machine. Both
// sides reach the same answer: the Wi-Fi before Tailscale; if not, the one dialled by the lower
// key; and if not, the last one.
func (g *Manager) better(newer, oldOne *control) bool {
	if newer.e.Network != oldOne.e.Network {
		return newer.e.Network == network.Wifi
	}
	lesserMark := func(c *control) bool { return c.dialedMe == (g.self < c.e.Key) }
	if a, b := lesserMark(newer), lesserMark(oldOne); a != b {
		return a
	}
	return true
}

// speak serves the control connection until it is cut off.
func (g *Manager) speak(e *channel.Conn, dialedMe bool) {
	c := &control{e: e, dialedMe: dialedMe, since: time.Now(), sent: map[int64]time.Time{}, end: make(chan struct{})}
	if dialedMe { // the first message says whether it is still in the group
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
			g.Log("no connection with %s", e.Key)
			if g.OnDrop != nil {
				g.OnDrop(e.Key)
			}
		}
	}()
	enter := func() bool {
		g.mu.Lock()
		if g.m.Doc.Member(g.self, e.Key) == nil || g.ctx.Err() != nil { // when stopping, nobody would close it any more
			g.mu.Unlock()
			return false
		}
		if v := g.controls[e.Key]; v != nil {
			if !g.better(c, v) {
				g.mu.Unlock()
				return false
			}
			defer v.e.Close()
			c.version, c.local = v.version, v.local // it is the same machine, over another network
		}
		g.controls[e.Key] = c
		delete(g.guests, e.Key)
		doc := g.m.Doc.Clone()
		g.mu.Unlock()
		entered = true
		g.Log("connected with %s over %s", e.Key, e.Network)
		if !dialedMe && e.Send(g.heartbeat(c)) != nil {
			return false
		}
		if e.Send(Message{T: "group", Doc: doc}) != nil {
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
		var m Message
		if err := e.Receive(&m, channel.Silence); err != nil {
			return
		}
		if m.T == "removal" {
			if m.Rejection != nil {
				_ = e.Send(Message{T: "understood"})
				g.rejected(e.Key, *m.Rejection, m.Doc)
			}
			return
		}
		if !entered {
			if !enter() {
				return
			}
		}
		// One that has left the group no longer tells anything: only that it has found out.
		g.mu.Lock()
		goOn := g.goOn(c)
		g.mu.Unlock()
		if !goOn {
			if m.T == "understood" {
				g.dismissedPeer(e.Key)
				return
			}
			continue
		}
		switch m.T {
		case "heartbeat":
			g.mu.Lock()
			c.version = m.Version
			if m.Local != nil {
				c.local = *m.Local
			}
			g.mu.Unlock()
			_ = e.Send(Message{T: "echo", N: m.N})
			if g.OnHeartbeat != nil && len(m.Body) > 0 {
				g.OnHeartbeat(e.Key, m.Body)
			}
		case "echo":
			g.mu.Lock()
			if t, ok := c.sent[m.N]; ok {
				c.latency = time.Since(t)
				delete(c.sent, m.N)
			}
			g.mu.Unlock()
		case "group":
			if m.Doc != nil {
				g.merge(c, m.Doc.Clone())
			}
		case "dial":
			go g.dialBack(e.Key, m.Card)
		case "message":
			if g.OnMessage != nil {
				g.OnMessage(e.Key, m.Kind, m.Body)
			}
		}
	}
}

func (g *Manager) heartbeat(c *control) Message {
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
	return Message{T: "heartbeat", N: c.n, Version: g.Version, Local: &l, Body: b}
}

// Beat sends the state to everyone now, without waiting for the next heartbeat.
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

// Send sends a message belonging to whoever uses the manager.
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
	return c.e.Send(Message{T: "message", Kind: kind, Body: b})
}

// ErrOffline: the machine is in the group, but does not answer now.
var ErrOffline = errors.New("it is not connected")

// goOn says whether a connection is the valid one of a machine of the group. With g.mu held.
func (g *Manager) goOn(c *control) bool {
	return g.controls[c.e.Key] == c && g.m.Doc.Member(g.self, c.e.Key) != nil
}

func (g *Manager) merge(c *control, own *group.Doc) {
	if myOne := own.Peers[g.self]; myOne != nil && !myOne.Is() {
		g.mu.Lock()
		away := myOne.Removal >= g.m.Doc.Peers[g.self].Joined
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
		if goOn = g.goOn(c); goOn { // it may have left the group while this was being read
			g.adopt(own)
			m.Doc.SplitColours(g.self)
		}
	})
	if d := g.Doc(); goOn && !d.Same(own) {
		_ = c.e.Send(Message{T: "group", Doc: d})
	}
}

// rejected: the other one says that this machine is no longer with it (R-27).
func (g *Manager) rejected(key string, r group.Rejection, doc *group.Doc) {
	switch r.Reason {
	case group.Left:
		g.Log("%s has left the group", key)
		g.replace(func(m *memory) {
			if m.Doc.Member(g.self, key) == nil {
				return
			}
			if doc != nil && doc.Clone().Member(g.self, key) != nil {
				g.adopt(doc.Clone())
			}
			m.Doc.Remove(key, group.Left, false)
		})
	case group.Undone:
		g.replace(func(m *memory) {
			if m.Doc.Member(g.self, key) == nil {
				return
			}
			for _, u := range r.Unions {
				m.Doc.Undo(u)
			}
			g.guests[key] = m.Doc.Member(g.self, key) != nil
		})
	default:
		g.removed(key, r)
	}
}

// Open opens a new connection with a machine of the group, over the best network. If this one
// cannot dial, it asks the other one to do so (R-22).
func (g *Manager) Open(ctx context.Context, key string, c Header) (*channel.Conn, error) {
	g.mu.Lock()
	m := g.m.Doc.Member(g.self, key)
	ctl := g.controls[key]
	g.mu.Unlock()
	if m == nil {
		return nil, errors.New("it is not linked")
	}
	e, err := g.id.Dial(ctx, m.Card.V.Addresses, key)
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
		return nil, errors.New("it is no longer linked")
	}
	if err := e.Send(c); err != nil {
		e.Close()
		return nil, err
	}
	return e, nil
}

// Measure says how long it takes to open a connection with a machine over each network. The one
// that does not answer is not there (0004, R-13).
func (g *Manager) Measure(ctx context.Context, key string) map[string]time.Duration {
	g.mu.Lock()
	m := g.m.Doc.Member(g.self, key)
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
			for range 3 { // the best of three: the first one may catch a laptop's Wi-Fi asleep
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
	if c.e.Send(Message{T: "dial", Card: f}) != nil {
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
	m := g.m.Doc.Member(g.self, key)
	g.mu.Unlock()
	if m == nil {
		return
	}
	e, err := g.id.Dial(g.ctx, m.Card.V.Addresses, key)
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

// sayGoodbye tells the ones that did not answer at the time that this machine left.
func (g *Manager) sayGoodbye() {
	for {
		g.mu.Lock()
		stillMissing := map[string][]string{}
		for k, d := range g.m.Farewells {
			if g.controls[k] == nil {
				stillMissing[k] = d
			}
		}
		bye := g.removal(group.Rejection{Reason: group.Left})
		g.mu.Unlock()
		for k, dirs := range stillMissing {
			e, err := g.id.Dial(g.ctx, dirs, k)
			if err != nil {
				continue
			}
			var m Message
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

// told waits for the answer to a goodbye, and ignores whatever else arrives.
func told(e *channel.Conn, m *Message) bool {
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); {
		if e.Receive(m, 5*time.Second) != nil {
			return false
		}
		if m.T == "understood" || m.T == "removal" { // "removal": it already knew they were not together
			return true
		}
	}
	return false
}
