package cli

import (
	"strings"
	"testing"
	"time"

	"trun/core/daemon"
	"trun/core/history"
)

// A command with line breaks or tabs does not break the table.
func TestTrim(t *testing.T) {
	for s, want := range map[string]string{
		"":                       "",
		"\nQUEUED":               "\nQUEUED",
		"#1 sh -c a\n\tb\r\nc\n": "#1 sh -c a  b c",
		"1234567890123456789012": "1234567890123456789…",
	} {
		if got := trim(s, 20); got != want {
			t.Errorf("%q: %q and not %q", s, got, want)
		}
	}
}

// 0015, R-18: a suite that two machines share is a single job, seen from any of them.
func TestSharedIsOne(t *testing.T) {
	now := time.Now()
	one := history.Job{ID: 5, Runner: "pytest", Repo: "shop", Worktree: "main", Machine: "a", CoresGranted: 4, StartedAt: now, CmdOriginal: "pytest -n 4", State: "running",
		Help: &history.Help{Key: "kb", Machine: "b", Cores: 2}}
	ended := one
	ended.ID, ended.State, ended.End, ended.Project = 4, "ok", now, "p"
	ended.Help = &history.Help{Key: "kb", Machine: "b", Cores: 2, End: now}
	runs := daemon.RunningJob{Origin: "ka", Since: "a", ID: 5, Runner: "pytest", Repo: "shop", Worktree: "main", Cores: 4, StartedAt: now, CommandLine: "pytest -n 4"}
	helps := runs
	helps.Helps, helps.Cores = true, 2
	machines := func(self string) []daemon.MachineState {
		return []daemon.MachineState{{Key: "ka", Name: "a", Self: self == "a", RunningJobs: []daemon.RunningJob{runs}}, {Key: "kb", Name: "b", Self: self == "b", RunningJobs: []daemon.RunningJob{helps}}}
	}
	for self, e := range map[string]*daemon.State{
		"a": {Machines: machines("a"), Running: []history.Job{one}, Recent: []history.Job{ended}},
		"b": {Machines: machines("b")},
	} {
		s := paint(e, 300)
		if n := strings.Count(s, "4 cores, and 2 cores on b"); n != 1 || strings.Contains(s, "2 cores · pytest") {
			t.Errorf("from %s, %d times:\n%s", self, n, s)
		}
		if self == "a" && !strings.Contains(s, "shop@main · a and b · ") {
			t.Errorf("the one that has ended:\n%s", s)
		}
	}
	launched := []daemon.Launched{{ID: 5, Project: "p", State: "running", Peer: "ka", Cores: 4, Helper: "kb", HelperCores: 2}}
	p := ofProject(&daemon.State{Machines: []daemon.MachineState{{Key: "ka", Name: "a", Self: true, LaunchedJobs: launched}, {Key: "kb", Name: "b"}}, Recent: []history.Job{ended}}, "p")
	if s := p.text(true, false, now); !strings.Contains(s, "on a · 4 cores, and 2 cores on b") || !strings.Contains(s, "on a and b") {
		t.Errorf("--here:\n%s", s)
	}
}

// 0016, R-12: why it waits is read whole, whatever the width of the terminal.
func TestWhyItWaits(t *testing.T) {
	const long = "waits for mini/12 (playwright) of storefront on mini: both use browser"
	q := daemon.InQueue{Position: 1, Reason: long}
	e := &daemon.State{Queue: []daemon.InQueue{q}}
	if s := paint(e, 100); !strings.Contains(s, "\n       "+long+"\n") {
		t.Errorf("it fits:\n%s", s)
	}
	if s := paint(e, 70); !strings.Contains(s, "\n       waits for mini/12 (playwright) of storefront on mini:\n         both use browser\n") {
		t.Errorf("in two rows:\n%s", s)
	}
}
