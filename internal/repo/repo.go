// Package repo identifica el repo y el worktree de un directorio leyendo .git,
// sin lanzar git: se hace en cada `trun` y tiene que ser inmediato.
package repo

import (
	"os"
	"path/filepath"
	"strings"
)

type Repo struct {
	Comun  string // directorio .git común a todos los worktrees; identidad del repo
	Raiz   string // raíz de este worktree
	Nombre string
	Arbol  string // nombre del worktree
}

func De(dir string) Repo {
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		dir = r
	}
	for d := dir; ; {
		g := filepath.Join(d, ".git")
		if st, err := os.Stat(g); err == nil {
			if st.IsDir() {
				return Repo{Comun: g, Raiz: d, Nombre: filepath.Base(d), Arbol: "principal"}
			}
			if r, ok := enlazado(d, g); ok {
				return r
			}
		}
		padre := filepath.Dir(d)
		if padre == d {
			return Repo{Comun: dir, Raiz: dir, Nombre: filepath.Base(dir), Arbol: "sin git"}
		}
		d = padre
	}
}

// enlazado resuelve un .git que es un fichero (worktrees y submódulos).
func enlazado(d, g string) (Repo, bool) {
	b, err := os.ReadFile(g)
	gd, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
	if err != nil || !ok {
		return Repo{}, false
	}
	if !filepath.IsAbs(gd) {
		gd = filepath.Join(d, gd)
	}
	c, err := os.ReadFile(filepath.Join(gd, "commondir"))
	if err != nil { // submódulo
		return Repo{Comun: gd, Raiz: d, Nombre: filepath.Base(d), Arbol: "principal"}, true
	}
	comun := strings.TrimSpace(string(c))
	if !filepath.IsAbs(comun) {
		comun = filepath.Join(gd, comun)
	}
	if r, err := filepath.EvalSymlinks(comun); err == nil {
		comun = r
	}
	nombre := strings.TrimSuffix(filepath.Base(comun), ".git")
	if nombre == "" {
		nombre = filepath.Base(filepath.Dir(comun))
	}
	return Repo{Comun: comun, Raiz: d, Nombre: nombre, Arbol: filepath.Base(d)}, true
}

// Proyecto es el nombre por el que dos carpetas son el mismo proyecto, en este equipo o
// en otro (0003, R-28): el declarado, el de origin o el de la carpeta principal.
func (r Repo) Proyecto(declarado string) string {
	if declarado != "" {
		return declarado
	}
	if o := origin(r.Comun); o != "" {
		return o
	}
	return r.Nombre
}

// ConGit dice si la carpeta está en un repositorio.
func (r Repo) ConGit() bool { return r.Arbol != "sin git" }

// origin lee el dueño y el repositorio de la configuración de git, se escriban con
// https, con git@ o con un alias de SSH.
func origin(comun string) string {
	b, err := os.ReadFile(filepath.Join(comun, "config"))
	if err != nil {
		return ""
	}
	dentro := false
	for l := range strings.Lines(string(b)) {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "[") {
			dentro = strings.EqualFold(strings.Join(strings.Fields(l), " "), `[remote "origin"]`)
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if dentro && ok && strings.EqualFold(strings.TrimSpace(k), "url") {
			return duenoYRepo(strings.Trim(strings.TrimSpace(v), `"`))
		}
	}
	return ""
}

func duenoYRepo(url string) string {
	if _, resto, ok := strings.Cut(url, "://"); ok {
		_, url, _ = strings.Cut(resto, "/") // fuera el servidor
	} else if s, ruta, ok := strings.Cut(url, ":"); ok && !strings.Contains(s, "/") {
		url = ruta // git@servidor:dueño/repo
	}
	p := strings.FieldsFunc(strings.ToLower(url), func(r rune) bool { return r == '/' || r == '\\' })
	if len(p) > 0 {
		p[len(p)-1] = strings.TrimSuffix(p[len(p)-1], ".git")
	}
	return strings.Join(p[max(0, len(p)-2):], "/")
}
