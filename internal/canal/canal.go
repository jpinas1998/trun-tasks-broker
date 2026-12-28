package channel

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"sync"
	"time"

	"trun/internal/legacy"
	"trun/internal/red"
)

const (
	protocol = "trun/2"      // between linked machines
	newProto = "trun-link/2" // first contact: only over Tailscale and from the same account
	// Those of the versions that spoke Spanish (RNF-18): they are answered with their words.
	oldProtocol = "trun/1"
	oldNewProto = "trun-vincular/1"

	helloDeadline = 5 * time.Second

	Heartbeat = 5 * time.Second  // RF-50
	Silence   = 15 * time.Second // with nothing in this time, it is taken as lost

	maxLine = 16 << 20
)

// Treatment is what is done with a key that calls.
type Treatment int

const (
	Unknown   Treatment = iota // it is cut off without a word
	OfRemoval                  // it is only told that it no longer belongs
	Member
)

// Conn is a connection with another machine, its key already checked.
type Conn struct {
	net.Conn
	Key       string
	Network   string // network.Wifi or network.Tailscale
	Treatment Treatment
	New       bool             // primer contacto
	PeerNode  network.PeerNode // who it is according to Tailscale, on the first contact

	OnClose func()
	old     bool // the other one has a version that spoke Spanish
	r       *bufio.Reader
	mu      sync.Mutex
}

func newConn(c *tls.Conn, key string) *Conn {
	p := c.ConnectionState().NegotiatedProtocol
	return &Conn{Conn: c, Key: key, old: p == oldProtocol || p == oldNewProto, Network: network.Name(c.RemoteAddr().String()), r: bufio.NewReaderSize(c, 64<<10)}
}

func (e *Conn) Read(b []byte) (int, error) { return e.r.Read(b) }

func (e *Conn) Close() error {
	if e.OnClose != nil {
		e.OnClose()
	}
	return e.Conn.Close()
}

// Send sends a message: one JSON line.
func (e *Conn) Send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if e.old {
		b = legacy.Old(b)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	_ = e.SetWriteDeadline(time.Now().Add(Silence))
	_, err = e.Conn.Write(append(b, '\n'))
	_ = e.SetWriteDeadline(time.Time{})
	return err
}

// Receive reads a message, with a deadline if it is > 0.
func (e *Conn) Receive(v any, deadline time.Duration) error {
	if deadline > 0 {
		_ = e.SetReadDeadline(time.Now().Add(deadline))
		defer e.SetReadDeadline(time.Time{})
	}
	var l []byte
	for {
		p, err := e.r.ReadSlice('\n')
		l = append(l, p...)
		if err == nil {
			if e.old {
				l = legacy.Modern(l)
			}
			return json.Unmarshal(l, v)
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return err
		}
		if len(l) > maxLine {
			return errors.New("message too long")
		}
	}
}

func (id *Identity) config() *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{id.cert}, SessionTicketsDisabled: true}
}

// greet acts as the client. expected is the key the other one has to have; empty, whichever it
// has (first contact, over Tailscale). Of protos, the other one takes the first it knows.
func (id *Identity) greet(ctx context.Context, c net.Conn, expected string, protos ...string) (*Conn, error) {
	cfg := id.config()
	cfg.InsecureSkipVerify = true // there are no authorities: the key is compared, right below
	cfg.NextProtos = protos
	key := ""
	cfg.VerifyConnection = func(cs tls.ConnectionState) (err error) {
		if key, err = keyOf(cs); err == nil && expected != "" && key != expected {
			err = errors.New("another machine answers at its address, with another key")
		}
		if err == nil && !slices.Contains(protos, cs.NegotiatedProtocol) {
			err = errors.New("what answers is not trun")
		}
		return err
	}
	t := tls.Client(c, cfg)
	ctx, end := context.WithTimeout(ctx, helloDeadline)
	defer end()
	if err := t.HandshakeContext(ctx); err != nil {
		return nil, err
	}
	return newConn(t, key), nil
}

