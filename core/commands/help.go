package commands

import (
	"fmt"
	"strings"
)

const (
	column = 25 // where the explanations start
	wide   = 100
)

// Usage is the line that says how it is written.
func (c *Command) Usage() string {
	s := c.title()
	if c.Name == "" {
		return s + " [options] " + c.Args
	}
	if c.Args != "" {
		s += " " + c.Args
	}
	for _, o := range c.Options {
		s += " [" + o.title() + "]"
	}
	return s
}

func (o Option) title() string { return strings.TrimSpace(o.Name + " " + o.Value) }

// entry puts what something is next to its name, or under it if it does not fit.
func entry(b *strings.Builder, name, what string, column int) {
	name = "  " + name
	if len([]rune(name)) > column-2 {
		b.WriteString(name + "\n")
		name = ""
	}
	for i, l := range wrap(what, wide-column) {
		if i > 0 {
			name = ""
		}
		fmt.Fprintf(b, "%-*s%s\n", column, name, l)
	}
}

func wrap(s string, wide int) (ls []string) {
	l := ""
	for _, w := range strings.Fields(s) {
		if l != "" && len([]rune(l+" "+w)) > wide {
			ls, l = append(ls, l), ""
		}
		l = strings.TrimSpace(l + " " + w)
	}
	return append(ls, l)
}

// widest is the column that suits all the names of a list.
func widest(os []Option) (n int) {
	for _, o := range os {
		n = max(n, len(o.title())+4)
	}
	return n
}

func paragraph(b *strings.Builder, s string) {
	if s != "" {
		b.WriteString("\n" + strings.Join(wrap(s, wide), "\n") + "\n")
	}
}

func upper(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

// Text is the help of one command (R-15).
func (c *Command) Text() string {
	var b strings.Builder
	if c.Internal {
		return fmt.Sprintf("`%s` is internal: %s.\n", c.title(), c.What)
	}
	b.WriteString(strings.Join(wrap(upper(c.What)+".", wide), "\n") + "\n\nUsage:\n  " + c.Usage() + "\n")
	if len(c.Options) > 0 {
		b.WriteString("\nOptions:\n")
		for _, o := range c.Options {
			entry(&b, o.title(), o.Help, widest(c.Options))
		}
	}
	paragraph(&b, c.More)
	if c.Person != "" {
		paragraph(&b, "Only a person can "+c.Person+".")
	}
	b.WriteString("\nExample:\n")
	for _, e := range c.Examples {
		b.WriteString("  " + e + "\n")
	}
	return b.String()
}

// General is `trun --help`.
func General() string {
	var b strings.Builder
	b.WriteString("trun runs heavy jobs when there is free CPU.\n\nUsage:\n")
	entry(&b, Job.Usage(), "runs a command", 45)
	entry(&b, "trun [options] <task> [args] [-- flags]", "runs a task from .trun.toml", 45)
	b.WriteString("\nOptions:\n")
	for _, o := range Job.Options {
		entry(&b, o.title(), o.Help, 19)
	}
	for _, g := range groups {
		b.WriteString("\n" + g + ":\n")
		for _, c := range All {
			if c.Group == g && !c.Internal {
				what := c.What
				if c.Person != "" {
					what += " (only a person)"
				}
				entry(&b, c.Usage(), what, column)
			}
		}
	}
	entry(&b, "trun <command> --help", "the same as `trun help <command>`", column)
	b.WriteString("\nExit codes, besides the command's own (128+N if signal N killed it):\n")
	for _, x := range Exits {
		entry(&b, fmt.Sprint(x.Code), x.Means, 8)
	}
	b.WriteString("\nIf you are an agent, `trun help agents` is your guide.\n")
	return b.String()
}

// Guide is `trun help agents` (R-18): what the instructions in CLAUDE.md do not say, because they are
// read in every session.
func Guide() string {
	var b strings.Builder
	b.WriteString(`Guide for agents

Launching
  Put ` + "`trun`" + ` in front of each heavy command: tests, builds, type checks and long scripts.

    trun pytest -n auto
    trun npm test
    trun DEBUG=1 npx vitest run src/api

  The output and the exit code are the command's. What trun says goes to stderr, after [trun].
  It may have to queue: give it the longest timeout you can, or launch it in the background.
  In a script, put ` + "`trun`" + ` before each heavy command, not before the whole script.
  Not for development servers or watch modes.

Which machine
  trun chooses it. Do not add --local or --host. If a job needs something that is already on this
  machine, such as a running server or its database, say what:

    trun --local --reason "uses the server running on localhost:3000" npx playwright test

  A server, a port, a browser or a temporary folder that the command itself opens or creates is no
  reason for --local: it opens it wherever it runs, and trun learns its ports so that two do not
  clash. The git history does not travel with the code. The commands that trun does not know stay
  on this machine anyway, but a test that reads the history needs --local.

  --host is only to try something on one machine, and --alone, to check a failure that may come from
  another job of the same project running at the same time. --dry-run says what it would do.
  --no-rewrite is only if changing the number of workers alters what you are testing.

What waits for what
  On one machine the jobs of a project run at once and only wait for cores, unless trun knows that
  they share something: the database, the browser, a device, the dependencies, a port or what they
  write in their folder. It does not look inside a Makefile or a shell script. If one of those uses
  the database of the project, say it in .trun.toml, by its program:

    [uses]
    make = ["database"]

  Every ` + "`make`" + ` of the project then waits for the others and for the tests that use it, and what
  trun learnt of their ports no longer counts.

How it ended
  The line [trun] ■ sums up the result, with each failure and its file and line. The exit code is
  the command's, or 128+N if signal N killed it. A 143 with "cancelled" in that line is somebody
  who cancelled it: do not launch it again without asking. A 2 with that line is the command's too,
  as when make fails. The rest are trun's own:

`)
	for _, x := range Exits {
		entry(&b, fmt.Sprint(x.Code), upper(x.Means)+". "+upper(x.Do)+".", 8)
	}
	b.WriteString(`
Your jobs
    trun status --here          what this project has running and queued, and why it waits
    trun status --here --json   the same in JSON; "id" is what trun cancel takes
    trun cancel 12              cancels job 12, or mini/12 if it was launched on another machine
    trun logs 12                its output, if it was launched here; with -f, until it ends

If something fails only on the other machine
  The first time a test, a build or a check fails there, trun repeats it here on its own, and that
  result counts; a script is not repeated. Do not use --local to avoid it. ` + "`trun recipe`" + ` says what
  that machine lacks and the line that fixes it, and ` + "`trun recipe prepare`" + ` tries it now.

What belongs to a person
  Linking, unlinking and updating machines, opening the panel and deleting copies: if one of those
  is needed, ask the person. Pausing or resuming the queue, moving a job to the front and changing
  the settings, the order or which machines are used affect all their work: only if they ask.
  trun's instructions are only added to their CLAUDE.md with their permission: ask them, and then
  ` + "`trun setup --instructions`" + `.

` + "`trun --help`" + ` lists all the commands, and ` + "`trun help logs`" + ` or ` + "`trun logs --help`" + ` explains one.
`)
	return b.String()
}
