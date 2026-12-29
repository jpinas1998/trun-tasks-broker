package mirror

import (
	"context"
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Tracked are the files that git tracks in those paths: they are not overwritten.
func (o Origin) Tracked(ctx context.Context, paths ...string) ([]string, error) {
	if o.Common == "" || len(paths) == 0 {
		return nil, nil
	}
	return ofPaths(paths, func(args ...string) ([]byte, error) { return o.own(ctx, args...) })
}

const maxLook = 20000 // no more files are looked at in a folder that is ignored whole

// Named are the files of the project that match: the ones git tracks or, in a folder without git,
// the ones that are copied (0007, R-3).
func (o Origin) Named(ctx context.Context, matches func(string) bool) (r []string) {
	if o.Common != "" {
		b, _ := o.own(ctx, "ls-files", "-z")
		return slices.DeleteFunc(zeros(b), func(n string) bool { return !matches(n) })
	}
	remain := maxLook
	_ = filepath.WalkDir(o.Root, func(file string, d fs.DirEntry, err error) error {
		if remain--; remain < 0 {
			return fs.SkipAll
		}
		rel, bad := filepath.Rel(o.Root, file)
		if err != nil || bad != nil {
			return nil
		}
		switch rel = filepath.ToSlash(rel); {
		case d.IsDir() && file != o.Root && IsCache(rel):
			return fs.SkipDir
		case !d.IsDir() && matches(rel):
			r = append(r, rel)
		}
		return nil
	})
	return r
}

// Secrets are the project's .env files that do not travel: git ignores them and nobody has
// declared them (R-9 and R-13).
func (o Origin) Secrets(ctx context.Context) (r []string) {
	looks := func(n string) {
		if b := path.Base(n); (b == ".env" || strings.HasPrefix(b, ".env.")) && b != ".env.example" && !o.includes(n) {
			r = append(r, n)
		}
	}
	inside := func(dir string) {
		remain := maxLook
		_ = filepath.WalkDir(dir, func(file string, d fs.DirEntry, err error) error {
			if remain--; remain < 0 {
				return fs.SkipAll
			}
			switch {
			case err != nil:
				return nil
			case !d.IsDir():
				if rel, err := filepath.Rel(o.Root, file); err == nil {
					looks(filepath.ToSlash(rel))
				}
			case file != o.Root && (IsCache(filepath.ToSlash(file)) || lacks(file, ".git")): // another worktree has its own
				return fs.SkipDir
			}
			return nil
		})
	}
	if o.Common == "" {
		inside(o.Root)
		return r
	}
	b, _ := o.own(ctx, "ls-files", "-o", "-i", "--exclude-standard", "--directory", "-z")
	for _, n := range zeros(b) {
		if !strings.HasSuffix(n, "/") {
			looks(n)
		} else if !IsCache(n) {
			inside(filepath.Join(o.Root, filepath.FromSlash(n)))
		}
	}
	if len(r) == 0 {
		return nil
	}
	// A folder may come out because of what it ignores inside, and its .env not be part of that.
	b, _ = o.ownWith(ctx, toZeros(r), "check-ignore", "-z", "--stdin")
	return slices.Compact(slices.Sorted(slices.Values(zeros(b))))
}

func (o Origin) includes(n string) bool {
	for _, i := range o.Include {
		i = strings.TrimSuffix(strings.TrimPrefix(i, "./"), "/")
		if ok, _ := path.Match(i, n); ok || strings.HasPrefix(n, i+"/") {
			return true
		}
	}
	return false
}

// Card records which folder a store belongs to and which machines have a copy (R-15).
type Card struct {
	Root   string            `json:"root"`
	Used   time.Time         `json:"used"`
	Copies map[string]string `json:"copies"` // key of the machine → name of the copy there
	Store  string            `json:"-"`
}

func (o Origin) card() string { return strings.TrimSuffix(o.Store, ".git") + ".json" }

// Note remembers that that machine has a copy of this folder.
func (o Origin) Note(ctx context.Context, peer, name string) error {
	release, err := o.git().lockFile(ctx)
	if err != nil {
		return err
	}
	defer release()
	f := readCard(o.card())
	f.Root, f.Used = o.Root, time.Now()
	f.Copies[peer] = name
	return f.save(o.card())
}

func readCard(path string) Card {
	f := Card{}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &f)
	}
	if f.Copies == nil {
		f.Copies = map[string]string{}
	}
	f.Store = strings.TrimSuffix(path, ".json") + ".git"
	return f
}

func (f Card) save(path string) error {
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path+".new", b, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

// Cards are the stores there are in a folder.
func Cards(dir string) (r []Card) {
	fs, _ := filepath.Glob(filepath.Join(literalGlob(dir), "*.json"))
	for _, f := range fs {
		r = append(r, readCard(f))
	}
	return r
}

// Surplus says whether the folder of origin no longer exists. Not being able to read it does not
// mean it does not exist.
func (f Card) Surplus() bool {
	_, err := os.Lstat(f.Root)
	return f.Root != "" && os.IsNotExist(err)
}

// Forget deletes the store and its card. The person's files are not touched.
func (f Card) Forget() error {
	if err := Remove(f.Store); err != nil {
		return err
	}
	_ = os.Remove(f.Store + ".lock")
	return os.Remove(strings.TrimSuffix(f.Store, ".git") + ".json")
}

// Compact joins what has been piling up in a store and drops what nobody uses any more.
func Compact(ctx context.Context, store string) error {
	_, err := git{dir: store}.do(ctx, "gc", "-q", "--prune=1.hour.ago")
	return err
}

// Remove deletes a whole folder, even if it has read-only ones inside.
func Remove(dir string) error {
	if os.RemoveAll(dir) == nil {
		return nil
	}
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(path, 0o700)
		}
		return nil
	})
	return os.RemoveAll(dir)
}

// Included are the files that are copied because the project asks for them although git ignores
// them.
func (o Origin) Included() (r []string) {
	if len(o.Include) == 0 {
		return nil
	}
	only := o
	only.Common = "" // not the ones git tracks
	ns, _ := only.byForce(context.Background())
	return slices.Sorted(maps.Keys(ns))
}

// Ignores says whether any of those paths is left out of the copy because git ignores it.
func (o Origin) Ignores(ctx context.Context, paths []string) bool {
	paths = slices.DeleteFunc(slices.Clone(paths), o.includes)
	if o.Common == "" || len(paths) == 0 {
		return false
	}
	b, _ := o.ownWith(ctx, toZeros(paths), "check-ignore", "-z", "--stdin")
	return len(zeros(b)) > 0
}
