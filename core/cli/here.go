package cli

import (
	"cmp"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"trun/core/client"
	"trun/core/commands"
	"trun/core/config"
	"trun/core/daemon"
	"trun/core/history"
	"trun/core/outcome"
	"trun/core/repo"
	"trun/core/text"
)

// projectJobs is `trun status --here --json` (0013, R-20).
type projectJobs struct {
	Project string       `json:"project"`
	Running []projectJob `json:"running"`
	Queue   []projectJob `json:"queue"`
	Recent  []projectJob `json:"recent"`
	Unseen  []string     `json:"unseen"` // machines that do not answer: it is not known what they have launched
}

// projectJob says the same of a job wherever it is. What does not apply is null.
type projectJob struct {
	ID        string          `json:"id"` // what `trun cancel` takes
	From      string          `json:"from"`
	Machine   *string         `json:"machine"`
	Worktree  string          `json:"worktree"`
	Runner    string          `json:"runner"`
	Command   string          `json:"command"`
	State     string          `json:"state"`
	Cores     *int            `json:"cores"`
	Helper    *string         `json:"helper"` // another machine that runs some of its files, or that ran them
	With      *int            `json:"helper_cores"`
	Position  *int            `json:"position"`
	Reason    *string         `json:"reason"`
	QueuedAt  time.Time       `json:"queued_at"`
	StartedAt *time.Time      `json:"started_at"`
	EndedAt   *time.Time      `json:"ended_at"`
	ExitCode  *int            `json:"exit_code"`
	Tests     *outcome.Digest `json:"tests"`
}

// here is `trun status --here`: only the jobs of the project of this folder.
func here(c commands.Call) int {
	cwd, _ := os.Getwd()
	g, _ := config.Load()
	k, err := repo.Load(cwd, g)
	if err != nil {
		return failure(err)
	}
	if k.Loose() {
		return wrong(c.Wrong("this folder does not belong to any project: it has neither git nor a .trun.toml. Go to the folder of one, or use `trun status` for all of them"))
	}
	r, err := client.Ask(daemon.Msg{T: "status", Project: k.ID()})
	if err != nil {
		return failure(err)
	}
	p := ofProject(r.All, k.ID())
	if c.JSON {
		return toJSON(p)
	}
	fmt.Print(p.text(len(r.All.Machines) > 1, r.All.Paused, time.Now()))
	return 0
}

// orNull is nil if there is nothing to say.
func orNull[T comparable](v T) *T {
	var zero T
	if v == zero {
		return nil
	}
	return &v
}

func ofProject(e *daemon.State, id string) projectJobs {
	p := projectJobs{Project: id, Running: []projectJob{}, Queue: []projectJob{}, Recent: []projectJob{}, Unseen: []string{}}
	names, self := map[string]string{}, daemon.MachineState{}
	for _, m := range e.Machines {
		if names[m.Key] = m.Name; m.Self {
			self = m
		}
	}
	for _, m := range e.Machines {
		if m.State == daemon.Down {
			p.Unseen = append(p.Unseen, m.Name)
			continue
		}
		for _, l := range m.LaunchedJobs {
			if l.Project != id || l.Loose {
				continue
			}
			j := projectJob{ID: strconv.Itoa(l.ID), From: m.Name, Machine: orNull(names[l.Peer]), Worktree: l.Worktree, Runner: l.Runner, Command: l.CommandLine, State: l.State,
				Cores: orNull(l.Cores), Helper: orNull(names[l.Helper]), With: orNull(l.HelperCores), Position: orNull(l.Position), Reason: orNull(l.Reason), QueuedAt: l.QueuedAt, StartedAt: orNull(l.StartedAt)}
			if !m.Self {
				j.ID = m.Name + "/" + j.ID
			}
			if l.State == "queued" {
				p.Queue = append(p.Queue, j)
			} else {
				p.Running = append(p.Running, j)
			}
		}
	}
	for _, js := range [][]projectJob{p.Running, p.Queue} {
		slices.SortStableFunc(js, func(a, b projectJob) int { return a.QueuedAt.Compare(b.QueuedAt) })
	}
	for _, t := range e.Recent {
		if t.Project == id && !t.Loose { // a trund that has not been restarted yet gives those of all of them
			helper, with := "", 0
			if t.Help != nil {
				helper, with = cmp.Or(names[t.Help.Key], t.Help.Machine), t.Help.Cores
			}
			p.Recent = append(p.Recent, projectJob{ID: strconv.Itoa(t.ID), From: self.Name, Machine: orNull(ranOn(t, names, self)), Worktree: t.Worktree, Runner: t.Runner,
				Command: t.CmdOriginal, State: t.State, Cores: orNull(t.CoresGranted), Helper: orNull(helper), With: orNull(with), QueuedAt: t.QueuedAt, StartedAt: orNull(t.StartedAt), EndedAt: orNull(t.End), ExitCode: t.ExitCode, Tests: t.Tests})
		}
	}
	return p
}

