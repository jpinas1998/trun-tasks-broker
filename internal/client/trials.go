package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"trun/internal/commands"
	"trun/internal/daemon"
	"trun/internal/mirror"
	"trun/internal/plan"
	"trun/internal/process"
	"trun/internal/profile"
	"trun/internal/recipe"
	"trun/internal/remote"
	"trun/internal/text"
)

// What a job needs on the other machines, and how they get to try it before the job goes
// (0007, R-7 to R-14). Whoever launched it never waits for this.

// tried is the code that was sent to a machine for it to try the recipes.
type tried struct {
	commit string
	when   time.Time // before it was looked at
}

type trials struct {
	mu   sync.Mutex
	sent []tried
}

// needs fills in the request with what the job needs and how it is checked.
func (e *execution) needs() {
	own := map[string]string{}
	if e.projConfig != nil {
		own = e.projConfig.Dependencies.Check
	}
	argv := e.resolved(e.argv)
	e.checks = recipe.Checks(e.recipes, argv, e.cwd, e.root, own)
	p := &e.ped
	p.Needs, p.NoTrial, p.Around = recipe.Needs(e.recipes, argv, e.cwd), e.staysBehind(), e.around()
	p.Setting = e.setting(own)
	if p.NotHere == "" && recipe.Bare(e.recipes, argv, e.cwd, e.root, func(n, dir string) bool {
		return process.Find(n, dir, append(os.Environ(), e.vars...)) != ""
	}) {
		p.NotHere, p.Bare = "its dependencies", true
	}
}

// setting is the fingerprint of what the project says of how its tests are checked.
func (e *execution) setting(own map[string]string) string {
	if e.projConfig == nil || len(own)+len(e.projConfig.Copy.Values) == 0 {
		return ""
	}
	b, _ := json.Marshal([]map[string]string{own, e.projConfig.Copy.Values})
	return mirror.Fingerprint(string(b))
}

// around is the fingerprint of what may make something broken work: the settings of the project and
// the files it asks to copy (R-15).
func (e *execution) around() string {
	r := e.toml()
	for _, f := range e.origin.Included() {
		b, _ := os.ReadFile(filepath.Join(e.root, filepath.FromSlash(f)))
		r += "\x00" + f + "\x00" + string(b)
	}
	return mirror.Fingerprint(r)
}

// staysBehind says whether the command names something of the project that does not travel: there
// it would load nothing, and it would say nothing of the recipe (R-13).
func (e *execution) staysBehind() bool {
	var named []string
	argv := e.resolved(e.argv)
	writes := slices.Concat(e.outputs, profile.Reports(argv, e.cwd, e.root))
	for _, p := range profile.Works(profile.Parts(argv, e.cwd)) {
		for _, a := range recipe.Reads(p) {
			a, _, _ = strings.Cut(a, "::")
			if strings.HasPrefix(a, "-") || a == "" {
				continue
			}
			f := a
			if !filepath.IsAbs(f) {
				f = filepath.Join(p.Dir, f)
			}
			if _, err := os.Lstat(f); err != nil {
				continue
			}
			rel, err := filepath.Rel(e.root, f)
			if rel = filepath.ToSlash(rel); err != nil || !filepath.IsLocal(rel) || rel == "." || slices.ContainsFunc(strings.Split(rel, "/"), mirror.IsCache) ||
				slices.ContainsFunc(writes, func(w string) bool { return strings.TrimSuffix(w, "/") == rel }) {
				continue // what is installed there and what the command itself writes do not count
			}
			named = append(named, rel)
		}
	}
	return e.origin.Ignores(context.Background(), named)
}

// values are the ones the project sets for its tests, but for the names that already come in the
// command, in the variables that travel or in a .env that is copied (R-7).
func (e *execution) values() (r []string) {
	if e.projConfig == nil || len(e.projConfig.Copy.Values) == 0 {
		return nil
	}
	comes := func(n string) bool {
		has := func(v string) bool { return strings.HasPrefix(v, n+"=") }
		return slices.ContainsFunc(e.vars, has) || slices.ContainsFunc(e.whatTravels(), has) ||
			slices.ContainsFunc(profile.Parts(e.argv, e.cwd), func(p profile.Part) bool { return slices.ContainsFunc(p.Vars, has) })
	}
	copied := map[string]bool{}
	for _, f := range e.origin.Included() {
		if strings.HasPrefix(filepath.Base(f), ".env") {
			for _, n := range recipe.NamesIn(filepath.Join(e.root, filepath.FromSlash(f))) {
				copied[n] = true
			}
		}
	}
	for n, v := range e.projConfig.Copy.Values {
		if !comes(n) && !copied[n] {
			r = append(r, n+"="+v)
		}
	}
	slices.Sort(r)
	e.censor.AddSecrets(text.Secrets(r))
	return r
}

// valuesAway are the values of the tests a job finds there: a build or a script does not get them.
func (e *execution) valuesAway() []string {
	ps := profile.Works(profile.Parts(e.argv, e.cwd))
	if len(ps) == 0 || slices.ContainsFunc(ps, func(p profile.Part) bool { return p.Kind != profile.Test }) {
		return nil
	}
	return e.values()
}

