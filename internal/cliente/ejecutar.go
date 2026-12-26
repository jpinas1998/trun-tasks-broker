// Package cliente es el comando `trun`: pide turno a trund, ejecuta el trabajo
// y devuelve su salida y su exit code sin alterarlos (4.1).
package cliente

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"trun/internal/config"
	"trun/internal/copia"
	"trun/internal/daemon"
	"trun/internal/historial"
	"trun/internal/perfil"
	"trun/internal/plan"
	"trun/internal/proc"
	"trun/internal/proceso"
	"trun/internal/repo"
	"trun/internal/resultado"
	"trun/internal/shell"
	"trun/internal/sistema"
	"trun/internal/texto"
)

const (
	SalidaTimeout    = 124
	SalidaReintentar = 75
	SalidaCorte      = 76
	SalidaNoExiste   = 127
	SalidaUso        = 2
	salidaCancelado  = 128 + int(syscall.SIGTERM)

	envTrabajo = "TRUN_JOB"
	envNucleos = "TRUN_CORES"
)

type Opciones struct {
	Nucleos     int
	Timeout     time.Duration
	MaxEspera   time.Duration // <0 = sin límite
	Local       bool
	Motivo      string // por qué --local (RF-08)
	Host        string
	SinReescrib bool
	Simular     bool
	JSON        bool
	Callada     bool
	Comando     bool // `trun -- x`: no buscar una tarea con ese nombre
}

type ejecucion struct {
	o        Opciones
	s        *Salida
	cfg      config.Global
	proy     *config.Proyecto
	cwd      string
	vars     []string // VAR=valor delante del comando
	argv     []string
	original string
	otra     historial.Relanzar // para lanzarlo otra vez desde el panel
	clase    perfil.Clase
	requiere []string
	censor   *texto.Censor
	senales  chan os.Signal
	terminal proceso.Terminal
	agente   bool
	teclas   teclado

	// Para poder correr en otro equipo (salir.go)
	repo        repo.Repo
	raiz        string
	origen      copia.Origen
	nombreTarea string
	repite      bool // se puede lanzar dos veces: un test, un build, o un script que lo dice (R-25)
	otros       int  // cuántos equipos más hay
	ped         daemon.Pedido
	quieto      quieto
	callada     bool // la entrada es una tubería que aún no ha dicho nada
	deps        []perfil.Dependencia
	salidas     []string // relativas a la raíz
	conocidas   bool     // las salidas las sabe trun; no las declara el proyecto
	informes    []string
	aCiegas     bool              // sale sin saber qué ficheros deja: se cuentan todos
	alias       map[string]string // otras formas de nombrar el proyecto en el comando

	// Lo que va pasando (vueltas.go)
	id        int
	sinTrund  error
	perdido   bool // se perdió trund
	esperado  time.Duration
	cortes    int
	noAqui    bool    // aquí no se podría repetir: falta algo
	previa    *pasada // la de otro equipo que se está comprobando aquí
	pendiente *pasada // la última que no pudo correr, por si no hay otra
	relanzado string
	repetido  string
	vuelta    string // por qué corrió aquí si debía salir
	notas     []string
	recorrido []historial.Etapa
}

