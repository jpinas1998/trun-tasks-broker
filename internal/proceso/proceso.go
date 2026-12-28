// Package proceso arranca un comando y lleva su salida sin alterarla: aquí, a donde iba
// la de trun; en un trabajo de otro equipo, a la conexión con él.
package proceso

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
	"golang.org/x/term"

	"trun/internal/proc"
	"trun/internal/texto"
)

// Terminal dice qué canales de quien lanza son un terminal, y su tamaño.
type Terminal struct {
	Entrada  bool   `json:"entrada,omitempty"`
	Salida   bool   `json:"salida,omitempty"`
	Error    bool   `json:"error,omitempty"`
	Juntas   bool   `json:"juntas,omitempty"` // salida y error van al mismo sitio
	Filas    uint16 `json:"filas,omitempty"`
	Columnas uint16 `json:"columnas,omitempty"`
}

// MiTerminal describe los canales de este proceso.
func MiTerminal() Terminal {
	t := Terminal{Entrada: EsTTY(os.Stdin) && enPrimerPlano(os.Stdin), Salida: EsTTY(os.Stdout), Error: EsTTY(os.Stderr), Juntas: mismoDestino(os.Stdout, os.Stderr)}
	t.medir()
	return t
}

func (t *Terminal) medir() {
	f := os.Stdout
	if !t.Salida {
		f = os.Stderr
	}
	if t.Salida || t.Error {
		if w, err := pty.GetsizeFull(f); err == nil {
			t.Filas, t.Columnas = w.Rows, w.Cols
		}
	}
}

// AlCambiar avisa de cada cambio de tamaño del terminal.
func (t Terminal) AlCambiar(f func(filas, columnas uint16)) {
	if !t.Salida && !t.Error {
		return
	}
	cambio := make(chan os.Signal, 1)
	signal.Notify(cambio, syscall.SIGWINCH)
	go func() {
		for range cambio {
			t.medir()
			f(t.Filas, t.Columnas)
		}
	}()
}

// Crudo deja que el terminal mande cada tecla, Ctrl-C incluido, al comando.
func Crudo() (restaurar func()) {
	viejo, err := term.MakeRaw(int(os.Stdin.Fd()))
	if err != nil {
		return func() {}
	}
	var una sync.Once
	return func() { una.Do(func() { _ = term.Restore(int(os.Stdin.Fd()), viejo) }) }
}

// Opciones de un comando.
type Opciones struct {
	Argv, Env []string
	Dir       string
	Terminal  Terminal
	Salida    io.Writer
	Error     io.Writer
	// Heredada es la entrada de este proceso, si el comando la recibe tal cual. Sin
	// ella, en un terminal se escribe con Teclas y, si no, el comando no recibe nada.
	Heredada *os.File
}

// Proceso es el comando en marcha.
type Proceso struct {
	Cmd     *exec.Cmd
	End     chan struct{}
	copias  []*copia
	amo     *os.File // terminal del comando, si lo tiene
	mismoPG bool     // comparte grupo con trun: el terminal ya le manda Ctrl-C
	estado  syscall.WaitStatus
}

type copia struct {
	hecho      chan struct{}
	leyendo    atomic.Bool
	ultimoByte atomic.Int64
}

// Lanzar arranca el comando conservando lo que ve: si la salida de trun es un terminal,
// la suya también lo es; y si salida y error van al mismo sitio, comparten un único
// canal para que no se desordenen.
func Lanzar(o Opciones) (*Proceso, error) {
	t := o.Terminal
	p := &Proceso{Cmd: exec.Command(o.Argv[0], o.Argv[1:]...), End: make(chan struct{})}
	p.Cmd.Env, p.Cmd.Dir = o.Env, o.Dir
	if r := Buscar(o.Argv[0], o.Dir, o.Env); r != "" { // con el PATH del comando, no con el de trun
		p.Cmd.Path, p.Cmd.Err = r, nil
	}
	if o.Heredada != nil {
		p.Cmd.Stdin = o.Heredada
	}
	var cerrar []*os.File
	defer func() {
		for _, f := range cerrar {
			f.Close()
		}
	}()

	switch {
	case t.Salida || t.Error:
		amo, esclavo, err := pty.Open()
		if err != nil {
			return nil, err
		}
		cerrar = append(cerrar, esclavo)
		p.amo = amo
		p.Tamano(t.Filas, t.Columnas)
		visible, ctty := o.Salida, 1
		if t.Salida {
			p.Cmd.Stdout = esclavo
		} else {
			visible, ctty = o.Error, 2
		}
		if t.Error {
			p.Cmd.Stderr = esclavo
		}
		if t.Entrada {
			p.Cmd.Stdin, ctty = esclavo, 0
		}
		p.Cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: ctty}
		p.copiar(amo, visible)
	case t.Entrada && o.Heredada != nil:
		p.mismoPG = true
	default:
		p.Cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}

	tubo := func(destino io.Writer) (*os.File, error) {
		r, w, err := os.Pipe()
		if err != nil {
			return nil, err
		}
		cerrar = append(cerrar, w)
		p.copiar(r, destino)
		return w, nil
	}
	if !t.Salida {
		w, err := tubo(o.Salida)
		if err != nil {
			return nil, err
		}
		p.Cmd.Stdout = w
		if !t.Error && t.Juntas {
			p.Cmd.Stderr = w
		}
	}
	if p.Cmd.Stderr == nil {
		w, err := tubo(o.Error)
		if err != nil {
			return nil, err
		}
		p.Cmd.Stderr = w
	}

	if err := p.Cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		_ = p.Cmd.Wait()
		p.estado, _ = p.Cmd.ProcessState.Sys().(syscall.WaitStatus)
		p.vaciar()
		close(p.End)
	}()
	return p, nil
}

