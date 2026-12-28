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
	t       *Tubo
	a       Anfitrion
	o       Orden
	d       copia.Destino
	carpeta string // la copia, sin enlaces
	env     []string
	entrada struct { // la que se le da al comando si la de aquí es una tubería callada
		sync.Mutex
		w       *os.File
		cerrada bool
	}
	end End

	mu     sync.Mutex
	p      *proceso.Proceso
	parado bool // hay que terminar lo que corra
	margen time.Duration
	datos  chan []byte // trozos del paquete; nil cierra uno
	copias chan Copia
	adios  chan struct{}
	sigue  chan struct{}
}

// Ejecutar atiende un trabajo por la entrada y la salida estándar (`trun ejecutor`).
func Ejecutar(entrada io.Reader, salida io.Writer) error {
	e := &ejecutor{t: NuevoTubo(entrada, salida), datos: make(chan []byte), copias: make(chan Copia, 1), adios: make(chan struct{}), sigue: make(chan struct{}, 1), margen: margen}
	for _, x := range []struct {
		tipo byte
		v    any
	}{{TAnfitrion, &e.a}, {TOrden, &e.o}} {
		tipo, b, err := e.t.Recibir()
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
	e.end.Sistema = runtime.GOOS
	if err := e.trabajo(ctx); err != nil {
		return err
	}
	if err := e.t.EnviarJSON(TFin, e.end); err != nil {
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
		tipo, b, err := e.t.Recibir()
		if err != nil {
			e.terminar(margenCorte)
			parar()
			return
		}
		switch tipo {
		case TCopia:
			var c Copia
			_ = json.Unmarshal(b, &c)
			e.copias <- c
		case TDatos:
			e.datos <- b
		case TFinDatos:
			e.datos <- nil
		case TTerminar:
			m := margen
			if len(b) == 1 {
				m = time.Duration(b[0]) * time.Second
			}
			e.terminar(m)
		case TAdelante:
			select {
			case e.sigue <- struct{}{}:
			default:
			}
		case TAdios:
			return
		case TCierra:
			e.cerrarEntrada()
		case TTeclas, TTamano, TSenal:
			e.mu.Lock()
			p := e.p
			e.mu.Unlock()
			switch {
			case tipo == TSenal && len(b) == 1 && p == nil:
				e.terminar(margen)
			case tipo == TSenal && len(b) == 1:
				p.Reenviar(syscall.Signal(b[0]))
			case p != nil && tipo == TTeclas:
				p.Teclas(b)
			case p != nil:
				var t proceso.Terminal
				_ = json.Unmarshal(b, &t)
				p.Tamano(t.Filas, t.Columnas)
			}
		}
	}
}

func (e *ejecutor) terminar(m time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.parado, e.margen = true, m
	if e.p != nil {
		go proc.Terminar(e.p.Cmd.Process.Pid, m)
	}
}

func (e *ejecutor) trabajo(ctx context.Context) error {
	if e.o.Copia == "" || e.o.Copia != filepath.Base(e.o.Copia) || !filepath.IsLocal(e.o.Copia) || !filepath.IsLocal(e.a.Equipo) {
		return errors.New("nombre de copia no válido")
	}
	syscall.Umask(e.o.Umask & 0o777)
	e.d = copia.Destino{Almacen: config.Ruta("mirrors", e.a.Equipo, e.o.Copia+".git"), Folder: config.Ruta("work", e.a.Equipo, e.o.Copia)}
	if err := os.MkdirAll(e.d.Folder, 0o700); err != nil {
		return e.sinCopia(err)
	}
	for _, f := range []string{e.d.Folder, e.d.Almacen} { // para la limpieza de R-15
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
	if ss := texto.Secretos(e.a.Entorno); len(ss) > 0 {
		if err := e.t.EnviarJSON(TSecretos, ss); err != nil {
			return err
		}
	}
	if err := e.instalar(ctx); err != nil || e.end.Etapa != "" {
		return err
	}
	return e.correr(ctx)
}

func (e *ejecutor) sinCopia(err error) error {
	e.end.Etapa, e.end.Detalle, e.end.Codigo = EtapaCopia, err.Error(), 1
	return nil
}

// copiar deja la carpeta como la de quien lanza. Si algo falla se pide otra vez, entera
// (R-22).
func (e *ejecutor) copiar(ctx context.Context) error {
	lacks := Tiene{Commit: e.d.Ultima(ctx)}
	for {
		if err := e.t.EnviarJSON(TTiene, lacks); err != nil {
			return err
		}
		var c Copia
		select {
		case c = <-e.copias:
		case <-ctx.Done():
			return ctx.Err()
		}
		err := e.recibir(ctx, c)
		if err == nil {
			err = e.d.Poner(ctx, c.Commit, c.Excluye)
		}
		if err == nil {
			err = e.d.Repositorio(c.Rama, c.Excluye)
		}
		if err == nil || c.Entera || ctx.Err() != nil {
			return err
		}
		if err := e.d.Olvidar(); err != nil {
			return err
		}
		lacks = Tiene{Error: err.Error()}
	}
}

func (e *ejecutor) recibir(ctx context.Context, c Copia) error {
	if !c.Datos {
		return nil
	}
	if c.Entera {
		if err := e.d.Olvidar(); err != nil {
			return errors.Join(err, e.tirar(ctx))
		}
	}
	r, w := io.Pipe()
	hecho := make(chan error, 1)
	go func() {
		err := e.d.Recibir(ctx, r, c.Excluye)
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
	n := strconv.Itoa(e.o.Nucleos)
	mias := []string{"TRUN_JOB=" + strconv.Itoa(e.o.ID), "TRUN_CORES=" + n, "PYTEST_XDIST_AUTO_NUM_WORKERS=" + n,
		"DJANGO_TEST_PROCESSES=" + n, "GIT_CEILING_DIRECTORIES=" + filepath.Dir(e.carpeta), "PWD=" + filepath.Join(e.carpeta, e.o.Cwd)}
	if e.a.Hilos {
		for _, k := range []string{"OMP", "MKL", "OPENBLAS", "NUMEXPR"} {
			mias = append(mias, k+"_NUM_THREADS=1")
		}
		mias = append(mias, "VECLIB_MAXIMUM_THREADS=1")
	}
	e.env = slices.Concat(e.a.Entorno, e.o.Entorno, mias)
	var delante []string
	for _, d := range append([]string{e.o.Cwd, "."}, dirs(e.o.Deps)...) {
		for _, b := range []string{".venv/bin", "node_modules/.bin"} {
			if r := filepath.Join(e.carpeta, d, b); !slices.Contains(delante, r) {
				delante = append(delante, r)
			}
		}
	}
	ruta := proceso.Valor(e.env, "PATH")
	if ruta == "" {
		ruta = "/usr/local/bin:/usr/bin:/bin"
	}
	e.env = append(e.env, "PATH="+strings.Join(append(delante, ruta), ":"))
	e.env = append(e.env, traducir(e.o.Vars, e.o.Raiz, e.carpeta)...)
}

func dirs(ds []perfil.Dependencia) (r []string) {
	for _, d := range ds {
		r = append(r, d.Dir)
	}
	return r
}

// busca dice si un programa está en el PATH del trabajo.
func (e *ejecutor) busca(prog, dir string) bool { return proceso.Buscar(prog, dir, e.env) != "" }

// instalar pone las dependencias si ha cambiado algún lockfile (R-14).
func (e *ejecutor) instalar(ctx context.Context) error {
	apuntes := filepath.Join(e.d.Almacen, "dependencias.json")
	type hecha struct {
		Fingerprint string   `json:"huella"`
		Deja        []string `json:"deja,omitempty"` // carpetas de dependencias que había al acabar
	}
	hechas := map[string]hecha{}
	if b, err := os.ReadFile(apuntes); err == nil {
		_ = json.Unmarshal(b, &hechas)
	}
	algo := false
	t0 := time.Now()
	for i, d := range e.o.Deps {
		if !filepath.IsLocal(d.Dir) || len(d.Instalar) == 0 {
			continue
		}
		dir := filepath.Join(e.carpeta, d.Dir)
		h := sha256.New()
		fmt.Fprintf(h, "%q", d.Instalar)
		for _, l := range d.Lockfiles {
			if filepath.IsLocal(l) {
				b, _ := os.ReadFile(filepath.Join(dir, l))
				fmt.Fprintf(h, "%s %d %s", l, len(b), b)
			}
		}
		huella := hex.EncodeToString(h.Sum(nil)[:12])
		cual := d.Dir + " " + strings.Join(d.Instalar, " ") // en una carpeta puede haber más de una
		missing := func(n string) bool {                    // un trabajo pudo borrarla
			_, err := os.Stat(filepath.Join(e.d.Folder, filepath.FromSlash(n)))
			return err != nil
		}
		if x := hechas[cual]; x.Fingerprint == huella && !slices.ContainsFunc(x.Deja, missing) {
			continue
		}
		algo = true
		linea := strings.Join(d.Instalar, " ")
		_ = e.t.EnviarJSON(TFase, Fase{Fase: FaseInstalando, Texto: linea, SyncMS: e.end.SyncMS})
		if !e.busca(d.Instalar[0], dir) {
			return e.missing(d.Instalar[0])
		}
		sal := &cola{max: maxInstala}
		w := NuevasRutas(sal, e.o.Raiz, e.carpeta, e.d.Folder)
		cod, err := e.lanzar(ctx, proceso.Opciones{Argv: append(e.limite(fmt.Sprintf("-deps%d", i)), d.Instalar...), Dir: dir,
			Env: append(slices.Clone(e.env), "CI=1", "HUSKY=0"), Salida: w, Error: w, Terminal: proceso.Terminal{Juntas: true}})
		if err != nil {
			return err
		}
		w.Vaciar()
		if cod != 0 {
			e.end.Etapa, e.end.Codigo, e.end.Detalle, e.end.Salida = EtapaDeps, cod, linea, sal.final()
			e.end.DepsMS = time.Since(t0).Milliseconds()
			if cod == 127 {
				e.end.Missing = quienFalta(sal.final())
			}
			return nil
		}
		deja, err := e.d.Instalado(ctx) // tras cada una: la siguiente puede fallar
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
	if !e.o.Callada || e.entrada.cerrada {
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
	e.end.Etapa, e.end.Missing, e.end.Codigo, e.end.Detalle = EtapaFalta, prog, 127, "no se encuentra "+prog
	return nil
}

// limite es el prefijo que pone los límites de este equipo.
func (e *ejecutor) limite(sufijo string) []string {
	p := slices.Clone(e.a.Limite.Prefijo)
	for i, x := range p {
		if strings.HasPrefix(x, "--unit=") {
			p[i] = x + sufijo
		}
	}
	return p
}

// lanzar corre un comando y espera a que acabe, sin dejar nada detrás.
func (e *ejecutor) lanzar(ctx context.Context, o proceso.Opciones) (int, error) {
	e.mu.Lock()
	if e.parado {
		e.mu.Unlock()
		return 128 + int(syscall.SIGTERM), ctx.Err()
	}
	p, err := proceso.Lanzar(o)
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
	proc.Terminar(p.Cmd.Process.Pid, m) // lo que siga en segundo plano usa la copia
	return p.Codigo(), ctx.Err()
}

func (e *ejecutor) correr(ctx context.Context) error {
	dir := filepath.Join(e.carpeta, e.o.Cwd)
	argv := traducir(e.o.Argv, e.o.Raiz, e.carpeta)
	if !e.busca(argv[0], dir) {
		return e.missing(argv[0])
	}
	if err := e.t.EnviarJSON(TFase, Fase{Fase: FaseEjecutando, SyncMS: e.end.SyncMS, DepsMS: e.end.DepsMS}); err != nil {
		return err
	}
	if !e.o.Repite { // que quien lanza lo sepa antes: si se corta ahora, no se repite
		select {
		case <-e.sigue:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	final := &cola{max: 4 << 10}
	sal := NuevasRutas(io.MultiWriter(e.t.Escritor(TSalida), final), e.o.Raiz, e.carpeta, e.d.Folder)
	mal := NuevasRutas(io.MultiWriter(e.t.Escritor(TError), final), e.o.Raiz, e.carpeta, e.d.Folder)
	t0 := time.Now()
	entra, err := e.abrirEntrada()
	if err != nil {
		return err
	}
	cod, err := e.lanzar(ctx, proceso.Opciones{Argv: append(e.limite(""), argv...), Dir: dir, Env: e.env, Heredada: entra, Salida: sal, Error: mal, Terminal: e.o.Terminal})
	if e.cerrarEntrada(); entra != nil {
		entra.Close()
	}
	if err != nil {
		return err
	}
	sal.Vaciar()
	mal.Vaciar()
	e.end.Codigo, e.end.MS = cod, time.Since(t0).Milliseconds()
	if cod == 127 && e.o.Repite { // un script pudo hacer cosas antes: vale su código (R-25)
		e.end.Etapa, e.end.Missing, e.end.Detalle = EtapaFalta, quienFalta(final.final()), "el comando terminó con 127"
		return nil
	}
	m, err := e.d.Mirar(ctx)
	if err != nil {
		e.end.Detalle = "no se pudo mirar qué ficheros dejó: " + err.Error()
	}
	e.end.Cambiados, e.end.Nuevos, e.end.Ignorados = m.Cambiados, e.d.Abrir(m.Nuevos, e.o.Vuelve), e.d.Abrir(m.Ignorados, e.o.Vuelve)
	return e.devolver(ctx)
}
