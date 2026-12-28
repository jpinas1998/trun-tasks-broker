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

type contesta struct {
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

const plazoConsulta = 10 * time.Second

// preguntar hace una consulta al equipo de esa clave, que puede ser este. Si la respuesta
// son bytes, vienen en el segundo valor y hay que cerrarlos.
func (d *Daemon) preguntar(ctx context.Context, key string, c Query) (json.RawMessage, io.ReadCloser, error) {
	if key == d.local.Key || d.red == nil {
		d.mu.Lock()
		c.Who = d.local.Name
		d.mu.Unlock()
		v, f, err := d.contestar(ctx, c)
		if err != nil || f != nil {
			return nil, f, err
		}
		b, err := json.Marshal(v)
		return b, nil, err
	}
	d.mu.Lock()
	nombre := d.nombre(key)
	d.mu.Unlock()
	if d.red.Doc().Member(d.red.Yo(), key) == nil {
		return nil, nil, &Failure{NotThere, "ese equipo ya no está vinculado"}
	}
	if !d.red.Situation(key).Connected {
		return nil, nil, &Failure{SinConexion, "no hay conexión con " + nombre}
	}
	b, _ := json.Marshal(c)
	ax, end := context.WithTimeout(ctx, plazoConsulta)
	defer end()
	e, err := d.red.Open(ax, key, vincular.Header{Kind: "consulta", Body: b})
	if err != nil {
		return nil, nil, &Failure{SinConexion, nombre + " no contesta"}
	}
	var r contesta
	if err := e.Receive(&r, plazoConsulta); err != nil {
		e.Close()
		return nil, nil, &Failure{SinConexion, nombre + " no contesta"}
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
func (d *Daemon) recibirConsulta(e *canal.Conn, cab vincular.Header) {
	defer e.Close()
	var c Query
	if json.Unmarshal(cab.Body, &c) != nil {
		return
	}
	d.mu.Lock()
	c.Who = d.nombre(e.Key)
	d.mu.Unlock()
	ctx, end := context.WithCancel(context.Background())
	defer end()
	v, f, err := d.contestar(ctx, c)
	var r contesta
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
func (d *Daemon) contestar(ctx context.Context, c Query) (any, io.ReadCloser, error) {
	switch c.What {
	case "detalle":
		x, err := d.detalle(c.ID)
		return x, nil, err
	case "salida":
		ruta, err := d.salidaDe(c.ID)
		if err != nil {
			return nil, nil, err
		}
		s, err := leerSalida(ruta, c.N)
		return s, nil, err
	case "buscar":
		ruta, err := d.salidaDe(c.ID)
		if err != nil {
			return nil, nil, err
		}
		h, err := buscarSalida(ctx, ruta, c.TextLine)
		return h, nil, err
	case "bajar":
		ruta, err := d.salidaDe(c.ID)
		if err != nil {
			return nil, nil, err
		}
		f, err := os.Open(ruta)
		return nil, f, err
	case "seguir":
		f, err := seguir(ctx, rutaSalida(c.ID), c.Since, func() bool { return d.sigueVivo(c.ID) })
		return nil, f, err
	case "relanzar":
		id, err := d.relanzar(ctx, c.ID)
		return id, nil, err
	case "cancelar":
		d.mu.Lock()
		defer d.mu.Unlock()
		return nil, nil, d.cancelar(c.ID, c.Who)
	case "subir":
		d.mu.Lock()
		defer d.mu.Unlock()
		if !d.plan.Bump(c.ID) {
			return nil, nil, fmt.Errorf("#%d no está en la cola", c.ID)
		}
		d.evaluar()
		d.contar()
		return nil, nil, nil
	case "nucleos":
		return nil, nil, d.ponerNucleos(c.N)
	case "sobran":
		d.mu.Lock()
		usa := d.dias
		d.mu.Unlock()
		s, k := sobran(usa, c.Days)
		return [2]int{s, k}, nil, nil
	case "aviso": // el de Claude Code (R-16)
		if PutNotice == nil {
			return nil, nil, errors.New("no se puede poner el aviso")
		}
		d.mu.Lock()
		env := d.entorno
		d.mu.Unlock()
		if env == nil {
			env = os.Environ()
		}
		err := PutNotice(env, c.Si)
		d.mirarInstalacion()
		return nil, nil, err
	}
	return nil, nil, fmt.Errorf("petición desconocida: %s", c.What)
}

// Lo que sabe el paquete que instala, sin depender aquí de él.
var (
	// Instalacion dice cómo arranca trun, qué falta para que siga sin sesión y dónde está
	// el aviso de Claude Code.
	Installation func(env []string) (arranque, sinSesion string, c Claude)
	PutNotice    func(env []string, si bool) error
)

func (d *Daemon) mirarInstalacion() {
	if Installation == nil {
		return
	}
	d.mu.Lock()
	env := d.entorno
	d.mu.Unlock()
	if env == nil {
		return
	}
	a, s, c := Installation(env)
	d.mu.Lock()
	cambia := d.arranca != a || d.sinSesion != s || d.claude != c
	d.arranca, d.sinSesion, d.claude = a, s, c
	d.mu.Unlock()
	if cambia {
		d.contar()
	}
}

// ponerNucleos cambia los que este equipo deja para trun.
func (d *Daemon) ponerNucleos(n int) error {
	if n < 1 || n > config.Logical() {
		return fmt.Errorf("pueden ser de 1 a %d núcleos", config.Logical())
	}
	if err := config.Set("admision.presupuesto", itoa(n)); err != nil {
		return err
	}
	d.recargar()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.errorConfig != "" {
		return errors.New(d.errorConfig)
	}
	d.contar()
	return nil
}

func itoa(n int) string { return fmt.Sprint(n) }

// Detalle es todo lo que se enseña de un trabajo.
type Detail struct {
	historial.Job
	Position   int    `json:"posicion,omitempty"`
	Reason     string `json:"motivo,omitempty"`
	NoOutput   string `json:"sin_salida,omitempty"`   // borrada, o nunca hubo
	NoRelaunch string `json:"sin_relanzar,omitempty"` // por qué no se puede
	Live       bool   `json:"vivo,omitempty"`         // en cola o en marcha
	Maximum    string `json:"maximo,omitempty"`       // los segundos de `--timeout`, si se lanzó con él
}

// maximo busca `--timeout` entre las opciones, que van antes del comando.
func maximo(r *historial.Relaunch) string {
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

func (d *Daemon) detalle(id int) (*Detail, error) {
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
	if _, err := os.Stat(rutaSalida(id)); err != nil {
		x.NoOutput = Deleted
		if x.StartedAt.IsZero() || x.ExitCode != nil && *x.ExitCode == 127 && x.CmdFinal == "" {
			x.NoOutput = "nunca hubo"
		}
	}
	if !x.Live {
		x.NoRelaunch = sinRelanzar(x.Relaunch)
	}
	x.De, x.Maximum = d.local.Key, maximo(x.Relaunch)
	return x, nil
}

// sigueVivo dice si un trabajo de aquí no ha acabado. Al arrancar trund, los que había en
// marcha tardan un segundo en volver: mientras, no tienen final en el historial.
func (d *Daemon) sigueVivo(id int) bool {
	d.mu.Lock()
	esta := d.jobs[id] != nil
	d.mu.Unlock()
	if esta || d.hist == nil {
		return esta
	}
	t, err := d.hist.Uno(id)
	return err == nil && t != nil && t.End.IsZero()
}

// sinRelanzar dice por qué un trabajo no se puede lanzar otra vez; vacío si se puede (R-9).
func sinRelanzar(r *historial.Relaunch) string {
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

func (d *Daemon) salidaDe(id int) (string, error) {
	r := rutaSalida(id)
	if _, err := os.Stat(r); err != nil {
		return "", &Failure{Deleted, "la salida ya no está"}
	}
	return r, nil
}

// relanzar lanza un trabajo otra vez, en su carpeta y con el entorno del terminal de la
// persona (R-9). Devuelve el número del nuevo.
func (d *Daemon) relanzar(ctx context.Context, id int) (int, error) {
	x, err := d.detalle(id)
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
	ficha, ch := azar(), make(chan int, 1)
	d.mu.Lock()
	env := d.entorno
	d.fichas[ficha] = ch
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.fichas, ficha)
		d.mu.Unlock()
	}()
	if env == nil {
		env = os.Environ()
	}
	c := exec.Command(exe, x.Relaunch.Args...)
	c.Dir = x.Relaunch.Cwd
	c.Env = append(env[:len(env):len(env)], "TRUN_HOME="+config.Dir(), "TRUN_FICHA="+ficha, "TRUN_ORIGEN=panel", "PWD="+x.Relaunch.Cwd)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // sigue si trund se reinicia
	var dice strings.Builder
	c.Stderr = &primeras{w: &dice}
	if err := c.Start(); err != nil {
		return 0, err
	}
	acaba := make(chan error, 1)
	go func() { acaba <- c.Wait() }()
	select {
	case n := <-ch:
		d.reg.Printf("#%d se relanza como #%d", id, n)
		return n, nil
	case <-acaba:
		select {
		case n := <-ch:
			return n, nil
		default:
		}
		return 0, fmt.Errorf("no se pudo relanzar: %s", strings.TrimSpace(dice.String()))
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-time.After(plazoConsulta - time.Second):
		return 0, errors.New("se ha lanzado, pero aún no ha llegado a la cola")
	}
}
