package remote

import (
	"archive/tar"
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	_ "modernc.org/sqlite"

	"trun/internal/mirror"
)

const TRoots = 'R' // executor → whoever launches: which folders and files come back

const maxReport = 64 << 20

// ofNext is what `next build` keeps of its folder: its cache and what belongs to the development
// server, which may be running. It neither comes from there nor is removed here.
var ofNext = []string{"cache", "dev", "lock"}

func doesNotReturn(rel string) bool {
	return path.Base(path.Dir("/"+rel)) == ".next" && slices.Contains(ofNext, path.Base(rel))
}

// giveBack sends the outputs and reports that exist (R-18). Of a folder the person has declared
// only what the job has created or changed goes: they already have the rest.
func (e *executor) giveBack(ctx context.Context) error {
	var roots, reports []string
	add := func(pattern string, isReport bool) {
		p := strings.TrimSuffix(pattern, "/")
		if !filepath.IsLocal(p) {
			return
		}
		present, _ := filepath.Glob(filepath.Join(literalGlob(e.folder), filepath.FromSlash(p)))
		if len(present) == 0 {
			e.end.StillMissing = append(e.end.StillMissing, pattern)
		}
		for _, h := range present {
			rel, err := filepath.Rel(e.folder, h)
			if rel = filepath.ToSlash(rel); err != nil || rel == "." {
				continue
			}
			if roots = append(roots, rel); isReport {
				reports = append(reports, rel)
			}
		}
	}
	for _, s := range e.o.ComesBack {
		add(s, false)
	}
	for _, s := range e.o.Reports {
		add(s, true)
	}
	// A report inside a folder that also comes back would go twice.
	all := slices.Compact(slices.Sorted(slices.Values(roots)))
	roots = slices.DeleteFunc(slices.Clone(all), func(r string) bool {
		return slices.ContainsFunc(all, func(o string) bool { return o != r && insideOf(r, o) })
	})
	if len(roots) == 0 {
		return nil
	}
	var equal map[string]bool
	if !e.o.WholeOnes {
		var err error
		if equal, err = e.d.Untouched(ctx, roots, e.end.Changed); err != nil {
			e.end.NoFallback = "it could not be found out what has changed: " + err.Error()
			return ctx.Err()
		}
	}
	// The dependencies installed there belong there. Those the build has put inside its output,
	// like `.next/standalone`, are indeed a result.
	deps := map[string]bool{}
	for _, n := range e.d.OfInstall() {
		deps[n] = strings.HasSuffix(n, "/") && mirror.IsCache(n)
	}
	if err := e.t.SendJSON(TRoots, roots); err != nil {
		return err
	}
	w := tar.NewWriter(e.t.Writer(TData))
	for _, r := range roots {
		if err := e.pack(w, r, reports, equal, deps); err != nil {
			return err
		}
	}
	if err := w.Close(); err != nil {
		return err
	}
	return e.t.Send(TDataEnd, nil)
}

func insideOf(path, folder string) bool {
	return path == folder || strings.HasPrefix(path, folder+"/")
}

