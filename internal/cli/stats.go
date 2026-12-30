package cli

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"trun/internal/client"
	"trun/internal/daemon"
	"trun/internal/history"
	"trun/internal/plan"
	"trun/internal/text"
)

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
	js = js || slices.Contains(a, "--json")
	only := slices.Contains(a, "--summary")
	r, err := client.Ask(daemon.Msg{T: "stats", Days: days, SumUp: only || !js})
	if err != nil {
		return failure(err)
	}
	switch {
	case only && r.Summary == nil: // the trund that is running is from an earlier version
		return failure(fmt.Errorf("trund is from an earlier version and has no summary: restart it with `trun setup`"))
	case js && only:
		return toJSON(r.Summary)
	case js:
		return toJSON(r.Rows)
	}
	if r.Summary != nil {
		fmt.Print(summary(r.Summary))
	}
	if only {
		return 0
	}
	if r.Summary != nil {
		fmt.Println()
	}
	if len(r.Rows) == 0 {
		fmt.Printf("No jobs in the last %s.\n", text.Plural(days, "day", "days"))
		return 0
	}
	fmt.Printf("By project, last %s, from most to least cores reserved\n\n", text.Plural(days, "day", "days"))
	fmt.Print(table(r.Rows))
	return 0
}

const (
	rowTitle = "%-24s %-12s %5s %9s %9s %9s %9s %8s %9s %9s %8s\n"
	noFigure = "–"
)

func table(rows []history.Row) string {
	b := &strings.Builder{}
	fmt.Fprintf(b, rowTitle, "REPO", "RUNNER", "RUNS", "MEAN", "MAX", "WAIT", "WAIT 95 %", "FAILURES", "RESERVED", "CPU USED", "MEMORY")
	for _, f := range rows {
		used, ram := noFigure, noFigure
		if f.UsedHours != nil {
			used = text.Decimal(*f.UsedHours) + " h"
		}
		if f.MaxRAMMB > 0 {
			ram = memory(f.MaxRAMMB)
		}
		fmt.Fprintf(b, rowTitle, trim(f.Repo, 24), trim(f.Runner, 12), strconv.Itoa(f.Runs), seconds(f.MeanS), seconds(f.MaxS),
			seconds(f.WaitP50S), seconds(f.WaitP95S), fmt.Sprintf("%.0f %%", f.FailuresPct), text.Decimal(f.ReservedHours)+" h", used, ram)
	}
	b.WriteString("\nMEAN and MAX are how long they ran, and WAIT is the median. RESERVED is the cores\nthey took from the budget by time: what they were expected to use, which may be less\nthan CPU USED, or all they were granted if it was not known.\nCPU USED adds up the runs that were measured; – is that none was.\n")
	return b.String()
}

func seconds(f float64) string { return text.Duration(time.Duration(f * float64(time.Second))) }

func memory(mb int64) string {
	if mb < 1024 {
		return fmt.Sprintf("%d MB", mb)
	}
	return text.Decimal(float64(mb)/1024) + " GB"
}

// causes in the words of a person.
var causes = map[plan.Cause]string{
	plan.CauseResource: "another job uses the same",
	plan.CauseFolder:   "another job uses its folder",
	plan.CauseCores:    "not enough free cores",
	plan.CauseCPU:      "the CPU is busy",
	plan.CauseMemory:   "little memory is left",
	plan.CausePause:    "the pause between two jobs",
	plan.CauseTurn:     "another one goes ahead",
	plan.CauseTrial:    "another machine was preparing its environment",
	plan.CauseReply:    "another machine had not answered",
	plan.CauseMachine:  "no machine that can run it takes jobs",
	plan.CauseStopped:  "the queue was stopped",
}

// repeats is why a job ended up on another machine than the one it was given to.
var repeats = map[string]string{
	history.WorseThere:  "it comes out worse there",
	history.NotLoaded:   "it does not load there",
	history.LackedThere: "something is missing there",
	history.CopyFailed:  "the copy failed",
	history.CutOff:      "the connection was cut off",
	history.Matched:     "checked, and it matched",
	history.SameFailure: "it fails the same here",
	history.NotKnown:    "it is not known",
}

