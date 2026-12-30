package commands_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"trun/core/commands"
	"trun/core/hook"
	"trun/core/install"
	"trun/core/shell"
)

// CA-20 of 0013: what the code declares and what section 7 of the SPEC says are the same.

func readDoc(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile("../../" + path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// rows are the cells of the tables of a section of the SPEC.
func rows(t *testing.T, spec, title string) (r [][]string) {
	t.Helper()
	_, s, _ := strings.Cut(spec, "\n### "+title)
	s, _, _ = strings.Cut(s, "\n##")
	for l := range strings.Lines(s) {
		if l = strings.TrimSpace(l); !strings.HasPrefix(l, "|") || strings.HasPrefix(l, "|---") {
			continue
		}
		cells := strings.Split(strings.ReplaceAll(strings.Trim(l, "|"), `\|`, "\x00"), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(strings.ReplaceAll(cells[i], "\x00", "|"))
		}
		r = append(r, cells)
	}
	if len(r) == 0 {
		t.Fatalf("there is no table in %s", title)
	}
	return r
}

var (
	quoted  = regexp.MustCompile("`([^`]+)`")
	options = regexp.MustCompile(`(?:^|[\s\[` + "`" + `])(--?[a-z][a-z-]*)`)
)

func optionsIn(s string) (r []string) {
	for _, m := range options.FindAllStringSubmatch(s, -1) {
		r = append(r, m[1])
	}
	return r
}

func names(os []commands.Option) (r []string) {
	for _, o := range os {
		r = append(r, o.Name)
	}
	return r
}

func same(t *testing.T, what string, code, doc []string) {
	t.Helper()
	for _, x := range code {
		if !slices.Contains(doc, x) {
			t.Errorf("%s: %s is in the code and not in docs/SPEC.md", what, x)
		}
	}
	for _, x := range doc {
		if !slices.Contains(code, x) {
			t.Errorf("%s: %s is in docs/SPEC.md and not in the code", what, x)
		}
	}
}

func TestCommandsInTheSpec(t *testing.T) {
	inDoc := map[string][]string{}
	for _, c := range rows(t, readDoc(t, "docs/SPEC.md"), "7.1") {
		if strings.HasPrefix(c[1], "v2") {
			continue
		}
		for _, m := range quoted.FindAllStringSubmatch(c[0], -1) {
			w := strings.Fields(m[1])
			switch {
			case w[0] != "trun" || len(w) == 1 || strings.HasPrefix(w[1], "-") || strings.HasPrefix(w[1], "<"):
			case strings.HasPrefix(w[1], "["):
				same(t, "trun <command>", names(commands.Job.Options), optionsIn(c[1]))
			default:
				inDoc[w[1]] = optionsIn(m[1])
			}
		}
	}
	for _, c := range commands.All {
		os, ok := inDoc[c.Name]
		if delete(inDoc, c.Name); c.Internal {
			continue
		}
		if !ok {
			t.Errorf("`trun %s` is in the code and not in 7.1 of docs/SPEC.md", c.Name)
			continue
		}
		same(t, "trun "+c.Name, names(c.Options), os)
	}
	for n := range inDoc {
		t.Errorf("`trun %s` is in 7.1 of docs/SPEC.md and not in the code", n)
	}
}

func TestCodesInTheSpec(t *testing.T) {
	var exits, codes []string
	for _, c := range rows(t, readDoc(t, "docs/SPEC.md"), "7.5") {
		if _, err := strconv.Atoi(c[0]); err == nil {
			exits = append(exits, c[0])
		} else if m := quoted.FindStringSubmatch(c[0]); m != nil {
			codes = append(codes, m[1])
		}
	}
	var hisExits, hisCodes []string
	for _, x := range commands.Exits {
		hisExits = append(hisExits, strconv.Itoa(x.Code))
	}
	for _, x := range commands.Codes {
		hisCodes = append(hisCodes, x.Name)
		if x.Hint == "" {
			t.Errorf("%s does not say what to do", x.Name)
		}
	}
	same(t, "exit codes", hisExits, exits)
	same(t, "error codes", hisCodes, codes)

	// A constant Exit… that is not in the list would not be in the help either.
	f, err := parser.ParseFile(token.NewFileSet(), "codes.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if v, ok := n.(*ast.ValueSpec); ok && strings.HasPrefix(v.Names[0].Name, "Exit") && len(v.Values) == 1 {
			if b, ok := v.Values[0].(*ast.BasicLit); ok && !slices.Contains(hisExits, b.Value) {
				t.Errorf("%s (%s) is not in Exits", v.Names[0].Name, b.Value)
			}
		}
		return true
	})
}

// programs are the ones the examples launch: any other word after `trun` is a command that does not
// exist.
var programs = []string{"pytest", "npm", "npx", "next", "make", "go", "cargo"}

// examples are the lines of trun's of a text: in a code block, or between backquotes.
func examples(s string) (r []string) {
	fenced := false
	for l := range strings.Lines(s) {
		if strings.HasPrefix(l, "```") {
			fenced = !fenced
			continue
		}
		if w := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "$ ")); (fenced || strings.HasPrefix(l, "    ")) && strings.HasPrefix(w, "trun ") {
			w, _, _ = strings.Cut(w, "  ") // what it does goes next to it
			r = append(r, w)
			continue
		}
		if !fenced {
			for _, m := range quoted.FindAllStringSubmatch(l, -1) {
				if strings.HasPrefix(m[1], "trun ") {
					r = append(r, m[1])
				}
			}
		}
	}
	return r
}

