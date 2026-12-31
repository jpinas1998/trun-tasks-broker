package cli

import (
	"cmp"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"trun/core/client"
	"trun/core/commands"
	"trun/core/daemon"
	"trun/core/history"
	"trun/core/outcome"
	"trun/core/plan"
	"trun/core/text"
)

func snapshot() (*daemon.State, error) {
	r, err := client.Ask(daemon.Msg{T: "status"})
	if err != nil {
		return nil, err
	}
	return r.All, nil
}

func status(c commands.Call) int {
	if c.Has("--here") {
		return here(c)
	}
	e, err := snapshot()
	if err != nil {
		return failure(err)
	}
	if c.JSON {
		return toJSON(e)
	}
	fmt.Print(paint(e, width()))
	return 0
}

// top is the live view (RF-75).
func top(c commands.Call) int {
	if !term.IsTerminal(int(os.Stdout.Fd())) {
		return wrong(c.Wrong("`trun top` needs a terminal; use `trun status`"))
	}
	end := make(chan os.Signal, 1)
	signal.Notify(end, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(end) // the menu goes on after it
	fmt.Print("\x1b[?1049h\x1b[?25l")
	defer fmt.Print("\x1b[?25h\x1b[?1049l")
	for {
		e, err := snapshot()
		t := ""
		if err != nil {
			t = "No connection with trund: " + err.Error() + "\n"
		} else {
			t = paint(e, width())
		}
		t += "\nCtrl-C to leave"
		fmt.Print("\x1b[H" + strings.ReplaceAll(t, "\n", "\x1b[K\r\n") + "\x1b[J")
		select {
		case <-end:
			return 0
		case <-time.After(time.Second):
		}
	}
}

func width() int {
	if w, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil && w > 0 {
		return w
	}
	return 160
}

var inARow = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ")

func trim(s string, n int) string {
	if s = strings.TrimRight(s, "\n"); s != "" { // a command with line breaks goes in a single row; a title starts with one
		s = s[:1] + inARow.Replace(s[1:])
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:max(1, n-1)]) + "…"
}

func bar(pct float64) string {
	n := int(pct/10 + 0.5)
	return strings.Repeat("█", n) + strings.Repeat("░", 10-n)
}

