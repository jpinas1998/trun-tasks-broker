// Package mirror takes a folder to another machine just as it is on disk (0003, R-10 to R-12).
// It uses a git repository of its own, outside the project, only as a store: the person's
// repository is only read.
package mirror

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"
)

// git is a repository of our own with a folder as its work tree.
type git struct{ dir, tree string }

// What is set on each call overrides the person's configuration: files travel byte by byte,
// without hooks and without leaving anything in the background.
var fixed = []string{"-c", "core.autocrlf=false", "-c", "core.safecrlf=false", "-c", "core.ignorecase=false", "-c", "core.precomposeunicode=false",
	"-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false", "-c", "core.splitIndex=false", "-c", "core.hooksPath=" + os.DevNull, "-c", "core.fsync=none", "-c", "core.compression=1",
	"-c", "core.fileMode=true", "-c", "core.sparseCheckout=false", "-c", "core.quotePath=false", "-c", "gc.auto=0", "-c", "pack.threads=2",
	"-c", "advice.addEmbeddedRepo=false", "-c", "submodule.recurse=false"}

const withoutFilters = "* -text -filter -ident -working-tree-encoding -eol\n"

func (g git) order(ctx context.Context, args ...string) *exec.Cmd {
	a := append(slices.Clone(fixed), "--git-dir="+g.dir)
	if g.tree != "" {
		a = append(a, "--work-tree="+g.tree)
	}
	c := exec.CommandContext(ctx, "git", append(a, args...)...)
	c.Dir, c.Env = g.tree, noGit(os.Environ())
	return c
}

// noGit removes what git leaves in the environment of its hooks: trun may be running in one.
func noGit(env []string) []string {
	env = slices.DeleteFunc(slices.Clone(env), func(v string) bool { return strings.HasPrefix(v, "GIT_") })
	return append(env, "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C",
		"GIT_AUTHOR_NAME=trun", "GIT_AUTHOR_EMAIL=trun@localhost", "GIT_AUTHOR_DATE=2000-01-01T00:00:00+0000",
		"GIT_COMMITTER_NAME=trun", "GIT_COMMITTER_EMAIL=trun@localhost", "GIT_COMMITTER_DATE=2000-01-01T00:00:00+0000")
}

func runCmd(c *exec.Cmd, input io.Reader) ([]byte, error) {
	var stdout, bad bytes.Buffer
	c.Stdin, c.Stdout, c.Stderr = input, &stdout, &bad
	if err := c.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, errors.New("git is missing")
		}
		if m := strings.TrimSpace(bad.String()); m != "" {
			err = errors.New(m[strings.LastIndexByte(m, '\n')+1:])
		}
		return nil, fmt.Errorf("git %s: %w", verb(c.Args), err)
	}
	return stdout.Bytes(), nil
}

func verb(args []string) string {
	for i := 1; i < len(args); i++ {
		if args[i] == "-c" || args[i] == "-C" {
			i++
		} else if !strings.HasPrefix(args[i], "-") {
			return args[i]
		}
	}
	return ""
}

func (g git) do(ctx context.Context, args ...string) ([]byte, error) {
	return runCmd(g.order(ctx, args...), nil)
}

func (g git) list(ctx context.Context, args ...string) ([]string, error) {
	b, err := g.do(ctx, append(args, "-z")...)
	return zeros(b), err
}

func zeros(b []byte) []string {
	if len(b) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00")
}

func toZeros(ns []string) io.Reader { return strings.NewReader(strings.Join(ns, "\x00") + "\x00") }

// prepare creates the repository if it is missing and sets what is ignored.
func (g git) prepare(ctx context.Context, excludes string) error {
	if _, err := os.Stat(filepath.Join(g.dir, "HEAD")); err != nil {
		if err := os.MkdirAll(g.dir, 0o700); err != nil {
			return err
		}
		if _, err := runCmd(git{dir: g.dir}.order(ctx, "init", "-q", "--bare", "--template=", g.dir), nil); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Join(g.dir, "info"), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(g.dir, "info", "attributes"), []byte(withoutFilters), 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(g.dir, "info", "exclude"), []byte(excludes), 0o600)
}

