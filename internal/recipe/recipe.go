// Package recipe works out what a command needs to run on another machine: which dependencies,
// how they are installed and with which Python (0007). The machine that launches makes it, by
// looking at what is installed here; it runs nothing and does not use the network.
package recipe

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"trun/internal/config"
	"trun/internal/mirror"
	"trun/internal/profile"
	"trun/internal/shell"
)

// Languages a recipe can be for. A declared `install` is for whatever the command is.
const (
	Python3 = "python"
	Node    = "node"
	Dart    = "dart"
)

// Where a recipe comes from.
const (
	Detected   = "detected"
	Remembered = "the last one that worked"
)

// Step is one installation, in a folder of the project.
type Step struct {
	Dir       string   `json:"dir"`       // inside the project
	Lockfiles []string `json:"lockfiles"` // relative to Dir: with others it is another recipe
	Install   []string `json:"install"`
	ToolName  string   `json:"tool,omitempty"`
	Files     []string `json:"files,omitempty"` // relative to Dir: if they change it is installed again (R-12)
}

// Recipe is what a language needs in a folder of the project (R-1).
type Recipe struct {
	Language string  `json:"language,omitempty"`
	Dir      string  `json:"dir"`
	Python   *Python `json:"python,omitempty"`
	Flutter  string  `json:"flutter,omitempty"` // the version the project pins, if the command goes through fvm (0008, R-4)
	Steps    []Step  `json:"steps"`
	ID       string  `json:"id"`
	From     string  `json:"from,omitempty"`

	ByHand []Package `json:"-"` // installed here and in no file (R-4)
	Others []Package `json:"-"` // the version that is installed there is not the one here
}

// Asked is what the recipe is made for.
type Asked struct {
	Argv      []string
	Cwd, Root string
	Files     []string            // the ones the project has that may matter: see Matters
	Config    *config.Project     // nil if the project says nothing
	Last      func(string) *Saved // the last recipe that worked for a language in that folder
}

// lockfiles trun recognises, with what it takes to install them and their order (0003, R-14).
var lockfiles = []struct {
	file, toolName string
	install        []string
	language       string
}{
	{"uv.lock", "uv", []string{"uv", "sync", "--frozen"}, Python3},
	{"poetry.lock", "poetry", []string{"poetry", "install", "--no-interaction"}, Python3},
	{"Pipfile.lock", "pipenv", []string{"pipenv", "sync", "--dev"}, Python3},
	{"pnpm-lock.yaml", "pnpm", []string{"pnpm", "install", "--frozen-lockfile"}, Node},
	{"yarn.lock", "yarn", []string{"yarn", "install", "--frozen-lockfile"}, Node},
	{"package-lock.json", "npm", []string{"npm", "ci", "--no-audit", "--no-fund"}, Node},
	{"npm-shrinkwrap.json", "npm", []string{"npm", "ci", "--no-audit", "--no-fund"}, Node},
	{"pubspec.lock", "flutter", []string{"flutter", "pub", "get"}, Dart},
}

// Matters says whether a file of the project may have a say in a recipe: the requirements, and the
// ones that make it install again.
func Matters(file string) bool {
	switch b := path.Base(file); {
	case strings.HasSuffix(b, ".prisma"), b == "package.json", b == "pyproject.toml", b == ".npmrc":
		return true
	default:
		return isRequirements(file)
	}
}

func isRequirements(file string) bool {
	return strings.HasSuffix(file, ".txt") && (strings.Contains(strings.ToLower(path.Base(file)), "requirements") ||
		strings.Contains(strings.ToLower(path.Base(path.Dir(file))), "requirements"))
}

func isLockfile(file string) bool {
	for _, k := range lockfiles {
		if k.file == path.Base(file) {
			return true
		}
	}
	return false
}

