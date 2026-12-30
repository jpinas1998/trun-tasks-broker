package cli

import (
	"strings"
	"testing"
	"time"

	"trun/internal/daemon"
	"trun/internal/history"
	"trun/internal/plan"
)

func has(t *testing.T, s string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(s, p) {
			t.Errorf("%q is missing in:\n%s", p, s)
		}
	}
}

// CA-12: a target that is not met says the cause and which job brought it about.
func TestGoalsAsTheyAreRead(t *testing.T) {
	s := &history.Summary{Days: 7, MeasuredSince: time.Now(), Machines: []history.MachineUse{{Key: "a", Name: "mac"}, {Key: "b", Name: "nuc"}}, Goals: []history.Goal{
		{ID: history.GoalWait, State: history.Missed, Pct: 90.09, Limit: 95, Jobs: 100, Worst: &history.Share{Cause: plan.CauseResource, ID: 3, Project: "web", From: "b"}},
		{ID: history.GoalRoom, State: history.Missed, Pct: 40, Limit: 10, Jobs: 100, Worst: &history.Share{Reason: "can only run where it was launched: --local"}},
		{ID: history.GoalAway, State: history.TooFew, Limit: 5, Jobs: 12},
	}}
	has(t, summary(s),
		"✗  95 % of the jobs wait less than a minute, without the time the queue was stopped: 90.0 %\n     above all: another job uses the same (web, #3 of nuc)\n",
		"✗  Less than 10 % of the wait is with free cores, or less than 10 minutes in all: 40.0 %\n     above all: can only run where it was launched: --local\n",
		"–  Less than 5 % of the ones sent have to run elsewhere because of the machine: there are not enough jobs yet (12 of 50)\n")
}

// R-8: each figure, with that of the days before beside it, or why there is none.
func TestSummaryAsItIsRead(t *testing.T) {
	pct := 20.0
	s := &history.Summary{Days: 7, MeasuredSince: time.Date(2026, 12, 1, 12, 0, 0, 0, time.Local), Machines: []history.MachineUse{{Key: "a", Name: "mac", OnH: 2, UsedPct: 50, BeforePct: &pct}}}
	s.Now.Causes = []history.Share{{Cause: plan.CauseCPU, S: 60, Jobs: 2}, {Cause: plan.CauseTurn, S: 5, Jobs: 1}}
	s.Before = &history.Period{Causes: []history.Share{{Cause: plan.CauseCPU, S: 120, Jobs: 4}}}
	r := summary(s)
	has(t, r, "the CPU is busy, 2 jobs  (before: 2 m", "another one goes ahead, 1 job  (before: 0", "mac: 50 % of its cores reserved in the 2 h", "(before: 20 %)")
	if strings.Contains(r, "not compared") {
		t.Error(r)
	}
	s.Machines[0].ReservedSince = "2026-12-30"
	has(t, summary(s), "  since 30 Dec 2026, what its jobs were expected to use; before, all they were granted: it is not compared")
	s.Machines[0].ReservedSince = ""
	s.Before = nil
	has(t, summary(s), "not every machine was being measured then; the first one, since 1 Dec 2026")
	s.Days = 20
	has(t, summary(s), "at most 15 are compared")
	s.Machines[0].MissingDays = []string{"2026-12-19"}
	has(t, summary(s), "its data of 2026-12-19 has not arrived", "some data has not arrived", "(before: 20 %)")
}

// 0009, CA-13: what is taken of each machine, and what is free of all of them, in the menu.
func TestPeersDigest(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	s := peersDigest(&daemon.State{Machines: []daemon.MachineState{
		{Name: "nuc", State: daemon.OnlineState, Budget: 12, Taken: plan.TenthsOf(5.7)},
		{Name: "mac", State: daemon.Down, Budget: 6},
	}})
	has(t, s, "Nothing running. 6.3 free cores.", "nuc  "+strings.Repeat("■ ", 6)+strings.Repeat("□ ", 6))
}