// together is how a job in doubt after running next to another one of its project ended up.
var together = map[string]string{
	history.Clash:       "clashed: repeated alone, it goes better",
	history.Flaky:       "go better alone, with no sign of a clash",
	history.SameAlone:   "come out the same alone",
	history.CodeChanged: "say nothing, because the code changed meanwhile",
	history.Unchecked:   "left unchecked",
}

// say uses the words of a person if there are any: another machine may be ahead of this one.
func say[K ~string](m map[K]string, k K) string { return cmp.Or(m[k], string(k)) }

const most = 5 // causes and reasons that are shown

func summary(s *history.Summary) string {
	b := &strings.Builder{}
	line := func(title, f string, v ...any) { fmt.Fprintf(b, "  %-10s "+f+"\n", append([]any{title}, v...)...) }
	names := map[string]string{}
	for _, m := range s.Machines {
		names[m.Key] = m.Name
	}
	before := func(f func(*history.Period) string) string {
		if s.Before == nil {
			return ""
		}
		return "  (before: " + f(s.Before) + ")"
	}
	fmt.Fprintf(b, "How the split is going, last %s\n\n", text.Plural(s.Days, "day", "days"))
	if s.Days == history.MeasuredDays {
		b.WriteString("  What is measured is kept for no longer than that.\n\n")
	}
	if s.MeasuredSince.IsZero() {
		b.WriteString("  Nothing has been measured yet: it starts with the next job.\n")
		return b.String()
	}
	n := &s.Now
	jobs := func(p *history.Period) string {
		return fmt.Sprintf("%d, %d left without starting", p.Jobs, p.Left)
	}
	queued := ""
	if n.Queued > 0 {
		queued = fmt.Sprintf(", %d in the queue now", n.Queued)
	}
	line("Jobs", "%s%s%s", jobs(n), queued, before(jobs))
	wait := func(p *history.Period) string {
		return fmt.Sprintf("median %s · 95 %% within %s · worst %s", seconds(p.WaitP50S), seconds(p.WaitP95S), seconds(p.WaitMaxS))
	}
	line("Wait", "%s%s", wait(n), before(wait))
	blame := func(c history.Share) string {
		if c.ID == 0 {
			return ""
		}
		return fmt.Sprintf(" · above all %s, #%d of %s", cmp.Or(c.Project, "a job with no project"), c.ID, cmp.Or(names[c.From], "a machine that is no longer linked"))
	}
	list := func(cs, was []history.Share, words func(history.Share) string) {
		for i, c := range cs {
			if i == most {
				fmt.Fprintf(b, "  %-10s   and %d more\n", "", len(cs)-most)
				break
			}
			fmt.Fprintf(b, "  %-10s   %9s  %s, %s%s\n", "", seconds(c.S), words(c), text.Plural(c.Jobs, "job", "jobs"), blame(c)+before(func(*history.Period) string {
				i := slices.IndexFunc(was, func(o history.Share) bool { return o.Cause == c.Cause && o.Reason == c.Reason })
				if i < 0 {
					return seconds(0)
				}
				return seconds(was[i].S)
			}))
		}
	}
	was := &history.Period{}
	if s.Before != nil {
		was = s.Before
	}
	list(n.Causes, was.Causes, func(c history.Share) string { return say(causes, c.Cause) })
	line("With room", "%s waiting while some machine had free cores%s", seconds(n.WithRoomS), before(func(p *history.Period) string { return seconds(p.WithRoomS) }))
	list(n.WithRoom, was.WithRoom, func(c history.Share) string { return c.Reason })
	away := func(p *history.Period) string {
		return fmt.Sprintf("%d to another machine, %d of them had to be launched again", p.Away, p.Repeated)
	}
	line("Sent", "%s%s", away(n), before(away))
	for _, c := range n.RepeatedFor {
		fmt.Fprintf(b, "  %-10s   %9d  %s\n", "", c.N, say(repeats, c.What))
	}
	doubt := func(p *history.Period) (n int) {
		for _, c := range p.Alone {
			n += c.N
		}
		return n
	}
	if doubt(n)+doubt(was) > 0 {
		line("In doubt", "%d for having run next to another one of their project%s", doubt(n), before(func(p *history.Period) string { return strconv.Itoa(doubt(p)) }))
	}
	for _, c := range n.Alone {
		fmt.Fprintf(b, "  %-10s   %9d  %s (%.1f %% of the jobs)\n", "", c.N, say(together, c.What), 100*float64(c.N)/float64(max(1, n.Jobs)))
	}
	line("--local", "%d%s", n.Local, before(func(p *history.Period) string { return strconv.Itoa(p.Local) }))
	for _, c := range n.LocalReasons {
		fmt.Fprintf(b, "  %-10s   %9d  %s\n", "", c.N, cmp.Or(c.What, "no reason given"))
	}
	late := slices.ContainsFunc(s.Machines, func(m history.MachineUse) bool { return len(m.MissingDays) > 0 })
	for i, m := range s.Machines {
		title := ""
		if i == 0 {
			title = "Machines"
		}
		if m.NotMeasured {
			line(title, "%s: not measured", m.Name)
			continue
		}
		pct := ""
		if m.BeforePct != nil && (s.Before != nil || late) { // if one is late, the others are compared all the same
			pct = fmt.Sprintf("  (before: %.0f %%)", *m.BeforePct)
		}
		line(title, "%s: %.0f %% of its cores reserved in the %s it was on%s", m.Name, m.UsedPct, seconds(m.OnH*3600), pct)
		if len(m.MissingDays) > 0 {
			line("", "  its data of %s has not arrived", strings.Join(m.MissingDays, ", "))
		}
		if d, err := time.Parse(history.Day, m.ReservedSince); err == nil {
			line("", "  since %s, what its jobs were expected to use; before, all they were granted: it is not compared", d.Format("2 Jan 2006"))
		}
	}
	switch {
	case s.Before != nil:
	case late:
		b.WriteString("\n  It is not compared with the days before: some data has not arrived.\n")
	case 2*s.Days > history.MeasuredDays:
		fmt.Fprintf(b, "\n  It is not compared with the days before: measures are kept for %d days, so at most %d are compared.\n", history.MeasuredDays, history.MeasuredDays/2)
	default:
		fmt.Fprintf(b, "\n  It is not compared with the days before: not every machine was being measured then; the first one, since %s.\n", s.MeasuredSince.Local().Format("2 Jan 2006"))
	}
	fmt.Fprintf(b, "\nTargets, last %d days\n\n", history.GoalDays)
	for _, g := range s.Goals {
		b.WriteString(goal(g, names))
	}
	return b.String()
}

