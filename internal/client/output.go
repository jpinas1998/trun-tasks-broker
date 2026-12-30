package client

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"trun/internal/commands"
)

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
		c["trun"], c["phase"] = 1, phase
		b, _ := json.Marshal(c)
		s.w.Write(append(b, '\n'))
		return
	}
	if !hush && f != "" {
		fmt.Fprintf(s.w, "[trun] "+f+"\n", a...)
	}
}

// Notice and Error are seen even if --quiet is asked for.
func (s *Output) Notice(c commands.Code, detail string) { s.coded("notice", "⚠", c, detail) }

func (s *Output) Error(c commands.Code, detail string) { s.coded("error", "✖", c, detail) }

func (s *Output) coded(phase, mark string, c commands.Code, detail string) {
	hint := ""
	if c.Hint != "" { // the code of another version has none
		hint = " (" + c.Hint + ")"
	}
	s.emit(phase, fields{"code": c.Name, "detail": detail, "hint": c.Hint}, false, "%s %s: %s%s", mark, c.Name, detail, hint)
}
