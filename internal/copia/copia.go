// Package copia lleva una carpeta a otro equipo tal como está en el disco (0003, R-10 a
// R-12). Usa un repositorio git propio, fuera del proyecto, solo como almacén: del
// repositorio de la persona únicamente se lee.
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

// git es un repositorio propio con una carpeta como árbol de trabajo.
type git struct{ dir, tree string }

// Lo que se pone en cada llamada manda sobre la configuración de la persona: los
// ficheros viajan byte a byte, sin ganchos y sin que nada quede en segundo plano.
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

// sinGit quita lo que git deja en el entorno de sus ganchos: trun puede correr en uno.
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
			return nil, errors.New("falta git")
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

// preparar crea el repositorio si falta y fija qué se ignora.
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

// cerrojo evita que dos trabajos de la misma carpeta la lean a la vez.
func (g git) lockFile(ctx context.Context) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(g.dir), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(g.dir+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for { // con LOCK_EX a secas no se atendería a Ctrl-C mientras lo tiene otro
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
	// Con el cerrojo en la mano, un index.lock solo puede ser de alguien que murió.
	_ = os.Remove(filepath.Join(g.dir, "index.lock"))
	return func() { f.Close() }, nil
}

// Huella identifica una ruta con letras que valen en cualquier sistema de ficheros.
func Fingerprint(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:6])
}

// Origen es la carpeta que se copia.
type Origin struct {
	Root    string
	Common  string   // la carpeta .git que comparten sus worktrees; vacía sin git
	Include []string // ignorados por git que el proyecto pide copiar
	Store   string   // dónde se guarda el repositorio propio
}

func (o Origin) git() git { return git{o.Store, o.Root} }

// Foto es una copia lista para mandar.
type Snapshot struct {
	Commit   string
	Excludes string // lo que aquí se ignora por fuera de los .gitignore
	Branch   string // la de aquí, `refs/heads/…`; vacía si la carpeta no usa git
}

const noBranch = "refs/heads/trun" // la de una carpeta con git que no está en ninguna

func (o Origin) own(ctx context.Context, args ...string) ([]byte, error) {
	return o.ownWith(ctx, nil, args...)
}

func (o Origin) ownWith(ctx context.Context, input io.Reader, args ...string) ([]byte, error) {
	c := exec.CommandContext(ctx, "git", append([]string{"-c", "core.fsmonitor=false", "-c", "core.quotePath=false"}, args...)...)
	c.Dir, c.Env = o.Root, noGit(os.Environ())
	return runCmd(c, input)
}

// Dentro busca otros repositorios en la carpeta: los ajenos impiden que salga, y los
// worktrees propios simplemente no se copian (R-8). También mira en lo que git ignora: no
// viaja, y si dentro hay tests, allí faltarían sin que nada fallara.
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
	for _, n := range zeros(newOnes.b) { // git no entra en otro repositorio: lo da con barra final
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

// repositorios busca carpetas con su propio .git, sin entrar en dependencias ni cachés.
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

// ConRepo dice si en una carpeta del proyecto, o dentro de ella, hay un repositorio: el de
// gh-pages en `dist`, por ejemplo. Sustituirla lo borraría.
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

// excluye junta lo que aquí se ignora por fuera de los .gitignore de la carpeta.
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

// sinGitIgnora es lo que no se copia de una carpeta sin git: dependencias, cachés y, por
// si llevan contraseñas, los .env (R-13).
func (o Origin) noGitIgnore() []string {
	r := slices.DeleteFunc(slices.Clone(caches), o.travelsWithoutGit)
	return append(r, ".env", ".env.*", "!.env.example", ".DS_Store")
}

// viajaSinGit: una carpeta que con git se sabría si es del proyecto. `target` solo es una
// caché si lo compila Cargo o Maven.
func (o Origin) travelsWithoutGit(n string) bool {
	if o.Common != "" || !slices.Contains(doubtful, n) {
		return false
	}
	return n != "target" || !lacks(o.Root, "Cargo.toml") && !lacks(o.Root, "pom.xml")
}

func lacks(dir, n string) bool { _, err := os.Stat(filepath.Join(dir, n)); return err == nil }

// Fotografiar guarda la carpeta tal como está ahora. No escribe nada en ella ni en su
// repositorio.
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
		return Snapshot{}, fmt.Errorf("tiene otro repositorio dentro (%s)", guests[0])
	}
	f := Snapshot{Excludes: o.excludes(ctx)}
	if o.Common != "" {
		b, _ := o.own(ctx, "symbolic-ref", "-q", "HEAD") // falla si no está en ninguna rama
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
	// Lo que se copió otra vez y ahora se ignora deja de viajar.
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

// aLaFuerza es lo que viaja aunque se ignore: lo que git ya sigue y lo declarado.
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
			continue // de fuera del proyecto, o del repositorio: nunca
		}
		present, err := filepath.Glob(filepath.Join(literalGlob(o.Root), p))
		if err != nil {
			return nil, fmt.Errorf("[copia] incluir: %q no es un patrón válido", p)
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

// soloExactos quita del índice los nombres que no salen tal cual al listar la carpeta:
// en un disco que no distingue mayúsculas, el nombre viejo sigue respondiendo.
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

// nombreReal devuelve la ruta con los nombres del disco, o vacío si no está o pasa por
// un enlace.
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
				if i2 < 0 { // otra forma de escribir los acentos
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

// literal escribe un nombre como patrón de .gitignore que solo casa con él.
func literal(n string) string {
	return strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`, " ", `\ `).Replace(n)
}

func literalGlob(n string) string {
	return strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`).Replace(n)
}

// Tiene dice si aquí se conserva una copia anterior, para mandar solo lo que cambia.
func (o Origin) Has(ctx context.Context, commit string) bool {
	if commit == "" || strings.HasPrefix(commit, "-") {
		return false
	}
	_, err := git{dir: o.Store}.do(ctx, "cat-file", "-e", commit+"^{commit}")
	return err == nil
}

// Empaquetar escribe lo que le falta a quien ya tiene base; sin base, todo.
func (o Origin) Pack(ctx context.Context, commit, base string, w io.Writer) error {
	args, asks := []string{"pack-objects", "--revs", "--stdout", "-q", "--delta-base-offset"}, commit+"\n"
	if base != "" {
		// --shallow: las copias no tienen padre, y sin esto git no compara con la anterior.
		args, asks = append(args, "--thin", "--shallow"), asks+"^"+base+"\n"
	} else {
		args = append(args, "--window=0") // entera: comparar ficheros entre sí tarda más de lo que ahorra
	}
	c := git{dir: o.Store}.order(ctx, args...)
	var bad bytes.Buffer
	c.Stdin, c.Stdout, c.Stderr = strings.NewReader(asks), w, &bad
	if err := c.Run(); err != nil {
		return fmt.Errorf("git pack-objects: %w: %s", err, strings.TrimSpace(bad.String()))
	}
	return nil
}

// Entregada apunta qué copia tiene un equipo, para que la limpieza no la borre.
func (o Origin) Delivered(ctx context.Context, peer, commit string) error {
	_, err := git{dir: o.Store}.do(ctx, "update-ref", "refs/trun/"+Fingerprint(peer), commit)
	return err
}

// Pesa suma lo que ocupa una carpeta sin git, sin lo que no se copia, y para en cuanto
// pasa del máximo.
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
