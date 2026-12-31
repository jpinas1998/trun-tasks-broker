package client

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"trun/core/commands"
	"trun/core/config"
	"trun/core/daemon"
	"trun/core/mirror"
	"trun/core/plan"
	"trun/core/profile"
	"trun/core/recipe"
	"trun/core/remote"
	"trun/core/repo"
	"trun/core/system"
)

const (
	maxWithoutGit = 500 << 20
	onlyWithHost  = plan.ByOrder
)

// Variables of your terminal that travel (R-13): none holds secrets.
var travel = []string{"LANG", "LC_ALL", "TZ", "CI", "TERM", "COLUMNS", "NO_COLOR", "FORCE_COLOR",
	"CLAUDECODE", "CODEX_SANDBOX", "CODEX_THREAD_ID", "CODEX_CI"}

// staying is why a job does not leave this machine.
type staying struct {
	why   string
	how   string // what to declare for it to leave
	hard  bool   // not even with --host (R-8)
	sayIt bool   // the summary tells it even if there is nothing to declare
}

// greet asks trund which machines there are and decides whether the job can leave this one. code
// is other than zero if what was asked for cannot be met.
func (e *execution) greet() (code int) {
	e.ped = e.request()
	e.ped.Requires = append(slices.Clone(e.ped.Requires), profile.Needs(e.argv, e.cwd)...)
	r, err := Ask(daemon.Msg{T: "hello", Host: e.o.Host, Request: &e.ped})
	if err != nil {
		if r.Code != "" {
			e.s.Error(commands.CodeOf(r.Code), err.Error())
			return commands.ExitUsage
		}
		if e.o.Local || strings.EqualFold(e.o.Host, system.Name()) { // without trund, which one this machine is is still known
			e.ped.Here = onlyWithHost
		}
		e.noTrund = err
		return 0
	}
	e.others = r.Others
	switch {
	case e.o.Local:
		e.ped.Here = onlyWithHost
	case e.o.Host != "" && !r.Away:
		e.ped.Here = onlyWithHost
	case e.o.Host != "":
		e.ped.Host = r.Key
	case e.others == 0 && !e.ped.Forbid:
		e.ped.Host = r.Key // one that gets linked while it waits does not change it
	}
	if e.o.Reason != "" {
		e.remark("Only on this machine, with --local: %s", e.censor.Redact(e.o.Reason))
	}
	if e.ped.Here != "" || e.others == 0 {
		if e.o.Local && e.o.Reason == "" && e.agent && e.others > 0 { // RF-08
			if e.staysHere(r.Stays).why == "" {
				e.s.Notice(commands.LocalForced, "it stays on this machine because it has --local, and it could go to another one")
			}
			e.quiet, e.outputs, e.known = false, nil, false // it runs here just as if it had not been asked
		}
		return e.missingHere()
	}
	// What this machine cannot do leaves even if it is not known what it leaves behind, as with
	// --host.
	e.leaves = e.o.Host != "" || r.NotHere != ""
	e.staying = e.staysHere(r.Stays)
	if e.staying.why != "" && !e.staying.hard && e.leaves {
		e.blindly = true
	} else if e.staying.why != "" {
		switch {
		case e.o.Host != "":
			fmt.Fprintf(os.Stderr, "trun: it cannot go to another machine: %s\n", e.staying.why)
			return commands.ExitUsage
		case e.ped.Forbid:
			e.s.Error(commands.FallbackForbidden, "it cannot leave ("+e.staying.why+"), and `local_fallback = \"forbid\"` does not let it run here")
			return commands.ExitRetry
		}
		e.ped.Here = e.censor.Redact(e.staying.why)
		return e.missingHere()
	}
	e.alias = profile.Alias(e.argv, e.vars, e.cwd, e.root)
	e.recipes = e.recipesOf()
	e.ped.Tools = profile.Tools(e.argv, e.cwd, e.root, recipe.Tools(e.recipes))
	if b := filepath.Base(e.argv[0]); !exists(e.argv[0], e.vars) && (!slices.Contains(e.ped.Tools, b) || plan.IsPython(b)) {
		if system.Announces(b) {
			e.ped.Tools = append(e.ped.Tools, b)
		} else {
			e.ped.NotHere = b
		}
	}
	e.ped.Lock = e.lockfiles()
	e.needs()
	e.reports = profile.Reports(e.resolved(e.argv), e.cwd, e.root)
	return 0
}

