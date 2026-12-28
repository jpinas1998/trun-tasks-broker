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
	p := &probe{T: t, o: Origin{Root: filepath.Join(d, "aquí", "mi web"), Store: filepath.Join(d, "objetos", "a.git")},
		d: Target{Store: filepath.Join(d, "mirrors", "a.git"), Folder: filepath.Join(d, "allí", "web")}}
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
		p.Errorf("allí hay %q, se esperaba %q", ns, want)
	}
}

// CA-3: uncommitted changes and new files, without touching anything in the repository.
func TestTalComoEstaEnElDisco(t *testing.T) {
	p := newer(t, true)
	r := p.o.Root
	writes(t, r, map[string]string{"a.txt": "uno\n", "b.txt": "dos\n", "dir/c.txt": "tres\n", "sobra.txt": "x"})
	gitOne(t, r, "add", ".")
	gitOne(t, r, "commit", "-qm", "x")
	writes(t, r, map[string]string{"a.txt": "stash\n"})
	gitOne(t, r, "stash")
	writes(t, r, map[string]string{"a.txt": "cambiado\n", "nuevo ñ.txt": "nuevo\n", "b.txt": "en el índice\n", "guion.sh": "echo\n"})
	gitOne(t, r, "add", "b.txt")
	writes(t, r, map[string]string{"b.txt": "y otra vez\n"})
	os.Remove(filepath.Join(r, "sobra.txt"))
	os.Chmod(filepath.Join(r, "guion.sh"), 0o755)
	os.Symlink("a.txt", filepath.Join(r, "enlace"))
	// A git hook that would tell if anyone ran it, and settings that would alter the copy.
	writes(t, r, map[string]string{".git/hooks/post-index-change": "#!/bin/sh\ntouch \"" + r + "/../gancho\"\n"})
	os.Chmod(filepath.Join(r, ".git/hooks/post-index-change"), 0o755)
	gitOne(t, r, "config", "core.autocrlf", "true")

	before := tree(t, filepath.Join(r, ".git"))
	state := gitOne(t, r, "--no-optional-locks", "status", "--porcelain") + gitOne(t, r, "stash", "list") + gitOne(t, r, "log", "--all", "--format=%H")
	p.carries()
	if d := tree(t, filepath.Join(r, ".git")); !equal(before, d) {
		t.Error("ha cambiado algo en .git")
	}
	if e := gitOne(t, r, "--no-optional-locks", "status", "--porcelain") + gitOne(t, r, "stash", "list") + gitOne(t, r, "log", "--all", "--format=%H"); e != state {
		t.Errorf("antes:\n%s\ndespués:\n%s", state, e)
	}
	if _, err := os.Stat(filepath.Join(r, "..", "gancho")); err == nil {
		t.Error("se ha ejecutado un gancho")
	}
	here := tree(t, r)
	for n := range here {
		if strings.HasPrefix(n, ".git"+string(filepath.Separator)) {
			delete(here, n)
		}
	}
	if there := tree(t, p.d.Folder); !equal(here, there) {
		t.Errorf("aquí %q\nallí %q", here, there)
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
func TestByteAByte(t *testing.T) {
	p := newer(t, true)
	r := p.o.Root
	writes(t, r, map[string]string{".gitattributes": "*.bin filter=lfs diff=lfs merge=lfs -text\n*.txt text eol=lf\n*.id ident\n*.u16 working-tree-encoding=UTF-16\n",
		"grande.bin": "contenido de verdad", "crlf.txt": "a\r\nb\r\n", "v.id": "$Id$\n", "t.u16": "h\x00o\x00", "ajuste.json": "{}", "Foo.ts": "1",
		".gitignore": "*.log\n", "seguido.log": "lo sigue git"})
	gitOne(t, r, "-c", "filter.lfs.clean=cat", "add", "-f", ".gitattributes", "ajuste.json", "Foo.ts", ".gitignore", "seguido.log", "v.id")
	gitOne(t, r, "commit", "-qm", "x")
	gitOne(t, r, "update-index", "--skip-worktree", "ajuste.json")
	writes(t, r, map[string]string{"ajuste.json": "{editado}", "otro.log": "no viaja"})
	p.carries()
	there := tree(t, p.d.Folder)
	for n, c := range map[string]string{"grande.bin": "contenido de verdad", "crlf.txt": "a\r\nb\r\n", "v.id": "$Id$\n", "t.u16": "h\x00o\x00",
		"ajuste.json": "{editado}", "seguido.log": "lo sigue git", "Foo.ts": "1"} {
		if there[n] != c {
			t.Errorf("%s: %q, no %q", n, there[n], c)
		}
	}
	if _, ok := there["otro.log"]; ok {
		t.Error("ha viajado un fichero ignorado")
	}
	// Renamed only in letter case between two copies.
	if err := os.Rename(filepath.Join(r, "Foo.ts"), filepath.Join(r, "foo.ts")); err != nil {
		t.Fatal(err)
	}
	p.carries()
	p.present(".gitattributes", ".gitignore", "ajuste.json", "crlf.txt", "foo.ts", "grande.bin", "seguido.log", "t.u16", "v.id")
}

// R-11: the second time only what changes travels, and nothing if nothing changes.
func TestSoloLoQueCambia(t *testing.T) {
	p := newer(t, true)
	big := make([]byte, 400_000)
	x := uint32(7)
	for i := range big {
		x = x*1664525 + 1013904223
		big[i] = byte(x >> 24)
	}
	writes(t, p.o.Root, map[string]string{"g.dat": string(big), "a.txt": "1"})
	if n := p.carries(); n < 300_000 {
		t.Errorf("la primera copia lleva %d bytes", n)
	}
	if n := p.carries(); n != 0 {
		t.Errorf("sin cambios han viajado %d bytes", n)
	}
	big[200_000]++
	writes(t, p.o.Root, map[string]string{"g.dat": string(big), "a.txt": "2"})
	if n := p.carries(); n == 0 || n > 20_000 {
		t.Errorf("con un byte cambiado han viajado %d", n)
	}
	// CA-29: if something gets lost there, the next one goes whole and arrives fine.
	if err := p.d.Forget(); err != nil {
		t.Fatal(err)
	}
	if n := p.carries(); n < 300_000 {
		t.Errorf("la copia entera lleva %d bytes", n)
	}
	if tree(t, p.d.Folder)["g.dat"] != string(big) {
		t.Error("no ha llegado bien")
	}
}

// CA-29: a transfer cut halfway is noticed, it does not leave the copy half done.
func TestEnvioCortado(t *testing.T) {
	p := newer(t, true)
	writes(t, p.o.Root, map[string]string{"a.txt": "uno"})
	p.carries()
	before := p.d.Latest(ctx)
	writes(t, p.o.Root, map[string]string{"a.txt": strings.Repeat("dos", 9000)})
	f, err := p.o.TakeSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := p.o.Pack(ctx, f.Commit, before, &b); err != nil {
		t.Fatal(err)
	}
	if err := p.d.Receive(ctx, bytes.NewReader(b.Bytes()[:b.Len()/2]), ""); err == nil {
		t.Fatal("un envío a medias se ha dado por bueno")
	}
	if p.d.Latest(ctx) != before || tree(t, p.d.Folder)["a.txt"] != "uno" {
		t.Error("la copia que había ha cambiado")
	}
}

// CA-15: what git ignores does not travel, except what is declared; and it stops travelling if
// it is ignored later.
func TestSecretos(t *testing.T) {
	p := newer(t, true)
	writes(t, p.o.Root, map[string]string{".gitignore": ".env*\nlocal/\n", ".env": "CLAVE=1", ".env.test": "X=1", "local/a.json": "a", "local/b.txt": "b", "tarde.key": "s", "a": "a"})
	p.carries()
	p.present(".gitignore", "a", "tarde.key")
	p.o.Include = []string{".env.test", "local/*.json", "no-existe"}
	p.carries()
	p.present(".gitignore", "a", "tarde.key", ".env.test", "local/a.json")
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
func TestDestinoLimpio(t *testing.T) {
	p := newer(t, true)
	writes(t, p.o.Root, map[string]string{".gitignore": "node_modules\ndist\n.next\nsrc/generado\n*.tsbuildinfo\n", "src/a.ts": "a", "package.json": "{}", "viejo/x.ts": "x"})
	p.carries()
	writes(t, p.d.Folder, map[string]string{"node_modules/x/i.js": "1", "src/generado/cliente.ts": "g"})
	if _, err := p.d.Installed(ctx); err != nil {
		t.Fatal(err)
	}
	writes(t, p.d.Folder, map[string]string{"src/a.ts": "tocado allí", "dist/index.js": "d", ".next/BUILD_ID": "1", ".next/cache/w": "c", "tsconfig.tsbuildinfo": "{}",
		"nuevo.snap": "s", "src/generado/cliente.ts": "g", "informes/uno/r.xml": "r", "solo/__pycache__/a.pyc": "p"})
	os.Chmod(filepath.Join(p.d.Folder, "informes", "uno"), 0o500)
	d, err := p.d.Look(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(d.Changed, []string{"src/a.ts"}) || !slices.Equal(d.Added, []string{"informes/", "nuevo.snap"}) || !slices.Equal(d.Ignored, []string{".next/", "dist/"}) {
		t.Errorf("%+v", d)
	}
	os.RemoveAll(filepath.Join(p.o.Root, "viejo"))
	p.carries()
	p.present(".gitignore", "package.json", "src/a.ts", "node_modules/x/i.js", "src/generado/cliente.ts", ".next/cache/w", "tsconfig.tsbuildinfo", "solo/__pycache__/a.pyc")
	if tree(t, p.d.Folder)["src/a.ts"] != "a" {
		t.Error("lo que el trabajo anterior cambió sigue cambiado")
	}
	if d, err = p.d.Look(ctx); err != nil || len(d.Changed)+len(d.Added)+len(d.Ignored) > 0 {
		t.Errorf("recién puesta: %+v %v", d, err)
	}
	// The whole copy does not lose the dependencies either.
	if err := p.d.Forget(); err != nil {
		t.Fatal(err)
	}
	p.carries()
	if tree(t, p.d.Folder)["src/generado/cliente.ts"] != "g" {
		t.Error("se ha perdido lo que generó la instalación")
	}
}

// RF-37: the copy is a disposable git: the same files as here and no commits.
func TestRepositorioDeLaCopia(t *testing.T) {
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
			t.Errorf("git %v tendría que fallar", a)
		}
	}
	writes(t, p.o.Root, map[string]string{".gitignore": "dist\n*.log\n", ".gitattributes": "* text=auto eol=crlf\n", "a.txt": "uno\r\ndos\r\n", "sigue.log": "s", "src/niño á.ts": "x"})
	gitOne(t, p.o.Root, "add", "-f", ".")
	gitOne(t, p.o.Root, "commit", "-qm", "uno")
	gitOne(t, p.o.Root, "checkout", "-qb", "tema/uno")
	writes(t, p.o.Root, map[string]string{"a.txt": "tres\r\n", "nuevo.ts": "n", "dist/x.js": "d", "otro.log": "o", "mío": "m", ".git/info/exclude": "mío\n"})
	add()
	if here, there := list(p.o.Root), list(p.d.Folder); here != there || !strings.Contains(here, "nuevo.ts") || !strings.Contains(here, "sigue.log") {
		t.Errorf("aquí %q y allí %q", here, there)
	}
	gitOne(t, p.d.Folder, "diff", "--exit-code")
	if r := gitOne(t, p.d.Folder, "branch", "--show-current"); r != "tema/uno\n" {
		t.Errorf("rama %q", r)
	}
	fails("rev-parse", "--verify", "HEAD")
	fails("log")
	fails("describe", "--always")

	// Whatever the job does to it neither fools trun nor reaches the next one.
	writes(t, p.d.Folder, map[string]string{"a.txt": "tocado", "dist/y.js": "y"})
	gitOne(t, p.d.Folder, "add", "-A")
	gitOne(t, p.d.Folder, "commit", "-qm", "allí")
	gitOne(t, p.d.Folder, "config", "core.bare", "true")
	if d, err := p.d.Look(ctx); err != nil || !slices.Equal(d.Changed, []string{"a.txt"}) || len(d.Added) > 0 || !slices.Equal(d.Ignored, []string{"dist/"}) {
		t.Errorf("%+v %v", d, err)
	}
	add()
	gitOne(t, p.d.Folder, "diff", "--exit-code")
	fails("log")
	if tree(t, p.d.Folder)["a.txt"] != "tres\r\n" || list(p.o.Root) != list(p.d.Folder) {
		t.Error("queda algo del trabajo anterior")
	}

	// Off any branch, and without git.
	gitOne(t, p.o.Root, "stash", "-qu")
	gitOne(t, p.o.Root, "checkout", "-q", "--detach")
	add()
	fails("rev-parse", "--verify", "HEAD")
	if err := p.d.Repository("", ""); err != nil || lacks(p.d.Folder, ".git") {
		t.Errorf("sin git allí tampoco lo hay: %v", err)
	}
	if f, err := newer(t, false).o.TakeSnapshot(ctx); err != nil || f.Branch != "" {
		t.Errorf("%+v %v", f, err)
	}
}

// CA-39 and R-8: a worktree inside does not prevent leaving and is not copied; another
// repository does.
func TestRepositoriosDentro(t *testing.T) {
	p := newer(t, true)
	r := p.o.Root
	writes(t, r, map[string]string{"a": "a"})
	gitOne(t, r, "add", ".")
	gitOne(t, r, "commit", "-qm", "x")
	gitOne(t, r, "worktree", "add", "-q", ".claude/worktrees/una rama", "-b", "rama")
	aj, pr, err := p.o.Inside(ctx)
	if err != nil || len(aj) != 0 || !slices.Equal(pr, []string{".claude/worktrees/una rama"}) {
		t.Fatalf("%q %q %v", aj, pr, err)
	}
	p.carries()
	p.present("a")
	// From the worktree: its own copy, with the same common .git.
	w := newer(t, false)
	w.o.Root, w.o.Common = filepath.Join(r, ".claude/worktrees/una rama"), p.o.Common
	writes(t, w.o.Root, map[string]string{"b": "b"})
	w.carries()
	w.present("a", "b")

	gitOne(t, r, "init", "-q", "libs/otra")
	writes(t, r, map[string]string{"libs/otra/x": "x"})
	if aj, _, err = p.o.Inside(ctx); err != nil || !slices.Equal(aj, []string{"libs/otra"}) {
		t.Errorf("%q %v", aj, err)
	}
	if _, err := p.o.TakeSnapshot(ctx); err == nil {
		t.Error("ha copiado un proyecto con otro repositorio dentro")
	}
}

// R-8 and RF-44: a folder without git is copied all the same, without dependencies or .env.
func TestSinGit(t *testing.T) {
	p := newer(t, false)
	writes(t, p.o.Root, map[string]string{"a.py": "a", "node_modules/x": "x", ".venv/bin/python": "p", ".env": "S=1", "sub/__pycache__/a.pyc": "c", "datos.csv": strings.Repeat("1,2\n", 1000)})
	p.carries()
	p.present("a.py", "datos.csv")
	if n := p.o.Weighs(1 << 20); n < 4000 || n > 4100 {
		t.Errorf("pesa %d", n)
	}
	if n := p.o.Weighs(100); n <= 100 {
		t.Errorf("no avisa de que se pasa: %d", n)
	}
	p.o.Include = []string{".env"}
	p.carries()
	p.present("a.py", "datos.csv", ".env")
	// Without git nobody knows whether vendor or target are dependencies: they travel, except
	// Cargo's target.
	writes(t, p.o.Root, map[string]string{"vendor/lib.php": "v", "target/x": "t"})
	p.carries()
	p.present("a.py", "datos.csv", ".env", "vendor/lib.php", "target/x")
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
func TestNombresDelDisco(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("solo en discos que no distinguen mayúsculas")
	}
	p := newer(t, true)
	r := p.o.Root
	writes(t, r, map[string]string{"Informe.LOG": "i", ".gitignore": "*.log\n*.LOG\n", "cafe\u0301.txt": "c", "Carpeta/x": "x"})
	gitOne(t, r, "add", "-f", ".")
	os.Rename(filepath.Join(r, "Informe.LOG"), filepath.Join(r, "informe.log")) // in the index it still has the old name
	p.carries()
	p.present(".gitignore", "informe.log", "cafe\u0301.txt", "Carpeta/x")
	os.Rename(filepath.Join(r, "Carpeta"), filepath.Join(r, "carpeta"))
	p.carries()
	p.present(".gitignore", "informe.log", "cafe\u0301.txt", "carpeta/x")
}

// The .env files that git ignores are named if nobody has declared them (R-9 and R-13).
func TestSecretosSinDeclarar(t *testing.T) {
	for _, withGit := range []bool{true, false} {
		p := newer(t, withGit)
		writes(t, p.o.Root, map[string]string{".gitignore": ".env*\n!.env.example\nnode_modules\n", ".env.local": "x", "apps/web/.env": "x", ".env.example": "x",
			"node_modules/z/.env": "x", ".envrc": "x"})
		r := p.o.Secrets(ctx)
		slices.Sort(r)
		if !slices.Equal(r, []string{".env.local", "apps/web/.env"}) {
			t.Errorf("con git %v: %v", withGit, r)
		}
		p.o.Include = []string{"apps/web/.env", ".env.*"}
		if r = p.o.Secrets(ctx); len(r) != 0 {
			t.Errorf("con git %v, declarados: %v", withGit, r)
		}
	}
}

// Also in a folder that git ignores whole, which it counts as a single one.
func TestSecretosEscondidos(t *testing.T) {
	p := newer(t, true)
	writes(t, p.o.Root, map[string]string{".gitignore": "config/local/\n.worktrees\n", "a": "a", "config/local/x/.env": "x", "config/local/y": "y", "config/local/node_modules/.env": "x",
		".worktrees/rama/.env": "x", ".worktrees/rama/.git": "gitdir: x",
		"otra/.gitignore": "x\n", "otra/x": "x", "otra/.env": "viaja"})
	if r := p.o.Secrets(ctx); !slices.Equal(r, []string{"config/local/x/.env"}) {
		t.Errorf("%v", r)
	}
}

// R-30: `build/` is opened if what was expected is inside.
func TestAbrir(t *testing.T) {
	d := Target{Folder: t.TempDir()}
	writes(t, d.Folder, map[string]string{"build/client/a.js": "", "otra/x": "", "mezcla/dist/a": "", "mezcla/resto/b": "", "mezcla/node_modules/c": ""})
	if r := d.Open([]string{"build/", "otra/", "suelto"}, []string{"build/client"}); !slices.Equal(r, []string{"build/client/", "otra/", "suelto"}) {
		t.Errorf("%q", r)
	}
	if r := d.Open([]string{"mezcla/"}, []string{"mezcla/dist/"}); !slices.Equal(r, []string{"mezcla/dist/", "mezcla/resto/"}) {
		t.Errorf("%q", r)
	}
}

// The card remembers where there are copies, to delete them when the folder no longer exists.
func TestFichas(t *testing.T) {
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
		t.Errorf("tras compactar viajan %d bytes", n)
	}
	// A folder that cannot be read is not a deleted folder.
	parent := filepath.Dir(p.o.Root)
	_ = os.Chmod(parent, 0)
	if fs[0].Surplus() && os.Getuid() != 0 {
		t.Error("no poder leerla no es que no exista")
	}
	_ = os.Chmod(parent, 0o700)
	if err := os.RemoveAll(p.o.Root); err != nil {
		t.Fatal(err)
	}
	if !fs[0].Surplus() {
		t.Error("borrada, sobra")
	}
	if err := fs[0].Forget(); err != nil || len(Cards(filepath.Dir(p.o.Store))) != 0 {
		t.Errorf("no se olvida: %v", err)
	}
}

// R-8: a repository that git ignores, or one inside a folder without git, would not travel: if
// there are tests inside, they would be missing there without anything failing. And replacing an
// output that is one would lose whatever has not been pushed.
func TestRepositoriosQueNoSeVen(t *testing.T) {
	p := newer(t, true)
	writes(t, p.o.Root, map[string]string{".gitignore": "/api/\n/dist/\nnode_modules\n", "a": "a", "dist/index.html": "h", "build/x": "x"})
	for _, n := range []string{"api", "node_modules/x"} {
		gitOne(t, p.o.Root, "init", "-q", n)
	}
	aj, _, err := p.o.Inside(ctx)
	if err != nil || !slices.Equal(aj, []string{"api"}) {
		t.Errorf("ignorado: %q %v", aj, err)
	}
	if p.o.WithRepo("dist") || p.o.WithRepo("no-esta") {
		t.Error("dist todavía no es un repositorio")
	}
	gitOne(t, p.o.Root, "init", "-q", "dist")
	if !p.o.WithRepo("dist") || !p.o.WithRepo(".") || p.o.WithRepo("build") {
		t.Error("no se ve el repositorio de dist")
	}

	q := newer(t, false)
	writes(t, q.o.Root, map[string]string{"web/test_a.py": "a", "api/tests/test_b.py": "b"})
	if aj, _, err = q.o.Inside(ctx); err != nil || len(aj) != 0 {
		t.Errorf("sin repositorios: %q %v", aj, err)
	}
	gitOne(t, q.o.Root, "init", "-q", "api")
	if aj, _, err = q.o.Inside(ctx); err != nil || !slices.Equal(aj, []string{"api"}) {
		t.Errorf("sin git: %q %v", aj, err)
	}
	if _, err := q.o.TakeSnapshot(ctx); err == nil {
		t.Error("ha copiado la carpeta sin uno de sus repositorios")
	}
}

// With thousands of paths they cannot all be passed to git at once.
func TestMuchasRutas(t *testing.T) {
	p := newer(t, true)
	writes(t, p.o.Root, map[string]string{"datos/uno.json": "1", "datos/otro.json": "2", "dir/a/b": "3"})
	gitOne(t, p.o.Root, "add", ".")
	paths := []string{"datos/uno.json", "dir/"}
	for i := range 14000 {
		paths = append(paths, fmt.Sprintf("datos/%s%d.json", strings.Repeat("n", 70), i))
	}
	for _, rs := range [][]string{paths[:2], paths} {
		if ns, err := p.o.Tracked(ctx, rs...); err != nil || !slices.Equal(ns, []string{"datos/uno.json", "dir/a/b"}) {
			t.Errorf("con %d rutas: %q %v", len(rs), ns, err)
		}
	}
}

// Ctrl-C while another trun of the same folder is reading it.
func TestCerrojoAtiende(t *testing.T) {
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
