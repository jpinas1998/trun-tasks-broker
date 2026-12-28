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

// Msg is one JSON line of the local socket (7.3). T says what it is: from the client, run,
// phase, again, done, tunnel, mark, hello, dry, status, stats, job, cancel, bump, pause, resume,
// reload, stop, link and accion; from the daemon, queued, admit, none, cancel, step, ok and
// error.
type Msg struct {
	T string `json:"t"`

	// run and dry
	Job     *history.Job `json:"trabajo,omitempty"` // in done, what is known at the end
	Request *Request     `json:"pedido,omitempty"`  // also in again and hello
	Host    string       `json:"host,omitempty"`    // hello: the name that was written
	Adopt   bool         `json:"adoptar,omitempty"` // it was already running when the daemon went down

	Relaunch *history.Relaunch `json:"relanzar,omitempty"`
	Card     string            `json:"ficha,omitempty"` // the panel launched it, and it waits to know its number

	// phase
	Phase    string `json:"fase,omitempty"`
	PID      int    `json:"pid,omitempty"`
	CmdFinal string `json:"cmd_final,omitempty"`
	Log      string `json:"log,omitempty"`

	// done
	State string          `json:"estado,omitempty"`
	Exit  int             `json:"exit,omitempty"`
	Tests *outcome.Digest `json:"tests,omitempty"`

	// queued, admit and none
	ID       int           `json:"id,omitempty"`
	Position int           `json:"posicion,omitempty"`
	Reason   string        `json:"motivo,omitempty"`
	Running  []string      `json:"en_curso,omitempty"`
	CPU      float64       `json:"cpu,omitempty"`
	Machine  string        `json:"maquina,omitempty"`
	Key      string        `json:"clave,omitempty"` // of the machine; in cancel, of whoever launched it
	Away     bool          `json:"fuera,omitempty"` // it runs on another machine: the tunnel has to be opened
	Network  string        `json:"red,omitempty"`
	Cores    int           `json:"nucleos,omitempty"`
	Limit    *system.Limit `json:"limite,omitempty"`
	Notice   string        `json:"aviso,omitempty"`
	Last     bool          `json:"ultimo,omitempty"` // here, because no other one could (R-26)
	Before   string        `json:"antes,omitempty"`  // why it did not go to the first one of the order
	FirstRun *FirstRun     `json:"estreno,omitempty"`
	NotHere  string        `json:"sin_aqui,omitempty"` // what is missing where it was launched: it will not be possible to check it; also in hello

	// hello
	Others int    `json:"otros,omitempty"` // how many other machines there are
	Stays  string `json:"queda,omitempty"` // that build no longer leaves here, and what to declare (R-30)

	Learned *Learned `json:"apunte,omitempty"` // mark

	// status and stats
	Days int           `json:"dias,omitempty"`
	All  *State        `json:"todo,omitempty"`
	Rows []history.Row `json:"filas,omitempty"`

	// machines: what the console and the panel do (equipos.go)
	Action  string          `json:"accion,omitempty"`
	Person  bool            `json:"persona,omitempty"` // a person asks for it in a terminal
	Body    json.RawMessage `json:"cuerpo,omitempty"`
	Notices []link.Notice   `json:"avisos,omitempty"`
	Step    *link.Step      `json:"paso,omitempty"`
	Error   string          `json:"error,omitempty"`
	Code    string          `json:"codigo,omitempty"` // the one in 7.5, if it has one
}

// Request is what has to be known about a job to choose a machine for it. It is the same for the
// trund of whoever launches as for that of whoever runs it.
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
	Fingerprint string            `json:"huella,omitempty"` // of the command and its folder
	Avoid       map[string]string `json:"evita,omitempty"`
	Recheck     bool              `json:"comprueba,omitempty"`
	WasMissing  bool              `json:"falto,omitempty"`
	NotHere     string            `json:"sin_aqui,omitempty"`
	OwnWait     bool              `json:"su_espera,omitempty"`
	Loose       bool              `json:"suelto,omitempty"` // neither git nor .trun.toml: it does not belong to any project
}

func (p *Request) plan(id int) *plan.Job {
	t := &plan.Job{ID: id, Requested: max(1, p.Cores), Runner: p.Runner, QueuedAt: time.Now()}
	p.putInto(t)
	return t
}

func (p *Request) putInto(t *plan.Job) {
	t.Project, t.Folder, t.Mode, t.Max = p.Project, p.Folder, p.Mode, p.Max
	t.Host, t.Here, t.Forbid, t.Requires, t.Tools = p.Host, p.Here, p.Forbid, p.Requires, p.Tools
	t.Lock, t.Toml, t.Avoid, t.Recheck, t.WasMissing = p.Lock, p.Toml, p.Avoid, p.Recheck, p.WasMissing
	t.NotHere, t.OwnWait, t.Fingerprint = p.NotHere, p.OwnWait, p.Fingerprint
}

