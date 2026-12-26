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
type Consulta struct {
	Que   string `json:"que"`
	ID    int    `json:"id,omitempty"`
	N     int    `json:"n,omitempty"`
	Desde int64  `json:"desde,omitempty"`
	Texto string `json:"texto,omitempty"`
	Si    bool   `json:"si,omitempty"`
	Dias  [2]int `json:"dias,omitzero"`
	Quien string `json:"quien,omitempty"` // el equipo desde el que se pide
}

type contesta struct {
	Error  string          `json:"error,omitempty"`
	Codigo string          `json:"codigo,omitempty"`
	Cuerpo json.RawMessage `json:"cuerpo,omitempty"`
	Flujo  bool            `json:"flujo,omitempty"` // detrás van los bytes
}

// Fallo que el panel sabe explicar.
type Fallo struct{ Codigo, Texto string }

func (f *Fallo) Error() string { return f.Texto }

const (
	NoEsta      = "no_esta"
	SinConexion = "sin_conexion"
	Borrada     = "borrada"
)

const plazoConsulta = 10 * time.Second

// preguntar hace una consulta al equipo de esa clave, que puede ser este. Si la respuesta
// son bytes, vienen en el segundo valor y hay que cerrarlos.
func (d *Daemon) preguntar(ctx context.Context, clave string, c Consulta) (json.RawMessage, io.ReadCloser, error) {
	if clave == d.local.Clave || d.red == nil {
		d.mu.Lock()
		c.Quien = d.local.Nombre
		d.mu.Unlock()
		v, f, err := d.contestar(ctx, c)
		if err != nil || f != nil {
			return nil, f, err
		}
		b, err := json.Marshal(v)
		return b, nil, err
	}
	d.mu.Lock()
	nombre := d.nombre(clave)
	d.mu.Unlock()
	if d.red.Doc().Miembro(d.red.Yo(), clave) == nil {
		return nil, nil, &Fallo{NoEsta, "ese equipo ya no está vinculado"}
	}
	if !d.red.Situacion(clave).Conectado {
		return nil, nil, &Fallo{SinConexion, "no hay conexión con " + nombre}
	}
	b, _ := json.Marshal(c)
	ax, fin := context.WithTimeout(ctx, plazoConsulta)
	defer fin()
	e, err := d.red.Abrir(ax, clave, vincular.Cabecera{Tipo: "consulta", Cuerpo: b})
	if err != nil {
		return nil, nil, &Fallo{SinConexion, nombre + " no contesta"}
	}
	var r contesta
	if err := e.Recibir(&r, plazoConsulta); err != nil {
		e.Close()
		return nil, nil, &Fallo{SinConexion, nombre + " no contesta"}
	}
	if r.Error != "" {
		e.Close()
		return nil, nil, &Fallo{r.Codigo, r.Error}
	}
	if !r.Flujo {
		e.Close()
		return r.Cuerpo, nil, nil
	}
	v := e.Vivo()
	context.AfterFunc(ctx, func() { v.Close() })
	return nil, v, nil
}

// recibirConsulta contesta a otro equipo del grupo.
func (d *Daemon) recibirConsulta(e *canal.Enlace, cab vincular.Cabecera) {
	defer e.Close()
	var c Consulta
	if json.Unmarshal(cab.Cuerpo, &c) != nil {
		return
	}
	d.mu.Lock()
	c.Quien = d.nombre(e.Clave)
	d.mu.Unlock()
	ctx, fin := context.WithCancel(context.Background())
	defer fin()
	v, f, err := d.contestar(ctx, c)
	var r contesta
	var x *Fallo
	switch {
	case errors.As(err, &x):
		r.Codigo, r.Error = x.Codigo, x.Texto
	case err != nil:
		r.Error = err.Error()
	case f != nil:
		r.Flujo = true
	default:
		r.Cuerpo, _ = json.Marshal(v)
	}
	if e.Enviar(r) != nil || f == nil {
		if f != nil {
			f.Close()
		}
		return
	}
	defer f.Close()
	t := e.Vivo()
	defer t.Close()
	go func() { // si el otro cuelga, se deja de leer
		_, _ = io.Copy(io.Discard, t)
		fin()
	}()
	if _, err := io.Copy(t, f); err == nil {
		_ = t.CerrarEscritura()
		<-ctx.Done() // cierra el que pregunta, cuando lo ha leído todo
	}
}

