package cli

import (
	"cmp"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"trun/internal/client"
	"trun/internal/commands"
	"trun/internal/config"
	"trun/internal/daemon"
	"trun/internal/history"
	"trun/internal/outcome"
	"trun/internal/repo"
	"trun/internal/text"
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
		return wrong(c.Wrong("this folder does not belong to any project: it has neither git nor a .trun.toml"))
	}
	r, err := client.Ask(daemon.Msg{T: "status", Project: k.ID()})
	if err != nil {
		return failure(err)
	}
	p := ofProject(r.All, k.ID())
	if c.JSON {
		return toJSON(p)
	}
	fmt.Print(p.text(len(r.All.Machines) > 1, time.Now()))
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
				Cores: orNull(l.Cores), Position: orNull(l.Position), Reason: orNull(l.Reason), QueuedAt: l.QueuedAt, StartedAt: orNull(l.StartedAt)}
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
			p.Recent = append(p.Recent, projectJob{ID: strconv.Itoa(t.ID), From: self.Name, Machine: orNull(ranOn(t, names, self)), Worktree: t.Worktree, Runner: t.Runner,
				Command: t.CmdOriginal, State: t.State, Cores: orNull(t.CoresGranted), QueuedAt: t.QueuedAt, StartedAt: orNull(t.StartedAt), EndedAt: orNull(t.End), ExitCode: t.ExitCode, Tests: t.Tests})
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

func (p projectJobs) text(several bool, now time.Time) string {
	var b strings.Builder
	w := width()
	line := func(f string, a ...any) { b.WriteString(trim(fmt.Sprintf(f, a...), w) + "\n") }
	where := func(j projectJob) string {
		if !several || j.Machine == nil {
			return ""
		}
		return " · on " + *j.Machine
	}
	line("%s", p.Project)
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
		}
		line("  %-6s %-8s %s · %s%s%s%s · %s", j.ID, text.Duration(now.Sub(since)), j.Runner, j.Worktree, where(j), state, cores, j.Command)
	}
	if len(p.Running) == 0 {
		line("  Nothing running")
	}
	line("\nQUEUED")
	for _, j := range p.Queue {
		reason := ""
		if j.Reason != nil {
			reason = " · " + *j.Reason
		}
		line("  %-6s %-8s %s · %s%s · %s", j.ID, text.Duration(now.Sub(j.QueuedAt)), j.Runner, j.Worktree, reason, j.Command)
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
		line("  %-6s %-8s %s · %s%s · %s, exit %s%s · %s", j.ID, lasted, j.Runner, j.Worktree, where(j), text.State(j.State), code, tests, j.Command)
	}
	if len(p.Recent) == 0 {
		line("  Nothing yet")
	}
	if len(p.Unseen) > 0 {
		line("\n%s %s not answer: what was launched there is not known.", enumerate(p.Unseen), map[bool]string{true: "do", false: "does"}[len(p.Unseen) > 1])
	}
	return b.String()
}
