// Package repo identifies the repo and the worktree of a directory by reading .git, without
// launching git: it is done on every `trun` and has to be immediate.
package repo

import (
	"os"
	"path/filepath"
	"strings"
)

type Repo struct {
	Common string // .git directory shared by all the worktrees; identity of the repo
	Root   string // root of this worktree
	Name   string
	Tree   string // name of the worktree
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

// linkedTo resolves a .git that is a file (worktrees and submodules).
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
	if err != nil { // submodule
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

// Project is the name by which two folders are the same project, on this machine or on another
// (0003, R-28): the declared one, the one of origin or the one of the main folder.
func (r Repo) Project(declared string) string {
	if declared != "" {
		return declared
	}
	if o := origin(r.Common); o != "" {
		return o
	}
	return r.Name
}

// HasGit says whether the folder is in a repository.
func (r Repo) HasGit() bool { return r.Tree != "sin git" }

// origin reads the owner and the repository from the git configuration, whether written with
// https, with git@ or with an SSH alias.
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
		_, url, _ = strings.Cut(rest, "/") // drop the server
	} else if s, path, ok := strings.Cut(url, ":"); ok && !strings.Contains(s, "/") {
		url = path // git@server:owner/repo
	}
	p := strings.FieldsFunc(strings.ToLower(url), func(r rune) bool { return r == '/' || r == '\\' })
	if len(p) > 0 {
		p[len(p)-1] = strings.TrimSuffix(p[len(p)-1], ".git")
	}
	return strings.Join(p[max(0, len(p)-2):], "/")
}
