// Package link links and separates your machines and keeps the connection between them (0002,
// R-4 to R-24). It knows nothing of terminals or HTTP: the console and the panel use it.
package link

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"trun/internal/channel"
	"trun/internal/config"
	"trun/internal/group"
	"trun/internal/network"
)

// Protocol between machines. It goes up when it stops understanding the previous one.
const Protocol = 1

const (
	waitAccept = 5 * time.Minute  // R-26
	tryWifi    = 30 * time.Second // R-21
	retryAt    = 8 * time.Second
)

// Manager runs this machine's group.
type Manager struct {
	Dir     string // ~/.trun
	Version string
	Factory group.Factory
	Log     func(string, ...any)

	// What it tells about this machine in each heartbeat, and what to do with what the others
	// tell.
	State       func() any
	OnHeartbeat func(key string, state json.RawMessage)
	OnMessage   func(key, kind string, body json.RawMessage)
	OnChange    func()                      // the group changed: machines, order or settings
	OnDrop      func(key string)            // the connection with a machine was lost
	Serve       func(*channel.Conn, Header) // opens a job or a copy
	Delete      func()                      // delete the others' copies of the code
	OnLeave     func()                      // this machine no longer belongs to its group
	Install     http.Handler                // the line of R-1

	// They are changed in tests: the normal thing is to ask Tailscale and the system.
	Account   func(context.Context) network.Account
	Who       func(context.Context, string) (network.PeerNode, error)
	Local     func(port int) network.Local
	Name      string                // if Tailscale gives no other
	PortTaker func(port int) string // which program has taken the port
	Deadline  time.Duration         // to accept a link

	id     *channel.Identity
	server *channel.Server
	self   string
	ctx    context.Context

	mu         sync.Mutex
	m          memory
	before     map[string]group.Before // because of a link (R-10)
	port       int
	failure    error // the port could not be opened
	account    network.Account
	local      network.Local
	controls   map[string]*control
	chases     map[string]chan struct{} // a notice to try again now
	areWaiting map[string]chan *channel.Conn
	askedOnes  map[string]*LinkRequest
	one        chan struct{}          // one link at a time
	openedOnes map[*channel.Conn]bool // jobs and copies: they are cut off if the other one leaves the group
	guests     map[string]bool        // they are in the group, but they do not know this one yet

	opening sync.Mutex // one at a time: opening the port
}

// memory is group.json: the group's document and what belongs only to this machine.
type memory struct {
	Doc       *group.Doc          `json:"doc"`
	Installer string              `json:"installer,omitempty"` // the machine that installed it (R-26)
	Tried     bool                `json:"tried,omitempty"`     // it has been linked at some point
	Closed    bool                `json:"closed,omitempty"`    // "It wasn't me": it accepts none until linking from here
	SeenOnes  []string            `json:"seen,omitempty"`      // notices somebody closed
	Farewells map[string][]string `json:"farewells,omitempty"` // who still has to be told that this one left
	Notices   []Notice            `json:"notices,omitempty"`
	Last      *group.Doc          `json:"last,omitempty"` // the group it left, for the goodbye
}

// Notice that stays until a person closes it.
type Notice struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"` // linked, request, unlinked
	Peer  string `json:"peer,omitempty"`
	Who   string `json:"who,omitempty"`
	Union string `json:"union,omitempty"`
	When  int64  `json:"when"`
}

const (
	NoticeLinked   = "linked"
	NoticeRequest  = "request"
	NoticeUnlinked = "unlinked"
)

// LinkRequest is another machine of the account that asks to be linked with this one.
type LinkRequest struct {
	Key, Name string
	since     time.Time
	response  chan bool
}