func literalGlob(n string) string {
	return strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`).Replace(n)
}

func (e *executor) pack(w *tar.Writer, root string, reports []string, equal, deps map[string]bool) error {
	return filepath.WalkDir(filepath.Join(e.folder, filepath.FromSlash(root)), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // a file that disappears while it is being packed
		}
		rel, _ := filepath.Rel(e.folder, path)
		rel = filepath.ToSlash(rel)
		i, err := d.Info()
		if err != nil {
			return nil
		}
		if doesNotReturn(rel) || deps[rel+"/"] && rel != root {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if equal[rel] {
			return nil
		}
		h := &tar.Header{Name: rel, Mode: int64(i.Mode().Perm()), ModTime: i.ModTime(), Format: tar.FormatPAX}
		switch {
		case d.IsDir():
			h.Typeflag, h.Name = tar.TypeDir, rel+"/"
			return w.WriteHeader(h)
		case d.Type()&fs.ModeSymlink != 0:
			l, err := os.Readlink(path)
			if err != nil {
				return nil
			}
			h.Typeflag, h.Linkname = tar.TypeSymlink, translate([]string{l}, e.folder, e.o.Root)[0]
			return w.WriteHeader(h)
		case !d.Type().IsRegular():
			return nil
		}
		if i.Size() < maxReport && slices.ContainsFunc(reports, func(x string) bool { return insideOf(rel, x) }) {
			b, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			b = e.withPathsFromHere(path, b)
			h.Size = int64(len(b))
			if err := w.WriteHeader(h); err != nil {
				return err
			}
			_, err = w.Write(b)
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return nil
		}
		defer f.Close()
		h.Size = i.Size()
		if err := w.WriteHeader(h); err != nil {
			return err
		}
		n, err := io.Copy(w, io.LimitReader(f, h.Size))
		if err == nil && n < h.Size { // it shrank while being read
			_, err = io.CopyN(w, zeros{}, h.Size-n)
		}
		return err
	})
}

type zeros struct{}

func (zeros) Read(b []byte) (int, error) { clear(b); return len(b), nil }

// withPathsFromHere changes in a report the paths of the copy for those of whoever launches.
func (e *executor) withPathsFromHere(path string, b []byte) []byte {
	if bytes.HasPrefix(b, []byte("SQLite format 3\x00")) { // coverage.py's data
		if n, err := e.inCoverage(b); err == nil {
			return n
		}
		return b
	}
	if bytes.IndexByte(b, 0) >= 0 {
		return b
	}
	for _, d := range []string{e.folder, e.d.Folder} {
		b = bytes.ReplaceAll(b, []byte(d), []byte(e.o.Root))
	}
	return b
}

func (e *executor) inCoverage(b []byte) ([]byte, error) {
	d, err := os.MkdirTemp("", "trun-coverage")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(d)
	f := filepath.Join(d, "c.db")
	if err := os.WriteFile(f, b, 0o600); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+f)
	if err != nil {
		return nil, err
	}
	_, err = db.Exec(`UPDATE file SET path = replace(path, ?, ?)`, e.folder, e.o.Root)
	if err = errors.Join(err, db.Close()); err != nil {
		return nil, err
	}
	return os.ReadFile(f)
}

// Collected is what has come back. It is kept apart until it is known that the result counts: if
// it has to be repeated here, the project has not been touched.
type Collected struct {
	Roots     []string // what has come
	LeftAlone []string // what git tracks and has not been touched
	Touched   []string // what has changed here in the meantime, which is not overwritten either
	Guest     string   // a program from another system that has come
	Error     error    // it could not be written here

	root   string
	apart  string // inside the project, so that putting it in place is only moving it
	whole  bool
	before Before
	goOn   map[string]bool
}

// Before is how what may come back was here when the job left.
type Before map[string]string

func asIs(i fs.FileInfo) string {
	return fmt.Sprint(i.ModTime().UnixNano(), i.Size(), i.Mode())
}

// Look records how what is in those paths is.
func Look(root string, patterns []string) Before {
	a := Before{}
	for _, p := range patterns {
		if !filepath.IsLocal(p) {
			continue
		}
		present, _ := filepath.Glob(filepath.Join(literalGlob(root), filepath.FromSlash(strings.TrimSuffix(p, "/"))))
		for _, h := range present {
			_ = filepath.WalkDir(h, func(path string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return nil
				}
				if i, err := d.Info(); err == nil {
					rel, _ := filepath.Rel(root, path)
					a[filepath.ToSlash(rel)] = asIs(i)
				}
				return nil
			})
		}
	}
	return a
}

// The folders where this process keeps what comes back.
var (
	kept atomic.Int64
	ours sync.Map
)

// collect keeps apart what comes back. tracked says which files git tracks: they are not
// touched.
func collect(root string, roots []string, whole bool, before Before, stillGoing func([]string) ([]string, error), r io.Reader) (collected Collected, err error) {
	collected = Collected{root: root, whole: whole, before: before, goOn: map[string]bool{}}
	if stillGoing != nil {
		ns, err := stillGoing(roots)
		if err != nil {
			return collected, err
		}
		for _, n := range ns {
			collected.goOn[n] = true
		}
	}
	for _, x := range roots {
		if !filepath.IsLocal(x) || slices.Contains(strings.Split(x, "/"), ".git") {
			return collected, fmt.Errorf("invalid path: %q", x)
		}
		if whole && collected.somethingLeft(x) {
			collected.LeftAlone = append(collected.LeftAlone, x)
		} else {
			collected.Roots = append(collected.Roots, x)
		}
	}
	base, err := os.OpenRoot(root) // nothing that arrives can write outside
	if err != nil {
		return collected, err
	}
	defer base.Close()
	remains, _ := filepath.Glob(filepath.Join(literalGlob(root), ".trun-[0-9]*"))
	for _, x := range remains { // what one that died halfway may have left
		name := filepath.Base(x)
		pid, _, _ := strings.Cut(strings.TrimPrefix(name, ".trun-"), "-")
		n, err := strconv.Atoi(pid)
		_, own := ours.Load(name)
		if err == nil && !own && (n == os.Getpid() || syscall.Kill(n, 0) == syscall.ESRCH) {
			_ = base.RemoveAll(name)
		}
	}
	// One of its own each time: a job that is repeated has two until it is known which one counts.
	collected.apart = fmt.Sprintf(".trun-%d-%d", os.Getpid(), kept.Add(1))
	ours.Store(collected.apart, true)
	if err := base.Mkdir(collected.apart, 0o700); err != nil {
		return collected, err
	}
	if err := base.WriteFile(collected.apart+"/.gitignore", []byte("*\n"), 0o600); err != nil { // git does not see it
		return collected, err
	}
	t := tar.NewReader(r)
	for {
		h, err := t.Next()
		if err == io.EOF {
			return collected, nil
		}
		if err != nil {
			return collected, err
		}
		n := strings.TrimSuffix(h.Name, "/")
		if !filepath.IsLocal(n) || !slices.ContainsFunc(collected.Roots, func(x string) bool { return insideOf(n, x) }) {
			continue
		}
		n = collected.apart + "/v/" + n
		if err := base.MkdirAll(path.Dir(n), 0o777); err != nil {
			return collected, err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			err = base.MkdirAll(n, 0o777)
		case tar.TypeSymlink:
			err = base.Symlink(h.Linkname, n)
		case tar.TypeReg:
			var f *os.File
			if f, err = base.OpenFile(n, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fs.FileMode(h.Mode)&0o777); err != nil {
				return collected, err
			}
			c := &headLine{w: f}
			_, err = io.Copy(c, t)
			err = errors.Join(err, f.Close())
			if err == nil {
				err = base.Chtimes(n, h.ModTime, h.ModTime)
			}
			if collected.Guest == "" && fromOtherSystem(c.b) {
				collected.Guest = h.Name
			}
		}
		if err != nil {
			return collected, err
		}
	}
}

func (r *Collected) somethingLeft(x string) bool {
	for n := range r.goOn {
		if insideOf(n, x) {
			return true
		}
	}
	return false
}

// Discard deletes what has come, if it has not been put in its place.
func (r *Collected) Discard() {
	if r.apart == "" {
		return
	}
	if base, err := os.OpenRoot(r.root); err == nil {
		_ = base.RemoveAll(r.apart)
		base.Close()
	}
	r.apart = ""
}

// Put leaves in the project what has come. A folder trun knows that command generates replaces
// the previous one whole; in a declared one only what the job created or changed is changed, and
// never what has been touched here in the meantime (R-18).
func (r *Collected) Put() error {
	if r.apart == "" {
		return nil
	}
	defer r.Discard()
	base, err := os.OpenRoot(r.root)
	if err != nil {
		return err
	}
	defer base.Close()
	v := r.apart + "/v/"
	for _, x := range r.Roots {
		if _, err := base.Lstat(v + x); err != nil {
			continue
		}
		if err := base.MkdirAll(path.Dir(x), 0o777); err != nil {
			return err
		}
		if r.whole {
			if err := replace(base, x, v+x); err != nil {
				return err
			}
			continue
		}
		err := fs.WalkDir(base.FS(), v+x, func(file string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			n := strings.TrimPrefix(file, v)
			if d.IsDir() {
				return base.MkdirAll(n, 0o777)
			}
			if i, err := base.Lstat(n); err == nil {
				if i.IsDir() || r.before[n] != asIs(i) {
					r.Touched = append(r.Touched, n)
					return nil
				}
				if r.goOn[n] {
					r.LeftAlone = append(r.LeftAlone, n)
					return nil
				}
			}
			return base.Rename(file, n)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// replace puts the new folder or file in the place of the old one, with what is kept.
func replace(base *os.Root, x, newOne string) error {
	if _, err := base.Lstat(x + "/.git"); err == nil { // it showed up while running
		return fmt.Errorf("%s is a repository: it is not replaced", x)
	}
	old := newOne + "-old" // with what has come: it is deleted with it
	if _, err := base.Lstat(x); err == nil {
		if err := base.Rename(x, old); err != nil {
			return err
		}
	}
	if err := base.Rename(newOne, x); err != nil {
		_ = base.Rename(old, x)
		return err
	}
	if path.Base(x) == ".next" {
		for _, n := range ofNext {
			_ = base.Rename(old+"/"+n, x+"/"+n)
		}
	}
	return nil
}

// headLine remembers the first bytes of what goes through.
type headLine struct {
	w io.Writer
	b []byte
}

func (c *headLine) Write(b []byte) (int, error) {
	if len(c.b) < 4 {
		c.b = append(c.b, b[:min(len(b), 4-len(c.b))]...)
	}
	return c.w.Write(b)
}

// fromOtherSystem recognises a program that cannot be run here.
func fromOtherSystem(b []byte) bool {
	if len(b) < 4 {
		return false
	}
	switch binary.BigEndian.Uint32(b) {
	case 0x7f454c46: // ELF
		return runtime.GOOS != "linux"
	case 0xfeedface, 0xfeedfacf, 0xcefaedfe, 0xcffaedfe: // Mach-O
		return runtime.GOOS != "darwin"
	}
	return false
}
