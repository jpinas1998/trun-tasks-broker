package red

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

func TestElegir(t *testing.T) {
	p := pendiente
	casos := []struct {
		what  string
		is    []Attempt
		now   time.Duration
		cual  int
		until time.Duration
	}{
		{"la wifi validada gana aunque Tailscale llegara antes", []Attempt{{Tailscale, 5 * ms, 9 * ms, false}, {Wifi, 80 * ms, 90 * ms, false}}, 90 * ms, 1, 0},
		{"Tailscale lista: se da 500 ms a la wifi para abrir", []Attempt{{Tailscale, 20 * ms, 40 * ms, false}, {Wifi, p, p, false}}, 40 * ms, WaitUntil, 520 * ms},
		{"pasados, Tailscale", []Attempt{{Tailscale, 20 * ms, 40 * ms, false}, {Wifi, p, p, false}}, 521 * ms, 0, 0},
		{"la wifi abrió a tiempo: hasta 2 s para la clave", []Attempt{{Tailscale, 20 * ms, 40 * ms, false}, {Wifi, 400 * ms, p, false}}, 600 * ms, WaitUntil, 2400 * ms},
		{"no la comprobó a tiempo", []Attempt{{Tailscale, 20 * ms, 40 * ms, false}, {Wifi, 400 * ms, p, false}}, 2401 * ms, 0, 0},
		{"la wifi rechazada: Tailscale ya", []Attempt{{Tailscale, 20 * ms, 40 * ms, false}, {Wifi, 30 * ms, p, true}}, 50 * ms, 0, 0},
		{"sin Tailscale, se espera a la wifi", []Attempt{{Tailscale, p, p, true}, {Wifi, p, p, false}}, 3 * time.Second, WaitUntil, 0},
		{"la wifi falla y Tailscale va lenta", []Attempt{{Tailscale, p, p, false}, {Wifi, p, p, true}}, time.Second, WaitUntil, 0},
		{"nada", []Attempt{{Tailscale, p, p, true}, {Wifi, p, p, true}}, time.Second, None, 0},
	}
	for _, c := range casos {
		if cual, until := Choose(c.is, c.now); cual != c.cual || until != c.until {
			t.Errorf("%s: %d hasta %s, esperado %d hasta %s", c.what, cual, until, c.cual, c.until)
		}
	}
}

func escucha(t *testing.T, dir string) string {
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

// CA-3: se va por la wifi; si deja de responder, por Tailscale; y vuelve.
func TestMarcar(t *testing.T) {
	propias([]string{"127.0.0.1"})
	defer propias(nil)
	ts, wifi := escucha(t, "127.0.0.1:0"), escucha(t, "[::1]:0")
	bien := func(_ context.Context, c net.Conn) (net.Conn, error) { return c, nil }
	c, r, err := MarkIt(context.Background(), []string{ts, wifi}, bien)
	if err != nil || r != Wifi {
		t.Fatalf("%s %v", r, err)
	}
	c.Close()
	c, r, err = MarkIt(context.Background(), []string{ts, "[::1]:1"}, bien)
	if err != nil || r != Tailscale {
		t.Fatalf("%s %v", r, err)
	}
	c.Close()
	// Una wifi que se despierta tarde gana igual a un Tailscale que ya contesta.
	tarda := func(_ context.Context, c net.Conn) (net.Conn, error) {
		if c.RemoteAddr().String() == wifi {
			time.Sleep(200 * time.Millisecond)
		}
		return c, nil
	}
	if c, r, err = MarkIt(context.Background(), []string{ts, wifi}, tarda); err != nil || r != Wifi {
		t.Fatalf("%s %v", r, err)
	}
	c.Close()
	// CA-4: en la dirección local hay otro con otra clave.
	impostor := func(_ context.Context, c net.Conn) (net.Conn, error) {
		if c.RemoteAddr().String() == wifi {
			return nil, errors.New("la clave no es la suya")
		}
		return c, nil
	}
	if _, r, err = MarkIt(context.Background(), []string{ts, wifi}, impostor); err != nil || r != Tailscale {
		t.Errorf("%s %v", r, err)
	}
	if _, _, err = MarkIt(context.Background(), []string{wifi}, impostor); err == nil || err.Error() != "la clave no es la suya" {
		t.Errorf("%v", err)
	}
}

// CA-12: el mismo rango con otro router no es la misma wifi, y si no se sabe no se dice.
func TestMismaRed(t *testing.T) {
	a := Local{Ranges: []string{"192.168.1.0/24"}, Router: normalizarMAC("0:1a:2:3:4:5")}
	for _, c := range []struct {
		b  Local
		si bool
	}{
		{Local{Ranges: []string{"192.168.1.0/24"}, Router: "00:1a:02:03:04:05"}, true},
		{Local{Ranges: []string{"192.168.1.0/24"}, Router: "00:1a:02:03:04:99"}, false},
		{Local{Ranges: []string{"192.168.1.0/24"}}, false},
		{Local{Ranges: []string{"10.0.0.0/24"}, Router: "00:1a:02:03:04:05"}, false},
	} {
		if a.SameNetwork(c.b) != c.si {
			t.Errorf("%+v", c.b)
		}
	}
	if (Local{Ranges: []string{"192.168.1.0/24"}}).SameNetwork(Local{Ranges: []string{"192.168.1.0/24"}}) {
		t.Error("sin router no se puede afirmar")
	}
}

func TestInterfaces(t *testing.T) {
	for n, fuera := range map[string]bool{"docker0": true, "br-12ab": true, "veth9f1": true, "utun4": true, "tailscale0": true, "en0": false,
		"wlp2s0": false, "enp3s0": false, "bridge100": true, "apple": false, "lo0": true} {
		if deOtroUso(n) != fuera {
			t.Errorf("%s: %v", n, !fuera)
		}
	}
}

func falso(t *testing.T, estado, quien string) {
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "s"), []byte(estado), 0o600)
	os.WriteFile(filepath.Join(d, "w"), []byte(quien), 0o600)
	p := filepath.Join(d, "tailscale")
	os.WriteFile(p, []byte("#!/bin/sh\ncase $1 in status) cat "+d+"/s;; whois) cat "+d+"/w;; esac\n"), 0o755)
	t.Setenv(envTailscale, p)
	t.Cleanup(func() { propias(nil) })
}