// goal says whether a target is met and, if not, what weighs the most.
func goal(g history.Goal, names map[string]string) string {
	what, now := g.ID, fmt.Sprintf("%.1f %%", math.Floor(g.Pct*10+1e-6)/10) // down: rounded up, 94.96 would read as the 95 it does not reach
	switch g.ID {
	case history.GoalWait:
		what = fmt.Sprintf("%.0f %% of the jobs wait less than a minute, without the time the queue was stopped", g.Limit)
	case history.GoalRoom:
		what = fmt.Sprintf("Less than %.0f %% of the wait is with free cores, or less than 10 minutes in all", g.Limit)
	case history.GoalAway:
		what = fmt.Sprintf("Less than %.0f %% of the ones sent have to run elsewhere because of the machine", g.Limit)
	}
	switch g.State {
	case history.TooFew:
		return fmt.Sprintf("  –  %s: there are not enough jobs yet (%d of %d)\n", what, g.Jobs, history.FewJobs)
	case history.Met:
		return fmt.Sprintf("  ✓  %s: %s\n", what, now)
	}
	why := ""
	if w := g.Worst; w != nil {
		switch {
		case w.Cause != "":
			why = say(causes, w.Cause)
		case g.ID == history.GoalAway:
			why = say(repeats, w.Reason)
		default:
			why = w.Reason
		}
		if w.ID != 0 {
			why += fmt.Sprintf(" (%s, #%d of %s)", cmp.Or(w.Project, "no project"), w.ID, cmp.Or(names[w.From], "another machine"))
		}
		why = "\n     above all: " + why
	}
	return fmt.Sprintf("  ✗  %s: %s%s\n", what, now, why)
}