// resolved writes the project's paths as they are, without the links they were reached through.
func (e *execution) resolved(ps []string) []string {
	for _, a := range slices.Backward(slices.Sorted(maps.Keys(e.alias))) { // the longest one first
		ps = remote.Translate(ps, a, e.alias[a])
	}
	return ps
}

// missingHere: it is only going to run here, so the program has to be there.
func (e *execution) missingHere() int {
	if exists(e.argv[0], e.vars) {
		return 0
	}
	e.s.Error(commands.CommandNotFound, "command not found: "+e.argv[0])
	return commands.ExitNotFound
}

// staysHere applies R-8 and R-9.
func (e *execution) staysHere(stays string) staying {
	ctx := context.Background()
	withHost := e.o.Host != ""
	if !e.class.Remote && !withHost {
		return staying{why: "its profile has `remote = false`"}
	}
	data, quiet := input()
	if data || quiet && !e.repeats {
		return staying{why: "it receives data on standard input", hard: true}
	}
	e.quiet = quiet
	if v := usesFromHere(e.cfg.Copy.StayHere, slices.Concat(e.vars, e.argv)); v != "" {
		return staying{why: "it uses " + v + ", which belongs to this machine (`stay_here` in config.toml)", hard: true}
	}
	if p := profile.StaysHere(e.argv, e.vars, e.cwd, e.root); p != "" {
		return staying{why: p, hard: true}
	}
	if p := e.noPin(ctx); p != "" {
		return staying{why: p, hard: true, sayIt: true}
	}
	// With git too: some people keep their configuration that way.
	if h, err := os.UserHomeDir(); err == nil && (resolvedDir(h) == e.root || strings.HasPrefix(resolvedDir(h), strings.TrimSuffix(e.root, "/")+"/")) {
		return staying{why: "it is your home folder, not a project", hard: true}
	}
	if !e.repo.HasGit() && e.origin.Weighs(maxWithoutGit) > maxWithoutGit {
		return staying{why: "the folder does not use git and is over 500 MB", hard: true}
	}
	guests, _, err := e.origin.Inside(ctx)
	switch {
	case err != nil:
		return staying{why: "the project cannot be read: " + err.Error(), hard: true}
	case len(guests) > 0:
		return staying{why: "it has another repository inside (" + guests[0] + ")", hard: true}
	}
	module := e.goModule(ctx)
	if module.hard {
		return module
	}
	if s := e.perOutputs(ctx, stays); s.hard || s.why != "" && module.why == "" {
		return s
	} else if module.why != "" {
		return module
	}
	if profile.OnDevice(e.argv, e.cwd) {
		return staying{why: "it uses a device of this machine", sayIt: true}
	}
	for _, f := range profile.EnvFiles(e.argv, e.cwd) {
		rel, err := filepath.Rel(e.root, f)
		if err != nil || !filepath.IsLocal(rel) {
			return staying{why: "it names a path outside the project: " + f, hard: true}
		}
		if rel = filepath.ToSlash(rel); e.origin.Ignores(ctx, []string{rel}) {
			return staying{why: "it reads " + rel + ", which git ignores and is not copied", how: e.include([]string{rel})}
		}
	}
	return staying{}
}

// noPin says why it is not known which version of Flutter fvm would use on another machine; empty if
// it is, or if neither the command nor what installs its dependencies goes through fvm (0008, R-3).
func (e *execution) noPin(ctx context.Context) string {
	from := profile.Fvm(e.argv, e.cwd)
	if p := e.projConfig; p != nil && (p.Dependencies.Install != "" || len(p.Dependencies.Steps) > 0) {
		for _, r := range e.recipesOf() {
			for _, s := range r.Steps {
				from = append(from, profile.Fvm(s.Install, filepath.Join(e.root, filepath.FromSlash(s.Dir)))...)
			}
		}
	}
	for _, d := range from {
		p := profile.Pinned(d, e.root)
		rel, _ := filepath.Rel(e.root, p.File)
		switch rel = filepath.ToSlash(rel); {
		case p.File == "":
			return "no .fvmrc of the project says which version of Flutter it uses"
		case e.origin.Ignores(ctx, []string{rel}):
			return "git ignores " + rel + ", which says which version of Flutter it uses"
		case p.Version == "":
			return fmt.Sprintf("%s does not pin an exact version of Flutter: it says %q", rel, p.Says)
		}
	}
	return ""
}

