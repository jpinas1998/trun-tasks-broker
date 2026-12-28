package cli

import (
	"cmp"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"trun/internal/cliente"
	"trun/internal/daemon"
	"trun/internal/historial"
	"trun/internal/red"
	"trun/internal/texto"
)

func snapshot() (*daemon.State, error) {
	r, err := client.Ask(daemon.Msg{T: "status"})
	if err != nil {
		return nil, err
	}
	return r.All, nil
}

func status(a []string, js bool) int {
	e, err := snapshot()
	if err != nil {
		return failure(err)
	}
	if js || slices.Contains(a, "--json") {
		return toJSON(e)
	}
	fmt.Print(paint(e, width()))
	return 0
}

// top is the live view (RF-75).
func top([]string, bool) int {
	if !term.IsTerminal(int(os.Stdout.Fd())) {
		return usage("`trun top` needs a terminal; use `trun status`")
	}
	end := make(chan os.Signal, 1)
	signal.Notify(end, os.Interrupt, syscall.SIGTERM)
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

func trim(s string, n int) string {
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
		line("%s  %s CPU %3.0f %%  ·  cores %d of %d  ·  %s%s", m.Name, bar(m.CPU), m.CPU, m.InUse, m.Budget, state, viaNetwork(m))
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
			text.Plural(t.CoresGranted, "core", "cores"), t.OSLimit, t.Origin, t.CmdOriginal)
	}
	guests := ofOthers(e)
	for _, c := range guests {
		line("  %s %-8s %s · %s@%s · %s · %s · %s", c.id, text.Duration(time.Since(c.StartedAt)), c.Runner, c.Repo, c.Worktree, c.en,
			text.Plural(c.Cores, "core", "cores"), c.CommandLine)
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
	yo := ""
	for _, m := range e.Machines {
		if m.Yo {
			yo = m.Key
		}
	}
	for _, m := range e.Machines {
		if m.State == daemon.Down {
			continue
		}
		for _, c := range m.RunningJobs {
			if c.Origin != yo {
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
	return fmt.Sprintf("  ·  %s, %d ms", network.Label(m.Network), max(1, int(m.MS+0.5)))
}

func who(t history.Job) string {
	return fmt.Sprintf("%s · %s@%s", t.Runner, t.Repo, t.Worktree)
}

func recount(t history.Job) string {
	if t.Tests == nil {
		return ""
	}
	return fmt.Sprintf(" · %s, %s", text.Plural(t.Tests.OK, "passed", "passed"), text.Plural(t.Tests.Failed, "failed", "failed"))
}

func stats(a []string, js bool) int {
	days := 7
	for i := range a {
		if a[i] == "--days" && i+1 < len(a) {
			n, err := strconv.Atoi(a[i+1])
			if err != nil || n < 1 {
				return usage("invalid value for --days")
			}
			days = n
		}
	}
	r, err := client.Ask(daemon.Msg{T: "stats", Days: days})
	if err != nil {
		return failure(err)
	}
	if js || slices.Contains(a, "--json") {
		return toJSON(r.Rows)
	}
	if len(r.Rows) == 0 {
		fmt.Printf("No jobs in the last %s.\n", text.Plural(days, "day", "days"))
		return 0
	}
	fmt.Printf("Last %s, from most to least CPU\n\n", text.Plural(days, "day", "days"))
	fmt.Printf("%-24s %-12s %6s %9s %9s %9s %8s %9s\n", "REPO", "RUNNER", "RUNS", "MEAN", "MAX", "WAIT", "FAILURES", "CPU HOURS")
	s := func(f float64) string { return text.Duration(time.Duration(f * float64(time.Second))) }
	for _, f := range r.Rows {
		fmt.Printf("%-24s %-12s %6d %9s %9s %9s %6.0f %% %9s\n", trim(f.Repo, 24), trim(f.Runner, 12), f.Runs,
			s(f.MeanS), s(f.MaxS), s(f.WaitS), f.FailuresPct, text.Decimal(f.ReservedHours))
	}
	return 0
}
