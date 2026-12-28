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

	"trun/internal/config"
	"trun/internal/daemon"
	"trun/internal/historial"
	"trun/internal/remoto"
	"trun/internal/resultado"
	"trun/internal/shell"
	"trun/internal/texto"
)

const (
	maxHeld       = 32 << 20
	showCopyAfter = 2 * time.Second  // la copia que pasa de aquí enseña su progreso (R-11)
	everyCopy     = 10 * time.Second // en un terminal y para un agente: que no llene la pantalla
	signalGrace   = 5 * time.Second  // lo que se da a un Ctrl-C, y otro tanto después
	closeGrace    = 15 * time.Second
)

// pasada es una ejecución del comando, aquí o en otro equipo.
type round struct {
	adm    daemon.Msg
	away   bool
	code   int
	state  string // ok, fallido, timeout o cancelado
	res    *outcome.Digest
	began  time.Time
	end    time.Time
	cmd    string
	output *heldRun // la que aún no se ha enseñado
	err    error    // no llegó a acabar

	rem         remote.End
	collected   remote.Collected
	commit      string
	data        bool   // llegaron datos por una tubería que parecía vacía
	startMark   bool   // el comando llegó a empezar
	fingerprint string // de la salida, para comparar dos sin analizador

	joined *daemon.Msg // con lo que se da de alta otra vez, si trund se reinicia
}

// donde corrió, con la red si no fue aquí (R-19).
func (p *round) where() string {
	if p.adm.Network == "" {
		return p.adm.Machine
	}
	return p.adm.Machine + " por " + p.adm.Network
}

func (p *round) lasts() time.Duration {
	return p.end.Sub(p.began) - time.Duration(p.rem.SyncMS+p.rem.DepsMS)*time.Millisecond
}

// abrirTunel pide a trund la conexión con el equipo que va a ejecutar.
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

// correrFuera manda el trabajo al equipo que ha dado sitio y espera a que acabe.
func (e *execution) runAway(c *Connection, ch <-chan response, m daemon.Msg, waits time.Duration) *round {
	p := &round{adm: m, away: true, began: time.Now()}
	argv := e.final(m.Cores)
	p.cmd = e.censor.Redact(shell.Join(append(slices.Clone(e.vars), argv...)))
	defer func() { p.end = time.Now() }()
	path := config.Path("logs", fmt.Sprintf("%d.log", m.ID))
	p.joined = e.reRegister(p, path, waits)
	t, err := openTunnel(m.ID)
	if err != nil {
		p.err = fmt.Errorf("%w (%v)", remote.ErrLost, err)
		return p
	}
	defer t.Close()

	reg, shut := e.registry(path)
	defer shut()
	_ = c.Send(daemon.Msg{T: "phase", Phase: "copiando", CmdFinal: p.cmd, Log: path})
	var stdout, bad io.Writer = os.Stdout, os.Stderr
	if e.isHeld(m.FirstRun) {
		p.output = &heldRun{onFull: func() {
			e.s.phase("aviso", fields{"id": m.ID, "maquina": m.Machine}, "  la salida pasa de %d MB: se ve ya, sin saber si vale", maxHeld>>20)
		}}
		stdout, bad = p.output.channel(os.Stdout), p.output.channel(os.Stderr)
	}

	pipe := remote.NewPipe(t, t)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	rel, _ := filepath.Rel(e.root, e.cwd)
	starts := make(chan struct{})
	var said time.Duration
	l := &remote.Launch{T: pipe, Peer: m.Key, Origin: e.origin, Output: io.MultiWriter(stdout, mute{reg}), Error: io.MultiWriter(bad, mute{reg}),
		Order: remote.Order{ID: m.ID, Root: e.root, Copy: e.mirrorOf(), Cwd: rel, Argv: e.resolved(argv), Vars: e.resolved(e.vars), Environ: e.whatTravels(), Umask: mask(),
			Cores: m.Cores, Terminal: e.terminal, Quiet: e.quiet, Deps: e.deps, ComesBack: e.outputs, Reports: e.reports, WholeOnes: e.known, Repeats: e.repeats},
		Tracked: func(rs []string) ([]string, error) { return e.origin.Tracked(ctx, rs...) },
		Secrets: e.censor.AddSecrets,
		OnCopy: func(n int64, since time.Duration) {
			if since < showCopyAfter || said != 0 && since > said && since-said < everyCopy {
				return
			}
			if said = since; n < 0 {
				e.s.phase("sincronizacion", fields{"id": m.ID, "maquina": m.Machine, "leyendo": true, "ms": since.Milliseconds()},
					"⇡ #%d se lee el proyecto para copiarlo a %s · %s", m.ID, m.Machine, text.Duration(since))
			} else {
				e.s.phase("sincronizacion", fields{"id": m.ID, "maquina": m.Machine, "bytes": n, "ms": since.Milliseconds()},
					"⇡ #%d se copia el proyecto a %s · %s MB en %s", m.ID, m.Machine, text.Decimal(float64(n)/(1<<20)), text.Duration(since))
			}
		},
		OnPhase: func(f remote.Phase) {
			_ = c.Send(daemon.Msg{T: "phase", Phase: f.Phase})
			switch f.Phase {
			case remote.PhaseInstalling:
				e.s.phase("dependencias", fields{"id": m.ID, "maquina": m.Machine, "comando": f.TextLine, "sync_ms": f.SyncMS},
					"⚙ #%d se instalan las dependencias en %s · %s", m.ID, m.Machine, f.TextLine)
			case remote.PhaseRunning:
				p.startMark = true
				e.s.phase("sincronizacion", fields{"id": m.ID, "maquina": m.Machine, "ms": f.SyncMS, "hecho": true}, "")
				e.s.phase("dependencias", fields{"id": m.ID, "maquina": m.Machine, "ms": f.DepsMS, "hecho": true}, "")
				e.begins(p, waits, f)
				close(starts)
			}
		}}
	doneCh := make(chan struct{})
	go func() {
		if err := e.origin.Note(ctx, m.Key, l.Order.Copy); err != nil { // para poder borrarla allí cuando sobre
			e.s.phase("aviso", fields{"id": m.ID, "detalle": err.Error()}, "")
		}
		p.rem, p.collected, p.err = l.Run(ctx)
		p.commit = l.Snapshot.Commit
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
	forced := 0 // el código si lo paran desde aquí
	runs, closedOne := false, false
	terminate := func(state string, code int) {
		p.state, forced = state, code
		if runs {
			_ = pipe.Send(remote.TTerminate, nil)
			closing = time.After(closeGrace)
		} else { // todavía copiando: no hay nada que terminar con calma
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
				_ = pipe.SendJSON(remote.TSize, map[string]uint16{"filas": f, "columnas": c})
			})
		case r := <-ch:
			if r.err != nil {
				e.lost = true // el túnel pasa por el mismo trund: se corta solo
				t.Close()
			} else if r.m.T == "cancel" && p.state == "" {
				terminate("cancelado", exitCancelled)
			}
		case s := <-e.signalsOf:
			n := s.(syscall.Signal)
			if !runs {
				terminate("cancelado", 128+int(n))
				continue
			}
			p.state, forced = "cancelado", 128+int(n)
			_ = pipe.Send(remote.TSignal, []byte{byte(n)})
			if closing == nil {
				time.AfterFunc(signalGrace, func() { _ = pipe.Send(remote.TTerminate, []byte{byte(signalGrace / time.Second)}) })
				closing = time.After(signalGrace + closeGrace)
			}
		case <-deadline:
			deadline = nil
			terminate("timeout", ExitTimeout)
		case present := <-data:
			if data = nil; !present {
				if closedOne = true; runs { // antes de la orden, allí no se entendería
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
				p.code, p.err = ExitTimeout, nil
			case p.state != "":
				if p.code, p.err = p.rem.Code, nil; p.code == 0 {
					p.code = forced
				}
			case p.err == nil:
				if p.code, p.state = p.rem.Code, "fallido"; p.code == 0 {
					p.state = "ok"
				}
			}
			return p
		}
	}
}

