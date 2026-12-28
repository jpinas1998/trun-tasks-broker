package link

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"trun/internal/channel"
	"trun/internal/group"
	"trun/internal/network"
)

func pair(t *testing.T) *homeDir {
	c := newer(t, "a", "b")
	if r := c.linkTo("a", "b"); r[0].Phase != PhaseDone {
		t.Fatalf("%+v", r)
	}
	c.waits("b", "a b")
	return c
}

func (c *homeDir) drops(n, seenOne string) {
	c.t.Helper()
	k := c.eq[n].Self()
	c.eq[n].stop()
	c.until(seenOne+" sees go down: "+n, 5*time.Second, func() bool { return !c.eq[seenOne].Situation(k).Connected })
}

func (c *homeDir) dir(n string) []string {
	return []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(c.eq[n].n.Port))}
}

// impersonates stops n's manager and speaks with its key by hand, like a modified program.
func (c *homeDir) impersonates(n, with string) (*channel.Conn, *channel.Identity) {
	c.t.Helper()
	c.drops(n, with)
	id, err := channel.Identify(filepath.Join(c.eq[n].Dir, "key"))
	if err != nil {
		c.t.Fatal(err)
	}
	e, err := id.Dial(context.Background(), c.dir(with), c.eq[with].Self())
	if err != nil {
		c.t.Fatal(err)
	}
	e.Send(Header{Kind: controlKind})
	e.Send(Message{T: "heartbeat", N: 1, Version: "1"})
	c.until("it joins", 5*time.Second, func() bool { return c.eq[with].Situation(c.eq[n].Self()).Connected })
	return e, id
}

// R-17: for one that is unlinked it is not enough to say that it is still in.
func TestUnlinkedDoesNotComeBack(t *testing.T) {
	t.Parallel()
	c := pair(t)
	a, kb := c.eq["a"], c.eq["b"].Self()
	e, _ := c.impersonates("b", "a")
	a.Remove(kb, false)
	for m := (Message{}); m.T != "removal"; {
		if err := e.Receive(&m, 5*time.Second); err != nil {
			t.Fatal(err)
		}
	}
	d := a.Doc()
	d.Peers[kb].Joined = d.Peers[kb].Removal + 1
	d.Unions["x/0"] = &group.Union{ID: "x", From: a.Self(), A: kb, JoinFrom: d.Peers[a.Self()].Joined, JoinTo: d.Peers[kb].Joined}
	e.Send(Message{T: "group", Doc: d})
	time.Sleep(700 * time.Millisecond)
	if ve := c.ve("a"); ve != "a" {
		t.Errorf("a ve [%s]", ve)
	}
}

// CA-14 and CA-22: what was open is cut off, and what it asks for afterwards is not served.
func TestRemovalCutsWhatIsOpen(t *testing.T) {
	t.Parallel()
	c := pair(t)
	a, kb := c.eq["a"], c.eq["b"].Self()
	var served atomic.Int64
	a.Serve = func(e *channel.Conn, _ Header) { served.Add(1); _, _ = io.Copy(e, e); e.Close() }
	one := make([]byte, 1)
	_, id := c.impersonates("b", "a")
	open := func() *channel.Conn {
		e, err := id.Dial(context.Background(), c.dir("a"), a.Self())
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	e, late := open(), open() // the second one says hello before the removal and asks afterwards
	e.Send(Header{Kind: "job"})
	e.Write([]byte("0"))
	if _, err := io.ReadFull(e, one); err != nil {
		t.Fatal(err)
	}
	a.Remove(kb, false)
	e.SetDeadline(time.Now().Add(2 * time.Second))
	e.Write([]byte("x"))
	if _, err := io.ReadFull(e, one); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("the open job is still there: %v", err)
	}
	late.Send(Header{Kind: "job"})
	var m Message // if a had not finished the hello, it answers that it no longer belongs
	if err := late.Receive(&m, 2*time.Second); err == nil && m.T != "removal" || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("the connection that had already said hello is still there: %+v %v", m, err)
	}
	if n := served.Load(); n != 1 {
		t.Errorf("%d were served", n)
	}
}

