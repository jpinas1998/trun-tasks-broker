package link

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

	"trun/internal/channel"
	"trun/internal/group"
	"trun/internal/network"
)

// Introduction is what a machine of your account says of itself on the first contact, before the
// "yes".
type Introduction struct {
	Protocol int           `json:"protocol"`
	Version  string        `json:"version"`
	Name     string        `json:"name"`
	Doc      *group.Doc    `json:"doc"`
	Local    network.Local `json:"local"`
	Closed   bool          `json:"closed,omitempty"`
}

// Situation of a machine of the account (R-4).
const (
	InWifi      = "wifi"
	InTailscale = "tailscale"
	NoTrun      = "no_trun"
	Off         = "off"
	Linked      = "linked"
	NoReply     = "no_answer"
	TooOld      = "version"
	Closed      = "closed"
)

// Neighbour is a machine of your account that can be linked.
type Neighbour struct {
	ID           string   `json:"id"` // in Tailscale
	Name         string   `json:"name"`
	System       string   `json:"system"`
	State        string   `json:"state"`
	Key          string   `json:"key,omitempty"`
	Version      string   `json:"version,omitempty"`
	WithNotice   []string `json:"with,omitempty"` // the ones it already has linked: they would join too
	introduction *Introduction
	peerNode     network.PeerNode
}

func (v Neighbour) Linkable() bool { return v.State == InWifi || v.State == InTailscale }

// Neighbours looks at which machines you have and how each one is. missing says the step to be
// taken first, if there is one (R-5).
func (g *Manager) Neighbours(ctx context.Context) (vs []Neighbour, missing string) {
	c := g.Account(ctx)
	if c.Missing != "" {
		return nil, c.Missing
	}
	g.mu.Lock()
	doc, names, here := g.m.Doc.Clone(), g.m.Doc.Names(g.self), g.local
	g.mu.Unlock()
	vs = make([]Neighbour, len(c.Peers))
	var w sync.WaitGroup
	for i, n := range c.Peers {
		vs[i] = Neighbour{ID: n.ID, Name: n.Name, System: n.System, State: Off, peerNode: n}
		v := &vs[i]
		for _, e := range doc.Members(g.self) {
			// A reinstalled one answers with another key: then it can be linked again.
			if n.ID != "" && e.Card.V.PeerNode == n.ID {
				v.State, v.Key, v.Name = Linked, e.Key, names[e.Key]
			}
		}
		if !n.OnlineState {
			continue
		}
		w.Go(func() {
			p, key, err := g.look(ctx, g.dirOf(n))
			switch {
			case err != nil:
				if v.State != Linked {
					v.State = situation(err)
				}
				return
			case key == v.Key && p.Doc.Member(key, g.self) != nil:
				return
			case key == g.self:
				v.State = Off
				return
			}
			// Or it no longer has it, and this machine had not found out yet: it can be linked
			// again too.
			v.Key, v.Version, v.introduction = key, p.Version, p
			if v.State != Linked {
				v.Name = p.Name
			}
			switch {
			case p.Protocol < Protocol:
				v.State = TooOld
			case p.Closed:
				v.State = Closed
			case here.SameNetwork(p.Local) || n.Direct != "" && (here.Router == "" || p.Local.Router == "") && here.InLocalRange(n.Direct):
				v.State = InWifi
			default:
				v.State = InTailscale
			}
			ns := p.Doc.Names(key)
			for _, e := range p.Doc.Members(key) {
				if e.Key != key && doc.Member(g.self, e.Key) == nil {
					v.WithNotice = append(v.WithNotice, ns[e.Key])
				}
			}
		})
	}
	w.Wait()
	return vs, ""
}

func situation(err error) string {
	if errors.Is(err, channel.ErrRefused) {
		return NoReply
	}
	var deadline net.Error
	switch {
	case errors.Is(err, syscall.ECONNREFUSED):
		return NoTrun
	case errors.As(err, &deadline) && deadline.Timeout():
		return NoReply
	}
	return NoReply
}

func (g *Manager) dirOf(n network.PeerNode) string {
	port := n.Port
	if port == 0 {
		port = g.port
	}
	for _, ip := range n.IPs {
		if strings.Contains(ip, ".") {
			return net.JoinHostPort(ip, strconv.Itoa(port))
		}
	}
	return ""
}

