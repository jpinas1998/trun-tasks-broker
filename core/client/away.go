package client

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"trun/core/commands"
	"trun/core/daemon"
	"trun/core/history"
	"trun/core/outcome"
	"trun/core/process"
	"trun/core/remote"
	"trun/core/shell"
	"trun/core/suite"
	"trun/core/text"
)

const (
	maxHeld       = 32 << 20
	showCopyAfter = 2 * time.Second  // a copy that goes over this shows its progress (R-11)
	everyCopy     = 10 * time.Second // on a terminal and for an agent: it must not fill the screen
	signalGrace   = 5 * time.Second  // what a Ctrl-C is given, and as much again afterwards
	closeGrace    = 15 * time.Second
)

// round is one execution of the command, here or on another machine.
type round struct {
	admission daemon.Msg
	away      bool
	code      int
	state     string // ok, failed, timeout or cancelled
	res       *outcome.Digest
	began     time.Time
	end       time.Time
	cmd       string
	output    *heldRun // the one not shown yet
	err       error    // it did not get to the end

	ended       remote.End
	collected   remote.Collected
	commit      string
	sameCode    bool     // here: the code was the same as in the one that came from another machine
	data        bool     // data came through a pipe that looked empty
	startMark   bool     // the command got to start
	met         *around  // nil if it is not known, or it does not matter
	fingerprint string   // of the output, to compare two without a parser
	names       []string // of the files of the project when it started, if the cores may be to blame (0011, R-7)

	suite   *suite.Outcome // of a pytest that another machine may have helped with (0015)
	help    *history.Help  // that machine, if it ran any of its files
	sharing *sharing

	joined *daemon.Msg  // what it registers again with, if trund restarts
	used   process.Used // zero if it could not be measured
}

// where it ran, with the network if it was not here (R-19).
func (p *round) where() string {
	if p.admission.Network == "" {
		return p.admission.Machine
	}
	return p.admission.Machine + " over " + p.admission.Network
}

func (p *round) lasts() time.Duration {
	return p.end.Sub(p.began) - time.Duration(p.ended.SyncMS+p.ended.DepsMS)*time.Millisecond
}

// openTunnel asks trund for the connection with the machine that is going to run it.
func openTunnel(id int) (*Connection, error) {
	c, r, err := query(daemon.Msg{T: "tunnel", ID: id})
	if err != nil {
		return nil, err
	}
	if r.T != "ok" {
		c.Close()
		return nil, errors.New(r.Error)
	}
	return c, nil
}

