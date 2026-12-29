package mirror

import (
	"context"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

// Dependencies and caches: they are not copied, and at the target they are kept between jobs
// (R-12).
var caches = []string{"node_modules", ".venv", "venv", ".tox", ".nox", "__pycache__", "*.pyc", "*.egg-info", ".eggs",
	".pytest_cache", ".mypy_cache", ".ruff_cache", ".hypothesis", ".cache", ".parcel-cache", ".turbo", ".nx", ".vite", ".vitest", ".jest-cache",
	".eslintcache", ".stylelintcache", "*.tsbuildinfo", "next-env.d.ts", ".pnpm-store", ".yarn", ".pnp.*", ".angular",
	".dart_tool", ".flutter-plugins", ".flutter-plugins-dependencies", ".packages", ".gradle", "Pods", "target", "vendor", ".bundle"}

// In a folder without git nobody knows whether these are dependencies or code that is needed.
var doubtful = []string{"vendor", "Pods", ".yarn", ".bundle", "target"}

// What a package manager installs, which does not come back on its own.
var dependencies = []string{"node_modules", ".venv", "venv", "vendor", "Pods", ".dart_tool", ".yarn", ".bundle"}

// IsCache says whether a path is a dependency or a cache, by its name.
func IsCache(file string) bool {
	file = strings.TrimSuffix(file, "/")
	if strings.HasSuffix("/"+file, "/.next/cache") {
		return true
	}
	n := path.Base(file)
	return slices.ContainsFunc(caches, func(p string) bool { ok, _ := path.Match(p, n); return ok })
}

// Target is the copy of a folder of another machine.
type Target struct {
	Store  string // its own repository
	Folder string // where the job runs
}

const refLast = "refs/trun/last"

func (d Target) git() git { return git{d.Store, d.Folder} }

// installed stores which files the installation of dependencies left.
func (d Target) installed() string { return filepath.Join(d.Store, "installed") }

// Latest is the copy already there; empty if none.
func (d Target) Latest(ctx context.Context) string {
	b, err := git{dir: d.Store}.do(ctx, "rev-parse", "-q", "--verify", refLast)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// Forget starts from scratch: the next copy arrives whole. The dependencies stay.
func (d Target) Forget() error {
	b, _ := os.ReadFile(d.installed())
	err := os.RemoveAll(d.Store)
	if len(b) > 0 && err == nil {
		if err = os.MkdirAll(d.Store, 0o700); err == nil {
			err = os.WriteFile(d.installed(), b, 0o600)
		}
	}
	return err
}

// Receive stores what Pack sends.
func (d Target) Receive(ctx context.Context, r io.Reader, excludes string) error {
	g := git{dir: d.Store}
	if err := g.prepare(ctx, excludes); err != nil {
		return err
	}
	_, err := runCmd(g.order(ctx, "index-pack", "--stdin", "--fix-thin"), r)
	return err
}

// Put leaves the folder as in the origin, without what the previous job left and with the
// dependencies and caches that were already there.
func (d Target) Put(ctx context.Context, commit, excludes string) error {
	if err := os.MkdirAll(d.Folder, 0o700); err != nil {
		return err
	}
	g := d.git()
	release, err := g.lockFile(ctx)
	if err != nil {
		return err
	}
	defer release()
	if err := g.prepare(ctx, excludes); err != nil {
		return err
	}
	if _, err := g.do(ctx, "read-tree", "--reset", "-u", commit); err != nil {
		return err
	}
	leaves := d.OfInstall()
	present, err := g.list(ctx, "ls-files", "-o", "--directory")
	if err != nil {
		return err
	}
	for _, n := range present {
		if !IsCache(n) && !slices.Contains(leaves, n) {
			if err := erase(filepath.Join(d.Folder, filepath.FromSlash(n))); err != nil {
				return err
			}
		}
	}
	_, err = g.do(ctx, "update-ref", refLast, commit)
	return err
}

// Repository leaves in the folder a disposable git of its own, rebuilt for each job: the files
// of the copy and no commits, so that whatever looks at the history fails instead of answering
// something else (RF-37). What the job does to it does not reach the store. Without a branch,
// the folder does not use git on its machine, and neither does it here.
func (d Target) Repository(branch, excludes string) error {
	g := filepath.Join(d.Folder, ".git")
	if err := Remove(g); err != nil || branch == "" {
		return err
	}
	if !strings.HasPrefix(branch, "refs/heads/") || strings.ContainsFunc(branch, unicode.IsControl) {
		branch = noBranch
	}
	for n, c := range map[string]string{
		"HEAD":                    "ref: " + branch + "\n",
		"config":                  mirrorConfig,
		"info/exclude":            excludes,
		"info/attributes":         withoutFilters,
		"objects/info/alternates": filepath.Join(d.Store, "objects") + "\n",
	} {
		f := filepath.Join(g, filepath.FromSlash(n))
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(f, []byte(c), 0o600); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Join(g, "refs", "heads"), 0o700); err != nil {
		return err
	}
	index := filepath.Join(d.Store, "index")
	st, err := os.Stat(index)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(index)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(g, "index"), b, 0o600); err != nil {
		return err
	}
	// With its date: that is how git knows which files it has to read again.
	return os.Chtimes(filepath.Join(g, "index"), st.ModTime(), st.ModTime())
}

// Names, as they are on disk, and without leaving a git watcher running.
const mirrorConfig = `[core]
	repositoryformatversion = 0
	bare = false
	filemode = true
	ignorecase = false
	precomposeunicode = false
	fsmonitor = false
	untrackedCache = false
`

// Installed records what the installation has just left, so as not to delete it next time. It
// returns the dependency folders there are: if one is missing, it will have to be repeated.
func (d Target) Installed(ctx context.Context) (deps []string, err error) {
	present, err := d.New(ctx)
	if err != nil {
		return nil, err
	}
	return onlyDependencies(present), os.WriteFile(d.installed(), []byte(strings.Join(present, "\x00")+"\x00"), 0o600)
}

// Dependencies are the folders of the copy with what a package manager installs, those of its
// workspaces included.
func (d Target) Dependencies(ctx context.Context) ([]string, error) {
	present, err := d.New(ctx)
	return onlyDependencies(present), err
}

// Files are the ones that arrived with the copy.
func (d Target) Files(ctx context.Context) ([]string, error) { return d.git().list(ctx, "ls-files") }

// New are the paths that did not arrive with the copy, whatever they are: a whole folder ends in /.
func (d Target) New(ctx context.Context) ([]string, error) {
	return d.git().list(ctx, "ls-files", "-o", "--directory")
}

// Altered are the files that arrived with the copy and are no longer the same.
func (d Target) Altered(ctx context.Context) ([]string, error) {
	_, _ = d.git().do(ctx, "update-index", "-q", "--refresh")
	return d.git().list(ctx, "diff-files", "--name-only")
}

func onlyDependencies(ns []string) (r []string) {
	for _, n := range ns {
		if strings.HasSuffix(n, "/") && slices.Contains(dependencies, path.Base(n)) {
			r = append(r, n)
		}
	}
	return r
}

// OfInstall are the files and folders the installation left, the latter with a trailing slash.
func (d Target) OfInstall() []string {
	b, _ := os.ReadFile(d.installed())
	return zeros(b)
}

// Left is what a job changed in its copy, not counting dependencies or caches.
type Left struct {
	Changed []string // git tracks them, or they travelled because they were declared
	Added   []string // git would see them as new; a whole folder ends in /
	Ignored []string // new, but ignored
}

// Look compares the folder with the copy that was put there.
func (d Target) Look(ctx context.Context) (r Left, err error) {
	g := d.git()
	_, _ = g.do(ctx, "update-index", "-q", "--refresh") // without this, a file that was only touched would show up as changed
	if r.Changed, err = g.list(ctx, "diff-files", "--name-only"); err != nil {
		return r, err
	}
	leaves := d.OfInstall()
	without := func(ns []string) []string {
		return slices.DeleteFunc(ns, func(n string) bool { return IsCache(n) || slices.Contains(leaves, n) || d.onlyCaches(n) })
	}
	if r.Added, err = g.list(ctx, "ls-files", "-o", "--exclude-standard", "--directory", "--no-empty-directory"); err != nil {
		return r, err
	}
	r.Added = without(r.Added)
	every, err := g.list(ctx, "ls-files", "-o", "--directory", "--no-empty-directory")
	for _, n := range without(every) {
		if !slices.Contains(r.Added, n) {
			r.Ignored = append(r.Ignored, n)
		}
	}
	return r, err
}

// Open swaps a new folder for what it has inside if something that was expected is in it:
// `build/` does not say that something else was left besides `build/client`.
func (d Target) Open(ns, expectedOnes []string) (r []string) {
	for _, n := range ns {
		inside := func(s string) bool {
			return strings.HasPrefix(strings.TrimSuffix(s, "/")+"/", n) && strings.TrimSuffix(s, "/")+"/" != n
		}
		es, err := os.ReadDir(filepath.Join(d.Folder, filepath.FromSlash(n)))
		if !strings.HasSuffix(n, "/") || err != nil || !slices.ContainsFunc(expectedOnes, inside) {
			r = append(r, n)
			continue
		}
		var hs []string
		for _, e := range es {
			h := n + e.Name()
			if e.IsDir() {
				h += "/"
			}
			if !IsCache(h) && !d.onlyCaches(h) {
				hs = append(hs, h)
			}
		}
		r = append(r, d.Open(hs, expectedOnes)...)
	}
	return r
}

// Untouched are the files of the copy, in those paths, that the job has not changed.
func (d Target) Untouched(ctx context.Context, paths, changedOnes []string) (map[string]bool, error) {
	ns, err := ofPaths(paths, func(args ...string) ([]byte, error) { return d.git().do(ctx, args...) })
	r := map[string]bool{}
	for _, n := range ns {
		r[n] = true
	}
	for _, n := range changedOnes {
		delete(r, n)
	}
	return r, err
}

// maxPaths passed to git at once: with thousands, the system does not let it start.
const maxPaths = 200

// ofPaths gives the files that git tracks in some paths.
func ofPaths(paths []string, git func(...string) ([]byte, error)) ([]string, error) {
	args, theyAre := []string{"ls-files", "-z", "--"}, map[string]bool{}
	for _, r := range paths {
		r = strings.TrimSuffix(r, "/")
		theyAre[r] = true
		if len(paths) <= maxPaths {
			args = append(args, ":(literal)"+r)
		}
	}
	b, err := git(args...)
	ns := zeros(b)
	if len(paths) > maxPaths {
		ns = slices.DeleteFunc(ns, func(n string) bool {
			for ; n != "."; n = path.Dir(n) {
				if theyAre[n] {
					return false
				}
			}
			return true
		})
	}
	return ns, err
}

// onlyCaches: a new folder with nothing but caches in it is not a result.
func (d Target) onlyCaches(n string) bool {
	if !strings.HasSuffix(n, "/") {
		return false
	}
	es, err := os.ReadDir(filepath.Join(d.Folder, filepath.FromSlash(n)))
	if err != nil {
		return false
	}
	for _, e := range es {
		h := n + e.Name()
		if e.IsDir() {
			h += "/"
		}
		if !IsCache(h) && !d.onlyCaches(h) {
			return false
		}
	}
	return true
}

// erase removes a file or a folder, except the caches it has inside.
func erase(path string) error {
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return os.Remove(path)
	}
	_ = os.Chmod(path, 0o700) // a read-only folder does not let itself be emptied
	es, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	stays := false
	for _, e := range es {
		h := filepath.Join(path, e.Name())
		if IsCache(filepath.ToSlash(h)) {
			stays = true
			continue
		}
		if err := erase(h); err != nil {
			return err
		}
		if _, err := os.Lstat(h); err == nil {
			stays = true
		}
	}
	if stays {
		return nil
	}
	return os.Remove(path)
}
