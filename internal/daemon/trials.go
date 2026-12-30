package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync/atomic"
	"time"

	"trun/internal/channel"
	"trun/internal/link"
	"trun/internal/plan"
	"trun/internal/proc"
	"trun/internal/remote"
	"trun/internal/system"
	"trun/internal/text"
)

// This file tries on each machine the recipes that arrive from others, before their jobs do, and
// remembers how they are on it (0007, R-8 to R-16).

const (
	trialTime    = 15 * time.Minute
	installAgain = 10 * time.Minute // what failed on installing, and what somebody cancelled
	checkAgain   = 24 * time.Hour
	trialAgain   = 5 * time.Second // to a machine that has said no
	maxRecipes   = 200
)

// kept is how a recipe is on this machine, with what came out the last time (R-14, R-16).
type kept struct {
	plan.Ready
	Code   int    `json:"code,omitempty"`
	Output []byte `json:"output,omitempty"` // without secrets
	Missed string `json:"missed,omitempty"` // the last command that loaded nothing here and did where it was launched
	Afresh bool   `json:"afresh,omitempty"` // what is installed is still no good, although nobody could look
}

// Loaded says that a job loaded its tests where it was launched: with the same code, a recipe that
// loads nothing is broken (R-14).
type Loaded struct {
	Needs  []plan.Need `json:"needs"`
	Commit string      `json:"commit"`
}

// recipes are the lines that still hold, with the ones being tried. What did not work is told until
// it is tried again (R-15).
func (d *Daemon) recipes(now time.Time) (r []plan.Ready) {
	for _, k := range d.knowledge.Recipes {
		x := k.Ready
		x.Again = !k.Expires.IsZero() && now.After(k.Expires) || k.Missing != "" && plan.Meets(d.local.Capabilities, k.Missing)
		if !x.Again || k.State == plan.Broken || k.State == plan.Cancelled {
			r = append(r, x)
		}
	}
	for _, g := range d.guests {
		r = append(r, g.trying...)
	}
	return r
}

// knows says whether something that still holds is known of a recipe and a runner.
func (s *knowledge) knows(k kept, t *plan.Job) bool {
	one := *t
	one.Needs = []plan.Need{{Recipe: k.Recipe, Runner: k.Runner}}
	return slices.ContainsFunc(s.Recipes, func(o kept) bool { return !one.Untried([]plan.Ready{o.Ready}, nil, k.When) })
}

// put replaces what was known of a recipe and a runner.
func (s *knowledge) put(k kept) {
	if k.Runner == "" { // it is for the ones that were known to use it, too
		ns := []plan.Need{}
		for _, x := range append(slices.Clone(s.Recipes), k) {
			if x.Project == k.Project && x.Recipe == k.Recipe {
				for _, n := range append([]string{x.Runner}, x.Runners...) {
					ns = append(ns, plan.Need{Recipe: k.Recipe, Runner: n})
				}
			}
		}
		k.Runners = plan.RunnersOf(ns, k.Recipe)
	}
	s.Recipes = append(slices.DeleteFunc(s.Recipes, func(o kept) bool {
		return o.Project == k.Project && o.Recipe == k.Recipe && (o.Runner == k.Runner || k.Runner == "" || o.Runner == "")
	}), k)
	if k.State != plan.Prepared {
		return
	}
	for i := range s.Recipes { // it has been installed again, and it is good for all of them
		if o := &s.Recipes[i]; o.Project == k.Project && o.Recipe == k.Recipe {
			o.Afresh = false
		}
	}
}

// forgetRecipes leaves out the ones that no longer say anything.
func (s *knowledge) forgetRecipes(now time.Time) {
	s.Recipes = slices.DeleteFunc(s.Recipes, func(k kept) bool {
		// One that failed on installing is remembered for longer: it has to be installed from scratch.
		return now.Sub(k.When) > forgetPast || !k.Expires.IsZero() && now.Sub(k.Expires) > checkAgain
	})
	if n := len(s.Recipes) - maxRecipes; n > 0 {
		slices.SortStableFunc(s.Recipes, func(a, b kept) int { return a.When.Compare(b.When) })
		s.Recipes = slices.Delete(s.Recipes, 0, n)
	}
}

