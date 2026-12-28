package copia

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
var dudosas = []string{"vendor", "Pods", ".yarn", ".bundle", "target"}

// Lo que instala un gestor de paquetes, que no vuelve a aparecer solo.
var dependencias = []string{"node_modules", ".venv", "venv", "vendor", "Pods", ".dart_tool", ".yarn", ".bundle"}

// EsCache dice si una ruta es una dependencia o una caché, por su nombre.
func EsCache(ruta string) bool {
	ruta = strings.TrimSuffix(ruta, "/")
	if strings.HasSuffix("/"+ruta, "/.next/cache") {
		return true
	}
	n := path.Base(ruta)
	return slices.ContainsFunc(caches, func(p string) bool { ok, _ := path.Match(p, n); return ok })
}

// Destino es la copia de una carpeta de otro equipo.
type Destino struct {
	Almacen string // repositorio propio
	Folder  string // donde corre el trabajo
}

const refUltimo = "refs/trun/ultimo"

func (d Destino) git() git { return git{d.Almacen, d.Folder} }

// instalado guarda qué ficheros dejó la instalación de dependencias.
func (d Destino) instalado() string { return filepath.Join(d.Almacen, "instalado") }

// Ultima es la copia que hay ya; vacía si ninguna.
func (d Destino) Ultima(ctx context.Context) string {
	b, err := git{dir: d.Almacen}.hacer(ctx, "rev-parse", "-q", "--verify", refUltimo)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// Olvidar empieza de cero: la próxima copia llega entera. Las dependencias se quedan.
func (d Destino) Olvidar() error {
	b, _ := os.ReadFile(d.instalado())
	err := os.RemoveAll(d.Almacen)
	if len(b) > 0 && err == nil {
		if err = os.MkdirAll(d.Almacen, 0o700); err == nil {
			err = os.WriteFile(d.instalado(), b, 0o600)
		}
	}
	return err
}

// Recibir guarda lo que manda Empaquetar.
func (d Destino) Recibir(ctx context.Context, r io.Reader, excluye string) error {
	g := git{dir: d.Almacen}
	if err := g.preparar(ctx, excluye); err != nil {
		return err
	}
	_, err := correr(g.orden(ctx, "index-pack", "--stdin", "--fix-thin"), r)
	return err
}

// Poner deja la carpeta como en el origen, sin lo que dejara el trabajo anterior y con
// las dependencias y las cachés que ya había.
func (d Destino) Poner(ctx context.Context, commit, excluye string) error {
	if err := os.MkdirAll(d.Folder, 0o700); err != nil {
		return err
	}
	g := d.git()
	release, err := g.cerrojo(ctx)
	if err != nil {
		return err
	}
	defer release()
	if err := g.preparar(ctx, excluye); err != nil {
		return err
	}
	if _, err := g.hacer(ctx, "read-tree", "--reset", "-u", commit); err != nil {
		return err
	}
	deja := d.DeInstalar()
	present, err := g.lista(ctx, "ls-files", "-o", "--directory")
	if err != nil {
		return err
	}
	for _, n := range present {
		if !EsCache(n) && !slices.Contains(deja, n) {
			if err := borrar(filepath.Join(d.Folder, filepath.FromSlash(n))); err != nil {
				return err
			}
		}
	}
	_, err = g.hacer(ctx, "update-ref", refUltimo, commit)
	return err
}

// Repositorio deja en la carpeta un git propio y desechable, que se rehace en cada
// trabajo: los ficheros de la copia y ningún commit, para que lo que mira el historial falle
// en vez de contestar otra cosa (RF-37). Lo que le haga el trabajo no llega al almacén. Sin
// rama, la carpeta no usa git en su equipo, y aquí tampoco.
func (d Destino) Repositorio(rama, excluye string) error {
	g := filepath.Join(d.Folder, ".git")
	if err := Remove(g); err != nil || rama == "" {
		return err
	}
	if !strings.HasPrefix(rama, "refs/heads/") || strings.ContainsFunc(rama, unicode.IsControl) {
		rama = sinRama
	}
	for n, c := range map[string]string{
		"HEAD":                    "ref: " + rama + "\n",
		"config":                  configCopia,
		"info/exclude":            excluye,
		"info/attributes":         sinFiltros,
		"objects/info/alternates": filepath.Join(d.Almacen, "objects") + "\n",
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
	indice := filepath.Join(d.Almacen, "index")
	st, err := os.Stat(indice)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(indice)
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
const configCopia = `[core]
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
func (d Destino) Instalado(ctx context.Context) (deps []string, err error) {
	present, err := d.git().lista(ctx, "ls-files", "-o", "--directory")
	if err != nil {
		return nil, err
	}
	for _, n := range present {
		if strings.HasSuffix(n, "/") && slices.Contains(dependencias, path.Base(n)) {
			deps = append(deps, n)
		}
	}
	return deps, os.WriteFile(d.instalado(), []byte(strings.Join(present, "\x00")+"\x00"), 0o600)
}

// DeInstalar son los ficheros y carpetas que dejó la instalación, estas con barra final.
func (d Destino) DeInstalar() []string {
	b, _ := os.ReadFile(d.instalado())
	return ceros(b)
}

// Dejado es lo que cambió un trabajo en su copia, sin contar dependencias ni cachés.
type Dejado struct {
	Cambiados []string // git los sigue, o viajaron por estar declarados
	Nuevos    []string // git los vería como nuevos; una carpeta entera acaba en /
	Ignorados []string // nuevos, pero ignorados
}

// Mirar compara la carpeta con la copia que se puso.
func (d Destino) Mirar(ctx context.Context) (r Dejado, err error) {
	g := d.git()
	_, _ = g.hacer(ctx, "update-index", "-q", "--refresh") // sin esto, un fichero solo tocado saldría como cambiado
	if r.Cambiados, err = g.lista(ctx, "diff-files", "--name-only"); err != nil {
		return r, err
	}
	deja := d.DeInstalar()
	sin := func(ns []string) []string {
		return slices.DeleteFunc(ns, func(n string) bool { return EsCache(n) || slices.Contains(deja, n) || d.soloCaches(n) })
	}
	if r.Nuevos, err = g.lista(ctx, "ls-files", "-o", "--exclude-standard", "--directory", "--no-empty-directory"); err != nil {
		return r, err
	}
	r.Nuevos = sin(r.Nuevos)
	every, err := g.lista(ctx, "ls-files", "-o", "--directory", "--no-empty-directory")
	for _, n := range sin(every) {
		if !slices.Contains(r.Nuevos, n) {
			r.Ignorados = append(r.Ignorados, n)
		}
	}
	return r, err
}

// Abrir cambia una carpeta nueva por lo que tiene dentro si en ella está algo que se
// esperaba: `build/` no dice que además de `build/client` haya quedado otra cosa.
func (d Destino) Abrir(ns, esperadas []string) (r []string) {
	for _, n := range ns {
		dentro := func(s string) bool {
			return strings.HasPrefix(strings.TrimSuffix(s, "/")+"/", n) && strings.TrimSuffix(s, "/")+"/" != n
		}
		es, err := os.ReadDir(filepath.Join(d.Folder, filepath.FromSlash(n)))
		if !strings.HasSuffix(n, "/") || err != nil || !slices.ContainsFunc(esperadas, dentro) {
			r = append(r, n)
			continue
		}
		var hs []string
		for _, e := range es {
			h := n + e.Name()
			if e.IsDir() {
				h += "/"
			}
			if !EsCache(h) && !d.soloCaches(h) {
				hs = append(hs, h)
			}
		}
		r = append(r, d.Abrir(hs, esperadas)...)
	}
	return r
}

// Intactos son los ficheros de la copia, en esas rutas, que el trabajo no ha cambiado.
func (d Destino) Intactos(ctx context.Context, rutas, cambiados []string) (map[string]bool, error) {
	ns, err := deRutas(rutas, func(args ...string) ([]byte, error) { return d.git().hacer(ctx, args...) })
	r := map[string]bool{}
	for _, n := range ns {
		r[n] = true
	}
	for _, n := range cambiados {
		delete(r, n)
	}
	return r, err
}

// maxRutas que se pasan a git de una vez: con miles, el sistema no deja lanzarlo.
const maxRutas = 200

// deRutas da los ficheros que git sigue en unas rutas.
func deRutas(rutas []string, git func(...string) ([]byte, error)) ([]string, error) {
	args, son := []string{"ls-files", "-z", "--"}, map[string]bool{}
	for _, r := range rutas {
		r = strings.TrimSuffix(r, "/")
		son[r] = true
		if len(rutas) <= maxRutas {
			args = append(args, ":(literal)"+r)
		}
	}
	b, err := git(args...)
	ns := ceros(b)
	if len(rutas) > maxRutas {
		ns = slices.DeleteFunc(ns, func(n string) bool {
			for ; n != "."; n = path.Dir(n) {
				if son[n] {
					return false
				}
			}
			return true
		})
	}
	return ns, err
}

// soloCaches: una carpeta nueva en la que no hay más que cachés no es un resultado.
func (d Destino) soloCaches(n string) bool {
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
		if !EsCache(h) && !d.soloCaches(h) {
			return false
		}
	}
	return true
}

// borrar quita un fichero o una carpeta, menos las cachés que tenga dentro.
func borrar(ruta string) error {
	st, err := os.Lstat(ruta)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return os.Remove(ruta)
	}
	_ = os.Chmod(ruta, 0o700) // una carpeta de solo lectura no se deja vaciar
	es, err := os.ReadDir(ruta)
	if err != nil {
		return err
	}
	stays := false
	for _, e := range es {
		h := filepath.Join(ruta, e.Name())
		if EsCache(filepath.ToSlash(h)) {
			stays = true
			continue
		}
		if err := borrar(h); err != nil {
			return err
		}
		if _, err := os.Lstat(h); err == nil {
			stays = true
		}
	}
	if stays {
		return nil
	}
	return os.Remove(ruta)
}