func (g *Manager) look(ctx context.Context, dir string) (*Introduction, string, error) {
	ctx, end := context.WithTimeout(ctx, 5*time.Second)
	defer end()
	e, err := g.id.DialNew(ctx, dir)
	if err != nil {
		return nil, "", err
	}
	defer e.Close()
	if err := e.Send(Message{T: "look"}); err != nil {
		return nil, "", err
	}
	var m Message
	if err := e.Receive(&m, 4*time.Second); err != nil {
		return nil, "", err
	}
	if m.Present == nil || m.Present.Doc == nil {
		return nil, "", errors.New("it answers something that cannot be understood")
	}
	m.Present.Doc = m.Present.Doc.Clone()
	if m.Present.Doc.Peers[e.Key] == nil {
		return nil, "", errors.New("it answers something that cannot be understood")
	}
	return m.Present, e.Key, nil
}

func (g *Manager) introduceItself() *Introduction {
	g.mu.Lock()
	defer g.mu.Unlock()
	return &Introduction{Protocol: Protocol, Version: g.Version, Name: g.m.Doc.Names(g.self)[g.self], Doc: g.m.Doc.Clone(), Local: g.local, Closed: g.m.Closed}
}

// Previous says which ones will end up together and whose the settings will be, without changing
// anything (R-9).
func (g *Manager) Previous(vs []Neighbour) group.Previous {
	d := g.Doc()
	p, _ := g.previous(d, vs)
	return p
}

// leads says whose order and settings will stay.
func (g *Manager) leads(d *group.Doc, vs []Neighbour) string {
	cs := []group.Candidate{{Key: g.self, Doc: d}}
	for _, v := range vs {
		if v.introduction != nil {
			cs = append(cs, group.Candidate{Key: v.Key, Doc: v.introduction.Doc})
		}
	}
	return group.Leads(cs, g.Factory)
}

func (g *Manager) previous(d *group.Doc, vs []Neighbour) (group.Previous, []string) {
	who, order := g.leads(d, vs), []string(nil)
	r := group.Previous{SettingsOf: d.Names(g.self)[who], Changes: map[string]string{}}
	for i, v := range vs {
		if v.introduction == nil || d.Member(g.self, v.Key) != nil && v.introduction.Doc.Member(v.Key, g.self) != nil {
			continue
		}
		if v.Key == who {
			r.SettingsOf = v.introduction.Name
		}
		n, p := group.Join(d, v.introduction.Doc, g.self, v.Key, fmt.Sprint("preview", i), 0, who)
		d = n
		r.Peers, order = p.Peers, p.Expected()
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
	return r, order
}

// Phases each machine goes through when it is being linked.
const (
	PhaseConnecting = "connecting"
	PhaseWaiting    = "wait" // somebody has to accept it there
	PhaseLinking    = "linking"
	PhaseTrying     = "testing"
	PhaseDone       = "done"
	PhaseFailed     = "failure"
)

// Step is the progress of one machine.
type Step struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Phase     string `json:"phase"`
	Detail    string `json:"detail,omitempty"` // why it failed and what to do
	Network   string `json:"network,omitempty"`
	MS        int64  `json:"ms,omitempty"`
	Notice    string `json:"notice,omitempty"`
	Key       string `json:"key,omitempty"`
	Different bool   `json:"different,omitempty"` // another version of trun
}

// Link links the chosen machines, each one on its own (R-11). It returns when all of them have
// finished; cancelling ctx leaves the ones that were already done.
func (g *Manager) Link(ctx context.Context, vs []Neighbour, progress func(Step)) []Step {
	r := make([]Step, len(vs))
	d := g.Doc()
	said := choice{d, vs, g.leads(d, vs)}
	_, order := g.previous(d, vs)
	var w sync.WaitGroup
	for i, v := range vs {
		w.Go(func() {
			p := Step{ID: v.ID, Name: v.Name, Key: v.Key}
			err := g.linkOne(ctx, v, said, &p, progress)
			if err != nil {
				p.Phase, p.Detail = PhaseFailed, err.Error()
			}
			r[i] = p
			progress(p)
		})
	}
	w.Wait()
	if len(vs) > 1 && len(order) > 0 {
		g.replace(func(m *memory) { m.Doc.Place(g.self, order) })
	}
	return r
}

// choice is what was confirmed with the "yes".
type choice struct {
	doc   *group.Doc
	vs    []Neighbour
	leads string
}

