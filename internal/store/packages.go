package store

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"

	"trun/internal/system"
)

// This file shares the packages that several environments have in common, whatever project they are
// from (0008, R-20 to R-22). They are compared by their content: a patch or an installation script
// may have changed one of two with the same name and version.

// Package is one of an environment, big enough to be worth comparing.
type Package struct {
	Digest string `json:"digest"`
	Path   string `json:"path"` // inside the copy
	Files  int    `json:"files"`
	Bytes  int64  `json:"bytes"`
	Same   string `json:"same,omitempty"` // two with the same one share the disk: one is a clone of the other (R-22)
}

const worthIt = 256 << 10 // below, there are thousands and all together they hardly take up anything

// Packages are the ones at the top of some dependency folders, each with whatever is inside it.
func Packages(folder string, deps []string, workers int) (r []Package) {
	var all []string
	for _, d := range deps {
		all = append(all, tops(folder, path.Clean(d))...)
	}
	found := make([]Package, len(all))
	next := make(chan int)
	var wg sync.WaitGroup
	for range max(1, workers) {
		wg.Go(func() {
			for i := range next {
				found[i] = look(folder, all[i])
			}
		})
	}
	for i := range all {
		next <- i
	}
	close(next)
	wg.Wait()
	return slices.DeleteFunc(found, func(p Package) bool { return p.Digest == "" })
}

func tops(folder, dep string) (r []string) {
	in := []string{dep}
	if path.Base(dep) != "node_modules" {
		in = nil
		sites, _ := filepath.Glob(filepath.Join(literal(filepath.Join(folder, filepath.FromSlash(dep))), "lib", "python*", "site-packages"))
		for _, s := range sites {
			if rel, err := filepath.Rel(folder, s); err == nil {
				in = append(in, filepath.ToSlash(rel))
			}
		}
	}
	for len(in) > 0 {
		d := in[0]
		in = in[1:]
		es, _ := os.ReadDir(filepath.Join(folder, filepath.FromSlash(d)))
		for _, e := range es {
			switch n := e.Name(); {
			case !e.IsDir() || strings.HasPrefix(n, ".") || n == "__pycache__":
			case strings.HasPrefix(n, "@"):
				in = append(in, path.Join(d, n))
			default:
				r = append(r, path.Join(d, n))
			}
		}
	}
	return r
}

// literal is a path in which nothing means anything else to Glob.
func literal(p string) string {
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(p)
}

// look gets the fingerprint of a package: its files, with their content, their links and whether
// they can be run. The other permissions come from whoever sent the job. Without a fingerprint, it
// is not worth it or it could not be read.
func look(folder, name string) Package {
	p := Package{Path: name}
	root := filepath.Join(folder, filepath.FromSlash(name))
	type file struct {
		rel  string
		info fs.FileInfo
	}
	var fs1 []file
	err := filepath.WalkDir(root, func(f string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && d.Name() == "__pycache__": // Python makes it again if it does not match
			return filepath.SkipDir
		case d.IsDir():
			return nil
		}
		i, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, f)
		fs1 = append(fs1, file{filepath.ToSlash(rel), i})
		p.Bytes += blocks(i)
		return nil
	})
	if err != nil || p.Bytes < worthIt {
		return Package{}
	}
	h := sha256.New()
	for _, x := range fs1 {
		f, m := filepath.Join(root, filepath.FromSlash(x.rel)), x.info.Mode()
		fmt.Fprintf(h, "%q %v %t ", x.rel, m.Type(), m.IsRegular() && m&0o100 != 0)
		switch {
		case m&fs.ModeSymlink != 0:
			to, err := os.Readlink(f)
			if err != nil {
				return Package{}
			}
			fmt.Fprintf(h, "%q", to)
		case !m.IsRegular() || addTo(h, f, x.info.Size()) != nil:
			return Package{}
		}
	}
	p.Digest, p.Files = hex.EncodeToString(h.Sum(nil)[:16]), count(root)
	return p
}

func addTo(h io.Writer, file string, size int64) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	fmt.Fprintf(h, "%d ", size)
	n, err := io.Copy(h, f)
	if err == nil && n != size {
		err = io.ErrUnexpectedEOF
	}
	return err
}

func blocks(i fs.FileInfo) int64 {
	if s, ok := i.Sys().(*syscall.Stat_t); ok {
		return int64(s.Blocks) * 512
	}
	return i.Size()
}

// Swap changes the packages of a copy that are identical to one of the store for a clone of it, and
// says how they are left. If one cannot be changed, the one installed stays (R-21). waiting is what
// has to be deleted.
func Swap(copy string, ps []Package) (now []Package, waiting []string) {
	where := map[string]Env{}
	at := map[string]Package{}
	for _, e := range List() {
		for _, p := range e.Packages {
			where[p.Digest], at[p.Digest] = e, p
		}
	}
	locks := map[string]*Lock{}
	defer func() {
		for _, l := range locks {
			l.Release()
		}
	}()
	now = slices.Clone(ps)
	for i, p := range ps {
		now[i].Same = NewID()
		e, ok := where[p.Digest]
		if !ok {
			continue
		}
		l, seen := locks[e.Key]
		if !seen {
			if l = Share(e.Key); l != nil {
				if now, there := Get(e.Key); !there || now.ID != e.ID { // it was replaced in between
					l.Release()
					l = nil
				}
			}
			locks[e.Key] = l
		}
		if l == nil { // it is being deleted, or installed again
			continue
		}
		from := filepath.Join(folderOf(e.Key), files, filepath.FromSlash(at[p.Digest].Path))
		if old := change(from, filepath.Join(copy, filepath.FromSlash(p.Path)), at[p.Digest].Files); old != "" {
			x := at[p.Digest] // with what Python compiles, which is not compared
			now[i].Same, now[i].Files, now[i].Bytes, waiting = x.Same, x.Files, x.Bytes, append(waiting, old)
		}
	}
	return now, waiting
}

// change puts a clone in the place of a folder; old is where the one there was waits to be deleted.
func change(from, to string, files int) (old string) {
	half, was := to+Halfway, to+".trun-old" // next to it: from there it can come back
	if system.Clone(from, half) != nil || count(half) != files || os.Rename(to, was) != nil {
		_ = os.RemoveAll(half)
		return ""
	}
	if os.Rename(half, to) != nil {
		_ = os.RemoveAll(half)
		_ = os.Rename(was, to)
		return ""
	}
	old, err := Aside(was)
	if err != nil {
		_ = os.RemoveAll(was)
	}
	return old
}
