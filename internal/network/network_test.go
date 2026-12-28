package network

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const ms = time.Millisecond

func TestChoose(t *testing.T) {
	p := pending
	cases := []struct {
		what  string
		is    []Attempt
		now   time.Duration
		which int
		until time.Duration
	}{
		{"the validated Wi-Fi wins even if Tailscale arrived first", []Attempt{{Tailscale, 5 * ms, 9 * ms, false}, {Wifi, 80 * ms, 90 * ms, false}}, 90 * ms, 1, 0},
		{"Tailscale ready: the Wi-Fi gets 500 ms to open", []Attempt{{Tailscale, 20 * ms, 40 * ms, false}, {Wifi, p, p, false}}, 40 * ms, WaitUntil, 520 * ms},
		{"once they pass, Tailscale", []Attempt{{Tailscale, 20 * ms, 40 * ms, false}, {Wifi, p, p, false}}, 521 * ms, 0, 0},
		{"the Wi-Fi opened in time: up to 2 s for the key", []Attempt{{Tailscale, 20 * ms, 40 * ms, false}, {Wifi, 400 * ms, p, false}}, 600 * ms, WaitUntil, 2400 * ms},
		{"it did not check it in time", []Attempt{{Tailscale, 20 * ms, 40 * ms, false}, {Wifi, 400 * ms, p, false}}, 2401 * ms, 0, 0},
		{"the Wi-Fi rejected: Tailscale now", []Attempt{{Tailscale, 20 * ms, 40 * ms, false}, {Wifi, 30 * ms, p, true}}, 50 * ms, 0, 0},
		{"without Tailscale, the Wi-Fi is waited for", []Attempt{{Tailscale, p, p, true}, {Wifi, p, p, false}}, 3 * time.Second, WaitUntil, 0},
		{"the Wi-Fi fails and Tailscale is slow", []Attempt{{Tailscale, p, p, false}, {Wifi, p, p, true}}, time.Second, WaitUntil, 0},
		{"nothing", []Attempt{{Tailscale, p, p, true}, {Wifi, p, p, true}}, time.Second, None, 0},
	}
	for _, c := range cases {
		if which, until := Choose(c.is, c.now); which != c.which || until != c.until {
			t.Errorf("%s: %d until %s, expected %d until %s", c.what, which, until, c.which, c.until)
		}
	}
}

func listener(t *testing.T, dir string) string {
	t.Helper()
	l, err := net.Listen("tcp", dir)
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			defer c.Close()
		}
	}()
	return l.Addr().String()
}

// CA-3: it goes over the Wi-Fi; if that stops answering, over Tailscale; and back.
func TestDial(t *testing.T) {
	ownOnes([]string{"127.0.0.1"})
	defer ownOnes(nil)
	ts, wifi := listener(t, "127.0.0.1:0"), listener(t, "[::1]:0")
	fine := func(_ context.Context, c net.Conn) (net.Conn, error) { return c, nil }
	c, r, err := Dial(context.Background(), []string{ts, wifi}, fine)
	if err != nil || r != Wifi {
		t.Fatalf("%s %v", r, err)
	}
	c.Close()
	c, r, err = Dial(context.Background(), []string{ts, "[::1]:1"}, fine)
	if err != nil || r != Tailscale {
		t.Fatalf("%s %v", r, err)
	}
	c.Close()
	// A Wi-Fi that wakes up late still beats a Tailscale that already answers.
	takes := func(_ context.Context, c net.Conn) (net.Conn, error) {
		if c.RemoteAddr().String() == wifi {
			time.Sleep(200 * time.Millisecond)
		}
		return c, nil
	}
	if c, r, err = Dial(context.Background(), []string{ts, wifi}, takes); err != nil || r != Wifi {
		t.Fatalf("%s %v", r, err)
	}
	c.Close()
	// CA-4: at the local address there is another one with another key.
	impostor := func(_ context.Context, c net.Conn) (net.Conn, error) {
		if c.RemoteAddr().String() == wifi {
			return nil, errors.New("the key is not its own")
		}
		return c, nil
	}
	if _, r, err = Dial(context.Background(), []string{ts, wifi}, impostor); err != nil || r != Tailscale {
		t.Errorf("%s %v", r, err)
	}
	if _, _, err = Dial(context.Background(), []string{wifi}, impostor); err == nil || err.Error() != "the key is not its own" {
		t.Errorf("%v", err)
	}
}

// CA-12: the same range with another router is not the same Wi-Fi, and if unknown it is not
// said.
func TestSameNetwork(t *testing.T) {
	a := Local{Ranges: []string{"192.168.1.0/24"}, Router: normalizeMAC("0:1a:2:3:4:5")}
	for _, c := range []struct {
		b   Local
		yes bool
	}{
		{Local{Ranges: []string{"192.168.1.0/24"}, Router: "00:1a:02:03:04:05"}, true},
		{Local{Ranges: []string{"192.168.1.0/24"}, Router: "00:1a:02:03:04:99"}, false},
		{Local{Ranges: []string{"192.168.1.0/24"}}, false},
		{Local{Ranges: []string{"10.0.0.0/24"}, Router: "00:1a:02:03:04:05"}, false},
	} {
		if a.SameNetwork(c.b) != c.yes {
			t.Errorf("%+v", c.b)
		}
	}
	if (Local{Ranges: []string{"192.168.1.0/24"}}).SameNetwork(Local{Ranges: []string{"192.168.1.0/24"}}) {
		t.Error("without a router it cannot be stated")
	}
}

