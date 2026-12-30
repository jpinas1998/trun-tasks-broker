// Package store keeps what has been installed on this machine, so that the other copies receive it
// without installing it again (0008). Each copy has its own clone: what a job writes in it is seen
// by nobody else (R-5).
package store

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"trun/internal/config"
	"trun/internal/mirror"
	"trun/internal/system"
)

const (
	cardName = "card.json"
	files    = "files"     // the same paths as in the copy
	Halfway  = ".trun-new" // what is being put in place: it only takes its name when it is whole (R-12)
)

// Path is something an installation left: a dependency folder, or what it generated outside them.
type Path struct {
	Name  string `json:"name"` // inside the copy; a folder ends in /
	Files int    `json:"files"`
	Deps  bool   `json:"deps,omitempty"`
}

// Env is an installed environment.
type Env struct {
	Key      string    `json:"key"` // what it depends on: two copies with the same one use the same environment
	ID       string    `json:"id"`  // of this installation: installing it again from scratch gives another
	Project  string    `json:"project"`
	Language string    `json:"language"`
	Dir      string    `json:"dir"`
	Folder   string    `json:"folder"` // of the copy where it was made: Python writes it inside
	Left     []Path    `json:"left"`
	Prisma   string    `json:"prisma,omitempty"`  // fingerprint of the files its code was generated from (R-9)
	Pythons  []string  `json:"pythons,omitempty"` // the Python environments there are: they carry the path of Folder
	Cached   bool      `json:"cached,omitempty"`  // uv keeps the same files in its cache: deleting it may free less (R-15)
	Bytes    int64     `json:"bytes"`
	Packages []Package `json:"packages,omitempty"`

	Used time.Time `json:"-"`
}

// Dir is where they are kept.
func Dir() string { return config.Path("store") }

func folderOf(key string) string { return filepath.Join(Dir(), key) }

// Works says whether this machine can share what is installed in a folder (R-14).
func Works(folder string) bool {
	return os.MkdirAll(Dir(), 0o700) == nil && system.Clones(Dir(), folder)
}

// NewID names an installation.
func NewID() string { return strings.ToLower(rand.Text()[:16]) }

// Get is the environment kept under a name.
func Get(key string) (e Env, ok bool) {
	card := filepath.Join(folderOf(key), cardName)
	b, err := os.ReadFile(card)
	if err != nil || json.Unmarshal(b, &e) != nil || e.Key != key {
		return Env{}, false
	}
	if st, err := os.Stat(card); err == nil {
		e.Used = st.ModTime()
	}
	return e, true
}

// List is all there is.
func List() (r []Env) {
	es, _ := os.ReadDir(Dir())
	for _, x := range es {
		if e, ok := Get(x.Name()); x.IsDir() && ok {
			r = append(r, e)
		}
	}
	return r
}

// Touch notes down that a copy uses it now (R-17).
func Touch(key string) {
	_ = os.Chtimes(filepath.Join(folderOf(key), cardName), time.Now(), time.Now())
}

// Keep stores what an installation left in a copy. The one that was under that name is replaced;
// old is where it waits to be deleted. Whoever calls has its lock.
func Keep(e Env, copy string) (kept Env, old string, err error) {
	to := folderOf(e.Key)
	half := to + Halfway
	if err := mirror.Remove(half); err != nil {
		return e, "", err
	}
	defer func() {
		if err != nil {
			_ = mirror.Remove(half)
		}
	}()
	e.Bytes = 0
	for i, p := range e.Left {
		from, in := filepath.Join(copy, filepath.FromSlash(p.Name)), filepath.Join(half, files, filepath.FromSlash(p.Name))
		if err := os.MkdirAll(filepath.Dir(in), 0o700); err != nil {
			return e, "", err
		}
		if err := system.Clone(from, in); err != nil {
			return e, "", fmt.Errorf("%s: %w", p.Name, err)
		}
		n, bytes := measure(in)
		if e.Left[i].Files = n; n != count(from) {
			return e, "", fmt.Errorf("%s: it was not cloned whole", p.Name)
		}
		e.Bytes += bytes
	}
	b, _ := json.Marshal(e)
	if err := os.WriteFile(filepath.Join(half, cardName), b, 0o600); err != nil {
		return e, "", err
	}
	if old, err = TakeOut(e.Key); err != nil {
		return e, "", err
	}
	return e, old, os.Rename(half, to)
}

