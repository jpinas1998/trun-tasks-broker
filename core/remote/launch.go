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

	"trun/core/mirror"
	"trun/core/suite"
)

// ErrLost: the other machine was lost before it said how it ended.
var ErrLost = errors.New("the connection was cut off")

// ErrHere: the copy cannot be made on this machine; sending it to another would make no
// difference.
type ErrHere struct{ Err error }

func (e ErrHere) Error() string { return e.Err.Error() }
func (e ErrHere) Unwrap() error { return e.Err }

// Launch is a job seen from whoever launches it.
type Launch struct {
	T      *Pipe
	Order  Order
	Origin mirror.Origin
	Peer   string // key of the one that runs it
	Output io.Writer
	Error  io.Writer

	OnCopy  func(sentOne int64, since time.Duration) // once a second, if it takes long; -1 while the project is being read
	Secrets func([]string)                           // those of the environment there, so as not to store them
	OnPhase func(Phase)
	Tracked func(paths []string) ([]string, error) // what git tracks is not overwritten
	OnSuite func(suite.Message)                    // what a run of a shared suite says (0015)
	Good    func() error                           // whether the copy just taken is any good; nil if any is

	Snapshot mirror.Snapshot // the one that was sent
	before   Before
}

// Run sends the copy, waits for the command and collects what it leaves.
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
	if l.Good != nil {
		if err = l.Good(); err != nil {
			return end, collected, ErrHere{err}
		}
	}
	read := time.Since(t0).Milliseconds() // it is part of the copy, not of the command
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
		case TSuite:
			var x suite.Message
			if json.Unmarshal(b, &x) == nil && l.OnSuite != nil {
				l.OnSuite(x)
			}
		case TStdout:
			if _, err := l.Output.Write(b); err != nil {
				_ = l.T.Send(TSignal, []byte{13}) // SIGPIPE: nobody reads any more, as without trun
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
				_, _ = io.Copy(io.Discard, r) // if it failed halfway, it must not get stuck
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

// sendTo sends only what the other machine is missing; if something failed there, the whole of
// it (R-22).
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
		counter := &account{w: l.T.Writer(TData)}
		hush := l.tellOthers(counter.n.Load)
		err := l.Origin.Pack(ctx, l.Snapshot.Commit, base, counter)
		hush()
		if counter.err != nil {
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

// tellOthers says every second how the copy is going, until what it returns is called.
func (l *Launch) tellOthers(n func() int64) (hush func()) {
	if l.OnCopy == nil {
		return func() {}
	}
	end, doneCh := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(doneCh)
		t0, ticker := time.Now(), time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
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
