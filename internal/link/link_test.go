package link

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"trun/internal/config"
	"trun/internal/group"
	"trun/internal/network"
)

// Here Tailscale is 127.0.0.1 and the Wi-Fi, [::1]; each machine has its port.
func TestMain(m *testing.M) {
	d, _ := os.MkdirTemp("", "trun-vincular")
	ts := filepath.Join(d, "tailscale")
	os.WriteFile(ts, []byte("#!/bin/sh\necho '{\"BackendState\":\"Running\",\"Self\":{\"ID\":\"yo\",\"UserID\":1,\"TailscaleIPs\":[\"127.0.0.1\"]}}'"), 0o755)
	os.Setenv("TRUN_TAILSCALE", ts)
	network.MyAccount(context.Background())
	c := m.Run()
	os.RemoveAll(d)
	os.Exit(c)
}

type homeDir struct {
	t       *testing.T
	eq      map[string]*peer
	name    []string
	foreign atomic.Bool // the connections that arrive are from another account
	missing string
	odd     string // the machine that came with other settings
}

type peer struct {
	*Manager
	n       network.PeerNode
	stop    context.CancelFunc
	away    atomic.Bool // it does not show up as online
	deleted atomic.Bool
}

var lastPort atomic.Int32

func unusedPort(t *testing.T) int {
	// Outside the range the system hands out: a connection from another test could take it
	// between choosing it and opening it.
	for range 2000 {
		p := 8000 + (os.Getpid()%24*500+int(lastPort.Add(1)))%12000
		l, err := net.Listen("tcp", fmt.Sprintf(":%d", p))
		if err == nil {
			l.Close()
			return p
		}
	}
	t.Fatal("there are no free ports")
	return 0
}

func newer(t *testing.T, names ...string) *homeDir { return oddNew(t, "", names...) }

// oddNew: the odd machine came with its settings changed.
func oddNew(t *testing.T, odd string, names ...string) *homeDir {
	c := &homeDir{t: t, eq: map[string]*peer{}, name: names, odd: odd}
	for _, n := range names {
		c.eq[n] = &peer{n: network.PeerNode{ID: "id-" + n, Name: n, System: "linux", IPs: []string{"127.0.0.1"}, OnlineState: true, Port: unusedPort(t)}}
	}
	for _, n := range names {
		c.start(n, folder(t))
	}
	return c
}

// folder is deleted at the end, even if a machine that has already stopped still has something
// to store.
func folder(t *testing.T) string {
	d, err := os.MkdirTemp("", "trun-vincular")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for i := 0; i < 50 && os.RemoveAll(d) != nil; i++ {
			time.Sleep(20 * time.Millisecond)
		}
	})
	return d
}

func (c *homeDir) start(n, dir string) *peer {
	c.t.Helper()
	e := c.eq[n]
	ctx, end := context.WithCancel(context.Background())
	e.stop = end
	factory := group.Factory{}
	for k, v := range config.Default().Shared() {
		factory[k] = []string{v}
	}
	e.Manager = &Manager{Dir: dir, Version: "1", Name: n, Factory: factory, Log: func(f string, a ...any) {}, Delete: func() { e.deleted.Store(true) },
		Account: func(context.Context) network.Account {
			if c.missing != "" {
				return network.Account{Missing: c.missing}
			}
			q := network.Account{Self: e.n, OwnerID: 1}
			for _, o := range c.name {
				if o != n {
					x := c.eq[o].n
					x.OnlineState = !c.eq[o].away.Load()
					q.Peers = append(q.Peers, x)
				}
			}
			return q
		},
		Who: func(context.Context, string) (network.PeerNode, error) {
			if c.foreign.Load() {
				return network.PeerNode{}, errors.New("it is from another account")
			}
			return network.PeerNode{}, nil
		},
		Local: func(p int) network.Local {
			return network.Local{Addresses: []string{"[::1]:" + strconv.Itoa(p)}, Ranges: []string{"::1/128"}, Router: "aa"}
		}}
	myOnes := map[string]string{}
	maps.Copy(myOnes, config.Default().Shared())
	if n == c.odd {
		myOnes["cpu"] = "[60,50]" // what its config.toml said the first time it started
	}
	if err := e.Prepare(ctx, e.n.Port, myOnes, nil); err != nil {
		c.t.Fatal(err)
	}
	e.Start()
	c.t.Cleanup(end)
	return e
}