var errCancelled = errors.New("cancelled: it has not been linked")

func explain(ctx context.Context, err error, name string) error {
	if ctx.Err() != nil {
		return errCancelled
	}
	if errors.Is(err, channel.ErrRefused) {
		return fmt.Errorf("%s answers, but does not accept the connection: check that both machines use the same Tailscale account and that trun is up to date on them", name)
	}
	switch situation(err) {
	case NoTrun:
		return fmt.Errorf("%s has no trun, or it is not running: install it there with the installation line", name)
	default:
		return fmt.Errorf("%s does not answer: check that it is on and that its firewall and Tailscale's rules let trun's port through", name)
	}
}

func (g *Manager) linkOne(ctx context.Context, v Neighbour, said choice, p *Step, progress func(Step)) error {
	phase := func(f string) { p.Phase = f; progress(*p) }
	phase(PhaseConnecting)
	if !v.peerNode.OnlineState {
		return fmt.Errorf("%s is off or has no network: turn it on and try again", v.Name)
	}
	e, err := g.id.DialNew(ctx, g.dirOf(v.peerNode))
	if err != nil {
		return explain(ctx, err, v.Name)
	}
	defer e.Close()
	defer context.AfterFunc(ctx, func() { e.Close() })()
	p.Key = e.Key
	if g.togetherOnes(ctx, e.Key, v) { // it already came in with another of the ticked ones, or it is repeated to try
		return g.tryIt(ctx, e.Key, p, progress)
	}
	pr := g.introduceItself()
	if err := e.Send(Message{T: "join", Present: pr}); err != nil {
		return explain(ctx, err, v.Name)
	}
	end := make(chan struct{})
	defer close(end)
	go follow(e, end)
	limit := time.Now().Add(g.Deadline + 10*time.Second)
	var own *group.Doc
	isAlready := g.entersWithAnother(e)
	defer isAlready()
	for own == nil {
		var m Message
		if err := e.Receive(&m, channel.Silence); err != nil || m.T == "no" {
			if isAlready() {
				return g.tryIt(ctx, e.Key, p, progress)
			}
			if err != nil {
				return explain(ctx, err, v.Name)
			}
		}
		switch m.T {
		case "still_here":
			if time.Now().After(limit) {
				return fmt.Errorf("nobody has accepted it on %s: try again and accept it there", v.Name)
			}
		case "wait":
			phase(PhaseWaiting)
		case "no":
			return errors.New(m.Reason)
		case "accept":
			if m.Present == nil || m.Present.Doc == nil {
				return errors.New("it answers something that cannot be understood")
			}
			if m.Present.Protocol < Protocol {
				return fmt.Errorf("the version of trun on %s is too old: install it again there with the installation line", v.Name)
			}
			own = m.Present.Doc.Clone()
			if isAlready() {
				return g.tryIt(ctx, e.Key, p, progress)
			}
		}
	}
	if own.Peers[e.Key] == nil {
		return errors.New("it answers something that cannot be understood")
	}
	if err := g.whatWasSaid(v, said, own); err != nil {
		return err
	}
	phase(PhaseLinking)
	select { // one at a time: each one starts from the group the previous one left
	case g.one <- struct{}{}:
	case <-ctx.Done():
		return errCancelled
	}
	release := sync.OnceFunc(func() { <-g.one })
	defer release()
	if g.Doc().Member(g.self, e.Key) == nil || own.Member(e.Key, g.self) == nil {
		id := random(8)
		var joinedTo *group.Doc
		g.mu.Lock()
		joinedTo, _ = group.Join(g.m.Doc, own, g.self, e.Key, id, time.Now().UnixMilli(), said.leads)
		g.adopt(joinedTo)
		g.m.Closed = false // linking from here opens it again (R-10)
		g.save()
		g.mu.Unlock()
		var m Message
		err := e.Send(Message{T: "joined", Doc: joinedTo})
		for err == nil && m.T != "ok" {
			err = e.Receive(&m, channel.Silence)
		}
		if err != nil {
			// It is not known whether the other one got to store it: it is undone, and if it did
			// it will find out when they talk (R-11: the one that fails leaves nothing half
			// done).
			g.replace(func(m *memory) { m.Doc.Undo(id) })
			return explain(ctx, err, v.Name)
		}
		g.Log("linked with %s (%s)", v.Name, e.Key)
		g.share(true)
	}
	release()
	return g.tryIt(ctx, e.Key, p, progress)
}