func paint(e *daemon.State, w int) string {
	var b strings.Builder
	line := func(f string, a ...any) { b.WriteString(trim(fmt.Sprintf(f, a...), w) + "\n") }
	for _, m := range e.Machines {
		if m.State == daemon.Down || m.State == daemon.OtherVersion {
			line("%s  %s", m.Name, stateText(m))
			continue
		}
		state := stateText(m)
		if state == "" {
			state = "online"
		}
		line("%s  %s CPU %3.0f %%  ·  cores %s of %d  ·  %s%s", m.Name, bar(m.CPU), m.CPU, m.Taken, m.Budget, state, viaNetwork(m))
		if m.Notice != "" {
			line("  ⚠ %s", m.Notice)
		}
		if m.NotTaking != "" {
			line("  ⚠ takes no jobs from others: %s", m.NotTaking)
		}
		for _, x := range m.Marks {
			if x.Only { // what belongs to a command is said on its job
				continue
			}
			line("  ⚠ takes no %s from %s: %s", cmp.Or(x.Runner, "jobs"), x.Project, x.Reason)
		}
	}
	for _, a := range e.Notices {
		line("⚠ %s %s", client.NoticeText(a), client.WhatToDo(a))
	}
	if e.Port != "" {
		line("⚠ The other machines cannot connect to this one: %s", e.Port)
	}
	if e.Config != "" {
		line("⚠ config.toml has an error and the previous settings still apply: %s", e.Config)
	}
	if e.Paused {
		line("⏸ The queue is paused: `trun resume` resumes it")
	}
	line("\nRUNNING")
	where := func(string) string { return "" }
	if len(e.Machines) > 1 {
		where = func(m string) string { return " · " + m }
	}
	for _, t := range e.Running {
		helper := ""
		if h := t.Help; h != nil && h.End.IsZero() {
			helper = helped(h.Machine, h.Cores)
		}
		line("  #%-5d %-8s %s%s · %s%s · %s · %s · %s", t.ID, text.Duration(time.Since(t.StartedAt)), who(t), where(t.Machine),
			coresOf(t.CoresGranted, t.Taken), helper, t.OSLimit, t.Origin, t.CmdOriginal)
	}
	guests := ofOthers(e)
	for _, c := range guests {
		line("  %s %-8s %s · %s@%s · %s · %s%s · %s", c.id, text.Duration(time.Since(c.StartedAt)), c.Runner, c.Repo, c.Worktree, c.en,
			coresOf(c.Cores, c.Takes), c.helper, c.CommandLine)
	}
	if len(e.Running)+len(guests) == 0 {
		line("  Nothing running")
	}
	line("\nQUEUED")
	for _, t := range e.Queue {
		line("  %d. #%-4d %-8s %s", t.Position, t.ID, text.Duration(time.Since(t.QueuedAt)), who(t.Job))
		if r := t.Reason; r != "" { // apart: at its end is what they share, and it is not cut off
			if i := strings.LastIndex(r, ": "); i > 0 && len([]rune(r))+7 > w {
				line("       %s", r[:i+1])
				r = "  " + r[i+2:]
			}
			line("       %s", r)
		}
	}
	if len(e.Queue) == 0 {
		line("  Nothing queued")
	}
	if len(e.Recent) > 0 {
		line("\nRECENT")
		for _, t := range e.Recent {
			code := "—"
			if t.ExitCode != nil {
				code = strconv.Itoa(*t.ExitCode)
			}
			d := "—"
			if !t.StartedAt.IsZero() {
				d = text.Duration(t.End.Sub(t.StartedAt))
			}
			on := t.Machine
			if t.Help != nil {
				on += " and " + t.Help.Machine
			}
			line("  #%-5d %-8s %s%s · %s, exit %s%s", t.ID, d, who(t), where(on), text.State(t.State), code, recount(t))
		}
	}
	return b.String()
}

// helped says that a second machine runs some files of a job (0015, R-18).
func helped(machine string, cores int) string {
	return fmt.Sprintf(", and %s on %s", text.Plural(cores, "core", "cores"), machine)
}

// ofOthers are the running jobs that were not launched from here, wherever they run. One that two
// machines share is a single one.
func ofOthers(e *daemon.State) (r []guest) {
	self := ""
	for _, m := range e.Machines {
		if m.Self {
			self = m.Key
		}
	}
	helpers := map[string]string{}
	for _, m := range e.Machines {
		if m.State == daemon.Down {
			continue
		}
		for _, c := range m.RunningJobs {
			if id := fmt.Sprintf("%s/%d", c.Since, c.ID); c.Helps {
				helpers[id] = helped(m.Name, c.Cores)
			} else if c.Origin != self {
				r = append(r, guest{RunningJob: c, id: id, en: m.Name})
			}
		}
	}
	for i := range r {
		r[i].helper = helpers[r[i].id]
	}
	return r
}

type guest struct {
	daemon.RunningJob
	id, en string // with the id it can be cancelled from here
	helper string
}

// viaNetwork says how another machine is being talked to (0002, R-24).
func viaNetwork(m daemon.MachineState) string {
	if m.Network == "" {
		return ""
	}
	return fmt.Sprintf("  ·  %s, %d ms", m.Network, max(1, int(m.MS+0.5)))
}

// coresOf is what a job was granted and, if it is less, what it is expected to use (0009, R-8).
func coresOf(granted int, takes plan.Tenths) string {
	s := text.Plural(granted, "core", "cores")
	if takes > 0 && takes < plan.Cores(granted) {
		s += ", about " + takes.String()
	}
	return s
}

func who(t history.Job) string {
	return fmt.Sprintf("%s · %s@%s", t.Runner, t.Repo, t.Worktree)
}

func recount(t history.Job) string {
	if t.Tests == nil {
		return ""
	}
	return " · " + recounted(t.Tests)
}

func recounted(t *outcome.Digest) string { return fmt.Sprintf("%d passed, %d failed", t.OK, t.Failed) }
