package copia

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Siguen son los ficheros que git sigue en esas rutas: no se sobrescriben.
func (o Origin) Siguen(ctx context.Context, rutas ...string) ([]string, error) {
	if o.Comun == "" || len(rutas) == 0 {
		return nil, nil
	}
	return deRutas(rutas, func(args ...string) ([]byte, error) { return o.own(ctx, args...) })
}

const maxMira = 20000 // de una carpeta ignorada entera no se miran más ficheros

// Secretos son los .env del proyecto que no viajan: git los ignora y nadie los ha
// declarado (R-9 y R-13).
func (o Origin) Secretos(ctx context.Context) (r []string) {
	mira := func(n string) {
		if b := path.Base(n); (b == ".env" || strings.HasPrefix(b, ".env.")) && b != ".env.example" && !o.incluye(n) {
			r = append(r, n)
		}
	}
	dentro := func(dir string) {
		remain := maxMira
		_ = filepath.WalkDir(dir, func(ruta string, d fs.DirEntry, err error) error {
			if remain--; remain < 0 {
				return fs.SkipAll
			}
			switch {
			case err != nil:
				return nil
			case !d.IsDir():
				if rel, err := filepath.Rel(o.Raiz, ruta); err == nil {
					mira(filepath.ToSlash(rel))
				}
			case ruta != o.Raiz && (EsCache(filepath.ToSlash(ruta)) || lacks(ruta, ".git")): // otro worktree tiene los suyos
				return fs.SkipDir
			}
			return nil
		})
	}
	if o.Comun == "" {
		dentro(o.Raiz)
		return r
	}
	b, _ := o.own(ctx, "ls-files", "-o", "-i", "--exclude-standard", "--directory", "-z")
	for _, n := range ceros(b) {
		if !strings.HasSuffix(n, "/") {
			mira(n)
		} else if !EsCache(n) {
			dentro(filepath.Join(o.Raiz, filepath.FromSlash(n)))
		}
	}
	if len(r) == 0 {
		return nil
	}
	// Una carpeta puede salir por lo que ignora dentro, y su .env no ser de eso.
	b, _ = o.suyoCon(ctx, aCeros(r), "check-ignore", "-z", "--stdin")
	return slices.Compact(slices.Sorted(slices.Values(ceros(b))))
}

func (o Origin) incluye(n string) bool {
	for _, i := range o.Incluir {
		i = strings.TrimSuffix(strings.TrimPrefix(i, "./"), "/")
		if ok, _ := path.Match(i, n); ok || strings.HasPrefix(n, i+"/") {
			return true
		}
	}
	return false
}

// Ficha apunta de qué carpeta es un almacén y en qué equipos hay copia (R-15).
type Ficha struct {
	Raiz    string            `json:"raiz"`
	Usada   time.Time         `json:"usada"`
	Copias  map[string]string `json:"copias"` // clave del equipo → nombre de la copia allí
	Almacen string            `json:"-"`
}

func (o Origin) ficha() string { return strings.TrimSuffix(o.Almacen, ".git") + ".json" }

// Apuntar recuerda que ese equipo tiene una copia de esta carpeta.
func (o Origin) Apuntar(ctx context.Context, equipo, nombre string) error {
	release, err := o.git().cerrojo(ctx)
	if err != nil {
		return err
	}
	defer release()
	f := leerFicha(o.ficha())
	f.Raiz, f.Usada = o.Raiz, time.Now()
	f.Copias[equipo] = nombre
	return f.guardar(o.ficha())
}

func leerFicha(ruta string) Ficha {
	f := Ficha{}
	if b, err := os.ReadFile(ruta); err == nil {
		_ = json.Unmarshal(b, &f)
	}
	if f.Copias == nil {
		f.Copias = map[string]string{}
	}
	f.Almacen = strings.TrimSuffix(ruta, ".json") + ".git"
	return f
}

func (f Ficha) guardar(ruta string) error {
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err := os.WriteFile(ruta+".nueva", b, 0o600); err != nil {
		return err
	}
	return os.Rename(ruta+".nueva", ruta)
}

// Fichas son los almacenes que hay en una carpeta.
func Fichas(dir string) (r []Ficha) {
	fs, _ := filepath.Glob(filepath.Join(literalGlob(dir), "*.json"))
	for _, f := range fs {
		r = append(r, leerFicha(f))
	}
	return r
}

// Sobra dice si la carpeta de origen ya no existe. No poder leerla no es que no exista.
func (f Ficha) Sobra() bool {
	_, err := os.Lstat(f.Raiz)
	return f.Raiz != "" && os.IsNotExist(err)
}

// Olvidar borra el almacén y su ficha. Los ficheros de la persona no se tocan.
func (f Ficha) Olvidar() error {
	if err := Remove(f.Almacen); err != nil {
		return err
	}
	_ = os.Remove(f.Almacen + ".lock")
	return os.Remove(strings.TrimSuffix(f.Almacen, ".git") + ".json")
}

// Compactar junta lo que se ha ido guardando en un almacén y tira lo que ya no usa nadie.
func Compactar(ctx context.Context, almacen string) error {
	_, err := git{dir: almacen}.hacer(ctx, "gc", "-q", "--prune=1.hour.ago")
	return err
}

// Quitar borra una carpeta entera, aunque tenga dentro otras de solo lectura.
func Remove(dir string) error {
	if os.RemoveAll(dir) == nil {
		return nil
	}
	_ = filepath.WalkDir(dir, func(ruta string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(ruta, 0o700)
		}
		return nil
	})
	return os.RemoveAll(dir)
}
