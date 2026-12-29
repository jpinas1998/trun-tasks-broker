package recipe

import (
	"path/filepath"
	"slices"
	"strings"

	"trun/internal/plan"
	"trun/internal/profile"
)

// This file says how it is known that a recipe is any good for a command, without running it
// (0007, R-13).

// Check is what is run there once the recipe is installed.
type Check struct {
	plan.Need
	Argv  []string `json:"argv"`
	Dir   string   `json:"dir"` // inside the project
	Vars  []string `json:"vars,omitempty"`
	Lists bool     `json:"lists,omitempty"` // it lists tests: those count, besides its exit code
}

// Needs are the recipes a command uses, with the runner that uses each one.
func Needs(rs []Recipe, argv []string, cwd string) (ns []plan.Need) {
	eachNeed(rs, argv, cwd, func(n plan.Need, _ profile.Part) {
		if !slices.Contains(ns, n) {
			ns = append(ns, n)
		}
	})
	return ns
}

func eachNeed(rs []Recipe, argv []string, cwd string, f func(plan.Need, profile.Part)) {
	for _, p := range profile.Parts(argv, cwd) {
		for _, r := range rs {
			if r.Language != "" && r.Language != p.Language {
				continue
			}
			n := plan.Need{Recipe: r.ID, Runner: p.Runner}
			if p.Kind == profile.Script {
				n.Runner = profile.Script
			}
			f(n, p)
		}
	}
}

// Checks of a command: one for each runner, with the arguments of its first part. A script has
// none, because it cannot be run without it doing its work. own are the ones of the project.
func Checks(rs []Recipe, argv []string, cwd, root string, own map[string]string) (cs []Check) {
	eachNeed(rs, argv, cwd, func(n plan.Need, p profile.Part) {
		if slices.ContainsFunc(cs, func(c Check) bool { return c.Need == n }) {
			return
		}
		c := Check{Need: n, Vars: p.Vars}
		if rel, err := filepath.Rel(root, p.Dir); err == nil {
			c.Dir = filepath.ToSlash(rel)
		}
		first := append(slices.Clone(p.Before), p.Word[0])
		switch {
		case own[n.Runner] != "":
			c.Argv, c.Lists = []string{"/bin/sh", "-c", own[n.Runner]}, n.Runner == "pytest"
		case p.Kind == profile.Script:
			return
		case p.Runner == "pytest":
			c.Argv, c.Lists = append(first, collecting(p.Word[1:])...), true
		case p.Runner == "django":
			c.Argv = append(append(first, "check"), only(p.Word[1:], "--settings", "--pythonpath")...)
		default:
			c.Argv = append(first, "--version")
		}
		cs = append(cs, c)
	})
	return cs
}

// Options of pytest that say nothing of whether the tests load: reports, coverage, workers and how
// much it writes. The second list takes its value in the next word.
var (
	quietOnes = []string{"--quiet", "--verbose", "--cov", "--no-cov", "--cov-branch", "--cov-append", "--no-cov-on-fail", "--durations", "--durations-min", "--tb", "--color", "--no-header",
		"--no-summary", "--show-capture", "--setup-show", "--exitfirst", "--maxfail", "--lf", "--last-failed", "--ff", "--failed-first", "--sw", "--stepwise", "--pdb", "--trace", "--self-contained-html"}
	withValue = []string{"-n", "--numprocesses", "--maxprocesses", "--dist", "--junitxml", "--junit-xml", "--junit-prefix", "--cov-report", "--cov-config", "--cov-fail-under", "--cov-context",
		"--html", "--report-log", "--json-report-file", "--reruns", "--reruns-delay", "--timeout", "--timeout-method", "-r"}
	valueToo = []string{"--durations", "--durations-min", "--tb", "--color", "--show-capture", "--maxfail"} // also in the next word
)

// collecting leaves the arguments that choose the tests and how they load.
func collecting(args []string) (r []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		n, _, together := strings.Cut(a, "=")
		switch {
		case a == "--":
			return append(append(append(r, "--collect-only", "-q"), "--"), args[i+1:]...)
		case slices.Contains(withValue, n) || slices.Contains(valueToo, n):
			if !together {
				i++
			}
		case slices.Contains(quietOnes, n):
		case strings.HasPrefix(a, "-n") && !strings.HasPrefix(a, "--"), strings.HasPrefix(a, "-r") && !strings.HasPrefix(a, "--"): // -n4, -rA
		case len(a) > 1 && a[0] == '-' && strings.Trim(a[1:], "qvxsl") == "":
		default:
			r = append(r, a)
			if slices.Contains([]string{"-k", "-m", "-p", "-c", "-o", "-W", "--rootdir", "--confcutdir", "--import-mode", "--ignore", "--deselect"}, a) && i+1 < len(args) {
				i++
				r = append(r, args[i]) // `-m -x` would be its value
			}
		}
	}
	return append(r, "--collect-only", "-q")
}

// only leaves those options, with their value.
func only(args []string, names ...string) (r []string) {
	for i, a := range args {
		if n, _, together := strings.Cut(a, "="); slices.Contains(names, n) {
			if r = append(r, a); !together && i+1 < len(args) {
				r = append(r, args[i+1])
			}
		}
	}
	return r
}

// NamesFiles says whether a command chooses which files to load: what it does not load says
// nothing of the rest.
func NamesFiles(argv []string, cwd string) bool {
	return slices.ContainsFunc(profile.Parts(argv, cwd), func(p profile.Part) bool {
		if p.Kind != profile.Test {
			return false
		}
		return slices.ContainsFunc(p.Word[1:], func(a string) bool {
			return !strings.HasPrefix(a, "-") && (strings.ContainsAny(a, "/") || strings.Contains(a, "::") || strings.Contains(a, "."))
		})
	})
}
