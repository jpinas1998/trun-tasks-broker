// Package daemon es trund: un proceso por máquina que decide cuándo arranca
// cada trabajo. Los clientes hablan con él por un socket Unix y ejecutan ellos
// mismos el comando; la concesión de núcleos dura lo que dure su conexión.
package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"trun/internal/canal"
	"trun/internal/config"
	"trun/internal/historial"
	"trun/internal/plan"
	"trun/internal/proc"
	"trun/internal/programas"
	"trun/internal/sistema"
	"trun/internal/version"
	"trun/internal/vincular"
)

const (
	tictac     = 500 * time.Millisecond // RF-13 a RF-16: cada cuánto se reevalúa
	vuelven    = 10                     // tics que se espera a lo que estaba en marcha
	avisarCola = 15 * time.Second       // RF-03
)

type trabajo struct {
	reg     historial.Job
	pedido  *Request
	plan    *plan.Job
	cx      *conexion
	vivo    *canal.Live // la reserva en el equipo que lo ejecuta, si no es este
	pid     int
	arranco int64 // marca de inicio de pid, por si el sistema lo reutiliza

	posicion int // la última que se dijo; -1, ninguna
	avisado  time.Time
	reason   string // último motivo registrado
}

type conexion struct {
	net.Conn
	mu sync.Mutex
}

func (c *conexion) enviar(m Msg) {
	b, err := json.Marshal(m)
	if err != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// Un cliente parado (Ctrl-Z) no puede bloquear al daemon.
	_ = c.SetWriteDeadline(time.Now().Add(time.Second))
	_, _ = c.Write(append(b, '\n'))
}

type Daemon struct {
	mu       sync.Mutex
	cfg      config.Global
	plan     *plan.Plan
	local    *plan.Machine
	caps     []string
	jobs     map[int]*trabajo
	hist     *historial.DB
	ultimoID int // solo si no hay historial
	reg      *registro
	cpu      sistema.CPU
	end      chan struct{}
	arranque time.Time

	red         *vincular.Manager // nil si la conexión entre equipos no pudo prepararse
	lejos       map[string]*lejano
	fallosAct   map[string]string // por qué no se pudo actualizar con cada equipo
	actuando    map[string]bool   // con cuáles se está actualizando
	ajenos      map[plan.Key]*ajeno
	serie       int
	sabe        *sabe
	entorno     []string // lo que ve el terminal de la persona; nil hasta que se lee
	disco       int64
	cambio      chan struct{}
	releer      chan struct{} // el entorno del terminal, sin esperar a la hora
	limpiando   sync.Mutex
	vistos      []vincular.Neighbour // la última lista de equipos que se pueden vincular
	renovando   string               // con cuál, si se está cambiando este programa
	ajustes     sync.Mutex           // antes que mu: un cambio del panel no se cruza con la lectura de config.toml
	marcaConfig string               // cómo estaba config.toml la última vez que se leyó
	errorConfig string
	leida       map[string]string // los ajustes comunes que dice config.toml

	dias       [2]int // los que se usan para limpiar salidas y copias (0004, R-25)
	limpieza   *Cleanup
	hora       horaCPU
	ram        [2]int64
	claude     Claude
	arranca    string
	sinSesion  string
	terminados int // cambia cuando hay algo nuevo en el historial
	fichas     map[string]chan int
	faltan     []int           // en marcha al arrancar, y aún no han vuelto (RF-99)
	cerrados   map[string]bool // avisos que alguien ha cerrado
	caidas     map[string]caida
	abrirPanel func() (string, error)
}

func Socket() string { return config.Path("trun.sock") }

