package channel

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"trun/internal/network"
)

func identity(t *testing.T) *Identity {
	t.Helper()
	id, err := Identify(filepath.Join(t.TempDir(), "key"))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

type bench struct {
	s      *Server
	dir    string
	arrive chan *Conn
}

// open starts a server. Tailscale is 127.0.0.1 and the Wi-Fi, [::1].
func open(t *testing.T, treatments map[string]Treatment, who error) bench {
	t.Helper()
	ts := filepath.Join(t.TempDir(), "tailscale")
	os.WriteFile(ts, []byte(`#!/bin/sh
echo '{"BackendState":"Running","Self":{"ID":"yo","UserID":1,"TailscaleIPs":["127.0.0.1"]}}'`), 0o755)
	t.Setenv("TRUN_TAILSCALE", ts)
	network.MyAccount(context.Background())
	b := bench{arrive: make(chan *Conn, 4)}
	b.s = &Server{ID: identity(t), Recognizes: func(k string) Treatment { return treatments[k] }, Serve: func(e *Conn) { b.arrive <- e },
		Who: func(context.Context, string) (network.PeerNode, error) {
			return network.PeerNode{ID: "n", Name: "mesa"}, who
		},
		Install: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "script") })}
	l, err := net.Listen("tcp", ":0") // both networks, as with linked machines
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go b.s.accept(l)
	_, b.dir, _ = net.SplitHostPort(l.Addr().String())
	return b
}

func (b bench) ts() string   { return "127.0.0.1:" + b.dir }
func (b bench) wifi() string { return "[::1]:" + b.dir }

func TestIdentity(t *testing.T) {
	r := filepath.Join(t.TempDir(), "x", "key")
	a, err := Identify(r)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Identify(r)
	if err != nil || a.Key != b.Key || len(a.Key) != 43 {
		t.Errorf("%v %v %v", a.Key, b, err)
	}
	if st, _ := os.Stat(r); st.Mode().Perm() != 0o600 {
		t.Errorf("permissions %v", st.Mode())
	}
}

