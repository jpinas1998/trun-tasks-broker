package network

import (
	"context"
	"errors"
	"net"
	"time"
)

// Plazos de R-20.
const (
	wifiGrace     = 500 * time.Millisecond // que abra, desde que abrió Tailscale
	keyGrace      = 2 * time.Second        // que compruebe la clave, desde que abrió
	totalDeadline = 6 * time.Second
	pending       = time.Duration(-1)
)

// Intento es una conexión que se está probando. Los tiempos cuentan desde el
// principio; pendiente si aún no ha pasado.
type Attempt struct {
	Network string
	Opens   time.Duration
	Valid   time.Duration
	Fails   bool
}

const (
	WaitUntil = -1
	None      = -2
)

// Elegir decide con cuál quedarse. Si hay que esperar, dice hasta cuándo como mucho
// (0: hasta que pase algo). No tiene E/S ni reloj.
func Choose(is []Attempt, now time.Duration) (which int, until time.Duration) {
	ts, tsOpens := None, pending
	for i, x := range is {
		if x.Fails {
			continue
		}
		if x.Network == Wifi && x.Valid != pending {
			return i, 0
		}
		if x.Network != Wifi {
			if x.Opens != pending && (tsOpens == pending || x.Opens < tsOpens) {
				tsOpens = x.Opens
			}
			if x.Valid != pending && (ts < 0 || x.Valid < is[ts].Valid) {
				ts = i
			}
		}
	}
	aliveIDs := false
	for _, x := range is {
		if x.Fails {
			continue
		}
		if x.Network != Wifi {
			aliveIDs = true
			continue
		}
		deadline := time.Duration(0) // sin Tailscale abierto, a la wifi se la espera
		switch {
		case x.Opens != pending && (tsOpens == pending || x.Opens <= tsOpens+wifiGrace):
			deadline = x.Opens + keyGrace
		case tsOpens != pending:
			deadline = tsOpens + wifiGrace
		}
		if deadline == 0 || now < deadline {
			aliveIDs = true
			if until == 0 || deadline != 0 && deadline > until {
				until = deadline
			}
			if ts >= 0 || deadline == 0 {
				ts = WaitUntil
			}
		}
	}
	switch {
	case ts >= 0:
		return ts, 0
	case ts == WaitUntil || aliveIDs:
		return WaitUntil, until
	}
	return None, 0
}

// ErrSinRespuesta: el equipo no contesta por ninguna red.
var ErrNoReply = errors.New("no contesta")

type sseEvent struct {
	i    int
	what int // 0 abre, 1 valida, 2 falla
	c    net.Conn
	err  error
}

// Marcar prueba todas las direcciones a la vez y devuelve la mejor que supere
// validar, que comprueba la clave. Las demás se cierran.
func MarkIt(ctx context.Context, dirs []string, validate func(context.Context, net.Conn) (net.Conn, error)) (net.Conn, string, error) {
	if len(dirs) == 0 {
		return nil, "", ErrNoReply
	}
	ctx, end := context.WithTimeout(ctx, totalDeadline)
	t0 := time.Now()
	ch := make(chan sseEvent, len(dirs)*2)
	is := make([]Attempt, len(dirs))
	for i, d := range dirs {
		is[i] = Attempt{Network: Name(d), Opens: pending, Valid: pending}
		go func() {
			c, err := (&net.Dialer{}).DialContext(ctx, "tcp", d)
			if err != nil {
				ch <- sseEvent{i, 2, nil, err}
				return
			}
			ch <- sseEvent{i: i}
			v, err := validate(ctx, c)
			if err != nil {
				c.Close()
				ch <- sseEvent{i, 2, nil, err}
				return
			}
			ch <- sseEvent{i, 1, v, nil}
		}()
	}
	openOnes, stillMissing := make([]net.Conn, len(dirs)), len(dirs)
	collect := func(s sseEvent) {
		switch s.what {
		case 0:
			is[s.i].Opens = time.Since(t0)
		case 1:
			is[s.i].Valid, openOnes[s.i] = time.Since(t0), s.c
			stillMissing--
		case 2:
			is[s.i].Fails = true
			stillMissing--
		}
	}
	// Al salir se cierran las que no se usan, también las que terminen después.
	use := None
	defer func() {
		end()
		for i, c := range openOnes {
			if c != nil && i != use {
				c.Close()
			}
		}
		if stillMissing > 0 {
			n := stillMissing
			go func() {
				for n > 0 {
					if s := <-ch; s.what != 0 {
						n--
						if s.c != nil {
							s.c.Close()
						}
					}
				}
			}()
		}
	}()
	var reason error
	for {
		which, until := Choose(is, time.Since(t0))
		if which >= 0 {
			use = which
			return openOnes[which], is[which].Network, nil
		}
		if which == None {
			if reason == nil {
				reason = ErrNoReply
			}
			return nil, "", reason
		}
		waits := totalDeadline
		if until > 0 {
			waits = max(0, until-time.Since(t0))
		}
		select {
		case s := <-ch:
			collect(s)
			if s.err != nil {
				var network net.Error
				if !errors.As(s.err, &network) { // un rechazo de la clave dice más que un «no contesta»
					reason = s.err
				}
			}
		case <-time.After(waits):
		case <-ctx.Done():
			return nil, "", ErrNoReply
		}
	}
}
