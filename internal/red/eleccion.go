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
type Intento struct {
	Red    string
	Abre   time.Duration
	Valida time.Duration
	Falla  bool
}

const (
	Esperar = -1
	Ninguno = -2
)

// Elegir decide con cuál quedarse. Si hay que esperar, dice hasta cuándo como mucho
// (0: hasta que pase algo). No tiene E/S ni reloj.
func Elegir(is []Intento, ahora time.Duration) (cual int, hasta time.Duration) {
	ts, tsAbre := Ninguno, pendiente
	for i, x := range is {
		if x.Falla {
			continue
		}
		if x.Red == Wifi && x.Valida != pendiente {
			return i, 0
		}
		if x.Red != Wifi {
			if x.Abre != pendiente && (tsAbre == pendiente || x.Abre < tsAbre) {
				tsAbre = x.Abre
			}
			if x.Valida != pendiente && (ts < 0 || x.Valida < is[ts].Valida) {
				ts = i
			}
		}
	}
	vivos := false
	for _, x := range is {
		if x.Falla {
			continue
		}
		if x.Red != Wifi {
			vivos = true
			continue
		}
		plazo := time.Duration(0) // sin Tailscale abierto, a la wifi se la espera
		switch {
		case x.Abre != pendiente && (tsAbre == pendiente || x.Abre <= tsAbre+margenWifi):
			plazo = x.Abre + margenClave
		case tsAbre != pendiente:
			plazo = tsAbre + margenWifi
		}
		if plazo == 0 || ahora < plazo {
			vivos = true
			if hasta == 0 || plazo != 0 && plazo > hasta {
				hasta = plazo
			}
			if ts >= 0 || plazo == 0 {
				ts = Esperar
			}
		}
	}
	switch {
	case ts >= 0:
		return ts, 0
	case ts == Esperar || vivos:
		return Esperar, hasta
	}
	return Ninguno, 0
}

// ErrSinRespuesta: el equipo no contesta por ninguna red.
var ErrSinRespuesta = errors.New("no contesta")

type suceso struct {
	i   int
	que int // 0 abre, 1 valida, 2 falla
	c   net.Conn
	err error
}

// Marcar prueba todas las direcciones a la vez y devuelve la mejor que supere
// validar, que comprueba la clave. Las demás se cierran.
func Marcar(ctx context.Context, dirs []string, validar func(context.Context, net.Conn) (net.Conn, error)) (net.Conn, string, error) {
	if len(dirs) == 0 {
		return nil, "", ErrSinRespuesta
	}
	ctx, fin := context.WithTimeout(ctx, plazoTotal)
	t0 := time.Now()
	ch := make(chan suceso, len(dirs)*2)
	is := make([]Intento, len(dirs))
	for i, d := range dirs {
		is[i] = Intento{Red: Nombre(d), Abre: pendiente, Valida: pendiente}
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
		switch s.que {
		case 0:
			is[s.i].Abre = time.Since(t0)
		case 1:
			is[s.i].Valida, abiertas[s.i] = time.Since(t0), s.c
			faltan--
		case 2:
			is[s.i].Falla = true
			faltan--
		}
	}
	// Al salir se cierran las que no se usan, también las que terminen después.
	usar := Ninguno
	defer func() {
		fin()
		for i, c := range abiertas {
			if c != nil && i != usar {
				c.Close()
			}
		}
		if faltan > 0 {
			n := faltan
			go func() {
				for n > 0 {
					if s := <-ch; s.que != 0 {
						n--
						if s.c != nil {
							s.c.Close()
						}
					}
				}
			}()
		}
	}()
	var motivo error
	for {
		cual, hasta := Elegir(is, time.Since(t0))
		if cual >= 0 {
			usar = cual
			return abiertas[cual], is[cual].Red, nil
		}
		if cual == Ninguno {
			if motivo == nil {
				motivo = ErrSinRespuesta
			}
			return nil, "", motivo
		}
		espera := plazoTotal
		if hasta > 0 {
			espera = max(0, hasta-time.Since(t0))
		}
		select {
		case s := <-ch:
			recoger(s)
			if s.err != nil {
				var red net.Error
				if !errors.As(s.err, &red) { // un rechazo de la clave dice más que un «no contesta»
					motivo = s.err
				}
			}
		case <-time.After(espera):
		case <-ctx.Done():
			return nil, "", ErrSinRespuesta
		}
	}
}