// runAway sends the job to the machine that has given room and waits for it to end.
func (e *execution) runAway(c *Connection, ch <-chan response, m daemon.Msg, waits time.Duration) *round {
	p := &round{admission: m, away: true, names: e.namesBefore(m), began: time.Now()}
	argv := e.final(m.Cores)
	p.cmd = e.censor.Redact(shell.Join(append(slices.Clone(e.vars), argv...)))
	defer func() {
		p.end, p.used = time.Now(), p.ended.Used
		e.ran(p)
	}()
	path := logPath(m.ID)
	p.joined = e.reRegister(p, path, waits)
	t, err := openTunnel(m.ID)
	if err != nil {
		p.err = fmt.Errorf("%w (%v)", remote.ErrLost, err)
		return p
	}
	defer t.Close()

	reg, shut := e.openLog(path)
	defer shut()
	_ = c.Send(daemon.Msg{T: "phase", Phase: "copying", CmdFinal: p.cmd, Log: path})
	var stdout, bad io.Writer = os.Stdout, os.Stderr
	firstRun := e.isHeld(m.FirstRun)
	if firstRun || e.holdsHere() && !e.usage.Types {
		stdout, bad = e.hold(p)
	}

	pipe := remote.NewPipe(t, t)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	order := e.order(m.ID, m.Cores, argv)
	order.Terminal, order.Quiet, order.ComesBack, order.Reports, order.WholeOnes, order.Repeats = e.terminal, e.quiet, e.outputs, e.reports, e.known, e.repeats
	var s *sharing
	if order.Suite = e.mayShare(m); order.Suite != nil {
		s = e.sharing(m, order.Suite, p.began)
		s.to = func(x suite.Message) { _ = pipe.SendJSON(remote.TSuite, x) }
	}
	starts := make(chan struct{})
	var said time.Duration
	l := &remote.Launch{T: pipe, Peer: m.Key, Origin: e.origin, Output: io.MultiWriter(stdout, mute{reg}), Error: io.MultiWriter(bad, mute{reg}),
		Order:   order,
		Tracked: func(rs []string) ([]string, error) { return e.origin.Tracked(ctx, rs...) },
		Secrets: e.censor.AddSecrets,
		OnCopy: func(n int64, since time.Duration) {
			if since < showCopyAfter || said != 0 && since > said && since-said < everyCopy {
				return
			}
			if said = since; n < 0 {
				e.s.phase("sync", fields{"id": m.ID, "machine": m.Machine, "reading": true, "ms": since.Milliseconds()},
					"⇡ #%d reading the project to copy it to %s · %s", m.ID, m.Machine, text.Duration(since))
			} else {
				e.s.phase("sync", fields{"id": m.ID, "machine": m.Machine, "bytes": n, "ms": since.Milliseconds()},
					"⇡ #%d copying the project to %s · %s MB in %s", m.ID, m.Machine, text.Decimal(float64(n)/(1<<20)), text.Duration(since))
			}
		},
		OnPhase: func(f remote.Phase) {
			_ = c.Send(daemon.Msg{T: "phase", Phase: f.Phase})
			switch f.Phase {
			case remote.PhaseInstalling:
				if f.Reuses {
					e.s.phase("dependencies", fields{"id": m.ID, "machine": m.Machine, "reuses": !f.Waits, "waits": f.Waits, "sync_ms": f.SyncMS},
						"⚙ #%d %s, on %s", m.ID, f.TextLine, m.Machine)
					return
				}
				e.s.phase("dependencies", fields{"id": m.ID, "machine": m.Machine, "command_line": f.TextLine, "sync_ms": f.SyncMS},
					"⚙ #%d installing the dependencies on %s · %s", m.ID, m.Machine, f.TextLine)
			case remote.PhaseRunning:
				p.startMark = true
				e.s.phase("sync", fields{"id": m.ID, "machine": m.Machine, "ms": f.SyncMS, "done": true}, "")
				e.s.phase("dependencies", fields{"id": m.ID, "machine": m.Machine, "ms": f.DepsMS, "done": true}, "")
				e.begins(p, waits, f, firstRun)
				close(starts)
			}
		}}
	if s != nil {
		l.OnSuite = s.hear
	}
	defer func() {
		s.close()
		p.sharing = s
	}()
	doneCh := make(chan struct{})
	go func() {
		if err := e.origin.Note(ctx, m.Key, l.Order.Copy); err != nil { // to be able to delete it there when it is surplus
			e.s.phase("notice", fields{"id": m.ID, "detail": err.Error()}, "")
		}
		p.ended, p.collected, p.err = l.Run(ctx)
		p.commit, p.suite = l.Snapshot.Commit, p.ended.Suite
		close(doneCh)
	}()

	raw := e.terminal.Input && (e.terminal.Output || e.terminal.Error)
	restore := func() {}
	defer func() { restore() }()
	var deadline, closing <-chan time.Time
	var data <-chan bool
	if e.quiet {
		data = watchInput()
	}
	forced := 0 // the code if it is stopped from here
	runs, closedOne := false, false
	terminate := func(state string, code int) {
		p.state, forced = state, code
		if runs {
			_ = pipe.Send(remote.TTerminate, nil)
			closing = time.After(closeGrace)
		} else { // still copying: there is nothing to end calmly
			stop()
			t.Close()
		}
	}
	for {
		select {
		case <-starts:
			starts, runs = nil, true
			if closedOne {
				_ = pipe.Send(remote.TCloseInput, nil)
			}
			if e.o.Timeout > 0 {
				deadline = time.After(e.o.Timeout)
			}
			if raw {
				restore = e.raw(func(b []byte) { _ = pipe.Send(remote.TKeys, b) })
			}
			e.terminal.OnChange(func(f, c uint16) {
				_ = pipe.SendJSON(remote.TSize, map[string]uint16{"rows": f, "columns": c})
			})
		case r := <-ch:
			if r.err != nil {
				e.lost = true // the tunnel goes through the same trund: it is cut off on its own
				t.Close()
			} else if r.m.T == "cancel" && p.state == "" {
				terminate("cancelled", exitCancelled)
			}
		case s := <-e.signalsOf:
			n := s.(syscall.Signal)
			if !runs {
				terminate("cancelled", 128+int(n))
				continue
			}
			p.state, forced = "cancelled", 128+int(n)
			_ = pipe.Send(remote.TSignal, []byte{byte(n)})
			if closing == nil {
				time.AfterFunc(signalGrace, func() { _ = pipe.Send(remote.TTerminate, []byte{byte(signalGrace / time.Second)}) })
				closing = time.After(signalGrace + closeGrace)
			}
		case <-deadline:
			deadline = nil
			terminate("timeout", commands.ExitTimeout)
		case present := <-data:
			if data = nil; !present {
				if closedOne = true; runs { // before the order, it would not be understood there
					_ = pipe.Send(remote.TCloseInput, nil)
				}
				continue
			}
			p.data = true
			stop()
			t.Close()
		case <-closing:
			t.Close()
		case <-doneCh:
			restore()
			switch {
			case p.state == "timeout":
				p.code, p.err = commands.ExitTimeout, nil
			case p.state != "":
				if p.code, p.err = p.ended.Code, nil; p.code == 0 {
					p.code = forced
				}
			case p.err == nil:
				if p.code, p.state = p.ended.Code, "failed"; p.code == 0 {
					p.state = "ok"
				} else if e.interrupted.Load() {
					p.state = "cancelled"
				}
			}
			return p
		}
	}
}