// Of makes the recipes of a command: one for each language it has (R-1).
func Of(a Asked) (rs []Recipe) {
	ps := profile.Parts(a.Argv, a.Cwd)
	if r := a.installs(); r != nil {
		for _, p := range ps {
			if p.Fvm != "" {
				r.Flutter = profile.Pinned(p.Fvm, a.Root).Version
			}
		}
		return []Recipe{a.seal(*r, "")}
	}
	named := namedEnviron(ps, a.Root)
	seen := map[string]bool{}
	for _, p := range ps {
		l := p.Language
		if l == "" || seen[l] {
			continue
		}
		seen[l] = true
		dir := p.Dir
		if l == Python3 && named != "" {
			dir = filepath.Dir(named) // with backend/venv/bin/python, its requirements are in backend
		}
		r := a.detect(l, dir, named)
		if d := a.declared(l, dir, named, r); d != nil {
			r = d
		}
		if r == nil {
			continue
		}
		if c := a.Config; c != nil && len(c.Dependencies.Lockfiles) > 0 && r.Dir == a.rel(c.Root) && r.From == Detected {
			r.Steps[0].Lockfiles = c.Dependencies.Lockfiles
		}
		if l == Dart && p.Runner == "dart" && r.From == Detected {
			r.Steps[0].Install, r.Steps[0].ToolName = []string{"dart", "pub", "get"}, "dart"
		}
		if l == Dart && p.Fvm != "" {
			if r.Flutter = profile.Pinned(p.Fvm, a.Root).Version; r.From == Detected {
				r.Steps[0].Install, r.Steps[0].ToolName = append([]string{"fvm"}, r.Steps[0].Install...), "fvm"
			}
		}
		rs = append(rs, a.seal(*r, l))
	}
	return rs
}

func (a Asked) rel(d string) string {
	r, err := filepath.Rel(a.Root, d)
	if err != nil {
		return "."
	}
	return filepath.ToSlash(r)
}

func (a Asked) abs(rel string) string { return filepath.Join(a.Root, filepath.FromSlash(rel)) }

func (a Asked) has(file string) bool { _, err := os.Stat(a.abs(file)); return err == nil }

// from is the path of a file of the project seen from one of its folders.
func from(dir, file string) string {
	r, err := filepath.Rel(filepath.FromSlash(dir), filepath.FromSlash(file))
	if err != nil {
		return file
	}
	return filepath.ToSlash(r)
}

// installs is the `install` of the configuration, which replaces everything else (R-2).
func (a Asked) installs() *Recipe {
	if a.Config == nil || a.Config.Dependencies.Install == "" {
		return nil
	}
	dir, x := a.rel(a.Config.Root), a.Config.Dependencies
	s := Step{Dir: dir, Lockfiles: x.Lockfiles, Install: []string{"/bin/sh", "-c", x.Install}}
	if len(s.Lockfiles) == 0 {
		for _, k := range lockfiles {
			if a.has(path.Join(dir, k.file)) {
				s.Lockfiles = append(s.Lockfiles, k.file)
			}
		}
	}
	return &Recipe{Dir: dir, Steps: []Step{s}, From: "`install` in the configuration"}
}

// declared are the steps of the configuration for a language: they replace what was detected in
// their folder (R-2). They are those of the closest folder from that of the command upwards.
func (a Asked) declared(l, dir, named string, found *Recipe) *Recipe {
	if a.Config == nil {
		return nil
	}
	base := a.rel(a.Config.Root)
	in := map[string][]config.Step{}
	for _, s := range a.Config.Dependencies.Steps {
		if s.For == l {
			d := path.Join(base, s.In)
			in[d] = append(in[d], s)
		}
	}
	where, ok := "", false
	for d := a.rel(dir); !ok; d = path.Dir(d) {
		if len(in[d]) > 0 {
			where, ok = d, true
		}
		if d == "." || d == "/" || strings.HasPrefix(d, "..") || found != nil && d == found.Dir {
			break // above what was detected, a step is about something else
		}
	}
	if !ok && found != nil && len(in[found.Dir]) > 0 {
		where, ok = found.Dir, true
	}
	if !ok && found == nil && len(in) == 1 {
		for where = range in {
			ok = true
		}
	}
	if !ok {
		return nil
	}
	r := &Recipe{Language: l, Dir: where, From: "`steps` in the configuration"}
	if found != nil {
		r.Python, r.ByHand = found.Python, found.ByHand
	}
	if here := cmpOr(named, closest(dir, a.Root)); l == Python3 && r.Python == nil {
		r.Python = a.environ(where, here) // the one of here, wherever it is (R-5)
	}
	for _, s := range in[where] {
		x := Step{Dir: where, Install: []string{"/bin/sh", "-c", s.Install}}
		for _, f := range s.DependsOn {
			if isRequirements(f) || isLockfile(f) {
				x.Lockfiles = append(x.Lockfiles, a.reached(where, f)...)
			} else {
				x.Files = append(x.Files, f)
			}
		}
		r.Steps = append(r.Steps, x)
	}
	return r
}