// lockFile prevents two jobs of the same folder from reading it at once.
func (g git) lockFile(ctx context.Context) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(g.dir), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(g.dir+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for { // with plain LOCK_EX, Ctrl-C would not be heeded while another one holds it
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
	// With the lock in hand, an index.lock can only belong to someone who died.
	_ = os.Remove(filepath.Join(g.dir, "index.lock"))
	return func() { f.Close() }, nil
}

// Fingerprint identifies a path with letters that are valid in any file system.
func Fingerprint(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:6])
}

// Origin is the folder that is copied.
type Origin struct {
	Root    string
	Common  string   // the .git folder its worktrees share; empty without git
	Include []string // ignored by git, but the project asks to copy them
	Store   string   // where our own repository is stored
}

func (o Origin) git() git { return git{o.Store, o.Root} }

// Snapshot is a copy ready to send.
type Snapshot struct {
	Commit   string
	Excludes string // what is ignored here from outside the .gitignore files
	Branch   string // the one here, `refs/heads/…`; empty if the folder does not use git
}

const noBranch = "refs/heads/trun" // that of a folder with git that is not on any

func (o Origin) own(ctx context.Context, args ...string) ([]byte, error) {
	return o.ownWith(ctx, nil, args...)
}

func (o Origin) ownWith(ctx context.Context, input io.Reader, args ...string) ([]byte, error) {
	c := exec.CommandContext(ctx, "git", append([]string{"-c", "core.fsmonitor=false", "-c", "core.quotePath=false"}, args...)...)
	c.Dir, c.Env = o.Root, noGit(os.Environ())
	return runCmd(c, input)
}

// Inside looks for other repositories in the folder: foreign ones prevent it from leaving, and
// our own worktrees are simply not copied (R-8). It also looks at what git ignores: it does not
// travel, and if there are tests inside, they would be missing there without anything failing.
func (o Origin) Inside(ctx context.Context) (guests, ownFiles []string, err error) {
	add := func(n string) {
		if o.Common != "" && o.isMine(filepath.Join(o.Root, n)) {
			ownFiles = append(ownFiles, n)
		} else {
			guests = append(guests, n)
		}
	}
	if o.Common == "" {
		o.repositories(o.Root, add)
		return guests, nil, nil
	}
	type res struct {
		b   []byte
		err error
	}
	list := func(args ...string) chan res {
		c := make(chan res, 1)
		go func() {
			b, err := o.own(ctx, append([]string{"ls-files", "-z"}, args...)...)
			c <- res{b, err}
		}()
		return c
	}
	cs, cn, ci := list("-s"), list("-o", "--exclude-standard"), list("-o", "-i", "--exclude-standard", "--directory")
	s, newOnes, ignored := <-cs, <-cn, <-ci
	if err = errors.Join(s.err, newOnes.err, ignored.err); err != nil {
		return nil, nil, err
	}
	for _, l := range zeros(s.b) {
		if strings.HasPrefix(l, "160000 ") {
			_, n, _ := strings.Cut(l, "\t")
			guests = append(guests, n)
		}
	}
	for _, n := range zeros(newOnes.b) { // git does not go into another repository: it gives it with a trailing slash
		if n = strings.TrimSuffix(n, "/"); isFolder(filepath.Join(o.Root, n)) {
			add(n)
		}
	}
	for _, n := range zeros(ignored.b) {
		if strings.HasSuffix(n, "/") && !IsCache(n) {
			o.repositories(filepath.Join(o.Root, filepath.FromSlash(n)), add)
		}
	}
	return guests, ownFiles, nil
}

// repositories looks for folders with their own .git, without going into dependencies or caches.
func (o Origin) repositories(dir string, add func(string)) {
	remain := maxLook
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if remain--; remain < 0 {
			return fs.SkipAll
		}
		if err != nil || !d.IsDir() || path == o.Root {
			return nil
		}
		if IsCache(filepath.ToSlash(path)) && !o.travelsWithoutGit(d.Name()) {
			return fs.SkipDir
		}
		if !lacks(path, ".git") {
			return nil
		}
		if rel, err := filepath.Rel(o.Root, path); err == nil {
			add(filepath.ToSlash(rel))
		}
		return fs.SkipDir
	})
}

