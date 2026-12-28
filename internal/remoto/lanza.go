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
var ErrLost = errors.New("se cortó la conexión")

// ErrAqui: la copia no se puede hacer en este equipo; mandarla a otro daría lo mismo.
type ErrHere struct{ Err error }

func (e ErrHere) Error() string { return e.Err.Error() }
func (e ErrHere) Unwrap() error { return e.Err }

// Lance es un trabajo visto desde quien lo lanza.
type Launch struct {
	T      *Pipe
	Order  Order
	Origin copia.Origin
	Peer   string // clave de quien lo ejecuta
	Output io.Writer
	Error  io.Writer

	OnCopy  func(mandado int64, desde time.Duration) // una vez por segundo, si tarda; -1 mientras se lee el proyecto
	Secrets func([]string)                           // los del entorno de allí, para no guardarlos
	OnPhase func(Phase)
	Tracked func(rutas []string) ([]string, error) // lo que git sigue no se sobrescribe

	Snapshot copia.Snapshot // la que se mandó
	before   Before
}

// Correr manda la copia, espera al comando y recoge lo que deja.
func (l *Launch) Run(ctx context.Context) (end End, rec Collected, err error) {
	t0 := time.Now()
	callar := l.contar(func() int64 { return -1 })
	if !l.Order.WholeOnes {
		l.before = Look(l.Order.Root, append(slices.Clone(l.Order.ComesBack), l.Order.Reports...))
	}
	l.Snapshot, err = l.Origin.TakeSnapshot(ctx)
	if callar(); err != nil {
		return end, rec, ErrHere{err}
	}
	leer := time.Since(t0).Milliseconds() // es parte de la copia, no del comando
	if err = l.T.SendJSON(TOrder, l.Order); err != nil {
		return end, rec, ErrLost
	}
	type vuelta struct {
		rec Collected
		err error
	}
	var datos *io.PipeWriter
	var vuelve chan vuelta
	defer func() {
		if datos != nil {
			datos.CloseWithError(ErrLost)
			v := <-vuelve
			v.rec.Discard()
		}
	}()
	for {
		tipo, b, e := l.T.Receive()
		if e != nil {
			return end, rec, fmt.Errorf("%w (%v)", ErrLost, e)
		}
		switch tipo {
		case THas:
			var t Has
			_ = json.Unmarshal(b, &t)
			if err := l.mandar(ctx, t); err != nil {
				return end, rec, err
			}
		case TPhase:
			var f Phase
			if json.Unmarshal(b, &f) == nil && l.OnPhase != nil {
				f.SyncMS += leer
				l.OnPhase(f)
			}
			if f.Phase == PhaseRunning && !l.Order.Repeats {
				_ = l.T.Send(TProceed, nil)
			}
		case TSecrets:
			var ss []string
			if json.Unmarshal(b, &ss) == nil && l.Secrets != nil {
				l.Secrets(ss)
			}
		case TStdout:
			if _, err := l.Output.Write(b); err != nil {
				_ = l.T.Send(TSignal, []byte{13}) // SIGPIPE: nadie lee ya, como sin trun
				l.Output = io.Discard
			}
		case TStderr:
			_, _ = l.Error.Write(b)
		case TRoots:
			var raices []string
			_ = json.Unmarshal(b, &raices)
			r, w := io.Pipe()
			datos, vuelve = w, make(chan vuelta, 1)
			go func() {
				rec, err := recoger(l.Order.Root, raices, l.Order.WholeOnes, l.before, l.Tracked, r)
				_, _ = io.Copy(io.Discard, r) // si falló a medias, que no se atasque
				vuelve <- vuelta{rec, err}
			}()
		case TData:
			if datos != nil {
				_, _ = datos.Write(b)
			}
		case TDataEnd:
			if datos != nil {
				datos.Close()
				v := <-vuelve
				datos = nil
				rec, rec.Error = v.rec, v.err
			}
		case TEnd:
			if err := json.Unmarshal(b, &end); err != nil {
				return end, rec, ErrLost
			}
			end.SyncMS += leer
			if end.NoFallback != "" && rec.Error == nil {
				rec.Error = errors.New(end.NoFallback)
			}
			_ = l.T.Send(TBye, nil)
			return end, rec, nil
		}
	}
}

// mandar envía solo lo que le falta al otro equipo; si allí algo falló, entera (R-22).
func (l *Launch) mandar(ctx context.Context, t Has) error {
	c := Copy{Commit: l.Snapshot.Commit, Excludes: l.Snapshot.Excludes, Branch: l.Snapshot.Branch, Whole: t.Error != "", HasData: t.Commit != l.Snapshot.Commit}
	base := ""
	if !c.Whole && c.HasData && l.Origin.Has(ctx, t.Commit) {
		base = t.Commit
	}
	if err := l.T.SendJSON(TCopy, c); err != nil {
		return ErrLost
	}
	if c.HasData {
		cu := &cuenta{w: l.T.Writer(TData)}
		callar := l.contar(cu.n.Load)
		err := l.Origin.Pack(ctx, l.Snapshot.Commit, base, cu)
		callar()
		if cu.err != nil {
			return ErrLost
		}
		if err != nil {
			return ErrHere{err}
		}
		if l.T.Send(TDataEnd, nil) != nil {
			return ErrLost
		}
	}
	return l.Origin.Delivered(ctx, l.Peer, l.Snapshot.Commit)
}

// contar dice cada segundo cómo va la copia, hasta que se llama a lo que devuelve.
func (l *Launch) contar(n func() int64) (callar func()) {
	if l.OnCopy == nil {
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
				l.OnCopy(n(), time.Since(t0))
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