// ranOn is the name the machine that ran it has now; empty if it never started.
func ranOn(t history.Job, names map[string]string, self daemon.MachineState) string {
	if t.StartedAt.IsZero() {
		return ""
	}
	return cmp.Or(names[t.Key], t.Machine, self.Name)
}

func (p projectJobs) text(several, paused bool, now time.Time) string {
	var b strings.Builder
	w := width()
	line := func(f string, a ...any) { b.WriteString(trim(fmt.Sprintf(f, a...), w) + "\n") }
	where := func(j projectJob) string {
		if !several || j.Machine == nil {
			return ""
		}
		if j.Helper != nil && j.EndedAt != nil {
			return " · on " + *j.Machine + " and " + *j.Helper
		}
		return " · on " + *j.Machine
	}
	id := func(j projectJob) string { // as in the reasons and in `trun status`
		if strings.Contains(j.ID, "/") {
			return j.ID
		}
		return "#" + j.ID
	}
	order := func(j projectJob) string { return strings.Join(strings.Fields(j.Command), " ") }
	line("%s", p.Project)
	if paused {
		line("⏸ The queue is paused: nothing new starts until `trun resume`")
	}
	line("\nRUNNING")
	for _, j := range p.Running {
		since := j.QueuedAt
		if j.StartedAt != nil {
			since = *j.StartedAt
		}
		state := ""
		if j.State != "running" {
			state = " · " + text.State(j.State)
		}
		cores := ""
		if j.Cores != nil {
			cores = " · " + text.Plural(*j.Cores, "core", "cores")
			if j.Helper != nil && j.With != nil {
				cores += helped(*j.Helper, *j.With)
			}
		}
		line("  %-6s %-8s %s · %s%s%s%s · %s", id(j), text.Duration(now.Sub(since)), j.Runner, j.Worktree, where(j), state, cores, order(j))
	}
	if len(p.Running) == 0 {
		line("  Nothing running")
	}
	line("\nQUEUED")
	for _, j := range p.Queue {
		place := ""
		if j.Position != nil {
			place = fmt.Sprintf(" · position %d", *j.Position)
		}
		line("  %-6s %-8s %s · %s%s · %s", id(j), text.Duration(now.Sub(j.QueuedAt)), j.Runner, j.Worktree, place, order(j))
		if j.Reason != nil {
			b.WriteString("         " + *j.Reason + "\n") // whole: it is what one comes here for
		}
	}
	if len(p.Queue) == 0 {
		line("  Nothing queued")
	}
	line("\nRECENT%s", map[bool]string{true: ", of those launched on this machine"}[several])
	for _, j := range p.Recent {
		lasted, code, tests := "—", "—", ""
		if j.StartedAt != nil && j.EndedAt != nil {
			lasted = text.Duration(j.EndedAt.Sub(*j.StartedAt))
		}
		if j.ExitCode != nil {
			code = strconv.Itoa(*j.ExitCode)
		}
		if j.Tests != nil {
			tests = " · " + recounted(j.Tests)
		}
		line("  %-6s %-8s %s · %s%s · %s, exit %s%s · %s", id(j), lasted, j.Runner, j.Worktree, where(j), text.State(j.State), code, tests, order(j))
	}
	if len(p.Recent) == 0 {
		line("  Nothing yet")
	}
	if len(p.Unseen) > 0 {
		line("\n%s %s not answer: what was launched there is not known.", enumerate(p.Unseen), map[bool]string{true: "do", false: "does"}[len(p.Unseen) > 1])
	}
	return b.String()
}