// fromScratch says whether something of what a job needs is broken: what is installed is no good.
func (s *knowledge) fromScratch(t *plan.Job) bool {
	return slices.ContainsFunc(s.Recipes, func(k kept) bool {
		return (k.State == plan.Broken || k.Afresh) && k.Project == t.Project && slices.ContainsFunc(t.Needs, func(n plan.Need) bool { return n.Recipe == k.Recipe })
	})
}

// How a trial ended without saying it.
const (
	trialCancelled = "cancelled"
	trialLate      = "late"
)

// tried stores how a trial went. With no end and no reason it was cut off: nothing is known.
func (s *knowledge) tried(t *plan.Job, end *remote.End, how string, now time.Time) {
	line := func(n plan.Need) kept {
		return kept{Ready: plan.Ready{Project: t.Project, Recipe: n.Recipe, Runner: n.Runner, Setting: t.Setting, Around: t.Around, When: now}}
	}
	switch {
	case how != "":
		for _, n := range t.Needs {
			k := line(plan.Need{Recipe: n.Recipe})
			k.Runners = plan.RunnersOf(t.Needs, n.Recipe)
			if k.State, k.Cause, k.Expires = plan.Cancelled, "its preparation was cancelled", now.Add(installAgain); how == trialLate {
				k.State, k.Install, k.Cause = plan.Broken, true, "preparing it took more than "+text.Duration(trialTime)
			}
			s.put(k)
		}
		return
	case end == nil:
		return
	case end.Stage == remote.StageCopy: // the job that goes there will say it, and what comes next is not up to a trial
		afresh := s.fromScratch(t)
		for _, n := range t.Needs {
			k := line(n)
			if s.knows(k, t) {
				continue // of another runner, or that it does not install
			}
			k.State, k.Cause, k.Expires, k.Afresh = plan.Unchecked, "the copy could not be put in place", now.Add(installAgain), afresh
			s.put(k)
		}
		return
	case end.Stage != "":
		k := line(plan.Need{Recipe: cmp.Or(end.Recipe, t.Needs[0].Recipe)})
		k.Runners = plan.RunnersOf(t.Needs, k.Recipe)
		s.put(notInstalled(k, end, now))
		return
	}
	for _, n := range t.Needs {
		k := line(n)
		k.State, k.Commit = plan.Prepared, end.Commit
		if i := slices.IndexFunc(end.Tried, func(x remote.Tried) bool { return x.Need == n }); i >= 0 {
			x := end.Tried[i]
			k.Cause, k.Missing, k.Code, k.Output = x.Cause, x.Missing, x.Code, x.Output
			switch x.Loads {
			case remote.LoadsNone:
				if k.State = plan.Unchecked; x.Missing != "" {
					k.State = plan.Broken
					k.Expires = whenBack(x.Missing, now)
				}
			case remote.NotKnown: // that it loads elsewhere does not make it broken
				k.State, k.Commit, k.Cause = plan.Unchecked, "", cmp.Or(k.Cause, "there was no time left to check it")
			}
		}
		s.put(k)
	}
}

// notInstalled fills in a line with an installation that failed.
func notInstalled(k kept, end *remote.End, now time.Time) kept {
	k.State, k.Install, k.Missing, k.Code, k.Output = plan.Broken, true, end.Missing, end.Code, end.Output
	if k.Expires = now.Add(installAgain); k.Missing != "" {
		k.Cause, k.Expires = plan.Lacks(k.Missing), whenBack(k.Missing, now)
	} else {
		k.Cause = remote.Why(string(end.Output))
	}
	return k
}

// notMissing corrects what has just been stored about a program that is not found although this
// machine has it, such as one called with another name: it is one more failure, and waiting for the
// program to appear would try it again at once and for ever.
func (s *knowledge) notMissing(caps map[string]string, now time.Time) {
	for i := range s.Recipes {
		if k := &s.Recipes[i]; k.State == plan.Broken && k.Missing != "" && k.When.Equal(now) && plan.Meets(caps, k.Missing) {
			k.Missing, k.Expires = "", now.Add(checkAgain)
			if k.Install {
				k.Expires = now.Add(installAgain)
			}
			if len(k.Output) > 0 {
				k.Cause = remote.Why(string(k.Output))
			}
		}
	}
}

