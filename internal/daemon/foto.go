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
type Snapshot struct {
	Yo       string            `json:"yo"`
	Version  string            `json:"version"`
	Paused   bool              `json:"pausada"`
	Mode     string            `json:"modo"`
	Peers    []MachineState    `json:"equipos"`
	Jobs     []Launched        `json:"trabajos"`
	Colours  map[string]int    `json:"colores"` // de cada proyecto; el que no está va en gris
	Notices  []PanelNotice     `json:"avisos"`
	Config   string            `json:"config,omitempty"` // qué está mal en config.toml
	Port     string            `json:"puerto,omitempty"` // por qué no se puede abrir el de los equipos
	Settings map[string]string `json:"ajustes"`
	Changes  int               `json:"cambios"` // otro número: hay algo nuevo en el historial
}

// Foto no lleva nada que cambie sin que cambie lo que se ve: dos iguales son la misma.
func (d *Daemon) Snapshot() *Snapshot {
	d.mu.Lock()
	defer d.mu.Unlock()
	ms := d.maquinas()
	f := &Snapshot{Yo: d.local.Key, Version: version.Full(), Paused: d.plan.Paused, Mode: "orden", Config: d.errorConfig, Colours: map[string]int{},
		Settings: d.cfg.Shared(), Changes: d.terminados, Notices: d.avisosPanel(ms), Jobs: []Launched{}, Peers: ms}
	if d.red != nil {
		doc := d.red.Doc()
		f.Mode = doc.Mode.V
		for p, c := range doc.Colours {
			f.Colours[p] = c.V.C
		}
		if _, err := d.red.Port(); err != nil {
			f.Port = err.Error()
		}
	}
	for i := range ms {
		m := &ms[i]
		if m.State != Down {
			f.Jobs = append(f.Jobs, m.LaunchedJobs...)
		}
		m.LaunchedJobs, m.Clock = nil, 0
		m.CPU, m.MS = math.Round(m.CPU), math.Ceil(m.MS)
		m.RAMUsed, m.DiskGB = math.Round(m.RAMUsed*10)/10, math.Round(m.DiskGB)
	}
	slices.SortStableFunc(f.Jobs, func(a, b Launched) int {
		return cmp.Or(a.QueuedAt.Compare(b.QueuedAt), strings.Compare(a.De, b.De), a.ID-b.ID)
	})
	return f
}

// Yo es la clave de este equipo.
func (d *Daemon) Yo() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.local.Key
}

// PuertoPanel es el que dice la configuración.
func (d *Daemon) PanelPort() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cfg.Panel.Port
}

