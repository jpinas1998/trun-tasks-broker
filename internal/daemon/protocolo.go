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
type Mensaje struct {
	T string `json:"t"`

	// run y dry
	Trabajo *historial.Trabajo `json:"trabajo,omitempty"` // en done, lo que se sabe al acabar
	Pedido  *Pedido            `json:"pedido,omitempty"`  // también en again y hello
	Host    string             `json:"host,omitempty"`    // hello: el nombre que se escribió
	Adoptar bool               `json:"adoptar,omitempty"` // ya estaba en marcha cuando cayó el daemon

	Relanzar *historial.Relanzar `json:"relanzar,omitempty"`
	Ficha    string              `json:"ficha,omitempty"` // lo lanzó el panel, que espera saber su número

	// phase
	Fase     string `json:"fase,omitempty"`
	PID      int    `json:"pid,omitempty"`
	CmdFinal string `json:"cmd_final,omitempty"`
	Log      string `json:"log,omitempty"`

	// done
	Estado string             `json:"estado,omitempty"`
	Exit   int                `json:"exit,omitempty"`
	Tests  *resultado.Resumen `json:"tests,omitempty"`

	// queued, admit y none
	ID       int             `json:"id,omitempty"`
	Posicion int             `json:"posicion,omitempty"`
	Motivo   string          `json:"motivo,omitempty"`
	EnCurso  []string        `json:"en_curso,omitempty"`
	CPU      float64         `json:"cpu,omitempty"`
	Maquina  string          `json:"maquina,omitempty"`
	Clave    string          `json:"clave,omitempty"` // del equipo; en cancel, de quien lo lanzó
	Fuera    bool            `json:"fuera,omitempty"` // corre en otro equipo: hay que abrir el túnel
	Red      string          `json:"red,omitempty"`
	Nucleos  int             `json:"nucleos,omitempty"`
	Limite   *sistema.Limite `json:"limite,omitempty"`
	Aviso    string          `json:"aviso,omitempty"`
	Ultimo   bool            `json:"ultimo,omitempty"` // aquí, porque ningún otro pudo (R-26)
	Antes    string          `json:"antes,omitempty"`  // por qué no fue al primero del orden
	Estreno  *Estreno        `json:"estreno,omitempty"`
	SinAqui  string          `json:"sin_aqui,omitempty"` // lo que falta donde se lanzó: no se podrá comprobar; también en hello

	// hello
	Otros int    `json:"otros,omitempty"` // cuántos equipos más hay
	Queda string `json:"queda,omitempty"` // ese build ya no sale de aquí, y qué declarar (R-30)

	Apunte *Apunte `json:"apunte,omitempty"` // mark

	// status y stats
	Dias  int              `json:"dias,omitempty"`
	Todo  *Estado          `json:"todo,omitempty"`
	Filas []historial.Fila `json:"filas,omitempty"`

	// equipos: lo que hacen la consola y el panel (equipos.go)
	Accion  string           `json:"accion,omitempty"`
	Persona bool             `json:"persona,omitempty"` // lo pide una persona en un terminal
	Cuerpo  json.RawMessage  `json:"cuerpo,omitempty"`
	Avisos  []vincular.Aviso `json:"avisos,omitempty"`
	Paso    *vincular.Paso   `json:"paso,omitempty"`
	Error   string           `json:"error,omitempty"`
	Codigo  string           `json:"codigo,omitempty"` // el de 7.5, si lo tiene
}

// Pedido es lo que hay que saber de un trabajo para elegirle equipo. Es lo mismo para el
// trund de quien lanza que para el de quien ejecuta.
type Pedido struct {
	Proyecto     string            `json:"proyecto"`
	Carpeta      string            `json:"carpeta"`
	Modo         string            `json:"modo"`
	Max          int               `json:"max"`
	Nucleos      int               `json:"nucleos"`
	Runner       string            `json:"runner,omitempty"`
	Host         string            `json:"host,omitempty"` // clave
	Aqui         string            `json:"aqui,omitempty"`
	Prohibir     bool              `json:"prohibir,omitempty"`
	Requiere     []string          `json:"requiere,omitempty"`
	Herramientas []string          `json:"herramientas,omitempty"`
	Lock         string            `json:"lock,omitempty"`
	Toml         string            `json:"toml,omitempty"`
	Huella       string            `json:"huella,omitempty"` // del comando y su carpeta
	Evita        map[string]string `json:"evita,omitempty"`
	Comprueba    bool              `json:"comprueba,omitempty"`
	Falto        bool              `json:"falto,omitempty"`
	SinAqui      string            `json:"sin_aqui,omitempty"`
	SuEspera     bool              `json:"su_espera,omitempty"`
	Suelto       bool              `json:"suelto,omitempty"` // ni git ni .trun.toml: no es de ningún proyecto
}

