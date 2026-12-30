package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"trun/internal/config"
	"trun/internal/daemon"
	"trun/internal/plan"
	"trun/internal/profile"
	"trun/internal/recipe"
	"trun/internal/remote"
	"trun/internal/repo"
	"trun/internal/shell"
	"trun/internal/text"
)

// This file is what `trun recipe` shows and prepares (0007, R-24): what the commands of a folder need
// on the other machines, how it is on each one and the line that fixes it.

// FolderRecipe is what `trun recipe` says of the folder it is launched from.
type FolderRecipe struct {
	Project   string         `json:"project"`
	Folder    string         `json:"folder"`
	Languages []LanguageNeed `json:"languages"`
	Runners   []RunnerState  `json:"runners"`
	Unknown   []string       `json:"unknown,omitempty"` // runners for which there is nothing to install, as far as trun can see

	es     []*execution
	shared []daemon.SharedOn
}

// LanguageNeed is a recipe, with where each part comes from.
type LanguageNeed struct {
	ID       string           `json:"id"`
	Language string           `json:"language,omitempty"`
	Folder   string           `json:"folder"`
	From     string           `json:"from"`
	Python   *recipe.Python   `json:"python,omitempty"`
	Flutter  string           `json:"flutter,omitempty"` // the version its .fvmrc pins
	Steps    []recipe.Step    `json:"steps"`
	ByHand   []recipe.Package `json:"by_hand,omitempty"`        // installed here and in no file
	Others   []recipe.Package `json:"other_versions,omitempty"` // here there is another one
	AddTo    string           `json:"add_to,omitempty"`         // where a missing package is written
	Sharing  Sharing          `json:"sharing"`                  // whether what is installed is good for the other copies (0012, R-19)
}

// Sharing is whether a recipe is shared, as far as can be seen from here, and how it is on each machine.
type Sharing struct {
	remote.Sharing
	Machines []SharedOn `json:"machines"`
}

// SharedOn is how it is on a machine that has already installed it for this folder.
type SharedOn struct {
	Peer string `json:"peer"`
	daemon.Shared
}

// RunnerState is how what a runner needs is on each machine.
type RunnerState struct {
	Runner   string         `json:"runner"`
	Command  string         `json:"command"`
	Recipes  []string       `json:"recipes,omitempty"`
	Values   []string       `json:"values,omitempty"` // the names of the ones set for the tests, never what they are
	Machines []MachineReady `json:"machines"`
}

type MachineReady struct {
	daemon.OnMachine
	Fix *Fix `json:"fix,omitempty"`
}

// Fix is what has to be done for something broken to work.
type Fix struct {
	Why   string   `json:"why,omitempty"`
	Where string   `json:"where"`
	Lines []string `json:"lines"`
}

// Recipe looks at the folder it is launched from.
func Recipe() (*FolderRecipe, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	if r, err := filepath.EvalSymlinks(cwd); err == nil {
		cwd = r
	}
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	known, err := repo.Load(cwd, cfg)
	if err != nil {
		return nil, err
	}
	r := &FolderRecipe{Languages: []LanguageNeed{}, Runners: []RunnerState{}}
	var last [][]string
	if err := Action("last_commands", map[string]string{"folder": cwd}, &last); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	cs := asCommands(last, cwd)
	launched := len(cs)
	for i, c := range append(cs, usualCommands(cwd, known.Config)...) {
		vars, argv := profile.Assignments(c.argv)
		for _, p := range profile.Parts(argv, c.cwd) {
			name := p.Runner
			if p.Kind == profile.Script {
				if name = profile.Script; p.Language == "" || i >= launched {
					continue // it needs nothing, or nobody sends it anywhere
				}
			}
			if seen[name] {
				continue
			}
			e := newExecution(cfg, known.Config, p.Dir, append(slices.Clone(vars), p.Vars...), recipe.Plain(p))
			seen[name] = true
			e.alias = profile.Alias(e.argv, e.vars, e.cwd, e.root)
			if e.recipes = e.recipesOf(); len(e.recipes) == 0 {
				if p.Language != "" && name != profile.Script {
					r.Unknown = append(r.Unknown, name)
				}
				continue
			}
			e.ped.Tools = profile.Tools(e.argv, e.cwd, e.root, recipe.Tools(e.recipes))
			e.ped.Requires = append(e.ped.Requires, profile.Needs(e.argv, e.cwd)...)
			e.needs()
			r.es = append(r.es, e)
			r.add(e, name)
		}
	}
	e := newExecution(cfg, known.Config, cwd, nil, []string{"true"})
	r.Project, r.Folder = e.ped.Project, e.folder()
	return r, r.Look()
}