// Ejecutar lanza un comando o una tarea y devuelve el exit code.
func Ejecutar(o Opciones, args []string) int {
	e := &ejecucion{o: o, s: NuevaSalida(o.JSON, o.Callada), agente: strings.HasPrefix(origen(), "agente"), terminal: proceso.MiTerminal()}
	e.cwd, _ = os.Getwd()
	var err error
	if e.cfg, err = config.Cargar(); err != nil {
		e.s.Aviso("CONFIG_INVALID", err.Error())
	}
	if e.proy, err = config.CargarProyecto(e.cwd); err != nil {
		e.s.Aviso("CONFIG_INVALID", err.Error())
	}
	e.original = shell.Unir(args)
	e.otra = historial.Relanzar{Args: append(o.args(), args...), Cwd: e.cwd}
	e.vars, e.argv = perfil.Asignaciones(args)
	if len(e.argv) == 0 {
		fmt.Fprintln(os.Stderr, "trun: falta el comando")
		return SalidaUso
	}
	reglas := perfil.Reglas(e.cfg, e.proy)
	if e.proy != nil {
		e.requiere = e.proy.Proyecto.Requiere
		if t, ok := e.proy.Tareas[e.argv[0]]; ok && !o.Comando {
			if cod := e.tarea(t, reglas); cod != 0 {
				return cod
			}
		}
	}
	if e.clase.Nombre == "" {
		e.clase = perfil.Clasificar(reglas, e.argv, e.cwd)
	}
	e.requiere = append(slices.Clone(e.requiere), e.clase.Requiere...)
	e.censor = texto.NuevoCensor(append(os.Environ(), e.vars...))
	if e.censor.Limpiar(e.original) != e.original {
		e.otra.Args, e.otra.Secreto = nil, true
	}
	e.situar()

	e.senales = make(chan os.Signal, 8)
	signal.Notify(e.senales, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE) // que un `| head` no nos mate a medias
	switch {
	case o.Simular:
		signal.Reset()
		return e.simular()
	case os.Getenv(envTrabajo) != "":
		return e.anidado()
	case e.clase.Nombre == perfil.Interactivo:
		return e.interactivo()
	}
	return e.encolar()
}

// situar dice de qué proyecto es el comando y qué carpeta habría que copiar.
func (e *ejecucion) situar() {
	e.repo = repo.De(e.cwd)
	if !e.repo.ConGit() && e.proy != nil {
		e.repo = repo.De(e.proy.Raiz)
	}
	e.raiz = e.repo.Raiz
	if r, err := filepath.EvalSymlinks(e.cwd); err == nil {
		e.cwd = r // la raíz ya viene sin enlaces: las rutas tienen que casar
	}
	e.origen = copia.Origen{Raiz: e.raiz, Almacen: config.Ruta("objetos", copia.Huella(e.raiz)+".git")}
	if e.repo.ConGit() {
		e.origen.Comun = e.repo.Comun
	}
	if e.proy != nil {
		for _, i := range e.proy.Copia.Incluir { // en .trun.toml son relativos a su carpeta
			if rel, err := filepath.Rel(e.raiz, filepath.Join(resuelta(e.proy.Raiz), i)); err == nil && filepath.IsLocal(rel) {
				e.origen.Incluir = append(e.origen.Incluir, filepath.ToSlash(rel))
			}
		}
	}
	e.repite = e.clase.Nombre == perfil.Test || e.clase.Nombre == perfil.Build || e.clase.Repetir
}

func resuelta(d string) string {
	if r, err := filepath.EvalSymlinks(d); err == nil {
		return r
	}
	return d
}

// tarea sustituye el nombre por su comando de .trun.toml (RF-33).
func (e *ejecucion) tarea(t config.Tarea, reglas []perfil.Regla) int {
	nombre, args := e.argv[0], e.argv[1:]
	if i := slices.Index(args, "--"); i >= 0 {
		args = append(slices.Clone(args[:i]), args[i+1:]...)
	}
	linea := t.Run
	if extra := shell.Unir(args); strings.Contains(linea, "{args}") {
		linea = strings.TrimSpace(strings.ReplaceAll(linea, "{args}", extra))
	} else if extra != "" {
		linea += " " + extra
	}
	argv, simple := shell.Dividir(linea)
	if !simple {
		argv = []string{"/bin/sh", "-c", linea}
	}
	vars, argv := perfil.Asignaciones(argv)
	if len(argv) == 0 {
		fmt.Fprintf(os.Stderr, "trun: la tarea %q no tiene comando\n", nombre)
		return SalidaUso
	}
	e.vars, e.argv = append(e.vars, vars...), argv
	if err := os.Chdir(e.proy.Raiz); err == nil {
		e.cwd = e.proy.Raiz
	}
	e.nombreTarea = nombre
	e.clase = perfil.Clasificar(reglas, e.argv, e.cwd)
	if r, ok := perfil.Buscar(reglas, t.Perfil); ok {
		e.clase.Regla = r
	}
	if t.Salidas != nil {
		e.clase.Salidas = t.Salidas
	}
	if t.Repetir != nil {
		e.clase.Repetir = *t.Repetir
	}
	if t.Nucleos != nil {
		e.clase.Nucleos = *t.Nucleos
	}
	if t.VueltaLocal != "" {
		e.clase.VueltaLocal = t.VueltaLocal
	}
	e.requiere = append(slices.Clone(e.requiere), t.Requiere...)
	return 0
}