// MarkIt connects to a machine of the group over the best network that answers.
func (id *Identity) MarkIt(ctx context.Context, dirs []string, key string) (*Conn, error) {
	var mu sync.Mutex
	es := map[net.Conn]*Conn{}
	c, _, err := network.MarkIt(ctx, dirs, func(ctx context.Context, c net.Conn) (net.Conn, error) {
		e, err := id.greet(ctx, c, key, protocol, oldProtocol)
		if err != nil {
			return nil, err
		}
		mu.Lock()
		es[e.Conn] = e
		mu.Unlock()
		return e.Conn, nil
	})
	if err != nil {
		return nil, err
	}
	mu.Lock()
	defer mu.Unlock()
	return es[c], nil
}

// DialNew makes the first contact with a machine that is not in the group.
func (id *Identity) DialNew(ctx context.Context, dir string) (*Conn, error) {
	if !network.OfTailscale(dir) {
		return nil, errors.New("the first contact is only over Tailscale")
	}
	c, err := (&net.Dialer{Timeout: helloDeadline}).DialContext(ctx, "tcp", dir)
	if err != nil {
		return nil, err
	}
	e, err := id.greet(ctx, c, "", newProto, oldNewProto)
	if err != nil {
		c.Close()
		var deadline net.Error
		if ctx.Err() == nil && !(errors.As(err, &deadline) && deadline.Timeout()) {
			err = fmt.Errorf("%w (%v)", ErrRefused, err)
		}
	}
	return e, err
}

// ErrRefused: there is someone at that address, but it does not accept the connection.
var ErrRefused = errors.New("it does not accept the connection")

// Server serves trun's port. The first byte says whether it is TLS or the installer.
type Server struct {
	ID         *Identity
	Recognizes func(key string) Treatment
	Who        func(ctx context.Context, remoteOne string) (network.PeerNode, error)
	Serve      func(*Conn)
	Install    http.Handler
	mu         sync.Mutex
	listeners  map[string]net.Listener
	web        chan net.Conn
	webServir  sync.Once
}

// Listen opens the addresses of dirs and closes the rest.
func (s *Server) Listen(dirs []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listeners == nil {
		s.listeners = map[string]net.Listener{}
	}
	for d, l := range s.listeners {
		if !slices.Contains(dirs, d) {
			l.Close()
			delete(s.listeners, d)
		}
	}
	var failure error
	for _, d := range dirs {
		if s.listeners[d] != nil {
			continue
		}
		l, err := net.Listen("tcp", d)
		if err != nil {
			failure = err
			continue
		}
		s.listeners[d] = l
		go s.accept(l)
	}
	return failure
}

func (s *Server) accept(l net.Listener) {
	for {
		c, err := l.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		go s.receive(c)
	}
}

// withFirst gives the connection back the byte that was already read.
type withFirst struct {
	net.Conn
	first []byte
}

func (c *withFirst) Read(b []byte) (int, error) {
	if len(c.first) > 0 && len(b) > 0 {
		n := copy(b, c.first)
		c.first = c.first[n:]
		return n, nil
	}
	return c.Conn.Read(b)
}

func (s *Server) receive(c net.Conn) {
	remoteOne := c.RemoteAddr().String()
	_ = c.SetDeadline(time.Now().Add(helloDeadline))
	b := make([]byte, 1)
	if _, err := io.ReadFull(c, b); err != nil {
		c.Close()
		return
	}
	p := &withFirst{c, b}
	if b[0] != 0x16 { // not a TLS hello: the installer, if it is from the account
		if s.Install == nil || !network.OfTailscale(remoteOne) {
			c.Close()
			return
		}
		if _, err := s.Who(context.Background(), remoteOne); err != nil {
			c.Close()
			return
		}
		_ = c.SetDeadline(time.Time{})
		s.serveWeb(p)
		return
	}
	e := &Conn{}
	cfg := s.ID.config()
	cfg.ClientAuth = tls.RequireAnyClientCert
	// Before answering anything: what it comes to do and, if it is a first contact, whether it
	// is yours.
	cfg.GetConfigForClient = func(h *tls.ClientHelloInfo) (*tls.Config, error) {
		x := cfg.Clone()
		x.GetConfigForClient = nil
		offers := func(ps ...string) bool {
			return slices.ContainsFunc(ps, func(p string) bool { return slices.Contains(h.SupportedProtos, p) })
		}
		switch {
		case offers(protocol, oldProtocol):
			x.NextProtos = []string{protocol, oldProtocol}
			x.VerifyConnection = func(cs tls.ConnectionState) error {
				k, err := keyOf(cs)
				if err != nil {
					return err
				}
				if e.Key, e.Treatment = k, s.Recognizes(k); e.Treatment == Unknown {
					return errors.New("unknown key")
				}
				return nil
			}
		case offers(newProto, oldNewProto) && network.OfTailscale(remoteOne):
			n, err := s.Who(h.Context(), remoteOne)
			if err != nil {
				return nil, err
			}
			x.NextProtos = []string{newProto, oldNewProto}
			x.VerifyConnection = func(cs tls.ConnectionState) (err error) {
				e.Key, err = keyOf(cs)
				e.New, e.PeerNode = true, n
				return err
			}
		default:
			return nil, errors.New("it is not for trun")
		}
		return x, nil
	}
	t := tls.Server(p, cfg)
	if err := t.Handshake(); err != nil {
		c.Close()
		return
	}
	_ = c.SetDeadline(time.Time{})
	n := newConn(t, e.Key)
	n.Treatment, n.New, n.PeerNode = e.Treatment, e.New, e.PeerNode
	s.Serve(n)
}