type command struct {
	argv []string
	cwd  string
}

func asCommands(argvs [][]string, cwd string) (r []command) {
	for _, a := range argvs {
		r = append(r, command{a, cwd})
	}
	return r
}

// usualCommands are the ones a project says or that its files give away, for when nothing has been
// launched yet.
func usualCommands(cwd string, c *config.Project) (r []command) {
	if c != nil {
		for _, n := range slices.Sorted(maps.Keys(c.Tasks)) {
			argv, simple := shell.Split(strings.ReplaceAll(c.Tasks[n].Run, "{args}", ""))
			if !simple {
				argv = []string{"/bin/sh", "-c", c.Tasks[n].Run}
			}
			if len(argv) > 0 {
				r = append(r, command{argv, c.Root})
			}
		}
	}
	in := func(f string) bool { _, err := os.Stat(filepath.Join(cwd, f)); return err == nil }
	var p struct {
		Scripts map[string]string `json:"scripts"`
	}
	if b, err := os.ReadFile(filepath.Join(cwd, "package.json")); err == nil && json.Unmarshal(b, &p) == nil {
		for _, n := range slices.Sorted(maps.Keys(p.Scripts)) {
			r = append(r, command{[]string{"npm", "run", n}, cwd})
		}
	}
	if in("manage.py") {
		r = append(r, command{[]string{"python", "manage.py", "test"}, cwd})
	}
	if in("pytest.ini") || in("conftest.py") || in(".venv/bin/pytest") || in("venv/bin/pytest") {
		r = append(r, command{[]string{"pytest"}, cwd})
	}
	if in("pubspec.yaml") {
		argv := []string{"flutter", "test"}
		if profile.Pinned(cwd, repo.Of(cwd).Root).Version != "" {
			argv = append([]string{"fvm"}, argv...)
		}
		r = append(r, command{argv, cwd})
	}
	return r
}

// newExecution is one that is not going to run: only what it needs is looked at.
func newExecution(cfg config.Global, c *config.Project, cwd string, vars, argv []string) *execution {
	e := &execution{o: Options{MaxWait: -1}, s: NewOutput(false, true), cfg: cfg, projConfig: c, cwd: cwd, vars: vars, argv: argv, original: shell.Join(append(slices.Clone(vars), argv...))}
	e.class = profile.Classify(profile.Rules(cfg, c), argv, cwd)
	if c != nil {
		e.requires = slices.Clone(c.Project.Requires)
	}
	e.requires = append(e.requires, e.class.Requires...)
	e.censor = text.NewCensor(append(os.Environ(), vars...))
	e.locate()
	e.ped = e.request()
	return e
}

func (r *FolderRecipe) add(e *execution, runner string) {
	s := RunnerState{Runner: runner, Command: e.censor.Redact(e.original)}
	for _, v := range e.values() {
		n, _, _ := strings.Cut(v, "=")
		s.Values = append(s.Values, n)
	}
	for _, x := range e.recipes {
		if !slices.ContainsFunc(e.ped.Needs, func(n plan.Need) bool { return n.Recipe == x.ID }) {
			continue
		}
		s.Recipes = append(s.Recipes, x.ID)
		if slices.ContainsFunc(r.Languages, func(l LanguageNeed) bool { return l.ID == x.ID }) {
			continue
		}
		l := LanguageNeed{ID: x.ID, Language: x.Language, Folder: x.Dir, From: x.From, Python: x.Python, Flutter: x.Flutter, Steps: x.Steps, ByHand: x.ByHand, Others: x.Others}
		for _, p := range x.Steps {
			if i := slices.Index(p.Install, "-r"); i >= 0 && i+1 < len(p.Install) && l.AddTo == "" {
				l.AddTo = path.Join(p.Dir, p.Install[i+1])
			}
		}
		l.Sharing = r.sharing(e, x)
		r.Languages = append(r.Languages, l)
	}
	r.Runners = append(r.Runners, s)
}

