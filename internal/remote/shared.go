package remote

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"trun/internal/mirror"
	"trun/internal/process"
	"trun/internal/recipe"
	"trun/internal/store"
	"trun/internal/system"
)

// This file puts in a copy what another one has already installed (0008).

// What is said while it is not the installer that is running.
const (
	saysReuses = "reusing dependencies"
	saysWaits  = "waiting for another job to install the same dependencies"
)

const askTurn = 100 * time.Millisecond

var tooLong = 10 * time.Minute // from then on, whoever waits for an installation makes its own (R-11)

// wanted is what a recipe needs and what it depends on.
type wanted struct {
	recipe      recipe.Recipe
	name        string // that of its note
	python      string
	fingerprint string // as 0007 makes it: the notes of an earlier version have only this one
	inputs      string // everything it depends on, except the Prisma files (R-2)
	prisma      string // those files, apart (R-9)
	sharing     Sharing
	earlier     bool // whoever asks has a version that only says the first fingerprint
}

// cached says whether what is installed is also in the cache of the tool, on the same disk (R-15).
func (w wanted) cached() bool {
	return slices.ContainsFunc(w.recipe.Steps, func(s recipe.Step) bool { return s.ToolName == "uv" })
}

// The variables that reach an installation from whoever sends the job, without being named (R-2).
var reaching = []string{"PATH", "LANG", "LC_ALL", "TZ"}

// forInstalling is the environment of an installation: that of this machine, and nothing of the
// command that would make it different for the other copies.
func (e *executor) forInstalling() []string {
	r := e.env
	if e.o.Project != "" {
		r = slices.Concat(e.a.Environ, e.own)
		for _, n := range reaching {
			if v := process.ValueOf(e.env, n); v != "" {
				r = append(r, n+"="+v)
			}
		}
		r = append(r, translate(e.o.Install, e.o.Root, e.folder)...)
	}
	return append(slices.Clone(r), "CI=1", "HUSKY=0")
}

// ofLanguage are the files of a project that change what a language installs, besides those of its
// recipe.
func ofLanguage(l, file string) bool {
	switch b := path.Base(file); b {
	case ".yarnrc.yml", ".yarnrc":
		return l != recipe.Python3
	case "uv.toml", "poetry.toml", "pip.conf", ".python-version":
		return l != recipe.Node
	}
	return l != recipe.Python3 && strings.Contains("/"+file, "/patches/")
}

func isPrisma(file string) bool {
	b := path.Base(file)
	return strings.HasSuffix(b, ".prisma") || strings.HasPrefix(b, "prisma.config.")
}

// wants works out what a recipe needs here.
func (e *executor) wants(r recipe.Recipe, python string, files []string) wanted {
	w := wanted{recipe: r, name: which(r), python: python, fingerprint: e.fingerprint(r, python), earlier: e.o.Project == ""}
	w.sharing = ShareOf(e.folder, files, r, e.o.Project, e.o.Share)
	h, p := sha256.New(), sha256.New()
	fmt.Fprintf(h, "%q %q", w.name, python)
	for _, s := range r.Steps {
		fmt.Fprintf(h, "%q %q", s.Dir, s.Install)
		for _, l := range slices.Concat(s.Lockfiles, s.Files) {
			if !isPrisma(l) {
				e.addFile(h, path.Join(filepath.ToSlash(s.Dir), l))
			}
		}
	}
	for _, f := range files {
		if ofLanguage(r.Language, f) {
			e.addFile(h, f)
		} else if isPrisma(f) {
			e.addFile(p, f)
		}
	}
	if r.Python != nil {
		v := r.Python.Version
		if v == "" { // whichever there is, and behind the same path there may be another one tomorrow
			v = system.VersionOf(python)
		}
		fmt.Fprintf(h, "%q %s", r.Python.Path, v)
	}
	in := filepath.Join(e.folder, filepath.FromSlash(r.Dir))
	if r.Language != recipe.Python3 { // of this machine, and not one that is installed in the copy
		fmt.Fprintf(h, "node %s", e.versionOfNode(in, append(e.forInstalling(), "PATH="+e.pathOfHere()), "-p", "process.version + process.arch"))
	}
	if r.Language == "" { // `install` of the configuration: it is not known what it uses
		fmt.Fprintf(h, "python %s", system.VersionOf(system.Python("", e.pathOfHere())))
	}
	for _, o := range w.sharing.outputs { // with another one, what was generated in this one would stay
		fmt.Fprintf(h, "output %q", o)
	}
	for _, v := range translate(e.o.Install, e.o.Root, ".") { // the folder of each copy does not tell them apart
		fmt.Fprintf(h, "%q", v)
		if _, x, _ := strings.Cut(v, "="); strings.HasPrefix(x, "./") { // but what is in a file of theirs does
			e.addFile(h, path.Clean(x))
		}
	}
	w.inputs, w.prisma = hex.EncodeToString(h.Sum(nil)[:12]), hex.EncodeToString(p.Sum(nil)[:12])
	return w
}