// FirstRun says whether that command has already passed on the machine that is going to run it,
// and how many tests were skipped the last time it was checked (R-20 and R-27).
type FirstRun struct {
	Past    bool `json:"pasado,omitempty"`
	Skipped int  `json:"omitidos,omitempty"`
}

// Learned is what is learnt from a job: that a machine is good for it, that it is not, or that
// that build stays where it is launched.
type Learned struct {
	DidInstall  bool       `json:"instalo,omitempty"` // the dependencies have been installed there: the mark for that no longer holds
	Peer        string     `json:"equipo,omitempty"`  // key of the one that ran it
	Project     string     `json:"proyecto"`
	Runner      string     `json:"runner,omitempty"`
	Fingerprint string     `json:"huella,omitempty"`
	Uses        []string   `json:"usa,omitempty"` // the programs of the command
	Good        bool       `json:"bueno,omitempty"`
	Skipped     int        `json:"omitidos,omitempty"`
	Mark        *plan.Mark `json:"marca,omitempty"`
	Stays       string     `json:"queda,omitempty"`
}

// RunningJob is a job running on a machine, as it tells the others.
type RunningJob struct {
	Origin      string    `json:"origen"` // key of whoever launched it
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

// State is the full snapshot of the daemon: what status and top show.
type State struct {
	Version  string         `json:"version"`
	PID      int            `json:"pid"`
	Paused   bool           `json:"pausada"`
	Machines []MachineState `json:"maquinas"`
	Running  []history.Job  `json:"en_curso"`
	Queue    []InQueue      `json:"cola"`
	Recent   []history.Job  `json:"recientes"`
	Mode     string         `json:"modo"`
	Notices  []link.Notice  `json:"avisos,omitempty"`
	Config   string         `json:"config,omitempty"` // what is wrong in config.toml
	Port     string         `json:"puerto,omitempty"` // why the machines' one cannot be opened
}

// Neighbours is the answer to "which machines can I link".
type Neighbours struct {
	Peers   []link.Neighbour `json:"equipos"`
	Missing string           `json:"falta,omitempty"`
}

// Choice are the ticked machines, by their identity in Tailscale.
type Choice struct {
	IDs []string `json:"ids"`
}

type Previous = group.Previous

// Cleaned is the answer to `trun prune`: how many copies have been removed here and who has been
// asked for the same.
type Cleaned struct {
	Here   int      `json:"aqui"`
	Others []string `json:"otros,omitempty"`
}

// States of a machine.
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
	HeldBack     bool     `json:"frenada,omitempty"` // it does not admit because of the CPU
	Capabilities []string `json:"capacidades"`
	Version      string   `json:"version"`
	Since        int64    `json:"desde,omitempty"` // offline since, in ms

	Network  string  `json:"red,omitempty"`
	MS       float64 `json:"latencia_ms,omitempty"`
	Direct   bool    `json:"directo,omitempty"`
	Repeater string  `json:"repetidor,omitempty"`
	Notice   string  `json:"aviso,omitempty"`

	RunningJobs []RunningJob `json:"corren,omitempty"`
	Marks       []plan.Mark  `json:"marcas,omitempty"`
	NotTaking   string       `json:"no_recibe,omitempty"` // why it takes no jobs from others
	DiskGB      float64      `json:"disco_gb,omitempty"`  // libres

	// Panel (0004)
	LaunchedJobs []Launched `json:"lanzados,omitempty"`
	CPUHour      []int      `json:"cpu_hora,omitempty"` // average of each minute of the last hour
	RAM          float64    `json:"ram_gb,omitempty"`
	RAMUsed      float64    `json:"ram_usada_gb,omitempty"`
	NoSession    string     `json:"sin_sesion,omitempty"` // the command still needed for it to go on after the session closes
	Startup      string     `json:"arranque,omitempty"`   // how it starts on power-up
	Cleanup      *Cleanup   `json:"limpieza,omitempty"`
	Claude       Claude     `json:"claude"`
	Clock        int64      `json:"reloj,omitempty"` // its time, to compare its times with the one here

	Updating bool `json:"actualizando,omitempty"` // it was asked for from here and has not been applied yet
}

// Launched is a job queued or running, as told by the machine that launched it. It is named by
// machine and number (0004, R-3).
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
	State       string    `json:"estado"`           // en_cola, copiando, instalando or ejecutando
	Peer        string    `json:"equipo,omitempty"` // donde corre
	Cores       int       `json:"nucleos,omitempty"`
	Position    int       `json:"posicion,omitempty"`
	Reason      string    `json:"motivo,omitempty"` // why it waits
	QueuedAt    time.Time `json:"encolado"`
	StartedAt   time.Time `json:"inicio,omitzero"`
}

// Claude says in how many Claude Code folders of a machine the notice is (R-16).
type Claude struct {
	Folders    int `json:"carpetas"`
	WithNotice int `json:"con"`
}

type InQueue struct {
	history.Job
	Position int    `json:"posicion"`
	Reason   string `json:"motivo"`
}
