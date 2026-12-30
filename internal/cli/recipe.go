package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"trun/internal/client"
	"trun/internal/plan"
	"trun/internal/text"
)

// showRecipe is `trun recipe [prepare [machine]]` (0007, R-24). An agent can use both.
func showRecipe(a []string, js bool) int {
	a = slices.DeleteFunc(slices.Clone(a), func(x string) bool { js = js || x == "--json"; return x == "--json" })
	prepares, peer := len(a) > 0 && a[0] == "prepare", ""
	switch {
	case prepares && len(a) == 2:
		peer = a[1]
	case len(a) > 0 && !prepares || len(a) > 2 || strings.HasPrefix(peer, "-"):
		return usage("usage: `trun recipe [--json]` or `trun recipe prepare [machine] [--json]`")
	}
	r, err := client.Recipe()
	if err != nil {
		return failure(err)
	}
	code := 0
	if prepares {
		ctx, end := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer end()
		var mu sync.Mutex
		err := r.Prepare(ctx, peer, func(s string) {
			mu.Lock()
			defer mu.Unlock()
			fmt.Fprintln(os.Stderr, "[trun] "+s)
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, "trun:", err)
			if code = 1; errors.Is(err, client.ErrNotPrepared) {
				code = client.ExitRetry
			}
		} else if slices.ContainsFunc(r.Runners, func(s client.RunnerState) bool {
			return slices.ContainsFunc(s.Machines, func(m client.MachineReady) bool {
				return m.State != plan.Prepared && m.Away == "" && (peer == "" || strings.EqualFold(m.Peer, peer) || m.Key == peer)
			})
		}) {
			code = 1
		}
	}
	if js {
		toJSON(r)
	} else {
		fmt.Print(recipeText(r, time.Now()))
	}
	return code
}

// sharing says whether the other copies reuse what is installed, and the line that changes it (0012,
// R-19).
func sharing(line func(string, ...any), s client.Sharing) {
	why, change := s.Why, s.Line
	for _, m := range s.Machines {
		switch {
		case m.Cannot:
			line("  On %s each copy installs its own: trun cannot share dependencies on that machine.", m.Peer)
		case s.Why != "":
		case m.Copies > 0:
			line("  On %s, shared by %s.", m.Peer, text.Plural(m.Copies, "copy", "copies"))
		case m.Why != "" && m.Line == "":
			why = m.Why
		default: // from an earlier version, or from before .trun.toml said that it can be shared
			line("  On %s this copy has its own for now: it will be shared the next time they are installed.", m.Peer)
		}
	}
	if why == "" {
		return
	}
	line("  Each copy installs its own: %s.", why)
	if change != "" {
		line("    If what it installs does not depend on the code of the branch, share it, in .trun.toml:")
		line("      [dependencies]\n      %s", change)
	}
}

func recipeText(r *client.FolderRecipe, now time.Time) string {
	var b strings.Builder
	line := func(s string, args ...any) { fmt.Fprintf(&b, s+"\n", args...) }
	line("%s", strings.TrimSuffix(r.Project+" · "+r.Folder, " · ."))
	if len(r.Unknown) > 0 {
		line("trun sees nothing to install for %s: no lockfile, and no requirements file it can use.", enumerate(r.Unknown))
		line("If it needs something, say so in .trun.toml:")
		line("  [dependencies]\n  install = \"…\"\n  lockfiles = [\"…\"]")
	}
	if len(r.Runners) == 0 && len(r.Unknown) > 0 {
		return b.String()
	}
	if len(r.Runners) == 0 {
		line("Nothing that has been launched from here, or that its files give away, needs anything to be installed on another machine.")
		return b.String()
	}
	for _, l := range r.Languages {
		what := map[string]string{"python": "Python", "node": "Node", "dart": "Dart"}[l.Language]
		if what == "" {
			what = "Dependencies"
		}
		if l.Python != nil {
			what += strings.TrimRight(" "+l.Python.Version, " ") + ", in " + l.Python.Path
		}
		if l.Flutter != "" {
			what = "Flutter " + l.Flutter + " with fvm"
		}
		line("\n%s (%s)", what, l.From)
		if l.Python != nil && l.Python.Version == "" {
			line("  There is no environment here to compare with: the files of the folder are used, with any version of Python.")
		}
		for _, s := range l.Steps {
			in := ""
			if d := path.Clean(s.Dir); d != "." {
				in = "in " + d + ": "
			}
			install := strings.Join(s.Install, " ")
			if len(s.Install) == 3 && s.Install[1] == "-c" { // as the configuration writes it
				install = s.Install[2]
			}
			line("  %s%s", in, install)
			if len(s.Lockfiles) > 0 {
				line("    it depends on %s", enumerate(s.Lockfiles))
			}
		}
		sharing(line, l.Sharing)
		if len(l.ByHand) > 0 {
			line("  Installed here by hand, and not there. If the tests need one, add its line to %s:", l.AddTo)
			for _, p := range l.ByHand {
				line("    %s==%s", p.Name, p.Here)
			}
		}
		if len(l.Others) > 0 {
			line("  With another version here than the one of the file, which is what is installed there:")
			for _, p := range l.Others {
				line("    %s: here %s, there %s", p.Name, p.Here, p.There)
			}
		}
	}
	for _, s := range r.Runners {
		line("\n%s (%s)", s.Runner, s.Command)
		if len(s.Values) > 0 {
			line("  with a value for the tests in %s", enumerate(s.Values))
		}
		if len(s.Machines) == 0 {
			line("  there are no other machines")
		}
		for _, m := range s.Machines {
			line("  %s: %s", m.Peer, howIs(m, now))
			if f := m.Fix; f != nil {
				if f.Why != "" {
					line("    %s, %s:", f.Why, f.Where)
				} else {
					line("    To fix it, %s:", f.Where)
				}
				for _, x := range f.Lines {
					line("      %s", x)
				}
			} else if (m.State == plan.Broken || m.State == plan.Unchecked) && len(m.Output) > 0 {
				line("    What came out:")
				ls := strings.Split(strings.TrimSpace(string(m.Output)), "\n")
				for _, x := range ls[max(0, len(ls)-8):] {
					line("      %s", x)
				}
			}
		}
	}
	line("\nTo try it now: trun recipe prepare [machine]")
	return b.String()
}

func howIs(m client.MachineReady, now time.Time) string {
	since := ""
	if d := now.Sub(m.When); !m.When.IsZero() && d >= time.Minute {
		since = ", " + text.Duration(d.Truncate(time.Minute)) + " ago"
	}
	cause := ""
	if m.Cause != "" {
		cause = ": " + m.Cause
	}
	s := map[string]string{
		"": "not tried yet", plan.Trying: "being prepared", plan.Prepared: "ready", plan.Broken: "does not work" + since + cause,
		plan.Unchecked: "it takes jobs, but when trying it nothing loaded" + since + cause, plan.Cancelled: "its preparation was cancelled",
	}[m.State]
	if m.Away != "" {
		s += " (" + m.Away + ")"
	}
	return s
}
