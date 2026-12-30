package remote

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"trun/internal/config"
	"trun/internal/mirror"
	"trun/internal/process"
	"trun/internal/profile"
	"trun/internal/recipe"
	"trun/internal/store"
	"trun/internal/system"
)

// This file puts the dependencies of a copy in place (0007, R-5 and R-12). Nothing halfway or old
// is ever used: what there was is set aside before starting, and the note that says it is there is
// only written at the end.

// doneTask is the note of what is installed.
type doneTask struct {
	Fingerprint string   `json:"fingerprint"`
	Leaves      []string `json:"leaves,omitempty"` // dependency folders there were at the end

	// Since 0012. An earlier version ignores them, and leaves them out if it installs.
	Inputs   string          `json:"inputs,omitempty"`
	Prisma   string          `json:"prisma,omitempty"`
	Left     []string        `json:"left"`               // every path the installation left
	Store    string          `json:"store,omitempty"`    // the installation it is a clone of
	Key      string          `json:"key,omitempty"`      // its name in the store
	Cloned   time.Time       `json:"cloned,omitzero"`    // what has been written later is only of this copy
	Bytes    int64           `json:"bytes,omitempty"`    // what that installation takes up
	Packages []store.Package `json:"packages,omitempty"` // what it may have in common with others (R-22)
	Cached   bool            `json:"cached,omitempty"`   // uv keeps the same files in its cache
	Why      string          `json:"why,omitempty"`      // it is not shared
	Line     string          `json:"line,omitempty"`     // and what changes it
}

// Aside is where the dependencies that are no longer any good wait to be deleted.
func Aside() string { return config.Path("aside") }

// Notes is the file that says what is installed in a copy.
func Notes(d mirror.Target) string { return filepath.Join(d.Store, "dependencies.json") }

func (e *executor) notesFile() string { return Notes(e.d) }

func (e *executor) notes() map[string]doneTask { return readNotes(e.d) }

func readNotes(d mirror.Target) map[string]doneTask {
	r := map[string]doneTask{}
	if b, err := os.ReadFile(Notes(d)); err == nil {
		_ = json.Unmarshal(b, &r)
	}
	return r
}

// noteDown writes them whole or not at all.
func (e *executor) noteDown(n map[string]doneTask) error { return write(e.d, n) }

func write(d mirror.Target, n map[string]doneTask) error {
	b, _ := json.Marshal(n)
	if err := os.WriteFile(Notes(d)+".new", b, 0o600); err != nil {
		return err
	}
	return os.Rename(Notes(d)+".new", Notes(d))
}

// recipesOf the order. An earlier version of trun only sends loose installations: those of one
// folder are a single one.
func (o Order) recipesOf() (rs []recipe.Recipe) {
	if len(o.Recipes) > 0 {
		return o.Recipes
	}
	for _, s := range o.Deps {
		if i := slices.IndexFunc(rs, func(r recipe.Recipe) bool { return r.Dir == s.Dir }); i >= 0 {
			rs[i].Steps = append(rs[i].Steps, s)
		} else {
			rs = append(rs, recipe.Recipe{Dir: s.Dir, Steps: []recipe.Step{s}})
		}
	}
	return rs
}

// NoteOf is the name a recipe has in the notes of a copy.
func NoteOf(r recipe.Recipe) string { return which(r) }

// which names an installation: two of the same folder do not reinstall each other for ever.
func which(r recipe.Recipe) string {
	switch {
	case r.Python != nil:
		return "python " + path.Clean(r.Python.Path)
	case r.Language != "":
		return r.Language + " " + path.Clean(r.Dir)
	}
	var b strings.Builder
	b.WriteString(r.Dir)
	for _, s := range r.Steps {
		b.WriteString(" " + strings.Join(s.Install, " "))
	}
	return b.String()
}

// valid: whatever it says ends up in a path of this machine.
func valid(r recipe.Recipe) bool {
	return filepath.IsLocal(r.Dir) && (r.Python == nil || filepath.IsLocal(r.Python.Path) && path.Clean(r.Python.Path) != ".") && len(r.Steps) > 0 &&
		!slices.ContainsFunc(r.Steps, func(s recipe.Step) bool { return !filepath.IsLocal(s.Dir) || len(s.Install) == 0 })
}