// R-16: a leaves while b is asleep with the connection open: it finds out on coming back.
func TestLeaveWithTheOtherAsleep(t *testing.T) {
	t.Parallel()
	c := pair(t)
	a, dir := c.eq["a"], c.eq["b"].Dir
	e, _ := c.impersonates("b", "a") // connected, but it no longer answers
	a.Remove(a.Self(), false)
	time.Sleep(300 * time.Millisecond)
	e.Close()
	c.start("b", dir)
	c.waits("b", "b")
}

// R-28: a did not find out that b was expelled. It can be linked again from a.
func TestRelinkWithoutKnowing(t *testing.T) {
	t.Parallel()
	c := threeOf(t)
	dirA := c.eq["a"].Dir
	c.drops("a", "c")
	c.eq["c"].Remove(c.eq["b"].Self(), false)
	c.waits("b", "b")
	c.eq["c"].stop()
	c.eq["c"].away.Store(true)
	c.start("a", dirA)
	c.until("a finds out", 10*time.Second, func() bool { return c.eq["a"].Situation(c.eq["b"].Self()).Guest })
	if vs := c.choose("a", "b"); !vs[0].Linkable() {
		t.Fatalf("%+v", vs)
	}
	if r := c.linkTo("a", "b"); r[0].Phase != PhaseDone {
		t.Fatalf("%+v", r)
	}
	if len(strings.Fields(c.ve("b"))) != 3 {
		t.Errorf("b ve [%s]", c.ve("b"))
	}
}

// R-9: if what is about to join is no longer what was shown, it is not linked.
func TestOthersDoNotGetIn(t *testing.T) {
	t.Parallel()
	c := newer(t, "a", "b", "c")
	vs := c.choose("a", "b")
	c.linkTo("b", "c")
	go func() {
		for len(c.eq["b"].Notices()) == 0 {
			time.Sleep(20 * time.Millisecond)
		}
		c.eq["b"].Answer(c.eq["b"].Notices()[0].ID, true)
	}()
	r := c.eq["a"].Link(context.Background(), vs, func(Step) {})
	if r[0].Phase != PhaseFailed || !strings.Contains(r[0].Detail, "look at the list again") || c.ve("a") != "a" || len(strings.Fields(c.ve("b"))) != 2 {
		t.Errorf("%+v; a ve [%s], b ve [%s]", r, c.ve("a"), c.ve("b"))
	}
}

// R-19: with Tailscale stopped on both, neither forgets how to reach the other through it.
func TestTailscaleStoppedOnBoth(t *testing.T) {
	t.Parallel()
	c := pair(t)
	c.missing = network.NeedsStart
	for _, x := range [][2]string{{"a", "b"}, {"b", "a"}} {
		c.eq[x[0]].lookNetwork(true)
	}
	time.Sleep(300 * time.Millisecond)
	for _, x := range [][2]string{{"a", "b"}, {"b", "a"}} {
		if ds := c.eq[x[0]].Doc().Peers[c.eq[x[1]].Self()].Card.V.Addresses; !slices.ContainsFunc(ds, network.OfTailscale) {
			t.Errorf("%s only knows %v now", x[0], ds)
		}
	}
}

// CA-27: the changed settings a machine already brought also reach the one that was off, and the
// machines do not swap them for ever.
func TestSettingsItBrought(t *testing.T) {
	t.Parallel()
	c := oddNew(t, "a", "a", "b", "c", "d")
	c.linkTo("a", "b")
	c.linkTo("c", "d")
	c.waits("d", "c d")
	dir := c.eq["d"].Dir
	c.drops("d", "c")
	c.linkTo("a", "c")
	c.start("d", dir)
	c.until("all with those of a", 10*time.Second, func() bool {
		return !slices.ContainsFunc([]string{"a", "b", "c", "d"}, func(n string) bool { return c.eq[n].Doc().Settings["cpu"].V != "[60,50]" })
	})
	time.Sleep(500 * time.Millisecond)
	var n atomic.Int64
	c.eq["a"].mu.Lock()
	c.eq["a"].OnChange = func() { n.Add(1) }
	c.eq["a"].mu.Unlock()
	time.Sleep(1500 * time.Millisecond)
	if n.Load() > 0 {
		t.Errorf("%d changes without anybody touching anything", n.Load())
	}
}

