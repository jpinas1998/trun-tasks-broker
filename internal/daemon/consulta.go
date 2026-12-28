package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"

	"trun/internal/canal"
	"trun/internal/config"
	"trun/internal/historial"
	"trun/internal/vincular"
)

// Un trabajo es del equipo que lo lanzó, que guarda su salida (0004, R-3). Lo que el panel
// pide sobre uno de otro equipo se le pregunta a él, y lo contesta este mismo código.

// Consulta es una pregunta a un equipo del grupo.
type Query struct {
	What     string `json:"que"`
	ID       int    `json:"id,omitempty"`
	N        int    `json:"n,omitempty"`
	Since    int64  `json:"desde,omitempty"`
	TextLine string `json:"texto,omitempty"`
	Si       bool   `json:"si,omitempty"`
	Days     [2]int `json:"dias,omitzero"`
	Who      string `json:"quien,omitempty"` // el equipo desde el que se pide
}

type answers struct {
	Error  string          `json:"error,omitempty"`
	Code   string          `json:"codigo,omitempty"`
	Body   json.RawMessage `json:"cuerpo,omitempty"`
	Stream bool            `json:"flujo,omitempty"` // detrás van los bytes
}

// Fallo que el panel sabe explicar.
type Failure struct{ Code, TextLine string }

func (f *Failure) Error() string { return f.TextLine }

const (
	NotThere    = "no_esta"
	SinConexion = "sin_conexion"
	Deleted     = "borrada"
)

const queryDeadline = 10 * time.Second

// preguntar hace una consulta al equipo de esa clave, que puede ser este. Si la respuesta
// son bytes, vienen en el segundo valor y hay que cerrarlos.
func (d *Daemon) query(ctx context.Context, key string, c Query) (json.RawMessage, io.ReadCloser, error) {
	if key == d.local.Key || d.network == nil {
		d.mu.Lock()
		c.Who = d.local.Name
		d.mu.Unlock()
		v, f, err := d.answer(ctx, c)
		if err != nil || f != nil {
			return nil, f, err
		}
		b, err := json.Marshal(v)
		return b, nil, err
	}
	d.mu.Lock()
	name := d.name(key)
	d.mu.Unlock()
	if d.network.Doc().Member(d.network.Yo(), key) == nil {
		return nil, nil, &Failure{NotThere, "ese equipo ya no está vinculado"}
	}
	if !d.network.Situation(key).Connected {
		return nil, nil, &Failure{SinConexion, "no hay conexión con " + name}
	}
	b, _ := json.Marshal(c)
	ax, end := context.WithTimeout(ctx, queryDeadline)
	defer end()
	e, err := d.network.Open(ax, key, link.Header{Kind: "consulta", Body: b})
	if err != nil {
		return nil, nil, &Failure{SinConexion, name + " no contesta"}
	}
	var r answers
	if err := e.Receive(&r, queryDeadline); err != nil {
		e.Close()
		return nil, nil, &Failure{SinConexion, name + " no contesta"}
	}
	if r.Error != "" {
		e.Close()
		return nil, nil, &Failure{r.Code, r.Error}
	}
	if !r.Stream {
		e.Close()
		return r.Body, nil, nil
	}
	v := e.Live()
	context.AfterFunc(ctx, func() { v.Close() })
	return nil, v, nil
}

// recibirConsulta contesta a otro equipo del grupo.
func (d *Daemon) receiveQuery(e *channel.Conn, head link.Header) {
	defer e.Close()
	var c Query
	if json.Unmarshal(head.Body, &c) != nil {
		return
	}
	d.mu.Lock()
	c.Who = d.name(e.Key)
	d.mu.Unlock()
	ctx, end := context.WithCancel(context.Background())
	defer end()
	v, f, err := d.answer(ctx, c)
	var r answers
	var x *Failure
	switch {
	case errors.As(err, &x):
		r.Code, r.Error = x.Code, x.TextLine
	case err != nil:
		r.Error = err.Error()
	case f != nil:
		r.Stream = true
	default:
		r.Body, _ = json.Marshal(v)
	}
	if e.Send(r) != nil || f == nil {
		if f != nil {
			f.Close()
		}
		return
	}
	defer f.Close()
	t := e.Live()
	defer t.Close()
	go func() { // si el otro cuelga, se deja de leer
		_, _ = io.Copy(io.Discard, t)
		end()
	}()
	if _, err := io.Copy(t, f); err == nil {
		_ = t.EndWrite()
		<-ctx.Done() // cierra el que pregunta, cuando lo ha leído todo
	}
}