// RNF-18: a machine that still has a version that spoke Spanish is understood, and understands.
func TestOldMachine(t *testing.T) {
	self := identity(t)
	b := open(t, map[string]Treatment{self.Key: Member}, nil)
	type msg struct {
		T     string `json:"t"`
		State string `json:"state"`
	}
	raw := func(c *tls.Conn, want string) {
		t.Helper()
		if n := c.ConnectionState().NegotiatedProtocol; n != oldProtocol {
			t.Fatalf("they speak %q", n)
		}
		if _, err := io.WriteString(c, `{"t":"latido","estado":"en_cola"}`+"\n"); err != nil {
			t.Fatal(err)
		}
		l, err := bufio.NewReader(c).ReadString('\n')
		if err != nil || l != want+"\n" {
			t.Errorf("%q %v", l, err)
		}
	}
	talks := func(e *Conn) {
		t.Helper()
		var m msg
		if err := e.Receive(&m, time.Second); err != nil || m != (msg{"heartbeat", "queued"}) {
			t.Errorf("%+v %v", m, err)
		}
		if err := e.Send(msg{"echo", "running"}); err != nil {
			t.Error(err)
		}
	}

	// The old one dials: it only knows its own.
	cfg := self.config()
	cfg.InsecureSkipVerify, cfg.NextProtos = true, []string{oldProtocol}
	c, err := tls.Dial("tcp", b.wifi(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	go func() { talks(<-b.arrive) }()
	raw(c, `{"t":"eco","estado":"ejecutando"}`)

	// The old one is dialled: of what it is offered, it takes the one it knows.
	other := identity(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		c, err := l.Accept()
		if err != nil {
			return
		}
		cfg := other.config()
		cfg.ClientAuth, cfg.NextProtos = tls.RequireAnyClientCert, []string{oldProtocol}
		s := tls.Server(c, cfg)
		if s.Handshake() == nil {
			raw(s, `{"t":"eco","estado":"ejecutando"}`)
		}
	}()
	e, err := self.Dial(context.Background(), []string{l.Addr().String()}, other.Key)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	talks(e)
	<-done
}

func TestLinkedOnesTalk(t *testing.T) {
	self := identity(t)
	b := open(t, map[string]Treatment{self.Key: Member}, nil)
	e, err := self.Dial(context.Background(), []string{b.ts(), b.wifi()}, b.s.ID.Key)
	if err != nil || e.Network != network.Wifi {
		t.Fatalf("%+v %v", e, err)
	}
	defer e.Close()
	o := <-b.arrive
	if o.Network != network.Wifi { // both were tried at once: the one that is not used arrives too, and is closed
		o = <-b.arrive
	}
	if o.Key != self.Key || o.Treatment != Member || o.Network != network.Wifi {
		t.Errorf("%+v", o)
	}
	e.Send(map[string]string{"t": strings.Repeat("x", 200_000)})
	var m map[string]string
	if err := o.Receive(&m, time.Second); err != nil || len(m["t"]) != 200_000 {
		t.Errorf("%v", err)
	}
}

// CA-4: an impostor with another key receives nothing.
func TestImpostor(t *testing.T) {
	self, other := identity(t), identity(t)
	b := open(t, map[string]Treatment{self.Key: Member}, nil)
	if _, err := self.Dial(context.Background(), []string{b.wifi()}, other.Key); err == nil || !strings.Contains(err.Error(), "another key") {
		t.Errorf("%v", err)
	}
	select {
	case e := <-b.arrive:
		if n, err := e.Read(make([]byte, 8)); n > 0 || err == nil {
			t.Error("the impostor received something")
		}
	case <-time.After(300 * time.Millisecond):
	}
}

// CA-4 and CA-5: a stranger does not get in, does not reach the program and learns nothing.
func TestUnknown(t *testing.T) {
	self := identity(t)
	b := open(t, nil, nil)
	e, err := self.Dial(context.Background(), []string{b.wifi()}, b.s.ID.Key)
	if err == nil {
		if err = e.Receive(&struct{}{}, time.Second); err == nil {
			t.Error("it was answered")
		}
	}
	// Not by asking as a first contact over the Wi-Fi, nor without saying what it comes for.
	for _, protos := range [][]string{{newProto}, nil, {"h2"}} {
		c, err := tls.Dial("tcp", b.wifi(), &tls.Config{InsecureSkipVerify: true, NextProtos: protos})
		if err == nil {
			t.Errorf("%v: it was shown the certificate", protos)
			c.Close()
		}
	}
	// The certificate has nothing written in it.
	c, err := tls.Dial("tcp", b.wifi(), &tls.Config{InsecureSkipVerify: true, NextProtos: []string{protocol}, Certificates: []tls.Certificate{self.cert}})
	if err == nil {
		if x := c.ConnectionState().PeerCertificates[0]; x.Subject.String() != "" || len(x.DNSNames) > 0 {
			t.Errorf("certificate with a name: %v", x.Subject)
		}
		c.Close()
	}
	if len(b.arrive) > 0 {
		t.Error("it reached the program")
	}
}

// First contact: over Tailscale and from the same account, yes; from another, no.
func TestFirstContact(t *testing.T) {
	self := identity(t)
	b := open(t, nil, nil)
	e, err := self.DialNew(context.Background(), b.ts())
	if err != nil || e.Key != b.s.ID.Key {
		t.Fatalf("%v", err)
	}
	if o := <-b.arrive; !o.New || o.Key != self.Key || o.PeerNode.Name != "mesa" {
		t.Errorf("%+v", o)
	}
	if _, err := self.DialNew(context.Background(), b.wifi()); err == nil {
		t.Error("over the Wi-Fi")
	}
	b = open(t, nil, errors.New("it is from another account"))
	if _, err := self.DialNew(context.Background(), b.ts()); err == nil {
		t.Error("from another Tailscale account")
	}
	if len(b.arrive) > 0 {
		t.Error("it reached the program")
	}
}

// CA-14: the one that was removed may say hello, only to find out.
func TestRemoved(t *testing.T) {
	self := identity(t)
	treatments := map[string]Treatment{self.Key: Member}
	b := open(t, treatments, nil)
	treatments[self.Key] = OfRemoval
	if _, err := self.Dial(context.Background(), []string{b.wifi()}, b.s.ID.Key); err != nil {
		t.Fatal(err)
	}
	if o := <-b.arrive; o.Treatment != OfRemoval {
		t.Errorf("%+v", o)
	}
	if !b.s.ID.config().SessionTicketsDisabled {
		t.Error("with session tickets it could come back without checking the key")
	}
}

// CA-16: the installer only over Tailscale and to the same account.
func TestInstaller(t *testing.T) {
	b := open(t, nil, nil)
	read := func(d string) string {
		c := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
		r, err := c.Get("http://" + d + "/install")
		if err != nil {
			return ""
		}
		defer r.Body.Close()
		s, _ := io.ReadAll(r.Body)
		return string(s)
	}
	if s := read(b.ts()); s != "script" {
		t.Errorf("over Tailscale: %q", s)
	}
	if s := read(b.wifi()); s != "" {
		t.Errorf("over the Wi-Fi: %q", s)
	}
	b = open(t, nil, errors.New("another Tailscale account"))
	if s := read(b.ts()); s != "" {
		t.Errorf("another account: %q", s)
	}
}

func TestAlive(t *testing.T) {
	self := identity(t)
	b := open(t, map[string]Treatment{self.Key: Member}, nil)
	e, err := self.Dial(context.Background(), []string{b.wifi()}, b.s.ID.Key)
	if err != nil {
		t.Fatal(err)
	}
	a, z := e.Live(), (<-b.arrive).Live()
	long := strings.Repeat("0123456789", 50_000)
	go func() {
		a.stretch(frameHeartbeat, nil)
		io.WriteString(a, long)
		a.EndWrite()
	}()
	s, err := io.ReadAll(z)
	if err != nil || string(s) != long {
		t.Errorf("%d bytes, %v", len(s), err)
	}
	io.WriteString(z, "back")
	z.Close()
	s, err = io.ReadAll(a)
	if string(s) != "back" || !errors.Is(err, ErrCut) {
		t.Errorf("%q %v: a cut-off cannot look like an end", s, err)
	}
}

// CA-18 and CA-24: only where it is told to, and it says so if the port is taken.
func TestListen(t *testing.T) {
	b := open(t, nil, nil)
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	d := l.Addr().String()
	if err := b.s.Listen([]string{d}); err == nil {
		t.Error("the port is taken and it does not say so")
	}
	l.Close()
	if err := b.s.Listen([]string{d}); err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("tcp", d)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	_ = b.s.Listen(nil)
	if _, err := net.Dial("tcp", d); err == nil {
		t.Error("it is still listening")
	}
}