func existe(cmd string, vars []string) bool {
	for _, v := range vars {
		if p, ok := strings.CutPrefix(v, "PATH="); ok && !strings.Contains(cmd, "/") {
			for _, d := range filepath.SplitList(p) {
				if st, err := os.Stat(filepath.Join(d, cmd)); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
					return true
				}
			}
			return false
		}
	}
	_, err := exec.LookPath(cmd)
	return err == nil
}

func (e *ejecucion) pedidos() int {
	n := e.clase.Nucleos
	if e.o.Nucleos > 0 {
		n = e.o.Nucleos
	}
	return max(1, n) // cada equipo lo recorta a lo que tiene
}

func (e *ejecucion) solicitud(t string) daemon.Mensaje {
	nombre := e.repo.Nombre
	if e.proy != nil && e.proy.Proyecto.Nombre != "" {
		nombre = e.proy.Proyecto.Nombre
	}
	return daemon.Mensaje{T: t, Pedido: &e.ped, Ficha: ficha, Relanzar: &e.otra, Trabajo: &historial.Trabajo{Origen: origen(), Repo: nombre, Worktree: e.repo.Arbol, Cwd: e.cwd,
		Perfil: e.clase.Nombre, Runner: e.clase.Runner, CmdOriginal: e.censor.Limpiar(e.original), NucleosPedidos: e.ped.Nucleos,
		Proyecto: e.ped.Proyecto, Huella: e.ped.Huella, Repetible: e.repite, Suelto: e.ped.Suelto, Exige: append(slices.Clone(e.ped.Requiere), e.ped.Herramientas...)}}
}

// Lo que pone el panel al relanzar: no es del trabajo, así que no pasa a su entorno.
const (
	envOrigen = "TRUN_ORIGEN"
	envFicha  = "TRUN_FICHA"
)

var ficha, lanzador = quitarVar(envFicha), quitarVar(envOrigen)

// callar: a uno relanzado desde el panel nadie lo lee por stderr en cuanto está en la cola, y
// quien se lo dio es trund: si se reinicia, escribir ahí lo mataría (0004, R-9).
func callar() {
	if ficha == "" {
		return
	}
	ficha = ""
	if f, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0); err == nil {
		_ = unix.Dup2(int(f.Fd()), int(os.Stderr.Fd()))
		f.Close()
	}
}

func quitarVar(n string) string {
	v := os.Getenv(n)
	_ = os.Unsetenv(n)
	return v
}

// args son las opciones como se escribieron, menos el motivo de --local: son para lanzarlo
// otra vez desde el panel, y eso lo hace una persona.
func (o Opciones) args() (r []string) {
	seg := func(d time.Duration) string { return strconv.FormatFloat(d.Seconds(), 'f', -1, 64) }
	if o.Nucleos > 0 {
		r = append(r, "--cores", strconv.Itoa(o.Nucleos))
	}
	if o.Timeout > 0 {
		r = append(r, "--timeout", seg(o.Timeout))
	}
	if o.MaxEspera >= 0 {
		r = append(r, "--max-wait", seg(o.MaxEspera))
	}
	if o.Local {
		r = append(r, "--local")
	}
	if o.Host != "" {
		r = append(r, "--host", o.Host)
	}
	if o.SinReescrib {
		r = append(r, "--no-rewrite")
	}
	if o.Comando {
		r = append(r, "--")
	}
	return r
}