// contestar responde a una consulta en este equipo.
func (d *Daemon) answer(ctx context.Context, c Query) (any, io.ReadCloser, error) {
	switch c.What {
	case "detalle":
		x, err := d.detail(c.ID)
		return x, nil, err
	case "salida":
		path, err := d.outputOf(c.ID)
		if err != nil {
			return nil, nil, err
		}
		s, err := readOutput(path, c.N)
		return s, nil, err
	case "buscar":
		path, err := d.outputOf(c.ID)
		if err != nil {
			return nil, nil, err
		}
		h, err := findOutput(ctx, path, c.TextLine)
		return h, nil, err
	case "bajar":
		path, err := d.outputOf(c.ID)
		if err != nil {
			return nil, nil, err
		}
		f, err := os.Open(path)
		return nil, f, err
	case "seguir":
		f, err := follow(ctx, outputPath(c.ID), c.Since, func() bool { return d.stillAlive(c.ID) })
		return nil, f, err
	case "relanzar":
		id, err := d.relaunchJob(ctx, c.ID)
		return id, nil, err
	case "cancelar":
		d.mu.Lock()
		defer d.mu.Unlock()
		return nil, nil, d.cancelJob(c.ID, c.Who)
	case "subir":
		d.mu.Lock()
		defer d.mu.Unlock()
		if !d.plan.Bump(c.ID) {
			return nil, nil, fmt.Errorf("#%d no está en la cola", c.ID)
		}
		d.evaluate()
		d.tellOthers()
		return nil, nil, nil
	case "nucleos":
		return nil, nil, d.setCores(c.N)
	case "sobran":
		d.mu.Lock()
		uses := d.days
		d.mu.Unlock()
		s, k := surplusOnes(uses, c.Days)
		return [2]int{s, k}, nil, nil
	case "aviso": // el de Claude Code (R-16)
		if PutNotice == nil {
			return nil, nil, errors.New("no se puede poner el aviso")
		}
		d.mu.Lock()
		env := d.environ
		d.mu.Unlock()
		if env == nil {
			env = os.Environ()
		}
		err := PutNotice(env, c.Si)
		d.lookInstallation()
		return nil, nil, err
	}
	return nil, nil, fmt.Errorf("petición desconocida: %s", c.What)
}

// Lo que sabe el paquete que instala, sin depender aquí de él.
var (
	// Instalacion dice cómo arranca trun, qué falta para que siga sin sesión y dónde está
	// el aviso de Claude Code.
	Installation func(env []string) (startup, noSession string, c Claude)
	PutNotice    func(env []string, si bool) error
)

func (d *Daemon) lookInstallation() {
	if Installation == nil {
		return
	}
	d.mu.Lock()
	env := d.environ
	d.mu.Unlock()
	if env == nil {
		return
	}
	a, s, c := Installation(env)
	d.mu.Lock()
	changes := d.starts != a || d.noSession != s || d.claude != c
	d.starts, d.noSession, d.claude = a, s, c
	d.mu.Unlock()
	if changes {
		d.tellOthers()
	}
}

// ponerNucleos cambia los que este equipo deja para trun.
func (d *Daemon) setCores(n int) error {
	if n < 1 || n > config.Logical() {
		return fmt.Errorf("pueden ser de 1 a %d núcleos", config.Logical())
	}
	if err := config.Set("admision.presupuesto", itoa(n)); err != nil {
		return err
	}
	d.reload()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.configError != "" {
		return errors.New(d.configError)
	}
	d.tellOthers()
	return nil
}

func itoa(n int) string { return fmt.Sprint(n) }

// Detalle es todo lo que se enseña de un trabajo.
type Detail struct {
	history.Job
	Position   int    `json:"posicion,omitempty"`
	Reason     string `json:"motivo,omitempty"`
	NoOutput   string `json:"sin_salida,omitempty"`   // borrada, o nunca hubo
	NoRelaunch string `json:"sin_relanzar,omitempty"` // por qué no se puede
	Live       bool   `json:"vivo,omitempty"`         // en cola o en marcha
	Maximum    string `json:"maximo,omitempty"`       // los segundos de `--timeout`, si se lanzó con él
}

// maximo busca `--timeout` entre las opciones, que van antes del comando.
func maximum(r *history.Relaunch) string {
	if r != nil {
		for i, a := range r.Args {
			if a == "--timeout" && i+1 < len(r.Args) {
				return r.Args[i+1]
			}
			if a == "--" {
				break
			}
		}
	}
	return ""
}

