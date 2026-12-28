package profile

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"trun/internal/shell"
)

// This file decides what can leave for another machine by looking only at the command (0003,
// R-8, R-9 and R-18). What has to be looked at on disk or in git is done by the client.

// part is one of the commands that are going to be run, with its folder.
type part struct {
	word    []string // from the real program, without wrappers
	dir     string
	environ string   // the venv or .venv folder it names, relative to dir
	vars    []string // the NAME=value it is launched with, also through env or a sh -c around it
}

// parts unfolds a command: what is inside a `sh -c` and inside npm scripts, with their pre and
// post. The arguments of `npm test -- -u` reach the last command.
func parts(argv []string, cwd string, prof int) (ps []part) {
	vars, argv := Assignments(argv)
	if len(argv) == 0 || prof > 5 {
		return nil
	}
	n := unwrap(argv)
	last := min(n[len(n)-1], len(argv)-1)
	a := argv[last:]
	vars = slices.Clone(vars)
	for _, x := range argv[:last] { // env X=1, cross-env X=1
		if isAssignment(x) {
			vars = append(vars, x)
		}
	}
	defer func() {
		for i := range ps {
			ps[i].vars = append(slices.Clone(vars), ps[i].vars...) // the innermost one holds
		}
	}()
	environ := ""
	for _, k := range n {
		if environ == "" && k < len(argv) {
			environ = environOf(argv[k])
		}
	}
	if len(a) > 1 && (a[0] == "." || a[0] == "source") {
		environ = environOf(a[1])
	}
	if t, ok := shellText(a); ok {
		return ofLine(t, cwd, prof)
	}
	dir, name, k := script(a, cwd)
	line := ""
	if k > 0 {
		line = scriptOf(dir, name)
	}
	if line == "" {
		return []part{{word: a, dir: cwd, environ: environ}}
	}
	extra := slices.DeleteFunc(slices.Clone(a[k+1:]), func(x string) bool { return x == "--" })
	ps = append(ofLine(scriptOf(dir, "pre"+name), dir, prof), ofLine(line, dir, prof)...)
	if len(ps) > 0 && len(extra) > 0 {
		u := &ps[len(ps)-1]
		u.word = append(slices.Clone(u.word), extra...)
	}
	return append(ps, ofLine(scriptOf(dir, "post"+name), dir, prof)...)
}

// environOf says which Python environment a program names: venv, in venv/bin/python.
func environOf(prog string) string {
	bin := filepath.Dir(prog)
	d := filepath.Dir(bin)
	if b := filepath.Base(d); filepath.Base(bin) != "bin" || b != "venv" && b != ".venv" {
		return ""
	}
	return d
}

func ofLine(line, dir string, prof int) (ps []part) {
	var plain []string // set without exporting them: X=1; export X
	for _, s := range shell.Segments(line) {
		if vars, rest := Assignments(s.Words); len(rest) == 0 {
			plain = append(plain, vars...)
			continue
		} else if rest[0] == "export" {
			for i, w := range s.Words {
				for _, v := range plain {
					if strings.HasPrefix(v, w+"=") {
						s.Words[i] = v
					}
				}
			}
		}
		if len(s.Words) == 2 && s.Words[0] == "cd" {
			if d := s.Words[1]; filepath.IsAbs(d) {
				dir = d
			} else {
				dir = filepath.Join(dir, d)
			}
			continue
		}
		ps = append(ps, parts(s.Words, dir, prof+1)...)
	}
	return ps
}

var (
	rewrites = []string{"--update-snapshots", "--updateSnapshot", "--snapshot-update", "--update-goldens", "--fix", "--write"}
	history  = []string{"--onlyChanged", "--only-changed", "--changed", "--changedSince", "--changedFilesWithAncestor", "--lastCommit", "--affected", "--picked"}
	withU    = []string{"jest", "vitest", "playwright"}
)

func option(x string) string { n, _, _ := strings.Cut(x, "="); return n }

