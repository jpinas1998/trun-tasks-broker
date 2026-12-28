package daemon

import (
	"encoding/json"
	"time"

	"trun/internal/grupo"
	"trun/internal/historial"
	"trun/internal/plan"
	"trun/internal/resultado"
	"trun/internal/sistema"
	"trun/internal/vincular"
)

// Mensaje es una línea JSON del socket local (7.3). T dice qué es:
// del cliente, run, phase, again, done, tunnel, mark, hello, dry, status, stats, job, cancel,
// bump, pause, resume, reload, stop, link y accion; del daemon, queued, admit, none, cancel,
// step, ok y error.
type Msg struct {
	T string `json:"t"`

	// run y dry
	Job     *historial.Job `json:"trabajo,omitempty"` // en done, lo que se sabe al acabar
	Request *Request       `json:"pedido,omitempty"`  // también en again y hello
	Host    string         `json:"host,omitempty"`    // hello: el nombre que se escribió
	Adopt   bool           `json:"adoptar,omitempty"` // ya estaba en marcha cuando cayó el daemon

	Relaunch *historial.Relaunch `json:"relanzar,omitempty"`
	Card     string              `json:"ficha,omitempty"` // lo lanzó el panel, que espera saber su número

	// phase
	Phase    string `json:"fase,omitempty"`
	PID      int    `json:"pid,omitempty"`
	CmdFinal string `json:"cmd_final,omitempty"`
	Log      string `json:"log,omitempty"`

	// done
	State string            `json:"estado,omitempty"`
	Exit  int               `json:"exit,omitempty"`
	Tests *resultado.Digest `json:"tests,omitempty"`

	// queued, admit y none
	ID       int            `json:"id,omitempty"`
	Position int            `json:"posicion,omitempty"`
	Reason   string         `json:"motivo,omitempty"`
	Running  []string       `json:"en_curso,omitempty"`
	CPU      float64        `json:"cpu,omitempty"`
	Machine  string         `json:"maquina,omitempty"`
	Key      string         `json:"clave,omitempty"` // del equipo; en cancel, de quien lo lanzó
	Away     bool           `json:"fuera,omitempty"` // corre en otro equipo: hay que abrir el túnel
	Network  string         `json:"red,omitempty"`
	Cores    int            `json:"nucleos,omitempty"`
	Limit    *sistema.Limit `json:"limite,omitempty"`
	Notice   string         `json:"aviso,omitempty"`
	Last     bool           `json:"ultimo,omitempty"` // aquí, porque ningún otro pudo (R-26)
	Before   string         `json:"antes,omitempty"`  // por qué no fue al primero del orden
	FirstRun *FirstRun      `json:"estreno,omitempty"`
	NotHere  string         `json:"sin_aqui,omitempty"` // lo que falta donde se lanzó: no se podrá comprobar; también en hello

	// hello
	Others int    `json:"otros,omitempty"` // cuántos equipos más hay
	Stays  string `json:"queda,omitempty"` // ese build ya no sale de aquí, y qué declarar (R-30)

	Learned *Learned `json:"apunte,omitempty"` // mark

	// status y stats
	Days int             `json:"dias,omitempty"`
	All  *State          `json:"todo,omitempty"`
	Rows []historial.Row `json:"filas,omitempty"`

	// equipos: lo que hacen la consola y el panel (equipos.go)
	Action  string            `json:"accion,omitempty"`
	Person  bool              `json:"persona,omitempty"` // lo pide una persona en un terminal
	Body    json.RawMessage   `json:"cuerpo,omitempty"`
	Notices []vincular.Notice `json:"avisos,omitempty"`
	Step    *vincular.Step    `json:"paso,omitempty"`
	Error   string            `json:"error,omitempty"`
	Code    string            `json:"codigo,omitempty"` // el de 7.5, si lo tiene
}

