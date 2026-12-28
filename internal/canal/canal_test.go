package canal

import (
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

	"trun/internal/red"
)

func identidad(t *testing.T) *Identity {
	t.Helper()
	id, err := Identify(filepath.Join(t.TempDir(), "clave"))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

type banco struct {
	s      *Server
	dir    string
	llegan chan *Conn
}

// abrir arranca un servidor. Tailscale es 127.0.0.1 y la wifi, [::1].
func abrir(t *testing.T, tratos map[string]Treatment, quien error) banco {
	t.Helper()
	ts := filepath.Join(t.TempDir(), "tailscale")
	os.WriteFile(ts, []byte(`#!/bin/sh
echo '{"BackendState":"Running","Self":{"ID":"yo","UserID":1,"TailscaleIPs":["127.0.0.1"]}}'`), 0o755)
	t.Setenv("TRUN_TAILSCALE", ts)
	red.MyAccount(context.Background())
	b := banco{llegan: make(chan *Conn, 4)}
	b.s = &Server{ID: identidad(t), Recognizes: func(k string) Treatment { return tratos[k] }, Serve: func(e *Conn) { b.llegan <- e },
		Who:     func(context.Context, string) (red.PeerNode, error) { return red.PeerNode{ID: "n", Name: "mesa"}, quien },
		Install: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "guion") })}
	l, err := net.Listen("tcp", ":0") // las dos redes, como con equipos vinculados
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go b.s.aceptar(l)
	_, b.dir, _ = net.SplitHostPort(l.Addr().String())
	return b
}

func (b banco) ts() string   { return "127.0.0.1:" + b.dir }
func (b banco) wifi() string { return "[::1]:" + b.dir }

func TestIdentidad(t *testing.T) {
	r := filepath.Join(t.TempDir(), "x", "clave")
	a, err := Identify(r)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Identify(r)
	if err != nil || a.Key != b.Key || len(a.Key) != 43 {
		t.Errorf("%v %v %v", a.Key, b, err)
	}
	if st, _ := os.Stat(r); st.Mode().Perm() != 0o600 {
		t.Errorf("permisos %v", st.Mode())
	}
}

func TestVinculadosHablan(t *testing.T) {
	yo := identidad(t)
	b := abrir(t, map[string]Treatment{yo.Key: Member}, nil)
	e, err := yo.MarkIt(context.Background(), []string{b.ts(), b.wifi()}, b.s.ID.Key)
	if err != nil || e.Network != red.Wifi {
		t.Fatalf("%+v %v", e, err)
	}
	defer e.Close()
	o := <-b.llegan
	if o.Network != red.Wifi { // se probaron las dos a la vez: la que no se usa también llega, y se cierra
		o = <-b.llegan
	}
	if o.Key != yo.Key || o.Treatment != Member || o.Network != red.Wifi {
		t.Errorf("%+v", o)
	}
	e.Send(map[string]string{"t": strings.Repeat("x", 200_000)})
	var m map[string]string
	if err := o.Receive(&m, time.Second); err != nil || len(m["t"]) != 200_000 {
		t.Errorf("%v", err)
	}
}

// CA-4: un impostor con otra clave no recibe nada.
func TestImpostor(t *testing.T) {
	yo, otro := identidad(t), identidad(t)
	b := abrir(t, map[string]Treatment{yo.Key: Member}, nil)
	if _, err := yo.MarkIt(context.Background(), []string{b.wifi()}, otro.Key); err == nil || !strings.Contains(err.Error(), "otra clave") {
		t.Errorf("%v", err)
	}
	select {
	case e := <-b.llegan:
		if n, err := e.Read(make([]byte, 8)); n > 0 || err == nil {
			t.Error("el impostor recibió algo")
		}
	case <-time.After(300 * time.Millisecond):
	}
}

// CA-4 y CA-5: un desconocido no entra, no llega al programa y no aprende nada.
func TestDesconocido(t *testing.T) {
	yo := identidad(t)
	b := abrir(t, nil, nil)
	e, err := yo.MarkIt(context.Background(), []string{b.wifi()}, b.s.ID.Key)
	if err == nil {
		if err = e.Receive(&struct{}{}, time.Second); err == nil {
			t.Error("le contestó")
		}
	}
	// Ni preguntando como primer contacto por la wifi, ni sin decir a qué viene.
	for _, protos := range [][]string{{protoNuevo}, nil, {"h2"}} {
		c, err := tls.Dial("tcp", b.wifi(), &tls.Config{InsecureSkipVerify: true, NextProtos: protos})
		if err == nil {
			t.Errorf("%v: le enseñó su certificado", protos)
			c.Close()
		}
	}
	// El certificado no lleva nada escrito.
	c, err := tls.Dial("tcp", b.wifi(), &tls.Config{InsecureSkipVerify: true, NextProtos: []string{protocolo}, Certificates: []tls.Certificate{yo.cert}})
	if err == nil {
		if x := c.ConnectionState().PeerCertificates[0]; x.Subject.String() != "" || len(x.DNSNames) > 0 {
			t.Errorf("certificado con nombre: %v", x.Subject)
		}
		c.Close()
	}
	if len(b.llegan) > 0 {
		t.Error("llegó al programa")
	}
}

