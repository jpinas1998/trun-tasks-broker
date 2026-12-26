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
	reg     historial.Trabajo
	pedido  *Pedido
	plan    *plan.Trabajo
	cx      *conexion
	vivo    *canal.Vivo // la reserva en el equipo que lo ejecuta, si no es este
	pid     int
	arranco int64 // marca de inicio de pid, por si el sistema lo reutiliza

	posicion int // la última que se dijo; -1, ninguna
	avisado  time.Time
	motivo   string // último motivo registrado
}

type conexion struct {
	net.Conn
	mu sync.Mutex
}

func (c *conexion) enviar(m Mensaje) {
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
	local    *plan.Maquina
	caps     []string
	trabajos map[int]*trabajo
	hist     *historial.DB
	ultimoID int // solo si no hay historial
	reg      *registro
	cpu      sistema.CPU
	fin      chan struct{}
	arranque time.Time

	red         *vincular.Gestor // nil si la conexión entre equipos no pudo prepararse
	lejos       map[string]*lejano
	fallosAct   map[string]string // por qué no se pudo actualizar con cada equipo
	actuando    map[string]bool   // con cuáles se está actualizando
	ajenos      map[plan.Clave]*ajeno
	serie       int
	sabe        *sabe
	entorno     []string // lo que ve el terminal de la persona; nil hasta que se lee
	disco       int64
	cambio      chan struct{}
	releer      chan struct{} // el entorno del terminal, sin esperar a la hora
	limpiando   sync.Mutex
	vistos      []vincular.Vecino // la última lista de equipos que se pueden vincular
	renovando   string            // con cuál, si se está cambiando este programa
	ajustes     sync.Mutex        // antes que mu: un cambio del panel no se cruza con la lectura de config.toml
	marcaConfig string            // cómo estaba config.toml la última vez que se leyó
	errorConfig string
	leida       map[string]string // los ajustes comunes que dice config.toml

	dias       [2]int // los que se usan para limpiar salidas y copias (0004, R-25)
	limpieza   *Limpieza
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

func Socket() string { return config.Ruta("trun.sock") }

// Servir arranca trund y no vuelve hasta que se le pide parar.
func Servir() error {
	syscall.Umask(0o077)
	if err := os.MkdirAll(config.Ruta("logs"), 0o700); err != nil {
		return err
	}
	cerrojo, err := os.OpenFile(config.Ruta("trund.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer cerrojo.Close()
	if syscall.Flock(int(cerrojo.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return nil // ya hay otro trund en marcha
	}

	d := &Daemon{fichas: map[string]chan int{}, caidas: map[string]caida{}, trabajos: map[int]*trabajo{}, plan: &plan.Plan{}, fin: make(chan struct{}), arranque: time.Now(), lejos: map[string]*lejano{},
		fallosAct: map[string]string{}, actuando: map[string]bool{}, ajenos: map[plan.Clave]*ajeno{}, sabe: leerSabe(), disco: -1, cambio: make(chan struct{}, 1), releer: make(chan struct{}, 1),
		reg: &registro{ruta: config.Ruta("daemon.log")}, cpu: sistema.CPU{Ventana: time.Second}}
	d.local = &plan.Maquina{Nombre: sistema.Nombre(), Yo: true}
	d.ponerCapacidades(sistema.Presentes(os.Getenv("PATH"))) // hasta que se lea el entorno del terminal
	d.plan.Anadir(d.local)
	d.mirarDisco()
	d.recargar()
	d.leerDias()
	d.leerVistos()
	d.leerCerrados()
	// Dos medidas antes de aceptar nada: sin ellas el primer trabajo se admitiría
	// creyendo que la CPU está libre.
	d.cpu.Medir()
	for i := 0; i < 10 && !d.medir(); i++ {
		time.Sleep(150 * time.Millisecond)
	}
	if d.hist, err = historial.Abrir(); err != nil {
		d.reg.Printf("sin historial: %v", err)
	} else {
		defer d.hist.Cerrar()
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
		if d.faltan, err = d.hist.EnMarcha(d.local.Clave); err != nil {
			d.reg.Printf("no se sabe qué estaba en marcha: %v", err)
		}
		d.plan.Faltan = len(d.faltan) > 0
		d.mu.Unlock()
	}
	go d.leyendoEntorno(ctx)
	go func() { // al arrancar hay cosas más urgentes
		for espera := time.Minute; ; espera = 24 * time.Hour {
			select {
			case <-ctx.Done():
				return
			case <-time.After(espera):
				d.limpiarCopias(ctx)
			}
		}
	}()
	go func() {
		if err := programas.GuardarPropio(); err != nil {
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
	d.reg.Printf("trund %s en marcha: %s, %d núcleos para trun", version.Completa(), d.local.Nombre, d.local.Presupuesto)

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
			editado := n%4 == 0 && marcaDe(config.Ruta("config.toml")) != d.marcaConfig
			if n%4 == 0 && len(d.cerrados) > 0 {
				d.avisosPanel(d.maquinas()) // olvida los cerrados que ya se han arreglado
			}
			pendiente := n%120 == 0 && d.limpieza != nil && d.limpieza.Pide != nil
			d.mu.Unlock()
			if editado {
				d.recargar()
			}
			if pendiente {
				go d.contarLimpieza() // cada día hay más
			}
			if n == vuelven {
				d.mu.Lock()
				d.plan.Faltan = false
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
		case <-d.fin:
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
	n, err := d.hist.Huerfanos(slices.Collect(maps.Keys(d.trabajos)))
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
	c := d.cpu.Medir()
	if c >= 0 {
		antes := d.local.Frenada
		d.plan.MedirCPU(d.local, c)
		d.apuntarCPU(c, time.Now())
		if d.local.Frenada != antes {
			d.reg.Printf("CPU al %.0f %%: admisión %s", c, map[bool]string{true: "frenada", false: "abierta"}[d.local.Frenada])
		}
	}
	return c >= 0
}

// usar pone en marcha una configuración. Con d.mu tomado, o antes de servir.
func (d *Daemon) usar(g config.Global) {
	d.cfg = g
	d.local.Presupuesto = g.NucleosPresupuesto(config.Logicos())
	d.plan.U = plan.Umbrales{Alto: g.Admision.CPUHigh, Bajo: g.Admision.CPULow,
		Separacion: time.Duration(g.Admision.AdmitSpacingS * float64(time.Second))}
}

// evaluar admite lo que quepa y avisa a los que esperan. Con d.mu tomado.
func (d *Daemon) evaluar() {
	ahora := time.Now()
	d.ponerMaquinas()
	for _, p := range d.plan.Evaluar(ahora) {
		t := d.trabajos[p.ID]
		switch {
		case p.Fin != "":
			d.reg.Printf("#%d no corre: %s, %s", p.ID, p.Fin, p.Motivo)
			t.cx.enviar(Mensaje{T: "none", ID: p.ID, Codigo: p.Fin, Motivo: p.Motivo})
		case p.Reservando:
			go d.reservar(t, p.Maquina)
		default:
			d.admitir(t, d.local, sistema.Limitar(d.cfg.SO, d.local.CPU, p.Concedidos, p.ID), "", nil)
		}
	}
	for i, p := range d.plan.Cola {
		t := d.trabajos[p.ID]
		pos := i + 1
		if p.Reservando {
			// Pedir sitio tarda milisegundos: solo se dice que se ha recibido el encargo.
			if pos = 0; t.posicion >= 0 && ahora.Sub(t.avisado) < avisarCola {
				continue
			}
		} else if p.Motivo != t.motivo {
			t.motivo = p.Motivo
			d.reg.Printf("#%d espera (%d en la cola): %s", p.ID, i+1, p.Motivo)
		}
		if t.posicion != pos || ahora.Sub(t.avisado) >= avisarCola {
			t.posicion, t.avisado = pos, ahora
			t.cx.enviar(Mensaje{T: "queued", ID: p.ID, Posicion: pos, Motivo: p.Motivo, CPU: d.local.CPU, EnCurso: d.resumenEnCurso()})
		}
	}
}

func (d *Daemon) avisos() []vincular.Aviso {
	if d.red == nil {
		return nil
	}
	return d.red.Avisos()
}

// enCurso son los trabajos lanzados desde aquí que ya corren, donde sea.
func (d *Daemon) enCurso() (r []historial.Trabajo) {
	for _, t := range d.trabajos {
		if t.plan.Concedidos > 0 && !t.plan.Reservando {
			r = append(r, t.reg)
		}
	}
	slices.SortFunc(r, func(a, b historial.Trabajo) int { return a.ID - b.ID })
	return r
}

func (d *Daemon) resumenEnCurso() []string {
	var r []string
	varios := len(d.plan.Maquinas) > 1
	for _, t := range d.enCurso() {
		s := fmt.Sprintf("#%d %s %s@%s", t.ID, t.Runner, t.Repo, t.Worktree)
		if varios {
			s += " en " + t.Maquina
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
		var m Mensaje
		if err := json.Unmarshal(s.Bytes(), &m); err != nil {
			c.enviar(Mensaje{T: "error", Error: "mensaje no válido"})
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
		case m.T == "run" && mio == nil && m.Trabajo != nil && m.Pedido != nil:
			mio = d.encolar(c, m)
		case m.T == "phase" && mio != nil:
			if mio.reg.Estado = m.Fase; m.PID > 0 {
				mio.pid, mio.arranco = m.PID, proc.Inicio(m.PID)
			}
			if m.CmdFinal != "" {
				mio.reg.CmdFinal, mio.reg.Log = m.CmdFinal, m.Log
			}
			d.guardar(mio)
			d.contar()
		case m.T == "again" && mio != nil && m.Pedido != nil:
			d.otraVez(mio, m.Pedido)
		case m.T == "done" && mio != nil:
			m.Anotar(&mio.reg)
			r := Mensaje{T: "noted"}
			if err := d.cerrar(mio, m.Estado); err != nil {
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
	if pid > 0 && (proc.Inicio(pid) == arranco || proc.Inicio(pid) == 0) {
		proc.Terminar(pid, time.Second)
	}
	d.mu.Lock()
	d.reg.Printf("#%d: el cliente desapareció", mio.reg.ID)
	d.cerrar(mio, "cancelado")
	d.mu.Unlock()
}

// Anotar pone en un trabajo lo que cuenta su «done».
func (m Mensaje) Anotar(r *historial.Trabajo) {
	r.Estado, r.ExitCode, r.Tests = m.Estado, &m.Exit, m.Tests
	if m.Tests != nil {
		r.Runner = m.Tests.Runner
	}
	x := m.Trabajo
	if x == nil {
		return
	}
	r.SyncMS, r.DepsMS, r.VueltaLocal, r.Instantanea, r.Relanzado, r.Repetido, r.Recorrido = x.SyncMS, x.DepsMS, x.VueltaLocal, x.Instantanea, x.Relanzado, x.Repetido, x.Recorrido
	if x.Clave != "" && x.Clave != r.Clave { // vale lo de otro equipo, no la última ejecución
		r.Clave, r.Maquina, r.Red, r.Inicio, r.Fin, r.NucleosConcedidos, r.LimiteSO, r.CmdFinal = x.Clave, x.Maquina, x.Red, x.Inicio, x.Fin, x.NucleosConcedidos, x.LimiteSO, x.CmdFinal
	}
}

// sinCerrojo atiende lo que habla con otros equipos o cambia el grupo: puede tardar y
// no debe parar la cola.
func (d *Daemon) sinCerrojo(ctx context.Context, c *conexion, m Mensaje) bool {
	switch m.T {
	case "accion":
		go func() {
			v, err := d.accion(ctx, m.Accion, m.Cuerpo, m.Persona)
			c.responder(v, err)
		}()
	case "link":
		go func() {
			var x Eleccion
			_ = json.Unmarshal(m.Cuerpo, &x)
			r, err := d.vincular(ctx, x.IDs, m.Persona, func(p vincular.Paso) { c.enviar(Mensaje{T: "step", Paso: &p}) })
			c.responder(r, err)
		}()
	case "mark":
		if m.Apunte != nil {
			d.apuntar(*m.Apunte)
		}
		c.enviar(Mensaje{T: "ok"})
	case "cancel":
		if m.Host == "" {
			return false
		}
		c.responder(nil, d.cancelarAjeno(m.Host, m.ID))
	case "pause", "resume":
		if d.red == nil {
			return false
		}
		d.red.Pausar(m.T == "pause")
		c.enviar(Mensaje{T: "ok"})
	case "reload":
		d.recargar()
		d.releerEntorno()
		d.mu.Lock()
		r := Mensaje{T: "ok"}
		if d.errorConfig != "" {
			r = Mensaje{T: "error", Error: d.errorConfig}
		}
		d.reg.Printf("configuración recargada: %d núcleos, CPU %.0f–%.0f %%", d.local.Presupuesto, d.plan.U.Bajo, d.plan.U.Alto)
		d.mu.Unlock()
		c.enviar(r)
	default:
		return false
	}
	return true
}

func (c *conexion) responder(v any, err error) {
	r := Mensaje{T: "ok"}
	if err != nil {
		r = Mensaje{T: "error", Error: err.Error()}
	} else if v != nil {
		r.Cuerpo, _ = json.Marshal(v)
	}
	c.enviar(r)
}

// planear pasa un pedido al planificador, con lo que suele durar (R-4).
func (d *Daemon) planear(id int, p *Pedido) *plan.Trabajo {
	t := p.plan(id)
	if d.hist != nil && d.cfg.Admision.LocalPreference > 0 && len(d.plan.Maquinas) > 1 {
		dura, ok := d.hist.Habitual(p.Proyecto, p.Huella)
		t.Corto = ok && dura.Seconds() < d.cfg.Admision.LocalPreference
	}
	return t
}

func (d *Daemon) encolar(c *conexion, m Mensaje) *trabajo {
	t := &trabajo{reg: *m.Trabajo, pedido: m.Pedido, cx: c, posicion: -1}
	t.reg.Relanzar = m.Relanzar
	if m.Adoptar {
		if t.reg.ID == 0 || d.trabajos[t.reg.ID] != nil {
			return nil
		}
		t.plan = m.Pedido.plan(t.reg.ID)
		t.plan.Concedidos = t.reg.NucleosConcedidos
		t.pid, t.arranco = m.PID, proc.Inicio(m.PID)
		d.trabajos[t.reg.ID] = t
		d.plan.Adoptar(t.plan, d.local)
		d.reg.Printf("#%d readoptado tras reiniciar trund", t.reg.ID)
		d.faltan = slices.DeleteFunc(d.faltan, func(id int) bool { return id == t.reg.ID })
		if d.plan.Faltan && len(d.faltan) == 0 {
			d.plan.Faltan = false
			d.evaluar()
		}
		d.guardar(t) // si ya se había dado por terminado, vuelve a estar abierto
		d.contar()
		return t
	}
	t.reg.Estado, t.reg.Encolado = "en_cola", time.Now()
	if d.hist == nil || d.hist.Crear(&t.reg) != nil {
		d.ultimoID--
		t.reg.ID = d.ultimoID // negativo: no choca con los del historial
	}
	t.plan = d.planear(t.reg.ID, m.Pedido)
	d.trabajos[t.reg.ID] = t
	d.plan.Encolar(t.plan)
	d.evaluar()
	d.contar()
	if ch := d.fichas[m.Ficha]; ch != nil {
		delete(d.fichas, m.Ficha)
		ch <- t.reg.ID
	}
	if d.red != nil && !m.Pedido.Suelto {
		go d.red.Colorear(m.Pedido.Proyecto)
	}
	return t
}

func (d *Daemon) guardar(t *trabajo) (err error) {
	if d.hist != nil {
		if err = d.hist.Guardar(&t.reg); err != nil {
			d.reg.Printf("#%d no se pudo guardar: %v", t.reg.ID, err)
		}
	}
	return err
}

func (d *Daemon) cerrar(t *trabajo, estado string) error {
	if t.reg.Estado = estado; t.reg.Fin.IsZero() {
		t.reg.Fin = time.Now()
	}
	if t.reg.Inicio.IsZero() && len(t.reg.Recorrido) == 0 && t.motivo != "" {
		t.reg.Recorrido = []historial.Etapa{{Fase: "espera", MS: t.reg.Fin.Sub(t.reg.Encolado).Milliseconds(), Texto: t.motivo}}
	}
	t.soltar()
	d.plan.Quitar(plan.Clave{ID: t.reg.ID})
	delete(d.trabajos, t.reg.ID)
	err := d.guardar(t)
	codigo := "—"
	if t.reg.ExitCode != nil {
		codigo = fmt.Sprint(*t.reg.ExitCode)
	}
	d.reg.Printf("#%d %s, exit %s", t.reg.ID, estado, codigo)
	d.terminados++
	d.evaluar()
	d.contar()
	if !t.reg.Inicio.IsZero() { // lo que no llegó a empezar no se cuenta (R-10)
		go d.anunciar()
	}
	return err
}

func (d *Daemon) responder(m Mensaje) Mensaje {
	switch m.T {
	case "status":
		return Mensaje{T: "ok", Todo: d.estado()}
	case "dry":
		if m.Pedido == nil {
			break
		}
		d.ponerMaquinas()
		p := d.planear(0, m.Pedido)
		maq, n, motivo := d.plan.Probar(p, time.Now())
		r := Mensaje{T: "ok", Motivo: motivo, CPU: d.local.CPU, Nucleos: min(p.Pedidos, d.local.Presupuesto)}
		if maq != nil {
			r.Maquina, r.Nucleos, r.Clave, r.CPU, r.Fuera = maq.Nombre, n, maq.Clave, maq.CPU, !maq.Yo
		}
		if !r.Fuera {
			l := sistema.Limitar(d.cfg.SO, d.local.CPU, r.Nucleos, 0)
			r.Limite = &l
		}
		return r
	case "hello":
		// --host acepta el nombre sin distinguir mayúsculas (0002, R-14).
		r := Mensaje{T: "ok", Maquina: d.local.Nombre, Clave: d.local.Clave}
		if m.Host != "" {
			k, err := d.equipo(m.Host)
			if err != nil {
				return Mensaje{T: "error", Codigo: plan.SinCapacidad, Error: err.Error()}
			}
			r.Clave, r.Fuera = k, k != d.local.Clave
		}
		if d.red != nil {
			r.Otros = len(d.red.Doc().Miembros(d.red.Yo())) - 1
		}
		if m.Pedido != nil {
			r.Queda = d.sabe.Quedan[delComando(m.Pedido.Proyecto, m.Pedido.Huella)]
			r.SinAqui = m.Pedido.plan(0).Falta(d.local)
		}
		return r
	case "stats":
		if d.hist == nil {
			return Mensaje{T: "error", Error: "no hay historial"}
		}
		f, err := d.hist.Estadisticas(time.Now().AddDate(0, 0, -max(1, m.Dias)))
		if err != nil {
			return Mensaje{T: "error", Error: err.Error()}
		}
		return Mensaje{T: "ok", Filas: f}
	case "job":
		if t := d.trabajos[m.ID]; t != nil {
			return Mensaje{T: "ok", Trabajo: &t.reg}
		}
		if d.hist != nil {
			if t, _ := d.hist.Uno(m.ID); t != nil {
				return Mensaje{T: "ok", Trabajo: t}
			}
		}
		return Mensaje{T: "error", Error: fmt.Sprintf("no existe el trabajo #%d", m.ID)}
	case "cancel":
		if err := d.cancelar(m.ID, d.local.Nombre); err != nil {
			return Mensaje{T: "error", Error: err.Error()}
		}
		return Mensaje{T: "ok"}
	case "bump":
		if !d.plan.Subir(m.ID) {
			return Mensaje{T: "error", Error: fmt.Sprintf("#%d no está en la cola", m.ID)}
		}
		d.reg.Printf("#%d pasa al principio de la cola", m.ID)
		d.evaluar()
		return Mensaje{T: "ok"}
	case "pause", "resume":
		d.plan.Pausada = m.T == "pause"
		d.reg.Printf("cola %s", map[bool]string{true: "en pausa", false: "reanudada"}[d.plan.Pausada])
		d.evaluar()
		return Mensaje{T: "ok"}
	case "stop":
		select {
		case <-d.fin:
		default:
			d.guardarVistos() // antes de contestar: después ya no escribe nada
			close(d.fin)
		}
		return Mensaje{T: "ok"}
	}
	return Mensaje{T: "error", Error: "petición desconocida: " + m.T}
}

func (d *Daemon) estado() *Estado {
	e := &Estado{Version: version.Completa(), PID: os.Getpid(), Pausada: d.plan.Pausada, EnCurso: append([]historial.Trabajo{}, d.enCurso()...), Cola: []EnCola{},
		Maquinas: d.maquinas(), Config: d.errorConfig}
	if d.red != nil {
		e.Modo, e.Avisos = d.red.Doc().Modo.V, d.red.Avisos()
		if _, err := d.red.Puerto(); err != nil {
			e.Puerto = err.Error()
		}
	}
	for i, p := range d.plan.Cola {
		e.Cola = append(e.Cola, EnCola{d.trabajos[p.ID].reg, i + 1, p.Motivo})
	}
	if d.hist != nil {
		e.Recientes, _ = d.hist.Recientes(5)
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