type webListener struct{ s *Server }

func (w webListener) Accept() (net.Conn, error) { return <-w.s.web, nil }
func (w webListener) Close() error              { return nil }
func (w webListener) Addr() net.Addr            { return &net.TCPAddr{} }

func (s *Server) serveWeb(c net.Conn) {
	s.webServir.Do(func() {
		s.web = make(chan net.Conn)
		go (&http.Server{Handler: s.Install, ReadHeaderTimeout: helloDeadline, IdleTimeout: helloDeadline}).Serve(webListener{s})
	})
	s.web <- c
}

// Live carries a stream of bytes over a connection without letting it die in silence: each side
// sends a heartbeat, and whoever goes Silence without receiving anything takes it as cut off.
type Live struct {
	e    *Conn
	mu   sync.Mutex
	rest int // what is left to read of the current chunk
	end  chan struct{}
	once sync.Once
}

const (
	frameHeartbeat = iota
	frameData
	frameEnd
	maxStretch = 64 << 10
)

func (e *Conn) Live() *Live {
	v := &Live{e: e, end: make(chan struct{})}
	go func() {
		t := time.NewTicker(Heartbeat)
		defer t.Stop()
		for {
			select {
			case <-v.end:
				return
			case <-t.C:
				if v.stretch(frameHeartbeat, nil) != nil {
					return
				}
			}
		}
	}()
	return v
}

func (v *Live) stretch(kind byte, b []byte) error {
	c := make([]byte, 5, 5+len(b))
	c[0] = kind
	binary.BigEndian.PutUint32(c[1:], uint32(len(b)))
	v.mu.Lock()
	defer v.mu.Unlock()
	_, err := v.e.Conn.Write(append(c, b...))
	return err
}

func (v *Live) Write(b []byte) (n int, err error) {
	for len(b) > 0 {
		t := b[:min(len(b), maxStretch)]
		if err := v.stretch(frameData, t); err != nil {
			return n, err
		}
		n += len(t)
		b = b[len(t):]
	}
	return n, nil
}

func (v *Live) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	for v.rest == 0 {
		_ = v.e.SetReadDeadline(time.Now().Add(Silence))
		var c [5]byte
		if _, err := io.ReadFull(v.e, c[:]); err != nil {
			return 0, cutOff(err)
		}
		switch n := int(binary.BigEndian.Uint32(c[1:])); {
		case c[0] == frameEnd:
			return 0, io.EOF
		case c[0] == frameData && n <= maxStretch:
			v.rest = n
		case c[0] != frameHeartbeat:
			return 0, fmt.Errorf("%w: invalid chunk", ErrCut)
		}
	}
	n, err := v.e.Read(b[:min(len(b), v.rest)])
	v.rest -= n
	if err != nil {
		err = cutOff(err)
	}
	return n, err
}

// ErrCut: the connection was lost without a goodbye.
var ErrCut = errors.New("the connection was cut off")

func cutOff(err error) error { return fmt.Errorf("%w (%v)", ErrCut, err) }

// EndWrite says that there is no more data in this direction.
func (v *Live) EndWrite() error { return v.stretch(frameEnd, nil) }

func (v *Live) Close() error {
	v.once.Do(func() { close(v.end) })
	return v.e.Close()
}
