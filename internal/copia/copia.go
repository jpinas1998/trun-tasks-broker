// Package copia lleva una carpeta a otro equipo tal como está en el disco (0003, R-10 a
// R-12). Usa un repositorio git propio, fuera del proyecto, solo como almacén: del
// repositorio de la persona únicamente se lee.
package copia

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
type git struct{ dir, arbol string }

// Lo que se pone en cada llamada manda sobre la configuración de la persona: los
// ficheros viajan byte a byte, sin ganchos y sin que nada quede en segundo plano.
var fijas = []string{"-c", "core.autocrlf=false", "-c", "core.safecrlf=false", "-c", "core.ignorecase=false", "-c", "core.precomposeunicode=false",
	"-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false", "-c", "core.splitIndex=false", "-c", "core.hooksPath=" + os.DevNull, "-c", "core.fsync=none", "-c", "core.compression=1",
	"-c", "core.fileMode=true", "-c", "core.sparseCheckout=false", "-c", "core.quotePath=false", "-c", "gc.auto=0", "-c", "pack.threads=2",
	"-c", "advice.addEmbeddedRepo=false", "-c", "submodule.recurse=false"}

const sinFiltros = "* -text -filter -ident -working-tree-encoding -eol\n"

func (g git) orden(ctx context.Context, args ...string) *exec.Cmd {
	a := append(slices.Clone(fijas), "--git-dir="+g.dir)
	if g.arbol != "" {
		a = append(a, "--work-tree="+g.arbol)
	}
	c := exec.CommandContext(ctx, "git", append(a, args...)...)
	c.Dir, c.Env = g.arbol, sinGit(os.Environ())
	return c
}

// sinGit quita lo que git deja en el entorno de sus ganchos: trun puede correr en uno.
func sinGit(env []string) []string {
	env = slices.DeleteFunc(slices.Clone(env), func(v string) bool { return strings.HasPrefix(v, "GIT_") })
	return append(env, "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C",
		"GIT_AUTHOR_NAME=trun", "GIT_AUTHOR_EMAIL=trun@localhost", "GIT_AUTHOR_DATE=2000-01-01T00:00:00+0000",
		"GIT_COMMITTER_NAME=trun", "GIT_COMMITTER_EMAIL=trun@localhost", "GIT_COMMITTER_DATE=2000-01-01T00:00:00+0000")
}

func correr(c *exec.Cmd, entrada io.Reader) ([]byte, error) {
	var sal, mal bytes.Buffer
	c.Stdin, c.Stdout, c.Stderr = entrada, &sal, &mal
	if err := c.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, errors.New("falta git")
		}
		if m := strings.TrimSpace(mal.String()); m != "" {
			err = errors.New(m[strings.LastIndexByte(m, '\n')+1:])
		}
		return nil, fmt.Errorf("git %s: %w", verbo(c.Args), err)
	}
	return sal.Bytes(), nil
}

func verbo(args []string) string {
	for i := 1; i < len(args); i++ {
		if args[i] == "-c" || args[i] == "-C" {
			i++
		} else if !strings.HasPrefix(args[i], "-") {
			return args[i]
		}
	}
	return ""
}

func (g git) hacer(ctx context.Context, args ...string) ([]byte, error) {
	return correr(g.orden(ctx, args...), nil)
}

func (g git) lista(ctx context.Context, args ...string) ([]string, error) {
	b, err := g.hacer(ctx, append(args, "-z")...)
	return ceros(b), err
}

func ceros(b []byte) []string {
	if len(b) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00")
}

func aCeros(ns []string) io.Reader { return strings.NewReader(strings.Join(ns, "\x00") + "\x00") }

// preparar crea el repositorio si falta y fija qué se ignora.
func (g git) preparar(ctx context.Context, excluye string) error {
	if _, err := os.Stat(filepath.Join(g.dir, "HEAD")); err != nil {
		if err := os.MkdirAll(g.dir, 0o700); err != nil {
			return err
		}
		if _, err := correr(git{dir: g.dir}.orden(ctx, "init", "-q", "--bare", "--template=", g.dir), nil); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Join(g.dir, "info"), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(g.dir, "info", "attributes"), []byte(sinFiltros), 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(g.dir, "info", "exclude"), []byte(excluye), 0o600)
}

