package remoto

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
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
	"syscall"
	"time"

	"trun/internal/config"
	"trun/internal/copia"
	"trun/internal/perfil"
	"trun/internal/proc"
	"trun/internal/proceso"
	"trun/internal/texto"
)

const (
	margen      = 10 * time.Second // entre SIGTERM y SIGKILL, al cancelar
	margenCorte = 3 * time.Second  // y si se ha perdido a quien lanzó: en 20 s no queda nada (R-23)
	maxInstala  = 256 << 10
)

// ejecutor corre un trabajo de otro equipo. Es un proceso aparte del servicio: si trund
// muere, pierde la entrada y termina lo que lanzó.
type ejecutor struct {
	t       *Pipe
	a       HostInfo
	o       Order
	d       copia.Target
	carpeta string // la copia, sin enlaces
	env     []string
	entrada struct { // la que se le da al comando si la de aquí es una tubería callada
		sync.Mutex
		w       *os.File
		cerrada bool
	}
	end End

	mu     sync.Mutex
	p      *proceso.Process
	parado bool // hay que terminar lo que corra
	margen time.Duration
	datos  chan []byte // trozos del paquete; nil cierra uno
	copias chan Copy
	adios  chan struct{}
	sigue  chan struct{}
}

// Ejecutar atiende un trabajo por la entrada y la salida estándar (`trun ejecutor`).
func Execute(entrada io.Reader, salida io.Writer) error {
	e := &ejecutor{t: NewPipe(entrada, salida), datos: make(chan []byte), copias: make(chan Copy, 1), adios: make(chan struct{}), sigue: make(chan struct{}, 1), margen: margen}
	for _, x := range []struct {
		tipo byte
		v    any
	}{{THost, &e.a}, {TOrder, &e.o}} {
		tipo, b, err := e.t.Receive()
		if err != nil {
			return err
		}
		if tipo != x.tipo {
			return fmt.Errorf("se esperaba %c y llegó %c", x.tipo, tipo)
		}
		if err := json.Unmarshal(b, x.v); err != nil {
			return err
		}
	}
	ctx, parar := context.WithCancel(context.Background())
	defer parar()
	// Si el servicio se para, el sistema puede mandar la señal a los dos a la vez: el
	// trabajo no puede quedar suelto. Y una salida que ya no lee nadie no lo mata a medias.
	senal := make(chan os.Signal, 1)
	signal.Notify(senal, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	go func() {
		<-senal
		e.terminar(margenCorte)
		parar()
	}()
	go e.escuchar(parar)
	e.end.System = runtime.GOOS
	if err := e.trabajo(ctx); err != nil {
		return err
	}
	if err := e.t.SendJSON(TEnd, e.end); err != nil {
		return err
	}
	select { // que lo último llegue antes de cerrar
	case <-e.adios:
	case <-time.After(time.Minute):
	}
	return nil
}

// escuchar atiende lo que manda quien lanza. Si se pierde, se termina todo.
func (e *ejecutor) escuchar(parar func()) {
	defer close(e.adios)
	for {
		tipo, b, err := e.t.Receive()
		if err != nil {
			e.terminar(margenCorte)
			parar()
			return
		}
		switch tipo {
		case TCopy:
			var c Copy
			_ = json.Unmarshal(b, &c)
			e.copias <- c
		case TData:
			e.datos <- b
		case TDataEnd:
			e.datos <- nil
		case TTerminate:
			m := margen
			if len(b) == 1 {
				m = time.Duration(b[0]) * time.Second
			}
			e.terminar(m)
		case TProceed:
			select {
			case e.sigue <- struct{}{}:
			default:
			}
		case TBye:
			return
		case TCloseInput:
			e.cerrarEntrada()
		case TKeys, TSize, TSignal:
			e.mu.Lock()
			p := e.p
			e.mu.Unlock()
			switch {
			case tipo == TSignal && len(b) == 1 && p == nil:
				e.terminar(margen)
			case tipo == TSignal && len(b) == 1:
				p.Forward(syscall.Signal(b[0]))
			case p != nil && tipo == TKeys:
				p.Keys(b)
			case p != nil:
				var t proceso.Terminal
				_ = json.Unmarshal(b, &t)
				p.Size(t.Rows, t.Columns)
			}
		}
	}
}

func (e *ejecutor) terminar(m time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.parado, e.margen = true, m
	if e.p != nil {
		go proc.Terminate(e.p.Cmd.Process.Pid, m)
	}
}

func (e *ejecutor) trabajo(ctx context.Context) error {
	if e.o.Copy == "" || e.o.Copy != filepath.Base(e.o.Copy) || !filepath.IsLocal(e.o.Copy) || !filepath.IsLocal(e.a.Peer) {
		return errors.New("nombre de copia no válido")
	}
	syscall.Umask(e.o.Umask & 0o777)
	e.d = copia.Target{Store: config.Path("mirrors", e.a.Peer, e.o.Copy+".git"), Folder: config.Path("work", e.a.Peer, e.o.Copy)}
	if err := os.MkdirAll(e.d.Folder, 0o700); err != nil {
		return e.sinCopia(err)
	}
	for _, f := range []string{e.d.Folder, e.d.Store} { // para la limpieza de R-15
		_ = os.Chtimes(f, time.Now(), time.Now())
	}
	var err error
	if e.carpeta, err = filepath.EvalSymlinks(e.d.Folder); err != nil {
		return e.sinCopia(err)
	}
	t0 := time.Now()
	if err := e.copiar(ctx); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return e.sinCopia(err)
	}
	e.end.SyncMS = time.Since(t0).Milliseconds()
	e.entorno()
	if ss := texto.Secrets(e.a.Environ); len(ss) > 0 {
		if err := e.t.SendJSON(TSecrets, ss); err != nil {
			return err
		}
	}
	if err := e.instalar(ctx); err != nil || e.end.Stage != "" {
		return err
	}
	return e.correr(ctx)
}

