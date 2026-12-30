package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"trun/core/commands"
)

// The command line (docs/specs/0013-setup-and-agents-cli.md, CA-14 to CA-16 and CA-19). It goes
// through the whole table, so a new command is tested as soon as it is in it.

// asItWas is what no help and no mistake may change. It starts nothing.
func asItWas(t *testing.T, b *bench) string {
	t.Helper()
	var e struct {
		Paused   bool             `json:"paused"`
		Order    []string         `json:"order"`
		Machines []map[string]any `json:"machines"`
	}
	r := b.trun("status", "--json")
	if err := json.Unmarshal([]byte(r.out), &e); err != nil {
		t.Fatalf("%v\n%+v", err, r)
	}
	s := text(t, filepath.Join(b.home, "config.toml")) + b.trun("order").out
	if e.Paused {
		s += "paused"
	}
	for _, m := range e.Machines {
		s += m["name"].(string)
	}
	for _, d := range []string{".claude", ".codex", ".local"} {
		s += strings.Join(files(filepath.Join(b.home, "home", d)), " ")
	}
	return s
}

func TestHelpOfEachCommand(t *testing.T) { // CA-14
	t.Parallel()
	b := newOne(t, "")
	b.env = append(b.env, "TRUN_NO_SERVICE=1")
	b.trun("status")
	before := asItWas(t, b)
	for _, c := range commands.All {
		if c.Internal {
			continue
		}
		var first string
		for _, args := range [][]string{{c.Name, "--help"}, {c.Name, "-h"}, {"help", c.Name}, {c.Name, "x", "--help"}} {
			r := b.trun(args...)
			r.es(t, strings.Join(args, " "), 0, "Usage:\n  trun "+c.Name, "Example:\n  trun ")
			if r.err != "" || first != "" && r.out != first {
				t.Errorf("%v does not say the same: %+v", args, r)
			}
			first = r.out
		}
		for _, o := range c.Options {
			contains(t, first, o.Name)
		}
		if c.Person != "" {
			contains(t, first, "Only a person can")
		}
	}
	if after := asItWas(t, b); after != before {
		t.Errorf("something changed:\n%s\n---\n%s", before, after)
	}
	r := b.trun("--help")
	r.es(t, "--help", 0, "Exit codes", "trun help agents", "--help")
	for _, x := range commands.Exits {
		if !regexp.MustCompile(`(?m)^  ` + strconv.Itoa(x.Code) + ` +\S`).MatchString(r.out) {
			t.Errorf("%d is not in `trun --help`:\n%s", x.Code, r.out)
		}
	}
	b.trun("help").es(t, "help", 0, "Exit codes")
	b.trun("daemon", "--help").es(t, "an internal one", 0, "is internal")
	b.trun("help", "agents").es(t, "help agents", 0, "Guide for agents", "trun status --here", "trun logs", "75", "76", "belongs to a person")
	b.trun("help", "nope").es(t, "help nope", 2, `no command called "nope"`)
}

func TestHelpBelongsToTheCommand(t *testing.T) { // CA-15
	t.Parallel()
	b := newOne(t, "")
	b.write(filepath.Join(b.dir, ".trun.toml"), "[task.greet]\nrun = \"echo task {args}\"\n")
	if r := b.trun("echo", "--help"); r.code != 0 || r.out == "" || strings.Contains(r.out, "trun runs heavy jobs") {
		t.Errorf("%+v", r)
	}
	b.write(filepath.Join(b.dir, "args.sh"), `echo "got: $*"`)
	b.trun("sh", "args.sh", "--help", "-h", "--json").es(t, "a command", 0, "got: --help -h --json")
	b.trun("greet", "--help").es(t, "a task", 0, "task --help")
}

func TestUnknownOptions(t *testing.T) { // CA-16
	t.Parallel()
	b := newOne(t, "")
	b.env = append(b.env, "TRUN_NO_SERVICE=1")
	b.trun("status")
	before := asItWas(t, b)
	for _, c := range commands.All {
		if c.Internal {
			continue
		}
		for _, args := range [][]string{{c.Name, "--not-there"}, {"--dry-run", c.Name}} {
			if args[0] == "--dry-run" && c.Name == "prune" {
				continue // it is its own
			}
			b.trun(args...).es(t, strings.Join(args, " "), 2, "does not take --", "Usage: trun "+c.Name, "Try `trun "+c.Name+" --help`")
		}
	}
	for args, says := range map[string]string{
		"setup --instructions --no-instructions": "cannot be used together",
		"pause now":                              `does not take "now"`,
		"logs":                                   "needs",
		"stats --days x":                         "invalid value for --days",
		"--not-there true":                       "unknown option",
		"--timeout 5m true":                      "it needs seconds, such as 300, not \"5m\"",
		"prune --json":                           "--json goes with --dry-run",
	} {
		b.trun(strings.Fields(args)...).es(t, args, 2, says, "Usage: trun")
	}
	if after := asItWas(t, b); after != before {
		t.Errorf("something changed:\n%s\n---\n%s", before, after)
	}
	// What other versions call goes on as it was.
	b.trun("--version", "--completa").es(t, "--version --completa", 0, "trun ")
	b.trun("environ", "MARK").es(t, "environ", 0, "MARK[")
	b.trun("entorno", "MARK").es(t, "entorno", 0, "MARK[")
	c := b.cmd("hook", "--new")
	c.Stdin = strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"pytest"}}`)
	runCmd(c).es(t, "hook", 2, "trun pytest")
}

func TestOnlyJSON(t *testing.T) { // CA-19
	t.Parallel()
	b := newOne(t, "")
	b.write(filepath.Join(b.dir, ".trun.toml"), "[task.greet]\nrun = \"echo task {args}\"\n")
	b.trun("true")
	empty := filepath.Join(b.dir, "empty")
	os.MkdirAll(empty, 0o755)
	for _, cmd := range []string{"status", "status --here", "stats", "tasks", "recipe", "order", "prune --dry-run"} {
		w := strings.Fields(cmd)
		for _, dir := range []string{b.dir, empty} {
			if dir == empty && cmd == "status --here" {
				continue // it is not a project
			}
			for _, args := range [][]string{append([]string{"--json"}, w...), append(w[:len(w):len(w)], "--json")} {
				c := b.cmd(args...)
				c.Dir = dir
				r := runCmd(c)
				var v any
				if err := json.Unmarshal([]byte(r.out), &v); err != nil || v == nil || r.code != 0 {
					t.Errorf("%v in %s: %v\n%+v", args, dir, err, r)
				}
			}
		}
		c := b.cmd(w...)
		c.Env = append(c.Env, "TRUN_FORMAT=json")
		if r := runCmd(c); !json.Valid([]byte(r.out)) {
			t.Errorf("%s with TRUN_FORMAT=json: %+v", cmd, r)
		}
	}
	b.trun("status", "--here").es(t, "--here", 0, "RUNNING", "QUEUED", "RECENT")
	c := b.cmd("status", "--here")
	c.Dir = t.TempDir()
	runCmd(c).es(t, "outside a project", 2, "does not belong to any project")
}