// goSettings are the GOFLAGS and the GOWORK this machine gives to a command of Go: the ones the
// project makes travel and the ones that are lost on another machine (0014, R-9).
func (e *execution) goSettings() (travel, lost []string) {
	if !profile.Go(e.argv, e.cwd) {
		return nil, nil
	}
	travels := e.whatTravels()
	for _, s := range profile.GoSettings(os.Environ(), e.vars) {
		if slices.Contains(travels, s) {
			travel = append(travel, s)
		} else {
			lost = append(lost, s)
		}
	}
	return travel, lost
}

// given are the variables of the command, after the settings of Go that this machine gives it.
func (e *execution) given() []string {
	travel, lost := e.goSettings()
	return slices.Concat(lost, travel, e.vars)
}

// goModule says why a command of Go would not be the same on another machine: because its module is
// not whole in the copy, because of the settings of this one or because it measures (0014, R-3 and
// R-8 to R-10). If it has to leave, it only stays if the module is not whole (R-13).
func (e *execution) goModule(ctx context.Context) staying {
	travel, lost := e.goSettings()
	vars := slices.Concat(travel, e.vars)
	m := profile.Module(e.argv, vars, lost, e.cwd, e.root)
	if m.Why != "" {
		return staying{why: m.Why, hard: true, sayIt: true}
	}
	setting := staying{why: e.censor.Redact(m.Lost), sayIt: true}
	if m.Lost != "" && !e.leaves {
		return setting
	}
	for _, f := range m.Files {
		rel, err := filepath.Rel(e.root, resolvedDir(f))
		if err != nil || !filepath.IsLocal(rel) || rel == "." {
			continue
		}
		if rel = filepath.ToSlash(rel); e.origin.Ignores(ctx, []string{rel}) {
			return staying{hard: true, why: "its module needs " + rel + ", which git ignores and is not copied", how: e.include([]string{rel})}
		}
	}
	if e.needsC = m.C; !e.leaves {
		e.ped.Requires = append(e.ped.Requires, m.Needs...)
	} else if len(m.Needs) > 0 {
		e.remark("What its module has only for %s is left out on another kind of machine.", strings.Join(m.Needs, " and "))
	}
	if m.Lost != "" {
		e.remark("I%s, and there it runs without it.", setting.why[1:])
		return setting
	}
	if profile.GoMeasures(e.argv, vars, e.cwd) {
		return staying{why: "it measures how long this machine takes (-bench)", sayIt: true}
	}
	return staying{}
}

// usesFromHere says which of those variables the job has set, empty if none (R-8). What the
// command says, also inside a `sh -c`, takes precedence over the terminal.
func usesFromHere(names, command []string) string {
	putOn := func(v string) bool {
		return !slices.Contains([]string{"", "0", "false", "no", "off"}, strings.ToLower(v))
	}
	for _, n := range names {
		values := []string{os.Getenv(n)}
		re := regexp.MustCompile(`(?:^|\W)` + regexp.QuoteMeta(n) + `=["']?([^\s;&"']*)`)
		if ms := re.FindAllStringSubmatch(strings.Join(command, "\n"), -1); ms != nil {
			values = nil
			for _, m := range ms {
				values = append(values, m[1])
			}
		}
		if slices.ContainsFunc(values, putOn) {
			return n
		}
	}
	return ""
}

