package commands

import (
	"fmt"
	"strings"
)

// Call is a command with what was written for it, already checked.
type Call struct {
	*Command
	Args []string
	JSON bool // also with TRUN_FORMAT=json
	Help bool // only its help was asked for
	opts map[string]string
}

func (c Call) Has(option string) bool { _, ok := c.opts[option]; return ok }

func (c Call) Value(option string) string { return c.opts[option] }

// Line is what was written after `trun`.
type Line struct {
	Call    *Call // one of trun's own commands; nil if it is a job
	Job     Call  // its options
	Rest    []string
	Bare    bool // `trun -- x`: x is neither a command of trun nor a task
	Help    bool
	Version bool
}

// Misuse is something trun does not understand (R-17).
type Misuse struct {
	Command *Command
	What    string
}

func (m *Misuse) Error() string { return m.What }

// Wrong is a use of a command that makes no sense.
func (c *Command) Wrong(f string, a ...any) *Misuse { return &Misuse{c, fmt.Sprintf(f, a...)} }

func (c *Command) title() string { return strings.TrimSpace("trun " + c.Name) }

// Read understands a command line, or says what is wrong with it. It does nothing else.
func Read(args []string) (l Line, err error) {
	l.Job = Call{Command: &Job, opts: map[string]string{}}
	i := 0
	for ; i < len(args) && strings.HasPrefix(args[i], "-") && !l.Bare; i++ {
		switch args[i] {
		case "--":
			l.Bare = true
		case "-h", "--help":
			l.Help = true
			return l, nil
		case "--version":
			l.Version, l.Rest = true, args[i+1:]
			return l, nil
		default:
			n, err := l.Job.take(args[i:])
			if err != nil {
				return l, err
			}
			i += n - 1
		}
	}
	l.Job.JSON, l.Rest = l.Job.Has("--json"), args[i:]
	if l.Bare || len(l.Rest) == 0 {
		return l, nil
	}
	if c := Find(l.Rest[0]); c != nil {
		l.Call, err = c.read(args[:i], l.Rest[1:])
	}
	return l, err
}

// take reads the option words starts with, and says how many of them it took.
func (c *Call) take(words []string) (n int, err error) {
	name, value, together := strings.Cut(words[0], "=")
	o := c.option(name)
	switch {
	case o == nil && c.Command == &Job:
		return 0, c.Wrong("unknown option: %s", name)
	case o == nil:
		return 0, c.Wrong("`%s` does not take %s", c.title(), name)
	case o.Value == "" && together:
		return 0, c.Wrong("%s takes no value", name)
	}
	if n = 1; o.Value != "" {
		if !together && len(words) > 1 {
			value, n, together = words[1], 2, true
		}
		if !together {
			return 0, c.Wrong("invalid value for %s: it needs %s", name, o.needs)
		}
		if o.valid != nil && !o.valid(value) {
			return 0, c.Wrong("invalid value for %s: it needs %s, not %q", name, o.needs, value)
		}
	}
	c.opts[name] = value
	return n, nil
}

// read understands what goes with a command, wherever its options are (R-17, R-22).
func (c *Command) read(before, after []string) (*Call, error) {
	r := &Call{Command: c, opts: map[string]string{}}
	if c.Internal {
		if r.Help = len(after) == 1 && asksForHelp(after); !r.Help {
			r.Args = after
		}
		return r, nil
	}
	words := append(append([]string{}, before...), after...)
	for i := 0; i < len(words); i++ {
		switch w := words[i]; {
		case w == "-h" || w == "--help":
			r.Help = true
			return r, nil
		case len(w) > 1 && w[0] == '-' && (w[1] < '0' || w[1] > '9'): // the trial of an environment has a negative number
			n, err := r.take(words[i:])
			if err != nil {
				if asksForHelp(words[i:]) {
					r.Help = true
					return r, nil
				}
				return r, err
			}
			i += n - 1
		default:
			r.Args = append(r.Args, w)
		}
	}
	r.JSON = r.Has("--json")
	switch {
	case len(r.Args) < c.Min:
		return r, c.Wrong("`%s` needs %s", c.title(), c.Args)
	case c.Max >= 0 && len(r.Args) > c.Max:
		return r, c.Wrong("`%s` does not take %q", c.title(), r.Args[c.Max])
	}
	return r, nil
}

func asksForHelp(words []string) bool {
	for _, w := range words {
		if w == "-h" || w == "--help" {
			return true
		}
	}
	return false
}