// whenBack is when something missing is looked for again, if it is not going to be known that it
// is there.
func whenBack(missing string, now time.Time) time.Time {
	if system.Announces(missing) || plan.IsVersion(missing) {
		return time.Time{}
	}
	return now.Add(checkAgain)
}

// learnRecipes is what a job says of its recipes: that it loaded where it was launched, that it
// loaded nothing here, or that they did not install.
func (s *knowledge) learnRecipes(a Learned, now time.Time) (changed bool) {
	needs := func(k kept, ns []plan.Need) bool {
		return k.Project == a.Project && slices.Contains(ns, plan.Need{Recipe: k.Recipe, Runner: k.Runner})
	}
	if x := a.NotInstalled; x != nil {
		x.Ready.Project = a.Project
		s.put(notInstalled(kept{Ready: x.Ready}, &remote.End{Code: x.Code, Missing: x.Missing, Output: x.Output}, now))
		s.Recipes[len(s.Recipes)-1].When = now
		changed = true
	}
	if a.Good { // it says more than any check, also if it was broken and --host made it run
		for _, n := range a.Needs {
			s.put(kept{Ready: plan.Ready{Project: a.Project, Recipe: n.Recipe, Runner: n.Runner, State: plan.Prepared, Setting: a.Setting, Around: a.Around, When: now}})
			changed = true
		}
	}
	for i := range s.Recipes {
		k := &s.Recipes[i]
		switch {
		case a.Loaded != nil && k.State == plan.Unchecked && k.Commit != "" && k.Commit == a.Loaded.Commit && needs(*k, a.Loaded.Needs):
			k.State, k.Expires, changed = plan.Broken, now.Add(checkAgain), true
		case a.LoadsNothing != "" && k.State != plan.Broken && needs(*k, a.Needs):
			// Two in a row that are not the same one: it is not a matter of what they name (R-17).
			if changed = true; k.Missed != "" && k.Missed != a.Fingerprint {
				k.State, k.Cause, k.Missed, k.Expires, k.Around = plan.Broken, a.LoadsNothing, "", now.Add(checkAgain), a.Around
			} else {
				k.Missed = a.Fingerprint
			}
		}
	}
	return changed
}

// tryRecipes forgets the ones of a project, or all of them. What is broken is only taken as old, so
// that it is installed from scratch.
func (s *knowledge) tryRecipes(project string, now time.Time) {
	s.Recipes = slices.DeleteFunc(s.Recipes, func(k kept) bool {
		return (project == "" || k.Project == project) && k.State != plan.Broken
	})
	for i := range s.Recipes {
		if k := &s.Recipes[i]; project == "" || k.Project == project {
			k.Expires = now.Add(-time.Second)
		}
	}
}

var errNoTrial = errors.New("that environment is no longer being prepared")

// outputOf is what came out the last time that something of what a job needs did not install here or,
// if it did, when it was checked.
func (s *knowledge) outputOf(project string, ns []plan.Need) (r *NotInstalled) {
	for _, k := range s.Recipes {
		if k.Project != project || !slices.ContainsFunc(ns, func(n plan.Need) bool { return n.Recipe == k.Recipe && (k.Runner == "" || k.Runner == n.Runner) }) {
			continue
		}
		if k.Install || r == nil && len(k.Output) > 0 {
			r = &NotInstalled{k.Ready, k.Code, k.Output}
		}
		if k.Install {
			return r
		}
	}
	return r
}

// notInstalled ends a job that can only run where its recipe did not install a moment ago: with the
// output and the code of that time (R-16). Without d.mu.
func (d *Daemon) notInstalled(t *job, key string, m Msg) {
	d.mu.Lock()
	c := Query{What: "recipe", Project: t.request.Project, Needs: t.request.Needs}
	d.mu.Unlock()
	if b, _, err := d.query(context.Background(), key, c); err == nil { // without it, the cause
		m.Body = b
	}
	t.cx.send(m)
}

// asked is a trial that a job has asked another machine for.
type asked struct {
	asking bool
	given  bool // it has already started there once
	alive  *channel.Live
	until  time.Time // it is not asked again before
}

