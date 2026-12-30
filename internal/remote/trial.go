package remote

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"trun/internal/plan"
	"trun/internal/process"
	"trun/internal/recipe"
	"trun/internal/text"
)

// This file tries a recipe: it installs it and checks that the tests load, without running any
// (0007, R-8 to R-13).

// Trial is what an Order that is not a job asks for.
type Trial struct {
	Checks []recipe.Check `json:"checks,omitempty"`
}

// What a check loaded.
const (
	LoadsAll  = "all"
	LoadsSome = "some"
	LoadsNone = "none"
	NotKnown  = "unknown" // its time ran out
)

// Tried is how a check went.
type Tried struct {
	plan.Need
	Loads   string `json:"loads"`
	Cause   string `json:"cause,omitempty"` // in one line
	Missing string `json:"missing,omitempty"`
	Code    int    `json:"code,omitempty"`
	Output  []byte `json:"output,omitempty"` // the end of it
}

const (
	checkTime     = 2 * time.Minute
	maxTrialSaved = 16 << 10
)

// check runs the checks one after the other, all of them in two minutes at most.
func (e *executor) check(ctx context.Context) error {
	limit := time.Now().Add(checkTime)
	for i, c := range e.o.Trial.Checks {
		r := Tried{Need: c.Need, Loads: NotKnown}
		if left := time.Until(limit); left > 0 && filepath.IsLocal(c.Dir) && len(c.Argv) > 0 {
			var err error
			if r, err = e.checkOne(ctx, fmt.Sprintf("-check%d", i), c, left); err != nil {
				return err
			}
		}
		e.end.Tried = append(e.end.Tried, r)
	}
	return nil
}

func (e *executor) checkOne(ctx context.Context, unit string, c recipe.Check, left time.Duration) (Tried, error) {
	r := Tried{Need: c.Need, Loads: LoadsNone}
	dir := filepath.Join(e.folder, filepath.FromSlash(c.Dir))
	argv := translate(c.Argv, e.o.Root, e.folder)
	env := slices.Concat(e.env, e.o.Values, []string{"PATH=" + e.toolsOf(dir)}, translate(c.Vars, e.o.Root, e.folder))
	if process.Find(argv[0], dir, env) == "" {
		r.Missing, r.Code = argv[0], 127
		r.Cause = plan.Lacks(argv[0])
		return r, nil
	}
	if v := e.noFlutter(argv, dir); v != "" {
		r.Missing, r.Code, r.Cause = v, 127, plan.Lacks(v)
		return r, nil
	}
	stdout := &queue{max: maxInstallOutput}
	w := NewPaths(stdout, e.o.Root, e.folder, e.d.Folder)
	late := time.AfterFunc(left, func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.p != nil {
			go e.p.Terminate(time.Second)
		}
	})
	code, err := e.launch(ctx, process.Options{Argv: append(e.limit(unit), argv...), Dir: dir, Env: env, Output: w, Error: w, Terminal: process.Terminal{Together: true}})
	if err != nil {
		return r, err
	}
	w.Drain()
	b := stdout.final()
	r.Code, r.Output = code, b[max(0, len(b)-maxTrialSaved):]
	tests := len(reListed.FindAll(b, -1))
	switch {
	case !late.Stop():
		r.Loads, r.Cause = NotKnown, "the check took more than "+text.Duration(checkTime)
		return r, nil
	case code == 0:
		r.Loads = LoadsAll
		return r, nil
	case c.Lists && tests > 0:
		r.Loads = LoadsSome
	case code == 127:
		r.Missing = whoIsMissing(b)
	}
	r.Cause = Why(string(b))
	return r, nil
}

// toolsOf is the PATH of a folder of the project: a workspace may have the runner in its own
// node_modules, and pnpm puts it in front by itself.
func (e *executor) toolsOf(dir string) string {
	var r []string
	for d := dir; len(d) >= len(e.folder); d = filepath.Dir(d) {
		r = append(r, filepath.Join(d, "node_modules/.bin"))
	}
	return strings.Join(append(r, process.ValueOf(e.env, "PATH")), ":")
}

var (
	// The tests pytest lists: `a/test_b.py::test_c` or, with -qq, `a/test_b.py: 3`.
	reListed = regexp.MustCompile(`(?m)^[^\s:][^:\n]*(?:::\S.*|: \d+)$`)
	reError  = regexp.MustCompile(`(?m)^(?:E +)?((?:\w+\.)*\w*(?:Error|Exception|ImproperlyConfigured|NotFound)\b:? .*|(?:\w+\.)*\w*(?:Error|Exception): .*)$`)
)

// Why gets from the output of something that did not work the line that says it best.
func Why(output string) string {
	line := ""
	if m := needsPackage.FindStringSubmatch(output); m != nil {
		return "Python cannot make environments there: `sudo " + m[1] + "`"
	}
	if ms := reError.FindAllStringSubmatch(output, -1); ms != nil {
		line = ms[len(ms)-1][1]
	} else {
		for l := range strings.Lines(output) {
			if l = strings.TrimSpace(l); l != "" {
				line = l
			}
		}
	}
	if r := []rune(strings.TrimSpace(line)); len(r) > 200 {
		return string(r[:200]) + "…"
	}
	return cmp.Or(strings.TrimSpace(line), "it says nothing")
}

// censor hides the secrets of a job in what is going to be stored on this machine (RNF-14).
func (e *executor) censor() *text.Censor {
	vars := slices.Concat(e.a.Environ, e.o.Environ, e.o.Values, e.o.Vars, e.o.Install)
	if e.o.Trial != nil {
		for _, x := range e.o.Trial.Checks {
			vars = append(vars, x.Vars...)
		}
	}
	return text.NewCensor(vars)
}

func (e *executor) censored() {
	c := e.censor()
	e.end.Detail, e.end.Output = c.Redact(e.end.Detail), []byte(c.Redact(string(e.end.Output)))
	for i := range e.end.Tried {
		t := &e.end.Tried[i]
		t.Cause, t.Output = c.Redact(t.Cause), []byte(c.Redact(string(t.Output)))
	}
}
