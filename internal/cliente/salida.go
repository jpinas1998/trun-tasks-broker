package cliente

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
)

// Códigos de error estables (7.5) con su sugerencia.
var sugerencias = map[string]string{
	"DAEMON_UNAVAILABLE": "revisa ~/.trun/daemon.log; se ejecuta en local con prioridad baja",
	"QUEUE_TIMEOUT":      "vuelve a intentarlo más tarde o sube --max-wait",
	"NO_CAPABLE_MACHINE": "ejecuta `trun doctor` o revisa `requiere`",
	"NO_TESTS_COLLECTED": "revisa el filtro o la ruta",
	"COMMAND_NOT_FOUND":  "comprueba el nombre y el PATH",
	"CONFIG_INVALID":     "corrige el fichero; mientras tanto siguen los ajustes que había",
	"PEER_UNREACHABLE":   "comprueba que está encendido y con red; `trun doctor` prueba la conexión",
	"VERSION_MISMATCH":   "actualízalo desde el panel o repite `trun link`",
	"LINK_LOST":          "comprueba en el otro equipo si terminó antes de volver a lanzarlo",

	"FALLBACK_FORBIDDEN":  "espera a que haya otro equipo o cambia `vuelta_a_local`",
	"REMOTE_PATH_MISSING": "instálalo en ese equipo; mientras tanto, el trabajo va a otro",
	"SYNC_FAILED":         "el trabajo va a otro equipo",
	"DEPS_INSTALL_FAILED": "mira por qué en ese equipo; el trabajo va a otro",
	"FILES_LEFT":          "decláralos en `salidas` o repite con --local",
	"LOCAL_FORCED":        "quita --local y trun elige el que tiene sitio, o di con --reason qué necesita de este",
	"FOREIGN_BINARIES":    "repite con --local si se va a ejecutar aquí",
}

// Salida escribe los mensajes de trun por stderr, como texto o como JSON por
// línea (RF-66). Nunca toca la salida del comando.
type Salida struct {
	JSON    bool
	Callada bool
	w       io.Writer
}

func NuevaSalida(js, callada bool) *Salida {
	return &Salida{JSON: js, Callada: callada, w: os.Stderr}
}

type campos map[string]any

func (s *Salida) fase(fase string, c campos, f string, a ...any) {
	s.emitir(fase, c, s.Callada, f, a...)
}

func (s *Salida) emitir(fase string, c campos, callar bool, f string, a ...any) {
	if s.JSON {
		if c == nil {
			c = campos{}
		}
		c["trun"], c["fase"] = 1, fase
		b, _ := json.Marshal(c)
		s.w.Write(append(b, '\n'))
		return
	}
	if !callar && f != "" {
		fmt.Fprintf(s.w, "[trun] "+f+"\n", a...)
	}
}

// Aviso y Error se ven aunque se pida --quiet.
func (s *Salida) Notice(codigo, detalle string) {
	s.emitir("aviso", campos{"codigo": codigo, "detalle": detalle, "sugerencia": sugerencias[codigo]}, false,
		"⚠ %s: %s (%s)", codigo, detalle, sugerencias[codigo])
}

func (s *Salida) Error(codigo, detalle string) {
	s.emitir("error", campos{"codigo": codigo, "detalle": detalle, "sugerencia": sugerencias[codigo]}, false,
		"✖ %s: %s (%s)", codigo, detalle, sugerencias[codigo])
}