func origen() string {
	switch {
	case lanzador != "":
		return lanzador
	case os.Getenv("CLAUDECODE") != "":
		return "agente: Claude Code"
	case os.Getenv("CODEX_SANDBOX") != "" || os.Getenv("CODEX_THREAD_ID") != "" || os.Getenv("CODEX_CI") != "":
		return "agente: Codex"
	}
	return "terminal"
}

func (e *ejecucion) final(n int) []string {
	if e.o.SinReescrib {
		return e.argv
	}
	return e.clase.Ajustar(e.argv, n)
}

// entorno prepara las variables del trabajo (RF-27). Lo que el usuario escribió
// delante del comando manda sobre lo de trun.
func (e *ejecucion) entorno(id, n int) []string {
	v := []string{envTrabajo + "=" + strconv.Itoa(id), envNucleos + "=" + strconv.Itoa(n), "PYTEST_XDIST_AUTO_NUM_WORKERS=" + strconv.Itoa(n),
		"DJANGO_TEST_PROCESSES=" + strconv.Itoa(n)}
	if e.cfg.SO.HilosBlasAUno {
		for _, k := range []string{"OMP", "MKL", "OPENBLAS", "NUMEXPR"} {
			v = append(v, k+"_NUM_THREADS=1")
		}
		v = append(v, "VECLIB_MAXIMUM_THREADS=1")
	}
	return slices.Concat(os.Environ(), v, e.vars)
}

func (e *ejecucion) simular() int {
	if e.clase.Nombre == perfil.Interactivo {
		e.s.emitir("simulacion", campos{"perfil": e.clase.Nombre, "comando": e.argv, "motivo": "no pasa por la cola"}, false,
			"interactivo: se ejecutaría ya en local, sin cola: %s", shell.Unir(e.argv))
		return 0
	}
	if cod := e.saludar(); cod != 0 {
		return cod
	}
	r, err := Consultar(e.solicitud("dry"))
	if err != nil {
		e.s.Error("DAEMON_UNAVAILABLE", err.Error())
		return 1
	}
	maq, cuando := r.Maquina, "arrancaría ya"
	if maq == "" {
		maq, cuando = "el primero que pueda", "esperaría en cola"
		if e.otros == 0 {
			maq = sistema.Nombre()
		}
	}
	limite := "los de ese equipo"
	if r.Limite != nil {
		limite = r.Limite.Texto
	}
	cmd := shell.Unir(append(slices.Clone(e.vars), e.final(r.Nucleos)...))
	extra := ""
	if e.otros > 0 && e.ped.Aqui != "" {
		if e.ped.Aqui != r.Motivo {
			extra = "\n       se queda  " + e.ped.Aqui
		}
		if e.quieto.como != "" {
			extra += "\n       declara   " + e.quieto.como
		}
	}
	e.s.emitir("simulacion", campos{"perfil": e.clase.Nombre, "runner": e.clase.Runner, "maquina": maq, "nucleos": r.Nucleos,
		"limite_so": limite, "comando": cmd, "motivo": r.Motivo, "admitido": r.Maquina != "", "se_queda": e.quieto.porque, "declarar": e.quieto.como}, false,
		"simulación: %s\n       perfil    %s · %s\n       máquina   %s\n       núcleos   %d\n       límite    %s\n       comando   %s\n       motivo    %s%s",
		cuando, e.clase.Nombre, e.clase.Runner, maq, r.Nucleos, limite, e.censor.Limpiar(cmd), r.Motivo, extra)
	return 0
}

// anidado: ya estamos dentro de un trabajo admitido (RF-12).
func (e *ejecucion) anidado() int {
	n, err := strconv.Atoi(os.Getenv(envNucleos))
	if err != nil || n < 1 {
		n = e.pedidos()
	}
	id, _ := strconv.Atoi(os.Getenv(envTrabajo))
	argv := e.final(n)
	if cod := e.faltaAqui(); cod != 0 {
		return cod
	}
	if e.o.Timeout == 0 {
		signal.Reset()
		if err := proceso.Reemplazar(argv, e.entorno(id, n)); err != nil {
			e.s.Error("COMMAND_NOT_FOUND", err.Error())
			return SalidaNoExiste
		}
	}
	cod, _ := e.correr(argv, e.entorno(id, n), io.Discard, nil, nil)
	return cod
}