// Primer contacto: por Tailscale y de la misma cuenta sí; de otra, no.
func TestPrimerContacto(t *testing.T) {
	yo := identidad(t)
	b := abrir(t, nil, nil)
	e, err := yo.DialNew(context.Background(), b.ts())
	if err != nil || e.Key != b.s.ID.Key {
		t.Fatalf("%v", err)
	}
	if o := <-b.llegan; !o.New || o.Key != yo.Key || o.PeerNode.Name != "mesa" {
		t.Errorf("%+v", o)
	}
	if _, err := yo.DialNew(context.Background(), b.wifi()); err == nil {
		t.Error("por la wifi")
	}
	b = abrir(t, nil, errors.New("es de otra cuenta"))
	if _, err := yo.DialNew(context.Background(), b.ts()); err == nil {
		t.Error("de otra cuenta")
	}
	if len(b.llegan) > 0 {
		t.Error("llegó al programa")
	}
}

// CA-14: el que se dio de baja puede saludar, solo para enterarse.
func TestDeBaja(t *testing.T) {
	yo := identidad(t)
	tratos := map[string]Treatment{yo.Key: Member}
	b := abrir(t, tratos, nil)
	tratos[yo.Key] = OfRemoval
	if _, err := yo.MarkIt(context.Background(), []string{b.wifi()}, b.s.ID.Key); err != nil {
		t.Fatal(err)
	}
	if o := <-b.llegan; o.Treatment != OfRemoval {
		t.Errorf("%+v", o)
	}
	if !b.s.ID.config().SessionTicketsDisabled {
		t.Error("con tiques de sesión podría volver sin comprobar la clave")
	}
}

// CA-16: el instalador solo por Tailscale y a la misma cuenta.
func TestInstalador(t *testing.T) {
	b := abrir(t, nil, nil)
	leer := func(d string) string {
		c := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
		r, err := c.Get("http://" + d + "/instalar")
		if err != nil {
			return ""
		}
		defer r.Body.Close()
		s, _ := io.ReadAll(r.Body)
		return string(s)
	}
	if s := leer(b.ts()); s != "guion" {
		t.Errorf("por Tailscale: %q", s)
	}
	if s := leer(b.wifi()); s != "" {
		t.Errorf("por la wifi: %q", s)
	}
	b = abrir(t, nil, errors.New("otra cuenta"))
	if s := leer(b.ts()); s != "" {
		t.Errorf("otra cuenta: %q", s)
	}
}

func TestVivo(t *testing.T) {
	yo := identidad(t)
	b := abrir(t, map[string]Treatment{yo.Key: Member}, nil)
	e, err := yo.MarkIt(context.Background(), []string{b.wifi()}, b.s.ID.Key)
	if err != nil {
		t.Fatal(err)
	}
	a, z := e.Live(), (<-b.llegan).Live()
	largo := strings.Repeat("0123456789", 50_000)
	go func() {
		a.tramo(tramoLatido, nil)
		io.WriteString(a, largo)
		a.EndWrite()
	}()
	s, err := io.ReadAll(z)
	if err != nil || string(s) != largo {
		t.Errorf("%d bytes, %v", len(s), err)
	}
	io.WriteString(z, "vuelta")
	z.Close()
	s, err = io.ReadAll(a)
	if string(s) != "vuelta" || !errors.Is(err, ErrCut) {
		t.Errorf("%q %v: un corte no puede parecer un final", s, err)
	}
}

// CA-18 y CA-24: solo donde se le dice, y avisa si el puerto está ocupado.
func TestEscuchar(t *testing.T) {
	b := abrir(t, nil, nil)
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	d := l.Addr().String()
	if err := b.s.Listen([]string{d}); err == nil {
		t.Error("el puerto está ocupado y no lo dice")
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
		t.Error("sigue escuchando")
	}
}
