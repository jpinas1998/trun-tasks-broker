package perfil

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
type parte struct {
	pal     []string // desde el programa de verdad, sin envoltorios
	dir     string
	entorno string // la carpeta venv o .venv que nombra, relativa a dir
}

// partes despliega un comando: lo que hay dentro de un `sh -c` y de los scripts de npm,
// con sus pre y post. Los argumentos de `npm test -- -u` llegan al último comando.
func partes(argv []string, cwd string, prof int) (ps []parte) {
	argv, _ = sinAsignaciones(argv)
	if len(argv) == 0 || prof > 5 {
		return nil
	}
	n := desenvolver(argv)
	a := argv[min(n[len(n)-1], len(argv)-1):]
	entorno := ""
	for _, k := range n {
		if entorno == "" && k < len(argv) {
			entorno = entornoDe(argv[k])
		}
	}
	if len(a) > 1 && (a[0] == "." || a[0] == "source") {
		entorno = entornoDe(a[1])
	}
	if t, ok := textoShell(a); ok {
		return deLinea(t, cwd, prof)
	}
	dir, nombre, k := guion(a, cwd)
	linea := ""
	if k > 0 {
		linea = scriptDe(dir, nombre)
	}
	if linea == "" {
		return []parte{{a, cwd, entorno}}
	}
	extra := slices.DeleteFunc(slices.Clone(a[k+1:]), func(x string) bool { return x == "--" })
	ps = append(deLinea(scriptDe(dir, "pre"+nombre), dir, prof), deLinea(linea, dir, prof)...)
	if len(ps) > 0 && len(extra) > 0 {
		u := &ps[len(ps)-1]
		u.pal = append(slices.Clone(u.pal), extra...)
	}
	return append(ps, deLinea(scriptDe(dir, "post"+nombre), dir, prof)...)
}

// entornoDe dice qué entorno de Python nombra un programa: venv, en venv/bin/python.
func entornoDe(prog string) string {
	bin := filepath.Dir(prog)
	d := filepath.Dir(bin)
	if b := filepath.Base(d); filepath.Base(bin) != "bin" || b != "venv" && b != ".venv" {
		return ""
	}
	return d
}

func deLinea(linea, dir string, prof int) (ps []parte) {
	for _, s := range shell.Segmentos(linea) {
		if len(s.Palabras) == 2 && s.Palabras[0] == "cd" {
			if d := s.Palabras[1]; filepath.IsAbs(d) {
				dir = d
			} else {
				dir = filepath.Join(dir, d)
			}
			continue
		}
		ps = append(ps, partes(s.Palabras, dir, prof+1)...)
	}
	return ps
}

var (
	reescribe = []string{"--update-snapshots", "--updateSnapshot", "--snapshot-update", "--update-goldens", "--fix", "--write"}
	historial = []string{"--onlyChanged", "--only-changed", "--changed", "--changedSince", "--changedFilesWithAncestor", "--lastCommit", "--affected", "--picked"}
	conU      = []string{"jest", "vitest", "playwright"}
)

func option(x string) string { n, _, _ := strings.Cut(x, "="); return n }

// NoSale dice por qué un comando se queda donde se lanza; vacío si puede salir (R-8).
func NoSale(argv, vars []string, cwd, raiz string) string {
	for _, x := range slices.Concat(vars, argv) {
		if f := deFuera(x, cwd, raiz); f != "" {
			return "nombra una ruta de fuera del proyecto: " + f
		}
	}
	for _, o := range partes(argv, cwd, 0) {
		if !dentro(o.dir, raiz) {
			return "nombra una ruta de fuera del proyecto: " + o.dir
		}
		r := base(o.pal[0])
		if vigila(o.pal) || r == "vitest" && len(o.pal) > 1 && (o.pal[1] == "watch" || o.pal[1] == "dev") {
			return "se queda esperando cambios (modo watch)"
		}
		for _, x := range o.pal[1:] {
			switch n := option(x); {
			case slices.Contains(reescribe, n), (n == "-u" || n == "--update") && slices.Contains(conU, r):
				return "reescribe ficheros del proyecto (" + x + ")"
			case slices.Contains(historial, n), n == "-o" && r == "jest", x == "affected" && r == "nx":
				return "mira el historial de git (" + x + ")"
			}
			if f := deFuera(x, o.dir, raiz); f != "" {
				return "nombra una ruta de fuera del proyecto: " + f
			}
		}
	}
	return ""
}

