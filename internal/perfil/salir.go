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

// Este fichero decide qué puede salir a otro equipo mirando solo el comando (0003, R-8,
// R-9 y R-18). Lo que hay que mirar en el disco o en git lo hace el cliente.

// parte es un comando de los que se van a ejecutar, con su carpeta.
type part struct {
	word    []string // desde el programa de verdad, sin envoltorios
	dir     string
	environ string // la carpeta venv o .venv que nombra, relativa a dir
}

// partes despliega un comando: lo que hay dentro de un `sh -c` y de los scripts de npm,
// con sus pre y post. Los argumentos de `npm test -- -u` llegan al último comando.
func parts(argv []string, cwd string, prof int) (ps []part) {
	argv, _ = withoutAssignments(argv)
	if len(argv) == 0 || prof > 5 {
		return nil
	}
	n := unwrap(argv)
	a := argv[min(n[len(n)-1], len(argv)-1):]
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
		return []part{{a, cwd, environ}}
	}
	extra := slices.DeleteFunc(slices.Clone(a[k+1:]), func(x string) bool { return x == "--" })
	ps = append(ofLine(scriptOf(dir, "pre"+name), dir, prof), ofLine(line, dir, prof)...)
	if len(ps) > 0 && len(extra) > 0 {
		u := &ps[len(ps)-1]
		u.word = append(slices.Clone(u.word), extra...)
	}
	return append(ps, ofLine(scriptOf(dir, "post"+name), dir, prof)...)
}

// entornoDe dice qué entorno de Python nombra un programa: venv, en venv/bin/python.
func environOf(prog string) string {
	bin := filepath.Dir(prog)
	d := filepath.Dir(bin)
	if b := filepath.Base(d); filepath.Base(bin) != "bin" || b != "venv" && b != ".venv" {
		return ""
	}
	return d
}