// install puts in place the dependencies that are missing or have changed.
func (e *executor) install(ctx context.Context) error {
	t0, something := time.Now(), false
	rs := slices.DeleteFunc(slices.Clone(e.o.recipesOf()), func(r recipe.Recipe) bool { return !valid(r) })
	if len(rs) == 0 {
		return nil
	}
	files, err := e.d.Files(ctx)
	if err != nil {
		return e.noCopy(err)
	}
	if err := e.forgetsEarlier(rs, files); err != nil {
		return e.noCopy(err)
	}
	for i, r := range rs {
		did, err := e.installOne(ctx, i, r, files)
		if something = something || did; something {
			e.end.DepsMS = time.Since(t0).Milliseconds()
		}
		if err != nil || e.end.Stage != "" {
			e.end.Recipe = r.ID
			return err
		}
	}
	return nil
}

// missing says whether something installed is no longer there: a job may have deleted it.
func (e *executor) lacks(n string) bool {
	_, err := os.Stat(filepath.Join(e.d.Folder, filepath.FromSlash(n)))
	return err != nil
}

// forgetsEarlier removes the notes of an earlier version if something is going to be installed: it is
// not known what those installations left, and all of them have to be done again (R-4). It goes before
// the first recipe, or one that was good would lose what it generated when the next one is installed.
func (e *executor) forgetsEarlier(rs []recipe.Recipe, files []string) error {
	notes := e.notes()
	earlier := func(_ string, x doneTask) bool { return x.Left == nil }
	if !slices.ContainsFunc(sortedKeys(notes), func(n string) bool { return earlier(n, notes[n]) }) {
		return nil
	}
	if !slices.ContainsFunc(rs, func(r recipe.Recipe) bool {
		python, lacks := e.needs(r)
		w := e.wants(r, python, files)
		return lacks == "" && !e.has(w, notes[w.name])
	}) {
		return nil
	}
	maps.DeleteFunc(notes, earlier)
	return e.noteDown(notes)
}

// needs says with which Python a recipe is installed, and what it asks for that is not on this machine.
func (e *executor) needs(r recipe.Recipe) (python, lacks string) {
	if r.Python != nil {
		if python = system.Python(r.Python.Version, e.pathOfHere()); python == "" {
			return "", "python" + r.Python.Version
		}
	}
	for _, s := range r.Steps {
		if v := e.noFlutter(s.Install, filepath.Join(e.folder, filepath.FromSlash(s.Dir))); v != "" {
			return "", v
		}
	}
	return python, ""
}

func (e *executor) fromScratch() bool { return e.o.FromScratch || e.a.FromScratch }

// whole says whether what a note names is still there, and has to be used.
func (e *executor) whole(x doneTask) bool {
	return !e.fromScratch() && !slices.ContainsFunc(x.Leaves, e.lacks)
}

func (e *executor) has(w wanted, x doneTask) bool { return e.whole(x) && w.installed(x) }