// R-28: b expels the one that introduced it to c before c met it. b says so, and on linking it
// again c stops accepting the expelled one.
func TestWithoutIntroduction(t *testing.T) {
	t.Parallel()
	c := newer(t, "a", "b", "c")
	c.linkTo("a", "c")
	c.waits("c", "a c")
	dir, kc := c.eq["c"].Dir, c.eq["c"].Self()
	c.drops("c", "a")
	c.linkTo("a", "b")
	c.waits("b", "a c b")
	c.eq["b"].Remove(c.eq["a"].Self(), false)
	c.waits("a", "a")
	c.eq["a"].stop()
	c.start("c", dir)
	c.until("b notices", 40*time.Second, func() bool { return c.eq["b"].Situation(kc).Guest })
	if r := c.linkTo("b", "c"); r[0].Phase != PhaseDone {
		t.Fatalf("%+v", r)
	}
	c.waits("c", c.ve("b"))
	if c.eq["c"].recognizes(c.eq["a"].Self()) != channel.OfRemoval || c.eq["b"].Situation(kc).Guest {
		t.Error("c still accepts the one thrown out")
	}
}

// The one that leaves tells what it knows: b and c, which did not know each other, stay
// together.
func TestLeaveWhileIntroducing(t *testing.T) {
	t.Parallel()
	c := newer(t, "a", "b", "c")
	c.linkTo("a", "c")
	c.waits("c", "a c")
	dir := c.eq["c"].Dir
	c.drops("c", "a")
	c.linkTo("a", "b")
	c.waits("b", "a c b")
	c.eq["a"].Remove(c.eq["a"].Self(), false)
	c.waits("b", "c b")
	if av := c.eq["b"].Notices(); len(av) != 1 || av[0].Who != "a" { // the one that linked it is no longer there
		t.Errorf("%+v", av)
	}
	c.start("c", dir)
	c.waits("c", "c b")
}

func TestLostGroup(t *testing.T) {
	t.Parallel()
	c := pair(t)
	dir := c.eq["b"].Dir
	c.drops("b", "a")
	os.WriteFile(filepath.Join(dir, "group.json"), []byte("{broken"), 0o600)
	c.start("b", dir)
	if r := c.linkTo("a", "b"); r[0].Phase != PhaseDone {
		t.Fatalf("%+v", r)
	}
	c.waits("b", "a b")
	if _, err := os.Stat(filepath.Join(dir, "group.broken.json")); err != nil {
		t.Error(err)
	}
	// A disk failure is not the same: it does not start from scratch.
	c.drops("b", "a")
	os.Remove(filepath.Join(dir, "group.json"))
	os.Mkdir(filepath.Join(dir, "group.json"), 0o700)
	if err := (&Manager{Dir: dir, Name: "b", Log: func(string, ...any) {}}).Prepare(context.Background(), 1, nil, nil); err == nil {
		t.Error("it starts on its own even if it cannot read its group")
	}
}

// CA-25: a removal from before linking again does not expel the one that came back.
func TestOldRemoval(t *testing.T) {
	t.Parallel()
	c := pair(t)
	b := c.eq["b"]
	c.eq["a"].Remove(b.Self(), false)
	c.waits("b", "b")
	oldOne := group.Rejection{Reason: group.Unlinked, Removal: b.Doc().Peers[b.Self()].Removal}
	c.linkTo("a", "b")
	c.waits("b", "a b")
	e, _ := c.impersonates("a", "b")
	e.Send(Message{T: "removal", Rejection: &oldOne})
	time.Sleep(500 * time.Millisecond)
	if c.ve("b") != "a b" {
		t.Errorf("b ve [%s]", c.ve("b"))
	}
	if b.deleted.Load() { // CA-22: only if it was ticked
		t.Error("it deleted the copies without being asked")
	}
}