// cerrojo evita que dos trabajos de la misma carpeta la lean a la vez.
func (g git) cerrojo(ctx context.Context) (func(), error) {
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

const sinRama = "refs/heads/trun" // la de una carpeta con git que no está en ninguna

func (o Origin) own(ctx context.Context, args ...string) ([]byte, error) {
	return o.suyoCon(ctx, nil, args...)
}

func (o Origin) suyoCon(ctx context.Context, entrada io.Reader, args ...string) ([]byte, error) {
	c := exec.CommandContext(ctx, "git", append([]string{"-c", "core.fsmonitor=false", "-c", "core.quotePath=false"}, args...)...)
	c.Dir, c.Env = o.Root, sinGit(os.Environ())
	return correr(c, entrada)
}

// Dentro busca otros repositorios en la carpeta: los ajenos impiden que salga, y los
// worktrees propios simplemente no se copian (R-8). También mira en lo que git ignora: no
// viaja, y si dentro hay tests, allí faltarían sin que nada fallara.
func (o Origin) Inside(ctx context.Context) (ajenos, propios []string, err error) {
	pon := func(n string) {
		if o.Common != "" && o.esMio(filepath.Join(o.Root, n)) {
			propios = append(propios, n)
		} else {
			ajenos = append(ajenos, n)
		}
	}
	if o.Common == "" {
		o.repositorios(o.Root, pon)
		return ajenos, nil, nil
	}
	type res struct {
		b   []byte
		err error
	}
	lista := func(args ...string) chan res {
		c := make(chan res, 1)
		go func() {
			b, err := o.own(ctx, append([]string{"ls-files", "-z"}, args...)...)
			c <- res{b, err}
		}()
		return c
	}
	cs, cn, ci := lista("-s"), lista("-o", "--exclude-standard"), lista("-o", "-i", "--exclude-standard", "--directory")
	s, nuevos, ignorados := <-cs, <-cn, <-ci
	if err = errors.Join(s.err, nuevos.err, ignorados.err); err != nil {
		return nil, nil, err
	}
	for _, l := range ceros(s.b) {
		if strings.HasPrefix(l, "160000 ") {
			_, n, _ := strings.Cut(l, "\t")
			ajenos = append(ajenos, n)
		}
	}
	for _, n := range ceros(nuevos.b) { // git no entra en otro repositorio: lo da con barra final
		if n = strings.TrimSuffix(n, "/"); esCarpeta(filepath.Join(o.Root, n)) {
			pon(n)
		}
	}
	for _, n := range ceros(ignorados.b) {
		if strings.HasSuffix(n, "/") && !IsCache(n) {
			o.repositorios(filepath.Join(o.Root, filepath.FromSlash(n)), pon)
		}
	}
	return ajenos, propios, nil
}

// repositorios busca carpetas con su propio .git, sin entrar en dependencias ni cachés.
func (o Origin) repositorios(dir string, pon func(string)) {
	remain := maxMira
	_ = filepath.WalkDir(dir, func(ruta string, d fs.DirEntry, err error) error {
		if remain--; remain < 0 {
			return fs.SkipAll
		}
		if err != nil || !d.IsDir() || ruta == o.Root {
			return nil
		}
		if IsCache(filepath.ToSlash(ruta)) && !o.viajaSinGit(d.Name()) {
			return fs.SkipDir
		}
		if !lacks(ruta, ".git") {
			return nil
		}
		if rel, err := filepath.Rel(o.Root, ruta); err == nil {
			pon(filepath.ToSlash(rel))
		}
		return fs.SkipDir
	})
}

// ConRepo dice si en una carpeta del proyecto, o dentro de ella, hay un repositorio: el de
// gh-pages en `dist`, por ejemplo. Sustituirla lo borraría.
func (o Origin) WithRepo(carpeta string) (present bool) {
	o.repositorios(filepath.Join(o.Root, filepath.FromSlash(carpeta)), func(string) { present = true })
	return present
}

func esCarpeta(r string) bool {
	st, err := os.Lstat(r)
	return err == nil && st.IsDir()
}

func (o Origin) esMio(dir string) bool {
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
func (o Origin) excluye(ctx context.Context) string {
	if o.Common == "" {
		return strings.Join(o.sinGitIgnora(), "\n") + "\n"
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
func (o Origin) sinGitIgnora() []string {
	r := slices.DeleteFunc(slices.Clone(caches), o.viajaSinGit)
	return append(r, ".env", ".env.*", "!.env.example", ".DS_Store")
}

// viajaSinGit: una carpeta que con git se sabría si es del proyecto. `target` solo es una
// caché si lo compila Cargo o Maven.
func (o Origin) viajaSinGit(n string) bool {
	if o.Common != "" || !slices.Contains(dudosas, n) {
		return false
	}
	return n != "target" || !lacks(o.Root, "Cargo.toml") && !lacks(o.Root, "pom.xml")
}

func lacks(dir, n string) bool { _, err := os.Stat(filepath.Join(dir, n)); return err == nil }

// Fotografiar guarda la carpeta tal como está ahora. No escribe nada en ella ni en su
// repositorio.
func (o Origin) TakeSnapshot(ctx context.Context) (Snapshot, error) {
	g := o.git()
	release, err := g.cerrojo(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	defer release()
	ajenos, propios, err := o.Inside(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	if len(ajenos) > 0 {
		return Snapshot{}, fmt.Errorf("tiene otro repositorio dentro (%s)", ajenos[0])
	}
	f := Snapshot{Excludes: o.excluye(ctx)}
	if o.Common != "" {
		b, _ := o.own(ctx, "symbolic-ref", "-q", "HEAD") // falla si no está en ninguna rama
		f.Branch = cmp.Or(strings.TrimSpace(string(b)), sinRama)
	}
	ex := f.Excludes
	for _, n := range propios {
		ex += "/" + literal(n) + "/\n"
	}
	if err := g.preparar(ctx, ex); err != nil {
		return Snapshot{}, err
	}
	fuerza, err := o.aLaFuerza(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	// Lo que se copió otra vez y ahora se ignora deja de viajar.
	sobran, err := g.lista(ctx, "ls-files", "-c", "-i", "--exclude-standard")
	if err != nil {
		return Snapshot{}, err
	}
	sobran = slices.DeleteFunc(sobran, func(n string) bool { return fuerza[n] })
	if err := g.quitar(ctx, sobran); err != nil {
		return Snapshot{}, err
	}
	if _, err := g.hacer(ctx, "add", "-A"); err != nil {
		return Snapshot{}, err
	}
	if len(fuerza) > 0 {
		var ns []string
		for n := range fuerza {
			ns = append(ns, n)
		}
		slices.Sort(ns)
		if _, err := correr(g.orden(ctx, "update-index", "--add", "--remove", "-z", "--stdin"), aCeros(ns)); err != nil {
			return Snapshot{}, err
		}
	}
	if runtime.GOOS != "linux" {
		if err := g.soloExactos(ctx); err != nil {
			return Snapshot{}, err
		}
	}
	b, err := g.hacer(ctx, "write-tree")
	if err != nil {
		return Snapshot{}, err
	}
	if b, err = g.hacer(ctx, "commit-tree", "-m", "trun", strings.TrimSpace(string(b))); err != nil {
		return Snapshot{}, err
	}
	f.Commit = strings.TrimSpace(string(b))
	return f, nil
}

func (g git) quitar(ctx context.Context, ns []string) error {
	if len(ns) == 0 {
		return nil
	}
	_, err := correr(g.orden(ctx, "update-index", "--force-remove", "-z", "--stdin"), aCeros(ns))
	return err
}

// aLaFuerza es lo que viaja aunque se ignore: lo que git ya sigue y lo declarado.
func (o Origin) aLaFuerza(ctx context.Context) (map[string]bool, error) {
	r := map[string]bool{}
	if o.Common != "" {
		b, err := o.own(ctx, "ls-files", "-c", "-i", "--exclude-standard", "-z")
		if err != nil {
			return nil, err
		}
		for _, n := range ceros(b) {
			if n = nombreReal(o.Root, n); n != "" {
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
			_ = filepath.WalkDir(h, func(ruta string, d fs.DirEntry, err error) error {
				if err != nil || d.Name() == ".git" {
					return fs.SkipDir
				}
				if rel, err := filepath.Rel(o.Root, ruta); err == nil && filepath.IsLocal(rel) && !d.IsDir() && (d.Type().IsRegular() || d.Type()&fs.ModeSymlink != 0) {
					if n := nombreReal(o.Root, filepath.ToSlash(rel)); n != "" {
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
func (g git) soloExactos(ctx context.Context) error {
	ns, err := g.lista(ctx, "ls-files")
	if err != nil {
		return err
	}
	l := listados{}
	var sobran []string
	for _, n := range ns {
		for p := n; p != "."; p = path.Dir(p) {
			if !l.en(filepath.Join(g.arbol, filepath.FromSlash(path.Dir(p))))[path.Base(p)] {
				sobran = append(sobran, n)
				break
			}
		}
	}
	return g.quitar(ctx, sobran)
}

type listados map[string]map[string]bool

func (l listados) en(dir string) map[string]bool {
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
func nombreReal(raiz, n string) string {
	partes := strings.Split(n, "/")
	dir := raiz
	for i, p := range partes {
		st, err := os.Lstat(filepath.Join(dir, p))
		if err != nil || st.IsDir() == (i == len(partes)-1) {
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
				partes[i] = es[i2].Name()
			}
		}
		dir = filepath.Join(dir, partes[i])
	}
	return strings.Join(partes, "/")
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
	_, err := git{dir: o.Store}.hacer(ctx, "cat-file", "-e", commit+"^{commit}")
	return err == nil
}

// Empaquetar escribe lo que le falta a quien ya tiene base; sin base, todo.
func (o Origin) Pack(ctx context.Context, commit, base string, w io.Writer) error {
	args, pide := []string{"pack-objects", "--revs", "--stdout", "-q", "--delta-base-offset"}, commit+"\n"
	if base != "" {
		// --shallow: las copias no tienen padre, y sin esto git no compara con la anterior.
		args, pide = append(args, "--thin", "--shallow"), pide+"^"+base+"\n"
	} else {
		args = append(args, "--window=0") // entera: comparar ficheros entre sí tarda más de lo que ahorra
	}
	c := git{dir: o.Store}.orden(ctx, args...)
	var mal bytes.Buffer
	c.Stdin, c.Stdout, c.Stderr = strings.NewReader(pide), w, &mal
	if err := c.Run(); err != nil {
		return fmt.Errorf("git pack-objects: %w: %s", err, strings.TrimSpace(mal.String()))
	}
	return nil
}

// Entregada apunta qué copia tiene un equipo, para que la limpieza no la borre.
func (o Origin) Delivered(ctx context.Context, equipo, commit string) error {
	_, err := git{dir: o.Store}.hacer(ctx, "update-ref", "refs/trun/"+Fingerprint(equipo), commit)
	return err
}

// Pesa suma lo que ocupa una carpeta sin git, sin lo que no se copia, y para en cuanto
// pasa del máximo.
func (o Origin) Weighs(maximo int64) (total int64) {
	_ = filepath.WalkDir(o.Root, func(ruta string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if ruta != o.Root && IsCache(filepath.ToSlash(ruta)) && !o.viajaSinGit(d.Name()) {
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
		if total > maximo {
			return fs.SkipAll
		}
		return nil
	})
	return total
}
