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
	"syscall"

	_ "modernc.org/sqlite"

	"trun/internal/copia"
)

const TRoots = 'R' // ejecutor → quien lanza: qué carpetas y ficheros vuelven

const maxReport = 64 << 20

// deNext es lo que `next build` conserva de su carpeta: su caché y lo del servidor de
// desarrollo, que puede estar en marcha. Ni viene de allí ni se quita aquí.
var ofNext = []string{"cache", "dev", "lock"}

func doesNotReturn(rel string) bool {
	return path.Base(path.Dir("/"+rel)) == ".next" && slices.Contains(ofNext, path.Base(rel))
}

// devolver manda las salidas y los informes que existan (R-18). De una carpeta que ha
// declarado la persona va solo lo que el trabajo ha creado o cambiado: lo demás ya lo tiene.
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
	// Un informe dentro de una carpeta que también vuelve iría dos veces.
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
			e.end.NoFallback = "no se pudo saber qué ha cambiado: " + err.Error()
			return ctx.Err()
		}
	}
	// Las dependencias que se instalaron allí son de allí. Las que haya puesto el build dentro
	// de su salida, como `.next/standalone`, sí son resultado.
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
			return nil // un fichero que desaparece mientras se empaqueta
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
		if err == nil && n < h.Size { // encogió mientras se leía
			_, err = io.CopyN(w, zeros{}, h.Size-n)
		}
		return err
	})
}

type zeros struct{}

func (zeros) Read(b []byte) (int, error) { clear(b); return len(b), nil }

// conRutasDeAqui cambia en un informe las rutas de la copia por las de quien lanza.
func (e *executor) withPathsFromHere(path string, b []byte) []byte {
	if bytes.HasPrefix(b, []byte("SQLite format 3\x00")) { // los datos de coverage.py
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

// Recogido es lo que ha vuelto. Se guarda aparte hasta que se sabe que ese resultado vale:
// si hay que repetirlo aquí, el proyecto no se ha tocado.
type Collected struct {
	Roots     []string // lo que ha venido
	LeftAlone []string // lo que git sigue y no se ha tocado
	Touched   []string // lo que ha cambiado aquí mientras tanto, que tampoco se pisa
	Guest     string   // un programa de otro sistema que ha venido
	Error     error    // no se pudo escribir aquí

	root   string
	apart  string // dentro del proyecto, para que ponerlo sea solo cambiarlo de sitio
	whole  bool
	before Before
	goOn   map[string]bool
}

// Antes es cómo estaba aquí, al salir el trabajo, lo que puede volver.
type Before map[string]string

func asIs(i fs.FileInfo) string {
	return fmt.Sprint(i.ModTime().UnixNano(), i.Size(), i.Mode())
}

// Mirar apunta cómo está lo que hay en esas rutas.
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

// recoger guarda aparte lo que vuelve. siguen dice qué ficheros sigue git: no se tocan.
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
			return collected, fmt.Errorf("ruta no válida: %q", x)
		}
		if whole && collected.somethingLeft(x) {
			collected.LeftAlone = append(collected.LeftAlone, x)
		} else {
			collected.Roots = append(collected.Roots, x)
		}
	}
	base, err := os.OpenRoot(root) // nada de lo que llegue puede escribir fuera
	if err != nil {
		return collected, err
	}
	defer base.Close()
	remains, _ := filepath.Glob(filepath.Join(literalGlob(root), ".trun-[0-9]*"))
	for _, x := range remains { // lo que dejara uno que murió a medias
		n, err := strconv.Atoi(strings.TrimPrefix(filepath.Base(x), ".trun-"))
		if err == nil && (n == os.Getpid() || syscall.Kill(n, 0) == syscall.ESRCH) {
			_ = base.RemoveAll(filepath.Base(x))
		}
	}
	collected.apart = fmt.Sprintf(".trun-%d", os.Getpid())
	if err := base.Mkdir(collected.apart, 0o700); err != nil {
		return collected, err
	}
	if err := base.WriteFile(collected.apart+"/.gitignore", []byte("*\n"), 0o600); err != nil { // git no la ve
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

// Tirar borra lo que ha venido, si no se ha puesto en su sitio.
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

// Poner deja en el proyecto lo que ha venido. Una carpeta que trun sabe que genera ese
// comando sustituye entera a la que había; en una declarada solo cambia lo que el trabajo
// creó o cambió, y nunca lo que se haya tocado aquí mientras tanto (R-18).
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

// cambiar pone la carpeta o el fichero nuevo en el sitio del viejo, con lo que se conserva.
func replace(base *os.Root, x, newOne string) error {
	if _, err := base.Lstat(x + "/.git"); err == nil { // apareció mientras corría
		return fmt.Errorf("%s es un repositorio: no se sustituye", x)
	}
	old := newOne + "-viejo" // con lo que ha venido: se borra con ello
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

// cabeza recuerda los primeros bytes de lo que pasa.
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

// deOtroSistema reconoce un programa que aquí no se puede ejecutar.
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