// StaysHere says why a command stays where it is launched; empty if it can leave (R-8).
func StaysHere(argv, vars []string, cwd, root string) string {
	for _, x := range slices.Concat(vars, argv) {
		if f := fromOutside(x, cwd, root); f != "" {
			return "it names a path outside the project: " + f
		}
	}
	for _, o := range parts(argv, cwd, 0) {
		if !inside(o.dir, root) {
			return "it names a path outside the project: " + o.dir
		}
		r := base(o.word[0])
		if watches(o.word) || r == "vitest" && len(o.word) > 1 && (o.word[1] == "watch" || o.word[1] == "dev") {
			return "it stays waiting for changes (watch mode)"
		}
		for _, x := range o.word[1:] {
			switch n := option(x); {
			case slices.Contains(rewrites, n), (n == "-u" || n == "--update") && slices.Contains(withU, r):
				return "it rewrites files of the project (" + x + ")"
			case slices.Contains(history, n), n == "-o" && r == "jest", x == "affected" && r == "nx":
				return "it looks at the git history (" + x + ")"
			}
			if f := fromOutside(x, o.dir, root); f != "" {
				return "it names a path outside the project: " + f
			}
		}
	}
	return ""
}

// Paths that are the same on every machine.
var shared = []string{"/bin/sh", "/bin/bash", "/usr/bin/env", "/dev/null", "/dev/stdout", "/dev/stderr"}

// paths are the pieces of a word that may be paths: --config=x, -I/x, a:b.
func paths(x string) []string {
	_, v, present := strings.Cut(x, "=")
	if !present {
		if v = x; len(x) > 2 && x[0] == '-' && x[1] != '-' && (x[2] == '/' || x[2] == '.') {
			v = x[2:]
		}
	}
	return strings.FieldsFunc(v, func(r rune) bool { return r == ':' || r == ',' })
}

// fromOutside looks in a word for a path that leaves the project, written in full, with ".." or
// through a link. A text that starts with a slash, like the name of a test, is not a path if its
// first folder does not exist.
func fromOutside(x, cwd, root string) string {
	for _, p := range paths(x) {
		r := filepath.Join(cwd, p)
		switch {
		case strings.HasPrefix(p, "~/"):
			h, _ := os.UserHomeDir()
			r = filepath.Join(h, p[2:])
		case strings.HasPrefix(p, "/"):
			r = filepath.Clean(p)
			firstOne, _, _ := strings.Cut(r[1:], "/")
			if _, err := os.Stat("/" + firstOne); err != nil || firstOne == "" || slices.Contains(shared, r) {
				continue
			}
		}
		if !inside(r, root) || perConn(r, root) {
			return p
		}
	}
	return ""
}

// perConn: it is in the project, but it is a link to somewhere else, which would not exist
// there. The programs of the dependencies are too, and those get installed there.
func perConn(path, root string) bool {
	if s := "/" + strings.TrimPrefix(path, root) + "/"; strings.Contains(s, "/.venv/") || strings.Contains(s, "/venv/") || strings.Contains(s, "/node_modules/") {
		return false
	}
	r, err := filepath.EvalSymlinks(path)
	return err == nil && r != root && !strings.HasPrefix(r, root+"/")
}

// Alias are the other ways of naming folders of the project that the command uses, such as a
// link or /tmp on a Mac, with the real path of each one.
func Alias(argv, vars []string, cwd, root string) map[string]string {
	r := map[string]string{}
	ve := func(x string) {
		for _, p := range paths(x) {
			if !strings.HasPrefix(p, "/") || p == root || strings.HasPrefix(p, root+"/") {
				continue
			}
			alias, real := "", ""
			for d := filepath.Clean(p); d != "/"; d = filepath.Dir(d) {
				if v, err := filepath.EvalSymlinks(d); err == nil && (v == root || strings.HasPrefix(v, root+"/")) {
					alias, real = d, v
				}
			}
			if alias != "" {
				r[alias] = real
			}
		}
	}
	for _, x := range slices.Concat(vars, argv) {
		ve(x)
	}
	for _, o := range parts(argv, cwd, 0) {
		for _, x := range o.word {
			ve(x)
		}
	}
	return r
}

func inside(path, root string) bool {
	if path == root || strings.HasPrefix(path, root+"/") {
		return true
	}
	// On a Mac /tmp is a link to /private/tmp: both forms are the same folder.
	d := path
	for d != "/" {
		if r, err := filepath.EvalSymlinks(d); err == nil {
			r = filepath.Join(r, strings.TrimPrefix(path, d))
			return r == root || strings.HasPrefix(r, root+"/")
		}
		d = filepath.Dir(d)
	}
	return false
}