// Give puts in a copy a clone of what there is of an environment. fix gets each path before it takes its name. If anything fails, nothing of it stays: undone are the
// folders that have to be deleted.
func (e Env) Give(copy string, fix func(folder string, p Path) error) (undone []string, err error) {
	var placed []string
	for _, p := range e.Left {
		to := filepath.Join(copy, filepath.FromSlash(path.Clean(p.Name)))
		if err = e.giveOne(p, copy, to, fix); err != nil {
			break
		}
		placed = append(placed, to)
	}
	if err == nil {
		return nil, nil
	}
	for _, x := range placed {
		if a, e := Aside(x); e == nil {
			undone = append(undone, a)
		}
	}
	return undone, err
}

// ErrOfCopy says that something cannot be put in a copy because of what the copy has: nothing is wrong
// with the environment.
var ErrOfCopy = errors.New("the copy has something else there")

func (e Env) giveOne(p Path, copy, to string, fix func(string, Path) error) (err error) {
	if _, err := os.Lstat(to); err == nil { // git tracks it in this copy (R-4)
		return fmt.Errorf("%s: %w", p.Name, ErrOfCopy)
	}
	half := to + Halfway
	defer func() {
		if err != nil {
			_ = mirror.Remove(half)
		}
	}()
	there := filepath.Dir(to)
	for _, err := os.Stat(there); err != nil && there != copy; _, err = os.Stat(there) {
		there = filepath.Dir(there)
	}
	if !within(copy, there) { // through a link, it would be written in the person's folders
		return fmt.Errorf("%s is outside it, through a link: %w", p.Name, ErrOfCopy)
	}
	if err := errors.Join(mirror.Remove(half), os.MkdirAll(filepath.Dir(to), 0o777)); err != nil {
		return err
	}
	if err := system.Clone(filepath.Join(folderOf(e.Key), files, filepath.FromSlash(p.Name)), half); err != nil {
		return fmt.Errorf("%s: %w", p.Name, err)
	}
	if n := count(half); n != p.Files {
		return fmt.Errorf("%s: %d files out of %d", p.Name, n, p.Files)
	}
	if fix != nil {
		if err := fix(half, p); err != nil {
			return fmt.Errorf("%s: %w", p.Name, err)
		}
	}
	return os.Rename(half, to)
}

func within(folder, p string) bool {
	folder, err1 := filepath.EvalSymlinks(folder)
	p, err2 := filepath.EvalSymlinks(p)
	rel, err3 := filepath.Rel(folder, p)
	return errors.Join(err1, err2, err3) == nil && filepath.IsLocal(rel)
}

// count is how many files and links there are inside.
func count(folder string) (n int) {
	_ = filepath.WalkDir(folder, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return nil
	})
	return n
}

// measure is that and what they take up.
func measure(folder string) (n int, bytes int64) {
	_ = filepath.WalkDir(folder, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() {
			n++
		}
		if i, err := d.Info(); err == nil {
			bytes += blocks(i)
		}
		return nil
	})
	return n, bytes
}

// Aside takes something out of the way by renaming it, and says where it waits to be deleted.
func Aside(folder string) (to string, err error) {
	if err := os.MkdirAll(config.Path("aside"), 0o700); err != nil {
		return "", err
	}
	to = config.Path("aside", rand.Text())
	if err := os.Rename(folder, to); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		return "", err
	}
	return to, nil
}

// TakeOut takes an environment out of the store. That it is not there is not an error.
func TakeOut(key string) (to string, err error) { return Aside(folderOf(key)) }