// Pedido es lo que hay que saber de un trabajo para elegirle equipo. Es lo mismo para el
// trund de quien lanza que para el de quien ejecuta.
type Request struct {
	Project     string            `json:"proyecto"`
	Folder      string            `json:"carpeta"`
	Mode        string            `json:"modo"`
	Max         int               `json:"max"`
	Cores       int               `json:"nucleos"`
	Runner      string            `json:"runner,omitempty"`
	Host        string            `json:"host,omitempty"` // clave
	Here        string            `json:"aqui,omitempty"`
	Forbid      bool              `json:"prohibir,omitempty"`
	Requires    []string          `json:"requiere,omitempty"`
	Tools       []string          `json:"herramientas,omitempty"`
	Lock        string            `json:"lock,omitempty"`
	Toml        string            `json:"toml,omitempty"`
	Fingerprint string            `json:"huella,omitempty"` // del comando y su carpeta
	Avoid       map[string]string `json:"evita,omitempty"`
	Recheck     bool              `json:"comprueba,omitempty"`
	WasMissing  bool              `json:"falto,omitempty"`
	NotHere     string            `json:"sin_aqui,omitempty"`
	OwnWait     bool              `json:"su_espera,omitempty"`
	Loose       bool              `json:"suelto,omitempty"` // ni git ni .trun.toml: no es de ningún proyecto
}

func (p *Request) plan(id int) *plan.Job {
	t := &plan.Job{ID: id, Requested: max(1, p.Cores), Runner: p.Runner, QueuedAt: time.Now()}
	p.poner(t)
	return t
}

func (p *Request) poner(t *plan.Job) {
	t.Project, t.Folder, t.Mode, t.Max = p.Project, p.Folder, p.Mode, p.Max
	t.Host, t.Here, t.Forbid, t.Requires, t.Tools = p.Host, p.Here, p.Forbid, p.Requires, p.Tools
	t.Lock, t.Toml, t.Avoid, t.Recheck, t.WasMissing = p.Lock, p.Toml, p.Avoid, p.Recheck, p.WasMissing
	t.NotHere, t.OwnWait, t.Fingerprint = p.NotHere, p.OwnWait, p.Fingerprint
}

// Estreno dice si ese comando ya ha pasado en el equipo que lo va a ejecutar, y cuántos
// tests se omitían la última vez que se comprobó (R-20 y R-27).
type FirstRun struct {
	Past    bool `json:"pasado,omitempty"`
	Skipped int  `json:"omitidos,omitempty"`
}

// Apunte es lo que se aprende de un trabajo: que un equipo vale para él, que no, o que ese
// build se queda donde se lanza.
type Learned struct {
	DidInstall  bool       `json:"instalo,omitempty"` // allí se han instalado las dependencias: la marca por eso ya no vale
	Peer        string     `json:"equipo,omitempty"`  // clave del que ejecutó
	Project     string     `json:"proyecto"`
	Runner      string     `json:"runner,omitempty"`
	Fingerprint string     `json:"huella,omitempty"`
	Uses        []string   `json:"usa,omitempty"` // los programas del comando
	Good        bool       `json:"bueno,omitempty"`
	Skipped     int        `json:"omitidos,omitempty"`
	Mark        *plan.Mark `json:"marca,omitempty"`
	Stays       string     `json:"queda,omitempty"`
}

// Corre es un trabajo en marcha en un equipo, como lo cuenta a los demás.
type RunningJob struct {
	Origin      string    `json:"origen"` // clave de quien lo lanzó
	Since       string    `json:"desde,omitempty"`
	ID          int       `json:"id"`
	Project     string    `json:"proyecto"`
	Folder      string    `json:"carpeta"`
	Repo        string    `json:"repo"`
	Worktree    string    `json:"worktree"`
	Runner      string    `json:"runner"`
	CommandLine string    `json:"comando"`
	Cores       int       `json:"nucleos"`
	StartedAt   time.Time `json:"inicio"`
}

// Estado es la foto completa del daemon: lo que enseñan status y top.
type State struct {
	Version  string            `json:"version"`
	PID      int               `json:"pid"`
	Paused   bool              `json:"pausada"`
	Machines []MachineState    `json:"maquinas"`
	Running  []historial.Job   `json:"en_curso"`
	Queue    []InQueue         `json:"cola"`
	Recent   []historial.Job   `json:"recientes"`
	Mode     string            `json:"modo"`
	Notices  []vincular.Notice `json:"avisos,omitempty"`
	Config   string            `json:"config,omitempty"` // qué está mal en config.toml
	Port     string            `json:"puerto,omitempty"` // por qué no se puede abrir el de los equipos
}

// Vecinos es la respuesta a «qué equipos puedo vincular».
type Neighbours struct {
	Peers   []vincular.Neighbour `json:"equipos"`
	Missing string               `json:"falta,omitempty"`
}

