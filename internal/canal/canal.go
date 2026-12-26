package canal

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

	"trun/internal/red"
)

const (
	protocolo   = "trun/1"          // entre equipos vinculados
	protoNuevo  = "trun-vincular/1" // primer contacto: solo por Tailscale y de la misma cuenta
	plazoSaludo = 5 * time.Second

	Latido   = 5 * time.Second  // RF-50
	Silencio = 15 * time.Second // sin nada en este tiempo, se da por perdida

	maxLinea = 16 << 20
)

// Trato es lo que se hace con una clave que llama.
type Trato int

const (
	Desconocida Trato = iota // se corta sin decirle nada
	DeBaja                   // solo se le dice que ya no está
	Miembro
)

// Enlace es una conexión con otro equipo, ya con su clave comprobada.
type Enlace struct {
	net.Conn
	Clave string
	Red   string // red.Wifi o red.Tailscale
	Trato Trato
	Nuevo bool     // primer contacto
	Nodo  red.Nodo // quién es según Tailscale, en el primer contacto

	AlCerrar func()
	r        *bufio.Reader
	mu       sync.Mutex
}

func nuevoEnlace(c net.Conn, clave string) *Enlace {
	return &Enlace{Conn: c, Clave: clave, Red: red.Nombre(c.RemoteAddr().String()), r: bufio.NewReaderSize(c, 64<<10)}
}

func (e *Enlace) Read(b []byte) (int, error) { return e.r.Read(b) }

func (e *Enlace) Close() error {
	if e.AlCerrar != nil {
		e.AlCerrar()
	}
	return e.Conn.Close()
}

// Enviar manda un mensaje: una línea JSON.
func (e *Enlace) Enviar(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	_ = e.SetWriteDeadline(time.Now().Add(Silencio))
	_, err = e.Conn.Write(append(b, '\n'))
	_ = e.SetWriteDeadline(time.Time{})
	return err
}

// Recibir lee un mensaje, con un plazo si plazo > 0.
func (e *Enlace) Recibir(v any, plazo time.Duration) error {
	if plazo > 0 {
		_ = e.SetReadDeadline(time.Now().Add(plazo))
		defer e.SetReadDeadline(time.Time{})
	}
	var l []byte
	for {
		p, err := e.r.ReadSlice('\n')
		l = append(l, p...)
		if err == nil {
			return json.Unmarshal(l, v)
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return err
		}
		if len(l) > maxLinea {
			return errors.New("mensaje demasiado largo")
		}
	}
}

func (id *Identidad) config() *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{id.cert}, SessionTicketsDisabled: true}
}

// saludar hace de cliente. esperada es la clave que tiene que tener el otro; vacía,
// la que tenga (primer contacto, por Tailscale).
func (id *Identidad) saludar(ctx context.Context, c net.Conn, esperada, proto string) (*Enlace, error) {
	cfg := id.config()
	cfg.InsecureSkipVerify = true // no hay autoridades: se compara la clave, justo debajo
	cfg.NextProtos = []string{proto}
	clave := ""
	cfg.VerifyConnection = func(cs tls.ConnectionState) (err error) {
		if clave, err = claveDe(cs); err == nil && esperada != "" && clave != esperada {
			err = errors.New("en su dirección contesta otro equipo, con otra clave")
		}
		if err == nil && cs.NegotiatedProtocol != proto {
			err = errors.New("lo que contesta no es trun")
		}
		return err
	}
	t := tls.Client(c, cfg)
	ctx, fin := context.WithTimeout(ctx, plazoSaludo)
	defer fin()
	if err := t.HandshakeContext(ctx); err != nil {
		return nil, err
	}
	return nuevoEnlace(t, clave), nil
}