// Needs says which system the command requires, if it can only be one (R-3).
func Needs(argv []string, cwd string) (r []string) {
	for _, o := range parts(argv, cwd, 0) {
		w := normalize(o.word)
		if w[0] == "xcodebuild" || w[0] == "xcrun" || w[0] == "flutter" && len(w) > 2 && w[1] == "build" && slices.Contains([]string{"ios", "ipa", "macos", "ios-framework"}, w[2]) {
			r = append(r, "macos")
		}
	}
	return r
}

// Lockfiles trun recognises, with what it takes to install them and their order (R-14).
var lockfiles = []struct {
	file, toolName string
	install        []string
	forWhat        string
}{
	{"uv.lock", "uv", []string{"uv", "sync", "--frozen"}, "python"},
	{"poetry.lock", "poetry", []string{"poetry", "install", "--no-interaction"}, "python"},
	{"Pipfile.lock", "pipenv", []string{"pipenv", "sync", "--dev"}, "python"},
	{"pnpm-lock.yaml", "pnpm", []string{"pnpm", "install", "--frozen-lockfile"}, "node"},
	{"yarn.lock", "yarn", []string{"yarn", "install", "--frozen-lockfile"}, "node"},
	{"package-lock.json", "npm", []string{"npm", "ci", "--no-audit", "--no-fund"}, "node"},
	{"npm-shrinkwrap.json", "npm", []string{"npm", "ci", "--no-audit", "--no-fund"}, "node"},
	{"pubspec.lock", "flutter", []string{"flutter", "pub", "get"}, "dart"},
}

// Dependency is an installation needed before running.
type Dependency struct {
	Dir       string   `json:"dir"` // inside the project
	Lockfiles []string `json:"lockfiles"`
	Install   []string `json:"install"`
	ToolName  string   `json:"tool,omitempty"`
}

var languages = map[string]string{"pytest": "python", "python": "python", "django": "python", "flutter": "dart", "dart": "dart",
	"vitest": "node", "jest": "node", "playwright": "node", "tsc": "node", "vue-tsc": "node", "next": "node", "vite": "node", "node": "node",
	"npm": "node", "pnpm": "node", "yarn": "node", "npx": "node", "tsx": "node", "ts-node": "node", "eslint": "node", "turbo": "node", "nx": "node"}

// Dependencies looks for the lockfiles that apply to the command, from its folder upwards. If
// there is none, the project's own list of dependencies will do.
func Dependencies(argv []string, cwd, root string) (ds []Dependency) {
	seenList := map[string]bool{}
	ps := parts(argv, cwd, 0)
	environ := projectEnviron(ps, root)
	for _, o := range ps {
		l, dir := languages[base(o.word[0])], o.dir
		if l == "python" && environ != "" {
			dir = filepath.Dir(environ) // with backend/venv/bin/python, its requirements are in backend
		}
		if l == "" || seenList[l] {
			continue
		}
		seenList[l] = true
		if d := goUp(dir, root, func(dir string) *Dependency { return withLockfile(l, dir) }); d != nil {
			ds = append(ds, *d)
		} else if d := goUp(dir, root, func(dir string) *Dependency { return noLockfile(l, dir, environ) }); d != nil {
			ds = append(ds, *d)
		}
		if n := len(ds); n > 0 && l == "dart" && base(o.word[0]) == "dart" {
			ds[n-1].Install, ds[n-1].ToolName = []string{"dart", "pub", "get"}, "dart"
		}
	}
	return ds
}

// projectEnviron is the Python environment the command names, if it is in the project: there it
// is created with that name, or the command would not find it (R-14).
func projectEnviron(ps []part, root string) string {
	for _, o := range ps {
		e := o.environ
		if e != "" && !filepath.IsAbs(e) {
			e = filepath.Join(o.dir, e)
		}
		if e != "" && inside(filepath.Dir(e), root) {
			return e
		}
	}
	return ""
}

func goUp(dir, root string, looks func(string) *Dependency) *Dependency {
	for d := dir; inside(d, root); d = filepath.Dir(d) {
		if x := looks(d); x != nil {
			rel, _ := filepath.Rel(root, d)
			x.Dir = filepath.ToSlash(rel)
			return x
		}
		if d == root {
			break
		}
	}
	return nil
}

func this(dir, f string) bool { _, err := os.Stat(filepath.Join(dir, f)); return err == nil }

