package remote

import (
	"context"
	"errors"

	"trun/core/runners/pytest"
	"trun/core/suite"
)

// errNoHelp: that pytest does not load what trun adds, and it would run everything.
var errNoHelp = errors.New("its pytest cannot run a part of the suite")

func (e *executor) helps() bool { return e.o.Suite != nil && e.o.Suite.Helper }

// runSuite runs the command and, if it is a test suite that two machines may share, what goes with it
// (0015). run launches it with an environment; what it adds to the name of the unit is not repeated.
func (e *executor) runSuite(ctx context.Context, argv []string, dir string, env []string, run func(suffix string, env []string) (int, error)) (int, error) {
	o := e.o.Suite
	if o == nil || o.Words < 1 || o.Words > len(argv) || !pytest.Loads(ctx, argv[:o.Words], env, dir) {
		if e.helps() {
			return 0, errNoHelp
		}
		return run("", env)
	}
	says := func(x suite.Message) { _ = e.t.SendJSON(TSuite, x) }
	if o.Helper {
		h, err := suite.NewHelper(*o, says)
		if err != nil {
			return 0, err
		}
		defer h.Close()
		e.listens(h.Hear, nil)
		code, err := run("", h.Environ(env))
		if err == nil {
			h.Over(code)
		}
		return code, err
	}
	m, err := suite.NewMain(*o, says)
	if err != nil { // the suite goes on as always
		return run("", env)
	}
	defer m.Close()
	waits, cut := context.WithCancel(ctx)
	defer cut()
	e.listens(m.Hear, cut)
	code, err := run("", m.Environ(env))
	if err != nil {
		return code, err
	}
	used := e.used
	r := m.End(waits, code, func() bool {
		x, err := e.d.Look(ctx)
		return err != nil || len(x.Changed)+len(x.Added) > 0
	}, func() int {
		_ = e.t.SendJSON(TSuite, suite.Message{T: suite.Repeats})
		var again int
		if again, err = run("-again", m.Environ(env)); err == nil {
			used.Add(e.used)
			used.RanMS += e.used.RanMS
		}
		return again
	})
	e.used, e.end.Suite = used, &r
	return r.Code, err
}

func (e *executor) listens(hears func(suite.Message), cut func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.hears, e.cut = hears, cut; e.stopped && cut != nil {
		cut()
	}
}