// key names what it needs in the store: the same on any copy of the project.
func (w wanted) key(project string) string {
	x := w.fingerprint // with its Prisma files
	if len(w.sharing.generate) > 0 {
		x = ""
	}
	h := sha256.Sum256(fmt.Appendf(nil, "%q %q %q %q", project, w.name, w.inputs, x))
	return hex.EncodeToString(h[:16])
}

// installed says whether that is what a note says there is.
func (w wanted) installed(x doneTask) bool {
	switch {
	case x.Inputs == "" || w.earlier: // of an earlier version, here or there (R-18)
		return x.Fingerprint == w.fingerprint
	case x.Inputs != w.inputs:
		return false
	case len(w.sharing.generate) > 0:
		return x.Prisma == w.prisma
	}
	return x.Fingerprint == w.fingerprint
}

// onlyGenerates says whether all that has changed are its Prisma files.
func (w wanted) onlyGenerates(x doneTask) bool {
	return len(w.sharing.generate) > 0 && x.Inputs == w.inputs && x.Prisma != w.prisma && x.Left != nil
}

// nested says whether one of two paths is inside the other; folders end in /.
func nested(a, b string) bool {
	a, b = strings.TrimSuffix(a, "/")+"/", strings.TrimSuffix(b, "/")+"/"
	return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
}

// surplus are the paths, besides its dependencies, that an installation must not find: what an
// earlier one generated, and what says that something is already compiled (R-4). What another
// recipe left stays.
func (e *executor) surplus(ctx context.Context, name string, notes map[string]doneTask) (r []string, err error) {
	ns, err := e.d.New(ctx)
	for _, n := range ns {
		b := path.Base(n)
		again := strings.HasSuffix(b, ".tsbuildinfo") || strings.HasPrefix(b, ".pnp.")
		if mirror.IsCache(n) && !again {
			continue
		}
		if !slices.ContainsFunc(sortedKeys(notes), func(k string) bool {
			return k != name && slices.ContainsFunc(slices.Concat(notes[k].Left, notes[k].Leaves), func(l string) bool { return nested(l, n) })
		}) {
			r = append(r, n)
		}
	}
	return r, err
}

// has been told to stop.
func (e *executor) halted() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stopped
}

func (e *executor) says(what string, waits bool) {
	_ = e.t.SendJSON(TPhase, Phase{Phase: PhaseInstalling, TextLine: what, Reuses: true, Waits: waits, SyncMS: e.end.SyncMS})
}