// Buscar encuentra un programa con el PATH de un entorno. Vacío si no está.
func Buscar(prog, dir string, env []string) string {
	holds := func(f string) bool {
		st, err := os.Stat(f)
		return err == nil && !st.IsDir() && st.Mode()&0o111 != 0
	}
	if strings.Contains(prog, "/") {
		if f := prog; filepath.IsAbs(f) && holds(f) || holds(filepath.Join(dir, f)) {
			return f
		}
		return ""
	}
	for _, d := range filepath.SplitList(Valor(env, "PATH")) {
		if f := filepath.Join(d, prog); filepath.IsAbs(d) && holds(f) {
			return f
		}
	}
	return ""
}

// Valor de una variable en un entorno: manda la última vez que sale.
func Valor(env []string, n string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(env[i], n+"="); ok {
			return v
		}
	}
	return ""
}

// Tamano ajusta el terminal del comando.
func (p *Proceso) Tamano(filas, columnas uint16) {
	if p.amo != nil && filas > 0 {
		_ = pty.Setsize(p.amo, &pty.Winsize{Rows: filas, Cols: columnas})
	}
}

// Teclas escribe en el terminal del comando.
func (p *Proceso) Teclas(b []byte) {
	if p.amo != nil {
		_, _ = p.amo.Write(b)
	}
}

func (p *Proceso) copiar(de io.ReadCloser, a io.Writer) {
	c := &copia{hecho: make(chan struct{})}
	p.copias = append(p.copias, c)
	go func() {
		defer close(c.hecho)
		defer de.Close() // si nadie lee ya, el comando recibe SIGPIPE, como sin trun
		b := make([]byte, 32<<10)
		for {
			c.leyendo.Store(true)
			n, err := de.Read(b)
			c.ultimoByte.Store(time.Now().UnixNano())
			c.leyendo.Store(false)
			if n > 0 {
				if _, e := a.Write(b[:n]); e != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
}

// vaciar espera a que salga todo lo que el comando escribió. Si un proceso que
// dejó en segundo plano mantiene abierto el canal, no lo espera para siempre.
func (p *Proceso) vaciar() {
	desde := time.Now()
	for _, c := range p.copias {
		for esperando := true; esperando; {
			select {
			case <-c.hecho:
				esperando = false
			case <-time.After(20 * time.Millisecond):
				quieto := time.Since(time.Unix(0, max(c.ultimoByte.Load(), desde.UnixNano())))
				esperando = !(c.leyendo.Load() && quieto > 500*time.Millisecond)
			}
		}
	}
}

// Codigo con el que terminó; 128+N si murió por una señal.
func (p *Proceso) Codigo() int {
	if p.estado.Signaled() {
		return 128 + int(p.estado.Signal())
	}
	return p.estado.ExitStatus()
}

// Reenviar pasa la señal al comando y a todos sus descendientes (RF-10).
func (p *Proceso) Reenviar(s syscall.Signal) {
	mio := syscall.Getpgrp()
	for _, x := range proc.Arbol(p.Cmd.Process.Pid) {
		if s == syscall.SIGINT && p.mismoPG && x.PGID == mio {
			continue
		}
		_ = syscall.Kill(x.PID, s)
	}
}

func EsTTY(f *os.File) bool { return term.IsTerminal(int(f.Fd())) }

func enPrimerPlano(f *os.File) bool {
	g, err := unix.IoctlGetInt(int(f.Fd()), unix.TIOCGPGRP)
	return err == nil && g == syscall.Getpgrp()
}

func mismoDestino(a, b *os.File) bool {
	x, e1 := a.Stat()
	y, e2 := b.Stat()
	return e1 == nil && e2 == nil && os.SameFile(x, y)
}

// Reemplazar sustituye a trun por el comando, sin intermediarios.
func Reemplazar(argv, env []string) error {
	ruta, err := exec.LookPath(argv[0])
	if err != nil && !errors.Is(err, exec.ErrDot) {
		return err
	}
	return syscall.Exec(ruta, argv, env)
}

// Registro guarda la salida en el disco sin secretos, también cuando salida y error se
// copian a la vez.
type Registro struct {
	mu sync.Mutex
	r  *texto.Registro
	c  io.Closer
}

func NuevoRegistro(f io.WriteCloser, c *texto.Censor) *Registro {
	return &Registro{r: &texto.Registro{W: f, C: c}, c: f}
}

func (s *Registro) Write(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.r.Write(b)
}

func (s *Registro) Cerrar() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.r.Cerrar()
	s.c.Close()
}
