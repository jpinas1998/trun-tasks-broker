package mirror

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

var ctx = context.Background()

type probe struct {
	*testing.T
	o Origin
	d Target
}

func gitOne(t *testing.T, dir string, a ...string) string {
	t.Helper()
	c := exec.Command("git", append([]string{"-c", "user.name=x", "-c", "user.email=x@x", "-c", "commit.gpgsign=false"}, a...)...)
	c.Dir = dir
	b, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s", a, b)
	}
	return string(b)
}

func writes(t *testing.T, root string, fs map[string]string) {
	t.Helper()
	for n, c := range fs {
		f := filepath.Join(root, n)
		_ = os.MkdirAll(filepath.Dir(f), 0o755)
		if err := os.WriteFile(f, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func newer(t *testing.T, withGit bool) *probe {
	d, _ := filepath.EvalSymlinks(t.TempDir())
	p := &probe{T: t, o: Origin{Root: filepath.Join(d, "here", "mi web"), Store: filepath.Join(d, "objects", "a.git")},
		d: Target{Store: filepath.Join(d, "mirrors", "a.git"), Folder: filepath.Join(d, "there", "web")}}
	_ = os.MkdirAll(p.o.Root, 0o755)
	if withGit {
		gitOne(t, p.o.Root, "init", "-q", "-b", "main")
		p.o.Common = filepath.Join(p.o.Root, ".git")
	}
	return p
}

// carries makes a complete copy and returns how many bytes travelled.
func (p *probe) carries() int {
	p.Helper()
	f, err := p.o.TakeSnapshot(ctx)
	if err != nil {
		p.Fatal(err)
	}
	base := p.d.Latest(ctx)
	if !p.o.Has(ctx, base) {
		base = ""
	}
	n := 0
	if base != f.Commit {
		var b bytes.Buffer
		if err := p.o.Pack(ctx, f.Commit, base, &b); err != nil {
			p.Fatal(err)
		}
		n = b.Len()
		if err := p.d.Receive(ctx, &b, f.Excludes); err != nil {
			p.Fatal(err)
		}
	}
	if err := p.d.Put(ctx, f.Commit, f.Excludes); err != nil {
		p.Fatal(err)
	}
	if err := p.o.Delivered(ctx, "nuc", f.Commit); err != nil {
		p.Fatal(err)
	}
	return n
}

// tree reads a whole folder, with names, content and permissions.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	r := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		n, _ := filepath.Rel(root, path)
		if d.Type()&fs.ModeSymlink != 0 {
			l, _ := os.Readlink(path)
			r[n] = "→ " + l
			return nil
		}
		b, err := os.ReadFile(path)
		i, _ := d.Info()
		r[n] = string(b) + map[bool]string{true: " [x]"}[i.Mode()&0o111 != 0]
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (p *probe) present(want ...string) {
	p.Helper()
	var ns []string
	for n := range tree(p.T, p.d.Folder) {
		ns = append(ns, n)
	}
	slices.Sort(ns)
	slices.Sort(want)
	if !slices.Equal(ns, want) {
		p.Errorf("there it has %q, expected %q", ns, want)
	}
}

// CA-3: uncommitted changes and new files, without touching anything in the repository.
func TestAsItIsOnTheDisk(t *testing.T) {
	p := newer(t, true)
	r := p.o.Root
	writes(t, r, map[string]string{"a.txt": "one\n", "b.txt": "two\n", "dir/c.txt": "three\n", "extra.txt": "x"})
	gitOne(t, r, "add", ".")
	gitOne(t, r, "commit", "-qm", "x")
	writes(t, r, map[string]string{"a.txt": "stash\n"})
	gitOne(t, r, "stash")
	writes(t, r, map[string]string{"a.txt": "changed\n", "new ñ.txt": "new\n", "b.txt": "in the index\n", "script.sh": "echo\n"})
	gitOne(t, r, "add", "b.txt")
	writes(t, r, map[string]string{"b.txt": "and again\n"})
	os.Remove(filepath.Join(r, "extra.txt"))
	os.Chmod(filepath.Join(r, "script.sh"), 0o755)
	os.Symlink("a.txt", filepath.Join(r, "enlace"))
	// A git hook that would tell if anyone ran it, and settings that would alter the copy.
	writes(t, r, map[string]string{".git/hooks/post-index-change": "#!/bin/sh\ntouch \"" + r + "/../hook\"\n"})
	os.Chmod(filepath.Join(r, ".git/hooks/post-index-change"), 0o755)
	gitOne(t, r, "config", "core.autocrlf", "true")

	before := tree(t, filepath.Join(r, ".git"))
	state := gitOne(t, r, "--no-optional-locks", "status", "--porcelain") + gitOne(t, r, "stash", "list") + gitOne(t, r, "log", "--all", "--format=%H")
	p.carries()
	if d := tree(t, filepath.Join(r, ".git")); !equal(before, d) {
		t.Error("something changed in .git")
	}
	if e := gitOne(t, r, "--no-optional-locks", "status", "--porcelain") + gitOne(t, r, "stash", "list") + gitOne(t, r, "log", "--all", "--format=%H"); e != state {
		t.Errorf("before:\n%s\nafter:\n%s", state, e)
	}
	if _, err := os.Stat(filepath.Join(r, "..", "hook")); err == nil {
		t.Error("a hook was run")
	}
	here := tree(t, r)
	for n := range here {
		if strings.HasPrefix(n, ".git"+string(filepath.Separator)) {
			delete(here, n)
		}
	}
	if there := tree(t, p.d.Folder); !equal(here, there) {
		t.Errorf("here %q\nthere %q", here, there)
	}
}

func equal(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// CA-23
func TestByteByByte(t *testing.T) {
	p := newer(t, true)
	r := p.o.Root
	writes(t, r, map[string]string{".gitattributes": "*.bin filter=lfs diff=lfs merge=lfs -text\n*.txt text eol=lf\n*.id ident\n*.u16 working-tree-encoding=UTF-16\n",
		"big.bin": "real content", "crlf.txt": "a\r\nb\r\n", "v.id": "$Id$\n", "t.u16": "h\x00o\x00", "setting.json": "{}", "Foo.ts": "1",
		".gitignore": "*.log\n", "tracked.log": "git tracks it"})
	gitOne(t, r, "-c", "filter.lfs.clean=cat", "add", "-f", ".gitattributes", "setting.json", "Foo.ts", ".gitignore", "tracked.log", "v.id")
	gitOne(t, r, "commit", "-qm", "x")
	gitOne(t, r, "update-index", "--skip-worktree", "setting.json")
	writes(t, r, map[string]string{"setting.json": "{edited}", "other.log": "it does not travel"})
	p.carries()
	there := tree(t, p.d.Folder)
	for n, c := range map[string]string{"big.bin": "real content", "crlf.txt": "a\r\nb\r\n", "v.id": "$Id$\n", "t.u16": "h\x00o\x00",
		"setting.json": "{edited}", "tracked.log": "git tracks it", "Foo.ts": "1"} {
		if there[n] != c {
			t.Errorf("%s: %q, no %q", n, there[n], c)
		}
	}
	if _, ok := there["other.log"]; ok {
		t.Error("an ignored file travelled")
	}
	// Renamed only in letter case between two copies.
	if err := os.Rename(filepath.Join(r, "Foo.ts"), filepath.Join(r, "foo.ts")); err != nil {
		t.Fatal(err)
	}
	p.carries()
	p.present(".gitattributes", ".gitignore", "setting.json", "crlf.txt", "foo.ts", "big.bin", "tracked.log", "t.u16", "v.id")
}

// R-11: the second time only what changes travels, and nothing if nothing changes.
func TestOnlyWhatChanges(t *testing.T) {
	p := newer(t, true)
	big := make([]byte, 400_000)
	x := uint32(7)
	for i := range big {
		x = x*1664525 + 1013904223
		big[i] = byte(x >> 24)
	}
	writes(t, p.o.Root, map[string]string{"g.dat": string(big), "a.txt": "1"})
	if n := p.carries(); n < 300_000 {
		t.Errorf("the first copy carries %d bytes", n)
	}
	if n := p.carries(); n != 0 {
		t.Errorf("without changes, %d bytes travelled", n)
	}
	big[200_000]++
	writes(t, p.o.Root, map[string]string{"g.dat": string(big), "a.txt": "2"})
	if n := p.carries(); n == 0 || n > 20_000 {
		t.Errorf("with one byte changed, %d travelled", n)
	}
	// CA-29: if something gets lost there, the next one goes whole and arrives fine.
	if err := p.d.Forget(); err != nil {
		t.Fatal(err)
	}
	if n := p.carries(); n < 300_000 {
		t.Errorf("the whole copy carries %d bytes", n)
	}
	if tree(t, p.d.Folder)["g.dat"] != string(big) {
		t.Error("it did not arrive well")
	}
}

// CA-29: a transfer cut halfway is noticed, it does not leave the copy half done.
func TestSendingCutOff(t *testing.T) {
	p := newer(t, true)
	writes(t, p.o.Root, map[string]string{"a.txt": "one"})
	p.carries()
	before := p.d.Latest(ctx)
	writes(t, p.o.Root, map[string]string{"a.txt": strings.Repeat("two", 9000)})
	f, err := p.o.TakeSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := p.o.Pack(ctx, f.Commit, before, &b); err != nil {
		t.Fatal(err)
	}
	if err := p.d.Receive(ctx, bytes.NewReader(b.Bytes()[:b.Len()/2]), ""); err == nil {
		t.Fatal("a half-sent copy was taken as good")
	}
	if p.d.Latest(ctx) != before || tree(t, p.d.Folder)["a.txt"] != "one" {
		t.Error("the copy that was there has changed")
	}
}

// CA-15: what git ignores does not travel, except what is declared; and it stops travelling if
// it is ignored later.
func TestSecrets(t *testing.T) {
	p := newer(t, true)
	writes(t, p.o.Root, map[string]string{".gitignore": ".env*\nlocal/\n", ".env": "CLAVE=1", ".env.test": "X=1", "local/a.json": "a", "local/b.txt": "b", "late.key": "s", "a": "a"})
	p.carries()
	p.present(".gitignore", "a", "late.key")
	p.o.Include = []string{".env.test", "local/*.json", "does-not-exist"}
	p.carries()
	p.present(".gitignore", "a", "late.key", ".env.test", "local/a.json")
	if ns := p.o.Included(); !slices.Equal(ns, []string{".env.test", "local/a.json"}) {
		t.Errorf("%q", ns)
	}
	for n, q := range map[string]bool{"a": false, ".env": true, ".env.test": false, "local/a.json": false, "local/b.txt": true} {
		if p.o.Ignores(ctx, []string{"a", n}) != q {
			t.Errorf("%s: whether it stays behind", n)
		}
	}
	p.o.Include = []string{"local"}
	writes(t, p.o.Root, map[string]string{".gitignore": ".env*\nlocal/\n*.key\n"})
	p.carries()
	p.present(".gitignore", "a", "local/a.json", "local/b.txt")
	p.o.Include = nil
	p.carries()
	p.present(".gitignore", "a")
	p.o.Include = []string{"../*"} // nothing from outside the project
	p.carries()
	p.present(".gitignore", "a")
}

// CA-8 and R-12: dependencies and caches are kept, and what the previous job left is removed.
func TestCleanDestination(t *testing.T) {
	p := newer(t, true)
	writes(t, p.o.Root, map[string]string{".gitignore": "node_modules\ndist\n.next\nsrc/generated\n*.tsbuildinfo\n", "src/a.ts": "a", "package.json": "{}", "old/x.ts": "x"})
	p.carries()
	writes(t, p.d.Folder, map[string]string{"node_modules/x/i.js": "1", "src/generated/client.ts": "g"})
	if _, err := p.d.Installed(ctx); err != nil {
		t.Fatal(err)
	}
	writes(t, p.d.Folder, map[string]string{"src/a.ts": "touched there", "dist/index.js": "d", ".next/BUILD_ID": "1", ".next/cache/w": "c", "tsconfig.tsbuildinfo": "{}",
		"new.snap": "s", "src/generated/client.ts": "g", "reports/one/r.xml": "r", "only/__pycache__/a.pyc": "p"})
	os.Chmod(filepath.Join(p.d.Folder, "reports", "one"), 0o500)
	d, err := p.d.Look(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(d.Changed, []string{"src/a.ts"}) || !slices.Equal(d.Added, []string{"new.snap", "reports/"}) || !slices.Equal(d.Ignored, []string{".next/", "dist/"}) {
		t.Errorf("%+v", d)
	}
	os.RemoveAll(filepath.Join(p.o.Root, "old"))
	p.carries()
	p.present(".gitignore", "package.json", "src/a.ts", "node_modules/x/i.js", "src/generated/client.ts", ".next/cache/w", "tsconfig.tsbuildinfo", "only/__pycache__/a.pyc")
	if tree(t, p.d.Folder)["src/a.ts"] != "a" {
		t.Error("what the previous job changed is still changed")
	}
	if d, err = p.d.Look(ctx); err != nil || len(d.Changed)+len(d.Added)+len(d.Ignored) > 0 {
		t.Errorf("just put: %+v %v", d, err)
	}
	// The whole copy does not lose the dependencies either.
	if err := p.d.Forget(); err != nil {
		t.Fatal(err)
	}
	p.carries()
	if tree(t, p.d.Folder)["src/generated/client.ts"] != "g" {
		t.Error("what the installation generated was lost")
	}
}

// RF-37: the copy is a disposable git: the same files as here and no commits.
func TestRepositoryOfTheCopy(t *testing.T) {
	p := newer(t, true)
	add := func() {
		t.Helper()
		p.carries()
		f, err := p.o.TakeSnapshot(ctx)
		if err == nil {
			err = p.d.Repository(f.Branch, f.Excludes)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	list := func(dir string) string {
		ns := zeros([]byte(gitOne(t, dir, "ls-files", "-z", "--cached", "--others", "--exclude-standard")))
		slices.Sort(ns)
		return strings.Join(ns, "|")
	}
	fails := func(a ...string) {
		t.Helper()
		c := exec.Command("git", a...)
		if c.Dir = p.d.Folder; c.Run() == nil {
			t.Errorf("git %v should fail", a)
		}
	}
	writes(t, p.o.Root, map[string]string{".gitignore": "dist\n*.log\n", ".gitattributes": "* text=auto eol=crlf\n", "a.txt": "one\r\ntwo\r\n", "still.log": "s", "src/café ñ.ts": "x"})
	gitOne(t, p.o.Root, "add", "-f", ".")
	gitOne(t, p.o.Root, "commit", "-qm", "one")
	gitOne(t, p.o.Root, "checkout", "-qb", "topic/one")
	writes(t, p.o.Root, map[string]string{"a.txt": "three\r\n", "new.ts": "n", "dist/x.js": "d", "other.log": "o", "mine": "m", ".git/info/exclude": "mine\n"})
	add()
	if here, there := list(p.o.Root), list(p.d.Folder); here != there || !strings.Contains(here, "new.ts") || !strings.Contains(here, "still.log") {
		t.Errorf("here %q and there %q", here, there)
	}
	gitOne(t, p.d.Folder, "diff", "--exit-code")
	if r := gitOne(t, p.d.Folder, "branch", "--show-current"); r != "topic/one\n" {
		t.Errorf("branch %q", r)
	}
	fails("rev-parse", "--verify", "HEAD")
	fails("log")
	fails("describe", "--always")

	// Whatever the job does to it neither fools trun nor reaches the next one.
	writes(t, p.d.Folder, map[string]string{"a.txt": "touched", "dist/y.js": "y"})
	gitOne(t, p.d.Folder, "add", "-A")
	gitOne(t, p.d.Folder, "commit", "-qm", "there")
	gitOne(t, p.d.Folder, "config", "core.bare", "true")
	if d, err := p.d.Look(ctx); err != nil || !slices.Equal(d.Changed, []string{"a.txt"}) || len(d.Added) > 0 || !slices.Equal(d.Ignored, []string{"dist/"}) {
		t.Errorf("%+v %v", d, err)
	}
	add()
	gitOne(t, p.d.Folder, "diff", "--exit-code")
	fails("log")
	if tree(t, p.d.Folder)["a.txt"] != "three\r\n" || list(p.o.Root) != list(p.d.Folder) {
		t.Error("something of the previous job is left")
	}

	// Off any branch, and without git.
	gitOne(t, p.o.Root, "stash", "-qu")
	gitOne(t, p.o.Root, "checkout", "-q", "--detach")
	add()
	fails("rev-parse", "--verify", "HEAD")
	if err := p.d.Repository("", ""); err != nil || lacks(p.d.Folder, ".git") {
		t.Errorf("without git there is none there either: %v", err)
	}
	if f, err := newer(t, false).o.TakeSnapshot(ctx); err != nil || f.Branch != "" {
		t.Errorf("%+v %v", f, err)
	}
}

// CA-39 and R-8: a worktree inside does not prevent leaving and is not copied; another
// repository does.
func TestRepositoriesInside(t *testing.T) {
	p := newer(t, true)
	r := p.o.Root
	writes(t, r, map[string]string{"a": "a"})
	gitOne(t, r, "add", ".")
	gitOne(t, r, "commit", "-qm", "x")
	gitOne(t, r, "worktree", "add", "-q", ".claude/worktrees/a branch", "-b", "branch")
	foreign, pr, err := p.o.Inside(ctx)
	if err != nil || len(foreign) != 0 || !slices.Equal(pr, []string{".claude/worktrees/a branch"}) {
		t.Fatalf("%q %q %v", foreign, pr, err)
	}
	p.carries()
	p.present("a")
	// From the worktree: its own copy, with the same common .git.
	w := newer(t, false)
	w.o.Root, w.o.Common = filepath.Join(r, ".claude/worktrees/a branch"), p.o.Common
	writes(t, w.o.Root, map[string]string{"b": "b"})
	w.carries()
	w.present("a", "b")

	gitOne(t, r, "init", "-q", "libs/other")
	writes(t, r, map[string]string{"libs/other/x": "x"})
	if foreign, _, err = p.o.Inside(ctx); err != nil || !slices.Equal(foreign, []string{"libs/other"}) {
		t.Errorf("%q %v", foreign, err)
	}
	if _, err := p.o.TakeSnapshot(ctx); err == nil {
		t.Error("it copied a project with another repository inside")
	}
}

// R-8 and RF-44: a folder without git is copied all the same, without dependencies or .env.
func TestWithoutGit(t *testing.T) {
	p := newer(t, false)
	writes(t, p.o.Root, map[string]string{"a.py": "a", "node_modules/x": "x", ".venv/bin/python": "p", ".env": "S=1", "sub/__pycache__/a.pyc": "c", "data.csv": strings.Repeat("1,2\n", 1000)})
	p.carries()
	p.present("a.py", "data.csv")
	if n := p.o.Weighs(1 << 20); n < 4000 || n > 4100 {
		t.Errorf("pesa %d", n)
	}
	if n := p.o.Weighs(100); n <= 100 {
		t.Errorf("it does not say it goes over: %d", n)
	}
	p.o.Include = []string{".env"}
	p.carries()
	p.present("a.py", "data.csv", ".env")
	// Without git nobody knows whether vendor or target are dependencies: they travel, except
	// Cargo's target.
	writes(t, p.o.Root, map[string]string{"vendor/lib.php": "v", "target/x": "t"})
	p.carries()
	p.present("a.py", "data.csv", ".env", "vendor/lib.php", "target/x")
	writes(t, p.o.Root, map[string]string{"Cargo.toml": ""})
	p.carries()
	if _, err := os.Stat(filepath.Join(p.d.Folder, "vendor/lib.php")); err != nil {
		t.Error(err)
	}
	if ex := p.o.excludes(ctx); !strings.Contains(ex, "target\n") || strings.Contains(ex, "vendor") {
		t.Errorf("%q", ex)
	}
}

// A name with accents written in another form, or in another letter case, arrives once.
func TestDiskNames(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("only on case-insensitive disks")
	}
	p := newer(t, true)
	r := p.o.Root
	writes(t, r, map[string]string{"Report.LOG": "i", ".gitignore": "*.log\n*.LOG\n", "cafe\u0301.txt": "c", "Folder/x": "x"})
	gitOne(t, r, "add", "-f", ".")
	os.Rename(filepath.Join(r, "Report.LOG"), filepath.Join(r, "report.log")) // in the index it still has the old name
	p.carries()
	p.present(".gitignore", "report.log", "cafe\u0301.txt", "Folder/x")
	os.Rename(filepath.Join(r, "Folder"), filepath.Join(r, "folder"))
	p.carries()
	p.present(".gitignore", "report.log", "cafe\u0301.txt", "folder/x")
}

// The .env files that git ignores are named if nobody has declared them (R-9 and R-13).
func TestUndeclaredSecrets(t *testing.T) {
	for _, withGit := range []bool{true, false} {
		p := newer(t, withGit)
		writes(t, p.o.Root, map[string]string{".gitignore": ".env*\n!.env.example\nnode_modules\n", ".env.local": "x", "apps/web/.env": "x", ".env.example": "x",
			"node_modules/z/.env": "x", ".envrc": "x"})
		r := p.o.Secrets(ctx)
		slices.Sort(r)
		if !slices.Equal(r, []string{".env.local", "apps/web/.env"}) {
			t.Errorf("with git %v: %v", withGit, r)
		}
		p.o.Include = []string{"apps/web/.env", ".env.*"}
		if r = p.o.Secrets(ctx); len(r) != 0 {
			t.Errorf("with git %v, declared: %v", withGit, r)
		}
	}
}

// Also in a folder that git ignores whole, which it counts as a single one.
func TestHiddenSecrets(t *testing.T) {
	p := newer(t, true)
	writes(t, p.o.Root, map[string]string{".gitignore": "config/local/\n.worktrees\n", "a": "a", "config/local/x/.env": "x", "config/local/y": "y", "config/local/node_modules/.env": "x",
		".worktrees/branch/.env": "x", ".worktrees/branch/.git": "gitdir: x",
		"other/.gitignore": "x\n", "other/x": "x", "other/.env": "it travels"})
	if r := p.o.Secrets(ctx); !slices.Equal(r, []string{"config/local/x/.env"}) {
		t.Errorf("%v", r)
	}
}

// R-30: `build/` is opened if what was expected is inside.
func TestOpens(t *testing.T) {
	d := Target{Folder: t.TempDir()}
	writes(t, d.Folder, map[string]string{"build/client/a.js": "", "other/x": "", "mix/dist/a": "", "mix/rest/b": "", "mix/node_modules/c": ""})
	if r := d.Open([]string{"build/", "other/", "loose"}, []string{"build/client"}); !slices.Equal(r, []string{"build/client/", "other/", "loose"}) {
		t.Errorf("%q", r)
	}
	if r := d.Open([]string{"mix/"}, []string{"mix/dist/"}); !slices.Equal(r, []string{"mix/dist/", "mix/rest/"}) {
		t.Errorf("%q", r)
	}
}

// The card remembers where there are copies, to delete them when the folder no longer exists.
func TestTokens(t *testing.T) {
	p := newer(t, true)
	writes(t, p.o.Root, map[string]string{"a": "x"})
	p.carries()
	for _, e := range []string{"k1", "k2", "k1"} {
		if err := p.o.Note(ctx, e, "web-"+e); err != nil {
			t.Fatal(err)
		}
	}
	fs := Cards(filepath.Dir(p.o.Store))
	if len(fs) != 1 || fs[0].Root != p.o.Root || len(fs[0].Copies) != 2 || fs[0].Copies["k2"] != "web-k2" || fs[0].Surplus() {
		t.Fatalf("%+v", fs)
	}
	if err := Compact(ctx, p.o.Store); err != nil {
		t.Error(err)
	}
	if n := p.carries(); n != 0 {
		t.Errorf("after compacting, %d bytes travel", n)
	}
	// A folder that cannot be read is not a deleted folder.
	parent := filepath.Dir(p.o.Root)
	_ = os.Chmod(parent, 0)
	if fs[0].Surplus() && os.Getuid() != 0 {
		t.Error("not being able to read it does not mean it does not exist")
	}
	_ = os.Chmod(parent, 0o700)
	if err := os.RemoveAll(p.o.Root); err != nil {
		t.Fatal(err)
	}
	if !fs[0].Surplus() {
		t.Error("deleted, it is not needed")
	}
	if err := fs[0].Forget(); err != nil || len(Cards(filepath.Dir(p.o.Store))) != 0 {
		t.Errorf("it is not forgotten: %v", err)
	}
}

// R-8: a repository that git ignores, or one inside a folder without git, would not travel: if
// there are tests inside, they would be missing there without anything failing. And replacing an
// output that is one would lose whatever has not been pushed.
func TestRepositoriesNotSeen(t *testing.T) {
	p := newer(t, true)
	writes(t, p.o.Root, map[string]string{".gitignore": "/api/\n/dist/\nnode_modules\n", "a": "a", "dist/index.html": "h", "build/x": "x"})
	for _, n := range []string{"api", "node_modules/x"} {
		gitOne(t, p.o.Root, "init", "-q", n)
	}
	foreign, _, err := p.o.Inside(ctx)
	if err != nil || !slices.Equal(foreign, []string{"api"}) {
		t.Errorf("ignored: %q %v", foreign, err)
	}
	if p.o.WithRepo("dist") || p.o.WithRepo("not-there") {
		t.Error("dist is not a repository yet")
	}
	gitOne(t, p.o.Root, "init", "-q", "dist")
	if !p.o.WithRepo("dist") || !p.o.WithRepo(".") || p.o.WithRepo("build") {
		t.Error("the repository in dist is not seen")
	}

	q := newer(t, false)
	writes(t, q.o.Root, map[string]string{"web/test_a.py": "a", "api/tests/test_b.py": "b"})
	if foreign, _, err = q.o.Inside(ctx); err != nil || len(foreign) != 0 {
		t.Errorf("without repositories: %q %v", foreign, err)
	}
	gitOne(t, q.o.Root, "init", "-q", "api")
	if foreign, _, err = q.o.Inside(ctx); err != nil || !slices.Equal(foreign, []string{"api"}) {
		t.Errorf("without git: %q %v", foreign, err)
	}
	if _, err := q.o.TakeSnapshot(ctx); err == nil {
		t.Error("it copied the folder without one of its repositories")
	}
}

// With thousands of paths they cannot all be passed to git at once.
func TestManyPaths(t *testing.T) {
	p := newer(t, true)
	writes(t, p.o.Root, map[string]string{"data/one.json": "1", "data/other.json": "2", "dir/a/b": "3"})
	gitOne(t, p.o.Root, "add", ".")
	paths := []string{"data/one.json", "dir/"}
	for i := range 14000 {
		paths = append(paths, fmt.Sprintf("data/%s%d.json", strings.Repeat("n", 70), i))
	}
	for _, rs := range [][]string{paths[:2], paths} {
		if ns, err := p.o.Tracked(ctx, rs...); err != nil || !slices.Equal(ns, []string{"data/one.json", "dir/a/b"}) {
			t.Errorf("with %d paths: %q %v", len(rs), ns, err)
		}
	}
}

// Ctrl-C while another trun of the same folder is reading it.
func TestLockListens(t *testing.T) {
	p := newer(t, true)
	release, err := p.o.git().lockFile(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	c, end := context.WithTimeout(ctx, 100*time.Millisecond)
	defer end()
	if _, err := p.o.TakeSnapshot(c); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("%v", err)
	}
}