func (c *homeDir) until(what string, max time.Duration, f func() bool) {
	c.t.Helper()
	for t0 := time.Now(); !f(); time.Sleep(20 * time.Millisecond) {
		if time.Since(t0) > max {
			c.t.Fatalf("%s: it did not happen in %s", what, max)
		}
	}
}

// linkTo links from a the machines that are named and accepts on them.
func (c *homeDir) linkTo(a string, others ...string) []Step {
	c.t.Helper()
	end := make(chan struct{})
	defer close(end)
	for _, o := range others {
		go func() {
			for {
				select {
				case <-end:
					return
				case <-time.After(20 * time.Millisecond):
				}
				if c.eq[o].Manager == nil {
					continue
				}
				for _, v := range c.eq[o].Notices() {
					if v.Kind == NoticeRequest {
						c.eq[o].Answer(v.ID, true)
					}
				}
			}
		}()
	}
	return c.eq[a].Link(context.Background(), c.choose(a, others...), func(Step) {})
}

func (c *homeDir) choose(a string, others ...string) []Neighbour {
	c.t.Helper()
	vs, missing := c.eq[a].Neighbours(context.Background())
	if missing != "" {
		c.t.Fatal(missing)
	}
	return slices.DeleteFunc(vs, func(v Neighbour) bool { return !slices.Contains(others, strings.TrimPrefix(v.ID, "id-")) })
}

func (c *homeDir) ve(a string) string {
	d := c.eq[a].Doc()
	var r []string
	for _, e := range d.Members(c.eq[a].Self()) {
		r = append(r, d.Names(c.eq[a].Self())[e.Key])
	}
	return strings.Join(r, " ")
}

