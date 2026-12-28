// Package remoto es la conversación entre quien lanza un trabajo y quien lo ejecuta en
// otro equipo (0003). Los dos extremos son el comando `trun`: los trund solo transportan.
package remoto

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
	TAnfitrion = 'A' // trund → ejecutor: Anfitrion, lo primero
	TOrden     = 'O' // quien lanza → ejecutor: Orden
	TTiene     = 'T' // ejecutor → quien lanza: qué copia hay ya
	TCopia     = 'C' // quien lanza → ejecutor: Copia
	TDatos     = 'D' // trozo del paquete de la copia, o de lo que vuelve
	TFinDatos  = 'd'
	TFase      = 'F' // ejecutor → quien lanza: Fase
	TSalida    = 's'
	TError     = 'e'
	TTeclas    = 'k'
	TCierra    = 'c' // se cerró la tubería por la que podían llegar datos
	TTamano    = 'w'
	TSenal     = 'n' // un byte: la señal
	TTerminar  = 'x' // terminar el árbol entero; un byte: los segundos que se le dan
	TAdelante  = 'a' // quien lanza sabe que va a empezar: ya no se puede repetir (R-25)
	TSecretos  = 'q' // ejecutor → quien lanza: los de su entorno, para que no se guarden aquí
	TFin       = 'Z' // ejecutor → quien lanza: Fin
	TAdios     = 'z' // quien lanza: ya lo tengo todo

	trozo     = 64 << 10
	maxTrama  = 32 << 20
	Protocolo = 1
)

// Tubo lleva tramas en los dos sentidos.
type Tubo struct {
	r  *bufio.Reader
	mu sync.Mutex
	w  io.Writer
}

func NuevoTubo(r io.Reader, w io.Writer) *Tubo { return &Tubo{r: bufio.NewReaderSize(r, trozo), w: w} }

func (t *Tubo) Enviar(tipo byte, b []byte) error {
	c := make([]byte, 5, 5+len(b))
	c[0] = tipo
	binary.BigEndian.PutUint32(c[1:], uint32(len(b)))
	t.mu.Lock()
	defer t.mu.Unlock()
	_, err := t.w.Write(append(c, b...))
	return err
}

func (t *Tubo) EnviarJSON(tipo byte, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return t.Enviar(tipo, b)
}

func (t *Tubo) Recibir() (tipo byte, b []byte, err error) {
	var c [5]byte
	if _, err = io.ReadFull(t.r, c[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(c[1:])
	if n > maxTrama {
		return 0, nil, fmt.Errorf("trama de %d bytes", n)
	}
	b = make([]byte, n)
	_, err = io.ReadFull(t.r, b)
	return c[0], b, err
}

// escritor manda lo que se escribe como tramas de un tipo.
type escritor struct {
	t    *Tubo
	tipo byte
}

func (e escritor) Write(b []byte) (n int, err error) {
	for len(b) > 0 {
		x := b[:min(len(b), trozo)]
		if err := e.t.Enviar(e.tipo, x); err != nil {
			return n, err
		}
		n += len(x)
		b = b[len(x):]
	}
	return n, nil
}

// Escritor manda lo que se escriba en él como tramas de ese tipo.
func (t *Tubo) Escritor(tipo byte) io.Writer { return escritor{t, tipo} }

// Anfitrion es lo que pone el equipo que ejecuta.
type Anfitrion struct {
	Equipo  string         `json:"equipo"` // clave de quien lanza
	Limite  sistema.Limite `json:"limite"`
	Hilos   bool           `json:"hilos"` // una sola hebra en las librerías de cálculo (RF-27)
	Entorno []string       `json:"entorno"`
}

// Orden es lo que pide quien lanza.
type Orden struct {
	ID       int                  `json:"id"`
	Raiz     string               `json:"raiz"`  // allí donde se lanza
	Copia    string               `json:"copia"` // nombre de la carpeta en el destino
	Cwd      string               `json:"cwd"`   // dentro del proyecto
	Argv     []string             `json:"argv"`
	Vars     []string             `json:"vars"`    // escritas delante del comando
	Entorno  []string             `json:"entorno"` // las que sí viajan (R-13)
	Umask    int                  `json:"umask"`
	Nucleos  int                  `json:"nucleos"`
	Terminal proceso.Terminal     `json:"terminal"`
	Callada  bool                 `json:"callada,omitempty"` // la entrada es una tubería que aún no trae nada: que allí también espere
	Deps     []perfil.Dependencia `json:"deps"`
	Vuelve   []string             `json:"vuelve"`            // salidas
	Enteras  bool                 `json:"enteras,omitempty"` // las genera ese comando: sustituyen a las de aquí
	Repite   bool                 `json:"repite,omitempty"`  // se puede volver a ejecutar en otro equipo
	Informes []string             `json:"informes"`          // ficheros que nombra el comando, con las rutas de aquí
}

// Copia anuncia qué foto toca poner. Sin Datos, el ejecutor ya la tiene.
type Copia struct {
	Commit  string `json:"commit"`
	Excluye string `json:"excluye"`
	Rama    string `json:"rama,omitempty"` // vacía si allí no usa git
	Entera  bool   `json:"entera"`
	Datos   bool   `json:"datos"`
}

// Tiene es la última copia que hay allí. Error dice por qué hay que mandarla entera.
type Tiene struct {
	Commit string `json:"commit"`
	Error  string `json:"error,omitempty"`
}

// Fases de un trabajo en otro equipo.
const (
	FaseInstalando = "instalando"
	FaseEjecutando = "ejecutando"
)

type Fase struct {
	Fase   string `json:"fase"`
	Texto  string `json:"texto,omitempty"`
	SyncMS int64  `json:"sync_ms,omitempty"`
	DepsMS int64  `json:"deps_ms,omitempty"`
}

// Etapas en las que puede acabar sin haber corrido el comando.
const (
	EtapaCopia = "copia"
	EtapaDeps  = "dependencias"
	EtapaFalta = "falta"
)

// Fin dice cómo acabó.
type End struct {
	Codigo       int      `json:"codigo"`
	Etapa        string   `json:"etapa,omitempty"` // vacía: el comando corrió
	Detalle      string   `json:"detalle,omitempty"`
	Missing      string   `json:"falta,omitempty"`  // la herramienta que no está
	Salida       []byte   `json:"salida,omitempty"` // la de la instalación que falló
	SyncMS       int64    `json:"sync_ms"`
	DepsMS       int64    `json:"deps_ms"`
	MS           int64    `json:"ms"`
	Sistema      string   `json:"sistema"`
	Cambiados    []string `json:"cambiados,omitempty"`
	Nuevos       []string `json:"nuevos,omitempty"`
	Ignorados    []string `json:"ignorados,omitempty"`
	StillMissing []string `json:"faltan,omitempty"`     // salidas que se esperaban y no están
	NoFallback   string   `json:"sin_vuelta,omitempty"` // el comando acabó, pero lo que deja no se pudo mandar
}
