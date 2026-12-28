package remoto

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

const maxInforme = 64 << 20

// deNext es lo que `next build` conserva de su carpeta: su caché y lo del servidor de
// desarrollo, que puede estar en marcha. Ni viene de allí ni se quita aquí.
var deNext = []string{"cache", "dev", "lock"}

func noVuelve(rel string) bool {
	return path.Base(path.Dir("/"+rel)) == ".next" && slices.Contains(deNext, path.Base(rel))
}

// devolver manda las salidas y los informes que existan (R-18). De una carpeta que ha
// declarado la persona va solo lo que el trabajo ha creado o cambiado: lo demás ya lo tiene.
func (e *ejecutor) devolver(ctx context.Context) error {
	var raices, informes []string
	pon := func(patron string, esInforme bool) {
		p := strings.TrimSuffix(patron, "/")
		if !filepath.IsLocal(p) {
			return
		}
		present, _ := filepath.Glob(filepath.Join(literalGlob(e.carpeta), filepath.FromSlash(p)))
		if len(present) == 0 {
			e.end.StillMissing = append(e.end.StillMissing, patron)
		}
		for _, h := range present {
			rel, err := filepath.Rel(e.carpeta, h)
			if rel = filepath.ToSlash(rel); err != nil || rel == "." {
				continue
			}
			if raices = append(raices, rel); esInforme {
				informes = append(informes, rel)
			}
		}
	}
	for _, s := range e.o.ComesBack {
		pon(s, false)
	}
	for _, s := range e.o.Reports {
		pon(s, true)
	}
	// Un informe dentro de una carpeta que también vuelve iría dos veces.
	all := slices.Compact(slices.Sorted(slices.Values(raices)))
	raices = slices.DeleteFunc(slices.Clone(all), func(r string) bool {
		return slices.ContainsFunc(all, func(o string) bool { return o != r && dentroDe(r, o) })
	})
	if len(raices) == 0 {
		return nil
	}
	var igual map[string]bool
	if !e.o.WholeOnes {
		var err error
		if igual, err = e.d.Untouched(ctx, raices, e.end.Changed); err != nil {
			e.end.NoFallback = "no se pudo saber qué ha cambiado: " + err.Error()
			return ctx.Err()
		}
	}
	// Las dependencias que se instalaron allí son de allí. Las que haya puesto el build dentro
	// de su salida, como `.next/standalone`, sí son resultado.
	deps := map[string]bool{}
	for _, n := range e.d.OfInstall() {
		deps[n] = strings.HasSuffix(n, "/") && copia.IsCache(n)
	}
	if err := e.t.SendJSON(TRoots, raices); err != nil {
		return err
	}
	w := tar.NewWriter(e.t.Writer(TData))
	for _, r := range raices {
		if err := e.empaquetar(w, r, informes, igual, deps); err != nil {
			return err
		}
	}
	if err := w.Close(); err != nil {
		return err
	}
	return e.t.Send(TDataEnd, nil)
}

func dentroDe(ruta, carpeta string) bool {
	return ruta == carpeta || strings.HasPrefix(ruta, carpeta+"/")
}