func withLockfile(l, dir string) *Dependency {
	for _, k := range lockfiles {
		if k.forWhat == l && this(dir, k.file) {
			x := &Dependency{Lockfiles: []string{k.file}, Install: k.install, ToolName: k.toolName}
			if k.file == "yarn.lock" && this(dir, ".yarnrc.yml") { // newer versions change the option
				x.Install = []string{"yarn", "install", "--immutable"}
			}
			if k.toolName == "npm" {
				x.Install = withItsNpm(dir, k.install)
			}
			return x
		}
	}
	return nil
}

// Only an exact version: whatever the project says ends up in a command.
var exactVersion = regexp.MustCompile(`^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?$`)

// withItsNpm installs with the version of npm the project pins. With another, a project with
// `engine-strict` does not install (R-14).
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

func noLockfile(l, dir, environ string) *Dependency {
	switch {
	case l == "node" && this(dir, "package.json"):
		return &Dependency{Lockfiles: []string{"package.json"}, Install: withItsNpm(dir, []string{"npm", "install", "--no-package-lock", "--no-audit", "--no-fund"}), ToolName: "npm"}
	case l == "dart" && this(dir, "pubspec.yaml"):
		return &Dependency{Lockfiles: []string{"pubspec.yaml"}, Install: []string{"flutter", "pub", "get"}, ToolName: "flutter"}
	case l == "python":
		rs, _ := filepath.Glob(filepath.Join(literalGlob(dir), "requirements*.txt"))
		if len(rs) == 0 {
			return nil
		}
		x := &Dependency{ToolName: "python"}
		venvDir := ".venv"
		if rel, err := filepath.Rel(dir, environ); err == nil && filepath.IsLocal(rel) {
			venvDir = shell.Quote(filepath.ToSlash(rel))
		}
		line := "python3 -m venv " + venvDir + " && " + venvDir + "/bin/python -m pip install -q --disable-pip-version-check"
		for _, r := range rs {
			x.Lockfiles = append(x.Lockfiles, filepath.Base(r))
			line += " -r " + shell.Quote(filepath.Base(r))
		}
		x.Install = []string{"/bin/sh", "-c", line}
		return x
	}
	return nil
}

