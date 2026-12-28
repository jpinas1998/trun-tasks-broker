// Package remoto es la conversación entre quien lanza un trabajo y quien lo ejecuta en
// otro equipo (0003). Los dos extremos son el comando `trun`: los trund solo transportan.
package remote

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"sync"

	"trun/internal/perfil"
	"trun/internal/proceso"
	"trun/internal/sistema"
)

// Tipos de trama.
const (
	THost       = 'A' // trund → ejecutor: Anfitrion, lo primero
	TOrder      = 'O' // quien lanza → ejecutor: Orden
	THas        = 'T' // ejecutor → quien lanza: qué copia hay ya
	TCopy       = 'C' // quien lanza → ejecutor: Copia
	TData       = 'D' // trozo del paquete de la copia, o de lo que vuelve
	TDataEnd    = 'd'
	TPhase      = 'F' // ejecutor → quien lanza: Fase
	TStdout     = 's'
	TStderr     = 'e'
	TKeys       = 'k'
	TCloseInput = 'c' // se cerró la tubería por la que podían llegar datos
	TSize       = 'w'
	TSignal     = 'n' // un byte: la señal
	TTerminate  = 'x' // terminar el árbol entero; un byte: los segundos que se le dan
	TProceed    = 'a' // quien lanza sabe que va a empezar: ya no se puede repetir (R-25)
	TSecrets    = 'q' // ejecutor → quien lanza: los de su entorno, para que no se guarden aquí
	TEnd        = 'Z' // ejecutor → quien lanza: Fin
	TBye        = 'z' // quien lanza: ya lo tengo todo

	chunk    = 64 << 10
	maxFrame = 32 << 20
	Protocol = 1
)

// Tubo lleva tramas en los dos sentidos.
type Pipe struct {
	r  *bufio.Reader
	mu sync.Mutex
	w  io.Writer
}

func NewPipe(r io.Reader, w io.Writer) *Pipe { return &Pipe{r: bufio.NewReaderSize(r, chunk), w: w} }

func (t *Pipe) Send(kind byte, b []byte) error {
	c := make([]byte, 5, 5+len(b))
	c[0] = kind
	binary.BigEndian.PutUint32(c[1:], uint32(len(b)))
	t.mu.Lock()
	defer t.mu.Unlock()
	_, err := t.w.Write(append(c, b...))
	return err
}

func (t *Pipe) SendJSON(kind byte, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return t.Send(kind, b)
}

func (t *Pipe) Receive() (kind byte, b []byte, err error) {
	var c [5]byte
	if _, err = io.ReadFull(t.r, c[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(c[1:])
	if n > maxFrame {
		return 0, nil, fmt.Errorf("trama de %d bytes", n)
	}
	b = make([]byte, n)
	_, err = io.ReadFull(t.r, b)
	return c[0], b, err
}

// escritor manda lo que se escribe como tramas de un tipo.
type writer struct {
	t    *Pipe
	kind byte
}

func (e writer) Write(b []byte) (n int, err error) {
	for len(b) > 0 {
		x := b[:min(len(b), chunk)]
		if err := e.t.Send(e.kind, x); err != nil {
			return n, err
		}
		n += len(x)
		b = b[len(x):]
	}
	return n, nil
}

// Escritor manda lo que se escriba en él como tramas de ese tipo.
func (t *Pipe) Writer(kind byte) io.Writer { return writer{t, kind} }

// Anfitrion es lo que pone el equipo que ejecuta.
type HostInfo struct {
	Peer    string       `json:"equipo"` // clave de quien lanza
	Limit   system.Limit `json:"limite"`
	Threads bool         `json:"hilos"` // una sola hebra en las librerías de cálculo (RF-27)
	Environ []string     `json:"entorno"`
}

// Orden es lo que pide quien lanza.
type Order struct {
	ID        int                  `json:"id"`
	Root      string               `json:"raiz"`  // allí donde se lanza
	Copy      string               `json:"copia"` // nombre de la carpeta en el destino
	Cwd       string               `json:"cwd"`   // dentro del proyecto
	Argv      []string             `json:"argv"`
	Vars      []string             `json:"vars"`    // escritas delante del comando
	Environ   []string             `json:"entorno"` // las que sí viajan (R-13)
	Umask     int                  `json:"umask"`
	Cores     int                  `json:"nucleos"`
	Terminal  process.Terminal     `json:"terminal"`
	Quiet     bool                 `json:"callada,omitempty"` // la entrada es una tubería que aún no trae nada: que allí también espere
	Deps      []profile.Dependency `json:"deps"`
	ComesBack []string             `json:"vuelve"`            // salidas
	WholeOnes bool                 `json:"enteras,omitempty"` // las genera ese comando: sustituyen a las de aquí
	Repeats   bool                 `json:"repite,omitempty"`  // se puede volver a ejecutar en otro equipo
	Reports   []string             `json:"informes"`          // ficheros que nombra el comando, con las rutas de aquí
}

// Copia anuncia qué foto toca poner. Sin Datos, el ejecutor ya la tiene.
type Copy struct {
	Commit   string `json:"commit"`
	Excludes string `json:"excluye"`
	Branch   string `json:"rama,omitempty"` // vacía si allí no usa git
	Whole    bool   `json:"entera"`
	HasData  bool   `json:"datos"`
}

// Tiene es la última copia que hay allí. Error dice por qué hay que mandarla entera.
type Has struct {
	Commit string `json:"commit"`
	Error  string `json:"error,omitempty"`
}

// Fases de un trabajo en otro equipo.
const (
	PhaseInstalling = "instalando"
	PhaseRunning    = "ejecutando"
)

type Phase struct {
	Phase    string `json:"fase"`
	TextLine string `json:"texto,omitempty"`
	SyncMS   int64  `json:"sync_ms,omitempty"`
	DepsMS   int64  `json:"deps_ms,omitempty"`
}

// Etapas en las que puede acabar sin haber corrido el comando.
const (
	StageCopy    = "copia"
	StageDeps    = "dependencias"
	StageMissing = "falta"
)

// Fin dice cómo acabó.
type End struct {
	Code         int      `json:"codigo"`
	Stage        string   `json:"etapa,omitempty"` // vacía: el comando corrió
	Detail       string   `json:"detalle,omitempty"`
	Missing      string   `json:"falta,omitempty"`  // la herramienta que no está
	Output       []byte   `json:"salida,omitempty"` // la de la instalación que falló
	SyncMS       int64    `json:"sync_ms"`
	DepsMS       int64    `json:"deps_ms"`
	MS           int64    `json:"ms"`
	System       string   `json:"sistema"`
	Changed      []string `json:"cambiados,omitempty"`
	Added        []string `json:"nuevos,omitempty"`
	Ignored      []string `json:"ignorados,omitempty"`
	StillMissing []string `json:"faltan,omitempty"`     // salidas que se esperaban y no están
	NoFallback   string   `json:"sin_vuelta,omitempty"` // el comando acabó, pero lo que deja no se pudo mandar
}