// interactivo: servidores de desarrollo y modos watch no ocupan turno, porque
// no terminan nunca. Solo se les baja la prioridad.
func (e *ejecucion) interactivo() int {
	if e.o.Host != "" && !strings.EqualFold(e.o.Host, sistema.Nombre()) {
		if r, err := Consultar(daemon.Mensaje{T: "hello", Host: e.o.Host}); err != nil || r.Fuera {
			fmt.Fprintln(os.Stderr, "trun: un servidor de desarrollo o un modo watch no va a otro equipo")
			return SalidaUso
		}
	}
	if cod := e.faltaAqui(); cod != 0 {
		return cod
	}
	l := sistema.Limitar(e.cfg.SO, 0, 1, os.Getpid())
	if runtime.GOOS != "darwin" { // un cgroup de 1 núcleo ahogaría al servidor
		l = sistema.Limite{Texto: fmt.Sprintf("nice %d", e.cfg.SO.Nice), Prefijo: []string{"nice", "-n", strconv.Itoa(e.cfg.SO.Nice)}}
	}
	e.s.fase("ejecucion", campos{"perfil": e.clase.Nombre, "limite_so": l.Texto}, "▶ interactivo · sin cola · %s", l.Texto)
	signal.Reset()
	if e.o.Timeout > 0 {
		cod, _ := e.correr(append(l.Prefijo, e.argv...), slices.Concat(os.Environ(), e.vars), io.Discard, nil, nil)
		return cod
	}
	if err := proceso.Reemplazar(append(l.Prefijo, e.argv...), slices.Concat(os.Environ(), e.vars)); err != nil {
		e.s.Error("COMMAND_NOT_FOUND", err.Error())
	}
	return SalidaNoExiste
}

type respuesta struct {
	m   daemon.Mensaje
	err error
}

func escuchar(c *Conexion) <-chan respuesta {
	ch := make(chan respuesta, 4)
	go func() {
		for {
			m, err := c.Recibir()
			ch <- respuesta{m, err}
			if err != nil {
				return
			}
		}
	}()
	return ch
}

// correrAqui ejecuta en este equipo un trabajo que ya tiene sitio.
func (e *ejecucion) correrAqui(c *Conexion, ch <-chan respuesta, m daemon.Mensaje, espera time.Duration) *pasada {
	argv := e.final(m.Nucleos)
	p := &pasada{adm: m, inicio: time.Now(), cmd: e.censor.Limpiar(shell.Unir(append(slices.Clone(e.vars), argv...)))}
	e.s.fase("admision", campos{"id": m.ID, "maquina": m.Maquina, "nucleos": m.Nucleos, "motivo": m.Motivo, "espera_ms": espera.Milliseconds()}, "")
	cambio := ""
	if p.cmd != e.censor.Limpiar(e.original) {
		cambio = " · " + p.cmd
	}
	if m.Antes != "" {
		cambio += " · " + m.Antes
	}
	e.s.fase("ejecucion", campos{"id": m.ID, "perfil": e.clase.Nombre, "maquina": m.Maquina, "nucleos": m.Nucleos, "limite_so": m.Limite.Texto, "comando": p.cmd},
		"▶ #%d %s · %s · %s · %s · espera %s%s", m.ID, e.clase.Nombre, m.Maquina, texto.Plural(m.Nucleos, "núcleo", "núcleos"), m.Limite.Texto, texto.Duracion(espera), cambio)

	ruta := config.Ruta("logs", fmt.Sprintf("%d.log", m.ID))
	reg, cerrar := e.registro(ruta)
	cancelar := make(chan struct{})
	p.alta = e.deAlta(p, ruta, espera)
	enlace := &enlace{c: c, sol: p.alta, cancelar: cancelar, fin: make(chan struct{}), soltado: make(chan struct{})}
	p.cod, p.estado = e.correr(append(slices.Clone(m.Limite.Prefijo), argv...), e.entorno(m.ID, m.Nucleos), reg, cancelar, func(pid int) {
		_ = c.Enviar(daemon.Mensaje{T: "phase", Fase: "ejecutando", PID: pid, CmdFinal: p.cmd, Log: ruta})
		enlace.sol.PID = pid
		go enlace.vigilar(ch)
	})
	p.fin = time.Now()
	cerrar()
	p.res, p.huella = e.analizar(m.ID)
	enlace.cerrar()
	return p
}