// Tidy takes out what was left halfway by something that was cut off, and the locks of what is no
// longer there. It is done when nothing is installing: as trund starts, and as it cleans.
func Tidy() (waiting []string) {
	es, _ := os.ReadDir(Dir())
	for _, x := range es {
		n := x.Name()
		if key, ok := strings.CutSuffix(n, apartName); ok {
			if IsApart(key) == "" {
				_ = os.Remove(filepath.Join(Dir(), n))
			}
			continue
		}
		key, isLock := strings.CutSuffix(n, lockName)
		if half, ok := strings.CutSuffix(n, Halfway); ok {
			key = half
		} else if _, there := Get(key); !isLock || there {
			continue
		}
		l := Take(key)
		if l == nil {
			continue // it is being installed
		}
		if isLock {
			_ = os.Remove(filepath.Join(Dir(), n))
			_ = os.Remove(filepath.Join(Dir(), key+failedName))
		} else if a, err := Aside(filepath.Join(Dir(), n)); err == nil && a != "" {
			waiting = append(waiting, a)
		}
		l.Release()
	}
	return waiting
}

const (
	lockName   = ".lock"
	failedName = ".failed"
	apartName  = ".apart"
)

const forget = 30 * 24 * time.Hour // what is known of an environment that is not in the store

// Lock is held by whoever installs, stores, clones or deletes an environment. The system releases
// it if its process dies.
type Lock struct {
	f    *os.File
	key  string
	only bool // nobody else has it
}

// Take is the lock of an environment, only for whoever asks; nil if somebody has it. It never waits.
func Take(key string) *Lock {
	l := take(key, syscall.LOCK_EX)
	if l != nil {
		_ = l.f.Truncate(0) // when the previous one started says nothing of this one
	}
	return l
}

// Share is the lock of an environment that is only going to be read.
func Share(key string) *Lock { return take(key, syscall.LOCK_SH) }

func take(key string, how int) *Lock {
	if os.MkdirAll(Dir(), 0o700) != nil {
		return nil
	}
	name := folderOf(key) + lockName
	for range 10 {
		f, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return nil
		}
		if err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB); err != nil {
			f.Close()
			if errors.Is(err, syscall.EINTR) {
				continue
			}
			return nil
		}
		mine, err1 := f.Stat()
		there, err2 := os.Stat(name)
		if err1 == nil && err2 == nil && os.SameFile(mine, there) {
			return &Lock{f, key, how == syscall.LOCK_EX}
		}
		f.Close() // it was deleted in between: the good one is another
	}
	return nil
}

// Installing notes down when an installation starts, for whoever waits for it.
func (l *Lock) Installing() {
	_, _ = l.f.WriteAt([]byte(time.Now().Format(time.RFC3339Nano)), 0)
}

// Apart notes down that this installation is only good for its copy, and why: nobody waits for it
// again. Without a reason, that it is not so.
func (l *Lock) Apart(why string) {
	if l == nil {
		return
	}
	if name := folderOf(l.key) + apartName; why != "" {
		_ = os.WriteFile(name, []byte(why), 0o600)
	} else {
		_ = os.Remove(name)
	}
}

// IsApart says why an installation with that name is only good for its copy; empty if not known, or if it
// was found out so long ago that it has to be seen again.
func IsApart(key string) string {
	if st, err := os.Stat(folderOf(key) + apartName); err != nil || time.Since(st.ModTime()) > forget {
		return ""
	}
	b, _ := os.ReadFile(folderOf(key) + apartName)
	return string(b)
}

// Failed notes down that it did not end well: whoever waits installs its own instead of trying one
// after the other (R-11).
func (l *Lock) Failed() {
	if l != nil {
		_ = os.WriteFile(folderOf(l.key)+failedName, nil, 0o600)
	}
}

func (l *Lock) Release() {
	if l == nil {
		return
	}
	if l.only { // nobody is installing any more: whoever only reads it must not look like it
		_ = l.f.Truncate(0)
	}
	l.f.Close()
}

// Since is when the installation of whoever has the lock started; zero if it is not installing.
func Since(key string) (t time.Time) {
	b, _ := os.ReadFile(folderOf(key) + lockName)
	t, _ = time.Parse(time.RFC3339Nano, string(b))
	return t
}

// FailedAfter says whether an installation of that environment has failed since then.
func FailedAfter(key string, since time.Time) bool {
	st, err := os.Stat(folderOf(key) + failedName)
	return err == nil && st.ModTime().After(since)
}