// Eleccion son los equipos marcados, por su identidad en Tailscale.
type Choice struct {
	IDs []string `json:"ids"`
}

type Previous = group.Previous

// Limpiado es la respuesta a `trun prune`: cuántas copias se han quitado aquí y a quién
// se le ha pedido lo mismo.
type Cleaned struct {
	Here   int      `json:"aqui"`
	Others []string `json:"otros,omitempty"`
}

// Estados de un equipo.
const (
	OnlineState  = "en_linea"
	HeldBack     = "frenada"
	Down         = "caida"
	SwitchedOff  = "sin_usar"
	OtherVersion = "otra_version"
)

type MachineState struct {
	Key          string   `json:"clave"`
	Name         string   `json:"nombre"`
	Yo           bool     `json:"yo,omitempty"`
	System       string   `json:"sistema"`
	CPU          float64  `json:"cpu"`
	InUse        int      `json:"nucleos_en_uso"`
	Budget       int      `json:"presupuesto"`
	Logical      int      `json:"nucleos_logicos"`
	State        string   `json:"estado"`
	Use          bool     `json:"usar"`
	HeldBack     bool     `json:"frenada,omitempty"` // no admite por la CPU
	Capabilities []string `json:"capacidades"`
	Version      string   `json:"version"`
	Since        int64    `json:"desde,omitempty"` // sin conexión desde, en ms

	Network  string  `json:"red,omitempty"`
	MS       float64 `json:"latencia_ms,omitempty"`
	Direct   bool    `json:"directo,omitempty"`
	Repeater string  `json:"repetidor,omitempty"`
	Notice   string  `json:"aviso,omitempty"`

	RunningJobs []RunningJob `json:"corren,omitempty"`
	Marks       []plan.Mark  `json:"marcas,omitempty"`
	NotTaking   string       `json:"no_recibe,omitempty"` // por qué no recibe trabajos de otros
	DiskGB      float64      `json:"disco_gb,omitempty"`  // libres

	// Panel (0004)
	LaunchedJobs []Launched `json:"lanzados,omitempty"`
	CPUHour      []int      `json:"cpu_hora,omitempty"` // media de cada minuto de la última hora
	RAM          float64    `json:"ram_gb,omitempty"`
	RAMUsed      float64    `json:"ram_usada_gb,omitempty"`
	NoSession    string     `json:"sin_sesion,omitempty"` // la orden que falta para que siga al cerrar la sesión
	Startup      string     `json:"arranque,omitempty"`   // cómo arranca al encender
	Cleanup      *Cleanup   `json:"limpieza,omitempty"`
	Claude       Claude     `json:"claude"`
	Clock        int64      `json:"reloj,omitempty"` // su hora, para comparar los tiempos con la de aquí

	Updating bool `json:"actualizando,omitempty"` // se ha pedido desde aquí y aún no se ha aplicado
}

// Lanzado es un trabajo en cola o en marcha, como lo cuenta el equipo que lo lanzó. Se
// nombra por equipo y número (0004, R-3).
type Launched struct {
	De          string    `json:"de"`
	ID          int       `json:"id"`
	Project     string    `json:"proyecto"`
	Loose       bool      `json:"suelto,omitempty"`
	Repo        string    `json:"repo"`
	Worktree    string    `json:"worktree"`
	Runner      string    `json:"runner"`
	CommandLine string    `json:"comando"`
	Origin      string    `json:"origen"`
	State       string    `json:"estado"`           // en_cola, copiando, instalando o ejecutando
	Peer        string    `json:"equipo,omitempty"` // donde corre
	Cores       int       `json:"nucleos,omitempty"`
	Position    int       `json:"posicion,omitempty"`
	Reason      string    `json:"motivo,omitempty"` // por qué espera
	QueuedAt    time.Time `json:"encolado"`
	StartedAt   time.Time `json:"inicio,omitzero"`
}

// Claude dice en cuántas carpetas de Claude Code de un equipo está el aviso (R-16).
type Claude struct {
	Folders    int `json:"carpetas"`
	WithNotice int `json:"con"`
}

type InQueue struct {
	historial.Job
	Position int    `json:"posicion"`
	Reason   string `json:"motivo"`
}