func (r *FolderRecipe) sharing(e *execution, x recipe.Recipe) Sharing {
	var share *bool
	if e.projConfig != nil {
		share = e.projConfig.Dependencies.Share
	}
	s := Sharing{Sharing: remote.ShareOf(e.root, e.named, x, e.ped.Project, share), Machines: []SharedOn{}}
	if r.shared == nil {
		r.shared = []daemon.SharedOn{}
		_ = Action("shared", map[string]string{"copy": e.mirrorOf()}, &r.shared) // without it, the rest is still said
	}
	for _, m := range r.shared {
		if y, ok := m.Recipes[remote.NoteOf(x)]; ok {
			s.Machines = append(s.Machines, SharedOn{m.Peer, y})
		}
	}
	return s
}

// Look asks how all that is on the other machines.
func (r *FolderRecipe) Look() error {
	body := struct {
		Requests []*daemon.Request `json:"requests"`
	}{[]*daemon.Request{}}
	for _, e := range r.es {
		body.Requests = append(body.Requests, &e.ped)
	}
	var ms [][]daemon.OnMachine
	if err := Action("recipes", body, &ms); err != nil {
		return err
	}
	for i, e := range r.es {
		s := &r.Runners[i]
		s.Machines = []MachineReady{}
		for _, m := range ms[i] {
			s.Machines = append(s.Machines, MachineReady{m, r.fix(e, m)})
		}
	}
	return nil
}

