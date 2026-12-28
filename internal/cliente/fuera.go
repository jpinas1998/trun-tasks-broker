package cliente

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
	maxGuardada  = 32 << 20
	verCopia     = 2 * time.Second  // la copia que pasa de aquí enseña su progreso (R-11)
	cadaCopia    = 10 * time.Second // en un terminal y para un agente: que no llene la pantalla
	margenSenal  = 5 * time.Second  // lo que se da a un Ctrl-C, y otro tanto después
	margenCierre = 15 * time.Second
)

// pasada es una ejecución del comando, aquí o en otro equipo.
type pasada struct {
	adm    daemon.Msg
	fuera  bool
	cod    int
	estado string // ok, fallido, timeout o cancelado
	res    *resultado.Digest
	inicio time.Time
	end    time.Time
	cmd    string
	salida *guardada // la que aún no se ha enseñado
	err    error     // no llegó a acabar

	rem     remoto.End
	rec     remoto.Collected
	commit  string
	datos   bool   // llegaron datos por una tubería que parecía vacía
	arranco bool   // el comando llegó a empezar
	huella  string // de la salida, para comparar dos sin analizador

	alta *daemon.Msg // con lo que se da de alta otra vez, si trund se reinicia
}

// donde corrió, con la red si no fue aquí (R-19).
func (p *pasada) donde() string {
	if p.adm.Network == "" {
		return p.adm.Machine
	}
	return p.adm.Machine + " por " + p.adm.Network
}

func (p *pasada) dura() time.Duration {
	return p.end.Sub(p.inicio) - time.Duration(p.rem.SyncMS+p.rem.DepsMS)*time.Millisecond
}

