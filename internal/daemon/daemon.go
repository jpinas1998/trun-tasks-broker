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
	tick           = 500 * time.Millisecond // RF-13 a RF-16: cada cuánto se reevalúa
	comeBack       = 10                     // tics que se espera a lo que estaba en marcha
	warnQueueEvery = 15 * time.Second       // RF-03
)

type job struct {
	reg       history.Job
	request   *Request
	plan      *plan.Job
	cx        *connection
	alive     *channel.Live // la reserva en el equipo que lo ejecuta, si no es este
	pid       int
	startMark int64 // marca de inicio de pid, por si el sistema lo reutiliza

	position int // la última que se dijo; -1, ninguna
	warnedAt time.Time
	reason   string // último motivo registrado
}

type connection struct {
	net.Conn
	mu sync.Mutex
}

func (c *connection) send(m Msg) {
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
	mu      sync.Mutex
	cfg     config.Global
	plan    *plan.Plan
	local   *plan.Machine
	caps    []string
	jobs    map[int]*job
	hist    *history.DB
	lastID  int // solo si no hay historial
	reg     *registry
	cpu     system.CPU
	end     chan struct{}
	startup time.Time

	network        *link.Manager // nil si la conexión entre equipos no pudo prepararse
	remotePeers    map[string]*remotePeer
	updateFailures map[string]string // por qué no se pudo actualizar con cada equipo
	updating       map[string]bool   // con cuáles se está actualizando
	guests         map[plan.Key]*guest
	serial         int
	knowledge      *knowledge
	environ        []string // lo que ve el terminal de la persona; nil hasta que se lee
	disk           int64
	changedCh      chan struct{}
	reread         chan struct{} // el entorno del terminal, sin esperar a la hora
	cleaning       sync.Mutex
	seenList       []link.Neighbour // la última lista de equipos que se pueden vincular
	renewing       string           // con cuál, si se está cambiando este programa
	settings       sync.Mutex       // antes que mu: un cambio del panel no se cruza con la lectura de config.toml
	configMark     string           // cómo estaba config.toml la última vez que se leyó
	configError    string
	seen           map[string]string // los ajustes comunes que dice config.toml

	days         [2]int // los que se usan para limpiar salidas y copias (0004, R-25)
	cleanup      *Cleanup
	hour         cpuHour
	ram          [2]int64
	claude       Claude
	starts       string
	noSession    string
	finishedJobs int // cambia cuando hay algo nuevo en el historial
	cards        map[string]chan int
	stillMissing []int           // en marcha al arrancar, y aún no han vuelto (RF-99)
	dismissed    map[string]bool // avisos que alguien ha cerrado
	downPeers    map[string]drop
	openPanel    func() (string, error)
}

func Socket() string { return config.Path("trun.sock") }