// CA-9: if the other one goes down halfway through the union, nothing is left half done.
func TestCutOffHalfway(t *testing.T) {
	t.Parallel()
	c := newer(t, "a", "b")
	vs := c.choose("a", "b")
	dir, doc, name := c.eq["b"].Dir, c.eq["b"].introduceItself(), c.eq["b"].Self()
	c.eq["b"].stop()
	id, _ := channel.Identify(filepath.Join(dir, "key"))
	s := &channel.Server{ID: id, Recognizes: func(string) channel.Treatment { return channel.Unknown }, Who: c.eq["b"].Who,
		Serve: func(e *channel.Conn) {
			var m Message
			for e.Receive(&m, time.Second) == nil && m.T != "joined" {
				if m.T == "join" {
					e.Send(Message{T: "accept", Present: doc})
				}
			}
			e.Close()
		}}
	defer s.Listen(nil)
	c.until("it takes its place", 5*time.Second, func() bool { return s.Listen(c.dir("b")) == nil })
	if r := c.eq["a"].Link(context.Background(), vs, func(Step) {}); r[0].Phase != PhaseFailed || c.ve("a") != "a" {
		t.Errorf("%+v; a sees [%s] (b is %s)", r, c.ve("a"), name)
	}
}

// CA-20: after five minutes it stops waiting for it to be accepted.
func TestNobodyAccepts(t *testing.T) {
	t.Parallel()
	c := newer(t, "a", "b")
	if c.eq["b"].Deadline != 5*time.Minute {
		t.Errorf("it waits for %s", c.eq["b"].Deadline)
	}
	c.eq["b"].Deadline = 300 * time.Millisecond
	r := c.eq["a"].Link(context.Background(), c.choose("a", "b"), func(Step) {})
	if r[0].Phase != PhaseFailed || len(c.eq["b"].Notices()) != 0 || c.ve("a") != "a" {
		t.Errorf("%+v", r)
	}
}

// R-22 and CA-12: a only reaches b over Tailscale; b dials over the Wi-Fi and that one is used.
func TestTheOtherOneDials(t *testing.T) {
	t.Parallel()
	c := pair(t)
	a, b := c.eq["a"], c.eq["b"]
	l := b.Local
	b.mu.Lock()
	b.Local = func(p int) network.Local {
		r := l(p)
		r.Addresses = []string{"[::1]:1"}
		return r
	}
	b.mu.Unlock()
	b.lookNetwork(true)
	c.until("a knows the new one", 5*time.Second, func() bool {
		return slices.Contains(a.Doc().Peers[b.Self()].Card.V.Addresses, "[::1]:1")
	})
	c.until("control over the Wi-Fi", 5*time.Second, func() bool { return a.Situation(b.Self()).Network == network.Wifi })
	seenOne := make(chan string, 1)
	b.Serve = func(e *channel.Conn, h Header) { seenOne <- e.Network + " " + h.Kind; e.Close() }
	e, err := a.Open(context.Background(), b.Self(), Header{Kind: "copy"})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if v := <-seenOne; e.Network != network.Wifi || v != network.Wifi+" copy" {
		t.Errorf("over %s; there, %s", e.Network, v)
	}
}