// perOutputs decides which files come back, and whether because of them the job cannot leave.
func (e *execution) perOutputs(ctx context.Context, stays string) staying {
	declaredOnes := e.class.Outputs != nil
	e.outputs = append(e.outputs, e.declared()...)
	if f := profile.Written(e.argv, e.cwd, e.root); f != "" && !covers(e.outputs, f) && (!declaredOnes || len(e.class.Outputs) > 0) { // with [], nothing that it leaves matters
		return staying{why: "what it writes to " + f + " would not come back", how: e.declare(e.toToml(append(slices.Clone(e.outputs), f)))}
	}
	if !declaredOnes && profile.LeavesUnknown(e.argv, e.given(), e.cwd) { // 0014, R-3
		return staying{why: "trun does not know which files it leaves", how: e.declare(`["cpu.out"]`)}
	}
	if e.class.Name == profile.Test {
		return staying{}
	}
	kinds := false
	if !declaredOnes {
		var knowledge bool
		if e.outputs, knowledge, kinds = profile.Leaves(e.argv, e.cwd, e.root); !knowledge {
			return staying{why: "trun does not know which files it leaves", how: e.declare(`["dist"]`)}
		}
		if stays != "" {
			return staying{why: "last time it left more files than the ones trun knows", how: stays}
		}
		e.known = !e.usage.Checks // what a check leaves does not matter (0008, R-6)
	}
	for _, s := range e.outputs {
		if e.known && e.origin.WithRepo(s) { // it would be lost when replaced
			return staying{why: "there is a repository in what it leaves: " + s, hard: true}
		}
		if ns, err := e.origin.Tracked(ctx, s); err != nil || len(ns) > 0 {
			return staying{why: "git tracks what it leaves (" + s + ")", sayIt: true}
		}
	}
	if !kinds {
		if env := e.origin.Secrets(ctx); len(env) > 0 {
			return staying{why: "there is a " + env[0] + " that git ignores and is not copied", how: e.include(env)}
		}
	}
	return staying{}
}

// declare writes the .trun.toml line that says which files this job leaves.
func (e *execution) declare(list string) string {
	where := "[profile." + e.class.Name + "]"
	if e.taskName != "" {
		where = "[task." + e.taskName + "]"
	}
	return fmt.Sprintf("`outputs = %s` in %s of .trun.toml (or `[]` if it leaves nothing)", list, where)
}

func (e *execution) include(fs []string) string {
	return fmt.Sprintf("`include = %s` in [copy] of .trun.toml", e.toToml(fs[:min(len(fs), 3)]))
}

// toToml writes a list of the project's paths as they go in .trun.toml: relative to its folder.
// A JSON string is also a TOML one.
func (e *execution) toToml(fs []string) string {
	var r []string
	for _, f := range fs {
		if e.projConfig != nil {
			if rel, err := filepath.Rel(resolvedDir(e.projConfig.Root), filepath.Join(e.root, f)); err == nil {
				f = filepath.ToSlash(rel)
			}
		}
		b, _ := json.Marshal(f)
		r = append(r, string(b))
	}
	return "[" + strings.Join(r, ", ") + "]"
}

// recipesOf is what the command needs there: what the project declares and, for the rest, what
// trun works out by looking at what is installed here (0007, R-1 to R-6).
func (e *execution) recipesOf() []recipe.Recipe {
	e.named = e.origin.Named(context.Background(), recipe.Matters)
	return recipe.Of(recipe.Asked{Argv: e.resolved(e.argv), Cwd: e.cwd, Root: e.root, Config: e.projConfig, Last: recipe.Last(e.ped.Project, e.folder()), Files: e.named})
}

// folder is the one it is launched from, inside the project.
func (e *execution) folder() string {
	rel, _ := filepath.Rel(e.root, e.cwd)
	return filepath.ToSlash(rel)
}

// toml is the fingerprint of what the project says of itself: when it changes, what was learnt with
// it no longer holds.
func (e *execution) toml() string {
	if e.projConfig == nil {
		return ""
	}
	c, _ := os.ReadFile(filepath.Join(e.projConfig.Root, ".trun.toml"))
	return mirror.Fingerprint(string(c) + e.projConfig.Section)
}

// lockfiles is the fingerprint of the ones there are: when they change, a marked machine counts again.
func (e *execution) lockfiles() string {
	var b []byte
	for _, r := range e.recipes {
		for _, d := range r.Steps {
			for _, l := range d.Lockfiles {
				c, _ := os.ReadFile(filepath.Join(e.root, d.Dir, l))
				b = append(append(b, l...), c...)
			}
		}
	}
	if len(b) == 0 {
		return ""
	}
	return mirror.Fingerprint(string(b))
}

// whatTravels are the variables that go with the job.
func (e *execution) whatTravels() (r []string) {
	ns := slices.Concat(travel, e.cfg.Copy.Travel)
	if e.projConfig != nil {
		ns = append(ns, e.projConfig.Copy.Variables...)
	}
	for _, n := range ns {
		if v, ok := os.LookupEnv(n); ok {
			r = append(r, n+"="+v)
		}
	}
	return r
}