// installOne puts in place what a recipe needs: it is already there, the store has it, or it is
// installed.
func (e *executor) installOne(ctx context.Context, i int, r recipe.Recipe, files []string) (did bool, err error) {
	python, lacks := e.needs(r) // before anything that is there is set aside
	if lacks != "" {
		return false, e.missing(lacks)
	}
	w, notes, scratch := e.wants(r, python, files), e.notes(), e.fromScratch()
	x := notes[w.name]
	if e.has(w, x) {
		if x.Key != "" {
			store.Touch(x.Key)
		}
		return false, nil
	}
	if e.whole(x) && w.onlyGenerates(x) {
		if done, err := e.regenerates(ctx, i, w, notes); done || err != nil || e.end.Stage != "" {
			if err != nil {
				err = e.noCopy(err)
			}
			return true, err
		}
	}
	e.supersede(notes, r, w.name)
	if err := e.setAside(ctx, r, w.name, notes, x.Left); err != nil {
		return true, e.noCopy(err)
	}
	can := !w.sharing.apart && store.Works(e.d.Folder)
	var turn *store.Lock
	broken := ""
	if can && w.sharing.Why == "" {
		var done bool
		turn, done, broken = e.turn(ctx, w.key(e.o.Project), scratch, func(env store.Env) error { return e.clones(ctx, i, w, notes, env) })
		if done {
			return true, nil
		}
		defer turn.Release()
		if e.halted() || ctx.Err() != nil {
			e.halts(saysWaits)
			return true, ctx.Err()
		}
		if scratch {
			turn.Apart("") // it may no longer be so
		}
		w.sharing.Why = store.IsApart(w.key(e.o.Project))
	}
	before, err := e.d.New(ctx)
	if err != nil {
		return true, e.noCopy(err)
	}
	altered, err := e.d.Altered(ctx)
	if err != nil {
		return true, e.noCopy(err)
	}
	since := time.Now()
	if done, err := e.runsSteps(ctx, i, w); !done {
		if turn != nil && !e.halted() && ctx.Err() == nil {
			turn.Failed()
		}
		return true, err
	}
	hidden := ""
	if can && w.sharing.Why == "" && slices.ContainsFunc(w.sharing.generate, func(g step) bool { return g.hides }) && !e.generates(ctx, i, w, "") {
		if e.halted() || ctx.Err() != nil {
			return true, ctx.Err()
		}
		hidden = "its code could not be generated, and its script goes on all the same"
	}
	leaves, err := e.leavesOf(ctx, r, w.name, notes)
	if err != nil {
		return true, e.noCopy(err)
	}
	x = doneTask{Fingerprint: w.fingerprint, Leaves: leaves, Inputs: w.inputs, Prisma: w.prisma, Cached: w.cached()}
	if can {
		x.Packages = e.compares(leaves)
	}
	if err := e.notesWhat(ctx, w.name, notes, x, before); err != nil {
		return true, e.noCopy(err)
	}
	if x = notes[w.name]; can && w.sharing.Why == "" {
		if turn == nil { // it did not have the turn: it keeps it if nobody else has done it
			if turn = e.takes(w.key(e.o.Project), scratch || broken != ""); turn != nil {
				defer turn.Release()
			}
		}
		var pythons []string
		if w.sharing.Why, err = e.changes(ctx, altered, before, since); w.sharing.Why == "" {
			w.sharing.Why = hidden
		}
		if w.sharing.Why == "" && err == nil {
			pythons, w.sharing.Why = tied(e.folder, r, x.Left)
			turn.Apart(w.sharing.Why) // it is so for any copy, and nobody has to wait to find out
		} else if turn.Failed(); err != nil { // whoever waits installs its own
			return true, e.noCopy(err)
		}
		if now, there := store.Get(w.key(e.o.Project)); w.sharing.Why == "" && turn != nil && (scratch || !there || now.ID == broken) {
			if err := e.keeps(w, notes, x.Packages, pythons); err != nil {
				return true, e.noCopy(err)
			}
		}
	}
	if x = notes[w.name]; w.sharing.Why != "" {
		x.Why, x.Line = e.censor().Redact(w.sharing.Why), w.sharing.Line
		notes[w.name] = x
		if err := e.noteDown(notes); err != nil {
			return true, e.noCopy(err)
		}
	}
	return true, nil
}

// changes says whether installing has changed something that was already there: of the code, which is of
// this copy, or in a folder that would not go with the rest.
func (e *executor) changes(ctx context.Context, altered, before []string, since time.Time) (why string, err error) {
	now, err := e.d.Altered(ctx)
	for _, n := range now {
		if !slices.Contains(altered, n) {
			return "installing it changes " + n + ", which is in git", err
		}
	}
	for _, n := range before {
		if system.ChangedSince(filepath.Join(e.d.Folder, filepath.FromSlash(n)), since) {
			return "installing it writes in " + n + ", which was already there", err
		}
	}
	return "", err
}

// takes is the lock of an environment, if it is free. To replace one that is no good it waits a little
// for whoever is reading it.
func (e *executor) takes(key string, insists bool) *store.Lock {
	for limit := time.Now().Add(5 * time.Second); ; time.Sleep(askTurn) {
		if l := store.Take(key); l != nil || !insists || e.halted() || time.Now().After(limit) {
			return l
		}
	}
}