// R-9 and CA-27: when several are ticked, the settings that stay are the ones that were
// announced, whoever accepts first, and so is the order.
func TestSeveralAtOnce(t *testing.T) {
	t.Parallel()
	for _, first := range []string{"b", "c", "d"} {
		t.Run("accepts before "+first, func(t *testing.T) {
			t.Parallel()
			c := oddNew(t, "c", "a", "b", "c", "d")
			vs := c.choose("a", "b", "c", "d")
			p := c.eq["a"].Previous(vs)
			if p.SettingsOf != "c" {
				t.Errorf("it says they will be those of %s", p.SettingsOf)
			}
			end := make(chan []Step)
			go func() { end <- c.eq["a"].Link(context.Background(), vs, func(Step) {}) }()
			accepts := func(n string) {
				c.until(n+" asks", 5*time.Second, func() bool { return len(c.eq[n].Notices()) > 0 })
				c.eq[n].Answer(c.eq[n].Notices()[0].ID, true)
			}
			accepts(first)
			c.until("the first one joins", 5*time.Second, func() bool { return len(strings.Fields(c.ve("a"))) == 2 })
			for _, n := range []string{"d", "c", "b"} {
				if n != first {
					accepts(n)
				}
			}
			<-end
			for _, n := range []string{"a", "b", "c", "d"} {
				c.waits(n, strings.Join(p.Peers, " "))
				if v := c.eq[n].Doc().Settings["cpu"].V; v != "[60,50]" {
					t.Errorf("%s has %s", n, v)
				}
			}
		})
	}
}

// R-9: two that are already a group: accepting on one is enough.
func TestTwoAlreadyTogether(t *testing.T) {
	t.Parallel()
	c := newer(t, "a", "b", "d")
	c.linkTo("b", "d")
	c.waits("d", "b d")
	c.eq["d"].DismissNotice(c.eq["d"].Notices()[0].ID)
	go func() {
		for len(c.eq["b"].Notices()) == 0 || len(c.eq["d"].Notices()) == 0 {
			time.Sleep(20 * time.Millisecond)
		}
		c.eq["b"].Answer(c.eq["b"].Notices()[0].ID, true)
	}()
	r := c.eq["a"].Link(context.Background(), c.choose("a", "b", "d"), func(Step) {})
	if r[0].Phase != PhaseDone || r[1].Phase != PhaseDone {
		t.Fatalf("%+v", r)
	}
	c.until("the question is withdrawn", 5*time.Second, func() bool {
		return !slices.ContainsFunc(c.eq["d"].Notices(), func(x Notice) bool { return x.Kind == NoticeRequest })
	})
}

// CA-8 and CA-27: whoever undoes a link goes back to its settings, and if they were the factory
// ones they do not count as its own when linking again.
func TestUndoGivesBackTheSettings(t *testing.T) {
	t.Parallel()
	c := oddNew(t, "a", "a", "b")
	cpu := func(n string) string { return c.eq[n].Doc().Settings["cpu"].V }
	hisOnes := cpu("b")
	c.linkTo("a", "b")
	c.until("b with those of a", 5*time.Second, func() bool { return cpu("b") == "[60,50]" })
	c.eq["b"].WasNotMe(c.eq["b"].Notices()[0].Union)
	c.waits("a", "a")
	if cpu("b") != hisOnes || cpu("a") != "[60,50]" {
		t.Errorf("b=%s a=%s", cpu("b"), cpu("a"))
	}
	c.eq["a"].stop() // an attempt that fails does not open it again
	c.eq["b"].Link(context.Background(), []Neighbour{{ID: "id-a", Name: "a", peerNode: network.PeerNode{OnlineState: true, IPs: []string{"127.0.0.1"}, Port: 1}}}, func(Step) {})
	if !c.eq["b"].introduceItself().Closed {
		t.Error("a failed attempt opened it again")
	}
	c.start("a", c.eq["a"].Dir)
	if r := c.linkTo("b", "a"); r[0].Phase != PhaseDone {
		t.Fatalf("%+v", r)
	}
	if cpu("b") != "[60,50]" || c.eq["b"].introduceItself().Closed {
		t.Errorf("%s are left", cpu("b"))
	}
}

// On changing network it tries again now, without waiting for the next attempt.
func TestTryAgain(t *testing.T) { // R-21
	t.Parallel()
	c := pair(t)
	a, kb := c.eq["a"], c.eq["b"].Self()
	dir := c.eq["b"].Dir
	c.drops("b", "a")
	time.Sleep(4 * time.Second) // the wait between attempts is already long
	c.start("b", dir)
	a.mu.Lock()
	warn(a.chases[kb])
	a.mu.Unlock()
	c.until("it comes back", 3*time.Second, func() bool { return a.Situation(kb).Connected })
}
