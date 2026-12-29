package remote

import (
	"context"
	"crypto/rand"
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
	"trun/internal/system"
)

// This file puts the dependencies of a copy in place (0007, R-5 and R-12). Nothing halfway or old
// is ever used: what there was is set aside before starting, and the note that says it is there is
// only written at the end.

// doneTask is the note of what is installed.
type doneTask struct {
	Fingerprint string   `json:"fingerprint"`
	Leaves      []string `json:"leaves,omitempty"` // dependency folders there were at the end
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
func (e *executor) noteDown(n map[string]doneTask) error {
	b, _ := json.Marshal(n)
	if err := os.WriteFile(e.notesFile()+".new", b, 0o600); err != nil {
		return err
	}
	return os.Rename(e.notesFile()+".new", e.notesFile())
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
	for i, r := range e.o.recipesOf() {
		if !valid(r) {
			continue
		}
		did, err := e.installOne(ctx, i, r)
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

func (e *executor) installOne(ctx context.Context, i int, r recipe.Recipe) (did bool, err error) {
	name, notes := which(r), e.notes()
	python := ""
	if r.Python != nil {
		if python = system.Python(r.Python.Version, e.pathOfHere()); python == "" {
			v := "python" + r.Python.Version
			return false, e.missing(v)
		}
	}
	for _, s := range r.Steps { // before anything that is there is set aside
		if v := e.noFlutter(s.Install, filepath.Join(e.folder, filepath.FromSlash(s.Dir))); v != "" {
			return false, e.missing(v)
		}
	}
	fingerprint := e.fingerprint(r, python)
	missing := func(n string) bool { // a job may have deleted it
		_, err := os.Stat(filepath.Join(e.d.Folder, filepath.FromSlash(n)))
		return err != nil
	}
	if x := notes[name]; x.Fingerprint == fingerprint && !e.o.FromScratch && !e.a.FromScratch && !slices.ContainsFunc(x.Leaves, missing) {
		return false, nil
	}
	e.supersede(notes, r, name)
	if err := e.setAside(ctx, r, name, notes); err != nil {
		return true, e.noCopy(err)
	}
	env := slices.Concat(e.env, []string{"CI=1", "HUSKY=0"})
	if r.Python != nil {
		environ := filepath.Join(e.folder, filepath.FromSlash(r.Python.Path))
		env = append(env, "VIRTUAL_ENV="+environ, "PATH="+filepath.Join(environ, "bin")+":"+process.ValueOf(env, "PATH"),
			"UV_PROJECT_ENVIRONMENT="+environ, "UV_PYTHON_DOWNLOADS=never", "POETRY_VIRTUALENVS_IN_PROJECT=true", "PIPENV_VENV_IN_PROJECT=1")
		if r.Python.Version != "" {
			env = append(env, "UV_PYTHON="+python)
		}
		if in, _ := filepath.Rel(filepath.FromSlash(r.Dir), filepath.FromSlash(r.Python.Path)); r.Steps[0].ToolName != "uv" { // uv makes its own
			done, err := e.step(ctx, fmt.Sprintf("-venv%d", i), r.Dir, []string{python, "-m", "venv", in}, "python"+r.Python.Version+" -m venv "+in, env)
			// Debian and Ubuntu leave what makes them in a package of its own. uv makes the same one.
			if !done && err == nil && needsPackage.Match(e.end.Output) && process.Find("uv", e.folder, env) != "" {
				if err := os.RemoveAll(environ); err != nil {
					return true, err
				}
				e.end.Stage, e.end.Code, e.end.Detail, e.end.Output = "", 0, "", nil
				done, err = e.step(ctx, fmt.Sprintf("-uv%d", i), r.Dir, []string{"uv", "venv", "--seed", "--python", python, in}, "uv venv --seed "+in, env)
			}
			if !done {
				return true, err
			}
		}
	}
	for j, s := range r.Steps {
		if done, err := e.step(ctx, fmt.Sprintf("-deps%d-%d", i, j), s.Dir, s.Install, strings.Join(s.Install, " "), env); !done {
			return true, err
		}
		if _, err := e.d.Installed(ctx); err != nil { // after each one: the next one may fail
			return true, e.noCopy(err)
		}
	}
	leaves, err := e.d.Dependencies(ctx)
	if err != nil {
		return true, e.noCopy(err)
	}
	if r.Python != nil && !missing(r.Python.Path) && !slices.Contains(leaves, path.Clean(r.Python.Path)+"/") {
		leaves = append(leaves, path.Clean(r.Python.Path)+"/") // it may have any name
	}
	notes[name] = doneTask{fingerprint, slices.DeleteFunc(leaves, func(n string) bool { return !ofRecipe(r, n) || claimed(notes, name, n) })}
	if err := e.noteDown(notes); err != nil {
		return true, e.noCopy(err)
	}
	return true, nil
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

// step runs one command of an installation. done is false if there is nothing left to do.
func (e *executor) step(ctx context.Context, unit, dir string, argv []string, line string, env []string) (done bool, err error) {
	_ = e.t.SendJSON(TPhase, Phase{Phase: PhaseInstalling, TextLine: line, SyncMS: e.end.SyncMS})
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
		fmt.Fprintf(h, "node %s", e.versionOfNode(filepath.Join(e.folder, filepath.FromSlash(r.Dir))))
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

func (e *executor) versionOfNode(dir string) string {
	n := process.Find("node", dir, e.env)
	if n == "" {
		return ""
	}
	ctx, end := context.WithTimeout(context.Background(), 5*time.Second)
	defer end()
	c := exec.CommandContext(ctx, n, "--version")
	c.Dir, c.Env = dir, e.env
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
// takes it for good. Renaming is immediate; deleting it goes on while the new one is installed.
func (e *executor) setAside(ctx context.Context, r recipe.Recipe, name string, notes map[string]doneTask) error {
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
	for _, d := range ds {
		if !ofRecipe(r, d) || claimed(notes, name, d) {
			continue
		}
		if err := SetAside(filepath.Join(e.d.Folder, filepath.FromSlash(d))); err != nil {
			return err
		}
	}
	return nil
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
	if err := os.MkdirAll(Aside(), 0o700); err != nil {
		return "", err
	}
	to = filepath.Join(Aside(), rand.Text())
	if err := os.Rename(folder, to); err != nil {
		if os.IsNotExist(err) {
			err = nil
		}
		return "", err
	}
	return to, nil
}

// Dependencies are the folders with what is installed in a copy, also those that only its notes
// name, such as a Python environment with another name.
func Dependencies(ctx context.Context, d mirror.Target) ([]string, error) {
	r, err := d.Dependencies(ctx)
	if err != nil {
		return nil, err
	}
	for _, x := range readNotes(d) {
		for _, l := range x.Leaves {
			if filepath.IsLocal(l) && !slices.Contains(r, l) {
				r = append(r, l)
			}
		}
	}
	return r, nil
}

// TakeOutDependencies takes those folders out of a copy, for them to be deleted. The note goes first:
// from then on, a job installs them whole (0007, R-12). Nobody may be using the copy.
func TakeOutDependencies(d mirror.Target, folders []string) (to []string, err error) {
	if err := os.Remove(Notes(d)); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	for _, f := range folders {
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