func (e *ejecutor) sinCopia(err error) error {
	e.end.Stage, e.end.Detail, e.end.Code = StageCopy, err.Error(), 1
	return nil
}

// copiar deja la carpeta como la de quien lanza. Si algo falla se pide otra vez, entera
// (R-22).
func (e *ejecutor) copiar(ctx context.Context) error {
	lacks := Has{Commit: e.d.Latest(ctx)}
	for {
		if err := e.t.SendJSON(THas, lacks); err != nil {
			return err
		}
		var c Copy
		select {
		case c = <-e.copias:
		case <-ctx.Done():
			return ctx.Err()
		}
		err := e.recibir(ctx, c)
		if err == nil {
			err = e.d.Put(ctx, c.Commit, c.Excludes)
		}
		if err == nil {
			err = e.d.Repository(c.Branch, c.Excludes)
		}
		if err == nil || c.Whole || ctx.Err() != nil {
			return err
		}
		if err := e.d.Forget(); err != nil {
			return err
		}
		lacks = Has{Error: err.Error()}
	}
}

func (e *ejecutor) recibir(ctx context.Context, c Copy) error {
	if !c.HasData {
		return nil
	}
	if c.Whole {
		if err := e.d.Forget(); err != nil {
			return errors.Join(err, e.tirar(ctx))
		}
	}
	r, w := io.Pipe()
	hecho := make(chan error, 1)
	go func() {
		err := e.d.Receive(ctx, r, c.Excludes)
		r.CloseWithError(errors.New("git ha terminado")) // si aún escriben, que no se queden esperando
		hecho <- err
	}()
	for {
		select {
		case b := <-e.datos:
			if b == nil {
				w.Close()
				return <-hecho
			}
			_, _ = w.Write(b) // si falla, lo cuenta Recibir; el resto se tira
		case <-ctx.Done():
			w.CloseWithError(ctx.Err())
			<-hecho
			return ctx.Err()
		}
	}
}