// PuertoEquipos es por el que se instala trun en otro.
func (d *Daemon) PeersPort() int {
	if d.red != nil {
		if n, err := d.red.Port(); err == nil {
			return n
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cfg.Network.Port
}

func (d *Daemon) Log(f string, a ...any) { d.reg.Printf(f, a...) }

// Equipo busca uno por su nombre o su clave.
func (d *Daemon) Peer(s string) (string, error) {
	if s == "" {
		return "", &Failure{NotThere, "falta el equipo"}
	}
	k, err := d.equipo(s)
	if err != nil {
		return "", &Failure{NotThere, err.Error()}
	}
	return k, nil
}

func (d *Daemon) Query1(ctx context.Context, key string, c Query) (json.RawMessage, io.ReadCloser, error) {
	return d.preguntar(ctx, key, c)
}

func (d *Daemon) Action(ctx context.Context, nombre string, cuerpo any, persona bool) (any, error) {
	b, err := json.Marshal(cuerpo)
	if err != nil {
		return nil, err
	}
	return d.accion(ctx, nombre, b, persona)
}

// Vincular une los elegidos en la última lista de «vecinos».
func (d *Daemon) Link(ctx context.Context, ids []string, persona bool, progreso func(vincular.Step)) ([]vincular.Step, error) {
	return d.vincular(ctx, ids, persona, progreso)
}

func (d *Daemon) DismissNotice(id string) { d.cerrarAviso(id) }

// Medir es cuánto tarda en contestar un equipo por cada red.
func (d *Daemon) Measure(ctx context.Context, key string) map[string]float64 {
	r := map[string]float64{}
	if d.red != nil {
		for red, t := range d.red.Measure(ctx, key) {
			r[red] = math.Ceil(float64(t.Microseconds()) / 1000)
		}
	}
	return r
}

var errSinHistorial = errors.New("no hay historial: mira `trun doctor`")

// Terminados de todos los equipos, hasta donde se guarda su salida. Lo del que no está
// conectado es un resumen.
func (d *Daemon) Finished(x historial.Filter) ([]historial.Job, error) {
	if d.hist == nil {
		return nil, errSinHistorial
	}
	return d.hist.Finished(x)
}

func (d *Daemon) Stats(desde time.Time) ([]historial.Row, error) {
	if d.hist == nil {
		return nil, errSinHistorial
	}
	return d.hist.Stats(desde)
}

// Ajeno es lo que se sabe aquí de un trabajo de otro equipo que no está conectado.
func (d *Daemon) Guest(key string, id int) (*historial.Job, error) {
	if d.hist == nil {
		return nil, errSinHistorial
	}
	return d.hist.Guest(key, id)
}

// Guarda son los días que se conservan aquí las salidas.
func (d *Daemon) KeepsDays() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.dias[0]
}

// Puede dice si un equipo tiene lo que exige un proyecto (R-13): la herramienta que le
// falta, o vacío.
func Can(m MachineState, needs []string) string {
	return (&plan.Job{Requires: needs}).Missing(&plan.Machine{Key: m.Key, Name: m.Name, Capabilities: capacidades(m.Capabilities)})
}

// Sobran son las salidas y copias que borraría cada equipo conectado al guardar menos días.
type SurplusOnes struct {
	Outputs int      `json:"salidas"`
	Copies  int      `json:"copias"`
	Peers   int      `json:"equipos"`        // los que borrarían algo
	Without []string `json:"sin,omitempty"`  // sin conexión: lo harán al volver
	Uses    [2]int   `json:"usa"`            // lo que más se guarda ahora en alguno
	Days    [2]int   `json:"dias"`           // con los que se ha contado
	Removal bool     `json:"baja,omitempty"` // alguno guardaría menos que ahora
}

// Sobrarian pregunta a todos (R-15).
func (d *Daemon) WouldBeSurplus(ctx context.Context, dias [2]int) SurplusOnes {
	r := SurplusOnes{Days: dias}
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
			b, _, err := d.preguntar(ctx, m.Key, Query{What: "sobran", Days: dias})
			var c cuenta
			if c.err = err; err == nil {
				c.err = json.Unmarshal(b, &c.n)
			}
			ch[i] <- c
		}()
	}
	for i, m := range ms {
		if m.Cleanup != nil {
			for j, u := range m.Cleanup.Uses {
				r.Uses[j] = max(r.Uses[j], u)
				r.Removal = r.Removal || dias[j] < u
			}
		}
		c := <-ch[i]
		switch {
		case c.err != nil:
			r.Without = append(r.Without, m.Name)
		case c.n[0]+c.n[1] > 0:
			r.Outputs, r.Copies, r.Peers = r.Outputs+c.n[0], r.Copies+c.n[1], r.Peers+1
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
		if m.Cleanup != nil {
			usa = [2]int{max(usa[0], m.Cleanup.Uses[0]), max(usa[1], m.Cleanup.Uses[1])}
		}
	}
	mal := d.errorConfig
	d.mu.Unlock()
	switch {
	case si && vistos != pide:
		return errCambio
	case si:
		d.red.ConfirmCleanup(comoAjustes(pide))
	case mal != "":
		return errors.New(mal)
	default:
		d.red.Adjust(comoAjustes([2]int{max(pide[0], usa[0]), max(pide[1], usa[1])}))
	}
	return nil
}

// Puesto dice cómo ha quedado el aviso de Claude Code en un equipo.
type Placed struct {
	Peer  string `json:"equipo"`
	Error string `json:"error,omitempty"`
}

// ponerAviso pone o quita el aviso de Claude Code en un equipo o, sin decir cuál, en todos
// los conectados (R-16).
func (d *Daemon) ponerAviso(ctx context.Context, key string, si bool) []Placed {
	d.mu.Lock()
	ms := slices.DeleteFunc(d.maquinas(), func(m MachineState) bool {
		return m.State == Down || key != "" && m.Key != key || m.Claude.Folders == 0
	})
	d.mu.Unlock()
	r := []Placed{}
	for _, m := range ms {
		x := Placed{Peer: m.Name}
		if _, _, err := d.preguntar(ctx, m.Key, Query{What: "aviso", Si: si}); err != nil {
			x.Error = err.Error()
		}
		r = append(r, x)
	}
	return r
}

// cambiarNucleos lo hace el propio equipo: es un ajuste suyo, no del grupo (R-15).
func (d *Daemon) cambiarNucleos(ctx context.Context, key string, n int) error {
	_, _, err := d.preguntar(ctx, key, Query{What: "nucleos", N: n})
	return err
}

// ajustar cambia ajustes comunes desde el panel: valen todos o ninguno. vistos son los días
// con los que la persona ha visto lo que se borra, si los baja; cero en el que no los ha
// visto, que no se confirma (R-25).
func (d *Daemon) ajustar(cambios map[string]string, vistos [2]int) error {
	d.ajustes.Lock()
	defer d.ajustes.Unlock()
	d.mu.Lock()
	n, err := d.cfg.Try(cambios)
	remain, si := comoAjustes([2]int{n.Cleanup.LogTTLDays, n.Cleanup.WorkTTLDays}), map[string]string{}
	for i, k := range deLimpieza {
		if vistos[i] == 0 {
			continue
		}
		if si[k] = remain[k]; err == nil && si[k] != itoa(vistos[i]) {
			err = errCambio
		}
	}
	d.mu.Unlock()
	if err != nil {
		return err
	}
	every, van := n.Shared(), map[string]string{}
	for k := range cambios {
		van[k] = every[k]
	}
	d.red.Adjust(van)
	if len(si) > 0 {
		d.red.ConfirmCleanup(si)
	}
	d.cambiaGrupo() // lo escribe en config.toml; si no puede, vale igual (R-24)
	return nil
}