// deAlta es con lo que se vuelve a contar a trund un trabajo que ya tenía sitio, si se reinicia.
func (e *ejecucion) deAlta(p *pasada, ruta string, espera time.Duration) *daemon.Mensaje {
	sol, m := e.solicitud("run"), p.adm
	t := sol.Trabajo
	t.ID, t.NucleosConcedidos, t.Maquina, t.Clave, t.Red, t.LimiteSO = m.ID, m.Nucleos, m.Maquina, m.Clave, m.Red, m.Limite.Texto
	t.CmdFinal, t.Log, t.Estado = p.cmd, ruta, "ejecutando"
	t.Encolado, t.Inicio = p.inicio.Add(-espera), p.inicio
	return &sol
}

// enlace mantiene informado a trund mientras corre el comando. Si trund se
// reinicia, el trabajo sigue y se vuelve a dar de alta.
type enlace struct {
	c        *Conexion
	sol      *daemon.Mensaje
	cancelar chan struct{}
	fin      chan struct{} // el comando terminó
	soltado  chan struct{} // vigilar ya no usa c
}

func (l *enlace) vigilar(ch <-chan respuesta) {
	defer close(l.soltado)
	avisado := false
	for {
		select {
		case <-l.fin:
			return
		case r := <-ch:
			if r.err == nil {
				if r.m.T == "cancel" && !avisado {
					avisado = true
					close(l.cancelar)
				}
				continue
			}
		}
		l.c.Close()
		for {
			select {
			case <-l.fin:
				return
			case <-time.After(time.Second):
			}
			c, err := marcar()
			if err != nil {
				continue
			}
			l.sol.Adoptar = true
			if c.Enviar(*l.sol) == nil {
				*l.c, ch = *c, escuchar(c) // quien lo lanzó sigue con la misma conexión
				break
			}
			c.Close()
		}
	}
}

// cerrar deja la conexión para quien lanzó el trabajo.
func (l *enlace) cerrar() {
	close(l.fin)
	if l.sol.PID > 0 {
		<-l.soltado
	}
}

// correr lanza el comando y espera a que acabe, atendiendo señales, timeout y
// cancelación.
func (e *ejecucion) correr(argv, env []string, reg io.Writer, cancelar <-chan struct{}, alArrancar func(int)) (cod int, estado string) {
	restaurar := func() {}
	defer func() { restaurar() }()
	p, err := proceso.Lanzar(proceso.Opciones{Argv: argv, Env: env, Terminal: e.terminal, Heredada: os.Stdin,
		Salida: io.MultiWriter(os.Stdout, mudo{reg}), Error: io.MultiWriter(os.Stderr, mudo{reg})})
	if err != nil {
		e.s.Error("COMMAND_NOT_FOUND", err.Error())
		return SalidaNoExiste, "fallido"
	}
	if t := e.terminal; t.Salida || t.Error {
		if t.Entrada {
			restaurar = e.crudo(p.Teclas)
		}
		t.AlCambiar(p.Tamano)
	}
	if alArrancar != nil {
		alArrancar(p.Cmd.Process.Pid)
	}
	var plazo <-chan time.Time
	if e.o.Timeout > 0 {
		plazo = time.After(e.o.Timeout)
	}
	terminar := func() { go proc.Terminar(p.Cmd.Process.Pid, 10*time.Second) }
	for {
		select {
		case <-p.Fin:
			cod = p.Codigo()
			switch {
			case estado == "timeout":
				proc.Terminar(p.Cmd.Process.Pid, 0) // nietos que sobrevivieran a su padre
				return SalidaTimeout, estado
			case estado != "":
				proc.Terminar(p.Cmd.Process.Pid, 0)
				return cod, estado
			case cod == 0:
				return cod, "ok"
			}
			return cod, "fallido"
		case s := <-e.senales:
			estado = "cancelado"
			p.Reenviar(s.(syscall.Signal))
		case <-plazo:
			estado, plazo = "timeout", nil
			terminar()
		case <-cancelar:
			estado, cancelar = "cancelado", nil
			terminar()
		}
	}
}

