// Package repo identifica el repo y el worktree de un directorio leyendo .git,
// sin lanzar git: se hace en cada `trun` y tiene que ser inmediato.
package repo

import (
	"os"
	"path/filepath"
	"strings"
)

type Repo struct {
	Common string // directorio .git común a todos los worktrees; identidad del repo
	Root   string // raíz de este worktree
	Name   string
	Tree   string // nombre del worktree
}

func De(dir string) Repo {
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		dir = r
	}
	for d := dir; ; {
		g := filepath.Join(d, ".git")
		if st, err := os.Stat(g); err == nil {
			if st.IsDir() {
				return Repo{Common: g, Root: d, Name: filepath.Base(d), Tree: "principal"}
			}
			if r, ok := linkedTo(d, g); ok {
				return r
			}
		}
		parent := filepath.Dir(d)
		if parent == d {
			return Repo{Common: dir, Root: dir, Name: filepath.Base(dir), Tree: "sin git"}
		}
		d = parent
	}
}

// enlazado resuelve un .git que es un fichero (worktrees y submódulos).
func linkedTo(d, g string) (Repo, bool) {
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
		return Repo{Common: gd, Root: d, Name: filepath.Base(d), Tree: "principal"}, true
	}
	common := strings.TrimSpace(string(c))
	if !filepath.IsAbs(common) {
		common = filepath.Join(gd, common)
	}
	if r, err := filepath.EvalSymlinks(common); err == nil {
		common = r
	}
	name := strings.TrimSuffix(filepath.Base(common), ".git")
	if name == "" {
		name = filepath.Base(filepath.Dir(common))
	}
	return Repo{Common: common, Root: d, Name: name, Tree: filepath.Base(d)}, true
}

// Proyecto es el nombre por el que dos carpetas son el mismo proyecto, en este equipo o
// en otro (0003, R-28): el declarado, el de origin o el de la carpeta principal.
func (r Repo) Project(declared string) string {
	if declared != "" {
		return declared
	}
	if o := origin(r.Common); o != "" {
		return o
	}
	return r.Name
}

// ConGit dice si la carpeta está en un repositorio.
func (r Repo) HasGit() bool { return r.Tree != "sin git" }

// origin lee el dueño y el repositorio de la configuración de git, se escriban con
// https, con git@ o con un alias de SSH.
func origin(common string) string {
	b, err := os.ReadFile(filepath.Join(common, "config"))
	if err != nil {
		return ""
	}
	inside := false
	for l := range strings.Lines(string(b)) {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "[") {
			inside = strings.EqualFold(strings.Join(strings.Fields(l), " "), `[remote "origin"]`)
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if inside && ok && strings.EqualFold(strings.TrimSpace(k), "url") {
			return ownerAndRepo(strings.Trim(strings.TrimSpace(v), `"`))
		}
	}
	return ""
}

func ownerAndRepo(url string) string {
	if _, rest, ok := strings.Cut(url, "://"); ok {
		_, url, _ = strings.Cut(rest, "/") // fuera el servidor
	} else if s, path, ok := strings.Cut(url, ":"); ok && !strings.Contains(s, "/") {
		url = path // git@servidor:dueño/repo
	}
	p := strings.FieldsFunc(strings.ToLower(url), func(r rune) bool { return r == '/' || r == '\\' })
	if len(p) > 0 {
		p[len(p)-1] = strings.TrimSuffix(p[len(p)-1], ".git")
	}
	return strings.Join(p[max(0, len(p)-2):], "/")
}
