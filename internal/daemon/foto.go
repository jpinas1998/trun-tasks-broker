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
var Panel func(ctx context.Context, d *Daemon) (open func() (string, error))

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
	ms := d.machines()
	f := &Snapshot{Yo: d.local.Key, Version: version.Full(), Paused: d.plan.Paused, Mode: "orden", Config: d.configError, Colours: map[string]int{},
		Settings: d.cfg.Shared(), Changes: d.finishedJobs, Notices: d.panelNotices(ms), Jobs: []Launched{}, Peers: ms}
	if d.network != nil {
		doc := d.network.Doc()
		f.Mode = doc.Mode.V
		for p, c := range doc.Colours {
			f.Colours[p] = c.V.C
		}
		if _, err := d.network.Port(); err != nil {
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
	if d.network != nil {
		if n, err := d.network.Port(); err == nil {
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
	k, err := d.peer(s)
	if err != nil {
		return "", &Failure{NotThere, err.Error()}
	}
	return k, nil
}

func (d *Daemon) QueryPeer(ctx context.Context, key string, c Query) (json.RawMessage, io.ReadCloser, error) {
	return d.query(ctx, key, c)
}

func (d *Daemon) Action(ctx context.Context, name string, body any, person bool) (any, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return d.action(ctx, name, b, person)
}

// Vincular une los elegidos en la última lista de «vecinos».
func (d *Daemon) Link(ctx context.Context, ids []string, person bool, progress func(link.Step)) ([]link.Step, error) {
	return d.link(ctx, ids, person, progress)
}

func (d *Daemon) DismissNotice(id string) { d.dismissNotice(id) }

// Medir es cuánto tarda en contestar un equipo por cada red.
func (d *Daemon) Measure(ctx context.Context, key string) map[string]float64 {
	r := map[string]float64{}
	if d.network != nil {
		for network, t := range d.network.Measure(ctx, key) {
			r[network] = math.Ceil(float64(t.Microseconds()) / 1000)
		}
	}
	return r
}

var errNoHistory = errors.New("no hay historial: mira `trun doctor`")

// Terminados de todos los equipos, hasta donde se guarda su salida. Lo del que no está
// conectado es un resumen.
func (d *Daemon) Finished(x history.Filter) ([]history.Job, error) {
	if d.hist == nil {
		return nil, errNoHistory
	}
	return d.hist.Finished(x)
}

func (d *Daemon) Stats(since time.Time) ([]history.Row, error) {
	if d.hist == nil {
		return nil, errNoHistory
	}
	return d.hist.Stats(since)
}

// Ajeno es lo que se sabe aquí de un trabajo de otro equipo que no está conectado.
func (d *Daemon) Guest(key string, id int) (*history.Job, error) {
	if d.hist == nil {
		return nil, errNoHistory
	}
	return d.hist.Guest(key, id)
}

// Guarda son los días que se conservan aquí las salidas.
func (d *Daemon) KeepsDays() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.days[0]
}

// Puede dice si un equipo tiene lo que exige un proyecto (R-13): la herramienta que le
// falta, o vacío.
func Can(m MachineState, needs []string) string {
	return (&plan.Job{Requires: needs}).Missing(&plan.Machine{Key: m.Key, Name: m.Name, Capabilities: capabilities(m.Capabilities)})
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
func (d *Daemon) WouldBeSurplus(ctx context.Context, days [2]int) SurplusOnes {
	r := SurplusOnes{Days: days}
	d.mu.Lock()
	ms := d.machines()
	d.mu.Unlock()
	type account struct {
		n   [2]int
		err error
	}
	ch := make([]chan account, len(ms))
	for i, m := range ms {
		ch[i] = make(chan account, 1)
		go func() {
			b, _, err := d.query(ctx, m.Key, Query{What: "sobran", Days: days})
			var c account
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
				r.Removal = r.Removal || days[j] < u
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

var errChange = errors.New("los días han cambiado mientras lo mirabas: míralo otra vez")

// confirmarLimpieza contesta a si se borra lo que sobra con los días que la persona ha visto.
// Con un «no» vuelven los que se estaban usando (R-25).
func (d *Daemon) confirmCleanup(si bool, seenList [2]int) error {
	d.settings.Lock()
	defer d.settings.Unlock()
	d.mu.Lock()
	asks, uses := d.asks(), [2]int{}
	for _, m := range d.machines() {
		if m.Cleanup != nil {
			uses = [2]int{max(uses[0], m.Cleanup.Uses[0]), max(uses[1], m.Cleanup.Uses[1])}
		}
	}
	bad := d.configError
	d.mu.Unlock()
	switch {
	case si && seenList != asks:
		return errChange
	case si:
		d.network.ConfirmCleanup(asSettings(asks))
	case bad != "":
		return errors.New(bad)
	default:
		d.network.Adjust(asSettings([2]int{max(asks[0], uses[0]), max(asks[1], uses[1])}))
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
func (d *Daemon) putNotice(ctx context.Context, key string, si bool) []Placed {
	d.mu.Lock()
	ms := slices.DeleteFunc(d.machines(), func(m MachineState) bool {
		return m.State == Down || key != "" && m.Key != key || m.Claude.Folders == 0
	})
	d.mu.Unlock()
	r := []Placed{}
	for _, m := range ms {
		x := Placed{Peer: m.Name}
		if _, _, err := d.query(ctx, m.Key, Query{What: "aviso", Si: si}); err != nil {
			x.Error = err.Error()
		}
		r = append(r, x)
	}
	return r
}

// cambiarNucleos lo hace el propio equipo: es un ajuste suyo, no del grupo (R-15).
func (d *Daemon) changeCores(ctx context.Context, key string, n int) error {
	_, _, err := d.query(ctx, key, Query{What: "nucleos", N: n})
	return err
}

// ajustar cambia ajustes comunes desde el panel: valen todos o ninguno. vistos son los días
// con los que la persona ha visto lo que se borra, si los baja; cero en el que no los ha
// visto, que no se confirma (R-25).
func (d *Daemon) adjust(changesList map[string]string, seenList [2]int) error {
	d.settings.Lock()
	defer d.settings.Unlock()
	d.mu.Lock()
	n, err := d.cfg.Try(changesList)
	remain, si := asSettings([2]int{n.Cleanup.LogTTLDays, n.Cleanup.WorkTTLDays}), map[string]string{}
	for i, k := range ofCleanup {
		if seenList[i] == 0 {
			continue
		}
		if si[k] = remain[k]; err == nil && si[k] != itoa(seenList[i]) {
			err = errChange
		}
	}
	d.mu.Unlock()
	if err != nil {
		return err
	}
	every, shown := n.Shared(), map[string]string{}
	for k := range changesList {
		shown[k] = every[k]
	}
	d.network.Adjust(shown)
	if len(si) > 0 {
		d.network.ConfirmCleanup(si)
	}
	d.groupChanges() // lo escribe en config.toml; si no puede, vale igual (R-24)
	return nil
}