// Servir arranca trund y no vuelve hasta que se le pide parar.
func ServeAll() error {
	syscall.Umask(0o077)
	if err := os.MkdirAll(config.Path("logs"), 0o700); err != nil {
		return err
	}
	lockFile, err := os.OpenFile(config.Path("trund.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lockFile.Close()
	if syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return nil // ya hay otro trund en marcha
	}

	d := &Daemon{cards: map[string]chan int{}, downPeers: map[string]drop{}, jobs: map[int]*job{}, plan: &plan.Plan{}, end: make(chan struct{}), startup: time.Now(), remotePeers: map[string]*remotePeer{},
		updateFailures: map[string]string{}, updating: map[string]bool{}, guests: map[plan.Key]*guest{}, knowledge: readKnown(), disk: -1, changedCh: make(chan struct{}, 1), reread: make(chan struct{}, 1),
		reg: &registry{path: config.Path("daemon.log")}, cpu: system.CPU{Window: time.Second}}
	d.local = &plan.Machine{Name: system.Name(), Yo: true}
	d.setCapabilities(system.PresentOnes(os.Getenv("PATH"))) // hasta que se lea el entorno del terminal
	d.plan.Add(d.local)
	d.lookDisk()
	d.reload()
	d.readDays()
	d.readSeen()
	d.readDismissed()
	// Dos medidas antes de aceptar nada: sin ellas el primer trabajo se admitiría
	// creyendo que la CPU está libre.
	d.cpu.Measure()
	for i := 0; i < 10 && !d.measure(); i++ {
		time.Sleep(150 * time.Millisecond)
	}
	if d.hist, err = history.Open(); err != nil {
		d.reg.Printf("sin historial: %v", err)
	} else {
		defer d.hist.Shut()
	}

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	if err := d.startPeers(ctx); err != nil {
		d.reg.Printf("sin conexión con otros equipos: %v", err)
	} else {
		go d.counting(ctx)
	}
	d.adjustDays()
	if d.hist != nil {
		d.mu.Lock()
		if d.stillMissing, err = d.hist.StillRunning(d.local.Key); err != nil {
			d.reg.Printf("no se sabe qué estaba en marcha: %v", err)
		}
		d.plan.StillMissing = len(d.stillMissing) > 0
		d.mu.Unlock()
	}
	go d.readingEnviron(ctx)
	go func() { // al arrancar hay cosas más urgentes
		for waits := time.Minute; ; waits = 24 * time.Hour {
			select {
			case <-ctx.Done():
				return
			case <-time.After(waits):
				d.cleanCopies(ctx)
			}
		}
	}()
	go func() {
		if err := programs.SaveOwn(); err != nil {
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
		d.openPanel = Panel(ctx, d)
	}
	d.reg.Printf("trund %s en marcha: %s, %d núcleos para trun", version.Full(), d.local.Name, d.local.Budget)

	signalsOf := make(chan os.Signal, 1)
	signal.Notify(signalsOf, syscall.SIGTERM, syscall.SIGINT)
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
			go d.serve(&connection{Conn: c})
		}
	}()
	d.cleanLogs()
	tic := time.NewTicker(tick)
	defer tic.Stop()
	cleanup := time.NewTicker(6 * time.Hour)
	defer cleanup.Stop()
	for n := 1; ; n++ {
		select {
		case <-tic.C:
			d.mu.Lock()
			d.measure()
			d.evaluate()
			edited := n%4 == 0 && markOf(config.Path("config.toml")) != d.configMark
			if n%4 == 0 && len(d.dismissed) > 0 {
				d.panelNotices(d.machines()) // olvida los cerrados que ya se han arreglado
			}
			pending := n%120 == 0 && d.cleanup != nil && d.cleanup.Asks != nil
			d.mu.Unlock()
			if edited {
				d.reload()
			}
			if pending {
				go d.countCleanup() // cada día hay más
			}
			if n == comeBack {
				d.mu.Lock()
				d.plan.StillMissing = false
				d.mu.Unlock()
				d.closeOrphans()
			}
			if n%60 == 0 {
				d.lookDisk()
				go d.lookInstallation()
			}
		case <-cleanup.C:
			d.cleanLogs()
			d.countCleanup()
		case <-signalsOf:
			d.reg.Printf("trund termina")
			d.onStop()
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
func (d *Daemon) closeOrphans() {
	if d.hist == nil {
		return
	}
	d.mu.Lock()
	n, err := d.hist.Orphans(slices.Collect(maps.Keys(d.jobs)))
	if n > 0 {
		d.reg.Printf("historial: %d a medias que no han vuelto", n)
		d.finishedJobs++
	}
	d.mu.Unlock()
	if err != nil {
		d.reg.Printf("no se pudo cerrar lo que quedó a medias: %v", err)
	}
	if n > 0 {
		d.tellOthers()
		d.announce()
	}
}

// alParar guarda lo último que se sabe de los demás.
func (d *Daemon) onStop() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.saveSeen()
}

// medir dice si hubo una medida nueva; si no, se queda la anterior.
func (d *Daemon) measure() bool {
	c := d.cpu.Measure()
	if c >= 0 {
		before := d.local.HeldBack
		d.plan.MeasureCPU(d.local, c)
		d.noteCPU(c, time.Now())
		if d.local.HeldBack != before {
			d.reg.Printf("CPU al %.0f %%: admisión %s", c, map[bool]string{true: "frenada", false: "abierta"}[d.local.HeldBack])
		}
	}
	return c >= 0
}

// usar pone en marcha una configuración. Con d.mu tomado, o antes de servir.
func (d *Daemon) use(g config.Global) {
	d.cfg = g
	d.local.Budget = g.CoresBudget(config.Logical())
	d.plan.U = plan.Thresholds{High: g.Admission.CPUHigh, Low: g.Admission.CPULow,
		Spacing: time.Duration(g.Admission.AdmitSpacingS * float64(time.Second))}
}

// evaluar admite lo que quepa y avisa a los que esperan. Con d.mu tomado.
func (d *Daemon) evaluate() {
	now := time.Now()
	d.setMachines()
	for _, p := range d.plan.Evaluate(now) {
		t := d.jobs[p.ID]
		switch {
		case p.End != "":
			d.reg.Printf("#%d no corre: %s, %s", p.ID, p.End, p.Reason)
			t.cx.send(Msg{T: "none", ID: p.ID, Code: p.End, Reason: p.Reason})
		case p.Reserving:
			go d.reserve(t, p.Machine)
		default:
			d.admit(t, d.local, system.Limiting(d.cfg.SO, d.local.CPU, p.Granted, p.ID), "", nil)
		}
	}
	for i, p := range d.plan.Queue {
		t := d.jobs[p.ID]
		pos := i + 1
		if p.Reserving {
			// Pedir sitio tarda milisegundos: solo se dice que se ha recibido el encargo.
			if pos = 0; t.position >= 0 && now.Sub(t.warnedAt) < warnQueueEvery {
				continue
			}
		} else if p.Reason != t.reason {
			t.reason = p.Reason
			d.reg.Printf("#%d espera (%d en la cola): %s", p.ID, i+1, p.Reason)
		}
		if t.position != pos || now.Sub(t.warnedAt) >= warnQueueEvery {
			t.position, t.warnedAt = pos, now
			t.cx.send(Msg{T: "queued", ID: p.ID, Position: pos, Reason: p.Reason, CPU: d.local.CPU, Running: d.runningDigest()})
		}
	}
}

func (d *Daemon) notices() []link.Notice {
	if d.network == nil {
		return nil
	}
	return d.network.Notices()
}

// enCurso son los trabajos lanzados desde aquí que ya corren, donde sea.
func (d *Daemon) runningJobs() (r []history.Job) {
	for _, t := range d.jobs {
		if t.plan.Granted > 0 && !t.plan.Reserving {
			r = append(r, t.reg)
		}
	}
	slices.SortFunc(r, func(a, b history.Job) int { return a.ID - b.ID })
	return r
}

func (d *Daemon) runningDigest() []string {
	var r []string
	many := len(d.plan.Machines) > 1
	for _, t := range d.runningJobs() {
		s := fmt.Sprintf("#%d %s %s@%s", t.ID, t.Runner, t.Repo, t.Worktree)
		if many {
			s += " en " + t.Machine
		}
		r = append(r, s)
	}
	return r
}

func (d *Daemon) serve(c *connection) {
	defer c.Close()
	ctx, hangUp := context.WithCancel(context.Background())
	defer hangUp()
	var myOne *job
	s := bufio.NewScanner(c)
	s.Buffer(make([]byte, 64<<10), 8<<20)
	for s.Scan() {
		var m Msg
		if err := json.Unmarshal(s.Bytes(), &m); err != nil {
			c.send(Msg{T: "error", Error: "mensaje no válido"})
			continue
		}
		if m.T == "tunnel" && myOne == nil {
			d.tunnel(c, m.ID)
			return
		}
		if d.withoutLock(ctx, c, m) {
			continue
		}
		d.mu.Lock()
		switch {
		case m.T == "run" && myOne == nil && m.Job != nil && m.Request != nil:
			myOne = d.enqueue(c, m)
		case m.T == "phase" && myOne != nil:
			if myOne.reg.State = m.Phase; m.PID > 0 {
				myOne.pid, myOne.startMark = m.PID, proc.StartedAt(m.PID)
			}
			if m.CmdFinal != "" {
				myOne.reg.CmdFinal, myOne.reg.Log = m.CmdFinal, m.Log
			}
			d.save(myOne)
			d.tellOthers()
		case m.T == "again" && myOne != nil && m.Request != nil:
			d.again(myOne, m.Request)
		case m.T == "done" && myOne != nil:
			m.Record(&myOne.reg)
			r := Msg{T: "noted"}
			if err := d.shut(myOne, m.State); err != nil {
				r.Error = err.Error() // se está parando: lo apuntará el cliente
			}
			myOne = nil
			c.send(r)
		default:
			c.send(d.reply(m))
		}
		d.mu.Unlock()
	}
	if myOne == nil {
		return
	}
	// El cliente murió sin despedirse: se termina lo que lanzó y se liberan sus
	// núcleos (RF-20). Como mucho 1 s de cortesía, para cumplir los 2 s.
	d.mu.Lock()
	pid, startMark := myOne.pid, myOne.startMark
	d.mu.Unlock()
	if pid > 0 && (proc.StartedAt(pid) == startMark || proc.StartedAt(pid) == 0) {
		proc.Terminate(pid, time.Second)
	}
	d.mu.Lock()
	d.reg.Printf("#%d: el cliente desapareció", myOne.reg.ID)
	d.shut(myOne, "cancelado")
	d.mu.Unlock()
}

// Anotar pone en un trabajo lo que cuenta su «done».
func (m Msg) Record(r *history.Job) {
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
func (d *Daemon) withoutLock(ctx context.Context, c *connection, m Msg) bool {
	switch m.T {
	case "accion":
		go func() {
			v, err := d.action(ctx, m.Action, m.Body, m.Person)
			c.reply(v, err)
		}()
	case "link":
		go func() {
			var x Choice
			_ = json.Unmarshal(m.Body, &x)
			r, err := d.link(ctx, x.IDs, m.Person, func(p link.Step) { c.send(Msg{T: "step", Step: &p}) })
			c.reply(r, err)
		}()
	case "mark":
		if m.Learned != nil {
			d.note(*m.Learned)
		}
		c.send(Msg{T: "ok"})
	case "cancel":
		if m.Host == "" {
			return false
		}
		c.reply(nil, d.cancelGuest(m.Host, m.ID))
	case "pause", "resume":
		if d.network == nil {
			return false
		}
		d.network.PauseAll(m.T == "pause")
		c.send(Msg{T: "ok"})
	case "reload":
		d.reload()
		d.rereadEnviron()
		d.mu.Lock()
		r := Msg{T: "ok"}
		if d.configError != "" {
			r = Msg{T: "error", Error: d.configError}
		}
		d.reg.Printf("configuración recargada: %d núcleos, CPU %.0f–%.0f %%", d.local.Budget, d.plan.U.Low, d.plan.U.High)
		d.mu.Unlock()
		c.send(r)
	default:
		return false
	}
	return true
}

func (c *connection) reply(v any, err error) {
	r := Msg{T: "ok"}
	if err != nil {
		r = Msg{T: "error", Error: err.Error()}
	} else if v != nil {
		r.Body, _ = json.Marshal(v)
	}
	c.send(r)
}

// planear pasa un pedido al planificador, con lo que suele durar (R-4).
func (d *Daemon) planFor(id int, p *Request) *plan.Job {
	t := p.plan(id)
	if d.hist != nil && d.cfg.Admission.LocalPreference > 0 && len(d.plan.Machines) > 1 {
		lasts, ok := d.hist.Usual(p.Project, p.Fingerprint)
		t.Short = ok && lasts.Seconds() < d.cfg.Admission.LocalPreference
	}
	return t
}

func (d *Daemon) enqueue(c *connection, m Msg) *job {
	t := &job{reg: *m.Job, request: m.Request, cx: c, position: -1}
	t.reg.Relaunch = m.Relaunch
	if m.Adopt {
		if t.reg.ID == 0 || d.jobs[t.reg.ID] != nil {
			return nil
		}
		t.plan = m.Request.plan(t.reg.ID)
		t.plan.Granted = t.reg.CoresGranted
		t.pid, t.startMark = m.PID, proc.StartedAt(m.PID)
		d.jobs[t.reg.ID] = t
		d.plan.Adopt(t.plan, d.local)
		d.reg.Printf("#%d readoptado tras reiniciar trund", t.reg.ID)
		d.stillMissing = slices.DeleteFunc(d.stillMissing, func(id int) bool { return id == t.reg.ID })
		if d.plan.StillMissing && len(d.stillMissing) == 0 {
			d.plan.StillMissing = false
			d.evaluate()
		}
		d.save(t) // si ya se había dado por terminado, vuelve a estar abierto
		d.tellOthers()
		return t
	}
	t.reg.State, t.reg.QueuedAt = "en_cola", time.Now()
	if d.hist == nil || d.hist.Create(&t.reg) != nil {
		d.lastID--
		t.reg.ID = d.lastID // negativo: no choca con los del historial
	}
	t.plan = d.planFor(t.reg.ID, m.Request)
	d.jobs[t.reg.ID] = t
	d.plan.Enqueue(t.plan)
	d.evaluate()
	d.tellOthers()
	if ch := d.cards[m.Card]; ch != nil {
		delete(d.cards, m.Card)
		ch <- t.reg.ID
	}
	if d.network != nil && !m.Request.Loose {
		go d.network.Colour(m.Request.Project)
	}
	return t
}

func (d *Daemon) save(t *job) (err error) {
	if d.hist != nil {
		if err = d.hist.Save(&t.reg); err != nil {
			d.reg.Printf("#%d no se pudo guardar: %v", t.reg.ID, err)
		}
	}
	return err
}

func (d *Daemon) shut(t *job, state string) error {
	if t.reg.State = state; t.reg.End.IsZero() {
		t.reg.End = time.Now()
	}
	if t.reg.StartedAt.IsZero() && len(t.reg.Journey) == 0 && t.reason != "" {
		t.reg.Journey = []history.Stage{{Phase: "espera", MS: t.reg.End.Sub(t.reg.QueuedAt).Milliseconds(), TextLine: t.reason}}
	}
	t.release()
	d.plan.Remove(plan.Key{ID: t.reg.ID})
	delete(d.jobs, t.reg.ID)
	err := d.save(t)
	code := "—"
	if t.reg.ExitCode != nil {
		code = fmt.Sprint(*t.reg.ExitCode)
	}
	d.reg.Printf("#%d %s, exit %s", t.reg.ID, state, code)
	d.finishedJobs++
	d.evaluate()
	d.tellOthers()
	if !t.reg.StartedAt.IsZero() { // lo que no llegó a empezar no se cuenta (R-10)
		go d.announce()
	}
	return err
}

func (d *Daemon) reply(m Msg) Msg {
	switch m.T {
	case "status":
		return Msg{T: "ok", All: d.state()}
	case "dry":
		if m.Request == nil {
			break
		}
		d.setMachines()
		p := d.planFor(0, m.Request)
		mach, n, reason := d.plan.Try(p, time.Now())
		r := Msg{T: "ok", Reason: reason, CPU: d.local.CPU, Cores: min(p.Requested, d.local.Budget)}
		if mach != nil {
			r.Machine, r.Cores, r.Key, r.CPU, r.Away = mach.Name, n, mach.Key, mach.CPU, !mach.Yo
		}
		if !r.Away {
			l := system.Limiting(d.cfg.SO, d.local.CPU, r.Cores, 0)
			r.Limit = &l
		}
		return r
	case "hello":
		// --host acepta el nombre sin distinguir mayúsculas (0002, R-14).
		r := Msg{T: "ok", Machine: d.local.Name, Key: d.local.Key}
		if m.Host != "" {
			k, err := d.peer(m.Host)
			if err != nil {
				return Msg{T: "error", Code: plan.NoCapable, Error: err.Error()}
			}
			r.Key, r.Away = k, k != d.local.Key
		}
		if d.network != nil {
			r.Others = len(d.network.Doc().Members(d.network.Yo())) - 1
		}
		if m.Request != nil {
			r.Stays = d.knowledge.Stay[ofCommand(m.Request.Project, m.Request.Fingerprint)]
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
		if err := d.cancelJob(m.ID, d.local.Name); err != nil {
			return Msg{T: "error", Error: err.Error()}
		}
		return Msg{T: "ok"}
	case "bump":
		if !d.plan.Bump(m.ID) {
			return Msg{T: "error", Error: fmt.Sprintf("#%d no está en la cola", m.ID)}
		}
		d.reg.Printf("#%d pasa al principio de la cola", m.ID)
		d.evaluate()
		return Msg{T: "ok"}
	case "pause", "resume":
		d.plan.Paused = m.T == "pause"
		d.reg.Printf("cola %s", map[bool]string{true: "en pausa", false: "reanudada"}[d.plan.Paused])
		d.evaluate()
		return Msg{T: "ok"}
	case "stop":
		select {
		case <-d.end:
		default:
			d.saveSeen() // antes de contestar: después ya no escribe nada
			close(d.end)
		}
		return Msg{T: "ok"}
	}
	return Msg{T: "error", Error: "petición desconocida: " + m.T}
}

func (d *Daemon) state() *State {
	e := &State{Version: version.Full(), PID: os.Getpid(), Paused: d.plan.Paused, Running: append([]history.Job{}, d.runningJobs()...), Queue: []InQueue{},
		Machines: d.machines(), Config: d.configError}
	if d.network != nil {
		e.Mode, e.Notices = d.network.Doc().Mode.V, d.network.Notices()
		if _, err := d.network.Port(); err != nil {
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
type registry struct {
	mu   sync.Mutex
	path string
	f    *os.File
	n    int64
}

const (
	maxLog = 10 << 20
	files  = 5
)

// Write apunta lo que escriba un ejecutor.
func (r *registry) Write(b []byte) (int, error) {
	if s := strings.TrimSpace(string(b)); s != "" {
		r.Printf("ejecutor: %s", s)
	}
	return len(b), nil
}

func (r *registry) Printf(f string, a ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f != nil && r.n > maxLog {
		r.f.Close()
		r.f = nil
		for i := files - 1; i > 0; i-- {
			de := r.path
			if i > 1 {
				de = fmt.Sprintf("%s.%d", r.path, i-1)
			}
			_ = os.Rename(de, fmt.Sprintf("%s.%d", r.path, i))
		}
	}
	if r.f == nil {
		g, err := os.OpenFile(r.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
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
