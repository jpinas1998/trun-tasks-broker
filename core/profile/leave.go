package profile

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"trun/core/shell"
)

// This file decides what can leave for another machine by looking only at the command (0003,
// R-8, R-9 and R-18). What has to be looked at on disk or in git is done by the client.

// part is one of the commands that are going to be run, with its folder.
type part struct {
	word    []string // from the real program, without wrappers
	before  []string // the ones that say which program it is: `python -m`, `uv run`, `npx`
	dir     string
	environ string       // the venv or .venv folder it names, relative to dir
	fvm     string       // the folder fvm starts from to launch it; empty if it does not
	vars    []string     // the NAME=value it is launched with, also through env or a sh -c around it
	files   []shell.File // the ones it reads or writes with a redirection, from dir
}

// parts unfolds a command: what is inside a `sh -c` and inside npm scripts, with their pre and
// post. The arguments of `npm test -- -u` reach the last command.
func parts(argv []string, cwd string, prof int) (ps []part) {
	vars, argv := Assignments(argv)
	if len(argv) == 0 {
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
	fvm := slices.IndexFunc(n, func(k int) bool { return k < last && base(argv[k]) == "fvm" })
	defer func() {
		for i := range ps {
			ps[i].vars = append(slices.Clone(vars), ps[i].vars...) // the innermost one holds
			if fvm < 0 || ps[i].fvm != "" {
				continue
			}
			ps[i].fvm = cwd
			if r := base(ps[i].word[0]); r == "flutter" || r == "dart" { // also inside an exec, or the sh -c of one
				ps[i].before = argv[n[fvm] : n[fvm]+1]
			}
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
	const deep = 5 // one that calls itself, or that goes where trun does not see
	if t, ok := shellText(a); ok && prof < deep {
		return ofLine(t, cwd, prof)
	}
	dir, name, k := script(a, cwd)
	line := ""
	if k > 0 && prof < deep {
		line = scriptOf(dir, name)
	}
	if line == "" {
		first := slices.IndexFunc(n, func(k int) bool {
			return k < last && slices.Contains([]string{"python", "uv", "poetry", "pipenv", "npx", "bunx", "npm", "pnpm", "yarn", "fvm", "node"}, base(argv[k]))
		})
		var before []string
		if first >= 0 {
			before = argv[n[first]:last]
		}
		return []part{{word: a, before: before, dir: goDir(a, cwd), environ: environ}}
	}
	extra := slices.DeleteFunc(withoutWorkspace(a, k)[k+1:], func(x string) bool { return x == "--" })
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
	var plain []string     // set without exporting them: X=1; export X
	var loose []shell.File // of what is not a part: (a; cd b) > x
	for _, s := range shell.Segments(line) {
		for _, f := range s.Files {
			f.Name = place(strings.NewReplacer("${HOME}/", "~/", "$HOME/", "~/").Replace(f.Name), dir)
			loose = append(loose, f)
		}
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
		now := parts(s.Words, dir, prof+1)
		for i := range now {
			now[i].files = append(now[i].files, loose...)
		}
		if len(now) > 0 {
			loose = nil
		}
		ps = append(ps, now...)
	}
	if n := len(ps); n > 0 {
		ps[n-1].files = append(ps[n-1].files, loose...)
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
	before, goes := argv, goParts(argv, cwd)
	for _, o := range goes {
		if perConn(o.dir, root) {
			return "it names a path outside the project: " + o.dir
		}
		if n := len(argv) - len(o.word); goDir(o.word, "") != "" && n >= 0 && slices.Equal(argv[n:], o.word) {
			before = argv[:n] // with its -C, its paths start from there
		}
		if x := goRewrites(normalize(o.word), slices.Concat(vars, o.vars)); x != "" && isGo(normalize(o.word), "test") {
			return "it rewrites files of the project (" + x + ")"
		}
	}
	for _, x := range slices.Concat(vars, before) {
		if f := fromOutside(x, cwd, root); f != "" {
			return "it names a path outside the project: " + f
		}
	}
	for _, o := range parts(argv, cwd, 0) {
		if !inside(o.dir, root) {
			return "it names a path outside the project: " + o.dir
		}
		r, w := base(o.word[0]), normalize(o.word)
		if watches(o.word) || r == "vitest" && len(o.word) > 1 && (o.word[1] == "watch" || o.word[1] == "dev") {
			return "it stays waiting for changes (watch mode)"
		}
		if is, because := verdict(w, o.dir); is == rewritesCode && r != "go" {
			return "it rewrites files of the project (" + because + ")"
		} else if c, _ := checkerOf(w); is != notCheck && c.stays != "" {
			return c.stays
		}
		ws := o.word[1:]
		if r == "go" {
			ws = withoutC(o.word)[1:]
		}
		for _, x := range ws {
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
		for _, x := range o.files {
			if !inside(x.Name, root) || perConn(x.Name, root) {
				return "it names a path outside the project: " + x.Name
			}
		}
	}
	return ""
}

// Paths that are the same on every machine.
var shared = []string{"/bin/sh", "/bin/bash", "/usr/bin/env", "/dev/null", "/dev/stdout", "/dev/stderr"}

// Written is the first file of the project that a redirection of the command writes, relative to the
// root: nothing brings it back from another machine (0008, R-8).
func Written(argv []string, cwd, root string) string {
	for _, o := range parts(argv, cwd, 0) {
		for _, f := range o.files {
			if f.Writes && inside(f.Name, root) {
				if rel, err := filepath.Rel(root, real(f.Name, root)); err == nil && filepath.IsLocal(rel) {
					return filepath.ToSlash(rel)
				}
				return f.Name
			}
		}
	}
	return ""
}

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
		r := place(p, cwd)
		if strings.HasPrefix(p, "/") {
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

// place is where a path is, from a folder.
func place(p, cwd string) string {
	if in, ok := strings.CutPrefix(p, "~/"); ok {
		h, _ := os.UserHomeDir()
		return filepath.Join(h, in)
	} else if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(cwd, p)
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
	ve := func(ps ...string) {
		for _, p := range ps {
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
		ve(paths(x)...)
	}
	for _, o := range parts(argv, cwd, 0) {
		for _, x := range o.word {
			ve(paths(x)...)
		}
		for _, f := range o.files {
			ve(f.Name)
		}
	}
	return r
}

func inside(path, root string) bool {
	r := real(path, root)
	return r == root || strings.HasPrefix(r, root+"/")
}

// real is a path without the links that take to the project: on a Mac, /tmp is one to /private/tmp,
// and both forms are the same folder.
func real(path, root string) string {
	if path == root || strings.HasPrefix(path, root+"/") {
		return path
	}
	for d := path; d != "/"; d = filepath.Dir(d) {
		if r, err := filepath.EvalSymlinks(d); err == nil {
			return filepath.Join(r, strings.TrimPrefix(path, d))
		}
	}
	return path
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

var languages = map[string]string{"pytest": "python", "python": "python", "django": "python", "flutter": "dart", "dart": "dart",
	"vitest": "node", "jest": "node", "playwright": "node", "tsc": "node", "vue-tsc": "node", "next": "node", "vite": "node", "node": "node",
	"npm": "node", "pnpm": "node", "yarn": "node", "npx": "node", "tsx": "node", "ts-node": "node", "eslint": "node", "turbo": "node", "nx": "node",
	"unittest": "python", "ruff": "python", "black": "python", "isort": "python", "flake8": "python", "pylint": "python", "mypy": "python",
	"prettier": "node", "stylelint": "node", "vue-cli-service": "node", "pyright": "node"}

// languageOf is the language of what a part needs installed. pyright is a package of the two.
func languageOf(o part) string {
	n := base(o.word[0])
	if n == "pyright" && (o.environ != "" || len(o.before) > 0 && slices.Contains([]string{"python", "uv", "poetry", "pipenv"}, base(o.before[0]))) {
		return "python"
	}
	return languages[n]
}

// Part is one of the commands that are going to be run, seen from outside.
type Part struct {
	Runner   string   // pytest, vitest, node…
	Kind     string   // Test, Build, Check or Script
	Language string   // python, node or dart; empty if it is another one
	Word     []string // from the real program, without wrappers
	Before   []string // the wrappers that say which program it is: `python -m`, `uv run`
	Dir      string
	Environ  string // the Python environment it names, relative to Dir
	Fvm      string // the folder fvm starts from to launch it; empty if it does not
	Vars     []string
}

// Parts unfolds a command into the ones that are going to be run.
func Parts(argv []string, cwd string) (r []Part) {
	for _, o := range parts(argv, cwd, 0) {
		x := what(o, normalize(o.word))
		r = append(r, Part{Runner: x.runner, Kind: x.kind, Language: languageOf(o), Word: o.word, Before: o.before, Dir: o.dir, Environ: o.environ, Fvm: o.fvm, Vars: o.vars})
	}
	return r
}

// Works leaves out the parts that only put things in place for the ones after them: activating the
// environment, `export`, `cd`, `echo` or `set -e`.
func Works(ps []Part) []Part {
	return slices.DeleteFunc(slices.Clone(ps), func(p Part) bool {
		n := p.Word[0]
		return n == "export" || (n == "." || n == "source") && p.Environ != "" || slices.Contains(noCount, n) || slices.Contains(ofShell, n)
	})
}

// InstallsItself says whether a command puts in place what it needs before using it, such as
// `uv run`, `npx` or `npm ci && …` (0007, R-9).
func InstallsItself(argv []string, cwd string) bool {
	ls, _ := Installs(argv, cwd)
	return len(ls) > 0 || slices.ContainsFunc(parts(argv, cwd, 0), func(o part) bool {
		before := o.before
		for len(before) > 2 && base(before[0]) == "fvm" && before[1] == "exec" {
			before = before[2:]
		}
		if len(before) > 0 {
			switch base(before[0]) {
			case "npx", "bunx", "uv": // `uv run`
				return true
			case "npm", "pnpm", "yarn": // `pnpm vitest` uses the one installed
				if slices.ContainsFunc(before, func(x string) bool { return x == "exec" || x == "dlx" || x == "x" }) {
					return true
				}
			}
		}
		return false
	})
}

// Installer is the language of what a part of a command installs; empty if it installs nothing.
func Installer(word []string) string {
	w := append(normalize(word), "")
	switch sub := w[1]; w[0] {
	case "npm", "pnpm", "yarn":
		if slices.Contains([]string{"ci", "clean-install", "install", "i", "add"}, sub) || w[0] == "yarn" && sub == "" {
			return "node"
		}
	case "uv", "poetry", "pipenv":
		if slices.Contains([]string{"sync", "install", "add", "pip"}, sub) {
			return "python"
		}
	case "pip", "pip3": // also `python -m pip`
		if sub == "install" {
			return "python"
		}
	case "flutter", "dart":
		if sub == "pub" {
			return "dart"
		}
	}
	return ""
}

// saysNothing are the options of an installation that do not change what it leaves.
var saysNothing = []string{"--no-audit", "--no-fund", "--silent", "-s", "--quiet", "-q", "--frozen-lockfile", "--immutable", "--prefer-offline"}

// Installs are the languages whose dependencies a command puts in place itself, as in `npm ci && …`.
// whole says that, if the command ends well, they are the ones of the lockfile: it could not have
// ended well with an installation that failed, and it does not ask for others.
func Installs(argv []string, cwd string) (ls []string, whole bool) {
	text := strings.Join(argv, " ")
	whole = !strings.ContainsAny(strings.ReplaceAll(text, "&&", ""), ";|&\n")
	for _, o := range parts(argv, cwd, 0) {
		l := Installer(o.word)
		if l == "" {
			continue
		}
		if !slices.Contains(ls, l) {
			ls = append(ls, l)
		}
		w := normalize(o.word)
		rest := w[min(2, len(w)):]
		whole = whole && l == "node" && !slices.Contains(w, "add") && strings.Contains(text, strings.Join(o.word, " ")) && // and not hidden in a script
			!slices.ContainsFunc(rest, func(x string) bool { return !slices.Contains(saysNothing, x) })
	}
	return ls, whole && len(ls) > 0
}

// Inside says whether a path is in a folder, through links too.
func Inside(path, root string) bool { return inside(path, root) }

// Tools are the programs the command uses and a machine may not have (R-3), and the ones that
// install what it needs. Whatever goes through fvm asks for it and for the Flutter of the project, and
// never for the one of the PATH (0008, R-3).
func Tools(argv []string, cwd, root string, install []string) (r []string) {
	add := func(h string) {
		if h != "" && !slices.Contains(r, h) {
			r = append(r, h)
		}
	}
	for _, o := range parts(argv, cwd, 0) {
		n := base(o.word[0])
		if o.fvm != "" {
			add("fvm")
			if v := Pinned(o.fvm, root).Version; v != "" {
				add(FlutterTool(v))
			}
		}
		switch l := languageOf(o); {
		case l == "node":
			add("node")
		case l == "dart" && o.fvm != "":
		case n == "dart" || n == "flutter":
			add(n)
		case n == "python" || n == "django":
			add("python")
		case n == "go": // also inside a sh -c
			add("go")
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
	for _, h := range install {
		add(h)
	}
	return r
}

var withoutEmit = regexp.MustCompile(`"noEmit"\s*:\s*true`)

// Leaves says which folders a build or a script leaves in the project, as far as trun knows,
// relative to the root. known is false if there is something it does not recognise (R-9).
// kinds says that it only checks types, or the code: it neither reads .env nor leaves anything.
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
		case what(o, w).types:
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
		case homeDir([]string{"vue-cli-service", "build"}, w):
			stdout = cmpOr(valueOf(w, "--dest"), "dist")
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
// --junitxml, --outputFile, the coverage ones and what a check leaves (0016, R-9). A folder ends in /.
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
		for _, f := range checkLeaves(normalize(o.word)) {
			add(f)
		}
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
		case "go":
			goOptions(w, func(n, v string, args bool) {
				if n == "coverprofile" && !args {
					add(v)
				}
			})
		}
	}
	return r
}