// WithRepo says whether a folder of the project is, or contains, a repository: the gh-pages one
// in `dist`, for example. Replacing it would delete it.
func (o Origin) WithRepo(folder string) (present bool) {
	o.repositories(filepath.Join(o.Root, filepath.FromSlash(folder)), func(string) { present = true })
	return present
}

func isFolder(r string) bool {
	st, err := os.Lstat(r)
	return err == nil && st.IsDir()
}

func (o Origin) isMine(dir string) bool {
	b, err := os.ReadFile(filepath.Join(dir, ".git"))
	gd, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
	if err != nil || !ok {
		return false
	}
	if !filepath.IsAbs(gd) {
		gd = filepath.Join(dir, gd)
	}
	if r, err := filepath.EvalSymlinks(gd); err == nil {
		gd = r
	}
	return filepath.Dir(gd) == filepath.Join(o.Common, "worktrees")
}

// excludes gathers what is ignored here from outside the folder's .gitignore files.
func (o Origin) excludes(ctx context.Context) string {
	if o.Common == "" {
		return strings.Join(o.noGitIgnore(), "\n") + "\n"
	}
	var s strings.Builder
	if b, err := os.ReadFile(filepath.Join(o.Common, "info", "exclude")); err == nil {
		s.Write(b)
		s.WriteByte('\n')
	}
	global := ""
	if b, err := o.own(ctx, "config", "--type=path", "core.excludesFile"); err == nil {
		global = strings.TrimSpace(string(b))
	} else if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		global = filepath.Join(d, "git", "ignore")
	} else if h, err := os.UserHomeDir(); err == nil {
		global = filepath.Join(h, ".config", "git", "ignore")
	}
	if b, err := os.ReadFile(global); err == nil {
		s.Write(b)
		s.WriteByte('\n')
	}
	return s.String()
}

// noGitIgnore is what is not copied from a folder without git: dependencies, caches and, in case
// they hold passwords, the .env files (R-13).
func (o Origin) noGitIgnore() []string {
	r := slices.DeleteFunc(slices.Clone(caches), o.travelsWithoutGit)
	return append(r, ".env", ".env.*", "!.env.example", ".DS_Store")
}

// travelsWithoutGit: a folder that with git we would know whether it belongs to the project.
// `target` is only a cache if Cargo or Maven builds it.
func (o Origin) travelsWithoutGit(n string) bool {
	if o.Common != "" || !slices.Contains(doubtful, n) {
		return false
	}
	return n != "target" || !lacks(o.Root, "Cargo.toml") && !lacks(o.Root, "pom.xml")
}

func lacks(dir, n string) bool { _, err := os.Stat(filepath.Join(dir, n)); return err == nil }