// contestar responde a una consulta en este equipo.
func (d *Daemon) contestar(ctx context.Context, c Consulta) (any, io.ReadCloser, error) {
	switch c.Que {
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
		h, err := buscarSalida(ctx, ruta, c.Texto)
		return h, nil, err
	case "bajar":
		ruta, err := d.salidaDe(c.ID)
		if err != nil {
			return nil, nil, err
		}
		f, err := os.Open(ruta)
		return nil, f, err
	case "seguir":
		f, err := seguir(ctx, rutaSalida(c.ID), c.Desde, func() bool { return d.sigueVivo(c.ID) })
		return nil, f, err
	case "relanzar":
		id, err := d.relanzar(ctx, c.ID)
		return id, nil, err
	case "cancelar":
		d.mu.Lock()
		defer d.mu.Unlock()
		return nil, nil, d.cancelar(c.ID, c.Quien)
	case "subir":
		d.mu.Lock()
		defer d.mu.Unlock()
		if !d.plan.Subir(c.ID) {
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
		s, k := sobran(usa, c.Dias)
		return [2]int{s, k}, nil, nil
	case "aviso": // el de Claude Code (R-16)
		if PonerAviso == nil {
			return nil, nil, errors.New("no se puede poner el aviso")
		}
		d.mu.Lock()
		env := d.entorno
		d.mu.Unlock()
		if env == nil {
			env = os.Environ()
		}
		err := PonerAviso(env, c.Si)
		d.mirarInstalacion()
		return nil, nil, err
	}
	return nil, nil, fmt.Errorf("petición desconocida: %s", c.Que)
}

// Lo que sabe el paquete que instala, sin depender aquí de él.
var (
	// Instalacion dice cómo arranca trun, qué falta para que siga sin sesión y dónde está
	// el aviso de Claude Code.
	Instalacion func(env []string) (arranque, sinSesion string, c Claude)
	PonerAviso  func(env []string, si bool) error
)

func (d *Daemon) mirarInstalacion() {
	if Instalacion == nil {
		return
	}
	d.mu.Lock()
	env := d.entorno
	d.mu.Unlock()
	if env == nil {
		return
	}
	a, s, c := Instalacion(env)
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
	if n < 1 || n > config.Logicos() {
		return fmt.Errorf("pueden ser de 1 a %d núcleos", config.Logicos())
	}
	if err := config.Fijar("admision.presupuesto", itoa(n)); err != nil {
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
type Detalle struct {
	historial.Trabajo
	Posicion    int    `json:"posicion,omitempty"`
	Motivo      string `json:"motivo,omitempty"`
	SinSalida   string `json:"sin_salida,omitempty"`   // borrada, o nunca hubo
	SinRelanzar string `json:"sin_relanzar,omitempty"` // por qué no se puede
	Vivo        bool   `json:"vivo,omitempty"`         // en cola o en marcha
	Maximo      string `json:"maximo,omitempty"`       // los segundos de `--timeout`, si se lanzó con él
}

// maximo busca `--timeout` entre las opciones, que van antes del comando.
func maximo(r *historial.Relanzar) string {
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

func (d *Daemon) detalle(id int) (*Detalle, error) {
	x := &Detalle{}
	d.mu.Lock()
	if t := d.trabajos[id]; t != nil {
		x.Trabajo, x.Vivo = t.reg, true
		for i, p := range d.plan.Cola {
			if p.ID == id {
				x.Estado, x.Posicion, x.Motivo = "en_cola", i+1, p.Motivo
			}
		}
	}
	d.mu.Unlock()
	if !x.Vivo {
		if d.hist == nil {
			return nil, &Fallo{NoEsta, "no hay historial en ese equipo"}
		}
		t, err := d.hist.Uno(id)
		if err != nil {
			return nil, err
		}
		if t == nil {
			return nil, &Fallo{NoEsta, fmt.Sprintf("no existe el trabajo #%d", id)}
		}
		x.Trabajo = *t
		x.Vivo = t.Fin.IsZero() // trund acaba de arrancar y aún no se sabe si sigue
	}
	if _, err := os.Stat(rutaSalida(id)); err != nil {
		x.SinSalida = Borrada
		if x.Inicio.IsZero() || x.ExitCode != nil && *x.ExitCode == 127 && x.CmdFinal == "" {
			x.SinSalida = "nunca hubo"
		}
	}
	if !x.Vivo {
		x.SinRelanzar = sinRelanzar(x.Relanzar)
	}
	x.De, x.Maximo = d.local.Clave, maximo(x.Relanzar)
	return x, nil
}

// sigueVivo dice si un trabajo de aquí no ha acabado. Al arrancar trund, los que había en
// marcha tardan un segundo en volver: mientras, no tienen final en el historial.
func (d *Daemon) sigueVivo(id int) bool {
	d.mu.Lock()
	esta := d.trabajos[id] != nil
	d.mu.Unlock()
	if esta || d.hist == nil {
		return esta
	}
	t, err := d.hist.Uno(id)
	return err == nil && t != nil && t.Fin.IsZero()
}

// sinRelanzar dice por qué un trabajo no se puede lanzar otra vez; vacío si se puede (R-9).
func sinRelanzar(r *historial.Relanzar) string {
	switch {
	case r == nil:
		return "Se lanzó con una versión anterior de trun, que no guardaba cómo repetirlo."
	case r.Secreto:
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
		return "", &Fallo{Borrada, "la salida ya no está"}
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
	if x.Vivo {
		return 0, errors.New("todavía está en marcha")
	}
	if x.SinRelanzar != "" {
		return 0, errors.New(x.SinRelanzar)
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
	c := exec.Command(exe, x.Relanzar.Args...)
	c.Dir = x.Relanzar.Cwd
	c.Env = append(env[:len(env):len(env)], "TRUN_HOME="+config.Dir(), "TRUN_FICHA="+ficha, "TRUN_ORIGEN=panel", "PWD="+x.Relanzar.Cwd)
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