// togetherOnes says whether both already have each other in their group. If only this one
// believes so, it has to be linked again; first it is given a moment for what has just been
// linked to reach it.
func (g *Manager) togetherOnes(ctx context.Context, key string, v Neighbour) bool {
	for i := 0; g.Doc().Member(g.self, key) != nil; i++ {
		if g.Situation(key).Connected {
			return true
		}
		p, k, err := g.look(ctx, g.dirOf(v.peerNode))
		if err != nil || k != key || p.Doc.Member(key, g.self) != nil {
			return true
		}
		if i == 6 || ctx.Err() != nil {
			return false
		}
		time.Sleep(500 * time.Millisecond)
	}
	return false
}

// entersWithAnother watches whether the awaited machine comes in meanwhile with another of the
// chosen ones: then it no longer has to be accepted there. The function it returns stops
// watching and says whether that happened.
func (g *Manager) entersWithAnother(e *channel.Conn) func() bool {
	end, this, ends := make(chan struct{}), false, make(chan struct{})
	go func() {
		defer close(ends)
		t := time.NewTicker(200 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-end:
				return
			case <-t.C:
				if g.Doc().Member(g.self, e.Key) != nil && g.Situation(e.Key).Connected {
					this = true
					e.Close() // when it is cut off, the question is withdrawn there
					return
				}
			}
		}
	}()
	once := sync.OnceFunc(func() { close(end) })
	return func() bool { once(); <-ends; return this }
}

// whatWasSaid checks that what is about to join is what was shown before the "yes" (R-9): the
// other one may have been linked or changed in the meantime.
func (g *Manager) whatWasSaid(v Neighbour, said choice, own *group.Doc) error {
	if v.introduction == nil {
		return nil
	}
	if own.Peers[v.Key] == nil {
		return fmt.Errorf("%s answers with another key than a moment ago: look at the list again and repeat", v.Name)
	}
	d, before := g.Doc(), v.introduction.Doc
	relaunched := fmt.Errorf("%s has changed in the meantime and other machines would join or other settings would stay: look at the list again and repeat", v.Name)
	for _, e := range own.Members(v.Key) {
		if before.Member(v.Key, e.Key) == nil && d.Member(g.self, e.Key) == nil {
			return relaunched
		}
	}
	vs := slices.Clone(said.vs)
	for i := range vs {
		if vs[i].ID == v.ID {
			p := *v.introduction
			p.Doc = own
			vs[i].introduction = &p
		}
	}
	if g.leads(said.doc, vs) != said.leads {
		return relaunched
	}
	return nil
}

func follow(e *channel.Conn, end chan struct{}) {
	t := time.NewTicker(channel.Heartbeat)
	defer t.Stop()
	for {
		select {
		case <-end:
			return
		case <-t.C:
			if e.Send(Message{T: "still_here"}) != nil {
				return
			}
		}
	}
}