func random(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (g *Manager) path(n string) string { return filepath.Join(g.Dir, n) }

// Prepare reads the key and the group, without touching the network. settings are the common
// ones of config.toml: if one changed while trun was stopped, it holds as a change made now.
func (g *Manager) Prepare(ctx context.Context, port int, settings, before map[string]string) error {
	if g.Account == nil {
		g.Account = network.MyAccount
	}
	if g.Who == nil {
		g.Who = network.Who
	}
	if g.Local == nil {
		g.Local = network.HereLocal
	}
	if g.Deadline == 0 {
		g.Deadline = waitAccept
	}
	id, err := channel.Identify(g.path("key"))
	if err != nil {
		return err
	}
	g.id, g.self, g.ctx, g.port = id, id.Key, ctx, port
	g.controls, g.chases = map[string]*control{}, map[string]chan struct{}{}
	g.areWaiting, g.askedOnes, g.one = map[string]chan *channel.Conn{}, map[string]*LinkRequest{}, make(chan struct{}, 1)
	g.before, g.openedOnes, g.guests = map[string]group.Before{}, map[*channel.Conn]bool{}, map[string]bool{}
	if b, err := os.ReadFile(g.path("group.before.json")); err == nil {
		_ = json.Unmarshal(b, &g.before)
	}
	b, err := os.ReadFile(g.path("group.json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err // a disk failure must not leave this machine without its group
	}
	if err == nil {
		err = json.Unmarshal(b, &g.m)
	}
	switch {
	case err == nil && g.m.Doc != nil:
		g.m.Doc = g.m.Doc.Clone()
	case err != nil && !errors.Is(err, os.ErrNotExist):
		// What cannot be understood is not simply overwritten: it is put aside so that it can be
		// looked at.
		g.Log("group.json cannot be read (%v): it is put aside and this machine starts on its own", err)
		_ = os.Rename(g.path("group.json"), g.path("group.broken.json"))
		g.m = memory{}
	}
	if g.m.Doc == nil || g.m.Doc.Peers[g.self] == nil {
		g.m.Doc = group.New(g.self, g.Name, g.card(network.Account{}, network.Local{}))
		g.m.Doc.Peers[g.self].Born = time.Now().UnixMilli()
	}
	for k, v := range settings {
		if a, ok := g.m.Doc.Settings[k]; !ok {
			g.m.Doc.Settings[k] = group.Datum[string]{V: v}
		} else if a.V != v && before[k] != v {
			g.m.Doc.Adjust(g.self, k, v)
		}
	}
	if b, err := os.ReadFile(g.path("installer")); err == nil {
		g.m.Installer = strings.TrimSpace(string(b))
	}
	g.server = &channel.Server{ID: id, Recognizes: g.recognizes, Who: g.Who, Serve: g.arrives, Install: g.Install}
	g.mu.Lock()
	g.save()
	g.mu.Unlock()
	return nil
}

// Start opens the port and looks for the others. It goes on until Prepare's ctx ends.
func (g *Manager) Start() {
	g.lookNetwork(true)
	g.share(false)
	go g.watchNetwork()
	go g.sayGoodbye()
}

func (g *Manager) card(c network.Account, l network.Local) group.Card {
	f := group.Card{System: network.System(), Arch: runtime.GOARCH, Cores: config.Logical(), PeerNode: c.Self.ID, Addresses: slices.Clone(l.Addresses)}
	for _, ip := range c.Self.IPs {
		if strings.Contains(ip, ".") {
			f.Addresses = append(f.Addresses, net.JoinHostPort(ip, strconv.Itoa(g.port)))
		}
	}
	return f
}

// Self is the key of this machine.
func (g *Manager) Self() string { return g.self }

// Doc is a copy of what this machine knows about the group.
func (g *Manager) Doc() *group.Doc {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.m.Doc.Clone()
}

// save writes group.json. With g.mu held.
func (g *Manager) save() {
	b, err := json.MarshalIndent(g.m, "", " ")
	if err == nil {
		err = config.WriteAtomic(g.path("group.json"), b, 0o600)
	}
	if err == nil {
		b, _ = json.Marshal(g.before)
		if v, e := os.ReadFile(g.path("group.before.json")); (e != nil && len(g.before) > 0) || e == nil && string(v) != string(b) {
			err = config.WriteAtomic(g.path("group.before.json"), b, 0o600)
		}
	}
	if err != nil {
		g.Log("the group could not be saved: %v", err)
	}
}

// replace modifies the group, stores it and shares it.
func (g *Manager) replace(f func(m *memory)) {
	g.mu.Lock()
	before := g.m.Doc.Clone()
	f(&g.m)
	g.recover()
	changedCh := !before.Same(g.m.Doc)
	g.save()
	g.mu.Unlock()
	g.share(changedCh)
}

// recover gives back the order and the settings from before if the link through which this
// machine came in was undone. With g.mu held.
func (g *Manager) recover() {
	for _, u := range g.m.Doc.Unions {
		if a, ok := g.before[u.ID]; ok && u.Undone {
			g.m.Doc.Recover(g.self, a)
			delete(g.before, u.ID)
		}
	}
}

// adopt replaces the document with one that already includes this machine's, and stores how it
// was if that makes it join a group. With g.mu held.
func (g *Manager) adopt(d *group.Doc) {
	for k, u := range d.Unions {
		if g.m.Doc.Unions[k] == nil && !u.Undone && slices.Contains(u.Joining, g.self) {
			g.before[u.ID] = g.m.Doc.Snapshot()
		}
	}
	myOne := g.m.Doc
	g.m.Doc = d.Clone()
	g.m.Doc.Merge(myOne)
	for _, e := range g.m.Doc.Members(g.self) {
		delete(g.m.Farewells, e.Key)
		if e.Key != g.self {
			g.m.Tried = true
		}
	}
	if len(g.m.Farewells) == 0 {
		g.m.Last = nil
	}
}

// share brings the connections into agreement with the group.
func (g *Manager) share(changedCh bool) {
	g.mu.Lock()
	doc := g.m.Doc.Clone()
	es := map[string]bool{}
	for _, e := range doc.Members(g.self) {
		if e.Key == g.self {
			continue
		}
		es[e.Key] = true
		if g.chases[e.Key] == nil {
			ch := make(chan struct{}, 1)
			g.chases[e.Key] = ch
			go g.chase(e.Key, ch)
		}
	}
	var away, inside []*control
	for k, c := range g.controls {
		if es[k] {
			inside = append(inside, c)
		} else {
			away = append(away, c)
			delete(g.controls, k)
		}
	}
	refusals := map[string]*Message{}
	for _, c := range away {
		if r, ok := g.refusal(c.e.Key); ok {
			refusals[c.e.Key] = g.removal(r)
		}
	}
	var cut []*channel.Conn
	for e := range g.openedOnes {
		if !es[e.Key] {
			cut = append(cut, e)
		}
	}
	g.mu.Unlock()
	for _, e := range cut {
		e.Close()
	}
	for _, c := range away {
		go func() {
			if m := refusals[c.e.Key]; m != nil && c.e.Send(m) == nil {
				select { // speak closes when the "understood" arrives
				case <-c.end:
				case <-time.After(5 * time.Second):
				}
			}
			c.e.Close()
		}()
	}
	if changedCh {
		for _, c := range inside {
			go c.e.Send(Message{T: "group", Doc: doc})
		}
	}
	g.listen()
	if g.OnChange != nil {
		g.OnChange()
	}
}

// recognizes says what to do with a key that calls (R-8 and R-17).
func (g *Manager) recognizes(key string) channel.Treatment {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.m.Doc.Member(g.self, key) != nil {
		return channel.Member
	}
	if _, ok := g.refusal(key); ok {
		return channel.OfRemoval
	}
	return channel.Unknown
}

// refusal says why a key no longer belongs. With g.mu held.
func (g *Manager) refusal(key string) (group.Rejection, bool) {
	if _, ok := g.m.Farewells[key]; ok {
		return group.Rejection{Reason: group.Left}, true
	}
	return g.m.Doc.Why(g.self, key)
}

// listen opens the port: only over Tailscale while nobody is linked, and on every network once
// somebody is (R-18).
func (g *Manager) listen() {
	g.opening.Lock()
	defer g.opening.Unlock()
	if g.ctx.Err() != nil {
		return
	}
	g.mu.Lock()
	var dirs []string
	if len(g.m.Doc.Members(g.self)) > 1 {
		dirs = []string{":" + strconv.Itoa(g.port)}
	} else {
		for _, ip := range g.account.Self.IPs {
			dirs = append(dirs, net.JoinHostPort(ip, strconv.Itoa(g.port)))
		}
	}
	g.mu.Unlock()
	err := g.server.Listen(dirs)
	if errors.Is(err, syscall.EADDRINUSE) {
		who := ""
		if g.PortTaker != nil {
			who = g.PortTaker(g.port)
		}
		if who == "" {
			who = "another program"
		}
		err = fmt.Errorf("port %d is taken by %s", g.port, who)
	}
	g.mu.Lock()
	if err != nil && g.failure == nil {
		g.Log("cannot listen to other machines: %v", err)
	}
	g.failure = err
	g.mu.Unlock()
}

// Port it listens on, and why it cannot, if it cannot.
func (g *Manager) Port() (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.port, g.failure
}

func (g *Manager) ChangePort(p int) {
	g.mu.Lock()
	changes := p != g.port
	g.port = p
	g.mu.Unlock()
	if changes {
		g.lookNetwork(true)
		g.listen()
	}
}

// Network is the account and the local network this machine sees now.
func (g *Manager) Network() (network.Account, network.Local) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.account, g.local
}

// lookNetwork brings its own addresses up to date. It says whether the network changed.
func (g *Manager) lookNetwork(withAccount bool) bool {
	g.mu.Lock()
	c, port := g.account, g.port
	g.mu.Unlock()
	if withAccount {
		c = g.Account(g.ctx)
	}
	l := g.Local(port)
	g.mu.Lock()
	changes := !slices.Equal(l.Addresses, g.local.Addresses) || l.Router != g.local.Router || !slices.Equal(c.Self.IPs, g.account.Self.IPs)
	if c.Missing != "" && g.account.Self.ID != "" { // Tailscale stopped: it is still the same machine
		c.Self.ID = g.account.Self.ID
	}
	g.account, g.local = c, l
	f := g.card(c, l)
	if f.PeerNode == "" {
		f.PeerNode = g.m.Doc.Peers[g.self].Card.V.PeerNode
	}
	myOne := g.m.Doc.Peers[g.self]
	if len(c.Self.IPs) == 0 { // Tailscale stopped: its addresses do not change, and they will be needed when it comes back
		for _, d := range myOne.Card.V.Addresses {
			if ip, _, err := net.SplitHostPort(d); err == nil && network.OfTailscale(d) {
				f.Addresses = append(f.Addresses, net.JoinHostPort(ip, strconv.Itoa(port)))
			}
		}
	}
	name := myOne.Name.M.N == 0 && c.Self.Name != "" && c.Self.Name != myOne.Name.V && len(g.m.Doc.Members(g.self)) == 1
	g.mu.Unlock()
	if changes || name {
		g.replace(func(m *memory) {
			if name {
				m.Doc.Peers[g.self].Name.V = c.Self.Name
			}
			m.Doc.Announce(g.self, f)
		})
	}
	return changes
}

func (g *Manager) watchNetwork() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for n := 1; ; n++ {
		select {
		case <-g.ctx.Done():
			g.opening.Lock()
			_ = g.server.Listen(nil)
			g.opening.Unlock()
			g.mu.Lock()
			es := slices.Collect(maps.Keys(g.openedOnes))
			for _, c := range g.controls {
				es = append(es, c.e)
			}
			g.mu.Unlock()
			for _, e := range es {
				e.Close()
			}
			return
		case <-ticker.C:
		}
		c, _ := g.Network()
		_, failure := g.Port()
		if g.lookNetwork(n%12 == 0 || c.Missing != "" && n%2 == 0) {
			g.mu.Lock()
			for _, ch := range g.chases {
				warn(ch)
			}
			g.mu.Unlock()
		}
		if failure != nil && n%2 == 0 {
			g.listen()
		}
	}
}