func (p *Pedido) plan(id int) *plan.Trabajo {
	t := &plan.Trabajo{ID: id, Pedidos: max(1, p.Nucleos), Runner: p.Runner, Encolado: time.Now()}
	p.poner(t)
	return t
}

func (p *Pedido) poner(t *plan.Trabajo) {
	t.Proyecto, t.Carpeta, t.Modo, t.Max = p.Proyecto, p.Carpeta, p.Modo, p.Max
	t.Host, t.Aqui, t.Prohibir, t.Requiere, t.Herramientas = p.Host, p.Aqui, p.Prohibir, p.Requiere, p.Herramientas
	t.Lock, t.Toml, t.Evita, t.Comprueba, t.Falto = p.Lock, p.Toml, p.Evita, p.Comprueba, p.Falto
	t.SinAqui, t.SuEspera, t.Huella = p.SinAqui, p.SuEspera, p.Huella
}

// Estreno dice si ese comando ya ha pasado en el equipo que lo va a ejecutar, y cuántos
// tests se omitían la última vez que se comprobó (R-20 y R-27).
type Estreno struct {
	Pasado   bool `json:"pasado,omitempty"`
	Omitidos int  `json:"omitidos,omitempty"`
}

// Apunte es lo que se aprende de un trabajo: que un equipo vale para él, que no, o que ese
// build se queda donde se lanza.
type Apunte struct {
	Instalo  bool        `json:"instalo,omitempty"` // allí se han instalado las dependencias: la marca por eso ya no vale
	Equipo   string      `json:"equipo,omitempty"`  // clave del que ejecutó
	Proyecto string      `json:"proyecto"`
	Runner   string      `json:"runner,omitempty"`
	Huella   string      `json:"huella,omitempty"`
	Usa      []string    `json:"usa,omitempty"` // los programas del comando
	Bueno    bool        `json:"bueno,omitempty"`
	Omitidos int         `json:"omitidos,omitempty"`
	Marca    *plan.Marca `json:"marca,omitempty"`
	Queda    string      `json:"queda,omitempty"`
}

// Corre es un trabajo en marcha en un equipo, como lo cuenta a los demás.
type Corre struct {
	Origen   string    `json:"origen"` // clave de quien lo lanzó
	Desde    string    `json:"desde,omitempty"`
	ID       int       `json:"id"`
	Proyecto string    `json:"proyecto"`
	Carpeta  string    `json:"carpeta"`
	Repo     string    `json:"repo"`
	Worktree string    `json:"worktree"`
	Runner   string    `json:"runner"`
	Comando  string    `json:"comando"`
	Nucleos  int       `json:"nucleos"`
	Inicio   time.Time `json:"inicio"`
}

// Estado es la foto completa del daemon: lo que enseñan status y top.
type Estado struct {
	Version   string              `json:"version"`
	PID       int                 `json:"pid"`
	Pausada   bool                `json:"pausada"`
	Maquinas  []EstadoMaquina     `json:"maquinas"`
	EnCurso   []historial.Trabajo `json:"en_curso"`
	Cola      []EnCola            `json:"cola"`
	Recientes []historial.Trabajo `json:"recientes"`
	Modo      string              `json:"modo"`
	Avisos    []vincular.Aviso    `json:"avisos,omitempty"`
	Config    string              `json:"config,omitempty"` // qué está mal en config.toml
	Puerto    string              `json:"puerto,omitempty"` // por qué no se puede abrir el de los equipos
}

// Vecinos es la respuesta a «qué equipos puedo vincular».
type Vecinos struct {
	Equipos []vincular.Vecino `json:"equipos"`
	Falta   string            `json:"falta,omitempty"`
}