// reached are a requirements file and the ones it includes, seen from dir.
func (a Asked) reached(dir, file string) []string {
	r, ok := readReqs(a.Root, path.Join(dir, file), map[string]bool{})
	if !ok || !isRequirements(file) {
		return []string{file}
	}
	return each(r.reads, dir)
}

func each(files []string, dir string) (r []string) {
	for _, f := range files {
		r = append(r, from(dir, f))
	}
	return r
}

// environ is the Python that has to be in a folder: the one there is here or, without it, the one
// of the last recipe that worked (R-5, R-6).
func (a Asked) environ(dir, named string) *Python {
	p := &Python{Path: path.Join(dir, ".venv")}
	switch {
	case named != "":
		p.Path = a.rel(named)
	case !isEnviron(a.abs(p.Path)) && isEnviron(a.abs(path.Join(dir, "venv"))):
		p.Path = path.Join(dir, "venv")
	}
	if p.Version = versionOf(a.abs(p.Path)); p.Version != "" || isEnviron(a.abs(p.Path)) {
		return p
	}
	if s := a.last(Python3); s != nil && s.Python != nil && path.Dir(s.Python.Path) == path.Dir(p.Path) {
		if named == "" {
			p.Path = s.Python.Path
		}
		p.Version = s.Python.Version
	}
	return p
}

func (a Asked) last(l string) *Saved {
	if a.Last == nil {
		return nil
	}
	return a.Last(l)
}