func ofLine(line, dir string, prof int) (ps []part) {
	for _, s := range shell.Segments(line) {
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

// NoSale dice por qué un comando se queda donde se lanza; vacío si puede salir (R-8).
func StaysHere(argv, vars []string, cwd, root string) string {
	for _, x := range slices.Concat(vars, argv) {
		if f := fromOutside(x, cwd, root); f != "" {
			return "nombra una ruta de fuera del proyecto: " + f
		}
	}
	for _, o := range parts(argv, cwd, 0) {
		if !inside(o.dir, root) {
			return "nombra una ruta de fuera del proyecto: " + o.dir
		}
		r := base(o.word[0])
		if watches(o.word) || r == "vitest" && len(o.word) > 1 && (o.word[1] == "watch" || o.word[1] == "dev") {
			return "se queda esperando cambios (modo watch)"
		}
		for _, x := range o.word[1:] {
			switch n := option(x); {
			case slices.Contains(rewrites, n), (n == "-u" || n == "--update") && slices.Contains(withU, r):
				return "reescribe ficheros del proyecto (" + x + ")"
			case slices.Contains(history, n), n == "-o" && r == "jest", x == "affected" && r == "nx":
				return "mira el historial de git (" + x + ")"
			}
			if f := fromOutside(x, o.dir, root); f != "" {
				return "nombra una ruta de fuera del proyecto: " + f
			}
		}
	}
	return ""
}

// Rutas que son iguales en todos los equipos.
var shared = []string{"/bin/sh", "/bin/bash", "/usr/bin/env", "/dev/null", "/dev/stdout", "/dev/stderr"}

// rutas son los trozos de una palabra que pueden ser rutas: --config=x, -I/x, a:b.
func paths(x string) []string {
	_, v, present := strings.Cut(x, "=")
	if !present {
		if v = x; len(x) > 2 && x[0] == '-' && x[1] != '-' && (x[2] == '/' || x[2] == '.') {
			v = x[2:]
		}
	}
	return strings.FieldsFunc(v, func(r rune) bool { return r == ':' || r == ',' })
}

// deFuera busca en una palabra una ruta que sale del proyecto, escrita entera, con «..» o
// por un enlace. Un texto que empieza por una barra, como el nombre de un test, no es una
// ruta si su primera carpeta no existe.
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

// porEnlace: está en el proyecto, pero es un enlace a otro sitio, que allí no existiría.
// Los programas de las dependencias también lo son, y allí se instalan.
func perConn(path, root string) bool {
	if s := "/" + strings.TrimPrefix(path, root) + "/"; strings.Contains(s, "/.venv/") || strings.Contains(s, "/venv/") || strings.Contains(s, "/node_modules/") {
		return false
	}
	r, err := filepath.EvalSymlinks(path)
	return err == nil && r != root && !strings.HasPrefix(r, root+"/")
}

// Alias son las otras formas de nombrar carpetas del proyecto que usa el comando, como un
// enlace o /tmp en un Mac, con la ruta de verdad de cada una.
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
	// En un Mac /tmp es un enlace a /private/tmp: las dos formas son la misma carpeta.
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

// Exige dice qué sistema necesita el comando, si solo puede ser uno (R-3).
func Needs(argv []string, cwd string) (r []string) {
	for _, o := range parts(argv, cwd, 0) {
		w := normalize(o.word)
		if w[0] == "xcodebuild" || w[0] == "xcrun" || w[0] == "flutter" && len(w) > 2 && w[1] == "build" && slices.Contains([]string{"ios", "ipa", "macos", "ios-framework"}, w[2]) {
			r = append(r, "macos")
		}
	}
	return r
}

// Lockfiles que trun reconoce, con lo que hace falta para instalar y su orden (R-14).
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

// Dependencia es una instalación que hace falta antes de correr.
type Dependency struct {
	Dir       string   `json:"dir"` // dentro del proyecto
	Lockfiles []string `json:"lockfiles"`
	Install   []string `json:"instalar"`
	ToolName  string   `json:"herramienta,omitempty"`
}

var languages = map[string]string{"pytest": "python", "python": "python", "django": "python", "flutter": "dart", "dart": "dart",
	"vitest": "node", "jest": "node", "playwright": "node", "tsc": "node", "vue-tsc": "node", "next": "node", "vite": "node", "node": "node",
	"npm": "node", "pnpm": "node", "yarn": "node", "npx": "node", "tsx": "node", "ts-node": "node", "eslint": "node", "turbo": "node", "nx": "node"}

// Dependencias busca los lockfiles que le tocan al comando, desde su carpeta hacia arriba.
// Si no hay ninguno, vale la lista de dependencias del propio proyecto.
func Dependencies(argv []string, cwd, root string) (ds []Dependency) {
	seenList := map[string]bool{}
	ps := parts(argv, cwd, 0)
	environ := projectEnviron(ps, root)
	for _, o := range ps {
		l, dir := languages[base(o.word[0])], o.dir
		if l == "python" && environ != "" {
			dir = filepath.Dir(environ) // con backend/venv/bin/python, sus requisitos están en backend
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

// entornoDelProyecto es el entorno de Python que nombra el comando, si está en el proyecto:
// allí se crea con ese nombre, o el comando no lo encontraría (R-14).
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
			if k.file == "yarn.lock" && this(dir, ".yarnrc.yml") { // las versiones nuevas cambian la opción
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

// Solo una versión exacta: lo que ponga el proyecto acaba en una orden.
var exactVersion = regexp.MustCompile(`^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?$`)

// conSuNpm instala con la versión de npm que fija el proyecto. Con otra, un proyecto con
// `engine-strict` no se instala (R-14).
func withItsNpm(dir string, order []string) []string {
	var p struct {
		Manager string          `json:"packageManager"`
		Engines json.RawMessage `json:"engines"` // hay quien no pone un objeto
	}
	b, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil || json.Unmarshal(b, &p) != nil {
		return order
	}
	v, es := strings.CutPrefix(p.Manager, "npm@")
	if v, _, _ = strings.Cut(v, "+"); !es { // detrás del + va su huella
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

// Herramientas son los programas que usa el comando y que un equipo puede no tener (R-3).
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

// Deja dice qué carpetas deja un build o un script en el proyecto, según lo que trun
// conoce, relativas a la raíz. sabe es falso si hay algo que no reconoce (R-9). tipos
// indica que solo comprueba tipos: no lee .env ni deja nada.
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
	// Lo que borra tiene que ser lo que el build vuelve a hacer: aquí no se borra nada más.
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

// valorDe lee --x=valor o --x valor.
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

// Informes son los ficheros que el propio comando pide que se escriban (R-18), relativos
// a la raíz: --junitxml, --outputFile y los de cobertura. Una carpeta acaba en /.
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