// trials asks for what a job needs to be tried where it has not been. With d.mu held.
func (d *Daemon) trials(t *job, now time.Time) {
	if d.network == nil {
		return
	}
	for _, m := range d.plan.Wants(t.plan, now) {
		x := t.trials[m.Key]
		if x == nil {
			x = &asked{}
			if t.trials == nil {
				t.trials = map[string]*asked{}
			}
			t.trials[m.Key] = x
		}
		if state, _ := t.plan.Stage(m, now); x.asking || x.alive != nil || now.Before(x.until) || x.given && state == plan.Unchecked {
			continue
		}
		x.asking = true
		go d.askTrial(t, m.Key, x)
	}
}

// askTrial asks a machine to try what a job needs, and has whoever launched it send the copy.
// Without d.mu.
func (d *Daemon) askTrial(t *job, key string, x *asked) {
	d.mu.Lock()
	p := *t.request
	p.Folder = d.network.Self() + ":" + p.Folder
	b, _ := json.Marshal(asksRoom{Request: &p, RunningJob: RunningJob{ID: t.reg.ID, Project: p.Project, Folder: p.Folder, Repo: t.reg.Repo, Worktree: t.reg.Worktree,
		Runner: t.reg.Runner, CommandLine: t.reg.CmdOriginal, Kind: "trial", Trial: true}})
	d.mu.Unlock()
	e, r, err := d.asksMachine(key, "trial", b)

	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	x.asking = false
	if err != nil || r.Cores < 1 || d.stopped || d.jobs[t.reg.ID] != t {
		if e != nil {
			e.Close()
		}
		if x.until = now.Add(trialAgain); err != nil {
			r.Reason = "it does not answer"
		}
		t.plan.TrialRefused(key, r.Reason)
		d.evaluate()
		return
	}
	x.given, x.alive = true, e.Live()
	t.plan.TrialRefused(key, "")
	d.reg.Printf("#%d: %s tries what it needs, with %d cores", t.reg.ID, d.name(key), r.Cores)
	t.cx.send(Msg{T: "try", ID: t.reg.ID, Key: key, Machine: d.name(key), Cores: r.Cores})
}

// trialTunnel is the connection of a trial, for the client to send the copy over it. The second one
// says that it is over. With d.mu held.
func (t *job) trialTunnel(key string) (*channel.Live, func()) {
	x := t.trials[key]
	if x == nil || x.alive == nil {
		return nil, nil
	}
	v := x.alive
	return v, func() {
		if x.alive == v {
			x.alive, x.until = nil, time.Now().Add(trialAgain)
		}
	}
}