func TestInterfaces(t *testing.T) {
	for n, away := range map[string]bool{"docker0": true, "br-12ab": true, "veth9f1": true, "utun4": true, "tailscale0": true, "en0": false,
		"wlp2s0": false, "enp3s0": false, "bridge100": true, "apple": false, "lo0": true} {
		if ofOtherUse(n) != away {
			t.Errorf("%s: %v", n, !away)
		}
	}
}

func fake(t *testing.T, state, who string) {
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "s"), []byte(state), 0o600)
	os.WriteFile(filepath.Join(d, "w"), []byte(who), 0o600)
	p := filepath.Join(d, "tailscale")
	os.WriteFile(p, []byte("#!/bin/sh\ncase $1 in status) cat "+d+"/s;; whois) cat "+d+"/w;; esac\n"), 0o755)
	t.Setenv(envTailscale, p)
	t.Cleanup(func() { ownOnes(nil) })
}

func TestMyAccount(t *testing.T) {
	fake(t, `{"BackendState":"Running","Self":{"ID":"me","DNSName":"mac.x.ts.net.","OS":"macOS","UserID":1,"TailscaleIPs":["100.1.1.1"]},"Peer":{
		"a":{"ID":"a","DNSName":"desk.x.ts.net.","OS":"linux","UserID":1,"TailscaleIPs":["100.1.1.2"],"Online":true},
		"b":{"ID":"b","DNSName":"other.x.ts.net.","OS":"linux","UserID":2,"TailscaleIPs":["100.1.1.3"]},
		"c":{"ID":"c","DNSName":"server.x.ts.net.","OS":"linux","UserID":1,"Tags":["tag:srv"],"TailscaleIPs":["100.1.1.4"]},
		"d":{"ID":"d","DNSName":"iphone.x.ts.net.","OS":"iOS","UserID":1,"TailscaleIPs":["100.1.1.5"]}}}`,
		`{"Node":{"StableID":"a","Name":"desk.x.ts.net.","User":1},"UserProfile":{"ID":1}}`)
	c := MyAccount(context.Background())
	if c.Missing != "" || c.Self.Name != "mac" || len(c.Peers) != 1 || c.Peers[0].Name != "desk" || !c.Peers[0].OnlineState {
		t.Errorf("%+v", c)
	}
	if n, err := Who(context.Background(), "100.1.1.2:9"); err != nil || n.ID != "a" || n.Name != "desk" {
		t.Errorf("%+v %v", n, err)
	}
	for state, missing := range map[string]string{"NeedsLogin": NeedsLogin, "NeedsMachineAuth": NeedsApproval, "Stopped": NeedsStart} {
		fake(t, `{"BackendState":"`+state+`"}`, ``)
		if c := MyAccount(context.Background()); c.Missing != missing {
			t.Errorf("%s: %+v", state, c)
		}
	}
	t.Setenv(envTailscale, "/not/there")
	if c := MyAccount(context.Background()); c.Missing == "" {
		t.Errorf("%+v", c)
	}
}

func TestWhoRejects(t *testing.T) {
	self := `{"BackendState":"Running","Self":{"ID":"me","UserID":1,"TailscaleIPs":["100.1.1.1"]}}`
	for _, w := range []string{
		`{"Node":{"StableID":"a","User":2},"UserProfile":{"ID":2}}`,
		`{"Node":{"StableID":"a","Tags":["tag:x"]},"UserProfile":{"ID":1}}`,
		`{"Node":{"StableID":"a"},"UserProfile":{}}`, `not json`} {
		fake(t, self, w)
		if n, err := Who(context.Background(), "100.1.1.2:9"); err == nil {
			t.Errorf("%s → %+v", w, n)
		}
	}
}

func TestOfTailscale(t *testing.T) {
	for d, want := range map[string]bool{"100.89.1.2:7879": true, "[fd7a:115c:a1e0::1]:7879": true, "192.168.1.10:7879": false, "mac.local:7879": false, "100.20.1.1:1": false} {
		if OfTailscale(d) != want {
			t.Errorf("%s: %v", d, !want)
		}
	}
	if l := (Local{Ranges: []string{"192.168.1.0/24"}}); !l.InLocalRange("192.168.1.13:41641") || l.InLocalRange("37.1.2.3:4") {
		t.Error("InLocalRange")
	}
}

func TestHereLocal(t *testing.T) {
	l := HereLocal(7879)
	t.Logf("%+v", l)
	for _, d := range l.Addresses {
		if OfTailscale(d) {
			t.Errorf("%s is from Tailscale", d)
		}
	}
}