// order is what the other machine is asked for.
func (e *execution) order(id, cores int, argv []string) remote.Order {
	rel, _ := filepath.Rel(e.root, e.cwd)
	o := remote.Order{ID: id, Root: e.root, Copy: e.mirrorOf(), Cwd: rel, Argv: e.resolved(argv), Vars: e.resolved(e.vars), Environ: e.whatTravels(), Values: e.valuesAway(), Umask: e.umask,
		Cores: cores, Deps: recipe.Steps(e.recipes), Recipes: e.recipes, Project: e.ped.Project, Install: e.forInstalling()}
	if e.projConfig != nil {
		o.Share = e.projConfig.Dependencies.Share
	}
	return o
}

// forInstalling are the variables the project names for its installation, from the command or from
// the terminal (0012, R-2).
func (e *execution) forInstalling() (r []string) {
	if e.projConfig == nil {
		return nil
	}
	for _, n := range e.projConfig.Dependencies.Variables {
		if v, ok := os.LookupEnv(n); ok {
			r = append(r, n+"="+v)
		}
		for _, x := range e.resolved(e.vars) {
			if strings.HasPrefix(x, n+"=") {
				r = append(slices.DeleteFunc(r, func(y string) bool { return strings.HasPrefix(y, n+"=") }), x)
			}
		}
	}
	slices.Sort(r)
	e.censor.AddSecrets(text.Secrets(r))
	return r
}

// tries sends the copy to a machine that is going to try the recipes. Once it has it, the rest is
// up to that machine; if this process ends before, it is attempted with the next job (R-11).
func (e *execution) tries(m daemon.Msg) {
	c, r, err := query(daemon.Msg{T: "tunnel", ID: m.ID, Key: m.Key})
	if err != nil {
		return
	}
	defer c.Close()
	if r.T != "ok" {
		return
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	o := e.order(m.ID, m.Cores, e.argv)
	o.Values, o.Trial, o.WholeOnes = e.values(), &remote.Trial{Checks: e.checks}, true
	pipe, when := remote.NewPipe(c, c), time.Now()
	l := &remote.Launch{T: pipe, Peer: m.Key, Origin: e.origin, Order: o, Output: io.Discard, Error: io.Discard}
	l.OnPhase = func(f remote.Phase) {
		if f.Phase == remote.PhaseTaken {
			e.trials.mu.Lock()
			e.trials.sent = append(e.trials.sent, tried{l.Snapshot.Commit, when})
			e.trials.mu.Unlock()
			c.Close()
		}
	}
	// Without the note, it would only not be deleted there when it is surplus.
	_ = e.origin.Note(ctx, m.Key, o.Copy)
	// If no copy can be made, the job itself will say so.
	if _, _, err := l.Run(ctx); err != nil && !errors.Is(err, remote.ErrLost) {
		_, _ = Ask(daemon.Msg{T: "untried", ID: m.ID})
	}
}

// remembers keeps the recipes that have just worked, for a folder with nothing installed (R-6).
func (e *execution) remembers() {
	if !e.ped.Bare && len(e.recipes) > 0 {
		_ = recipe.Remember(e.ped.Project, e.folder(), e.recipes) // without it, they are worked out again
	}
}

// didNotInstall: the only machines that can do the job could not install what it needs. It ends as
// that installation did (R-16).
func (e *execution) didNotInstall(c *Connection, m daemon.Msg) int {
	var x daemon.NotInstalled
	_ = json.Unmarshal(m.Body, &x)
	when := ""
	if d := time.Since(x.When); d > time.Minute && !x.When.IsZero() {
		when = ", " + text.Duration(d.Truncate(time.Minute)) + " ago"
	}
	os.Stderr.Write(x.Output)
	code := max(1, x.Code)
	_ = c.Send(daemon.Msg{T: "done", State: "failed", Exit: code, Job: e.gone()})
	e.s.Error(commands.CodeOf(m.Code), m.Reason+when)
	e.s.phase("result", fields{"id": e.id, "state": "failed", "exit_code": code}, "■ #%d exit %d: what it needs could not be installed%s", e.id, code, when)
	return code
}

// shown are the needs that the result of a job says something of: if it fails, only the ones of the
// runner whose summary is read, because the ones after it may not have run (R-14).
func (e *execution) shown(all bool) []plan.Need {
	return slices.DeleteFunc(slices.Clone(e.ped.Needs), func(n plan.Need) bool { return !all && n.Runner != e.class.Runner && len(e.ped.Needs) > 1 })
}

// provedBy are the ones that a job that went there as here says are ready: none if it loaded
// nothing in either.
func (e *execution) provedBy(there *round) []plan.Need {
	if there.state != "ok" && notLoaded(e.class.Runner, there.res) {
		return []plan.Need{}
	}
	return e.shown(there.state == "ok")
}

// loadedHere tells trund that a job loaded all its tests here with the same code that another
// machine has tried: if nothing loads there, its recipe is broken (R-14).
func (e *execution) loadedHere(p *round) {
	e.trials.mu.Lock()
	sent := slices.Clone(e.trials.sent)
	e.trials.mu.Unlock()
	if len(sent) == 0 || e.ped.NoTrial || p.state == "cancelled" || p.state == "timeout" || notLoaded(e.class.Runner, p.res) || len(p.res.NotLoaded()) > 0 || recipe.NamesFiles(e.argv, e.cwd) {
		return
	}
	for _, x := range sent {
		q := *p
		if x.when.Before(q.began) {
			q.began = x.when
		}
		if ns, err := e.changedSince(&q); err == nil && len(ns) == 0 {
			_, _ = Ask(daemon.Msg{T: "mark", Learned: &daemon.Learned{Project: e.ped.Project, Loaded: &daemon.Loaded{Needs: e.shown(p.state == "ok"), Commit: x.commit}}})
		}
	}
}