// runsSteps runs the installer. done is false if there is nothing left to do.
func (e *executor) runsSteps(ctx context.Context, i int, w wanted) (done bool, err error) {
	r, python, env := w.recipe, w.python, e.forInstalling()
	if r.Python != nil {
		environ := filepath.Join(e.folder, filepath.FromSlash(r.Python.Path))
		env = append(env, "VIRTUAL_ENV="+environ, "PATH="+filepath.Join(environ, "bin")+":"+process.ValueOf(env, "PATH"),
			"UV_PROJECT_ENVIRONMENT="+environ, "UV_PYTHON_DOWNLOADS=never", "POETRY_VIRTUALENVS_IN_PROJECT=true", "PIPENV_VENV_IN_PROJECT=1")
		if r.Python.Version != "" {
			env = append(env, "UV_PYTHON="+python)
		}
		if in, _ := filepath.Rel(filepath.FromSlash(r.Dir), filepath.FromSlash(r.Python.Path)); r.Steps[0].ToolName != "uv" { // uv makes its own
			done, err := e.installs(ctx, fmt.Sprintf("-venv%d", i), r.Dir, []string{python, "-m", "venv", in}, "python"+r.Python.Version+" -m venv "+in, env)
			// Debian and Ubuntu leave what makes them in a package of its own. uv makes the same one.
			if !done && err == nil && needsPackage.Match(e.end.Output) && process.Find("uv", e.folder, env) != "" {
				if err := os.RemoveAll(environ); err != nil {
					return false, err
				}
				e.end.Stage, e.end.Code, e.end.Detail, e.end.Output = "", 0, "", nil
				done, err = e.installs(ctx, fmt.Sprintf("-uv%d", i), r.Dir, []string{"uv", "venv", "--seed", "--python", python, in}, "uv venv --seed "+in, env)
			}
			if !done {
				return false, err
			}
		}
	}
	for j, s := range r.Steps {
		if done, err := e.installs(ctx, fmt.Sprintf("-deps%d-%d", i, j), s.Dir, s.Install, strings.Join(s.Install, " "), env); !done {
			return false, err
		}
		if _, err := e.d.Installed(ctx); err != nil { // after each one: the next one may fail
			return false, e.noCopy(err)
		}
	}
	return true, nil
}

// leavesOf are the dependency folders a recipe has in the copy.
func (e *executor) leavesOf(ctx context.Context, r recipe.Recipe, name string, notes map[string]doneTask) ([]string, error) {
	leaves, err := e.d.Dependencies(ctx)
	if r.Python != nil && !e.lacks(r.Python.Path) && !slices.Contains(leaves, path.Clean(r.Python.Path)+"/") {
		leaves = append(leaves, path.Clean(r.Python.Path)+"/") // it may have any name
	}
	return slices.DeleteFunc(leaves, func(n string) bool { return !ofRecipe(r, n) || claimed(notes, name, n) }), err
}

// needsPackage is what Python says in Debian and Ubuntu when it cannot make an environment.
var needsPackage = regexp.MustCompile(`(?m)ensurepip is not\s[\s\S]*^\s+(apt(?:-get)? install \S+)`)

// pathOfHere is the PATH without the folders of the copy: an environment is not made with the Python
// of the one that is there, which is taken out of the way first.
func (e *executor) pathOfHere() string {
	ds := filepath.SplitList(process.ValueOf(e.env, "PATH"))
	return strings.Join(slices.DeleteFunc(ds, func(d string) bool {
		return slices.ContainsFunc([]string{e.folder, e.d.Folder}, func(f string) bool { rel, err := filepath.Rel(f, d); return err == nil && filepath.IsLocal(rel) })
	}), string(filepath.ListSeparator))
}

// installs is a step of what the machine installs, which it says.
func (e *executor) installs(ctx context.Context, unit, dir string, argv []string, line string, env []string) (done bool, err error) {
	_ = e.t.SendJSON(TPhase, Phase{Phase: PhaseInstalling, TextLine: line, SyncMS: e.end.SyncMS})
	return e.step(ctx, unit, dir, argv, line, env)
}