func (e *ejecucion) registro(ruta string) (io.Writer, func()) {
	_ = os.MkdirAll(filepath.Dir(ruta), 0o700)
	f, err := os.OpenFile(ruta, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return io.Discard, func() {}
	}
	r := proceso.NuevoRegistro(f, e.censor)
	return r, r.Cerrar
}

var numeros = regexp.MustCompile(`[0-9]+`)

// analizar lee el final del registro: los resúmenes siempre van al final. La huella es la
// de la salida sin colores ni números, que cambian de una vez a otra.
func (e *ejecucion) analizar(id int) (r *resultado.Resumen, huella string) {
	f, err := os.Open(config.Ruta("logs", fmt.Sprintf("%d.log", id)))
	if err != nil {
		return nil, ""
	}
	defer f.Close()
	const cola = 4 << 20
	if st, err := f.Stat(); err == nil && st.Size() > cola {
		_, _ = f.Seek(-cola, io.SeekEnd)
	}
	b, _ := io.ReadAll(f)
	if e.clase.Nombre == perfil.Test {
		r = resultado.Analizar(e.clase.Runner, string(b))
	}
	return r, copia.Huella(numeros.ReplaceAllString(daemon.Limpia(string(b)), "0"))
}

func (e *ejecucion) resumen(p *pasada) {
	id, cod, estado, r, d := p.adm.ID, p.cod, p.estado, p.res, p.dura()
	c := campos{"id": id, "estado": estado, "exit_code": cod, "duracion_ms": d.Milliseconds(), "maquina": p.adm.Maquina}
	for k, v := range map[string]string{"red": p.adm.Red, "relanzado_de": e.relanzado, "repetido": e.repetido} {
		if v != "" {
			c[k] = v
		}
	}
	if len(e.notas) > 0 {
		c["notas"] = e.notas
	}
	partes := []string{fmt.Sprintf("■ #%d exit %d", id, cod), texto.Duracion(d), p.donde()}
	if estado == "timeout" || estado == "cancelado" || estado == "cortado" {
		partes = append(partes, estado)
	}
	if e.relanzado != "" && estado != "cortado" {
		partes = append(partes, "relanzado tras cortarse "+e.relanzado)
	}
	if r != nil {
		c["tests"] = r
		if r.Cero() {
			partes = append(partes, "0 tests ejecutados")
		} else {
			partes = append(partes, texto.Plural(r.OK, "aprobado", "aprobados"), texto.Plural(r.Fallidos, "fallido", "fallidos"))
		}
		if r.Omitidos > 0 || !r.Cero() {
			partes = append(partes, texto.Plural(r.Omitidos, "omitido", "omitidos"))
		}
	}
	e.s.fase("resultado", c, "%s", strings.Join(partes, " · "))
	defer func() {
		for _, n := range e.notas {
			if !e.s.JSON && !e.s.Callada {
				fmt.Fprintln(os.Stderr, "[trun]   "+n)
			}
		}
	}()
	if r == nil {
		return
	}
	if r.Cero() && estado != "timeout" && estado != "cancelado" {
		e.s.Aviso("NO_TESTS_COLLECTED", "el runner no ejecutó ningún test")
	}
	if e.s.JSON || e.s.Callada {
		return
	}
	for i, f := range r.Fallos {
		if i == 10 {
			fmt.Fprintf(os.Stderr, "[trun]   … y %d más: trun logs %d\n", len(r.Fallos)-10, id)
			break
		}
		lugar := f.Fichero
		if f.Linea > 0 {
			lugar += ":" + strconv.Itoa(f.Linea)
		}
		fmt.Fprintf(os.Stderr, "[trun]   ✖ %s · %s · %s\n", lugar, f.Test, f.Mensaje)
	}
}

