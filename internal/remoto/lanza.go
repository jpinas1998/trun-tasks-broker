package remoto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync/atomic"
	"time"

	"trun/internal/copia"
)

// ErrCorte: se perdió el otro equipo antes de que dijera cómo acabó.
var ErrCorte = errors.New("se cortó la conexión")

// ErrAqui: la copia no se puede hacer en este equipo; mandarla a otro daría lo mismo.
type ErrAqui struct{ Err error }

func (e ErrAqui) Error() string { return e.Err.Error() }
func (e ErrAqui) Unwrap() error { return e.Err }

// Lance es un trabajo visto desde quien lo lanza.
type Lance struct {
	T      *Tubo
	Orden  Orden
	Origin copia.Origin
	Equipo string // clave de quien lo ejecuta
	Salida io.Writer
	Error  io.Writer

	AlCopiar func(mandado int64, desde time.Duration) // una vez por segundo, si tarda; -1 mientras se lee el proyecto
	Secretos func([]string)                           // los del entorno de allí, para no guardarlos
	AlFase   func(Fase)
	Siguen   func(rutas []string) ([]string, error) // lo que git sigue no se sobrescribe

	Foto   copia.Foto // la que se mandó
	before Before
}

// Correr manda la copia, espera al comando y recoge lo que deja.
func (l *Lance) Correr(ctx context.Context) (end End, rec Recogido, err error) {
	t0 := time.Now()
	callar := l.contar(func() int64 { return -1 })
	if !l.Orden.Enteras {
		l.before = Mirar(l.Orden.Raiz, append(slices.Clone(l.Orden.Vuelve), l.Orden.Informes...))
	}
	l.Foto, err = l.Origin.Fotografiar(ctx)
	if callar(); err != nil {
		return end, rec, ErrAqui{err}
	}
	leer := time.Since(t0).Milliseconds() // es parte de la copia, no del comando
	if err = l.T.EnviarJSON(TOrden, l.Orden); err != nil {
		return end, rec, ErrCorte
	}
	type vuelta struct {
		rec Recogido
		err error
	}
	var datos *io.PipeWriter
	var vuelve chan vuelta
	defer func() {
		if datos != nil {
			datos.CloseWithError(ErrCorte)
			v := <-vuelve
			v.rec.Tirar()
		}
	}()
	for {
		tipo, b, e := l.T.Recibir()
		if e != nil {
			return end, rec, fmt.Errorf("%w (%v)", ErrCorte, e)
		}
		switch tipo {
		case TTiene:
			var t Tiene
			_ = json.Unmarshal(b, &t)
			if err := l.mandar(ctx, t); err != nil {
				return end, rec, err
			}
		case TFase:
			var f Fase
			if json.Unmarshal(b, &f) == nil && l.AlFase != nil {
				f.SyncMS += leer
				l.AlFase(f)
			}
			if f.Fase == FaseEjecutando && !l.Orden.Repite {
				_ = l.T.Enviar(TAdelante, nil)
			}
		case TSecretos:
			var ss []string
			if json.Unmarshal(b, &ss) == nil && l.Secretos != nil {
				l.Secretos(ss)
			}
		case TSalida:
			if _, err := l.Salida.Write(b); err != nil {
				_ = l.T.Enviar(TSenal, []byte{13}) // SIGPIPE: nadie lee ya, como sin trun
				l.Salida = io.Discard
			}
		case TError:
			_, _ = l.Error.Write(b)
		case TRaices:
			var raices []string
			_ = json.Unmarshal(b, &raices)
			r, w := io.Pipe()
			datos, vuelve = w, make(chan vuelta, 1)
			go func() {
				rec, err := recoger(l.Orden.Raiz, raices, l.Orden.Enteras, l.before, l.Siguen, r)
				_, _ = io.Copy(io.Discard, r) // si falló a medias, que no se atasque
				vuelve <- vuelta{rec, err}
			}()
		case TDatos:
			if datos != nil {
				_, _ = datos.Write(b)
			}
		case TFinDatos:
			if datos != nil {
				datos.Close()
				v := <-vuelve
				datos = nil
				rec, rec.Error = v.rec, v.err
			}
		case TFin:
			if err := json.Unmarshal(b, &end); err != nil {
				return end, rec, ErrCorte
			}
			end.SyncMS += leer
			if end.NoFallback != "" && rec.Error == nil {
				rec.Error = errors.New(end.NoFallback)
			}
			_ = l.T.Enviar(TAdios, nil)
			return end, rec, nil
		}
	}
}

// mandar envía solo lo que le falta al otro equipo; si allí algo falló, entera (R-22).
func (l *Lance) mandar(ctx context.Context, t Tiene) error {
	c := Copia{Commit: l.Foto.Commit, Excluye: l.Foto.Excluye, Rama: l.Foto.Rama, Entera: t.Error != "", Datos: t.Commit != l.Foto.Commit}
	base := ""
	if !c.Entera && c.Datos && l.Origin.Tiene(ctx, t.Commit) {
		base = t.Commit
	}
	if err := l.T.EnviarJSON(TCopia, c); err != nil {
		return ErrCorte
	}
	if c.Datos {
		cu := &cuenta{w: l.T.Escritor(TDatos)}
		callar := l.contar(cu.n.Load)
		err := l.Origin.Empaquetar(ctx, l.Foto.Commit, base, cu)
		callar()
		if cu.err != nil {
			return ErrCorte
		}
		if err != nil {
			return ErrAqui{err}
		}
		if l.T.Enviar(TFinDatos, nil) != nil {
			return ErrCorte
		}
	}
	return l.Origin.Entregada(ctx, l.Equipo, l.Foto.Commit)
}

// contar dice cada segundo cómo va la copia, hasta que se llama a lo que devuelve.
func (l *Lance) contar(n func() int64) (callar func()) {
	if l.AlCopiar == nil {
		return func() {}
	}
	end, hecho := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(hecho)
		t0, tic := time.Now(), time.NewTicker(time.Second)
		defer tic.Stop()
		for {
			select {
			case <-tic.C:
				l.AlCopiar(n(), time.Since(t0))
			case <-end:
				return
			}
		}
	}()
	return func() { close(end); <-hecho }
}

type cuenta struct {
	w   io.Writer
	n   atomic.Int64
	err error
}

func (c *cuenta) Write(b []byte) (int, error) {
	n, err := c.w.Write(b)
	c.n.Add(int64(n))
	if err != nil {
		c.err = err
	}
	return n, err
}