// step runs one command of an installation. done is false if there is nothing left to do.
func (e *executor) step(ctx context.Context, unit, dir string, argv []string, line string, env []string) (done bool, err error) {
	in := filepath.Join(e.folder, filepath.FromSlash(dir))
	if process.Find(argv[0], in, env) == "" {
		return false, e.missing(argv[0])
	}
	stdout := &queue{max: maxInstallOutput}
	w := NewPaths(stdout, e.o.Root, e.folder, e.d.Folder)
	code, err := e.launch(ctx, process.Options{Argv: append(e.limit(unit), argv...), Dir: in, Env: env, Output: w, Error: w, Terminal: process.Terminal{Together: true}})
	if err != nil {
		return false, err
	}
	w.Drain()
	if code == 0 {
		return true, nil
	}
	e.end.Stage, e.end.Code, e.end.Detail, e.end.Output = StageDeps, code, line, stdout.final()
	if code == 127 {
		e.end.Missing = whoIsMissing(stdout.final())
	}
	return false, nil
}

// noFlutter says which version of Flutter a command would ask fvm for and is not here, by what the copy
// pins: fvm would download it on its own (0008, R-4). Empty if none.
func (e *executor) noFlutter(argv []string, dir string) string {
	for _, d := range profile.Fvm(argv, dir) {
		if v := profile.Pinned(d, e.folder).Version; !slices.Contains(system.Flutters(e.env), v) {
			return profile.FlutterTool(v)
		}
	}
	return ""
}

// fingerprint is what an installation depends on: its commands, its files, the environment of
// Python, the version of Python or Node of this machine and that of Flutter the copy pins.
func (e *executor) fingerprint(r recipe.Recipe, python string) string {
	h := sha256.New()
	for _, s := range r.Steps {
		fmt.Fprintf(h, "%q %q", s.Dir, s.Install)
		for _, l := range slices.Concat(s.Lockfiles, s.Files) {
			e.addFile(h, path.Join(filepath.ToSlash(s.Dir), l))
		}
		for _, d := range profile.Fvm(s.Install, filepath.Join(e.folder, filepath.FromSlash(s.Dir))) {
			fmt.Fprintf(h, "flutter %s", profile.Pinned(d, e.folder).Version)
		}
	}
	if r.Flutter != "" {
		fmt.Fprintf(h, "flutter %s", r.Flutter)
	}
	if r.Python != nil {
		fmt.Fprintf(h, "%q %q %s", r.Python.Path, python, r.Python.Version)
	}
	if r.Language == recipe.Node {
		fmt.Fprintf(h, "node %s", e.versionOfNode(filepath.Join(e.folder, filepath.FromSlash(r.Dir)), e.forInstalling(), "--version")) // as the notes of an earlier version say it
	}
	return hex.EncodeToString(h.Sum(nil)[:12])
}

func (e *executor) addFile(h hash.Hash, f string) {
	if !filepath.IsLocal(f) {
		return
	}
	b, err := os.ReadFile(filepath.Join(e.folder, filepath.FromSlash(f)))
	fmt.Fprintf(h, "%s %t %d %s", f, err == nil, len(b), b)
}

// versionOfNode is that of the one that installs, which may not be the one the command uses.
func (e *executor) versionOfNode(dir string, env []string, asks ...string) string {
	n := process.Find("node", dir, env)
	if n == "" {
		return ""
	}
	ctx, end := context.WithTimeout(context.Background(), 20*time.Second) // a machine with a lot to do
	defer end()
	c := exec.CommandContext(ctx, n, asks...)
	c.Dir, c.Env = dir, env
	b, _ := c.Output()
	return strings.TrimSpace(string(b))
}

// supersede removes the notes that no longer say what is there. An `install` of the configuration,
// and the installations of an earlier version of trun, put everything in their folder: it is not
// known what belongs to each language, so none of those notes holds next to one by language. The
// ones an earlier version asks for one by one do hold next to each other.
func (e *executor) supersede(notes map[string]doneTask, r recipe.Recipe, name string) {
	d := path.Clean(filepath.ToSlash(r.Dir))
	maps.DeleteFunc(notes, func(k string, x doneTask) bool {
		language, _, _ := strings.Cut(k, " ")
		loose := isLoose(language)
		switch {
		case k == name || loose && len(e.o.Recipes) == 0:
			return false
		case r.Language != "":
			return loose
		}
		return d == "." || slices.ContainsFunc(x.Leaves, func(l string) bool { return strings.HasPrefix(l, d+"/") })
	})
}