// Eleccion son los equipos marcados, por su identidad en Tailscale.
type Eleccion struct {
	IDs []string `json:"ids"`
}

type Previo = grupo.Previo

// Limpiado es la respuesta a `trun prune`: cuántas copias se han quitado aquí y a quién
// se le ha pedido lo mismo.
type Limpiado struct {
	Aqui  int      `json:"aqui"`
	Otros []string `json:"otros,omitempty"`
}

// Estados de un equipo.
const (
	EnLinea     = "en_linea"
	Frenada     = "frenada"
	Caida       = "caida"
	SinUsar     = "sin_usar"
	OtraVersion = "otra_version"
)

type EstadoMaquina struct {
	Clave       string   `json:"clave"`
	Nombre      string   `json:"nombre"`
	Yo          bool     `json:"yo,omitempty"`
	Sistema     string   `json:"sistema"`
	CPU         float64  `json:"cpu"`
	EnUso       int      `json:"nucleos_en_uso"`
	Presupuesto int      `json:"presupuesto"`
	Logicos     int      `json:"nucleos_logicos"`
	Estado      string   `json:"estado"`
	Usar        bool     `json:"usar"`
	Frenada     bool     `json:"frenada,omitempty"` // no admite por la CPU
	Capacidades []string `json:"capacidades"`
	Version     string   `json:"version"`
	Desde       int64    `json:"desde,omitempty"` // sin conexión desde, en ms

	Red       string  `json:"red,omitempty"`
	MS        float64 `json:"latencia_ms,omitempty"`
	Directo   bool    `json:"directo,omitempty"`
	Repetidor string  `json:"repetidor,omitempty"`
	Aviso     string  `json:"aviso,omitempty"`

	Corren   []Corre      `json:"corren,omitempty"`
	Marcas   []plan.Marca `json:"marcas,omitempty"`
	NoRecibe string       `json:"no_recibe,omitempty"` // por qué no recibe trabajos de otros
	DiscoGB  float64      `json:"disco_gb,omitempty"`  // libres

	// Panel (0004)
	Lanzados  []Lanzado `json:"lanzados,omitempty"`
	CPUHora   []int     `json:"cpu_hora,omitempty"` // media de cada minuto de la última hora
	RAM       float64   `json:"ram_gb,omitempty"`
	RAMUsada  float64   `json:"ram_usada_gb,omitempty"`
	SinSesion string    `json:"sin_sesion,omitempty"` // la orden que falta para que siga al cerrar la sesión
	Arranque  string    `json:"arranque,omitempty"`   // cómo arranca al encender
	Limpieza  *Limpieza `json:"limpieza,omitempty"`
	Claude    Claude    `json:"claude"`
	Reloj     int64     `json:"reloj,omitempty"` // su hora, para comparar los tiempos con la de aquí

	Actualizando bool `json:"actualizando,omitempty"` // se ha pedido desde aquí y aún no se ha aplicado
}

// Lanzado es un trabajo en cola o en marcha, como lo cuenta el equipo que lo lanzó. Se
// nombra por equipo y número (0004, R-3).
type Lanzado struct {
	De       string    `json:"de"`
	ID       int       `json:"id"`
	Proyecto string    `json:"proyecto"`
	Suelto   bool      `json:"suelto,omitempty"`
	Repo     string    `json:"repo"`
	Worktree string    `json:"worktree"`
	Runner   string    `json:"runner"`
	Comando  string    `json:"comando"`
	Origen   string    `json:"origen"`
	Estado   string    `json:"estado"`           // en_cola, copiando, instalando o ejecutando
	Equipo   string    `json:"equipo,omitempty"` // donde corre
	Nucleos  int       `json:"nucleos,omitempty"`
	Posicion int       `json:"posicion,omitempty"`
	Motivo   string    `json:"motivo,omitempty"` // por qué espera
	Encolado time.Time `json:"encolado"`
	Inicio   time.Time `json:"inicio,omitzero"`
}

// Claude dice en cuántas carpetas de Claude Code de un equipo está el aviso (R-16).
type Claude struct {
	Carpetas int `json:"carpetas"`
	Con      int `json:"con"`
}

type EnCola struct {
	historial.Trabajo
	Posicion int    `json:"posicion"`
	Motivo   string `json:"motivo"`
}