// tirar lee lo que ya viene de camino.
func (e *ejecutor) tirar(ctx context.Context) error {
	for {
		select {
		case b := <-e.datos:
			if b == nil {
				return nil
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// entorno junta el del terminal de este equipo, lo que viaja y lo que pone trun, con las
// herramientas del proyecto delante (R-13 y R-17).
func (e *ejecutor) entorno() {
	n := strconv.Itoa(e.o.Cores)
	mias := []string{"TRUN_JOB=" + strconv.Itoa(e.o.ID), "TRUN_CORES=" + n, "PYTEST_XDIST_AUTO_NUM_WORKERS=" + n,
		"DJANGO_TEST_PROCESSES=" + n, "GIT_CEILING_DIRECTORIES=" + filepath.Dir(e.carpeta), "PWD=" + filepath.Join(e.carpeta, e.o.Cwd)}
	if e.a.Threads {
		for _, k := range []string{"OMP", "MKL", "OPENBLAS", "NUMEXPR"} {
			mias = append(mias, k+"_NUM_THREADS=1")
		}
		mias = append(mias, "VECLIB_MAXIMUM_THREADS=1")
	}
	e.env = slices.Concat(e.a.Environ, e.o.Environ, mias)
	var delante []string
	for _, d := range append([]string{e.o.Cwd, "."}, dirs(e.o.Deps)...) {
		for _, b := range []string{".venv/bin", "node_modules/.bin"} {
			if r := filepath.Join(e.carpeta, d, b); !slices.Contains(delante, r) {
				delante = append(delante, r)
			}
		}
	}
	ruta := proceso.ValueOf(e.env, "PATH")
	if ruta == "" {
		ruta = "/usr/local/bin:/usr/bin:/bin"
	}
	e.env = append(e.env, "PATH="+strings.Join(append(delante, ruta), ":"))
	e.env = append(e.env, traducir(e.o.Vars, e.o.Root, e.carpeta)...)
}

func dirs(ds []perfil.Dependency) (r []string) {
	for _, d := range ds {
		r = append(r, d.Dir)
	}
	return r
}

// busca dice si un programa está en el PATH del trabajo.
func (e *ejecutor) busca(prog, dir string) bool { return proceso.Find(prog, dir, e.env) != "" }

// instalar pone las dependencias si ha cambiado algún lockfile (R-14).
func (e *ejecutor) instalar(ctx context.Context) error {
	apuntes := filepath.Join(e.d.Store, "dependencias.json")
	type hecha struct {
		Fingerprint string   `json:"huella"`
		Leaves      []string `json:"deja,omitempty"` // carpetas de dependencias que había al acabar
	}
	hechas := map[string]hecha{}
	if b, err := os.ReadFile(apuntes); err == nil {
		_ = json.Unmarshal(b, &hechas)
	}
	algo := false
	t0 := time.Now()
	for i, d := range e.o.Deps {
		if !filepath.IsLocal(d.Dir) || len(d.Install) == 0 {
			continue
		}
		dir := filepath.Join(e.carpeta, d.Dir)
		h := sha256.New()
		fmt.Fprintf(h, "%q", d.Install)
		for _, l := range d.Lockfiles {
			if filepath.IsLocal(l) {
				b, _ := os.ReadFile(filepath.Join(dir, l))
				fmt.Fprintf(h, "%s %d %s", l, len(b), b)
			}
		}
		huella := hex.EncodeToString(h.Sum(nil)[:12])
		cual := d.Dir + " " + strings.Join(d.Install, " ") // en una carpeta puede haber más de una
		missing := func(n string) bool {                   // un trabajo pudo borrarla
			_, err := os.Stat(filepath.Join(e.d.Folder, filepath.FromSlash(n)))
			return err != nil
		}
		if x := hechas[cual]; x.Fingerprint == huella && !slices.ContainsFunc(x.Leaves, missing) {
			continue
		}
		algo = true
		linea := strings.Join(d.Install, " ")
		_ = e.t.SendJSON(TPhase, Phase{Phase: PhaseInstalling, TextLine: linea, SyncMS: e.end.SyncMS})
		if !e.busca(d.Install[0], dir) {
			return e.missing(d.Install[0])
		}
		sal := &cola{max: maxInstala}
		w := NewPaths(sal, e.o.Root, e.carpeta, e.d.Folder)
		cod, err := e.lanzar(ctx, proceso.Options{Argv: append(e.limite(fmt.Sprintf("-deps%d", i)), d.Install...), Dir: dir,
			Env: append(slices.Clone(e.env), "CI=1", "HUSKY=0"), Output: w, Error: w, Terminal: proceso.Terminal{Together: true}})
		if err != nil {
			return err
		}
		w.Drain()
		if cod != 0 {
			e.end.Stage, e.end.Code, e.end.Detail, e.end.Output = StageDeps, cod, linea, sal.final()
			e.end.DepsMS = time.Since(t0).Milliseconds()
			if cod == 127 {
				e.end.Missing = quienFalta(sal.final())
			}
			return nil
		}
		deja, err := e.d.Installed(ctx) // tras cada una: la siguiente puede fallar
		if err != nil {
			return e.sinCopia(err)
		}
		mia := "" // las de su carpeta: otra instalación tendrá las suyas
		if d.Dir != "." && d.Dir != "" {
			mia = filepath.ToSlash(filepath.Clean(d.Dir)) + "/"
		}
		deja = slices.DeleteFunc(deja, func(n string) bool { return !strings.HasPrefix(n, mia) })
		hechas[cual] = hecha{huella, deja}
		b, _ := json.Marshal(hechas)
		if err := os.WriteFile(apuntes, b, 0o600); err != nil {
			return e.sinCopia(err)
		}
	}
	if algo {
		e.end.DepsMS = time.Since(t0).Milliseconds()
	}
	return nil
}

// abrirEntrada da al comando una tubería tan callada como la de quien lo lanzó. Con la
// entrada cerrada, un comando que la lee creería que no había datos.
func (e *ejecutor) abrirEntrada() (*os.File, error) {
	e.entrada.Lock()
	defer e.entrada.Unlock()
	if !e.o.Quiet || e.entrada.cerrada {
		return nil, nil
	}
	r, w, err := os.Pipe()
	e.entrada.w = w
	return r, err
}

func (e *ejecutor) cerrarEntrada() {
	e.entrada.Lock()
	defer e.entrada.Unlock()
	if e.entrada.cerrada = true; e.entrada.w != nil {
		e.entrada.w.Close()
		e.entrada.w = nil
	}
}

// cola guarda solo el final de lo que se escribe, por las dos salidas a la vez.
type cola struct {
	mu  sync.Mutex
	b   []byte
	max int
}

func (c *cola) final() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return bytes.Clone(c.b)
}

func (c *cola) Write(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.b = append(c.b, b...)
	if len(c.b) > 2*c.max {
		c.b = bytes.Clone(c.b[len(c.b)-c.max:])
	}
	return len(b), nil
}

var reFalta = regexp.MustCompile(`(?m)(?:command not found: (\S+)|(\S+): (?:command )?not found|env: [‘'"]?([^\s:’'"]+)[’'"]?: No such file)`)

// quienFalta saca de un «command not found» el nombre del programa.
func quienFalta(b []byte) string {
	ms := reFalta.FindAllSubmatch(b, -1)
	if len(ms) == 0 {
		return ""
	}
	m := ms[len(ms)-1]
	return string(bytes.Join(m[1:], nil))
}

func (e *ejecutor) missing(prog string) error {
	e.end.Stage, e.end.Missing, e.end.Code, e.end.Detail = StageMissing, prog, 127, "no se encuentra "+prog
	return nil
}

// limite es el prefijo que pone los límites de este equipo.
func (e *ejecutor) limite(sufijo string) []string {
	p := slices.Clone(e.a.Limit.Prefix)
	for i, x := range p {
		if strings.HasPrefix(x, "--unit=") {
			p[i] = x + sufijo
		}
	}
	return p
}

// lanzar corre un comando y espera a que acabe, sin dejar nada detrás.
func (e *ejecutor) lanzar(ctx context.Context, o proceso.Options) (int, error) {
	e.mu.Lock()
	if e.parado {
		e.mu.Unlock()
		return 128 + int(syscall.SIGTERM), ctx.Err()
	}
	p, err := proceso.Spawn(o)
	if err != nil {
		e.mu.Unlock()
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return 127, nil
		}
		return 0, err
	}
	e.p = p
	e.mu.Unlock()
	<-p.End
	e.mu.Lock()
	m := time.Second
	if e.parado {
		m = e.margen
	}
	e.p = nil
	e.mu.Unlock()
	proc.Terminate(p.Cmd.Process.Pid, m) // lo que siga en segundo plano usa la copia
	return p.Code(), ctx.Err()
}

func (e *ejecutor) correr(ctx context.Context) error {
	dir := filepath.Join(e.carpeta, e.o.Cwd)
	argv := traducir(e.o.Argv, e.o.Root, e.carpeta)
	if !e.busca(argv[0], dir) {
		return e.missing(argv[0])
	}
	if err := e.t.SendJSON(TPhase, Phase{Phase: PhaseRunning, SyncMS: e.end.SyncMS, DepsMS: e.end.DepsMS}); err != nil {
		return err
	}
	if !e.o.Repeats { // que quien lanza lo sepa antes: si se corta ahora, no se repite
		select {
		case <-e.sigue:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	final := &cola{max: 4 << 10}
	sal := NewPaths(io.MultiWriter(e.t.Writer(TStdout), final), e.o.Root, e.carpeta, e.d.Folder)
	mal := NewPaths(io.MultiWriter(e.t.Writer(TStderr), final), e.o.Root, e.carpeta, e.d.Folder)
	t0 := time.Now()
	entra, err := e.abrirEntrada()
	if err != nil {
		return err
	}
	cod, err := e.lanzar(ctx, proceso.Options{Argv: append(e.limite(""), argv...), Dir: dir, Env: e.env, Inherited: entra, Output: sal, Error: mal, Terminal: e.o.Terminal})
	if e.cerrarEntrada(); entra != nil {
		entra.Close()
	}
	if err != nil {
		return err
	}
	sal.Drain()
	mal.Drain()
	e.end.Code, e.end.MS = cod, time.Since(t0).Milliseconds()
	if cod == 127 && e.o.Repeats { // un script pudo hacer cosas antes: vale su código (R-25)
		e.end.Stage, e.end.Missing, e.end.Detail = StageMissing, quienFalta(final.final()), "el comando terminó con 127"
		return nil
	}
	m, err := e.d.Look(ctx)
	if err != nil {
		e.end.Detail = "no se pudo mirar qué ficheros dejó: " + err.Error()
	}
	e.end.Changed, e.end.Added, e.end.Ignored = m.Changed, e.d.Open(m.Added, e.o.ComesBack), e.d.Open(m.Ignored, e.o.ComesBack)
	return e.devolver(ctx)
}