func literalGlob(n string) string {
	return strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`).Replace(n)
}

// Tools are the programs the command uses and a machine may not have (R-3).
func Tools(argv []string, cwd string, ds []Dependency) (r []string) {
	add := func(h string) {
		if h != "" && !slices.Contains(r, h) {
			r = append(r, h)
		}
	}
	for _, o := range parts(argv, cwd, 0) {
		n := base(o.word[0])
		switch l := languages[n]; {
		case l == "node":
			add("node")
		case n == "dart" || n == "flutter":
			add(n)
		case n == "python" || n == "django":
			add("python")
		}
	}
	a, _ := withoutAssignments(argv)
	for _, k := range unwrap(a) {
		if k < len(a) {
			switch n := base(a[k]); n {
			case "npm", "pnpm", "yarn", "uv", "poetry", "pipenv", "python", "go", "docker", "cargo", "make":
				add(n)
			}
		}
	}
	for _, d := range ds {
		add(d.ToolName)
	}
	return r
}

var withoutEmit = regexp.MustCompile(`"noEmit"\s*:\s*true`)

// Leaves says which folders a build or a script leaves in the project, as far as trun knows,
// relative to the root. known is false if there is something it does not recognise (R-9).
// typesOnly says that it only checks types: it neither reads .env nor leaves anything.
func Leaves(argv []string, cwd, root string) (outputs []string, knowledge, kinds bool) {
	ps := parts(argv, cwd, 0)
	if len(ps) == 0 {
		return nil, false, false
	}
	kinds = true
	var deletes []string
	for _, o := range ps {
		w := normalize(o.word)
		stdout := ""
		switch {
		case w[0] == "echo" || w[0] == "true":
			continue
		case w[0] == "rm" || w[0] == "rimraf":
			for _, x := range w[1:] {
				if !strings.HasPrefix(x, "-") {
					deletes = append(deletes, filepath.Join(o.dir, x))
				}
			}
			continue
		case (w[0] == "tsc" || w[0] == "vue-tsc") && !slices.Contains(w, "-b") && !slices.Contains(w, "--build") && noEmit(w, o.dir):
			continue
		case homeDir([]string{"next", "build"}, w):
			stdout = ".next"
			for _, x := range w[2:] {
				if !strings.HasPrefix(x, "-") { // next build apps/web
					stdout = path.Join(x, ".next")
				}
			}
		case homeDir([]string{"vite", "build"}, w):
			stdout = cmpOr(valueOf(w, "--outDir"), "dist")
		default:
			return nil, false, false
		}
		kinds = false
		rel, err := filepath.Rel(root, filepath.Join(o.dir, stdout))
		if err != nil || !filepath.IsLocal(rel) {
			return nil, false, false
		}
		outputs = append(outputs, filepath.ToSlash(rel))
	}
	// What it deletes has to be what the build makes again: nothing else is deleted here.
	for _, x := range deletes {
		rel, err := filepath.Rel(root, x)
		if rel = filepath.ToSlash(rel) + "/"; err != nil || !slices.ContainsFunc(outputs, func(s string) bool { return strings.HasPrefix(rel, s+"/") }) {
			return nil, false, false
		}
	}
	return outputs, true, kinds
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func noEmit(w []string, dir string) bool {
	for i, x := range w {
		if x == "--noEmit" && (i+1 == len(w) || w[i+1] != "false") || x == "--noEmit=true" {
			return true
		}
	}
	p := cmpOr(cmpOr(valueOf(w, "-p"), valueOf(w, "--project")), ".")
	f := filepath.Join(dir, p)
	if st, err := os.Stat(f); err == nil && st.IsDir() {
		f = filepath.Join(f, "tsconfig.json")
	}
	b, err := os.ReadFile(f)
	return err == nil && withoutEmit.Match(b)
}

// valueOf reads --x=value or --x value.
func valueOf(w []string, n string) string {
	for i, x := range w {
		if v, ok := strings.CutPrefix(x, n+"="); ok {
			return v
		}
		if x == n && i+1 < len(w) {
			return w[i+1]
		}
	}
	return ""
}

// Reports are the files the command itself asks to be written (R-18), relative to the root:
// --junitxml, --outputFile and the coverage ones. A folder ends in /.
func Reports(argv []string, cwd, root string) (r []string) {
	for _, o := range parts(argv, cwd, 0) {
		add := func(f string) {
			if f == "" {
				return
			}
			bar := strings.HasSuffix(f, "/")
			if !filepath.IsAbs(f) {
				f = filepath.Join(o.dir, f)
			}
			rel, err := filepath.Rel(root, f)
			if err != nil || !filepath.IsLocal(rel) || rel == "." {
				return
			}
			if rel = filepath.ToSlash(rel); bar {
				rel += "/"
			}
			if !slices.Contains(r, rel) {
				r = append(r, rel)
			}
		}
		w := o.word[1:]
		switch base(o.word[0]) {
		case "pytest":
			add(cmpOr(valueOf(w, "--junitxml"), valueOf(w, "--junit-xml")))
			for i, x := range w {
				v, ok := strings.CutPrefix(x, "--cov-report=")
				if !ok && x == "--cov-report" && i+1 < len(w) {
					v, ok = w[i+1], true
				}
				kind, path, _ := strings.Cut(v, ":")
				if d := map[string]string{"xml": "coverage.xml", "json": "coverage.json", "lcov": "coverage.lcov", "html": "htmlcov/"}[kind]; ok && d != "" {
					if kind == "html" && path != "" {
						path = strings.TrimSuffix(path, "/") + "/"
					}
					add(cmpOr(path, d))
				}
				if option(x) == "--cov" {
					add(".coverage")
				}
			}
		case "vitest", "jest", "playwright":
			for i, x := range w {
				n := option(x)
				if n == "--outputFile" || strings.HasPrefix(n, "--outputFile.") {
					if _, v, ok := strings.Cut(x, "="); ok {
						add(v)
					} else if i+1 < len(w) {
						add(w[i+1])
					}
				}
				if n == "--coverage" && !strings.HasSuffix(x, "=false") || strings.HasPrefix(n, "--coverage.") {
					d := cmpOr(cmpOr(valueOf(w, "--coverageDirectory"), valueOf(w, "--coverage.reportsDirectory")), "coverage")
					add(strings.TrimSuffix(d, "/") + "/")
				}
			}
		case "flutter", "dart":
			if slices.Contains(w, "--coverage") {
				add(cmpOr(valueOf(w, "--coverage-path"), "coverage/lcov.info"))
			}
		}
	}
	return r
}