var (
	noModule = regexp.MustCompile(`No module named '?([A-Za-z0-9_]+)`)
	noFile   = regexp.MustCompile(`(?:No such file or directory:?|ENOENT[^']*|cannot open) '?([^'\n]+)`)
	aName    = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]{2,}`)
)

// fix is the line that makes something broken work, if what came out says it.
func (r *FolderRecipe) fix(e *execution, m daemon.OnMachine) *Fix {
	if m.State != plan.Broken && m.State != plan.Unchecked {
		return nil
	}
	if m.Missing != "" {
		return &Fix{Where: "in a terminal of " + m.Peer, Lines: []string{howToInstall(m.Missing, m.System)}}
	}
	says := m.Cause + "\n" + string(m.Output)
	toml := ".trun.toml"
	if e.projConfig != nil && e.projConfig.Root != "" {
		if rel, err := filepath.Rel(e.root, filepath.Join(e.projConfig.Root, toml)); err == nil && filepath.IsLocal(rel) {
			toml = filepath.ToSlash(rel)
		}
	}
	// A name that is in a .env of here, which does not travel (R-7).
	named := map[string]bool{}
	for _, n := range aName.FindAllString(says, -1) {
		named[n] = true
	}
	for _, f := range e.envFiles() {
		var lack []string
		for _, n := range recipe.NamesIn(filepath.Join(e.root, filepath.FromSlash(f))) {
			if named[n] && !slices.Contains(lack, n) && (e.projConfig == nil || e.projConfig.Copy.Values[n] == "") {
				lack = append(lack, n)
			}
		}
		if len(lack) > 0 {
			slices.Sort(lack)
			return &Fix{Why: fmt.Sprintf("%s is in %s, which does not travel. Put a value that is only for tests", strings.Join(lack, ", "), f), Where: "in " + toml,
				Lines: []string{"[copy]", "values = { " + strings.Join(lack, ` = "…", `) + ` = "…" }`}}
		}
	}
	// A package put here by hand (R-4).
	if x := noModule.FindStringSubmatch(says); x != nil {
		for _, l := range r.Languages {
			if i := slices.IndexFunc(l.ByHand, func(p recipe.Package) bool { return recipe.SameName(p.Name, x[1]) }); i >= 0 && l.AddTo != "" {
				return &Fix{Why: l.ByHand[i].Name + " is installed here, but no file of the project asks for it", Where: "in " + l.AddTo, Lines: []string{l.ByHand[i].Name + "==" + l.ByHand[i].Here}}
			}
		}
	}
	// A file that git ignores.
	if x := noFile.FindStringSubmatch(says); x != nil {
		f := x[1]
		for _, dir := range []string{e.cwd, e.root} {
			rel, err := filepath.Rel(e.root, filepath.Join(dir, f))
			if err != nil || !filepath.IsLocal(rel) || filepath.IsAbs(f) {
				continue
			}
			if _, err := os.Stat(filepath.Join(e.root, rel)); err == nil && e.origin.Ignores(context.Background(), []string{filepath.ToSlash(rel)}) {
				return &Fix{Why: rel + " is here, but git ignores it and it does not travel", Where: "in " + toml, Lines: []string{"[copy]", fmt.Sprintf("include = [%q]", filepath.ToSlash(rel))}}
			}
		}
	}
	return nil
}

// envFiles are the .env there are from the folder of the command up to the project, and in those of
// its recipes, relative to it.
func (e *execution) envFiles() (r []string) {
	dirs := []string{}
	for d := e.cwd; ; d = filepath.Dir(d) {
		dirs = append(dirs, d)
		if d == e.root || d == filepath.Dir(d) || !strings.HasPrefix(d, e.root) {
			break
		}
	}
	for _, x := range e.recipes {
		dirs = append(dirs, filepath.Join(e.root, filepath.FromSlash(x.Dir)))
	}
	for _, d := range dirs {
		es, _ := os.ReadDir(d)
		for _, f := range es {
			if !strings.HasPrefix(f.Name(), ".env") || f.IsDir() {
				continue
			}
			if rel, err := filepath.Rel(e.root, filepath.Join(d, f.Name())); err == nil && !slices.Contains(r, filepath.ToSlash(rel)) {
				r = append(r, filepath.ToSlash(rel))
			}
		}
	}
	return r
}

// howToInstall something on a machine (R-5): trun says it and does not do it.
func howToInstall(what, system string) string {
	mac := system == "macos"
	if v, ok := strings.CutPrefix(what, "python"); ok {
		switch {
		case mac:
			return "brew install python" + strings.TrimSuffix("@"+v, "@")
		case v == "":
			return "sudo apt install python3 python3-venv"
		}
		return "sudo apt install python" + v + " python" + v + "-venv"
	}
	if v, ok := strings.CutPrefix(what, "flutter"); ok && plan.IsVersion(what) {
		return "fvm install " + v
	}
	lines := map[string][2]string{
		"node": {"brew install node", "sudo apt install nodejs npm"}, "npm": {"brew install node", "sudo apt install nodejs npm"}, "npx": {"brew install node", "sudo apt install nodejs npm"},
		"pnpm": {"brew install pnpm", "npm install -g pnpm"}, "yarn": {"brew install yarn", "npm install -g yarn"},
		"uv": {"brew install uv", "pipx install uv"}, "poetry": {"brew install poetry", "pipx install poetry"}, "pipenv": {"brew install pipenv", "pipx install pipenv"},
		"fvm":     {"curl -fsSL https://fvm.app/install.sh | bash", "curl -fsSL https://fvm.app/install.sh | bash"},
		"flutter": {"brew install --cask flutter", "sudo snap install flutter --classic"}, "dart": {"brew install --cask flutter", "sudo snap install flutter --classic"},
	}
	if l, ok := lines[what]; ok {
		if mac {
			return l[0]
		}
		return l[1]
	}
	if mac {
		return "brew install " + what
	}
	return "sudo apt install " + what
}

const (
	askTrialAgain = 2 * time.Second
	trialEnds     = 17 * time.Minute // it is cut off there after 15
)

// ErrNotPrepared: some machine could not even start.
var ErrNotPrepared = errors.New("it could not be tried")

// Prepare tries it now on that machine, or on all the others, and waits. say tells how it goes.
func (r *FolderRecipe) Prepare(ctx context.Context, peer string, say func(string)) error {
	type target struct{ key, name string }
	var to []target
	for _, s := range r.Runners {
		for _, m := range s.Machines {
			if t := (target{m.Key, m.Peer}); (peer == "" && m.Away == "" || strings.EqualFold(m.Peer, peer) || m.Key == peer) && !slices.Contains(to, t) {
				to = append(to, t)
			}
		}
	}
	switch {
	case len(r.Runners) == 0:
		return errors.New("nothing of this folder needs anything to be installed")
	case len(to) == 0 && peer != "":
		return fmt.Errorf("there is no other machine called %q", peer)
	case len(to) == 0:
		return errors.New("no other machine can try it now")
	}
	var all sync.WaitGroup
	var mu sync.Mutex
	var bad error
	for _, t := range to {
		all.Go(func() {
			for i, e := range r.es {
				err := e.prepareOn(ctx, t.key, func(s string) { say(t.name + ": " + r.Runners[i].Runner + ": " + s) })
				if err != nil {
					mu.Lock()
					bad = errors.Join(bad, fmt.Errorf("%s: %w", t.name, err))
					mu.Unlock()
					return
				}
			}
		})
	}
	all.Wait()
	return errors.Join(bad, r.Look())
}

func (e *execution) prepareOn(ctx context.Context, key string, say func(string)) error {
	before, err := e.on(key)
	if err != nil {
		return err
	}
	limit, told := time.Now().Add(time.Duration(e.cfg.Admission.MachineWaitS*float64(time.Second))), ""
	for {
		why, err := e.sendTrial(ctx, key, say)
		if err != nil {
			return err
		}
		if why == "" {
			break
		}
		if why != told {
			told = why
			say("it waits: " + why)
		}
		if time.Now().After(limit) {
			return fmt.Errorf("%w: %s", ErrNotPrepared, why)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(askTrialAgain):
		}
	}
	say("installing and checking")
	for limit = time.Now().Add(trialEnds); time.Now().Before(limit); {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
		m, err := e.on(key)
		if err != nil {
			return err
		}
		if m.Away != "" && m.State == "" {
			return errors.New(m.Away)
		}
		if m.State != "" && m.State != plan.Trying && !m.When.Equal(before.When) {
			return nil
		}
	}
	return fmt.Errorf("%w: it does not end", ErrNotPrepared)
}

// on is how what it needs is on a machine.
func (e *execution) on(key string) (r daemon.OnMachine, err error) {
	var ms [][]daemon.OnMachine
	if err := Action("recipes", map[string]any{"requests": []*daemon.Request{&e.ped}}, &ms); err != nil {
		return r, err
	}
	for _, m := range ms[0] {
		if m.Key == key {
			return m, nil
		}
	}
	return r, errors.New("it is no longer linked")
}

// sendTrial asks a machine to try it and sends it the copy. why is what it is waiting for, if it could
// not start.
func (e *execution) sendTrial(ctx context.Context, key string, say func(string)) (why string, err error) {
	c, err := open()
	if err != nil {
		return "", err
	}
	defer c.Close()
	m := e.petitionMsg("prepare")
	m.Key = key
	_ = c.SetDeadline(time.Now().Add(30 * time.Second))
	if err := c.Send(m); err != nil {
		return "", err
	}
	a, err := c.Receive()
	switch {
	case err != nil:
		return "", err
	case a.T == "waits":
		return a.Reason, nil
	case a.T != "ok":
		return "", errors.New(a.Error)
	}
	_ = c.SetDeadline(time.Time{})
	say("sending the copy")
	o := e.order(a.ID, a.Cores, e.argv)
	o.Values, o.Trial, o.WholeOnes = e.values(), &remote.Trial{Checks: e.checks}, true
	taken := false
	l := &remote.Launch{T: remote.NewPipe(c, c), Peer: key, Origin: e.origin, Order: o, Output: io.Discard, Error: io.Discard}
	l.OnPhase = func(f remote.Phase) {
		if f.Phase == remote.PhaseTaken {
			taken = true
			c.Close()
		}
	}
	if err := e.origin.Note(ctx, key, o.Copy); err != nil {
		return "", err
	}
	end, _, err := l.Run(ctx)
	switch {
	case taken:
		return "", nil
	case ctx.Err() != nil:
		return "", ctx.Err()
	case err == nil && end.Stage == "":
		return "", nil
	}
	return "", fmt.Errorf("the copy failed: %w", errors.Join(err, detail(end.Detail)))
}

func detail(s string) error {
	if s == "" {
		return nil
	}
	return errors.New(s)
}