// installsItself removes the notes of what a command is going to install: what it leaves may be
// halfway, or something else (R-12). They are the ones there were, and whole says whether they hold
// again if it ends well.
func (e *executor) installsItself(argv []string, dir string) (notes map[string]doneTask, whole bool) {
	ls, whole := profile.Installs(argv, dir)
	notes = e.notes()
	left := maps.Clone(notes)
	maps.DeleteFunc(left, func(k string, _ doneTask) bool {
		l, _, _ := strings.Cut(k, " ")
		return len(ls) > 0 && (slices.Contains(ls, l) || isLoose(l))
	})
	if len(left) == len(notes) {
		return nil, false
	}
	if e.noteDown(left) != nil {
		_ = os.Remove(e.notesFile())
	}
	return notes, whole
}

// isLoose says whether a note is not of one language.
func isLoose(l string) bool {
	return !slices.Contains([]string{recipe.Python3, recipe.Node, recipe.Dart}, l)
}

// setAside removes the note and takes out of the way what that installation left, so that nobody
// takes it for good, whatever its name. Renaming is immediate; deleting it goes on while the new one is
// installed.
func (e *executor) setAside(ctx context.Context, r recipe.Recipe, name string, notes map[string]doneTask, left []string) error {
	delete(notes, name)
	if err := e.noteDown(notes); err != nil {
		return err
	}
	ds, err := e.d.Dependencies(ctx)
	if err != nil {
		return err
	}
	if r.Python != nil && !slices.Contains(ds, path.Clean(r.Python.Path)+"/") {
		ds = append(ds, path.Clean(r.Python.Path)+"/")
	}
	ds = slices.DeleteFunc(ds, func(d string) bool { return !ofRecipe(r, d) || claimed(notes, name, d) })
	more, err := e.surplus(ctx, name, notes)
	if err != nil {
		return err
	}
	left, err = e.ownOf(ctx, name, notes, left)
	if err != nil {
		return err
	}
	for _, d := range slices.Concat(ds, more, left) {
		if err := SetAside(filepath.Join(e.d.Folder, filepath.FromSlash(d))); err != nil {
			return err
		}
	}
	return nil
}

// ownOf is what there is of a recipe in some paths of the copy: in another branch, git may have something
// in there, and so may another recipe.
func (e *executor) ownOf(ctx context.Context, name string, notes map[string]doneTask, paths []string) (r []string, err error) {
	if len(paths) == 0 {
		return nil, nil
	}
	var others []string
	for k, x := range notes {
		if k != name {
			others = slices.Concat(others, x.Left, x.Leaves)
		}
	}
	var without func(n string)
	without = func(n string) {
		has := false
		for _, o := range others {
			if o = path.Clean(o); inside(o, n) {
				return
			}
			has = has || inside(n, o)
		}
		if !has {
			r = append(r, n)
			return
		}
		es, _ := os.ReadDir(filepath.Join(e.d.Folder, filepath.FromSlash(n)))
		for _, x := range es {
			without(path.Join(n, x.Name()))
		}
	}
	ns, err := e.d.New(ctx)
	for _, n := range ns {
		n = path.Clean(n)
		for _, p := range paths {
			if p = path.Clean(p); inside(p, n) {
				without(n)
			} else if inside(n, p) && !e.lacks(p) {
				without(p)
			}
		}
	}
	return r, err
}

// SetAside renames a folder out of its copy and starts to delete it. That it is not there is not
// an error.
func SetAside(folder string) error {
	to, err := TakeOut(folder)
	if to != "" {
		go func() { _ = mirror.Remove(to) }()
	}
	return err
}

// TakeOut renames a folder out of its copy and says where it waits to be deleted. That it is not
// there is not an error. One that is reached through a link out of the folder of trun belongs to
// the person (R-21).
func TakeOut(folder string) (to string, err error) {
	parent, err := filepath.EvalSymlinks(filepath.Dir(folder))
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !slices.ContainsFunc([]string{"work", "mirrors", "objects"}, func(n string) bool {
		d, err := filepath.EvalSymlinks(config.Path(n)) // it may be a link itself, to another disk
		rel, err2 := filepath.Rel(d, parent)
		return err == nil && err2 == nil && filepath.IsLocal(rel)
	}) {
		return "", fmt.Errorf("%s is outside the copy, through a link", filepath.Base(folder))
	}
	return store.Aside(folder)
}

