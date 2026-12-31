package profile

import (
	"regexp"
	"slices"
	"strings"
)

// This file decides what a command has in common with others of its project, looking at what it
// has inside and not at its name or its profile (0006, R-3 and R-5; 0016, R-1 to R-3).

// Common is a resource that waits for whatever the others use, by any name: a project declares it, and
// an earlier version said it of everything trun could not tell apart (0016, R-3).
const Common = "common"

// Usage is what a command uses, and what can be done with it.
type Usage struct {
	Runners    []string // of all its parts, without repeating: `npm run typecheck` is tsc
	Resources  []string // what it shares with others of its project; empty if nothing
	From       string   // where that comes from, for --dry-run
	Folder     []string // what it writes in its folder, if another one could write the same: a path, or what it is (0016, R-2)
	Open       bool     // a variable of the machine where it runs could make it use its database
	Writes     bool     // it needs its folder for itself (0016, R-2)
	Unknown    bool     // some part is something trun does not know
	Installs   bool     // it puts dependencies in place
	Repeatable bool     // all of it is tests, builds and checks that trun knows (R-11)
	Types      bool     // it only checks types, or the code: it reads its folder and nothing else (R-7)
	Checks     bool     // it only reads, and some part is a check of the code (0008, R-6)
}

// Runner names all its parts together, for the pairs of R-7.
func (u Usage) Runner() string { return strings.Join(u.Runners, "+") }

// Where what a command uses comes from.
const (
	BuiltIn  = "what trun knows of each command"
	Declared = "`uses` in the configuration"
)

// Declares is what the project says it uses: by runner, or for a whole task. Nil says nothing,
// and empty, that it uses nothing in common.
type Declares struct {
	Runners map[string][]string
	Task    []string
	Vars    []string // the ones of `stay_here`: with one set, it uses something of the machine
}

var (
	ownKinds = []string{"pytest", "vitest", "jest", "unittest"} // tests, whatever comes after
	noCount  = []string{"cd", "echo", "true", "rm", "rimraf"}
	ofShell  = []string{"[", "[[", ":", "{", "}", "(", ")", "test", "do", "done", "then", "else", "fi", "esac", "exit", "set", "trap", "wait", "sleep", "printf", "read"} // they count, but name nothing
	known    = []string{"pytest", "vitest", "jest", "playwright", "django", "flutter", "dart", "tsc", "vue-tsc", "next", "vite", "vue-cli-service"}
	ofBase   = regexp.MustCompile(`POSTGRES|MYSQL|MONGO`)
)

// Uses looks at every part of the command. env are the variables it will see where it runs, apart
// from the ones the command itself sets.
func Uses(argv, vars, env []string, cwd string, d Declares) Usage {
	u := Usage{From: BuiltIn, Repeatable: true, Types: true}
	add := func(to *[]string, rs ...string) {
		for _, r := range rs {
			if r != "" && !slices.Contains(*to, r) {
				*to = append(*to, r)
			}
		}
	}
	set := slices.Clone(vars)
	ps, unnamed := parts(argv, cwd, 0), false
	for _, o := range ps {
		w := normalize(o.word)
		switch n := w[0]; {
		case n == "export": // for the ones after it
			set = append(set, w[1:]...)
			continue
		case (n == "." || n == "source") && o.environ != "": // the Python environment
			continue
		case n == "rm" || n == "rimraf":
			u.Writes = true
			continue
		case slices.Contains(noCount, n):
			continue
		}
		inner := goInside(slices.Concat(set[len(vars):], o.vars))
		o.vars = slices.Concat(set, o.vars)
		x := what(o, w)
		if inner && (isGo(w, "test") || isGo(w, "vet")) { // 0014, R-3
			x.kind, x.types, x.unknown = Script, false, true
		}
		if slices.Contains(ofShell, x.runner) {
			unnamed = true
		} else {
			add(&u.Runners, x.runner)
		}
		u.Types, u.Checks = u.Types && x.types, u.Checks || x.kind == Check
		u.Repeatable = u.Repeatable && x.kind != Script
		u.Unknown, u.Writes, u.Installs = u.Unknown || x.unknown, u.Writes || x.whole, u.Installs || x.shares == Dependencies
		add(&u.Folder, x.writes)
		if d.Task != nil {
			continue
		}
		if rs, ok := d.of(x.runner, x.kind); ok {
			add(&u.Resources, rs...)
			u.From = Declared
			continue
		}
		add(&u.Resources, x.shares)
		if !x.test {
			continue
		}
		u.Open = true
		if v := OfMachine(slices.Concat(env, o.vars), d.Vars, nil); v != "" {
			add(&u.Resources, Database)
			u.From = "the variable " + v
		}
	}
	if len(u.Runners) == 0 && unnamed {
		u.Runners = []string{Script}
	} else if len(u.Runners) == 0 { // `rm -rf dist`, or nothing that can be understood
		u.Runners, u.Repeatable, u.Types, u.Unknown = []string{Script}, false, false, len(ps) == 0
		if rs, ok := d.of(Script, Script); ok && u.Unknown && d.Task == nil {
			add(&u.Resources, rs...)
			u.From = Declared
		}
	}
	if d.Task != nil {
		add(&u.Resources, d.Task...)
		u.From, u.Open = Declared, false
	}
	u.Checks = u.Checks && u.Types
	slices.Sort(u.Runners)
	slices.Sort(u.Resources)
	u.Open = u.Open && !slices.Contains(u.Resources, Database) && !slices.Contains(u.Resources, Common)
	return u
}

// Check is the kind of what only reads the code to say what is wrong with it. As a profile, it is
// still a script (0008, R-6).
const Check = "check"

// of is what the project declares for a runner. `script` holds for everything that is not a test
// or a build trun knows; `django` does not hold for `manage.py migrate`.
func (d Declares) of(runner, kind string) (rs []string, ok bool) {
	if kind != Script {
		rs, ok = d.Runners[runner]
		return rs, ok
	}
	if rs, ok = d.Runners[runner]; ok && !slices.Contains(known, runner) {
		return rs, true
	}
	rs, ok = d.Runners[Script]
	return rs, ok
}

// OfMachine says which variable of a list makes a test use something of the machine: that of a
// database, or one of names. The last value counts, and what is in already does not. Empty, 0,
// false, no and off do not count, and neither does SQLite (R-3).
func OfMachine(env, names, already []string) string {
	last := map[string]string{}
	var order []string
	for _, x := range env {
		n, v, ok := strings.Cut(x, "=")
		if !ok || slices.Contains(already, n) || !(n == "DATABASE_URL" || ofBase.MatchString(strings.ToUpper(n)) || slices.Contains(names, n)) {
			continue
		}
		if _, present := last[n]; !present {
			order = append(order, n)
		}
		last[n] = v
	}
	for _, n := range order {
		v := strings.ToLower(strings.Trim(last[n], `"'`))
		if !slices.Contains([]string{"", "0", "false", "no", "off"}, v) && !strings.HasPrefix(v, "sqlite") {
			return n
		}
	}
	return ""
}

// NamesOf are the variables of a list that OfMachine looks at: where it runs, the ones the job
// brings hold over the ones of the machine.
func NamesOf(env, names []string) (r []string) {
	for _, x := range env {
		if n, _, _ := strings.Cut(x, "="); n == "DATABASE_URL" || ofBase.MatchString(strings.ToUpper(n)) || slices.Contains(names, n) {
			r = append(r, n)
		}
	}
	return r
}
