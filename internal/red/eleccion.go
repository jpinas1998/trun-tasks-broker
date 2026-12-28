package red

import (
	"context"
	"errors"
	"net"
	"time"
)

// Plazos de R-20.
const (
	margenWifi  = 500 * time.Millisecond // que abra, desde que abrió Tailscale
	margenClave = 2 * time.Second        // que compruebe la clave, desde que abrió
	plazoTotal  = 6 * time.Second
	pendiente   = time.Duration(-1)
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
func Choose(is []Attempt, now time.Duration) (cual int, until time.Duration) {
	ts, tsAbre := None, pendiente
	for i, x := range is {
		if x.Fails {
			continue
		}
		if x.Network == Wifi && x.Valid != pendiente {
			return i, 0
		}
		if x.Network != Wifi {
			if x.Opens != pendiente && (tsAbre == pendiente || x.Opens < tsAbre) {
				tsAbre = x.Opens
			}
			if x.Valid != pendiente && (ts < 0 || x.Valid < is[ts].Valid) {
				ts = i
			}
		}
	}
	vivos := false
	for _, x := range is {
		if x.Fails {
			continue
		}
		if x.Network != Wifi {
			vivos = true
			continue
		}
		plazo := time.Duration(0) // sin Tailscale abierto, a la wifi se la espera
		switch {
		case x.Opens != pendiente && (tsAbre == pendiente || x.Opens <= tsAbre+margenWifi):
			plazo = x.Opens + margenClave
		case tsAbre != pendiente:
			plazo = tsAbre + margenWifi
		}
		if plazo == 0 || now < plazo {
			vivos = true
			if until == 0 || plazo != 0 && plazo > until {
				until = plazo
			}
			if ts >= 0 || plazo == 0 {
				ts = WaitUntil
			}
		}
	}
	switch {
	case ts >= 0:
		return ts, 0
	case ts == WaitUntil || vivos:
		return WaitUntil, until
	}
	return None, 0
}

// ErrSinRespuesta: el equipo no contesta por ninguna red.
var ErrNoReply = errors.New("no contesta")

type suceso struct {
	i    int
	what int // 0 abre, 1 valida, 2 falla
	c    net.Conn
	err  error
}

// Marcar prueba todas las direcciones a la vez y devuelve la mejor que supere
// validar, que comprueba la clave. Las demás se cierran.
func MarkIt(ctx context.Context, dirs []string, validar func(context.Context, net.Conn) (net.Conn, error)) (net.Conn, string, error) {
	if len(dirs) == 0 {
		return nil, "", ErrNoReply
	}
	ctx, end := context.WithTimeout(ctx, plazoTotal)
	t0 := time.Now()
	ch := make(chan suceso, len(dirs)*2)
	is := make([]Attempt, len(dirs))
	for i, d := range dirs {
		is[i] = Attempt{Network: Name(d), Opens: pendiente, Valid: pendiente}
		go func() {
			c, err := (&net.Dialer{}).DialContext(ctx, "tcp", d)
			if err != nil {
				ch <- suceso{i, 2, nil, err}
				return
			}
			ch <- suceso{i: i}
			v, err := validar(ctx, c)
			if err != nil {
				c.Close()
				ch <- suceso{i, 2, nil, err}
				return
			}
			ch <- suceso{i, 1, v, nil}
		}()
	}
	abiertas, faltan := make([]net.Conn, len(dirs)), len(dirs)
	recoger := func(s suceso) {
		switch s.what {
		case 0:
			is[s.i].Opens = time.Since(t0)
		case 1:
			is[s.i].Valid, abiertas[s.i] = time.Since(t0), s.c
			faltan--
		case 2:
			is[s.i].Fails = true
			faltan--
		}
	}
	// Al salir se cierran las que no se usan, también las que terminen después.
	usar := None
	defer func() {
		end()
		for i, c := range abiertas {
			if c != nil && i != usar {
				c.Close()
			}
		}
		if faltan > 0 {
			n := faltan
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
		cual, until := Choose(is, time.Since(t0))
		if cual >= 0 {
			usar = cual
			return abiertas[cual], is[cual].Network, nil
		}
		if cual == None {
			if reason == nil {
				reason = ErrNoReply
			}
			return nil, "", reason
		}
		waits := plazoTotal
		if until > 0 {
			waits = max(0, until-time.Since(t0))
		}
		select {
		case s := <-ch:
			recoger(s)
			if s.err != nil {
				var red net.Error
				if !errors.As(s.err, &red) { // un rechazo de la clave dice más que un «no contesta»
					reason = s.err
				}
			}
		case <-time.After(waits):
		case <-ctx.Done():
			return nil, "", ErrNoReply
		}
	}
}