// turn gets what a recipe needs from the store, or the turn to install it. With neither, it is
// installed in the copy without waiting any more: another one failed, or has been at it for too long
// (R-11). broken is the one in the store that is no good.
func (e *executor) turn(ctx context.Context, key string, scratch bool, give func(store.Env) error) (l *store.Lock, done bool, broken string) {
	t0, waits := time.Now(), false
	for {
		if !scratch {
			if s := store.Share(key); s != nil {
				env, ok := store.Get(key)
				if !ok {
					s.Release()
				} else {
					err := give(env)
					s.Release()
					if err != nil {
						e.log("what is in the store could not be used: %v", err)
						if !errors.Is(err, store.ErrOfCopy) && !errors.Is(err, errGenerate) {
							broken = env.ID
						}
					}
					return nil, err == nil, broken
				}
			}
			if store.IsApart(key) != "" {
				return nil, false, ""
			}
		}
		if l = store.Take(key); l != nil {
			if _, ok := store.Get(key); ok && !scratch {
				l.Release()
				continue
			}
			l.Installing()
			return l, false, ""
		}
		if e.halted() || ctx.Err() != nil {
			return nil, false, ""
		}
		since := store.Since(key)
		if since.IsZero() {
			since = t0
		}
		if store.FailedAfter(key, t0) || time.Since(since) > tooLong {
			return nil, false, ""
		}
		if !waits && time.Since(t0) > askTurn {
			waits = true
			e.says(saysWaits, true)
		}
		time.Sleep(askTurn)
	}
}

func (e *executor) log(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "#%d, dependencies of %s: %s\n", e.o.ID, e.o.Copy, e.censor().Redact(fmt.Sprintf(format, args...)))
}

var errGenerate = errors.New("its code could not be generated")

// clones puts in the copy what the store has, and generates what depends on its Prisma files.
func (e *executor) clones(ctx context.Context, i int, w wanted, notes map[string]doneTask, env store.Env) error {
	e.says(saysReuses, false)
	before, err := e.d.New(ctx)
	if err != nil {
		return err
	}
	whole := len(w.sharing.generate) == 0 || env.Prisma == w.prisma
	undone, err := env.Give(e.folder, func(at string, p store.Path) error {
		return rehome(at, p.Name, env.Pythons, env.Folder, e.folder)
	})
	drop(undone)
	if err != nil {
		return err
	}
	x := doneTask{Fingerprint: w.fingerprint, Inputs: w.inputs, Prisma: w.prisma, Store: env.ID, Key: env.Key, Cloned: time.Now(), Bytes: env.Bytes, Packages: env.Packages, Cached: env.Cached}
	for _, p := range env.Left {
		if x.Left = append(x.Left, p.Name); p.Deps {
			x.Leaves = append(x.Leaves, p.Name)
		}
	}
	if !whole {
		if err := e.clears(ctx, w, notes, x.Left); err != nil || !e.generates(ctx, i, w, saysReuses+" · ") {
			return errors.Join(errGenerate, err, e.undoes(ctx, before)) // also what it has generated halfway
		}
	}
	if err := e.notesWhat(ctx, w.name, notes, x, before); err != nil {
		return err
	}
	store.Touch(env.Key)
	return nil
}

// notesWhat writes the note of what there is now in a copy, with everything that is new since before.
func (e *executor) notesWhat(ctx context.Context, name string, notes map[string]doneTask, x doneTask, before []string) error {
	if _, err := e.d.Installed(ctx); err != nil {
		return err
	}
	after, err := e.d.New(ctx)
	if err != nil {
		return err
	}
	x.Left = slices.DeleteFunc(after, func(n string) bool { return slices.Contains(before, n) })
	if x.Left == nil {
		x.Left = []string{} // without it, it would be the note of an earlier version
	}
	notes[name] = x
	return e.noteDown(notes)
}

// clears sets aside what Prisma generated from other files: what it no longer makes would stay. The rest
// that an installation left is not of Prisma, and nothing would make it again.
func (e *executor) clears(ctx context.Context, w wanted, notes map[string]doneTask, left []string) error {
	var generated []string
	for _, o := range w.sharing.outputs {
		for _, l := range left {
			if l = path.Clean(l); o != "" && inside(l, o) {
				generated = append(generated, o)
			} else if o != "" && inside(o, l) {
				generated = append(generated, l)
			}
		}
	}
	own, err := e.ownOf(ctx, w.name, notes, generated)
	for _, n := range own {
		err = errors.Join(err, SetAside(filepath.Join(e.d.Folder, filepath.FromSlash(n))))
	}
	return err
}

// undoes sets aside everything that is new since before.
func (e *executor) undoes(ctx context.Context, before []string) error {
	after, err := e.d.New(ctx)
	for _, n := range after {
		if !slices.Contains(before, n) {
			err = errors.Join(err, SetAside(filepath.Join(e.d.Folder, filepath.FromSlash(n))))
		}
	}
	return err
}