// receiveTrial tries a recipe that another machine asks for. It returns when nothing of it is left.
func (d *Daemon) receiveTrial(e *channel.Conn, c link.Header) {
	defer e.Close()
	var x asksRoom
	if json.Unmarshal(c.Body, &x) != nil || x.Request == nil || len(x.Request.Needs) == 0 {
		return
	}
	k := plan.Key{Origin: e.Key, ID: -x.RunningJob.ID} // it does not clash with the job itself
	p := x.Request.plan(k.ID)
	p.Origin = e.Key
	var r givesRoom
	var a remote.HostInfo
	g := &guest{runs: x.RunningJob, e: e, stop: make(chan struct{})}
	d.mu.Lock()
	now := time.Now()
	switch {
	case d.stopped:
		r.Reason = "it is stopping"
	case d.environ == nil:
		r.Reason = "it is starting"
	case d.lowDisk():
		r.Reason = "it is low on disk"
	case d.guests[k] != nil:
		r.Reason = "it is already preparing it"
	default:
		d.setMachines()
		if !x.Now && !p.Untried(d.recipes(now), d.local.Capabilities, now) {
			r.Reason = "it has just prepared it"
			break
		}
		y := d.plan.CedeTrial(p, now)
		r.Cores, r.Reason = y.Cores, y.Reason
	}
	if r.Cores > 0 {
		d.serial++
		lim := system.Limiting(d.cfg.OS, d.local.CPU, r.Cores, 1_000_000+d.serial)
		r.Limit = lim.TextLine
		g.runs.ID, g.runs.Origin, g.runs.Since, g.runs.Cores, g.runs.StartedAt, g.runs.Trial = k.ID, e.Key, d.name(e.Key), r.Cores, now, true
		for _, n := range p.Needs {
			g.trying = append(g.trying, plan.Ready{Project: p.Project, Recipe: n.Recipe, Runner: n.Runner, State: plan.Trying, When: now})
		}
		d.guests[k], g.aside = g, asideFor(lim, fmt.Sprintf("the trial for #%d from %s", x.RunningJob.ID, g.runs.Since), true)
		a = remote.HostInfo{Peer: folderOf(g.runs.Since, e.Key), Key: e.Key, Limit: lim, Threads: d.cfg.OS.OneBlasThread, Environ: d.environ, FromScratch: d.knowledge.fromScratch(p)}
		d.reg.Printf("trial of %s for #%d from %s: %d cores, %s", p.Project, x.RunningJob.ID, g.runs.Since, r.Cores, lim.TextLine)
		d.tellOthers()
	}
	d.mu.Unlock()
	if r.Cores < 1 {
		_ = e.Send(r)
		return
	}
	var end *remote.End
	var how string
	err := e.Send(r)
	if err == nil {
		end, how, err = d.try(e, a, g)
	}
	go d.dropAside()
	d.mu.Lock()
	defer d.mu.Unlock()
	g.leavesECores(d, time.Now())
	delete(d.guests, k)
	d.plan.Remove(k)
	if !d.stopped {
		if end == nil && how == "" && err != nil && !errors.Is(err, remote.ErrLost) {
			end = &remote.End{Stage: remote.StageCopy} // it did not even get to say it
		}
		now := time.Now()
		d.knowledge.tried(p, end, how, now)
		d.knowledge.notMissing(d.local.Capabilities, now)
		d.saveKnown()
	}
	d.reg.Printf("trial of %s for #%d from %s: finishes after %s%s", p.Project, x.RunningJob.ID, g.runs.Since, time.Since(now).Round(time.Millisecond), ifErr(err))
	d.evaluate()
	d.tellOthers()
}

// trialEnds waits until a trial ends or has to be ended, and says why. What it waits for another
// installation does not count in its time (0012, R-11).
func trialEnds(limit *clock, ended, cut, stop <-chan struct{}, waits <-chan bool, taken func() bool) (how string, err error) {
	limit.goes(time.Now())
	defer limit.stops(time.Now())
	for {
		select {
		case <-ended:
			return "", nil
		case <-cut:
			if cut = nil; !taken() {
				return "", remote.ErrLost
			}
		case <-stop:
			return trialCancelled, nil
		case w := <-waits:
			if limit.stops(time.Now()); !w {
				limit.goes(time.Now())
			}
		case <-limit.over():
			return trialLate, nil
		}
	}
}

// try runs `trun executor` for a trial. Once the copy has arrived it goes on even if whoever asked
// for it goes away (R-11).
func (d *Daemon) try(e *channel.Conn, a remote.HostInfo, g *guest) (end *remote.End, how string, err error) {
	c, enters, leaves, err := d.executor(a, g)
	if err != nil {
		return nil, "", err
	}
	v := e.Live()
	defer v.Close()
	var taken atomic.Bool
	cut, ended, waits := make(chan struct{}), make(chan struct{}), make(chan bool, 16)
	go func() {
		_, _ = io.Copy(enters, v)
		close(cut)
	}()
	go func() {
		defer close(ended)
		from, to := remote.NewPipe(leaves, nil), remote.NewPipe(nil, v)
		for {
			kind, b, err := from.Receive()
			if err != nil {
				return
			}
			if kind == remote.TEnd {
				var x remote.End
				if json.Unmarshal(b, &x) == nil {
					end = &x
				}
				_ = remote.NewPipe(nil, enters).Send(remote.TBye, nil)
				return
			}
			var f remote.Phase
			if kind == remote.TPhase && json.Unmarshal(b, &f) == nil {
				select {
				case waits <- f.Waits:
				default:
				}
			}
			if taken.Load() {
				continue // whoever asked for it already has what it wanted
			}
			if f.Phase == remote.PhaseTaken {
				taken.Store(true)
			}
			_ = to.Send(kind, b)
		}
	}()
	how, err = trialEnds(&clock{left: trialTime}, ended, cut, g.stop, waits, taken.Load)
	enters.Close() // it terminates whatever is left
	select {
	case <-ended:
	case <-time.After(8 * time.Second):
		proc.Terminate(c.Process.Pid, time.Second)
	}
	_, _ = io.Copy(io.Discard, leaves)
	<-ended
	w := c.Wait()
	if how != "" {
		return nil, how, err
	}
	if end == nil {
		err = joinEnd(err, w)
	}
	return end, "", err
}