// Servir arranca trund y no vuelve hasta que se le pide parar.
func ServeAll() error {
	syscall.Umask(0o077)
	if err := os.MkdirAll(config.Path("logs"), 0o700); err != nil {
		return err
	}
	cerrojo, err := os.OpenFile(config.Path("trund.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer cerrojo.Close()
	if syscall.Flock(int(cerrojo.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return nil // ya hay otro trund en marcha
	}

	d := &Daemon{fichas: map[string]chan int{}, caidas: map[string]caida{}, jobs: map[int]*trabajo{}, plan: &plan.Plan{}, end: make(chan struct{}), arranque: time.Now(), lejos: map[string]*lejano{},
		fallosAct: map[string]string{}, actuando: map[string]bool{}, ajenos: map[plan.Key]*ajeno{}, sabe: leerSabe(), disco: -1, cambio: make(chan struct{}, 1), releer: make(chan struct{}, 1),
		reg: &registro{ruta: config.Path("daemon.log")}, cpu: sistema.CPU{Window: time.Second}}
	d.local = &plan.Machine{Name: sistema.Name(), Yo: true}
	d.ponerCapacidades(sistema.PresentOnes(os.Getenv("PATH"))) // hasta que se lea el entorno del terminal
	d.plan.Add(d.local)
	d.mirarDisco()
	d.recargar()
	d.leerDias()
	d.leerVistos()
	d.leerCerrados()
	// Dos medidas antes de aceptar nada: sin ellas el primer trabajo se admitiría
	// creyendo que la CPU está libre.
	d.cpu.Measure()
	for i := 0; i < 10 && !d.medir(); i++ {
		time.Sleep(150 * time.Millisecond)
	}
	if d.hist, err = historial.Open(); err != nil {
		d.reg.Printf("sin historial: %v", err)
	} else {
		defer d.hist.Shut()
	}

	ctx, parar := context.WithCancel(context.Background())
	defer parar()
	if err := d.iniciarEquipos(ctx); err != nil {
		d.reg.Printf("sin conexión con otros equipos: %v", err)
	} else {
		go d.contando(ctx)
	}
	d.ajustarDias()
	if d.hist != nil {
		d.mu.Lock()
		if d.faltan, err = d.hist.StillRunning(d.local.Key); err != nil {
			d.reg.Printf("no se sabe qué estaba en marcha: %v", err)
		}
		d.plan.StillMissing = len(d.faltan) > 0
		d.mu.Unlock()
	}
	go d.leyendoEntorno(ctx)
	go func() { // al arrancar hay cosas más urgentes
		for waits := time.Minute; ; waits = 24 * time.Hour {
			select {
			case <-ctx.Done():
				return
			case <-time.After(waits):
				d.limpiarCopias(ctx)
			}
		}
	}()
	go func() {
		if err := programas.SaveOwn(); err != nil {
			d.reg.Printf("no se pudo guardar el programa para otros equipos: %v", err)
		}
	}()

	_ = os.Remove(Socket())
	l, err := net.Listen("unix", Socket())
	if err != nil {
		return err
	}
	defer l.Close()
	if err := os.Chmod(Socket(), 0o600); err != nil {
		return err
	}
	if Panel != nil {
		d.abrirPanel = Panel(ctx, d)
	}
	d.reg.Printf("trund %s en marcha: %s, %d núcleos para trun", version.Full(), d.local.Name, d.local.Budget)

	senales := make(chan os.Signal, 1)
	signal.Notify(senales, syscall.SIGTERM, syscall.SIGINT)
	signal.Ignore(syscall.SIGHUP)
	go func() {
		for {
			c, err := l.Accept()
			if errors.Is(err, net.ErrClosed) {
				return
			}
			if err != nil {
				time.Sleep(50 * time.Millisecond)
				continue
			}
			go d.atender(&conexion{Conn: c})
		}
	}()
	d.limpiarLogs()
	tic := time.NewTicker(tictac)
	defer tic.Stop()
	limpieza := time.NewTicker(6 * time.Hour)
	defer limpieza.Stop()
	for n := 1; ; n++ {
		select {
		case <-tic.C:
			d.mu.Lock()
			d.medir()
			d.evaluar()
			editado := n%4 == 0 && marcaDe(config.Path("config.toml")) != d.marcaConfig
			if n%4 == 0 && len(d.cerrados) > 0 {
				d.avisosPanel(d.maquinas()) // olvida los cerrados que ya se han arreglado
			}
			pendiente := n%120 == 0 && d.limpieza != nil && d.limpieza.Asks != nil
			d.mu.Unlock()
			if editado {
				d.recargar()
			}
			if pendiente {
				go d.contarLimpieza() // cada día hay más
			}
			if n == vuelven {
				d.mu.Lock()
				d.plan.StillMissing = false
				d.mu.Unlock()
				d.cerrarHuerfanos()
			}
			if n%60 == 0 {
				d.mirarDisco()
				go d.mirarInstalacion()
			}
		case <-limpieza.C:
			d.limpiarLogs()
			d.contarLimpieza()
		case <-senales:
			d.reg.Printf("trund termina")
			d.alParar()
			return nil
		case <-d.end:
			d.reg.Printf("trund termina a petición")
			return nil
		}
	}
}

// cerrarHuerfanos da por terminados los que estaban en marcha cuando trund se paró y no han
// vuelto. Los que siguen se dan de alta otra vez en un segundo: cerrarlos antes contaría a
// los demás equipos un final que no es (0004, R-3).
func (d *Daemon) cerrarHuerfanos() {
	if d.hist == nil {
		return
	}
	d.mu.Lock()
	n, err := d.hist.Orphans(slices.Collect(maps.Keys(d.jobs)))
	if n > 0 {
		d.reg.Printf("historial: %d a medias que no han vuelto", n)
		d.terminados++
	}
	d.mu.Unlock()
	if err != nil {
		d.reg.Printf("no se pudo cerrar lo que quedó a medias: %v", err)
	}
	if n > 0 {
		d.contar()
		d.anunciar()
	}
}

// alParar guarda lo último que se sabe de los demás.
func (d *Daemon) alParar() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.guardarVistos()
}

// medir dice si hubo una medida nueva; si no, se queda la anterior.
func (d *Daemon) medir() bool {
	c := d.cpu.Measure()
	if c >= 0 {
		before := d.local.HeldBack
		d.plan.MeasureCPU(d.local, c)
		d.apuntarCPU(c, time.Now())
		if d.local.HeldBack != before {
			d.reg.Printf("CPU al %.0f %%: admisión %s", c, map[bool]string{true: "frenada", false: "abierta"}[d.local.HeldBack])
		}
	}
	return c >= 0
}

// usar pone en marcha una configuración. Con d.mu tomado, o antes de servir.
func (d *Daemon) usar(g config.Global) {
	d.cfg = g
	d.local.Budget = g.CoresBudget(config.Logical())
	d.plan.U = plan.Thresholds{High: g.Admission.CPUHigh, Low: g.Admission.CPULow,
		Spacing: time.Duration(g.Admission.AdmitSpacingS * float64(time.Second))}
}

// evaluar admite lo que quepa y avisa a los que esperan. Con d.mu tomado.
func (d *Daemon) evaluar() {
	now := time.Now()
	d.ponerMaquinas()
	for _, p := range d.plan.Evaluate(now) {
		t := d.jobs[p.ID]
		switch {
		case p.End != "":
			d.reg.Printf("#%d no corre: %s, %s", p.ID, p.End, p.Reason)
			t.cx.enviar(Msg{T: "none", ID: p.ID, Code: p.End, Reason: p.Reason})
		case p.Reserving:
			go d.reservar(t, p.Machine)
		default:
			d.admitir(t, d.local, sistema.Limiting(d.cfg.SO, d.local.CPU, p.Granted, p.ID), "", nil)
		}
	}
	for i, p := range d.plan.Queue {
		t := d.jobs[p.ID]
		pos := i + 1
		if p.Reserving {
			// Pedir sitio tarda milisegundos: solo se dice que se ha recibido el encargo.
			if pos = 0; t.posicion >= 0 && now.Sub(t.avisado) < avisarCola {
				continue
			}
		} else if p.Reason != t.reason {
			t.reason = p.Reason
			d.reg.Printf("#%d espera (%d en la cola): %s", p.ID, i+1, p.Reason)
		}
		if t.posicion != pos || now.Sub(t.avisado) >= avisarCola {
			t.posicion, t.avisado = pos, now
			t.cx.enviar(Msg{T: "queued", ID: p.ID, Position: pos, Reason: p.Reason, CPU: d.local.CPU, Running: d.resumenEnCurso()})
		}
	}
}

func (d *Daemon) avisos() []vincular.Notice {
	if d.red == nil {
		return nil
	}
	return d.red.Notices()
}

// enCurso son los trabajos lanzados desde aquí que ya corren, donde sea.
func (d *Daemon) enCurso() (r []historial.Job) {
	for _, t := range d.jobs {
		if t.plan.Granted > 0 && !t.plan.Reserving {
			r = append(r, t.reg)
		}
	}
	slices.SortFunc(r, func(a, b historial.Job) int { return a.ID - b.ID })
	return r
}

func (d *Daemon) resumenEnCurso() []string {
	var r []string
	varios := len(d.plan.Machines) > 1
	for _, t := range d.enCurso() {
		s := fmt.Sprintf("#%d %s %s@%s", t.ID, t.Runner, t.Repo, t.Worktree)
		if varios {
			s += " en " + t.Machine
		}
		r = append(r, s)
	}
	return r
}

func (d *Daemon) atender(c *conexion) {
	defer c.Close()
	ctx, colgar := context.WithCancel(context.Background())
	defer colgar()
	var mio *trabajo
	s := bufio.NewScanner(c)
	s.Buffer(make([]byte, 64<<10), 8<<20)
	for s.Scan() {
		var m Msg
		if err := json.Unmarshal(s.Bytes(), &m); err != nil {
			c.enviar(Msg{T: "error", Error: "mensaje no válido"})
			continue
		}
		if m.T == "tunnel" && mio == nil {
			d.tunel(c, m.ID)
			return
		}
		if d.sinCerrojo(ctx, c, m) {
			continue
		}
		d.mu.Lock()
		switch {
		case m.T == "run" && mio == nil && m.Job != nil && m.Request != nil:
			mio = d.encolar(c, m)
		case m.T == "phase" && mio != nil:
			if mio.reg.State = m.Phase; m.PID > 0 {
				mio.pid, mio.arranco = m.PID, proc.StartedAt(m.PID)
			}
			if m.CmdFinal != "" {
				mio.reg.CmdFinal, mio.reg.Log = m.CmdFinal, m.Log
			}
			d.guardar(mio)
			d.contar()
		case m.T == "again" && mio != nil && m.Request != nil:
			d.otraVez(mio, m.Request)
		case m.T == "done" && mio != nil:
			m.Record(&mio.reg)
			r := Msg{T: "noted"}
			if err := d.cerrar(mio, m.State); err != nil {
				r.Error = err.Error() // se está parando: lo apuntará el cliente
			}
			mio = nil
			c.enviar(r)
		default:
			c.enviar(d.responder(m))
		}
		d.mu.Unlock()
	}
	if mio == nil {
		return
	}
	// El cliente murió sin despedirse: se termina lo que lanzó y se liberan sus
	// núcleos (RF-20). Como mucho 1 s de cortesía, para cumplir los 2 s.
	d.mu.Lock()
	pid, arranco := mio.pid, mio.arranco
	d.mu.Unlock()
	if pid > 0 && (proc.StartedAt(pid) == arranco || proc.StartedAt(pid) == 0) {
		proc.Terminate(pid, time.Second)
	}
	d.mu.Lock()
	d.reg.Printf("#%d: el cliente desapareció", mio.reg.ID)
	d.cerrar(mio, "cancelado")
	d.mu.Unlock()
}

// Anotar pone en un trabajo lo que cuenta su «done».
func (m Msg) Record(r *historial.Job) {
	r.State, r.ExitCode, r.Tests = m.State, &m.Exit, m.Tests
	if m.Tests != nil {
		r.Runner = m.Tests.Runner
	}
	x := m.Job
	if x == nil {
		return
	}
	r.SyncMS, r.DepsMS, r.LocalFallback, r.SnapshotID, r.RelaunchedFrom, r.RepeatedFrom, r.Journey = x.SyncMS, x.DepsMS, x.LocalFallback, x.SnapshotID, x.RelaunchedFrom, x.RepeatedFrom, x.Journey
	if x.Key != "" && x.Key != r.Key { // vale lo de otro equipo, no la última ejecución
		r.Key, r.Machine, r.Network, r.StartedAt, r.End, r.CoresGranted, r.OSLimit, r.CmdFinal = x.Key, x.Machine, x.Network, x.StartedAt, x.End, x.CoresGranted, x.OSLimit, x.CmdFinal
	}
}

// sinCerrojo atiende lo que habla con otros equipos o cambia el grupo: puede tardar y
// no debe parar la cola.
func (d *Daemon) sinCerrojo(ctx context.Context, c *conexion, m Msg) bool {
	switch m.T {
	case "accion":
		go func() {
			v, err := d.accion(ctx, m.Action, m.Body, m.Person)
			c.responder(v, err)
		}()
	case "link":
		go func() {
			var x Choice
			_ = json.Unmarshal(m.Body, &x)
			r, err := d.vincular(ctx, x.IDs, m.Person, func(p vincular.Step) { c.enviar(Msg{T: "step", Step: &p}) })
			c.responder(r, err)
		}()
	case "mark":
		if m.Learned != nil {
			d.apuntar(*m.Learned)
		}
		c.enviar(Msg{T: "ok"})
	case "cancel":
		if m.Host == "" {
			return false
		}
		c.responder(nil, d.cancelarAjeno(m.Host, m.ID))
	case "pause", "resume":
		if d.red == nil {
			return false
		}
		d.red.PauseAll(m.T == "pause")
		c.enviar(Msg{T: "ok"})
	case "reload":
		d.recargar()
		d.releerEntorno()
		d.mu.Lock()
		r := Msg{T: "ok"}
		if d.errorConfig != "" {
			r = Msg{T: "error", Error: d.errorConfig}
		}
		d.reg.Printf("configuración recargada: %d núcleos, CPU %.0f–%.0f %%", d.local.Budget, d.plan.U.Low, d.plan.U.High)
		d.mu.Unlock()
		c.enviar(r)
	default:
		return false
	}
	return true
}

func (c *conexion) responder(v any, err error) {
	r := Msg{T: "ok"}
	if err != nil {
		r = Msg{T: "error", Error: err.Error()}
	} else if v != nil {
		r.Body, _ = json.Marshal(v)
	}
	c.enviar(r)
}

// planear pasa un pedido al planificador, con lo que suele durar (R-4).
func (d *Daemon) planear(id int, p *Request) *plan.Job {
	t := p.plan(id)
	if d.hist != nil && d.cfg.Admission.LocalPreference > 0 && len(d.plan.Machines) > 1 {
		dura, ok := d.hist.Usual(p.Project, p.Fingerprint)
		t.Short = ok && dura.Seconds() < d.cfg.Admission.LocalPreference
	}
	return t
}

func (d *Daemon) encolar(c *conexion, m Msg) *trabajo {
	t := &trabajo{reg: *m.Job, pedido: m.Request, cx: c, posicion: -1}
	t.reg.Relaunch = m.Relaunch
	if m.Adopt {
		if t.reg.ID == 0 || d.jobs[t.reg.ID] != nil {
			return nil
		}
		t.plan = m.Request.plan(t.reg.ID)
		t.plan.Granted = t.reg.CoresGranted
		t.pid, t.arranco = m.PID, proc.StartedAt(m.PID)
		d.jobs[t.reg.ID] = t
		d.plan.Adopt(t.plan, d.local)
		d.reg.Printf("#%d readoptado tras reiniciar trund", t.reg.ID)
		d.faltan = slices.DeleteFunc(d.faltan, func(id int) bool { return id == t.reg.ID })
		if d.plan.StillMissing && len(d.faltan) == 0 {
			d.plan.StillMissing = false
			d.evaluar()
		}
		d.guardar(t) // si ya se había dado por terminado, vuelve a estar abierto
		d.contar()
		return t
	}
	t.reg.State, t.reg.QueuedAt = "en_cola", time.Now()
	if d.hist == nil || d.hist.Create(&t.reg) != nil {
		d.ultimoID--
		t.reg.ID = d.ultimoID // negativo: no choca con los del historial
	}
	t.plan = d.planear(t.reg.ID, m.Request)
	d.jobs[t.reg.ID] = t
	d.plan.Enqueue(t.plan)
	d.evaluar()
	d.contar()
	if ch := d.fichas[m.Card]; ch != nil {
		delete(d.fichas, m.Card)
		ch <- t.reg.ID
	}
	if d.red != nil && !m.Request.Loose {
		go d.red.Colour(m.Request.Project)
	}
	return t
}

func (d *Daemon) guardar(t *trabajo) (err error) {
	if d.hist != nil {
		if err = d.hist.Save(&t.reg); err != nil {
			d.reg.Printf("#%d no se pudo guardar: %v", t.reg.ID, err)
		}
	}
	return err
}

func (d *Daemon) cerrar(t *trabajo, estado string) error {
	if t.reg.State = estado; t.reg.End.IsZero() {
		t.reg.End = time.Now()
	}
	if t.reg.StartedAt.IsZero() && len(t.reg.Journey) == 0 && t.reason != "" {
		t.reg.Journey = []historial.Stage{{Phase: "espera", MS: t.reg.End.Sub(t.reg.QueuedAt).Milliseconds(), TextLine: t.reason}}
	}
	t.release()
	d.plan.Remove(plan.Key{ID: t.reg.ID})
	delete(d.jobs, t.reg.ID)
	err := d.guardar(t)
	codigo := "—"
	if t.reg.ExitCode != nil {
		codigo = fmt.Sprint(*t.reg.ExitCode)
	}
	d.reg.Printf("#%d %s, exit %s", t.reg.ID, estado, codigo)
	d.terminados++
	d.evaluar()
	d.contar()
	if !t.reg.StartedAt.IsZero() { // lo que no llegó a empezar no se cuenta (R-10)
		go d.anunciar()
	}
	return err
}

func (d *Daemon) responder(m Msg) Msg {
	switch m.T {
	case "status":
		return Msg{T: "ok", All: d.estado()}
	case "dry":
		if m.Request == nil {
			break
		}
		d.ponerMaquinas()
		p := d.planear(0, m.Request)
		maq, n, reason := d.plan.Try(p, time.Now())
		r := Msg{T: "ok", Reason: reason, CPU: d.local.CPU, Cores: min(p.Requested, d.local.Budget)}
		if maq != nil {
			r.Machine, r.Cores, r.Key, r.CPU, r.Away = maq.Name, n, maq.Key, maq.CPU, !maq.Yo
		}
		if !r.Away {
			l := sistema.Limiting(d.cfg.SO, d.local.CPU, r.Cores, 0)
			r.Limit = &l
		}
		return r
	case "hello":
		// --host acepta el nombre sin distinguir mayúsculas (0002, R-14).
		r := Msg{T: "ok", Machine: d.local.Name, Key: d.local.Key}
		if m.Host != "" {
			k, err := d.equipo(m.Host)
			if err != nil {
				return Msg{T: "error", Code: plan.NoCapable, Error: err.Error()}
			}
			r.Key, r.Away = k, k != d.local.Key
		}
		if d.red != nil {
			r.Others = len(d.red.Doc().Members(d.red.Yo())) - 1
		}
		if m.Request != nil {
			r.Stays = d.sabe.Stay[delComando(m.Request.Project, m.Request.Fingerprint)]
			r.NotHere = m.Request.plan(0).Missing(d.local)
		}
		return r
	case "stats":
		if d.hist == nil {
			return Msg{T: "error", Error: "no hay historial"}
		}
		f, err := d.hist.Stats(time.Now().AddDate(0, 0, -max(1, m.Days)))
		if err != nil {
			return Msg{T: "error", Error: err.Error()}
		}
		return Msg{T: "ok", Rows: f}
	case "job":
		if t := d.jobs[m.ID]; t != nil {
			return Msg{T: "ok", Job: &t.reg}
		}
		if d.hist != nil {
			if t, _ := d.hist.Uno(m.ID); t != nil {
				return Msg{T: "ok", Job: t}
			}
		}
		return Msg{T: "error", Error: fmt.Sprintf("no existe el trabajo #%d", m.ID)}
	case "cancel":
		if err := d.cancelar(m.ID, d.local.Name); err != nil {
			return Msg{T: "error", Error: err.Error()}
		}
		return Msg{T: "ok"}
	case "bump":
		if !d.plan.Bump(m.ID) {
			return Msg{T: "error", Error: fmt.Sprintf("#%d no está en la cola", m.ID)}
		}
		d.reg.Printf("#%d pasa al principio de la cola", m.ID)
		d.evaluar()
		return Msg{T: "ok"}
	case "pause", "resume":
		d.plan.Paused = m.T == "pause"
		d.reg.Printf("cola %s", map[bool]string{true: "en pausa", false: "reanudada"}[d.plan.Paused])
		d.evaluar()
		return Msg{T: "ok"}
	case "stop":
		select {
		case <-d.end:
		default:
			d.guardarVistos() // antes de contestar: después ya no escribe nada
			close(d.end)
		}
		return Msg{T: "ok"}
	}
	return Msg{T: "error", Error: "petición desconocida: " + m.T}
}

func (d *Daemon) estado() *State {
	e := &State{Version: version.Full(), PID: os.Getpid(), Paused: d.plan.Paused, Running: append([]historial.Job{}, d.enCurso()...), Queue: []InQueue{},
		Machines: d.maquinas(), Config: d.errorConfig}
	if d.red != nil {
		e.Mode, e.Notices = d.red.Doc().Mode.V, d.red.Notices()
		if _, err := d.red.Port(); err != nil {
			e.Port = err.Error()
		}
	}
	for i, p := range d.plan.Queue {
		e.Queue = append(e.Queue, InQueue{d.jobs[p.ID].reg, i + 1, p.Reason})
	}
	if d.hist != nil {
		e.Recent, _ = d.hist.Recent(5)
	}
	return e
}

// registro es daemon.log: 5 ficheros de 10 MB como máximo (RNF-24).
type registro struct {
	mu   sync.Mutex
	ruta string
	f    *os.File
	n    int64
}

const (
	maxLog   = 10 << 20
	ficheros = 5
)

// Write apunta lo que escriba un ejecutor.
func (r *registro) Write(b []byte) (int, error) {
	if s := strings.TrimSpace(string(b)); s != "" {
		r.Printf("ejecutor: %s", s)
	}
	return len(b), nil
}

func (r *registro) Printf(f string, a ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f != nil && r.n > maxLog {
		r.f.Close()
		r.f = nil
		for i := ficheros - 1; i > 0; i-- {
			de := r.ruta
			if i > 1 {
				de = fmt.Sprintf("%s.%d", r.ruta, i-1)
			}
			_ = os.Rename(de, fmt.Sprintf("%s.%d", r.ruta, i))
		}
	}
	if r.f == nil {
		g, err := os.OpenFile(r.ruta, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return
		}
		r.f, r.n = g, 0
		if st, err := g.Stat(); err == nil {
			r.n = st.Size()
		}
	}
	l := time.Now().Format("2006-01-02 15:04:05.000 ") + strings.ReplaceAll(fmt.Sprintf(f, a...), "\n", " ") + "\n"
	n, _ := r.f.WriteString(l)
	r.n += int64(n)
}
