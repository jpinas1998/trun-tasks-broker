package client

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
)

// Stable error codes (7.5) with their suggestion.
var suggestions = map[string]string{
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

// Output writes trun's messages to stderr, as text or as one JSON per line (RF-66). It never
// touches the command's output.
type Output struct {
	JSON  bool
	Quiet bool
	w     io.Writer
}

func NewOutput(js, quiet bool) *Output {
	return &Output{JSON: js, Quiet: quiet, w: os.Stderr}
}

type fields map[string]any

func (s *Output) phase(phase string, c fields, f string, a ...any) {
	s.emit(phase, c, s.Quiet, f, a...)
}

func (s *Output) emit(phase string, c fields, hush bool, f string, a ...any) {
	if s.JSON {
		if c == nil {
			c = fields{}
		}
		c["trun"], c["fase"] = 1, phase
		b, _ := json.Marshal(c)
		s.w.Write(append(b, '\n'))
		return
	}
	if !hush && f != "" {
		fmt.Fprintf(s.w, "[trun] "+f+"\n", a...)
	}
}

// Notice and Error are seen even if --quiet is asked for.
func (s *Output) Notice(code, detail string) {
	s.emit("aviso", fields{"codigo": code, "detalle": detail, "sugerencia": suggestions[code]}, false,
		"⚠ %s: %s (%s)", code, detail, suggestions[code])
}

func (s *Output) Error(code, detail string) {
	s.emit("error", fields{"codigo": code, "detalle": detail, "sugerencia": suggestions[code]}, false,
		"✖ %s: %s (%s)", code, detail, suggestions[code])
}