func TestExamplesAreAccepted(t *testing.T) {
	var own []string
	for _, c := range commands.All {
		if len(c.Examples) == 0 && !c.Internal {
			t.Errorf("`trun %s` has no example", c.Name)
		}
		for _, e := range c.Examples {
			own = append(own, "`"+e+"`")
		}
		own = append(own, c.More)
	}
	for where, x := range map[string]struct {
		text string
		min  int
	}{
		"README.md":           {readDoc(t, "README.md"), 5},
		"the instructions":    {install.Instructions, 6},
		"trun help agents":    {commands.Guide(), 12},
		"trun --help":         {commands.General(), 1},
		"the hook":            {hook.Msg("trun pytest -n auto"), 1},
		"the hook on --local": {hook.LocalMsg, 1},
		"the table":           {strings.Join(own, "\n"), 25},
	} {
		es := examples(x.text)
		if len(es) < x.min {
			t.Errorf("%s: only %d examples have been found: %q", where, len(es), es)
		}
		for _, e := range es {
			e = strings.NewReplacer("help <command>", "help logs", "…", "true", "<command>", "true", "<task>", "true").Replace(e)
			w, ok := shell.Split(e)
			if !ok {
				t.Errorf("%s: %q cannot be read", where, e)
				continue
			}
			if len(w) == 2 && commands.Find(w[1]) != nil {
				continue // it is only named
			}
			l, err := commands.Read(w[1:])
			switch {
			case err != nil:
				t.Errorf("%s: trun does not accept %q: %v", where, e, err)
			case l.Call != nil && l.Call.Name == "help" && len(l.Call.Args) > 0 && l.Call.Args[0] != "agents" && commands.Find(l.Call.Args[0]) == nil:
				t.Errorf("%s: %q asks for the help of something that does not exist", where, e)
			case l.Call == nil && !l.Help && !l.Version && len(l.Rest) > 0:
				p := slices.IndexFunc(l.Rest, func(s string) bool { return !strings.Contains(s, "=") })
				if p < 0 || l.Rest[p] != "true" && !slices.Contains(programs, l.Rest[p]) {
					t.Errorf("%s: %q launches a program nobody knows; is it a command of trun that does not exist?", where, e)
				}
			}
		}
	}
}

func TestRead(t *testing.T) {
	for line, want := range map[string]string{
		"trun pytest --help":                       "job pytest --help",
		"trun --cores 2 pytest --json":             "job pytest --json",
		"trun --reason=x --local DEBUG=1 npm test": "job DEBUG=1 npm test",
		"trun -- status":                           "job status",
		"trun status --json":                       "status json",
		"trun --json status":                       "status json",
		"trun logs 12 -f":                          "logs 12",
		"trun logs -f mini/12":                     "logs mini/12",
		"trun cancel -3":                           "cancel -3",
		"trun stats --days=3 --summary":            "stats",
		"trun order b a --json":                    "order b a json",
		"trun pause -h":                            "pause help",
		"trun pause --nope --help":                 "pause help",
		"trun logs --help":                         "logs help", // the number is missing, and it is still help
		"trun --dry-run pause":                     "`trun pause` does not take --dry-run",
		"trun pause now":                           "`trun pause` does not take \"now\"",
		"trun logs":                                "`trun logs` needs [<machine>/]<id>",
		"trun stats --days x":                      "invalid value for --days: it needs a whole number from 1, not \"x\"",
		"trun stats --days":                        "invalid value for --days: it needs a whole number from 1",
		"trun status --json=1":                     "--json takes no value",
		"trun --nope pytest":                       "unknown option: --nope",
		"trun --cores 0 pytest":                    "invalid value for --cores: it needs a whole number from 1, not \"0\"",
		"trun --max-wait 0.0 pytest":               "job pytest",
		"trun --host= pytest":                      "invalid value for --host: it needs the name of a machine, not \"\"",
		"trun --timeout 0 pytest":                  "invalid value for --timeout: it needs seconds, such as 300, not \"0\"",
		"trun config set a -0.5":                   "config set a -0.5",
		"trun daemon --help":                       "daemon help",
		"trun --local --reason ' ' pytest":         "invalid value for --reason: it needs a text, not \" \"",
		"trun environ --x y":                       "environ --x y", // internal: what another version adds is not an error
		"trun install --from d --key k":            "install",
		"trun setup --timeouts --no-hook":          "setup",
		"trun setup --from d":                      "`trun setup` does not take --from",
	} {
		w, _ := shell.Split(line)
		l, err := commands.Read(w[1:])
		got := ""
		switch {
		case err != nil:
			got = err.Error()
		case l.Call == nil:
			got = "job " + strings.Join(l.Rest, " ")
		default:
			got = strings.Join(append([]string{l.Call.Name}, l.Call.Args...), " ")
			if l.Call.JSON {
				got += " json"
			}
			if l.Call.Help {
				got += " help"
			}
		}
		if got != want {
			t.Errorf("%s: %q and not %q", line, got, want)
		}
	}
}

// The help and the guide fit in a terminal of 100 columns.
func TestWidth(t *testing.T) {
	all := []string{commands.General(), commands.Guide()}
	for _, c := range commands.All {
		all = append(all, c.Text())
	}
	for _, x := range all {
		for l := range strings.Lines(x) {
			if n := len([]rune(strings.TrimRight(l, "\n"))); n > 100 {
				t.Errorf("%d: %s", n, l)
			}
		}
	}
}