func (c *homeDir) waits(who, waited string) {
	c.t.Helper()
	t0 := time.Now()
	for c.ve(who) != waited {
		if time.Since(t0) > 15*time.Second {
			c.t.Fatalf("%s sees [%s], expected [%s]", who, c.ve(who), waited)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestLinkAndMeet(t *testing.T) {
	t.Parallel()
	c := newer(t, "a", "b", "c")
	r := c.linkTo("a", "b")
	if r[0].Phase != PhaseDone || r[0].Network != network.Wifi || r[0].MS < 1 {
		t.Fatalf("%+v", r)
	}
	if r = c.linkTo("a", "c"); r[0].Phase != PhaseDone {
		t.Fatalf("%+v", r)
	}
	for _, n := range []string{"a", "b", "c"} {
		c.waits(n, "a b c")
	}
	c.until("b and c talk", 10*time.Second, func() bool { return c.eq["b"].Situation(c.eq["c"].Self()).Connected })
	if s := c.eq["b"].Situation(c.eq["c"].Self()); s.Network != network.Wifi || !s.SameWifi {
		t.Errorf("%+v", s)
	}
	vs, _ := c.eq["a"].Neighbours(context.Background())
	if len(vs) != 2 || vs[0].State != Linked {
		t.Errorf("%+v", vs)
	}
	// All those that did not start it know; the one that started it, no.
	if n := len(c.eq["b"].Notices()); n != 1 || len(c.eq["a"].Notices()) != 0 || len(c.eq["c"].Notices()) != 1 {
		t.Errorf("avisos: b=%d", n)
	}
	av := c.eq["b"].Notices()[0]
	c.eq["b"].DismissNotice(av.ID)
	if len(c.eq["b"].Notices()) != 0 {
		t.Error("the dismissed notice comes back")
	}
	// The order set on one reaches everyone.
	c.eq["c"].Sort([]string{c.eq["c"].Self(), c.eq["a"].Self(), c.eq["b"].Self()}, "")
	for _, n := range []string{"a", "b", "c"} {
		c.waits(n, "c a b")
	}
}

// CA-5: from another account, or over the Wi-Fi, it neither gets in nor leaves a trace.
func TestFromAnotherAccount(t *testing.T) {
	t.Parallel()
	c := newer(t, "a", "b")
	vs := c.choose("a", "b")
	c.foreign.Store(true)
	r := c.eq["a"].Link(context.Background(), vs, func(Step) {})
	if r[0].Phase != PhaseFailed || c.ve("a") != "a" || c.ve("b") != "b" || len(c.eq["b"].Notices()) != 0 {
		t.Errorf("%+v a=%s b=%s", r, c.ve("a"), c.ve("b"))
	}
	if d := c.eq["b"].Doc(); len(d.Peers) != 1 {
		t.Errorf("a trace was left: %+v", d.Peers)
	}
}

// CA-9: the one that fails does not drag the others down and says what to do.
func TestOneDoesNotAnswer(t *testing.T) {
	t.Parallel()
	c := newer(t, "a", "b", "c", "d")
	vs := c.choose("a", "b", "c", "d")
	c.eq["d"].stop()
	c.until("d stops listening", 5*time.Second, func() bool {
		x, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(c.eq["d"].n.Port))
		if err == nil {
			x.Close()
		}
		return err != nil
	})
	end := make(chan struct{})
	defer close(end)
	for _, n := range []string{"b", "c"} {
		go func() {
			for {
				select {
				case <-end:
					return
				case <-time.After(20 * time.Millisecond):
					for _, v := range c.eq[n].Notices() {
						c.eq[n].Answer(v.ID, true)
					}
				}
			}
		}()
	}
	r := c.eq["a"].Link(context.Background(), vs, func(Step) {})
	if r[0].Phase != PhaseDone || r[1].Phase != PhaseDone || r[2].Phase != PhaseFailed || !strings.Contains(r[2].Detail, "install it") {
		t.Errorf("%+v", r)
	}
	if ve := c.ve("a"); len(strings.Fields(ve)) != 3 || strings.Contains(ve, "d") {
		t.Errorf("a ve %s", ve)
	}
}

// CA-11
func TestWithoutTailscale(t *testing.T) {
	t.Parallel()
	c := newer(t, "a", "b")
	c.missing = network.NeedsLogin
	if vs, missing := c.eq["a"].Neighbours(context.Background()); missing != network.NeedsLogin || vs != nil {
		t.Errorf("%v %q", vs, missing)
	}
}

// CA-20: the machine that installed it is accepted without asking; another one, not.
func TestAccept(t *testing.T) {
	t.Parallel()
	c := newer(t, "a", "b", "c")
	c.eq["b"].stop()
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "installer"), []byte(c.eq["a"].Self()+"\n"), 0o600)
	c.eq["b"].n.Port = unusedPort(t)
	c.start("b", d)

	var phases []string
	ctx, cancelJob := context.WithCancel(context.Background())
	r := c.eq["c"].Link(ctx, c.choose("c", "b"), func(p Step) {
		phases = append(phases, p.Phase)
		if p.Phase == PhaseWaiting {
			if a := c.eq["b"].Notices(); len(a) != 1 || a[0].Kind != NoticeRequest {
				t.Errorf("%+v", a)
			}
			cancelJob()
		}
	})
	if r[0].Phase != PhaseFailed || !slices.Contains(phases, PhaseWaiting) || c.ve("b") != "b" || c.ve("c") != "c" {
		t.Errorf("%v %+v", phases, r)
	}
	c.until("the question is withdrawn", 5*time.Second, func() bool { return len(c.eq["b"].Notices()) == 0 })

	r = c.eq["a"].Link(context.Background(), c.choose("a", "b"), func(p Step) {
		if p.Phase == PhaseWaiting {
			t.Error("it asked about the machine that installed it")
		}
	})
	if r[0].Phase != PhaseDone {
		t.Fatalf("%+v", r)
	}
	// Already used: even if it ends up alone again, a person has to accept it.
	c.eq["a"].Remove(c.eq["b"].Self(), false)
	c.waits("b", "b")
	r = c.linkTo("a", "b")
	if r[0].Phase != PhaseDone {
		t.Fatalf("%+v", r)
	}
	c.waits("b", "a b")
	// Refused by the person.
	go func() {
		for len(c.eq["a"].Notices()) == 0 {
			time.Sleep(20 * time.Millisecond)
		}
		c.eq["a"].Answer(c.eq["a"].Notices()[0].ID, false)
	}()
	if r = c.eq["c"].Link(context.Background(), c.choose("c", "a"), func(Step) {}); r[0].Phase != PhaseFailed || !strings.Contains(r[0].Detail, "it was not accepted") {
		t.Errorf("%+v", r)
	}
}

func threeOf(t *testing.T) *homeDir {
	c := newer(t, "a", "b", "c")
	c.linkTo("a", "b", "c")
	for _, n := range []string{"a", "b", "c"} {
		c.until("the three together", 15*time.Second, func() bool { return len(strings.Fields(c.ve(n))) == 3 && c.ve(n) == c.ve("a") })
	}
	return c
}

