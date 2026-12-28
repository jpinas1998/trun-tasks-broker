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

// Dependencias y cachés: no se copian, y en el destino se conservan entre trabajos (R-12).
var caches = []string{"node_modules", ".venv", "venv", ".tox", ".nox", "__pycache__", "*.pyc", "*.egg-info", ".eggs",
	".pytest_cache", ".mypy_cache", ".ruff_cache", ".hypothesis", ".cache", ".parcel-cache", ".turbo", ".nx", ".vite", ".vitest", ".jest-cache",
	".eslintcache", ".stylelintcache", "*.tsbuildinfo", "next-env.d.ts", ".pnpm-store", ".yarn", ".pnp.*", ".angular",
	".dart_tool", ".flutter-plugins", ".flutter-plugins-dependencies", ".packages", ".gradle", "Pods", "target", "vendor", ".bundle"}

// En una carpeta sin git no se sabe si estas son dependencias o código que hace falta.
var doubtful = []string{"vendor", "Pods", ".yarn", ".bundle", "target"}

// Lo que instala un gestor de paquetes, que no vuelve a aparecer solo.
var dependencies = []string{"node_modules", ".venv", "venv", "vendor", "Pods", ".dart_tool", ".yarn", ".bundle"}

// EsCache dice si una ruta es una dependencia o una caché, por su nombre.
func IsCache(file string) bool {
	file = strings.TrimSuffix(file, "/")
	if strings.HasSuffix("/"+file, "/.next/cache") {
		return true
	}
	n := path.Base(file)
	return slices.ContainsFunc(caches, func(p string) bool { ok, _ := path.Match(p, n); return ok })
}

// Destino es la copia de una carpeta de otro equipo.
type Target struct {
	Store  string // repositorio propio
	Folder string // donde corre el trabajo
}

const refLast = "refs/trun/ultimo"

func (d Target) git() git { return git{d.Store, d.Folder} }

// instalado guarda qué ficheros dejó la instalación de dependencias.
func (d Target) installed() string { return filepath.Join(d.Store, "instalado") }

// Ultima es la copia que hay ya; vacía si ninguna.
func (d Target) Latest(ctx context.Context) string {
	b, err := git{dir: d.Store}.do(ctx, "rev-parse", "-q", "--verify", refLast)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// Olvidar empieza de cero: la próxima copia llega entera. Las dependencias se quedan.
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

// Recibir guarda lo que manda Empaquetar.
func (d Target) Receive(ctx context.Context, r io.Reader, excludes string) error {
	g := git{dir: d.Store}
	if err := g.prepare(ctx, excludes); err != nil {
		return err
	}
	_, err := runCmd(g.order(ctx, "index-pack", "--stdin", "--fix-thin"), r)
	return err
}

// Poner deja la carpeta como en el origen, sin lo que dejara el trabajo anterior y con
// las dependencias y las cachés que ya había.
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

// Repositorio deja en la carpeta un git propio y desechable, que se rehace en cada
// trabajo: los ficheros de la copia y ningún commit, para que lo que mira el historial falle
// en vez de contestar otra cosa (RF-37). Lo que le haga el trabajo no llega al almacén. Sin
// rama, la carpeta no usa git en su equipo, y aquí tampoco.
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
	// Con su fecha: por ella sabe git qué ficheros tiene que volver a leer.
	return os.Chtimes(filepath.Join(g, "index"), st.ModTime(), st.ModTime())
}

// Los nombres, como están en el disco, y sin dejar un vigilante de git en marcha.
const mirrorConfig = `[core]
	repositoryformatversion = 0
	bare = false
	filemode = true
	ignorecase = false
	precomposeunicode = false
	fsmonitor = false
	untrackedCache = false
`

// Instalado apunta lo que acaba de dejar la instalación, para no borrarlo la próxima vez.
// Devuelve las carpetas de dependencias que hay: si falta alguna, habrá que repetirla.
func (d Target) Installed(ctx context.Context) (deps []string, err error) {
	present, err := d.git().list(ctx, "ls-files", "-o", "--directory")
	if err != nil {
		return nil, err
	}
	for _, n := range present {
		if strings.HasSuffix(n, "/") && slices.Contains(dependencies, path.Base(n)) {
			deps = append(deps, n)
		}
	}
	return deps, os.WriteFile(d.installed(), []byte(strings.Join(present, "\x00")+"\x00"), 0o600)
}

// DeInstalar son los ficheros y carpetas que dejó la instalación, estas con barra final.
func (d Target) OfInstall() []string {
	b, _ := os.ReadFile(d.installed())
	return zeros(b)
}

// Dejado es lo que cambió un trabajo en su copia, sin contar dependencias ni cachés.
type Left struct {
	Changed []string // git los sigue, o viajaron por estar declarados
	Added   []string // git los vería como nuevos; una carpeta entera acaba en /
	Ignored []string // nuevos, pero ignorados
}

// Mirar compara la carpeta con la copia que se puso.
func (d Target) Look(ctx context.Context) (r Left, err error) {
	g := d.git()
	_, _ = g.do(ctx, "update-index", "-q", "--refresh") // sin esto, un fichero solo tocado saldría como cambiado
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

// Abrir cambia una carpeta nueva por lo que tiene dentro si en ella está algo que se
// esperaba: `build/` no dice que además de `build/client` haya quedado otra cosa.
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

// Intactos son los ficheros de la copia, en esas rutas, que el trabajo no ha cambiado.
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

// maxRutas que se pasan a git de una vez: con miles, el sistema no deja lanzarlo.
const maxPaths = 200

// deRutas da los ficheros que git sigue en unas rutas.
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

// soloCaches: una carpeta nueva en la que no hay más que cachés no es un resultado.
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

// borrar quita un fichero o una carpeta, menos las cachés que tenga dentro.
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
	_ = os.Chmod(path, 0o700) // una carpeta de solo lectura no se deja vaciar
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