// abrirTunel pide a trund la conexión con el equipo que va a ejecutar.
func abrirTunel(id int) (*Connection, error) {
	c, r, err := preguntar(daemon.Msg{T: "tunnel", ID: id})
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
func (e *ejecucion) correrFuera(c *Connection, ch <-chan respuesta, m daemon.Msg, waits time.Duration) *pasada {
	p := &pasada{adm: m, fuera: true, inicio: time.Now()}
	argv := e.final(m.Cores)
	p.cmd = e.censor.Redact(shell.Join(append(slices.Clone(e.vars), argv...)))
	defer func() { p.end = time.Now() }()
	ruta := config.Path("logs", fmt.Sprintf("%d.log", m.ID))
	p.alta = e.deAlta(p, ruta, waits)
	t, err := abrirTunel(m.ID)
	if err != nil {
		p.err = fmt.Errorf("%w (%v)", remoto.ErrLost, err)
		return p
	}
	defer t.Close()

	reg, cerrar := e.registro(ruta)
	defer cerrar()
	_ = c.Send(daemon.Msg{T: "phase", Phase: "copiando", CmdFinal: p.cmd, Log: ruta})
	var sal, mal io.Writer = os.Stdout, os.Stderr
	if e.seGuarda(m.FirstRun) {
		p.salida = &guardada{alLlenar: func() {
			e.s.fase("aviso", campos{"id": m.ID, "maquina": m.Machine}, "  la salida pasa de %d MB: se ve ya, sin saber si vale", maxGuardada>>20)
		}}
		sal, mal = p.salida.canal(os.Stdout), p.salida.canal(os.Stderr)
	}

	tubo := remoto.NewPipe(t, t)
	ctx, parar := context.WithCancel(context.Background())
	defer parar()
	rel, _ := filepath.Rel(e.raiz, e.cwd)
	arranca := make(chan struct{})
	var dicho time.Duration
	l := &remoto.Launch{T: tubo, Peer: m.Key, Origin: e.origen, Output: io.MultiWriter(sal, mudo{reg}), Error: io.MultiWriter(mal, mudo{reg}),
		Order: remoto.Order{ID: m.ID, Root: e.raiz, Copy: e.copiaDe(), Cwd: rel, Argv: e.deVerdad(argv), Vars: e.deVerdad(e.vars), Environ: e.queViaja(), Umask: mascara(),
			Cores: m.Cores, Terminal: e.terminal, Quiet: e.callada, Deps: e.deps, ComesBack: e.salidas, Reports: e.informes, WholeOnes: e.conocidas, Repeats: e.repite},
		Tracked: func(rs []string) ([]string, error) { return e.origen.Tracked(ctx, rs...) },
		Secrets: e.censor.AddSecrets,
		OnCopy: func(n int64, desde time.Duration) {
			if desde < verCopia || dicho != 0 && desde > dicho && desde-dicho < cadaCopia {
				return
			}
			if dicho = desde; n < 0 {
				e.s.fase("sincronizacion", campos{"id": m.ID, "maquina": m.Machine, "leyendo": true, "ms": desde.Milliseconds()},
					"⇡ #%d se lee el proyecto para copiarlo a %s · %s", m.ID, m.Machine, texto.Duration(desde))
			} else {
				e.s.fase("sincronizacion", campos{"id": m.ID, "maquina": m.Machine, "bytes": n, "ms": desde.Milliseconds()},
					"⇡ #%d se copia el proyecto a %s · %s MB en %s", m.ID, m.Machine, texto.Decimal(float64(n)/(1<<20)), texto.Duration(desde))
			}
		},
		OnPhase: func(f remoto.Phase) {
			_ = c.Send(daemon.Msg{T: "phase", Phase: f.Phase})
			switch f.Phase {
			case remoto.PhaseInstalling:
				e.s.fase("dependencias", campos{"id": m.ID, "maquina": m.Machine, "comando": f.TextLine, "sync_ms": f.SyncMS},
					"⚙ #%d se instalan las dependencias en %s · %s", m.ID, m.Machine, f.TextLine)
			case remoto.PhaseRunning:
				p.arranco = true
				e.s.fase("sincronizacion", campos{"id": m.ID, "maquina": m.Machine, "ms": f.SyncMS, "hecho": true}, "")
				e.s.fase("dependencias", campos{"id": m.ID, "maquina": m.Machine, "ms": f.DepsMS, "hecho": true}, "")
				e.empieza(p, waits, f)
				close(arranca)
			}
		}}
	hecho := make(chan struct{})
	go func() {
		if err := e.origen.Note(ctx, m.Key, l.Order.Copy); err != nil { // para poder borrarla allí cuando sobre
			e.s.fase("aviso", campos{"id": m.ID, "detalle": err.Error()}, "")
		}
		p.rem, p.rec, p.err = l.Run(ctx)
		p.commit = l.Snapshot.Commit
		close(hecho)
	}()

	crudo := e.terminal.Input && (e.terminal.Output || e.terminal.Error)
	restaurar := func() {}
	defer func() { restaurar() }()
	var plazo, cierre <-chan time.Time
	var datos <-chan bool
	if e.callada {
		datos = vigilarEntrada()
	}
	forced := 0 // el código si lo paran desde aquí
	corre, cerrada := false, false
	terminar := func(estado string, cod int) {
		p.estado, forced = estado, cod
		if corre {
			_ = tubo.Send(remoto.TTerminate, nil)
			cierre = time.After(margenCierre)
		} else { // todavía copiando: no hay nada que terminar con calma
			parar()
			t.Close()
		}
	}
	for {
		select {
		case <-arranca:
			arranca, corre = nil, true
			if cerrada {
				_ = tubo.Send(remoto.TCloseInput, nil)
			}
			if e.o.Timeout > 0 {
				plazo = time.After(e.o.Timeout)
			}
			if crudo {
				restaurar = e.crudo(func(b []byte) { _ = tubo.Send(remoto.TKeys, b) })
			}
			e.terminal.OnChange(func(f, c uint16) {
				_ = tubo.SendJSON(remoto.TSize, map[string]uint16{"filas": f, "columnas": c})
			})
		case r := <-ch:
			if r.err != nil {
				e.perdido = true // el túnel pasa por el mismo trund: se corta solo
				t.Close()
			} else if r.m.T == "cancel" && p.estado == "" {
				terminar("cancelado", salidaCancelado)
			}
		case s := <-e.senales:
			n := s.(syscall.Signal)
			if !corre {
				terminar("cancelado", 128+int(n))
				continue
			}
			p.estado, forced = "cancelado", 128+int(n)
			_ = tubo.Send(remoto.TSignal, []byte{byte(n)})
			if cierre == nil {
				time.AfterFunc(margenSenal, func() { _ = tubo.Send(remoto.TTerminate, []byte{byte(margenSenal / time.Second)}) })
				cierre = time.After(margenSenal + margenCierre)
			}
		case <-plazo:
			plazo = nil
			terminar("timeout", ExitTimeout)
		case present := <-datos:
			if datos = nil; !present {
				if cerrada = true; corre { // antes de la orden, allí no se entendería
					_ = tubo.Send(remoto.TCloseInput, nil)
				}
				continue
			}
			p.datos = true
			parar()
			t.Close()
		case <-cierre:
			t.Close()
		case <-hecho:
			restaurar()
			switch {
			case p.estado == "timeout":
				p.cod, p.err = ExitTimeout, nil
			case p.estado != "":
				if p.cod, p.err = p.rem.Code, nil; p.cod == 0 {
					p.cod = forced
				}
			case p.err == nil:
				if p.cod, p.estado = p.rem.Code, "fallido"; p.cod == 0 {
					p.estado = "ok"
				}
			}
			return p
		}
	}
}

// empieza cuenta que el comando ya corre en otro equipo.
func (e *ejecucion) empieza(p *pasada, waits time.Duration, f remoto.Phase) {
	m := p.adm
	cambio := ""
	if p.cmd != e.censor.Redact(e.original) {
		cambio = " · " + p.cmd
	}
	if m.Before != "" {
		cambio += " · " + m.Before
	}
	e.s.fase("ejecucion", campos{"id": m.ID, "perfil": e.clase.Name, "maquina": m.Machine, "red": m.Network, "nucleos": m.Cores, "limite_so": m.Limit.TextLine, "comando": p.cmd},
		"▶ #%d %s · %s · %s · %s · espera %s · copia %s%s%s", m.ID, e.clase.Name, p.donde(), texto.Plural(m.Cores, "núcleo", "núcleos"), m.Limit.TextLine,
		texto.Duration(waits), texto.Duration(time.Duration(f.SyncMS)*time.Millisecond), conDeps(f.DepsMS), cambio)
	if p.salida != nil {
		e.s.fase("aviso", campos{"id": m.ID, "maquina": m.Machine, "estreno": true}, "  primera vez en %s: la salida se ve al terminar, cuando se sepa cuál vale", m.Machine)
	}
}

func conDeps(ms int64) string {
	if ms == 0 {
		return ""
	}
	return " · dependencias " + texto.Duration(time.Duration(ms)*time.Millisecond)
}

// guardada es la salida que se retiene mientras no se sabe cuál vale (R-31), en orden y
// por sus dos canales.
type guardada struct {
	mu       sync.Mutex
	trozos   []trozo
	n        int
	suelta   bool
	alLlenar func()
}

type trozo struct {
	a io.Writer
	b []byte
}

type canalGuardado struct {
	g *guardada
	a io.Writer
}

func (g *guardada) canal(a io.Writer) io.Writer { return canalGuardado{g, a} }

func (c canalGuardado) Write(b []byte) (int, error) {
	c.g.mu.Lock()
	defer c.g.mu.Unlock()
	if c.g.suelta {
		return c.a.Write(b)
	}
	c.g.trozos = append(c.g.trozos, trozo{c.a, bytes.Clone(b)})
	if c.g.n += len(b); c.g.n > maxGuardada { // más no se guarda: desde aquí se ve en directo
		if c.g.alLlenar != nil {
			c.g.alLlenar()
		}
		c.g.release()
	}
	return len(b), nil
}

func (g *guardada) release() {
	for _, t := range g.trozos {
		_, _ = t.a.Write(t.b)
	}
	g.trozos, g.suelta = nil, true
}

// ver enseña lo que se había guardado. Sin nada guardado no hace nada.
func (g *guardada) ver() {
	if g != nil {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.release()
	}
}

// mudo escribe sin que un fallo, como un disco lleno, llegue al comando.
type mudo struct{ w io.Writer }

func (m mudo) Write(b []byte) (int, error) {
	_, _ = m.w.Write(b)
	return len(b), nil
}

// etapa añade un tramo al recorrido del trabajo (R-19).
func (e *ejecucion) etapa(fase string, en daemon.Msg, d time.Duration, nota string) {
	e.recorrido = append(e.recorrido, historial.Stage{Phase: fase, Peer: en.Machine, Key: en.Key, MS: d.Milliseconds(), TextLine: nota})
}

// quedaron son los ficheros que el trabajo dejó allí y no han vuelto (R-18 y R-30).
func (p *pasada) quedaron(e *ejecucion, ignorados bool) (r []string) {
	present := slices.Concat(p.rem.Changed, p.rem.Added)
	if ignorados {
		present = append(present, p.rem.Ignored...)
	}
	for _, n := range present {
		n = strings.TrimSuffix(n, "/")
		vuelve := slices.ContainsFunc(slices.Concat(e.salidas, e.informes), func(s string) bool {
			s = strings.TrimSuffix(s, "/")
			ok, _ := filepath.Match(s, n)
			return ok || strings.HasPrefix(n, s+"/")
		})
		if !vuelve && !slices.Contains(r, n) {
			r = append(r, n)
		}
	}
	return r
}