var notName = regexp.MustCompile(`[^\p{L}\p{N}._@-]+`)

// mirrorOf is the name of the folder on the other machine: it can be understood at a glance, and
// the fingerprint prevents two folders from sharing a copy (R-12).
func (e *execution) mirrorOf() string {
	return strings.TrimLeft(notName.ReplaceAllString(e.repo.Name+"@"+e.repo.Tree, "-"), ".-") + "-" + mirror.Fingerprint(e.root)
}

func mask() int {
	m := syscall.Umask(0)
	syscall.Umask(m)
	return m
}

// request is what trund needs to choose a machine.
func (e *execution) request() daemon.Request {
	concurrency, known := e.cfg.Admission.Concurrency, repo.Known{Repo: e.repo, Config: e.projConfig}
	if e.projConfig != nil && e.projConfig.Project.Concurrency != nil {
		concurrency = e.projConfig.Project.Concurrency
	}
	mode, n, _ := config.Concurrency(concurrency)
	e.uses()
	rel, _ := filepath.Rel(e.root, e.cwd)
	return daemon.Request{Project: known.ID(), Folder: e.root, Mode: mode, Max: n, Cores: e.requested(), Most: e.most(), Runner: e.class.Runner,
		OwnMode: e.projConfig != nil && e.projConfig.Project.Concurrency != nil, Alone: e.o.Alone, Use: e.use, Toml: e.toml(),
		Loose: known.Loose(), Forbid: e.class.LocalFallback == "forbid", Requires: e.requires, OwnWait: e.o.MaxWait >= 0,
		Fingerprint: mirror.Fingerprint(strings.Join(slices.Concat([]string{rel}, e.vars, e.argv), "\x00")),
		Command:     mirror.Fingerprint(strings.Join(append([]string{rel}, profile.Command(e.argv)...), "\x00"))}
}

// uses looks at what the command shares with others of its project, here and on another machine, and
// with others of its folder (0016, R-1 to R-3).
func (e *execution) uses() {
	d := profile.Declares{Task: e.taskUses, Vars: e.cfg.Copy.StayHere}
	if e.projConfig != nil {
		d.Runners = e.projConfig.Uses
	}
	away := e.whatTravels()
	e.usage = profile.Uses(e.argv, e.given(), os.Environ(), e.cwd, d)
	e.away = profile.Uses(e.argv, e.given(), away, e.cwd, d)
	e.use = &daemon.Use{Here: e.usage.Resources, Away: e.away.Resources, Says: e.usage.From == profile.Declared, Open: e.away.Open,
		Names: profile.NamesOf(slices.Concat(away, e.vars), d.Vars), Kind: e.usage.Runner(), Types: e.usage.Types,
		Writes: e.usage.Writes, Folder: e.written(), Unknown: e.usage.Unknown, Environs: profile.Environs(e.argv, e.cwd, e.root), Installs: e.usage.Installs}
}

// written is what the command writes in its folder, from the root of the project: what trun knows of
// it, the reports it names and what it declares.
func (e *execution) written() (r []string) {
	for _, f := range e.usage.Folder {
		if rel, err := filepath.Rel(e.root, f); err == nil && filepath.IsAbs(f) {
			f = filepath.ToSlash(rel)
		}
		r = append(r, f)
	}
	for _, f := range slices.Concat(profile.Reports(e.argv, e.cwd, e.root), e.declared()) {
		if !slices.ContainsFunc(r, func(x string) bool { return strings.TrimSuffix(x, "/") == strings.TrimSuffix(f, "/") }) {
			r = append(r, f)
		}
	}
	return r
}

// declared are the `outputs` of the project, from its root.
func (e *execution) declared() (r []string) {
	base := e.cwd
	if e.projConfig != nil {
		base = resolvedDir(e.projConfig.Root)
	}
	for _, s := range e.class.Outputs {
		if rel, err := filepath.Rel(e.root, filepath.Join(base, s)); err == nil && filepath.IsLocal(rel) && rel != "." {
			r = append(r, filepath.ToSlash(rel))
		}
	}
	return r
}

// list names a few files and counts the rest.
func list(ns []string) string {
	const n = 5
	if len(ns) <= n {
		return strings.Join(ns, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(ns[:n], ", "), len(ns)-n)
}
