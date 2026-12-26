package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"slices"
	"strings"
	"time"

	"trun/internal/historial"
	"trun/internal/plan"
	"trun/internal/version"
	"trun/internal/vincular"
)

// Este fichero es lo que el servicio ofrece al panel (0004). El panel no depende de nada
// más de aquí.

// Panel atiende al navegador en cuanto trund está listo. Lo pone quien arranca el servicio,
// para no depender aquí del paquete que lo hace. Devuelve cómo se abre: la dirección, con un
// código de un solo uso.
var Panel func(ctx context.Context, d *Daemon) (abrir func() (string, error))

// Foto es lo que pasa ahora en todos los equipos conectados.
type Foto struct {
	Yo       string            `json:"yo"`
	Version  string            `json:"version"`
	Pausada  bool              `json:"pausada"`
	Modo     string            `json:"modo"`
	Equipos  []EstadoMaquina   `json:"equipos"`
	Trabajos []Lanzado         `json:"trabajos"`
	Colores  map[string]int    `json:"colores"` // de cada proyecto; el que no está va en gris
	Avisos   []AvisoPanel      `json:"avisos"`
	Config   string            `json:"config,omitempty"` // qué está mal en config.toml
	Puerto   string            `json:"puerto,omitempty"` // por qué no se puede abrir el de los equipos
	Ajustes  map[string]string `json:"ajustes"`
	Cambios  int               `json:"cambios"` // otro número: hay algo nuevo en el historial
}

// Foto no lleva nada que cambie sin que cambie lo que se ve: dos iguales son la misma.
func (d *Daemon) Foto() *Foto {
	d.mu.Lock()
	defer d.mu.Unlock()
	ms := d.maquinas()
	f := &Foto{Yo: d.local.Clave, Version: version.Completa(), Pausada: d.plan.Pausada, Modo: "orden", Config: d.errorConfig, Colores: map[string]int{},
		Ajustes: d.cfg.Compartidos(), Cambios: d.terminados, Avisos: d.avisosPanel(ms), Trabajos: []Lanzado{}, Equipos: ms}
	if d.red != nil {
		doc := d.red.Doc()
		f.Modo = doc.Modo.V
		for p, c := range doc.Colores {
			f.Colores[p] = c.V.C
		}
		if _, err := d.red.Puerto(); err != nil {
			f.Puerto = err.Error()
		}
	}
	for i := range ms {
		m := &ms[i]
		if m.Estado != Caida {
			f.Trabajos = append(f.Trabajos, m.Lanzados...)
		}
		m.Lanzados, m.Reloj = nil, 0
		m.CPU, m.MS = math.Round(m.CPU), math.Ceil(m.MS)
		m.RAMUsada, m.DiscoGB = math.Round(m.RAMUsada*10)/10, math.Round(m.DiscoGB)
	}
	slices.SortStableFunc(f.Trabajos, func(a, b Lanzado) int {
		return cmp.Or(a.Encolado.Compare(b.Encolado), strings.Compare(a.De, b.De), a.ID-b.ID)
	})
	return f
}

// Yo es la clave de este equipo.
func (d *Daemon) Yo() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.local.Clave
}

// PuertoPanel es el que dice la configuración.
func (d *Daemon) PuertoPanel() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cfg.Panel.Puerto
}

