package client

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
)

// Stable error codes (7.5) with their suggestion.
var suggestions = map[string]string{
	"DAEMON_UNAVAILABLE": "check ~/.trun/daemon.log; it runs locally with low priority",
	"QUEUE_TIMEOUT":      "try again later or raise --max-wait",
	"NO_CAPABLE_MACHINE": "run `trun doctor` or check `requiere`",
	"NO_TESTS_COLLECTED": "check the filter or the path",
	"COMMAND_NOT_FOUND":  "check the name and the PATH",
	"CONFIG_INVALID":     "fix the file; in the meantime the previous settings still apply",
	"PEER_UNREACHABLE":   "check that it is on and has a network; `trun doctor` tests the connection",
	"VERSION_MISMATCH":   "update it from the panel or run `trun link` again",
	"LINK_LOST":          "check on the other machine whether it finished before launching it again",

	"FALLBACK_FORBIDDEN":  "wait for another machine or change `vuelta_a_local`",
	"REMOTE_PATH_MISSING": "install it on that machine; in the meantime the job goes to another one",
	"SYNC_FAILED":         "the job goes to another machine",
	"DEPS_INSTALL_FAILED": "find out why on that machine; the job goes to another one",
	"FILES_LEFT":          "declare them in `salidas` or repeat with --local",
	"LOCAL_FORCED":        "remove --local and trun chooses the one with room, or say with --reason what it needs from this one",
	"FOREIGN_BINARIES":    "repeat with --local if it is going to run here",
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