// detect looks for the lockfile that applies, from the folder of the command upwards. If there is
// none, the project's own list of dependencies will do.
func (a Asked) detect(l, dir, named string) *Recipe {
	r := a.goUp(dir, func(d string) *Recipe { return a.withLockfile(l, d, named) })
	if r == nil && l == Python3 {
		r = a.requirements(dir, named)
	} else if r == nil {
		r = a.goUp(dir, func(d string) *Recipe { return a.noLockfile(l, d) })
	}
	if r != nil {
		r.Language, r.From = l, cmpOr(r.From, Detected)
	}
	return r
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (a Asked) goUp(dir string, looks func(string) *Recipe) *Recipe {
	for d := a.rel(dir); filepath.IsLocal(d); d = path.Dir(d) {
		if r := looks(d); r != nil {
			return r
		}
		if d == "." {
			break
		}
	}
	return nil
}

// namedEnviron is the Python environment the command names, if it is in the project: there it is
// created with that name, or the command would not find it.
func namedEnviron(ps []profile.Part, root string) string {
	for _, p := range ps {
		e := p.Environ
		if e != "" && !filepath.IsAbs(e) {
			e = filepath.Join(p.Dir, e)
		}
		if e != "" && profile.Inside(filepath.Dir(e), root) {
			return e
		}
	}
	return ""
}

func (a Asked) withLockfile(l, dir, named string) *Recipe {
	for _, k := range lockfiles {
		if k.language != l || !a.has(path.Join(dir, k.file)) {
			continue
		}
		s := Step{Dir: dir, Lockfiles: []string{k.file}, Install: k.install, ToolName: k.toolName}
		if k.file == "yarn.lock" && a.has(path.Join(dir, ".yarnrc.yml")) { // newer versions change the option
			s.Install = []string{"yarn", "install", "--immutable"}
		}
		if k.toolName == "npm" {
			s.Install = withItsNpm(a.abs(dir), k.install)
		}
		r := &Recipe{Dir: dir, Steps: []Step{s}}
		if l == Python3 {
			r.Python = a.environ(dir, named)
		}
		return r
	}
	return nil
}

func (a Asked) noLockfile(l, dir string) *Recipe {
	switch {
	case l == Node && a.has(path.Join(dir, "package.json")):
		return &Recipe{Dir: dir, Steps: []Step{{Dir: dir, Lockfiles: []string{"package.json"}, ToolName: "npm",
			Install: withItsNpm(a.abs(dir), []string{"npm", "install", "--no-package-lock", "--no-audit", "--no-fund"})}}}
	case l == Dart && a.has(path.Join(dir, "pubspec.yaml")):
		return &Recipe{Dir: dir, Steps: []Step{{Dir: dir, Lockfiles: []string{"pubspec.yaml"}, Install: []string{"flutter", "pub", "get"}, ToolName: "flutter"}}}
	}
	return nil
}

// requirements is the recipe of a Python project without a lockfile (R-3, R-6).
func (a Asked) requirements(dir, named string) *Recipe {
	here := named
	if here == "" {
		here = closest(dir, a.Root)
	}
	if here != "" && isEnviron(here) {
		is := installed(here)
		var files []reqs
		for _, f := range a.Files {
			if !isRequirements(f) {
				continue
			}
			if r, ok := readReqs(a.Root, f, map[string]bool{}); ok {
				files = append(files, r)
			}
		}
		p := &Python{Version: versionOf(here), Path: a.rel(here)}
		if chosen := choose(is, files, a.rel(dir)); len(chosen) > 0 {
			r := a.pip(chosen, p)
			r.ByHand, r.Others = byHand(is, files), others(is, chosen)
			return r
		}
	}
	if s := a.last(Python3); s != nil && s.Python != nil && len(s.Requirements) > 0 && (here == "" || !isEnviron(here)) {
		var files []reqs
		for _, f := range s.Requirements {
			if r, ok := readReqs(a.Root, f, map[string]bool{}); ok {
				files = append(files, r)
			}
		}
		if len(files) == len(s.Requirements) {
			p := *s.Python
			if named != "" {
				p.Path = a.rel(named)
			}
			r := a.pip(files, &p)
			r.From = Remembered
			return r
		}
	}
	return a.goUp(dir, func(d string) *Recipe {
		ns, _ := filepath.Glob(filepath.Join(literal(a.abs(d)), "requirements*.txt"))
		var files []reqs
		for _, n := range ns {
			if r, ok := readReqs(a.Root, a.rel(n), map[string]bool{}); ok {
				files = append(files, r)
			}
		}
		if len(files) == 0 {
			return nil
		}
		return a.pip(files, a.environ(d, named))
	})
}

// pip installs those files in that environment: with a single command, unless some carry hashes
// and others do not, because pip would then ask all of them for theirs (R-5).
func (a Asked) pip(files []reqs, p *Python) *Recipe {
	r := &Recipe{Dir: path.Dir(p.Path), Python: p}
	hashed := slices.IndexFunc(files, func(f reqs) bool { return f.hashed })
	apart := hashed >= 0 && slices.ContainsFunc(files, func(f reqs) bool { return !f.hashed })
	for i, f := range files {
		in := cmpOr(f.runsIn(a.Root), r.Dir)
		if i == 0 || apart || r.Steps[len(r.Steps)-1].Dir != in {
			r.Steps = append(r.Steps, Step{Dir: in, ToolName: "python", Install: []string{"python", "-m", "pip", "install", "-q", "--disable-pip-version-check"}})
		}
		s := &r.Steps[len(r.Steps)-1]
		s.Install = append(s.Install, "-r", from(in, f.path))
		for _, l := range each(f.reads, in) {
			if !slices.Contains(s.Lockfiles, l) {
				s.Lockfiles = append(s.Lockfiles, l)
			}
		}
	}
	return r
}

// seal adds the files that make it install again and gives the recipe its name: the same on any
// branch, if the steps, the content of its lockfiles and its Python match (R-1).
func (a Asked) seal(r Recipe, l string) Recipe {
	r.Language = l
	b, _ := json.Marshal(r.Python)
	id := []string{l, string(b)}
	if r.Flutter != "" {
		id = append(id, r.Flutter)
	}
	for i := range r.Steps {
		s := &r.Steps[i]
		for _, f := range a.Files {
			b := path.Base(f)
			ofIt := l != Python3 && (b == "package.json" || b == ".npmrc" || strings.HasSuffix(b, ".prisma")) || l != Node && b == "pyproject.toml"
			if g := from(s.Dir, f); ofIt && filepath.IsLocal(g) && !slices.Contains(s.Lockfiles, g) && !slices.Contains(s.Files, g) {
				s.Files = append(s.Files, g)
			}
		}
		id = append(id, s.Dir, strings.Join(s.Install, "\x00"))
		for _, f := range s.Lockfiles {
			c, err := os.ReadFile(a.abs(path.Join(s.Dir, f)))
			id = append(id, f, fmt.Sprint(err == nil, len(c)), string(c))
		}
	}
	r.ID = mirror.Fingerprint(strings.Join(id, "\x00"))
	return r
}

// Steps are all the installations of several recipes, as an earlier version of trun understands
// them: each one a command that needs nothing else.
func Steps(rs []Recipe) (r []Step) {
	for _, x := range rs {
		if x.Python == nil || x.Steps[0].ToolName != "python" {
			r = append(r, x.Steps...)
			continue
		}
		s := Step{Dir: x.Dir, ToolName: "python"}
		line := "python" + cmpOr(x.Python.Version, "3") + " -m venv " + shell.Quote(from(x.Dir, x.Python.Path))
		for _, y := range x.Steps {
			run := shell.Quote(from(y.Dir, x.Python.Path)) + "/bin/" + shell.Join(y.Install)
			if in := from(x.Dir, y.Dir); in != "." {
				run = "(cd " + shell.Quote(in) + " && " + run + ")"
			}
			line += " && " + run
			for _, l := range y.Lockfiles {
				s.Lockfiles = append(s.Lockfiles, from(x.Dir, path.Join(y.Dir, l)))
			}
		}
		s.Install = []string{"/bin/sh", "-c", line}
		r = append(r, s)
	}
	return r
}

// Tools are the programs its installations use, and the version of Python (R-5).
func Tools(rs []Recipe) (r []string) {
	for _, x := range rs {
		for _, s := range x.Steps {
			if s.ToolName != "" {
				r = append(r, s.ToolName)
			}
		}
		if x.Python != nil && x.Python.Version != "" {
			r = append(r, "python"+x.Python.Version)
		}
		if x.Flutter != "" {
			r = append(r, profile.FlutterTool(x.Flutter))
		}
	}
	return r
}

// Only an exact version: whatever the project says ends up in a command.
var exactVersion = regexp.MustCompile(`^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?$`)

// withItsNpm installs with the version of npm the project pins. With another, a project with
// `engine-strict` does not install (0003, R-14).
func withItsNpm(dir string, order []string) []string {
	var p struct {
		Manager string          `json:"packageManager"`
		Engines json.RawMessage `json:"engines"` // some people do not put an object there
	}
	b, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil || json.Unmarshal(b, &p) != nil {
		return order
	}
	v, es := strings.CutPrefix(p.Manager, "npm@")
	if v, _, _ = strings.Cut(v, "+"); !es { // its hash comes after the +
		var m struct {
			Npm string `json:"npm"`
		}
		_ = json.Unmarshal(p.Engines, &m)
		v = m.Npm
	}
	if !exactVersion.MatchString(v) {
		return order
	}
	return append([]string{"npm", "exec", "--yes", "--", "npm@" + v}, order[1:]...)
}
