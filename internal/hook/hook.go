// Package hook implements the PreToolUse hook of Claude Code (RF-58, RF-59).
package hook

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"trun/internal/config"
	"trun/internal/perfil"
	"trun/internal/shell"
)

// Review returns the corrected command if it contains a heavy segment that does not go through
// trun.
func Review(cmd string, rs []profile.Rule, cwd string) (corrected string, block bool) {
	var points []int
	for _, s := range shell.Segments(cmd) {
		_, w := profile.Assignments(s.Words)
		if len(w) == 0 || filepath.Base(w[0]) == "trun" {
			continue
		}
		if profile.Classify(rs, w, cwd).Heavy {
			points = append(points, s.StartedAt)
		}
	}
	if len(points) == 0 {
		return cmd, false
	}
	// Nested segments are recorded before the one that contains them.
	var b strings.Builder
	for i := 0; i < len(cmd); i++ {
		for _, p := range points {
			if p == i {
				b.WriteString("trun ")
			}
		}
		b.WriteByte(cmd[i])
	}
	return b.String(), true
}

// withValue are the trun options that take their value in the next word.
var withValue = []string{"--cores", "--timeout", "--max-wait", "--host", "--reason"}

// NoReason says whether the command launches a job with --local and does not explain why
// (RF-08).
func NoReason(cmd string) bool {
	for _, s := range shell.Segments(cmd) {
		_, w := profile.Assignments(s.Words)
		for _, k := range profile.Wrappers(w) {
			if k < len(w) && filepath.Base(w[k]) == "trun" && onlyLocal(w[k+1:]) {
				return true
			}
		}
	}
	return false
}

func onlyLocal(ops []string) bool {
	local, reason := false, false
	for i := 0; i < len(ops) && strings.HasPrefix(ops[i], "-") && ops[i] != "--"; i++ {
		n, v, together := strings.Cut(ops[i], "=")
		if !together && slices.Contains(withValue, n) && i+1 < len(ops) {
			i++
			v = ops[i]
		}
		local = local || n == "--local"
		reason = reason || n == "--reason" && strings.TrimSpace(v) != ""
	}
	return local && !reason
}

const localMessage = `Bloqueado por trun: --local deja el trabajo en este equipo aunque otro esté libre.
Quítalo y trun elegirá el equipo; si algo no puede salir de aquí, ya se queda solo.
Si necesita algo de este equipo, como un servidor en marcha, di qué:

    trun --local --reason "usa el servidor de localhost:3000" <comando>
`

func Msg(corrected string) string {
	return fmt.Sprintf(`Bloqueado por trun: en esta máquina los tests, builds y scripts pesados se ejecutan
a través del broker de CPU. Vuelve a lanzar el comando con el prefijo `+"`trun`"+`:

    %s

trun espera turno, ajusta los workers y devuelve la salida y el exit code reales.
Puede tardar en empezar si hay otros trabajos en cola: usa un timeout amplio.
No añadas --local ni --host: trun elige el equipo que tiene sitio. --local es solo para lo que
necesita algo de este equipo, como un servidor en marcha. En tus scripts, pon `+"`trun`"+` delante de
cada comando pesado, no del script entero.
`, strings.ReplaceAll(corrected, "\n", "\n    "))
}

// Execute reads the event from stdin and returns the exit code. Any failure of its own lets the
// command through: trun must never get in the way of work (7.2). hasOthers says whether there
// are other linked machines: without them, --local takes nothing away.
func Execute(input io.Reader, stderr io.Writer, hasOthers func() bool) (code int) {
	defer func() {
		if recover() != nil {
			code = 0
		}
	}()
	var ev struct {
		Tool  string `json:"tool_name"`
		Cwd   string `json:"cwd"`
		Input struct {
			Command string `json:"command"`
		} `json:"tool_input"`
	}
	if json.NewDecoder(input).Decode(&ev) != nil || ev.Tool != "Bash" || ev.Input.Command == "" {
		return 0
	}
	g, _ := config.Load()
	var p *config.Project
	if ev.Cwd != "" {
		p, _ = config.LoadProject(ev.Cwd)
	}
	c, si := Review(ev.Input.Command, profile.Rules(g, p), ev.Cwd)
	if si {
		fmt.Fprint(stderr, Msg(c))
		code = 2
	}
	if NoReason(ev.Input.Command) && hasOthers() {
		if si {
			fmt.Fprintln(stderr)
		}
		fmt.Fprint(stderr, localMessage)
		code = 2
	}
	return code
}