// TakeSnapshot stores the folder as it is now. It writes nothing in it or in its repository.
func (o Origin) TakeSnapshot(ctx context.Context) (Snapshot, error) {
	g := o.git()
	release, err := g.lockFile(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	defer release()
	guests, ownFiles, err := o.Inside(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	if len(guests) > 0 {
		return Snapshot{}, fmt.Errorf("it has another repository inside (%s)", guests[0])
	}
	f := Snapshot{Excludes: o.excludes(ctx)}
	if o.Common != "" {
		b, _ := o.own(ctx, "symbolic-ref", "-q", "HEAD") // it fails if it is not on any branch
		f.Branch = cmp.Or(strings.TrimSpace(string(b)), noBranch)
	}
	ex := f.Excludes
	for _, n := range ownFiles {
		ex += "/" + literal(n) + "/\n"
	}
	if err := g.prepare(ctx, ex); err != nil {
		return Snapshot{}, err
	}
	force, err := o.byForce(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	// What was copied another time and is now ignored stops travelling.
	surplusOnes, err := g.list(ctx, "ls-files", "-c", "-i", "--exclude-standard")
	if err != nil {
		return Snapshot{}, err
	}
	surplusOnes = slices.DeleteFunc(surplusOnes, func(n string) bool { return force[n] })
	if err := g.takeOff(ctx, surplusOnes); err != nil {
		return Snapshot{}, err
	}
	if _, err := g.do(ctx, "add", "-A"); err != nil {
		return Snapshot{}, err
	}
	if len(force) > 0 {
		var ns []string
		for n := range force {
			ns = append(ns, n)
		}
		slices.Sort(ns)
		if _, err := runCmd(g.order(ctx, "update-index", "--add", "--remove", "-z", "--stdin"), toZeros(ns)); err != nil {
			return Snapshot{}, err
		}
	}
	if runtime.GOOS != "linux" {
		if err := g.onlyExact(ctx); err != nil {
			return Snapshot{}, err
		}
	}
	b, err := g.do(ctx, "write-tree")
	if err != nil {
		return Snapshot{}, err
	}
	if b, err = g.do(ctx, "commit-tree", "-m", "trun", strings.TrimSpace(string(b))); err != nil {
		return Snapshot{}, err
	}
	f.Commit = strings.TrimSpace(string(b))
	return f, nil
}

func (g git) takeOff(ctx context.Context, ns []string) error {
	if len(ns) == 0 {
		return nil
	}
	_, err := runCmd(g.order(ctx, "update-index", "--force-remove", "-z", "--stdin"), toZeros(ns))
	return err
}

// byForce is what travels even if ignored: what git already tracks and what is declared.
func (o Origin) byForce(ctx context.Context) (map[string]bool, error) {
	r := map[string]bool{}
	if o.Common != "" {
		b, err := o.own(ctx, "ls-files", "-c", "-i", "--exclude-standard", "-z")
		if err != nil {
			return nil, err
		}
		for _, n := range zeros(b) {
			if n = realName(o.Root, n); n != "" {
				r[n] = true
			}
		}
	}
	for _, p := range o.Include {
		if p = filepath.FromSlash(p); !filepath.IsLocal(p) || slices.Contains(strings.Split(p, string(filepath.Separator)), ".git") {
			continue // from outside the project, or from the repository: never
		}
		present, err := filepath.Glob(filepath.Join(Literal(o.Root), p))
		if err != nil {
			return nil, fmt.Errorf("[copy] include: %q is not a valid pattern", p)
		}
		for _, h := range present {
			_ = filepath.WalkDir(h, func(path string, d fs.DirEntry, err error) error {
				if err != nil || d.Name() == ".git" {
					return fs.SkipDir
				}
				if rel, err := filepath.Rel(o.Root, path); err == nil && filepath.IsLocal(rel) && !d.IsDir() && (d.Type().IsRegular() || d.Type()&fs.ModeSymlink != 0) {
					if n := realName(o.Root, filepath.ToSlash(rel)); n != "" {
						r[n] = true
					}
				}
				return nil
			})
		}
	}
	return r, nil
}

// onlyExact removes from the index the names that do not come out as they are when listing the
// folder: on a disk that does not tell letter case apart, the old name still answers.
func (g git) onlyExact(ctx context.Context) error {
	ns, err := g.list(ctx, "ls-files")
	if err != nil {
		return err
	}
	l := listed{}
	var surplusOnes []string
	for _, n := range ns {
		for p := n; p != "."; p = path.Dir(p) {
			if !l.en(filepath.Join(g.tree, filepath.FromSlash(path.Dir(p))))[path.Base(p)] {
				surplusOnes = append(surplusOnes, n)
				break
			}
		}
	}
	return g.takeOff(ctx, surplusOnes)
}

type listed map[string]map[string]bool

func (l listed) en(dir string) map[string]bool {
	if m, ok := l[dir]; ok {
		return m
	}
	m := map[string]bool{}
	es, _ := os.ReadDir(dir)
	for _, e := range es {
		m[e.Name()] = true
	}
	l[dir] = m
	return m
}

// realName returns the path with the names on disk, or empty if it is not there or goes through
// a link.
func realName(root, n string) string {
	parts := strings.Split(n, "/")
	dir := root
	for i, p := range parts {
		st, err := os.Lstat(filepath.Join(dir, p))
		if err != nil || st.IsDir() == (i == len(parts)-1) {
			return ""
		}
		if runtime.GOOS != "linux" {
			es, _ := os.ReadDir(dir)
			if !slices.ContainsFunc(es, func(e fs.DirEntry) bool { return e.Name() == p }) {
				i2 := slices.IndexFunc(es, func(e fs.DirEntry) bool {
					o, err := e.Info()
					return err == nil && strings.EqualFold(e.Name(), p) && os.SameFile(o, st)
				})
				if i2 < 0 { // another way of writing accents
					i2 = slices.IndexFunc(es, func(e fs.DirEntry) bool { o, err := e.Info(); return err == nil && os.SameFile(o, st) })
				}
				if i2 < 0 {
					return ""
				}
				parts[i] = es[i2].Name()
			}
		}
		dir = filepath.Join(dir, parts[i])
	}
	return strings.Join(parts, "/")
}

// literal writes a name as a .gitignore pattern that only matches it.
func literal(n string) string {
	return strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`, " ", `\ `).Replace(n)
}

// Literal is a path in which nothing means anything else to Glob.
func Literal(n string) string {
	return strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`).Replace(n)
}

// Has says whether a previous copy is kept here, to send only what changes.
func (o Origin) Has(ctx context.Context, commit string) bool {
	if commit == "" || strings.HasPrefix(commit, "-") {
		return false
	}
	_, err := git{dir: o.Store}.do(ctx, "cat-file", "-e", commit+"^{commit}")
	return err == nil
}

// Pack writes what whoever already has base is missing; without base, everything.
func (o Origin) Pack(ctx context.Context, commit, base string, w io.Writer) error {
	args, asks := []string{"pack-objects", "--revs", "--stdout", "-q", "--delta-base-offset"}, commit+"\n"
	if base != "" {
		// --shallow: copies have no parent, and without this git does not compare with the
		// previous one.
		args, asks = append(args, "--thin", "--shallow"), asks+"^"+base+"\n"
	} else {
		args = append(args, "--window=0") // whole: comparing files with each other takes longer than it saves
	}
	c := git{dir: o.Store}.order(ctx, args...)
	var bad bytes.Buffer
	c.Stdin, c.Stdout, c.Stderr = strings.NewReader(asks), w, &bad
	if err := c.Run(); err != nil {
		return fmt.Errorf("git pack-objects: %w: %s", err, strings.TrimSpace(bad.String()))
	}
	return nil
}

// Delivered records which copy a machine has, so that the clean-up does not delete it.
func (o Origin) Delivered(ctx context.Context, peer, commit string) error {
	_, err := git{dir: o.Store}.do(ctx, "update-ref", "refs/trun/"+Fingerprint(peer), commit)
	return err
}

// Weighs adds up what a folder without git takes, without what is not copied, and stops as soon
// as it goes over the maximum.
func (o Origin) Weighs(maximum int64) (total int64) {
	_ = filepath.WalkDir(o.Root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if path != o.Root && IsCache(filepath.ToSlash(path)) && !o.travelsWithoutGit(d.Name()) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() {
			if i, err := d.Info(); err == nil {
				total += i.Size()
			}
		}
		if total > maximum {
			return fs.SkipAll
		}
		return nil
	})
	return total
}

// ChangedSince are the files of the project written or deleted after a moment, without looking at
// what git ignores nor at what is in except, relative to the root. Without git it is not known,
// and it says none.
func (o Origin) ChangedSince(ctx context.Context, when time.Time, except []string) (r []string, err error) {
	if o.Common == "" {
		return nil, nil
	}
	b, err := o.own(ctx, "ls-files", "-z", "-c", "-o", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	for _, n := range zeros(b) {
		path := filepath.Join(o.Root, n)
		st, err := os.Lstat(path)
		for os.IsNotExist(err) && len(path) > len(o.Root) { // git had it: when it went is when its folder changed
			path = filepath.Dir(path)
			st, err = os.Lstat(path)
		}
		if err != nil || st.IsDir() && path == filepath.Join(o.Root, n) || !st.ModTime().After(when) || IsCache(n) {
			continue
		}
		if !slices.ContainsFunc(except, func(x string) bool {
			x = strings.TrimSuffix(x, "/")
			return n == x || strings.HasPrefix(n, x+"/")
		}) {
			r = append(r, n)
		}
	}
	return r, nil
}