// CA-14: b, switched off, finds out on coming back, and deletes the copies because it was asked
// to.
func TestUnlinkSwitchedOff(t *testing.T) {
	t.Parallel()
	c := threeOf(t)
	dir, kb := c.eq["b"].Dir, c.eq["b"].Self()
	c.eq["b"].stop()
	c.until("a sees b go down", 5*time.Second, func() bool { return !c.eq["a"].Situation(kb).Connected })
	c.eq["a"].Remove(kb, true)
	c.waits("c", "a c")
	c.start("b", dir)
	c.waits("b", "b")
	c.until("it deletes", 2*time.Second, c.eq["b"].deleted.Load)
	if a := c.eq["b"].Notices(); !slices.ContainsFunc(a, func(x Notice) bool { return x.Kind == NoticeUnlinked }) {
		t.Errorf("%+v", a)
	}
	if r := c.linkTo("a", "b"); r[0].Phase != PhaseDone {
		t.Fatalf("%+v", r)
	}
	c.waits("c", "a c b")
}

// CA-8: it disappears from all of them and accepts no more until linking from it.
func TestItWasNotMe(t *testing.T) {
	t.Parallel()
	c := newer(t, "a", "b", "c")
	c.linkTo("a", "c")
	c.linkTo("a", "b")
	c.waits("c", "a c b")
	c.waits("b", "a c b")
	c.eq["b"].WasNotMe(c.eq["b"].Notices()[0].Union)
	c.waits("b", "b")
	c.waits("a", "a c")
	c.waits("c", "a c")
	if vs := c.choose("a", "b"); vs[0].State != Closed {
		t.Errorf("%+v", vs)
	}
	if r := c.linkTo("a", "b"); r[0].Phase != PhaseFailed || !strings.Contains(r[0].Detail, "It wasn't me") {
		t.Errorf("%+v", r)
	}
	if r := c.linkTo("b", "a"); r[0].Phase != PhaseDone {
		t.Errorf("linking from it opens it again: %+v", r)
	}
	c.waits("c", c.ve("a"))
}

// CA-26: a leaves with the others switched off; on coming back they remove it and stay together.
func TestLeaveTheGroup(t *testing.T) {
	t.Parallel()
	c := threeOf(t)
	dirs := map[string]string{"b": c.eq["b"].Dir, "c": c.eq["c"].Dir}
	c.eq["b"].stop()
	c.eq["c"].stop()
	c.until("a sees them go down", 5*time.Second, func() bool {
		return !c.eq["a"].Situation(c.eq["b"].Self()).Connected && !c.eq["a"].Situation(c.eq["c"].Self()).Connected
	})
	c.eq["a"].Remove(c.eq["a"].Self(), false)
	c.waits("a", "a")
	c.start("b", dirs["b"])
	c.start("c", dirs["c"])
	c.until("b and c stay together without a", 25*time.Second, func() bool {
		return len(strings.Fields(c.ve("b"))) == 2 && len(strings.Fields(c.ve("c"))) == 2 && !strings.Contains(c.ve("b")+c.ve("c"), "a")
	})
	c.until("a no longer remembers them", 15*time.Second, func() bool {
		c.eq["a"].mu.Lock()
		defer c.eq["a"].mu.Unlock()
		return len(c.eq["a"].m.Farewells) == 0
	})
}

// 0004, R-18: freshly connected, and when going from one network to another, it does not look
// like another version.
func TestVersionOnConnecting(t *testing.T) {
	t.Parallel()
	c := threeOf(t)
	a, kb := c.eq["a"], c.eq["b"].Self()
	end, bad := make(chan struct{}), make(chan int)
	go func() {
		n := 0
		for {
			select {
			case <-end:
				bad <- n
				return
			default:
				if s := a.Situation(kb); s.Connected && s.Version != a.Version {
					n++
				}
			}
		}
	}()
	for range 5 {
		a.mu.Lock()
		x := a.controls[kb]
		a.mu.Unlock()
		if x != nil {
			x.e.Close()
		}
		time.Sleep(100 * time.Millisecond)
		c.until("it comes back", 10*time.Second, func() bool { return a.Situation(kb).Connected })
	}
	close(end)
	if n := <-bad; n > 0 {
		t.Errorf("it looks like another version %d times", n)
	}
}