func warn(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// Changes that anyone can make in the group.

func (g *Manager) Sort(keys []string, mode string) {
	g.replace(func(m *memory) {
		if keys != nil {
			m.Doc.Sort(g.self, keys)
		}
		if mode != "" {
			m.Doc.SetMode(g.self, mode)
		}
	})
}

func (g *Manager) PauseAll(yes bool) { g.replace(func(m *memory) { m.Doc.PauseAll(g.self, yes) }) }

func (g *Manager) Use(key string, yes bool) {
	g.replace(func(m *memory) { m.Doc.Use(g.self, key, yes) })
}

func (g *Manager) Adjust(settings map[string]string) {
	g.replace(func(m *memory) {
		for k, v := range settings {
			if m.Doc.Settings[k].V != v {
				m.Doc.Adjust(g.self, k, v)
			}
		}
	})
}

// Move changes a setting by itself, without counting as a person's.
func (g *Manager) Move(setting string, from group.Datum[string], to string) {
	g.replace(func(m *memory) { m.Doc.Move(setting, from, to) })
}

func (g *Manager) Colour(project string) {
	g.mu.Lock()
	_, changes := g.m.Doc.Clone().Colour(g.self, project, time.Now().UnixMilli())
	g.mu.Unlock()
	if changes {
		g.replace(func(m *memory) { m.Doc.Colour(g.self, project, time.Now().UnixMilli()) })
	}
}

// ConfirmCleanup lets what is surplus with fewer days be deleted. Only a person asks for it, and
// it holds for all the machines in the group now.
func (g *Manager) ConfirmCleanup(seenList map[string]string) {
	g.replace(func(m *memory) { m.Doc.Confirm(g.self, seenList) })
}

func (g *Manager) Confirmed(setting string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.m.Doc.Confirmed(g.self, setting)
}

// Rename changes the name of a machine of the group (R-14).
func (g *Manager) Rename(key, name string) error {
	name = strings.TrimSpace(name)
	if n := len([]rune(name)); n == 0 || n > 40 || strings.ContainsFunc(name, func(r rune) bool { return r < ' ' }) {
		return errors.New("the name must have between 1 and 40 letters")
	}
	fine := false
	g.replace(func(m *memory) { fine = m.Doc.Rename(g.self, key, name) })
	if !fine {
		return fmt.Errorf("there is already another machine called %q", name)
	}
	return nil
}

// Remove unlinks a machine from all of them. If it is this one, it leaves the group (R-16).
func (g *Manager) Remove(key string, erase bool) {
	if key != g.self {
		g.Log("%s is unlinked", key)
		g.replace(func(m *memory) { m.Doc.Remove(key, group.Unlinked, erase) })
		return
	}
	g.Log("this machine leaves the group")
	g.replace(func(m *memory) {
		if m.Farewells == nil {
			m.Farewells = map[string][]string{}
		}
		for _, e := range m.Doc.Members(g.self) {
			if e.Key != g.self {
				m.Farewells[e.Key] = e.Card.V.Addresses
			}
		}
		// It says goodbye with what it knows: it may have introduced two that do not know each
		// other yet.
		m.Last = m.Doc.Clone()
		g.remainAlone(m, 0)
	})
	if g.OnLeave != nil {
		g.OnLeave()
	}
}

// remainAlone empties the list. removal is the counter it was removed with.
func (g *Manager) remainAlone(m *memory, removal int64) {
	m.Doc = m.Doc.Drain(g.self)
	e := m.Doc.Peers[g.self]
	e.Removal = max(e.Joined, removal)
	g.before = map[string]group.Before{}
}

// removed: the machine with this key says that this one has been unlinked.
func (g *Manager) removed(key string, r group.Rejection) {
	applied := false
	g.replace(func(m *memory) {
		if m.Doc.Member(g.self, key) == nil || r.Removal < m.Doc.Peers[g.self].Joined {
			return // it already knew, or it is a removal from before linking again
		}
		applied = true
		g.remainAlone(m, r.Removal)
		m.Notices = append(m.Notices, Notice{ID: random(6), Kind: NoticeUnlinked, When: time.Now().UnixMilli()})
	})
	if !applied {
		return
	}
	g.Log("this machine has been unlinked (delete copies: %v)", r.Delete)
	if g.OnLeave != nil {
		g.OnLeave()
	}
	if r.Delete && g.Delete != nil {
		g.Delete()
	}
}

// WasNotMe undoes a whole link and accepts no more until linking from here (R-10).
func (g *Manager) WasNotMe(union string) {
	g.Log("link %s is undone", union)
	g.replace(func(m *memory) {
		m.Doc.Undo(union)
		m.Closed = true
	})
}

// Notices waiting for a person, the newest first.
func (g *Manager) Notices() []Notice {
	g.mu.Lock()
	defer g.mu.Unlock()
	r := slices.Clone(g.m.Notices)
	names := g.m.Doc.Names(g.self)
	for _, u := range g.m.Doc.Unions {
		if u.Copy > 0 || u.Undone || !slices.Contains(u.Side, g.self) || slices.Contains(g.m.SeenOnes, u.ID) || len(names) < 2 {
			continue
		}
		// Whoever joined them may have left later: the notice stays until somebody closes it.
		who := names[u.From]
		if e := g.m.Doc.Peers[u.From]; who == "" && e != nil {
			who = e.Name.V
		}
		r = append(r, Notice{ID: u.ID, Kind: NoticeLinked, Peer: u.From, Who: who, Union: u.ID, When: u.When})
	}
	for id, s := range g.askedOnes {
		r = append(r, Notice{ID: id, Kind: NoticeRequest, Peer: s.Key, Who: s.Name, When: s.since.UnixMilli()})
	}
	slices.SortFunc(r, func(a, b Notice) int { return int(b.When - a.When) })
	return r
}

func (g *Manager) DismissNotice(id string) {
	g.replace(func(m *memory) {
		m.Notices = slices.DeleteFunc(m.Notices, func(a Notice) bool { return a.ID == id })
		if m.Doc.Unions[id+"/0"] != nil && !slices.Contains(m.SeenOnes, id) {
			m.SeenOnes = append(m.SeenOnes, id)
		}
	})
}

// Answer replies to a machine that asks to be linked with this one (R-26).
func (g *Manager) Answer(id string, yes bool) bool {
	g.mu.Lock()
	s := g.askedOnes[id]
	delete(g.askedOnes, id)
	g.mu.Unlock()
	if s == nil {
		return false
	}
	s.response <- yes
	return true
}