// Rutas que son iguales en todos los equipos.
var comunes = []string{"/bin/sh", "/bin/bash", "/usr/bin/env", "/dev/null", "/dev/stdout", "/dev/stderr"}

// rutas son los trozos de una palabra que pueden ser rutas: --config=x, -I/x, a:b.
func rutas(x string) []string {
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
func deFuera(x, cwd, raiz string) string {
	for _, p := range rutas(x) {
		r := filepath.Join(cwd, p)
		switch {
		case strings.HasPrefix(p, "~/"):
			h, _ := os.UserHomeDir()
			r = filepath.Join(h, p[2:])
		case strings.HasPrefix(p, "/"):
			r = filepath.Clean(p)
			primera, _, _ := strings.Cut(r[1:], "/")
			if _, err := os.Stat("/" + primera); err != nil || primera == "" || slices.Contains(comunes, r) {
				continue
			}
		}
		if !dentro(r, raiz) || porEnlace(r, raiz) {
			return p
		}
	}
	return ""
}

// porEnlace: está en el proyecto, pero es un enlace a otro sitio, que allí no existiría.
// Los programas de las dependencias también lo son, y allí se instalan.
func porEnlace(ruta, raiz string) bool {
	if s := "/" + strings.TrimPrefix(ruta, raiz) + "/"; strings.Contains(s, "/.venv/") || strings.Contains(s, "/venv/") || strings.Contains(s, "/node_modules/") {
		return false
	}
	r, err := filepath.EvalSymlinks(ruta)
	return err == nil && r != raiz && !strings.HasPrefix(r, raiz+"/")
}

// Alias son las otras formas de nombrar carpetas del proyecto que usa el comando, como un
// enlace o /tmp en un Mac, con la ruta de verdad de cada una.
func Alias(argv, vars []string, cwd, raiz string) map[string]string {
	r := map[string]string{}
	ve := func(x string) {
		for _, p := range rutas(x) {
			if !strings.HasPrefix(p, "/") || p == raiz || strings.HasPrefix(p, raiz+"/") {
				continue
			}
			alias, real := "", ""
			for d := filepath.Clean(p); d != "/"; d = filepath.Dir(d) {
				if v, err := filepath.EvalSymlinks(d); err == nil && (v == raiz || strings.HasPrefix(v, raiz+"/")) {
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
	for _, o := range partes(argv, cwd, 0) {
		for _, x := range o.pal {
			ve(x)
		}
	}
	return r
}

func dentro(ruta, raiz string) bool {
	if ruta == raiz || strings.HasPrefix(ruta, raiz+"/") {
		return true
	}
	// En un Mac /tmp es un enlace a /private/tmp: las dos formas son la misma carpeta.
	d := ruta
	for d != "/" {
		if r, err := filepath.EvalSymlinks(d); err == nil {
			r = filepath.Join(r, strings.TrimPrefix(ruta, d))
			return r == raiz || strings.HasPrefix(r, raiz+"/")
		}
		d = filepath.Dir(d)
	}
	return false
}

// Exige dice qué sistema necesita el comando, si solo puede ser uno (R-3).
func Exige(argv []string, cwd string) (r []string) {
	for _, o := range partes(argv, cwd, 0) {
		w := normalizar(o.pal)
		if w[0] == "xcodebuild" || w[0] == "xcrun" || w[0] == "flutter" && len(w) > 2 && w[1] == "build" && slices.Contains([]string{"ios", "ipa", "macos", "ios-framework"}, w[2]) {
			r = append(r, "macos")
		}
	}
	return r
}

// Lockfiles que trun reconoce, con lo que hace falta para instalar y su orden (R-14).
var lockfiles = []struct {
	fichero, herramienta string
	instalar             []string
	para                 string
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
type Dependencia struct {
	Dir         string   `json:"dir"` // dentro del proyecto
	Lockfiles   []string `json:"lockfiles"`
	Instalar    []string `json:"instalar"`
	Herramienta string   `json:"herramienta,omitempty"`
}

var lenguajes = map[string]string{"pytest": "python", "python": "python", "django": "python", "flutter": "dart", "dart": "dart",
	"vitest": "node", "jest": "node", "playwright": "node", "tsc": "node", "vue-tsc": "node", "next": "node", "vite": "node", "node": "node",
	"npm": "node", "pnpm": "node", "yarn": "node", "npx": "node", "tsx": "node", "ts-node": "node", "eslint": "node", "turbo": "node", "nx": "node"}

// Dependencias busca los lockfiles que le tocan al comando, desde su carpeta hacia arriba.
// Si no hay ninguno, vale la lista de dependencias del propio proyecto.
func Dependencias(argv []string, cwd, raiz string) (ds []Dependencia) {
	vistos := map[string]bool{}
	ps := partes(argv, cwd, 0)
	entorno := entornoDelProyecto(ps, raiz)
	for _, o := range ps {
		l, dir := lenguajes[base(o.pal[0])], o.dir
		if l == "python" && entorno != "" {
			dir = filepath.Dir(entorno) // con backend/venv/bin/python, sus requisitos están en backend
		}
		if l == "" || vistos[l] {
			continue
		}
		vistos[l] = true
		if d := subir(dir, raiz, func(dir string) *Dependencia { return conLockfile(l, dir) }); d != nil {
			ds = append(ds, *d)
		} else if d := subir(dir, raiz, func(dir string) *Dependencia { return sinLockfile(l, dir, entorno) }); d != nil {
			ds = append(ds, *d)
		}
		if n := len(ds); n > 0 && l == "dart" && base(o.pal[0]) == "dart" {
			ds[n-1].Instalar, ds[n-1].Herramienta = []string{"dart", "pub", "get"}, "dart"
		}
	}
	return ds
}

// entornoDelProyecto es el entorno de Python que nombra el comando, si está en el proyecto:
// allí se crea con ese nombre, o el comando no lo encontraría (R-14).
func entornoDelProyecto(ps []parte, raiz string) string {
	for _, o := range ps {
		e := o.entorno
		if e != "" && !filepath.IsAbs(e) {
			e = filepath.Join(o.dir, e)
		}
		if e != "" && dentro(filepath.Dir(e), raiz) {
			return e
		}
	}
	return ""
}

func subir(dir, raiz string, mira func(string) *Dependencia) *Dependencia {
	for d := dir; dentro(d, raiz); d = filepath.Dir(d) {
		if x := mira(d); x != nil {
			rel, _ := filepath.Rel(raiz, d)
			x.Dir = filepath.ToSlash(rel)
			return x
		}
		if d == raiz {
			break
		}
	}
	return nil
}

func esta(dir, f string) bool { _, err := os.Stat(filepath.Join(dir, f)); return err == nil }

func conLockfile(l, dir string) *Dependencia {
	for _, k := range lockfiles {
		if k.para == l && esta(dir, k.fichero) {
			x := &Dependencia{Lockfiles: []string{k.fichero}, Instalar: k.instalar, Herramienta: k.herramienta}
			if k.fichero == "yarn.lock" && esta(dir, ".yarnrc.yml") { // las versiones nuevas cambian la opción
				x.Instalar = []string{"yarn", "install", "--immutable"}
			}
			if k.herramienta == "npm" {
				x.Instalar = conSuNpm(dir, k.instalar)
			}
			return x
		}
	}
	return nil
}

// Solo una versión exacta: lo que ponga el proyecto acaba en una orden.
var versionExacta = regexp.MustCompile(`^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?$`)

// conSuNpm instala con la versión de npm que fija el proyecto. Con otra, un proyecto con
// `engine-strict` no se instala (R-14).
func conSuNpm(dir string, orden []string) []string {
	var p struct {
		Gestor  string          `json:"packageManager"`
		Motores json.RawMessage `json:"engines"` // hay quien no pone un objeto
	}
	b, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil || json.Unmarshal(b, &p) != nil {
		return orden
	}
	v, es := strings.CutPrefix(p.Gestor, "npm@")
	if v, _, _ = strings.Cut(v, "+"); !es { // detrás del + va su huella
		var m struct {
			Npm string `json:"npm"`
		}
		_ = json.Unmarshal(p.Motores, &m)
		v = m.Npm
	}
	if !versionExacta.MatchString(v) {
		return orden
	}
	return append([]string{"npm", "exec", "--yes", "--", "npm@" + v}, orden[1:]...)
}

func sinLockfile(l, dir, entorno string) *Dependencia {
	switch {
	case l == "node" && esta(dir, "package.json"):
		return &Dependencia{Lockfiles: []string{"package.json"}, Instalar: conSuNpm(dir, []string{"npm", "install", "--no-package-lock", "--no-audit", "--no-fund"}), Herramienta: "npm"}
	case l == "dart" && esta(dir, "pubspec.yaml"):
		return &Dependencia{Lockfiles: []string{"pubspec.yaml"}, Instalar: []string{"flutter", "pub", "get"}, Herramienta: "flutter"}
	case l == "python":
		rs, _ := filepath.Glob(filepath.Join(literalGlob(dir), "requirements*.txt"))
		if len(rs) == 0 {
			return nil
		}
		x := &Dependencia{Herramienta: "python"}
		venv := ".venv"
		if rel, err := filepath.Rel(dir, entorno); err == nil && filepath.IsLocal(rel) {
			venv = shell.Citar(filepath.ToSlash(rel))
		}
		linea := "python3 -m venv " + venv + " && " + venv + "/bin/python -m pip install -q --disable-pip-version-check"
		for _, r := range rs {
			x.Lockfiles = append(x.Lockfiles, filepath.Base(r))
			linea += " -r " + shell.Citar(filepath.Base(r))
		}
		x.Instalar = []string{"/bin/sh", "-c", linea}
		return x
	}
	return nil
}

func literalGlob(n string) string {
	return strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`).Replace(n)
}

// Herramientas son los programas que usa el comando y que un equipo puede no tener (R-3).
func Tools(argv []string, cwd string, ds []Dependencia) (r []string) {
	pon := func(h string) {
		if h != "" && !slices.Contains(r, h) {
			r = append(r, h)
		}
	}
	for _, o := range partes(argv, cwd, 0) {
		n := base(o.pal[0])
		switch l := lenguajes[n]; {
		case l == "node":
			pon("node")
		case n == "dart" || n == "flutter":
			pon(n)
		case n == "python" || n == "django":
			pon("python")
		}
	}
	a, _ := sinAsignaciones(argv)
	for _, k := range desenvolver(a) {
		if k < len(a) {
			switch n := base(a[k]); n {
			case "npm", "pnpm", "yarn", "uv", "poetry", "pipenv", "python", "go", "docker", "cargo", "make":
				pon(n)
			}
		}
	}
	for _, d := range ds {
		pon(d.Herramienta)
	}
	return r
}

var sinEmitir = regexp.MustCompile(`"noEmit"\s*:\s*true`)

// Deja dice qué carpetas deja un build o un script en el proyecto, según lo que trun
// conoce, relativas a la raíz. sabe es falso si hay algo que no reconoce (R-9). tipos
// indica que solo comprueba tipos: no lee .env ni deja nada.
func Deja(argv []string, cwd, raiz string) (salidas []string, sabe, tipos bool) {
	ps := partes(argv, cwd, 0)
	if len(ps) == 0 {
		return nil, false, false
	}
	tipos = true
	var borra []string
	for _, o := range ps {
		w := normalizar(o.pal)
		sal := ""
		switch {
		case w[0] == "echo" || w[0] == "true":
			continue
		case w[0] == "rm" || w[0] == "rimraf":
			for _, x := range w[1:] {
				if !strings.HasPrefix(x, "-") {
					borra = append(borra, filepath.Join(o.dir, x))
				}
			}
			continue
		case (w[0] == "tsc" || w[0] == "vue-tsc") && !slices.Contains(w, "-b") && !slices.Contains(w, "--build") && noEmite(w, o.dir):
			continue
		case casa([]string{"next", "build"}, w):
			sal = ".next"
			for _, x := range w[2:] {
				if !strings.HasPrefix(x, "-") { // next build apps/web
					sal = path.Join(x, ".next")
				}
			}
		case casa([]string{"vite", "build"}, w):
			sal = cmpOr(valorDe(w, "--outDir"), "dist")
		default:
			return nil, false, false
		}
		tipos = false
		rel, err := filepath.Rel(raiz, filepath.Join(o.dir, sal))
		if err != nil || !filepath.IsLocal(rel) {
			return nil, false, false
		}
		salidas = append(salidas, filepath.ToSlash(rel))
	}
	// Lo que borra tiene que ser lo que el build vuelve a hacer: aquí no se borra nada más.
	for _, x := range borra {
		rel, err := filepath.Rel(raiz, x)
		if rel = filepath.ToSlash(rel) + "/"; err != nil || !slices.ContainsFunc(salidas, func(s string) bool { return strings.HasPrefix(rel, s+"/") }) {
			return nil, false, false
		}
	}
	return salidas, true, tipos
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func noEmite(w []string, dir string) bool {
	for i, x := range w {
		if x == "--noEmit" && (i+1 == len(w) || w[i+1] != "false") || x == "--noEmit=true" {
			return true
		}
	}
	p := cmpOr(cmpOr(valorDe(w, "-p"), valorDe(w, "--project")), ".")
	f := filepath.Join(dir, p)
	if st, err := os.Stat(f); err == nil && st.IsDir() {
		f = filepath.Join(f, "tsconfig.json")
	}
	b, err := os.ReadFile(f)
	return err == nil && sinEmitir.Match(b)
}

// valorDe lee --x=valor o --x valor.
func valorDe(w []string, n string) string {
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
func Informes(argv []string, cwd, raiz string) (r []string) {
	for _, o := range partes(argv, cwd, 0) {
		pon := func(f string) {
			if f == "" {
				return
			}
			barra := strings.HasSuffix(f, "/")
			if !filepath.IsAbs(f) {
				f = filepath.Join(o.dir, f)
			}
			rel, err := filepath.Rel(raiz, f)
			if err != nil || !filepath.IsLocal(rel) || rel == "." {
				return
			}
			if rel = filepath.ToSlash(rel); barra {
				rel += "/"
			}
			if !slices.Contains(r, rel) {
				r = append(r, rel)
			}
		}
		w := o.pal[1:]
		switch base(o.pal[0]) {
		case "pytest":
			pon(cmpOr(valorDe(w, "--junitxml"), valorDe(w, "--junit-xml")))
			for i, x := range w {
				v, ok := strings.CutPrefix(x, "--cov-report=")
				if !ok && x == "--cov-report" && i+1 < len(w) {
					v, ok = w[i+1], true
				}
				tipo, ruta, _ := strings.Cut(v, ":")
				if d := map[string]string{"xml": "coverage.xml", "json": "coverage.json", "lcov": "coverage.lcov", "html": "htmlcov/"}[tipo]; ok && d != "" {
					if tipo == "html" && ruta != "" {
						ruta = strings.TrimSuffix(ruta, "/") + "/"
					}
					pon(cmpOr(ruta, d))
				}
				if option(x) == "--cov" {
					pon(".coverage")
				}
			}
		case "vitest", "jest", "playwright":
			for i, x := range w {
				n := option(x)
				if n == "--outputFile" || strings.HasPrefix(n, "--outputFile.") {
					if _, v, ok := strings.Cut(x, "="); ok {
						pon(v)
					} else if i+1 < len(w) {
						pon(w[i+1])
					}
				}
				if n == "--coverage" && !strings.HasSuffix(x, "=false") || strings.HasPrefix(n, "--coverage.") {
					d := cmpOr(cmpOr(valorDe(w, "--coverageDirectory"), valorDe(w, "--coverage.reportsDirectory")), "coverage")
					pon(strings.TrimSuffix(d, "/") + "/")
				}
			}
		case "flutter", "dart":
			if slices.Contains(w, "--coverage") {
				pon(cmpOr(valorDe(w, "--coverage-path"), "coverage/lcov.info"))
			}
		}
	}
	return r
}