func (d *Daemon) detail(id int) (*Detail, error) {
	x := &Detail{}
	d.mu.Lock()
	if t := d.jobs[id]; t != nil {
		x.Job, x.Live = t.reg, true
		for i, p := range d.plan.Queue {
			if p.ID == id {
				x.State, x.Position, x.Reason = "en_cola", i+1, p.Reason
			}
		}
	}
	d.mu.Unlock()
	if !x.Live {
		if d.hist == nil {
			return nil, &Failure{NotThere, "no hay historial en ese equipo"}
		}
		t, err := d.hist.Uno(id)
		if err != nil {
			return nil, err
		}
		if t == nil {
			return nil, &Failure{NotThere, fmt.Sprintf("no existe el trabajo #%d", id)}
		}
		x.Job = *t
		x.Live = t.End.IsZero() // trund acaba de arrancar y aún no se sabe si sigue
	}
	if _, err := os.Stat(outputPath(id)); err != nil {
		x.NoOutput = Deleted
		if x.StartedAt.IsZero() || x.ExitCode != nil && *x.ExitCode == 127 && x.CmdFinal == "" {
			x.NoOutput = "nunca hubo"
		}
	}
	if !x.Live {
		x.NoRelaunch = noRelaunch(x.Relaunch)
	}
	x.De, x.Maximum = d.local.Key, maximum(x.Relaunch)
	return x, nil
}

// sigueVivo dice si un trabajo de aquí no ha acabado. Al arrancar trund, los que había en
// marcha tardan un segundo en volver: mientras, no tienen final en el historial.
func (d *Daemon) stillAlive(id int) bool {
	d.mu.Lock()
	this := d.jobs[id] != nil
	d.mu.Unlock()
	if this || d.hist == nil {
		return this
	}
	t, err := d.hist.Uno(id)
	return err == nil && t != nil && t.End.IsZero()
}

// sinRelanzar dice por qué un trabajo no se puede lanzar otra vez; vacío si se puede (R-9).
func noRelaunch(r *history.Relaunch) string {
	switch {
	case r == nil:
		return "Se lanzó con una versión anterior de trun, que no guardaba cómo repetirlo."
	case r.Secret:
		return "El comando llevaba un secreto, y trun no lo guarda: lánzalo tú."
	}
	f, err := os.Open(r.Cwd)
	if err == nil {
		_, err = f.Readdirnames(1)
		f.Close()
	}
	switch {
	case os.IsNotExist(err):
		return "Su carpeta ya no existe: " + r.Cwd
	case errors.Is(err, os.ErrPermission) && runtime.GOOS == "darwin":
		return "macOS no deja a trun leer " + r.Cwd + ". Dale permiso en Ajustes del Sistema › Privacidad y seguridad › Archivos y carpetas."
	case errors.Is(err, os.ErrPermission):
		return "trun no puede leer " + r.Cwd + "."
	}
	return ""
}

func (d *Daemon) outputOf(id int) (string, error) {
	r := outputPath(id)
	if _, err := os.Stat(r); err != nil {
		return "", &Failure{Deleted, "la salida ya no está"}
	}
	return r, nil
}

// relanzar lanza un trabajo otra vez, en su carpeta y con el entorno del terminal de la
// persona (R-9). Devuelve el número del nuevo.
func (d *Daemon) relaunchJob(ctx context.Context, id int) (int, error) {
	x, err := d.detail(id)
	if err != nil {
		return 0, err
	}
	if x.Live {
		return 0, errors.New("todavía está en marcha")
	}
	if x.NoRelaunch != "" {
		return 0, errors.New(x.NoRelaunch)
	}
	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}
	card, ch := random(), make(chan int, 1)
	d.mu.Lock()
	env := d.environ
	d.cards[card] = ch
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.cards, card)
		d.mu.Unlock()
	}()
	if env == nil {
		env = os.Environ()
	}
	c := exec.Command(exe, x.Relaunch.Args...)
	c.Dir = x.Relaunch.Cwd
	c.Env = append(env[:len(env):len(env)], "TRUN_HOME="+config.Dir(), "TRUN_FICHA="+card, "TRUN_ORIGEN=panel", "PWD="+x.Relaunch.Cwd)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // sigue si trund se reinicia
	var says strings.Builder
	c.Stderr = &firstOnes{w: &says}
	if err := c.Start(); err != nil {
		return 0, err
	}
	ends := make(chan error, 1)
	go func() { ends <- c.Wait() }()
	select {
	case n := <-ch:
		d.reg.Printf("#%d se relanza como #%d", id, n)
		return n, nil
	case <-ends:
		select {
		case n := <-ch:
			return n, nil
		default:
		}
		return 0, fmt.Errorf("no se pudo relanzar: %s", strings.TrimSpace(says.String()))
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-time.After(queryDeadline - time.Second):
		return 0, errors.New("se ha lanzado, pero aún no ha llegado a la cola")
	}
}