func TestMiCuenta(t *testing.T) {
	falso(t, `{"BackendState":"Running","Self":{"ID":"yo","DNSName":"mac.x.ts.net.","OS":"macOS","UserID":1,"TailscaleIPs":["100.1.1.1"]},"Peer":{
		"a":{"ID":"a","DNSName":"mesa.x.ts.net.","OS":"linux","UserID":1,"TailscaleIPs":["100.1.1.2"],"Online":true},
		"b":{"ID":"b","DNSName":"otro.x.ts.net.","OS":"linux","UserID":2,"TailscaleIPs":["100.1.1.3"]},
		"c":{"ID":"c","DNSName":"servidor.x.ts.net.","OS":"linux","UserID":1,"Tags":["tag:srv"],"TailscaleIPs":["100.1.1.4"]},
		"d":{"ID":"d","DNSName":"iphone.x.ts.net.","OS":"iOS","UserID":1,"TailscaleIPs":["100.1.1.5"]}}}`,
		`{"Node":{"StableID":"a","Name":"mesa.x.ts.net.","User":1},"UserProfile":{"ID":1}}`)
	c := MyAccount(context.Background())
	if c.Missing != "" || c.Yo.Name != "mac" || len(c.Peers) != 1 || c.Peers[0].Name != "mesa" || !c.Peers[0].OnlineState {
		t.Errorf("%+v", c)
	}
	if n, err := Who(context.Background(), "100.1.1.2:9"); err != nil || n.ID != "a" || n.Name != "mesa" {
		t.Errorf("%+v %v", n, err)
	}
	for estado, missing := range map[string]string{"NeedsLogin": NeedsLogin, "NeedsMachineAuth": NeedsApproval, "Stopped": NeedsStart} {
		falso(t, `{"BackendState":"`+estado+`"}`, ``)
		if c := MyAccount(context.Background()); c.Missing != missing {
			t.Errorf("%s: %+v", estado, c)
		}
	}
	t.Setenv(envTailscale, "/no/existe")
	if c := MyAccount(context.Background()); c.Missing == "" {
		t.Errorf("%+v", c)
	}
}

func TestQuienRechaza(t *testing.T) {
	yo := `{"BackendState":"Running","Self":{"ID":"yo","UserID":1,"TailscaleIPs":["100.1.1.1"]}}`
	for _, w := range []string{
		`{"Node":{"StableID":"a","User":2},"UserProfile":{"ID":2}}`,
		`{"Node":{"StableID":"a","Tags":["tag:x"]},"UserProfile":{"ID":1}}`,
		`{"Node":{"StableID":"a"},"UserProfile":{}}`, `no es json`} {
		falso(t, yo, w)
		if n, err := Who(context.Background(), "100.1.1.2:9"); err == nil {
			t.Errorf("%s → %+v", w, n)
		}
	}
}

func TestDeTailscale(t *testing.T) {
	for d, si := range map[string]bool{"100.89.1.2:7879": true, "[fd7a:115c:a1e0::1]:7879": true, "192.168.1.10:7879": false, "mac.local:7879": false, "100.20.1.1:1": false} {
		if OfTailscale(d) != si {
			t.Errorf("%s: %v", d, !si)
		}
	}
	if l := (Local{Ranges: []string{"192.168.1.0/24"}}); !l.InLocalRange("192.168.1.13:41641") || l.InLocalRange("37.1.2.3:4") {
		t.Error("EnRangoLocal")
	}
}

func TestAquiLocal(t *testing.T) {
	l := HereLocal(7879)
	t.Logf("%+v", l)
	for _, d := range l.Addresses {
		if OfTailscale(d) {
			t.Errorf("%s es de Tailscale", d)
		}
	}
}