// Marcar conecta con un equipo del grupo por la mejor red que responda.
func (id *Identidad) Marcar(ctx context.Context, dirs []string, clave string) (*Enlace, error) {
	var mu sync.Mutex
	es := map[net.Conn]*Enlace{}
	c, _, err := red.Marcar(ctx, dirs, func(ctx context.Context, c net.Conn) (net.Conn, error) {
		e, err := id.saludar(ctx, c, clave, protocolo)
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

// MarcarNuevo hace el primer contacto con un equipo que no está en el grupo.
func (id *Identidad) MarcarNuevo(ctx context.Context, dir string) (*Enlace, error) {
	if !red.DeTailscale(dir) {
		return nil, errors.New("el primer contacto es solo por Tailscale")
	}
	c, err := (&net.Dialer{Timeout: plazoSaludo}).DialContext(ctx, "tcp", dir)
	if err != nil {
		return nil, err
	}
	e, err := id.saludar(ctx, c, "", protoNuevo)
	if err != nil {
		c.Close()
		var plazo net.Error
		if ctx.Err() == nil && !(errors.As(err, &plazo) && plazo.Timeout()) {
			err = fmt.Errorf("%w (%v)", ErrRechazo, err)
		}
	}
	return e, err
}

// ErrRechazo: hay alguien en esa dirección, pero no acepta la conexión.
var ErrRechazo = errors.New("no acepta la conexión")

// Servidor atiende el puerto de trun. El primer byte dice si es TLS o el instalador.
type Servidor struct {
	ID        *Identidad
	Reconoce  func(clave string) Trato
	Quien     func(ctx context.Context, remota string) (red.Nodo, error)
	Atender   func(*Enlace)
	Instalar  http.Handler
	mu        sync.Mutex
	escuchas  map[string]net.Listener
	web       chan net.Conn
	webServir sync.Once
}

// Escuchar abre las direcciones de dirs y cierra las demás.
func (s *Servidor) Escuchar(dirs []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.escuchas == nil {
		s.escuchas = map[string]net.Listener{}
	}
	for d, l := range s.escuchas {
		if !slices.Contains(dirs, d) {
			l.Close()
			delete(s.escuchas, d)
		}
	}
	var fallo error
	for _, d := range dirs {
		if s.escuchas[d] != nil {
			continue
		}
		l, err := net.Listen("tcp", d)
		if err != nil {
			fallo = err
			continue
		}
		s.escuchas[d] = l
		go s.aceptar(l)
	}
	return fallo
}

func (s *Servidor) aceptar(l net.Listener) {
	for {
		c, err := l.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		go s.recibir(c)
	}
}

// conPrimero devuelve a la conexión el byte que ya se leyó.
type conPrimero struct {
	net.Conn
	primero []byte
}

func (c *conPrimero) Read(b []byte) (int, error) {
	if len(c.primero) > 0 && len(b) > 0 {
		n := copy(b, c.primero)
		c.primero = c.primero[n:]
		return n, nil
	}
	return c.Conn.Read(b)
}

func (s *Servidor) recibir(c net.Conn) {
	remota := c.RemoteAddr().String()
	_ = c.SetDeadline(time.Now().Add(plazoSaludo))
	b := make([]byte, 1)
	if _, err := io.ReadFull(c, b); err != nil {
		c.Close()
		return
	}
	p := &conPrimero{c, b}
	if b[0] != 0x16 { // no es un saludo TLS: el instalador, si es de la cuenta
		if s.Instalar == nil || !red.DeTailscale(remota) {
			c.Close()
			return
		}
		if _, err := s.Quien(context.Background(), remota); err != nil {
			c.Close()
			return
		}
		_ = c.SetDeadline(time.Time{})
		s.servirWeb(p)
		return
	}
	e := &Enlace{}
	cfg := s.ID.config()
	cfg.ClientAuth = tls.RequireAnyClientCert
	// Antes de contestar nada: qué viene a hacer y, si es un primer contacto, si es tuyo.
	cfg.GetConfigForClient = func(h *tls.ClientHelloInfo) (*tls.Config, error) {
		x := cfg.Clone()
		x.GetConfigForClient = nil
		switch {
		case slices.Contains(h.SupportedProtos, protocolo):
			x.NextProtos = []string{protocolo}
			x.VerifyConnection = func(cs tls.ConnectionState) error {
				k, err := claveDe(cs)
				if err != nil {
					return err
				}
				if e.Clave, e.Trato = k, s.Reconoce(k); e.Trato == Desconocida {
					return errors.New("clave desconocida")
				}
				return nil
			}
		case slices.Contains(h.SupportedProtos, protoNuevo) && red.DeTailscale(remota):
			n, err := s.Quien(h.Context(), remota)
			if err != nil {
				return nil, err
			}
			x.NextProtos = []string{protoNuevo}
			x.VerifyConnection = func(cs tls.ConnectionState) (err error) {
				e.Clave, err = claveDe(cs)
				e.Nuevo, e.Nodo = true, n
				return err
			}
		default:
			return nil, errors.New("no es para trun")
		}
		return x, nil
	}
	t := tls.Server(p, cfg)
	if err := t.Handshake(); err != nil {
		c.Close()
		return
	}
	_ = c.SetDeadline(time.Time{})
	n := nuevoEnlace(t, e.Clave)
	n.Trato, n.Nuevo, n.Nodo = e.Trato, e.Nuevo, e.Nodo
	s.Atender(n)
}

type escuchaWeb struct{ s *Servidor }

func (w escuchaWeb) Accept() (net.Conn, error) { return <-w.s.web, nil }
func (w escuchaWeb) Close() error              { return nil }
func (w escuchaWeb) Addr() net.Addr            { return &net.TCPAddr{} }

func (s *Servidor) servirWeb(c net.Conn) {
	s.webServir.Do(func() {
		s.web = make(chan net.Conn)
		go (&http.Server{Handler: s.Instalar, ReadHeaderTimeout: plazoSaludo, IdleTimeout: plazoSaludo}).Serve(escuchaWeb{s})
	})
	s.web <- c
}

// Vivo lleva un flujo de bytes por un enlace sin dejar que muera en silencio: cada
// lado manda un latido, y quien lleva Silencio sin recibir nada lo da por cortado.
type Vivo struct {
	e     *Enlace
	mu    sync.Mutex
	resto int // lo que falta por leer del trozo en curso
	fin   chan struct{}
	una   sync.Once
}

const (
	tramoLatido = iota
	tramoDatos
	tramoFin
	maxTramo = 64 << 10
)

func (e *Enlace) Vivo() *Vivo {
	v := &Vivo{e: e, fin: make(chan struct{})}
	go func() {
		t := time.NewTicker(Latido)
		defer t.Stop()
		for {
			select {
			case <-v.fin:
				return
			case <-t.C:
				if v.tramo(tramoLatido, nil) != nil {
					return
				}
			}
		}
	}()
	return v
}

func (v *Vivo) tramo(tipo byte, b []byte) error {
	c := make([]byte, 5, 5+len(b))
	c[0] = tipo
	binary.BigEndian.PutUint32(c[1:], uint32(len(b)))
	v.mu.Lock()
	defer v.mu.Unlock()
	_, err := v.e.Conn.Write(append(c, b...))
	return err
}

func (v *Vivo) Write(b []byte) (n int, err error) {
	for len(b) > 0 {
		t := b[:min(len(b), maxTramo)]
		if err := v.tramo(tramoDatos, t); err != nil {
			return n, err
		}
		n += len(t)
		b = b[len(t):]
	}
	return n, nil
}

func (v *Vivo) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	for v.resto == 0 {
		_ = v.e.SetReadDeadline(time.Now().Add(Silencio))
		var c [5]byte
		if _, err := io.ReadFull(v.e, c[:]); err != nil {
			return 0, cortado(err)
		}
		switch n := int(binary.BigEndian.Uint32(c[1:])); {
		case c[0] == tramoFin:
			return 0, io.EOF
		case c[0] == tramoDatos && n <= maxTramo:
			v.resto = n
		case c[0] != tramoLatido:
			return 0, fmt.Errorf("%w: tramo no válido", ErrCortado)
		}
	}
	n, err := v.e.Read(b[:min(len(b), v.resto)])
	v.resto -= n
	if err != nil {
		err = cortado(err)
	}
	return n, err
}

// ErrCortado: la conexión se perdió sin despedirse.
var ErrCortado = errors.New("se cortó la conexión")

func cortado(err error) error { return fmt.Errorf("%w (%v)", ErrCortado, err) }

// CerrarEscritura avisa de que no hay más datos en este sentido.
func (v *Vivo) CerrarEscritura() error { return v.tramo(tramoFin, nil) }

func (v *Vivo) Close() error {
	v.una.Do(func() { close(v.fin) })
	return v.e.Close()
}