// Part is what a recipe has installed in a copy.
type Part struct {
	Name     string // that of its note; empty, what none of them names
	Paths    []string
	Store    string // the installation it is a clone of
	Cloned   time.Time
	Bytes    int64 // everything in it
	Own      int64 // what has been written there since it was cloned
	Base     int64 // what that installation takes up
	Packages []store.Package
	Cached   bool   // deleting it may free less: uv keeps part of it
	Why      string // it is not shared
	Line     string // and what changes it
}

// PartsOf says what the notes of a copy say.
func PartsOf(d mirror.Target) (r []Part) {
	notes := readNotes(d)
	for _, n := range sortedKeys(notes) {
		x := notes[n]
		p := Part{Name: n, Store: x.Store, Cloned: x.Cloned, Base: x.Bytes, Packages: x.Packages, Cached: x.Cached, Why: x.Why, Line: x.Line}
		for _, l := range slices.Concat(x.Leaves, x.Left) {
			if filepath.IsLocal(l) && !slices.ContainsFunc(p.Paths, func(y string) bool { return nested(l, y) }) {
				p.Paths = append(p.Paths, l)
			}
		}
		r = append(r, p)
	}
	return r
}

// Installed are the parts of a copy, with what each one takes up.
func Installed(ctx context.Context, d mirror.Target) ([]Part, error) {
	all, err := d.Dependencies(ctx)
	if err != nil {
		return nil, err
	}
	r := PartsOf(d)
	loose := Part{}
	for _, f := range all {
		if !slices.ContainsFunc(r, func(p Part) bool { return slices.ContainsFunc(p.Paths, func(y string) bool { return nested(f, y) }) }) {
			loose.Paths = append(loose.Paths, f)
		}
	}
	r = slices.DeleteFunc(append(r, loose), func(p Part) bool { return len(p.Paths) == 0 })
	for i := range r {
		if r[i].Store == "" { // a job may have deleted some
			r[i].Packages = slices.DeleteFunc(r[i].Packages, func(p store.Package) bool {
				_, err := os.Lstat(filepath.Join(d.Folder, filepath.FromSlash(p.Path)))
				return err != nil
			})
		}
		for _, f := range r[i].Paths {
			all, own := system.Written(filepath.Join(d.Folder, filepath.FromSlash(f)), r[i].Cloned)
			r[i].Bytes, r[i].Own = r[i].Bytes+all, r[i].Own+own
		}
	}
	return r, nil
}

// TakeOutPart takes that out of a copy, for it to be deleted. Its note goes first: from then on, a
// job puts it in place whole (0007, R-12). Nobody may be using the copy.
func TakeOutPart(d mirror.Target, p Part) (to []string, err error) {
	notes := readNotes(d)
	if delete(notes, p.Name); len(notes) > 0 {
		err = write(d, notes)
	} else if err = os.Remove(Notes(d)); os.IsNotExist(err) {
		err = nil
	}
	if err != nil {
		return nil, err
	}
	for _, f := range p.Paths {
		x, err := TakeOut(filepath.Join(d.Folder, filepath.FromSlash(f)))
		if x != "" {
			to = append(to, x)
		}
		if err != nil {
			return to, err
		}
	}
	return to, nil
}

// DropAside deletes what was set aside and whoever did it did not get to delete: nobody uses any of
// it again.
func DropAside() {
	es, _ := os.ReadDir(Aside())
	for _, x := range es {
		_ = mirror.Remove(filepath.Join(Aside(), x.Name()))
	}
}

// ofRecipe says whether a dependency folder is one of those a recipe installs.
func ofRecipe(r recipe.Recipe, folder string) bool {
	folder = path.Clean(folder)
	if r.Python != nil {
		return folder == path.Clean(r.Python.Path)
	}
	if d := path.Clean(filepath.ToSlash(r.Dir)); d != "." && !strings.HasPrefix(folder, d+"/") {
		return false
	}
	switch n := path.Base(folder); r.Language {
	case recipe.Node:
		return n == "node_modules" || n == ".yarn"
	case recipe.Dart:
		return n == ".dart_tool"
	}
	return true
}

// claimed says whether that folder belongs to another installation of the same copy.
func claimed(notes map[string]doneTask, name, folder string) bool {
	for k, x := range notes {
		if k != name && slices.Contains(x.Leaves, folder) {
			return true
		}
	}
	return false
}