// tryIt waits for the real connection, the service's, and says which network it goes over
// (R-12).
func (g *Manager) tryIt(ctx context.Context, key string, p *Step, progress func(Step)) error {
	p.Phase, p.Name = PhaseTrying, g.Doc().Names(g.self)[key]
	progress(*p)
	limit := time.Now().Add(12 * time.Second)
	for {
		s := g.Situation(key)
		// If it comes out over Tailscale, the other side is given a moment to open over the
		// Wi-Fi.
		if s.Connected && s.Latency > 0 && (s.Network == network.Wifi || time.Until(limit) < 8*time.Second) {
			p.Phase, p.Network, p.MS, p.Notice, p.Different = PhaseDone, s.Network, max(1, s.Latency.Milliseconds()), TailscaleCause(s), s.Version != g.Version
			return nil
		}
		if time.Now().After(limit) {
			p.Phase, p.Notice = PhaseDone, "Linked, but it does not answer yet. trun will keep trying on its own."
			return nil
		}
		select {
		case <-ctx.Done(): // it is already linked: cancelling only stops waiting
			p.Phase = PhaseDone
			return nil
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// TailscaleCause explains why it does not go over the Wi-Fi when both are on it.
func TailscaleCause(s Situation) string {
	if s.Network != network.Tailscale || !s.SameWifi {
		return ""
	}
	if network.System() == "macos" {
		return "Both are on the same Wi-Fi and it still goes over Tailscale. Check whether trun has permission in System Settings › Privacy & Security › Local Network, the other machine's firewall, or whether the Wi-Fi isolates its devices."
	}
	return "Both are on the same Wi-Fi and it still goes over Tailscale. Check the firewall of both machines, the \"Local Network\" permission if one is a Mac, or whether the Wi-Fi isolates its devices."
}

// first serves the first contact of a machine of the same account, over Tailscale.
func (g *Manager) first(e *channel.Conn) {
	defer e.Close()
	var m Message
	if e.Receive(&m, channel.Silence) != nil {
		return
	}
	switch {
	case m.T == "look":
		_ = e.Send(Message{T: "introduction", Present: g.introduceItself()})
	case m.T == "join" && m.Present != nil && m.Present.Doc != nil:
		g.receiveLink(e, m.Present)
	}
}

func (g *Manager) receiveLink(e *channel.Conn, p *Introduction) {
	no := func(f string, a ...any) { _ = e.Send(Message{T: "no", Reason: fmt.Sprintf(f, a...)}) }
	g.mu.Lock()
	own := g.m.Doc.Names(g.self)[g.self]
	direct := g.m.Installer != "" && e.Key == g.m.Installer && !g.m.Tried
	closed := g.m.Closed
	g.mu.Unlock()
	switch {
	case closed:
		no("%s accepts no links: somebody pressed \"It wasn't me\" there. Link it from that machine", own)
		return
	case p.Protocol != Protocol:
		no("%s has a version of trun that does not understand this one: update the older one with the installation line", own)
		return
	}
	end := make(chan struct{})
	defer close(end)
	go follow(e, end)
	name := e.PeerNode.Name // Tailscale's: it cannot be faked
	if name == "" {
		name = p.Name
	}
	if !direct && !g.query(e, name) {
		no("it was not accepted on %s", own)
		return
	}
	select {
	case g.one <- struct{}{}:
	case <-time.After(20 * time.Second):
		no("%s is busy with another link: try again", own)
		return
	}
	defer func() { <-g.one }()
	if e.Send(Message{T: "accept", Present: g.introduceItself()}) != nil {
		return
	}
	var m Message
	limit := time.Now().Add(30 * time.Second)
	for m.T != "joined" {
		if e.Receive(&m, channel.Silence) != nil || time.Now().After(limit) {
			return
		}
	}
	if m.Doc == nil {
		return
	}
	d := m.Doc.Clone()
	if d.Member(g.self, e.Key) == nil || !d.Peers[g.self].Is() {
		no("the incoming link cannot be understood")
		return
	}
	g.mu.Lock()
	g.adopt(d)
	g.save()
	g.mu.Unlock()
	_ = e.Send(Message{T: "ok"})
	g.Log("linked by %s (%s)", name, e.Key)
	g.share(true)
}

// query waits for a person to accept it on this machine.
func (g *Manager) query(e *channel.Conn, name string) bool {
	id, s := random(6), &LinkRequest{Key: e.Key, Name: name, since: time.Now(), response: make(chan bool, 1)}
	g.mu.Lock()
	for k, v := range g.askedOnes { // the same one, repeated: the last one counts
		if v.Key == e.Key {
			delete(g.askedOnes, k)
			v.response <- false
		}
	}
	g.askedOnes[id] = s
	g.mu.Unlock()
	g.Log("%s asks to link with this machine", name)
	takeOff := func() {
		g.mu.Lock()
		delete(g.askedOnes, id)
		g.mu.Unlock()
		g.warnChange()
	}
	defer takeOff()
	g.warnChange()
	if e.Send(Message{T: "wait"}) != nil {
		return false
	}
	// In the meantime the other one sends signs of life: if it cancels, the question is
	// withdrawn.
	se := make(chan struct{})
	go func() {
		defer close(se)
		for {
			var m Message
			g.mu.Lock()
			goOn := g.askedOnes[id] != nil
			g.mu.Unlock()
			if !goOn || e.Receive(&m, channel.Silence) != nil {
				return
			}
		}
	}()
	select {
	case yes := <-s.response:
		_ = e.SetReadDeadline(time.Now()) // let the reader release the connection
		<-se
		_ = e.SetReadDeadline(time.Time{})
		return yes
	case <-se:
	case <-time.After(g.Deadline):
	}
	return false
}

func (g *Manager) warnChange() {
	if g.OnChange != nil {
		g.OnChange()
	}
}
