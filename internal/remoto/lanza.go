package remote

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
	Origin mirror.Origin
	Peer   string // clave de quien lo ejecuta
	Output io.Writer
	Error  io.Writer

	OnCopy  func(sentOne int64, since time.Duration) // una vez por segundo, si tarda; -1 mientras se lee el proyecto
	Secrets func([]string)                           // los del entorno de allí, para no guardarlos
	OnPhase func(Phase)
	Tracked func(paths []string) ([]string, error) // lo que git sigue no se sobrescribe

	Snapshot mirror.Snapshot // la que se mandó
	before   Before
}

// Correr manda la copia, espera al comando y recoge lo que deja.
func (l *Launch) Run(ctx context.Context) (end End, collected Collected, err error) {
	t0 := time.Now()
	hush := l.tellOthers(func() int64 { return -1 })
	if !l.Order.WholeOnes {
		l.before = Look(l.Order.Root, append(slices.Clone(l.Order.ComesBack), l.Order.Reports...))
	}
	l.Snapshot, err = l.Origin.TakeSnapshot(ctx)
	if hush(); err != nil {
		return end, collected, ErrHere{err}
	}
	read := time.Since(t0).Milliseconds() // es parte de la copia, no del comando
	if err = l.T.SendJSON(TOrder, l.Order); err != nil {
		return end, collected, ErrLost
	}
	type fallback struct {
		collected Collected
		err       error
	}
	var data *io.PipeWriter
	var comesBack chan fallback
	defer func() {
		if data != nil {
			data.CloseWithError(ErrLost)
			v := <-comesBack
			v.collected.Discard()
		}
	}()
	for {
		kind, b, e := l.T.Receive()
		if e != nil {
			return end, collected, fmt.Errorf("%w (%v)", ErrLost, e)
		}
		switch kind {
		case THas:
			var t Has
			_ = json.Unmarshal(b, &t)
			if err := l.sendTo(ctx, t); err != nil {
				return end, collected, err
			}
		case TPhase:
			var f Phase
			if json.Unmarshal(b, &f) == nil && l.OnPhase != nil {
				f.SyncMS += read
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
			var roots []string
			_ = json.Unmarshal(b, &roots)
			r, w := io.Pipe()
			data, comesBack = w, make(chan fallback, 1)
			go func() {
				collected, err := collect(l.Order.Root, roots, l.Order.WholeOnes, l.before, l.Tracked, r)
				_, _ = io.Copy(io.Discard, r) // si falló a medias, que no se atasque
				comesBack <- fallback{collected, err}
			}()
		case TData:
			if data != nil {
				_, _ = data.Write(b)
			}
		case TDataEnd:
			if data != nil {
				data.Close()
				v := <-comesBack
				data = nil
				collected, collected.Error = v.collected, v.err
			}
		case TEnd:
			if err := json.Unmarshal(b, &end); err != nil {
				return end, collected, ErrLost
			}
			end.SyncMS += read
			if end.NoFallback != "" && collected.Error == nil {
				collected.Error = errors.New(end.NoFallback)
			}
			_ = l.T.Send(TBye, nil)
			return end, collected, nil
		}
	}
}

// mandar envía solo lo que le falta al otro equipo; si allí algo falló, entera (R-22).
func (l *Launch) sendTo(ctx context.Context, t Has) error {
	c := Copy{Commit: l.Snapshot.Commit, Excludes: l.Snapshot.Excludes, Branch: l.Snapshot.Branch, Whole: t.Error != "", HasData: t.Commit != l.Snapshot.Commit}
	base := ""
	if !c.Whole && c.HasData && l.Origin.Has(ctx, t.Commit) {
		base = t.Commit
	}
	if err := l.T.SendJSON(TCopy, c); err != nil {
		return ErrLost
	}
	if c.HasData {
		cu := &account{w: l.T.Writer(TData)}
		hush := l.tellOthers(cu.n.Load)
		err := l.Origin.Pack(ctx, l.Snapshot.Commit, base, cu)
		hush()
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
func (l *Launch) tellOthers(n func() int64) (hush func()) {
	if l.OnCopy == nil {
		return func() {}
	}
	end, doneCh := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(doneCh)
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
	return func() { close(end); <-doneCh }
}

type account struct {
	w   io.Writer
	n   atomic.Int64
	err error
}

func (c *account) Write(b []byte) (int, error) {
	n, err := c.w.Write(b)
	c.n.Add(int64(n))
	if err != nil {
		c.err = err
	}
	return n, err
}
