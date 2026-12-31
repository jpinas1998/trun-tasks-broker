// Package hook implements the PreToolUse hook of Claude Code (RF-58, RF-59).
package hook

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"trun/core/commands"
	"trun/core/config"
	"trun/core/profile"
	"trun/core/repo"
	"trun/core/shell"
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
		if !together && commands.TakesValue(n) && i+1 < len(ops) {
			i++
			v = ops[i]
		}
		local = local || n == "--local"
		reason = reason || n == "--reason" && strings.TrimSpace(v) != ""
	}
	return local && !reason
}

const LocalMsg = `Blocked by trun: --local keeps the job on this machine even if another one is free.
Remove it and trun will choose the machine; what it knows that cannot leave stays on its own.
If it needs something that is already on this machine, such as a running server, say what:

    trun --local --reason "uses the server at localhost:3000" <command>

A server, a port, a browser or a temporary folder that the command itself opens or creates is no
reason. The git history does not travel with the code. The commands that trun does not know stay
here anyway, but a test that reads the history needs --local.
`

func Msg(corrected string) string {
	return fmt.Sprintf(`Blocked by trun: on this machine heavy tests, builds and scripts run through
trun, which queues them. Launch the command again with the prefix `+"`trun`"+`:

    %s

trun waits its turn, adjusts the workers and returns the real output and exit code.
It may have to queue: give it the longest timeout you can, or launch it in the background.
Do not add --local or --host: trun chooses the machine with room. --local is only for what
needs something already on this machine, such as a running server, and not for a server, a port,
a browser or a temporary folder that the command itself opens or creates. The git history does
not travel with the code. The commands that trun does not know stay here anyway, but a test that
reads the history needs --local.
In your scripts, put `+"`trun`"+` before each heavy command, not before the whole script.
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
		k, _ := repo.Load(ev.Cwd, g)
		p = k.Config
	}
	c, yes := Review(ev.Input.Command, profile.Rules(g, p), ev.Cwd)
	if yes {
		fmt.Fprint(stderr, Msg(c))
		code = 2
	}
	if NoReason(ev.Input.Command) && hasOthers() {
		if yes {
			fmt.Fprintln(stderr)
		}
		fmt.Fprint(stderr, LocalMsg)
		code = 2
	}
	return code
}