// clock is a limit of time that can be stopped for a while.
type clock struct {
	left  time.Duration
	since time.Time
	t     *time.Timer
}

func (c *clock) goes(now time.Time) {
	if c.t == nil {
		c.since, c.t = now, time.NewTimer(c.left)
	}
}

func (c *clock) stops(now time.Time) {
	if c.t != nil {
		c.t.Stop()
		c.left, c.t = c.left-now.Sub(c.since), nil
	}
}

// over is nil, which never comes, while it is stopped.
func (c *clock) over() <-chan time.Time {
	if c.t == nil {
		return nil
	}
	return c.t.C
}

// cancelTrial stops the trials that a machine asked for a job, wherever they are. It is false if
// there is none. Without d.mu.
func (d *Daemon) cancelTrial(origin string, id int) bool {
	k := plan.Key{Origin: origin, ID: id}
	some := d.stopTrial(k)
	var on []string
	d.mu.Lock()
	for key, l := range d.remotePeers {
		if slices.ContainsFunc(l.state.RunningJobs, func(r RunningJob) bool { return r.Trial && r.Origin == origin && r.ID == id }) {
			on = append(on, key)
		}
	}
	d.mu.Unlock()
	for _, key := range on {
		some = d.network != nil && d.network.Send(key, "cancel_trial", k) == nil || some
	}
	return some
}

// stopTrial stops one that is on this machine.
func (d *Daemon) stopTrial(k plan.Key) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	g := d.guests[k]
	if g == nil || g.stop == nil {
		return false
	}
	g.ends(d)
	return true
}

// ends a trial; one that is not is left alone. With d.mu held.
func (g *guest) ends(d *Daemon) {
	if g.stop != nil && !g.stopped {
		g.stopped = true
		close(g.stop)
		d.reg.Printf("trial of %s: cancellation requested", g.runs.Project)
	}
}

// saysBroken are the machines that do not take a job because of its recipe, told once a day to
// whoever launches (R-15). With d.mu held.
func (d *Daemon) saysBroken(t *plan.Job, now time.Time) (r []string) {
	if t.Host != "" || t.Here != "" {
		return nil
	}
	for _, m := range d.plan.Machines {
		state, l := t.Stage(m, now)
		if state != plan.Broken || l == nil {
			continue
		}
		k := m.Key + "\n" + l.Project + "\n" + l.Recipe + "\n" + l.Runner
		if now.Sub(d.said[k]) < checkAgain {
			continue
		}
		if d.said == nil {
			d.said = map[string]time.Time{}
		}
		d.said[k] = now
		r = append(r, fmt.Sprintf("%s takes no %s from %s: %s", m.Name, cmp.Or(l.Runner, "jobs"), plan.Short(l.Project), l.Cause))
	}
	return r
}

// loadedHere remembers what loaded on this machine, and tells the ones where, with that same code,
// nothing did. With d.mu held.
func (d *Daemon) loadedHere(project string, x *Loaded) {
	if x != nil {
		d.loaded = append(d.loaded, loadedOne{project, *x})
		d.loaded = d.loaded[max(0, len(d.loaded)-50):]
	}
	for key, l := range d.remotePeers {
		for _, r := range l.state.Recipes {
			for _, o := range d.loaded {
				if r.State == plan.Unchecked && r.Project == o.project && r.Commit != "" && r.Commit == o.Commit && slices.Contains(o.Needs, plan.Need{Recipe: r.Recipe, Runner: r.Runner}) {
					go func() {
						_ = d.network.Send(key, "learned", Learned{Project: o.project, Loaded: &o.Loaded})
					}()
					break
				}
			}
		}
	}
}

type loadedOne struct {
	project string
	Loaded
}