// begins tells that the command is already running on another machine.
func (e *execution) begins(p *round, waits time.Duration, f remote.Phase, firstRun bool) {
	m := p.admission
	changedCh := ""
	if p.cmd != e.censor.Redact(e.original) {
		changedCh = " · " + p.cmd
	}
	if m.Before != "" {
		changedCh += " · " + m.Before
	}
	e.s.phase("run", fields{"id": m.ID, "profile": e.class.Name, "machine": m.Machine, "network": m.Network, "cores": m.Cores, "os_limit": m.Limit.TextLine, "command_line": p.cmd},
		"▶ #%d %s · %s · %s · %s · waited %s · copy %s%s%s", m.ID, e.class.Name, p.where(), text.Plural(m.Cores, "core", "cores"), m.Limit.TextLine,
		text.Duration(waits), text.Duration(time.Duration(f.SyncMS)*time.Millisecond), withDeps(f.DepsMS), changedCh)
	if firstRun {
		e.s.phase("notice", fields{"id": m.ID, "machine": m.Machine, "first_run": true}, "  first time on %s: the output is shown at the end, once it is known which one counts", m.Machine)
	} else if p.output != nil {
		e.saysHeld(m.ID)
	}
}

// hold keeps the output of a run until it is known whether it counts.
func (e *execution) hold(p *round) (stdout, stderr io.Writer) {
	m := p.admission
	p.output = &heldRun{onFull: func() {
		e.s.phase("notice", fields{"id": m.ID, "machine": m.Machine}, "  the output goes over %d MB: it is shown now, without knowing whether it counts", maxHeld>>20)
	}}
	return p.output.channel(os.Stdout), p.output.channel(os.Stderr)
}

func (e *execution) saysHeld(id int) {
	e.s.phase("notice", fields{"id": id, "held": true}, "  the output is shown at the end; meanwhile: trun logs %d -f", id)
}

func withDeps(ms int64) string {
	if ms == 0 {
		return ""
	}
	return " · dependencies " + text.Duration(time.Duration(ms)*time.Millisecond)
}

// heldRun is the output held back while it is not known which one counts (R-31), in order and
// over its two streams.
type heldRun struct {
	mu     sync.Mutex
	chunks []chunk
	n      int
	letGo  bool
	over   bool // it did not fit, and part of it has already been seen
	onFull func()
}

// spilled says whether part of it was seen before knowing if it counted.
func (g *heldRun) spilled() bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.over
}

type chunk struct {
	a io.Writer
	b []byte
}

type heldChannel struct {
	g *heldRun
	a io.Writer
}

func (g *heldRun) channel(a io.Writer) io.Writer { return heldChannel{g, a} }

func (c heldChannel) Write(b []byte) (int, error) {
	c.g.mu.Lock()
	defer c.g.mu.Unlock()
	if c.g.letGo {
		return c.a.Write(b)
	}
	c.g.chunks = append(c.g.chunks, chunk{c.a, bytes.Clone(b)})
	if c.g.n += len(b); c.g.n > maxHeld { // no more is kept: from here on it is seen live
		if c.g.over = true; c.g.onFull != nil {
			c.g.onFull()
		}
		c.g.release()
	}
	return len(b), nil
}

func (g *heldRun) release() {
	for _, t := range g.chunks {
		_, _ = t.a.Write(t.b)
	}
	g.chunks, g.letGo = nil, true
}

// show shows what had been kept. With nothing kept it does nothing.
func (g *heldRun) show() {
	if g != nil {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.release()
	}
}

// mute writes without letting a failure, such as a full disk, reach the command.
type mute struct{ w io.Writer }

func (m mute) Write(b []byte) (int, error) {
	_, _ = m.w.Write(b)
	return len(b), nil
}

// stage adds a stretch to the job's journey (R-19).
func (e *execution) stage(phase string, en daemon.Msg, d time.Duration, remark string) {
	e.journey = append(e.journey, history.Stage{Phase: phase, Peer: en.Machine, Key: en.Key, MS: d.Milliseconds(), TextLine: remark})
}

// covers says whether a file is among some outputs.
func covers(outputs []string, n string) bool {
	return slices.ContainsFunc(outputs, func(s string) bool {
		s = strings.TrimSuffix(s, "/")
		ok, _ := filepath.Match(s, n)
		return ok || strings.HasPrefix(n, s+"/")
	})
}

// leftBehind are the files the job left there and that have not come back (R-18 and R-30).
func (p *round) leftBehind(e *execution, ignored bool) (r []string) {
	present := slices.Concat(p.ended.Changed, p.ended.Added)
	if ignored {
		present = append(present, p.ended.Ignored...)
	}
	for _, n := range present {
		n = strings.TrimSuffix(n, "/")
		if !covers(slices.Concat(e.outputs, e.reports), n) && !slices.Contains(r, n) {
			r = append(r, n)
		}
	}
	return r
}