// sinDaemon ejecuta en local con prioridad baja cuando trund no responde: trun
// nunca debe dejar bloqueado a un agente (RF-11, RNF-06).
func (e *ejecucion) sinDaemon() int {
	switch {
	case e.o.Host != "" && e.ped.Aqui == "":
		e.s.Error("DAEMON_UNAVAILABLE", "sin trund no se puede mandar a "+e.o.Host)
		return SalidaReintentar
	case e.ped.Prohibir && e.ped.Aqui == "":
		e.s.Error(plan.SinVuelta, "sin trund no se puede mandar a otro equipo, y `vuelta_a_local = \"prohibir\"` no lo deja correr aquí")
		return SalidaReintentar
	}
	if cod := e.faltaAqui(); cod != 0 {
		return cod
	}
	if e.previa != nil {
		e.previa.rec.Tirar()
	}
	n := max(1, min(e.pedidos(), e.cfg.NucleosPresupuesto(config.Logicos())))
	argv := e.final(n)
	l := sistema.Limitar(e.cfg.SO, 0, n, os.Getpid())
	t := e.solicitud("run").Trabajo
	t.Estado, t.Encolado, t.Inicio = "ejecutando", time.Now(), time.Now()
	t.Maquina, t.NucleosConcedidos, t.LimiteSO = sistema.Nombre(), n, l.Texto
	t.CmdFinal, t.VueltaLocal = e.censor.Limpiar(shell.Unir(argv)), "trund no responde"
	h, err := historial.Abrir()
	if err == nil {
		defer h.Cerrar()
		err = h.Crear(t)
	}
	if err != nil {
		t.ID = -os.Getpid()
	}
	t.Log = config.Ruta("logs", fmt.Sprintf("%d.log", t.ID))
	e.s.fase("ejecucion", campos{"id": t.ID, "perfil": e.clase.Nombre, "maquina": t.Maquina, "nucleos": n, "limite_so": l.Texto, "comando": t.CmdFinal},
		"▶ #%d %s · %s · %s · %s · sin cola", t.ID, e.clase.Nombre, t.Maquina, texto.Plural(n, "núcleo", "núcleos"), l.Texto)
	reg, cerrar := e.registro(t.Log)
	cod, estado := e.correr(append(slices.Clone(l.Prefijo), argv...), e.entorno(t.ID, n), reg, nil, nil)
	cerrar()
	res, _ := e.analizar(t.ID)
	t.Estado, t.ExitCode, t.Tests, t.Fin = estado, &cod, res, time.Now()
	if err == nil {
		_ = h.Guardar(t)
	}
	e.resumen(&pasada{adm: daemon.Mensaje{ID: t.ID, Maquina: t.Maquina}, cod: cod, estado: estado, res: res, inicio: t.Inicio, fin: t.Fin})
	return cod
}

// teclado reparte lo que se escribe en el terminal: un solo lector para toda la vida del
// proceso, porque una lectura a medias se quedaría con la primera tecla de la siguiente.
type teclado struct {
	una sync.Once
	a   atomic.Pointer[func([]byte)]
}

// crudo pasa cada tecla al comando, Ctrl-C incluido, hasta que se restaura.
func (e *ejecucion) crudo(a func([]byte)) (restaurar func()) {
	vuelve := proceso.Crudo()
	e.teclas.a.Store(&a)
	e.teclas.una.Do(func() {
		go func() {
			b := make([]byte, 4<<10)
			for {
				n, err := os.Stdin.Read(b)
				if f := e.teclas.a.Load(); f != nil && n > 0 {
					(*f)(b[:n])
				}
				if err != nil {
					return
				}
			}
		}()
	})
	var una sync.Once
	return func() { una.Do(func() { e.teclas.a.Store(nil); vuelve() }) }
}