// PuertoEquipos es por el que se instala trun en otro.
func (d *Daemon) PuertoEquipos() int {
	if d.red != nil {
		if n, err := d.red.Puerto(); err == nil {
			return n
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cfg.Red.Puerto
}

func (d *Daemon) Log(f string, a ...any) { d.reg.Printf(f, a...) }

// Equipo busca uno por su nombre o su clave.
func (d *Daemon) Equipo(s string) (string, error) {
	if s == "" {
		return "", &Fallo{NoEsta, "falta el equipo"}
	}
	k, err := d.equipo(s)
	if err != nil {
		return "", &Fallo{NoEsta, err.Error()}
	}
	return k, nil
}

func (d *Daemon) Preguntar(ctx context.Context, clave string, c Consulta) (json.RawMessage, io.ReadCloser, error) {
	return d.preguntar(ctx, clave, c)
}

func (d *Daemon) Accion(ctx context.Context, nombre string, cuerpo any, persona bool) (any, error) {
	b, err := json.Marshal(cuerpo)
	if err != nil {
		return nil, err
	}
	return d.accion(ctx, nombre, b, persona)
}

// Vincular une los elegidos en la última lista de «vecinos».
func (d *Daemon) Vincular(ctx context.Context, ids []string, persona bool, progreso func(vincular.Paso)) ([]vincular.Paso, error) {
	return d.vincular(ctx, ids, persona, progreso)
}

func (d *Daemon) CerrarAviso(id string) { d.cerrarAviso(id) }

// Medir es cuánto tarda en contestar un equipo por cada red.
func (d *Daemon) Medir(ctx context.Context, clave string) map[string]float64 {
	r := map[string]float64{}
	if d.red != nil {
		for red, t := range d.red.Medir(ctx, clave) {
			r[red] = math.Ceil(float64(t.Microseconds()) / 1000)
		}
	}
	return r
}

var errSinHistorial = errors.New("no hay historial: mira `trun doctor`")

// Terminados de todos los equipos, hasta donde se guarda su salida. Lo del que no está
// conectado es un resumen.
func (d *Daemon) Terminados(x historial.Filtro) ([]historial.Trabajo, error) {
	if d.hist == nil {
		return nil, errSinHistorial
	}
	return d.hist.Terminados(x)
}

func (d *Daemon) Estadisticas(desde time.Time) ([]historial.Fila, error) {
	if d.hist == nil {
		return nil, errSinHistorial
	}
	return d.hist.Estadisticas(desde)
}

// Ajeno es lo que se sabe aquí de un trabajo de otro equipo que no está conectado.
func (d *Daemon) Ajeno(clave string, id int) (*historial.Trabajo, error) {
	if d.hist == nil {
		return nil, errSinHistorial
	}
	return d.hist.Ajeno(clave, id)
}

// Guarda son los días que se conservan aquí las salidas.
func (d *Daemon) Guarda() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.dias[0]
}

// Puede dice si un equipo tiene lo que exige un proyecto (R-13): la herramienta que le
// falta, o vacío.
func Puede(m EstadoMaquina, exige []string) string {
	return (&plan.Trabajo{Requiere: exige}).Falta(&plan.Maquina{Clave: m.Clave, Nombre: m.Nombre, Capacidades: capacidades(m.Capacidades)})
}

// Sobran son las salidas y copias que borraría cada equipo conectado al guardar menos días.
type Sobran struct {
	Salidas int      `json:"salidas"`
	Copias  int      `json:"copias"`
	Equipos int      `json:"equipos"`        // los que borrarían algo
	Sin     []string `json:"sin,omitempty"`  // sin conexión: lo harán al volver
	Usa     [2]int   `json:"usa"`            // lo que más se guarda ahora en alguno
	Dias    [2]int   `json:"dias"`           // con los que se ha contado
	Baja    bool     `json:"baja,omitempty"` // alguno guardaría menos que ahora
}

// Sobrarian pregunta a todos (R-15).
func (d *Daemon) Sobrarian(ctx context.Context, dias [2]int) Sobran {
	r := Sobran{Dias: dias}
	d.mu.Lock()
	ms := d.maquinas()
	d.mu.Unlock()
	type cuenta struct {
		n   [2]int
		err error
	}
	ch := make([]chan cuenta, len(ms))
	for i, m := range ms {
		ch[i] = make(chan cuenta, 1)
		go func() {
			b, _, err := d.preguntar(ctx, m.Clave, Consulta{Que: "sobran", Dias: dias})
			var c cuenta
			if c.err = err; err == nil {
				c.err = json.Unmarshal(b, &c.n)
			}
			ch[i] <- c
		}()
	}
	for i, m := range ms {
		if m.Limpieza != nil {
			for j, u := range m.Limpieza.Usa {
				r.Usa[j] = max(r.Usa[j], u)
				r.Baja = r.Baja || dias[j] < u
			}
		}
		c := <-ch[i]
		switch {
		case c.err != nil:
			r.Sin = append(r.Sin, m.Nombre)
		case c.n[0]+c.n[1] > 0:
			r.Salidas, r.Copias, r.Equipos = r.Salidas+c.n[0], r.Copias+c.n[1], r.Equipos+1
		}
	}
	return r
}

var errCambio = errors.New("los días han cambiado mientras lo mirabas: míralo otra vez")

// confirmarLimpieza contesta a si se borra lo que sobra con los días que la persona ha visto.
// Con un «no» vuelven los que se estaban usando (R-25).
func (d *Daemon) confirmarLimpieza(si bool, vistos [2]int) error {
	d.ajustes.Lock()
	defer d.ajustes.Unlock()
	d.mu.Lock()
	pide, usa := d.pide(), [2]int{}
	for _, m := range d.maquinas() {
		if m.Limpieza != nil {
			usa = [2]int{max(usa[0], m.Limpieza.Usa[0]), max(usa[1], m.Limpieza.Usa[1])}
		}
	}
	mal := d.errorConfig
	d.mu.Unlock()
	switch {
	case si && vistos != pide:
		return errCambio
	case si:
		d.red.ConfirmarLimpieza(comoAjustes(pide))
	case mal != "":
		return errors.New(mal)
	default:
		d.red.Ajustar(comoAjustes([2]int{max(pide[0], usa[0]), max(pide[1], usa[1])}))
	}
	return nil
}

// Puesto dice cómo ha quedado el aviso de Claude Code en un equipo.
type Puesto struct {
	Equipo string `json:"equipo"`
	Error  string `json:"error,omitempty"`
}

// ponerAviso pone o quita el aviso de Claude Code en un equipo o, sin decir cuál, en todos
// los conectados (R-16).
func (d *Daemon) ponerAviso(ctx context.Context, clave string, si bool) []Puesto {
	d.mu.Lock()
	ms := slices.DeleteFunc(d.maquinas(), func(m EstadoMaquina) bool {
		return m.Estado == Caida || clave != "" && m.Clave != clave || m.Claude.Carpetas == 0
	})
	d.mu.Unlock()
	r := []Puesto{}
	for _, m := range ms {
		x := Puesto{Equipo: m.Nombre}
		if _, _, err := d.preguntar(ctx, m.Clave, Consulta{Que: "aviso", Si: si}); err != nil {
			x.Error = err.Error()
		}
		r = append(r, x)
	}
	return r
}

// cambiarNucleos lo hace el propio equipo: es un ajuste suyo, no del grupo (R-15).
func (d *Daemon) cambiarNucleos(ctx context.Context, clave string, n int) error {
	_, _, err := d.preguntar(ctx, clave, Consulta{Que: "nucleos", N: n})
	return err
}

// ajustar cambia ajustes comunes desde el panel: valen todos o ninguno. vistos son los días
// con los que la persona ha visto lo que se borra, si los baja; cero en el que no los ha
// visto, que no se confirma (R-25).
func (d *Daemon) ajustar(cambios map[string]string, vistos [2]int) error {
	d.ajustes.Lock()
	defer d.ajustes.Unlock()
	d.mu.Lock()
	n, err := d.cfg.Probar(cambios)
	quedan, si := comoAjustes([2]int{n.Limpieza.LogTTLDays, n.Limpieza.WorkTTLDays}), map[string]string{}
	for i, k := range deLimpieza {
		if vistos[i] == 0 {
			continue
		}
		if si[k] = quedan[k]; err == nil && si[k] != itoa(vistos[i]) {
			err = errCambio
		}
	}
	d.mu.Unlock()
	if err != nil {
		return err
	}
	todos, van := n.Compartidos(), map[string]string{}
	for k := range cambios {
		van[k] = todos[k]
	}
	d.red.Ajustar(van)
	if len(si) > 0 {
		d.red.ConfirmarLimpieza(si)
	}
	d.cambiaGrupo() // lo escribe en config.toml; si no puede, vale igual (R-24)
	return nil
}