// empieza cuenta que el comando ya corre en otro equipo.
func (e *execution) begins(p *round, waits time.Duration, f remote.Phase) {
	m := p.adm
	changedCh := ""
	if p.cmd != e.censor.Redact(e.original) {
		changedCh = " · " + p.cmd
	}
	if m.Before != "" {
		changedCh += " · " + m.Before
	}
	e.s.phase("ejecucion", fields{"id": m.ID, "perfil": e.class.Name, "maquina": m.Machine, "red": m.Network, "nucleos": m.Cores, "limite_so": m.Limit.TextLine, "comando": p.cmd},
		"▶ #%d %s · %s · %s · %s · espera %s · copia %s%s%s", m.ID, e.class.Name, p.where(), text.Plural(m.Cores, "núcleo", "núcleos"), m.Limit.TextLine,
		text.Duration(waits), text.Duration(time.Duration(f.SyncMS)*time.Millisecond), withDeps(f.DepsMS), changedCh)
	if p.output != nil {
		e.s.phase("aviso", fields{"id": m.ID, "maquina": m.Machine, "estreno": true}, "  primera vez en %s: la salida se ve al terminar, cuando se sepa cuál vale", m.Machine)
	}
}

func withDeps(ms int64) string {
	if ms == 0 {
		return ""
	}
	return " · dependencias " + text.Duration(time.Duration(ms)*time.Millisecond)
}

// guardada es la salida que se retiene mientras no se sabe cuál vale (R-31), en orden y
// por sus dos canales.
type heldRun struct {
	mu     sync.Mutex
	chunks []chunk
	n      int
	letGo  bool
	onFull func()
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
	if c.g.n += len(b); c.g.n > maxHeld { // más no se guarda: desde aquí se ve en directo
		if c.g.onFull != nil {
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

// ver enseña lo que se había guardado. Sin nada guardado no hace nada.
func (g *heldRun) show() {
	if g != nil {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.release()
	}
}

// mudo escribe sin que un fallo, como un disco lleno, llegue al comando.
type mute struct{ w io.Writer }

func (m mute) Write(b []byte) (int, error) {
	_, _ = m.w.Write(b)
	return len(b), nil
}

// etapa añade un tramo al recorrido del trabajo (R-19).
func (e *execution) stage(phase string, en daemon.Msg, d time.Duration, remark string) {
	e.journey = append(e.journey, history.Stage{Phase: phase, Peer: en.Machine, Key: en.Key, MS: d.Milliseconds(), TextLine: remark})
}

// quedaron son los ficheros que el trabajo dejó allí y no han vuelto (R-18 y R-30).
func (p *round) leftBehind(e *execution, ignored bool) (r []string) {
	present := slices.Concat(p.rem.Changed, p.rem.Added)
	if ignored {
		present = append(present, p.rem.Ignored...)
	}
	for _, n := range present {
		n = strings.TrimSuffix(n, "/")
		comesBack := slices.ContainsFunc(slices.Concat(e.outputs, e.reports), func(s string) bool {
			s = strings.TrimSuffix(s, "/")
			ok, _ := filepath.Match(s, n)
			return ok || strings.HasPrefix(n, s+"/")
		})
		if !comesBack && !slices.Contains(r, n) {
			r = append(r, n)
		}
	}
	return r
}
