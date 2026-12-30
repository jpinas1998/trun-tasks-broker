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
		line("  #%-5d %-8s %s%s · %s · %s · %s · %s", t.ID, text.Duration(time.Since(t.StartedAt)), who(t), where(t.Machine),
			coresOf(t.CoresGranted, t.Taken), t.OSLimit, t.Origin, t.CmdOriginal)
	}
	guests := ofOthers(e)
	for _, c := range guests {
		line("  %s %-8s %s · %s@%s · %s · %s · %s", c.id, text.Duration(time.Since(c.StartedAt)), c.Runner, c.Repo, c.Worktree, c.en,
			coresOf(c.Cores, c.Takes), c.CommandLine)
	}
	if len(e.Running)+len(guests) == 0 {
		line("  Nothing running")
	}
	line("\nQUEUED")
	for _, t := range e.Queue {
		line("  %d. #%-4d %-8s %s · %s", t.Position, t.ID, text.Duration(time.Since(t.QueuedAt)), who(t.Job), t.Reason)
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
			line("  #%-5d %-8s %s%s · %s, exit %s%s", t.ID, d, who(t), where(t.Machine), text.State(t.State), code, recount(t))
		}
	}
	return b.String()
}

// ofOthers are the running jobs that were not launched from here, wherever they run.
func ofOthers(e *daemon.State) (r []guest) {
	self := ""
	for _, m := range e.Machines {
		if m.Self {
			self = m.Key
		}
	}
	for _, m := range e.Machines {
		if m.State == daemon.Down {
			continue
		}
		for _, c := range m.RunningJobs {
			if c.Origin != self {
				r = append(r, guest{c, fmt.Sprintf("%s/%d", c.Since, c.ID), m.Name})
			}
		}
	}
	return r
}

type guest struct {
	daemon.RunningJob
	id, en string // with the id it can be cancelled from here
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