// generates runs again what makes code from the Prisma files. The error does not stop the job.
func (e *executor) generates(ctx context.Context, i int, w wanted, says string) bool {
	env := e.forInstalling()
	for j, g := range w.sharing.generate {
		_ = e.t.SendJSON(TPhase, Phase{Phase: PhaseInstalling, TextLine: says + strings.Join(g.argv, " "), Reuses: says != "", SyncMS: e.end.SyncMS})
		bin := filepath.Join(e.folder, filepath.FromSlash(g.dir), "node_modules", ".bin")
		x := append(slices.Clone(env), "PATH="+bin+":"+process.ValueOf(env, "PATH"))
		done, err := e.step(ctx, fmt.Sprintf("-generate%d-%d", i, j), g.dir, g.argv, strings.Join(g.argv, " "), x)
		if !done || err != nil {
			if !e.halted() && ctx.Err() == nil {
				e.log("%s failed there: %s", strings.Join(g.argv, " "), Why(string(e.end.Output)))
				e.end.Stage, e.end.Code, e.end.Detail, e.end.Output, e.end.Missing = "", 0, "", nil, ""
			}
			return false
		}
	}
	return true
}

// regenerates puts up to date a copy in which only the Prisma files have changed.
func (e *executor) regenerates(ctx context.Context, i int, w wanted, notes map[string]doneTask) (done bool, err error) {
	x := notes[w.name]
	delete(notes, w.name)
	if err := e.noteDown(notes); err != nil {
		return false, err
	}
	if err := e.clears(ctx, w, notes, x.Left); err != nil {
		return false, err
	}
	before, err := e.d.New(ctx)
	if err != nil {
		return false, err
	}
	before = slices.DeleteFunc(before, func(n string) bool { return slices.Contains(x.Left, n) })
	if !e.generates(ctx, i, w, saysReuses+" · ") {
		return false, e.undoes(ctx, before)
	}
	x.Fingerprint, x.Prisma = w.fingerprint, w.prisma
	return true, e.notesWhat(ctx, w.name, notes, x, before)
}

// compares swaps the packages that the store already has for a clone (R-20 and R-21).
func (e *executor) compares(leaves []string) []store.Package {
	ps, waiting := store.Swap(e.folder, store.Packages(e.folder, leaves, e.o.Cores))
	drop(waiting)
	return ps
}

// keeps stores what has just been installed, for the other copies (R-3). That it cannot does not
// stop the job.
func (e *executor) keeps(w wanted, notes map[string]doneTask, ps []store.Package, pythons []string) error {
	x := notes[w.name]
	if len(x.Left) == 0 {
		return nil // nothing to give: each copy finds out as fast
	}
	env := store.Env{Key: w.key(e.o.Project), ID: store.NewID(), Project: e.o.Project, Language: w.recipe.Language, Dir: w.recipe.Dir,
		Folder: e.folder, Prisma: w.prisma, Packages: ps, Pythons: pythons, Cached: x.Cached}
	for _, n := range x.Left {
		env.Left = append(env.Left, store.Path{Name: n, Deps: slices.ContainsFunc(x.Leaves, func(l string) bool { return nested(l, n) })})
	}
	env, old, err := store.Keep(env, e.folder)
	if old != "" {
		drop([]string{old})
	}
	if err != nil {
		e.log("they could not be kept for the other copies: %v", err)
		return nil
	}
	x.Store, x.Key, x.Cloned, x.Bytes = env.ID, env.Key, time.Now(), env.Bytes
	notes[w.name] = x
	return e.noteDown(notes)
}

// drop deletes, without waiting, what was set aside.
func drop(folders []string) {
	if len(folders) > 0 {
		go func() {
			for _, f := range folders {
				_ = mirror.Remove(f)
			}
		}()
	}
}

// halts ends a job that was told to stop while it was not running anything, as if it were installing.
func (e *executor) halts(line string) {
	e.end.Stage, e.end.Code, e.end.Detail = StageDeps, 128+int(syscall.SIGTERM), line
}