func literalGlob(n string) string {
	return strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`).Replace(n)
}

func (e *ejecutor) empaquetar(w *tar.Writer, raiz string, informes []string, igual, deps map[string]bool) error {
	return filepath.WalkDir(filepath.Join(e.carpeta, filepath.FromSlash(raiz)), func(ruta string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // un fichero que desaparece mientras se empaqueta
		}
		rel, _ := filepath.Rel(e.carpeta, ruta)
		rel = filepath.ToSlash(rel)
		i, err := d.Info()
		if err != nil {
			return nil
		}
		if noVuelve(rel) || deps[rel+"/"] && rel != raiz {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if igual[rel] {
			return nil
		}
		h := &tar.Header{Name: rel, Mode: int64(i.Mode().Perm()), ModTime: i.ModTime(), Format: tar.FormatPAX}
		switch {
		case d.IsDir():
			h.Typeflag, h.Name = tar.TypeDir, rel+"/"
			return w.WriteHeader(h)
		case d.Type()&fs.ModeSymlink != 0:
			l, err := os.Readlink(ruta)
			if err != nil {
				return nil
			}
			h.Typeflag, h.Linkname = tar.TypeSymlink, traducir([]string{l}, e.carpeta, e.o.Root)[0]
			return w.WriteHeader(h)
		case !d.Type().IsRegular():
			return nil
		}
		if i.Size() < maxInforme && slices.ContainsFunc(informes, func(x string) bool { return dentroDe(rel, x) }) {
			b, err := os.ReadFile(ruta)
			if err != nil {
				return nil
			}
			b = e.conRutasDeAqui(ruta, b)
			h.Size = int64(len(b))
			if err := w.WriteHeader(h); err != nil {
				return err
			}
			_, err = w.Write(b)
			return err
		}
		f, err := os.Open(ruta)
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
			_, err = io.CopyN(w, ceros{}, h.Size-n)
		}
		return err
	})
}

type ceros struct{}

func (ceros) Read(b []byte) (int, error) { clear(b); return len(b), nil }

// conRutasDeAqui cambia en un informe las rutas de la copia por las de quien lanza.
func (e *ejecutor) conRutasDeAqui(ruta string, b []byte) []byte {
	if bytes.HasPrefix(b, []byte("SQLite format 3\x00")) { // los datos de coverage.py
		if n, err := e.enCoverage(b); err == nil {
			return n
		}
		return b
	}
	if bytes.IndexByte(b, 0) >= 0 {
		return b
	}
	for _, d := range []string{e.carpeta, e.d.Folder} {
		b = bytes.ReplaceAll(b, []byte(d), []byte(e.o.Root))
	}
	return b
}

func (e *ejecutor) enCoverage(b []byte) ([]byte, error) {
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
	_, err = db.Exec(`UPDATE file SET path = replace(path, ?, ?)`, e.carpeta, e.o.Root)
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

	raiz    string
	aparte  string // dentro del proyecto, para que ponerlo sea solo cambiarlo de sitio
	enteras bool
	before  Before
	sigue   map[string]bool
}

// Antes es cómo estaba aquí, al salir el trabajo, lo que puede volver.
type Before map[string]string

func comoEsta(i fs.FileInfo) string {
	return fmt.Sprint(i.ModTime().UnixNano(), i.Size(), i.Mode())
}

// Mirar apunta cómo está lo que hay en esas rutas.
func Look(raiz string, patrones []string) Before {
	a := Before{}
	for _, p := range patrones {
		if !filepath.IsLocal(p) {
			continue
		}
		present, _ := filepath.Glob(filepath.Join(literalGlob(raiz), filepath.FromSlash(strings.TrimSuffix(p, "/"))))
		for _, h := range present {
			_ = filepath.WalkDir(h, func(ruta string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return nil
				}
				if i, err := d.Info(); err == nil {
					rel, _ := filepath.Rel(raiz, ruta)
					a[filepath.ToSlash(rel)] = comoEsta(i)
				}
				return nil
			})
		}
	}
	return a
}

// recoger guarda aparte lo que vuelve. siguen dice qué ficheros sigue git: no se tocan.
func recoger(raiz string, raices []string, enteras bool, before Before, siguen func([]string) ([]string, error), r io.Reader) (rec Collected, err error) {
	rec = Collected{raiz: raiz, enteras: enteras, before: before, sigue: map[string]bool{}}
	if siguen != nil {
		ns, err := siguen(raices)
		if err != nil {
			return rec, err
		}
		for _, n := range ns {
			rec.sigue[n] = true
		}
	}
	for _, x := range raices {
		if !filepath.IsLocal(x) || slices.Contains(strings.Split(x, "/"), ".git") {
			return rec, fmt.Errorf("ruta no válida: %q", x)
		}
		if enteras && rec.algoSigue(x) {
			rec.LeftAlone = append(rec.LeftAlone, x)
		} else {
			rec.Roots = append(rec.Roots, x)
		}
	}
	base, err := os.OpenRoot(raiz) // nada de lo que llegue puede escribir fuera
	if err != nil {
		return rec, err
	}
	defer base.Close()
	restos, _ := filepath.Glob(filepath.Join(literalGlob(raiz), ".trun-[0-9]*"))
	for _, x := range restos { // lo que dejara uno que murió a medias
		n, err := strconv.Atoi(strings.TrimPrefix(filepath.Base(x), ".trun-"))
		if err == nil && (n == os.Getpid() || syscall.Kill(n, 0) == syscall.ESRCH) {
			_ = base.RemoveAll(filepath.Base(x))
		}
	}
	rec.aparte = fmt.Sprintf(".trun-%d", os.Getpid())
	if err := base.Mkdir(rec.aparte, 0o700); err != nil {
		return rec, err
	}
	if err := base.WriteFile(rec.aparte+"/.gitignore", []byte("*\n"), 0o600); err != nil { // git no la ve
		return rec, err
	}
	t := tar.NewReader(r)
	for {
		h, err := t.Next()
		if err == io.EOF {
			return rec, nil
		}
		if err != nil {
			return rec, err
		}
		n := strings.TrimSuffix(h.Name, "/")
		if !filepath.IsLocal(n) || !slices.ContainsFunc(rec.Roots, func(x string) bool { return dentroDe(n, x) }) {
			continue
		}
		n = rec.aparte + "/v/" + n
		if err := base.MkdirAll(path.Dir(n), 0o777); err != nil {
			return rec, err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			err = base.MkdirAll(n, 0o777)
		case tar.TypeSymlink:
			err = base.Symlink(h.Linkname, n)
		case tar.TypeReg:
			var f *os.File
			if f, err = base.OpenFile(n, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fs.FileMode(h.Mode)&0o777); err != nil {
				return rec, err
			}
			c := &cabeza{w: f}
			_, err = io.Copy(c, t)
			err = errors.Join(err, f.Close())
			if err == nil {
				err = base.Chtimes(n, h.ModTime, h.ModTime)
			}
			if rec.Guest == "" && deOtroSistema(c.b) {
				rec.Guest = h.Name
			}
		}
		if err != nil {
			return rec, err
		}
	}
}

func (r *Collected) algoSigue(x string) bool {
	for n := range r.sigue {
		if dentroDe(n, x) {
			return true
		}
	}
	return false
}

// Tirar borra lo que ha venido, si no se ha puesto en su sitio.
func (r *Collected) Discard() {
	if r.aparte == "" {
		return
	}
	if base, err := os.OpenRoot(r.raiz); err == nil {
		_ = base.RemoveAll(r.aparte)
		base.Close()
	}
	r.aparte = ""
}

// Poner deja en el proyecto lo que ha venido. Una carpeta que trun sabe que genera ese
// comando sustituye entera a la que había; en una declarada solo cambia lo que el trabajo
// creó o cambió, y nunca lo que se haya tocado aquí mientras tanto (R-18).
func (r *Collected) Put() error {
	if r.aparte == "" {
		return nil
	}
	defer r.Discard()
	base, err := os.OpenRoot(r.raiz)
	if err != nil {
		return err
	}
	defer base.Close()
	v := r.aparte + "/v/"
	for _, x := range r.Roots {
		if _, err := base.Lstat(v + x); err != nil {
			continue
		}
		if err := base.MkdirAll(path.Dir(x), 0o777); err != nil {
			return err
		}
		if r.enteras {
			if err := cambiar(base, x, v+x); err != nil {
				return err
			}
			continue
		}
		err := fs.WalkDir(base.FS(), v+x, func(ruta string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			n := strings.TrimPrefix(ruta, v)
			if d.IsDir() {
				return base.MkdirAll(n, 0o777)
			}
			if i, err := base.Lstat(n); err == nil {
				if i.IsDir() || r.before[n] != comoEsta(i) {
					r.Touched = append(r.Touched, n)
					return nil
				}
				if r.sigue[n] {
					r.LeftAlone = append(r.LeftAlone, n)
					return nil
				}
			}
			return base.Rename(ruta, n)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// cambiar pone la carpeta o el fichero nuevo en el sitio del viejo, con lo que se conserva.
func cambiar(base *os.Root, x, newOne string) error {
	if _, err := base.Lstat(x + "/.git"); err == nil { // apareció mientras corría
		return fmt.Errorf("%s es un repositorio: no se sustituye", x)
	}
	viejo := newOne + "-viejo" // con lo que ha venido: se borra con ello
	if _, err := base.Lstat(x); err == nil {
		if err := base.Rename(x, viejo); err != nil {
			return err
		}
	}
	if err := base.Rename(newOne, x); err != nil {
		_ = base.Rename(viejo, x)
		return err
	}
	if path.Base(x) == ".next" {
		for _, n := range deNext {
			_ = base.Rename(viejo+"/"+n, x+"/"+n)
		}
	}
	return nil
}

// cabeza recuerda los primeros bytes de lo que pasa.
type cabeza struct {
	w io.Writer
	b []byte
}

func (c *cabeza) Write(b []byte) (int, error) {
	if len(c.b) < 4 {
		c.b = append(c.b, b[:min(len(b), 4-len(c.b))]...)
	}
	return c.w.Write(b)
}

// deOtroSistema reconoce un programa que aquí no se puede ejecutar.
func deOtroSistema(b []byte) bool {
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
