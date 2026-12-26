// Package perfil reconoce qué tipo de trabajo es un comando (RF-29 a RF-32) y
// ajusta sus workers a los núcleos concedidos (RF-26 a RF-28).
package perfil

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"trun/internal/config"
	"trun/internal/shell"
)

const (
	Test        = "test"
	Build       = "build"
	Script      = "script"
	Interactivo = "interactivo"
)

// Regla es un perfil ya combinado: base + global + repo.
type Regla struct {
	Nombre      string
	Patrones    []string // propios del usuario
	base        []string
	Nucleos     int
	Remoto      bool
	Requiere    []string
	VueltaLocal string
	Salidas     []string // lo que deja en el proyecto; nil si no lo dice
	Repetir     bool     // un script que se puede lanzar dos veces
}

// Clase es el resultado de clasificar un comando.
type Clase struct {
	Regla
	Pesado  bool   // coincide con un perfil test, build, script o propio
	Runner  string // pytest, vitest, jest, playwright, flutter, dart… o el binario
	idx     int    // posición del runner en argv
	enNPM   int    // posición tras la que se añaden flags en `npm test`; 0 si no aplica
	gestor  string // npm, pnpm o yarn cuando el runner sale de package.json
	propios bool   // el script de package.json ya fija sus workers
}

var orden = []string{Interactivo, Test, Build, Script}

func reglasBase() map[string]*Regla {
	return map[string]*Regla{
		Interactivo: {Nombre: Interactivo, VueltaLocal: "permitir", base: []string{
			"next dev", "vite", "vite dev", "vite serve", "vite preview", "vitest watch", "vitest dev",
			"flutter run", "flutter attach", "flutter emulators", "xcrun simctl", "emulator",
			"npm start*", "npm run start*", "npm run dev*", "npm run *watch*",
			"pnpm start*", "pnpm dev*", "pnpm run start*", "pnpm run dev*", "pnpm run *watch*",
			"yarn start*", "yarn dev*", "yarn run start*", "yarn run dev*", "yarn run *watch*"}},
		Test: {Nombre: Test, Nucleos: 2, Remoto: true, VueltaLocal: "permitir", base: []string{
			"pytest", "py.test", "vitest", "jest", "playwright test", "flutter test", "dart test", "manage.py test",
			"npm test*", "npm t", "npm run test*", "pnpm test*", "pnpm t", "pnpm run test*", "yarn test*", "yarn run test*"}},
		Build: {Nombre: Build, Nucleos: 4, Remoto: true, VueltaLocal: "permitir", base: []string{
			"next build", "tsc", "vue-tsc", "vite build", "flutter build",
			"npm run build*", "pnpm build*", "pnpm run build*", "yarn build*", "yarn run build*"}},
		Script: {Nombre: Script, Nucleos: 4, Remoto: true, VueltaLocal: "permitir"},
	}
}

// Reglas combina los perfiles base con los globales y los del repo.
func Reglas(g config.Global, p *config.Proyecto) []Regla {
	m := reglasBase()
	nombres := slices.Clone(orden)
	aplicar := func(ps map[string]config.Perfil) {
		var nuevos []string
		for n, c := range ps {
			r := m[n]
			if r == nil {
				r = &Regla{Nombre: n, Nucleos: 4, Remoto: true, VueltaLocal: "permitir"}
				m[n] = r
				nuevos = append(nuevos, n)
			}
			r.Patrones = append(slices.Clone(c.Patrones), r.Patrones...)
			if c.Nucleos != nil {
				r.Nucleos = *c.Nucleos
			}
			if c.Remoto != nil && n != Interactivo { // el interactivo nunca va a remoto
				r.Remoto = *c.Remoto
			}
			if c.Requiere != nil {
				r.Requiere = c.Requiere
			}
			if c.VueltaLocal != "" {
				r.VueltaLocal = c.VueltaLocal
			}
			if c.Salidas != nil {
				r.Salidas = c.Salidas
			}
			if c.Repetir != nil {
				r.Repetir = *c.Repetir
			}
		}
		slices.Sort(nuevos)
		nombres = append(nombres, nuevos...)
	}
	aplicar(g.Perfiles)
	if p != nil {
		aplicar(p.Perfiles)
	}
	rs := make([]Regla, 0, len(nombres))
	for _, n := range nombres {
		rs = append(rs, *m[n])
	}
	return rs
}

func Buscar(rs []Regla, nombre string) (Regla, bool) {
	for _, r := range rs {
		if r.Nombre == nombre {
			return r, true
		}
	}
	return Regla{}, false
}

// Clasificar reconoce el comando. Si no coincide con ningún perfil devuelve
// `script` con Pesado=false: quien escribe `trun algo` ya ha decidido que pesa,
// pero el hook no debe bloquearlo.
func Clasificar(rs []Regla, argv []string, cwd string) Clase {
	argv, quitadas := sinAsignaciones(argv)
	c := clasificar(rs, argv, cwd, 0)
	c.idx += quitadas
	if c.enNPM > 0 {
		c.enNPM += quitadas
	}
	return c
}

func clasificar(rs []Regla, argv []string, cwd string, prof int) Clase {
	script, _ := Buscar(rs, Script)
	c := Clase{Regla: script}
	if len(argv) == 0 {
		return c
	}
	niveles := desenvolver(argv)
	ult := niveles[len(niveles)-1]
	c.idx = ult
	if ult >= len(argv) {
		c.idx = 0
		c.Runner = base(argv[0])
		return c
	}
	interno := argv[ult:]
	c.Runner = base(interno[0])

	// sh -c "…": el trabajo está dentro del texto.
	if t, ok := textoShell(interno); ok && prof < 3 {
		mejor := c
		for _, s := range shell.Segmentos(t) {
			ps, _ := sinAsignaciones(s.Palabras)
			d := clasificar(rs, ps, cwd, prof+1)
			if d.Pesado {
				d.idx, d.enNPM = -1, 0
				return d
			}
			if d.Nombre == Interactivo {
				mejor = d
				mejor.idx, mejor.enNPM = -1, 0
			}
		}
		return mejor
	}

	c.resolverNPM(interno, ult, cwd)
	if soloInforma(interno) {
		return c
	}
	coincide := func(pats []string) bool {
		for _, n := range niveles {
			if n < len(argv) {
				w := normalizar(argv[n:])
				for _, p := range pats {
					if casa(strings.Fields(p), w) {
						return true
					}
				}
			}
		}
		return false
	}
	// Los patrones del usuario mandan sobre los base; dentro de cada nivel, el
	// interactivo se mira primero para no encolar servidores ni modos watch.
	for _, r := range rs {
		if coincide(r.Patrones) {
			c.Regla, c.Pesado = r, r.Nombre != Interactivo
			return c
		}
	}
	for _, r := range rs {
		if r.Nombre == Interactivo {
			if vigila(interno) || coincide(r.base) && !casa([]string{"vite", "build"}, normalizar(interno)) {
				c.Regla = r
				return c
			}
			continue
		}
		if coincide(r.base) {
			c.Regla, c.Pesado = r, true
			return c
		}
	}
	return c
}

func base(s string) string {
	b := filepath.Base(s)
	if resto, ok := strings.CutPrefix(b, "python"); ok && strings.Trim(resto, "0123456789.") == "" {
		return "python"
	}
	switch b {
	case "py.test":
		return "pytest"
	case "manage.py", "django-admin":
		return "django"
	}
	return b
}

func esAsignacion(s string) bool {
	n, _, ok := strings.Cut(s, "=")
	if !ok || n == "" || n[0] >= '0' && n[0] <= '9' {
		return false
	}
	return strings.IndexFunc(n, func(r rune) bool {
		return !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9')
	}) < 0
}

func sinAsignaciones(argv []string) ([]string, int) {
	n := 0
	for n < len(argv) && esAsignacion(argv[n]) {
		n++
	}
	return argv[n:], n
}

// Asignaciones separa los VAR=valor iniciales del comando.
func Asignaciones(argv []string) (vars, cmd []string) {
	cmd, n := sinAsignaciones(argv)
	return argv[:n], cmd
}

// saltarOpciones avanza por las opciones de un envoltorio. conValor lista las
// que llevan su valor en la palabra siguiente.
func saltarOpciones(a []string, i int, conValor ...string) int {
	for i < len(a) && strings.HasPrefix(a[i], "-") {
		if a[i] == "--" {
			return i + 1
		}
		if slices.Contains(conValor, a[i]) {
			i++
		}
		i++
	}
	return i
}

var valorNPM = []string{"--prefix", "-C", "--dir", "--cwd", "--filter", "-F", "--workspace", "-w", "--loglevel"}

// Envoltorios da las posiciones de argv donde empieza un comando: la primera y lo que va
// detrás de `env`, `timeout` y similares.
func Envoltorios(argv []string) []int { return desenvolver(argv) }

// desenvolver devuelve las posiciones de argv donde empieza un comando, desde
// el envoltorio más externo hasta el runner real (RF-29).
func desenvolver(a []string) []int {
	niveles := []int{0}
	i := 0
	for i < len(a) {
		j := i
		switch base(a[i]) {
		case "env":
			for j = i + 1; j < len(a); {
				if k := saltarOpciones(a, j, "-u", "--unset", "-C", "--chdir"); k != j {
					j = k
				} else if esAsignacion(a[j]) {
					j++
				} else {
					break
				}
			}
		case "cross-env", "cross-env-shell":
			for j = i + 1; j < len(a) && esAsignacion(a[j]); j++ {
			}
		case "time":
			j = saltarOpciones(a, i+1, "-f", "-o")
		case "nice":
			j = saltarOpciones(a, i+1, "-n", "--adjustment")
		case "timeout", "gtimeout":
			j = saltarOpciones(a, i+1, "-s", "--signal", "-k", "--kill-after") + 1
		case "npx", "bunx":
			j = saltarOpciones(a, i+1, "-p", "--package")
		case "npm", "pnpm", "yarn":
			k := saltarOpciones(a, i+1, valorNPM...)
			if k < len(a) && (a[k] == "exec" || a[k] == "dlx" || a[k] == "x") {
				j = saltarOpciones(a, k+1, "-p", "--package", "-c")
			} else if k < len(a) && base(a[i]) != "npm" && slices.Contains(binarios, a[k]) {
				j = k // `pnpm jest`, `yarn vitest`
			}
		case "uv", "poetry", "pipenv":
			k := saltarOpciones(a, i+1, "--directory", "--project", "-C", "-P")
			if k < len(a) && a[k] == "run" {
				j = saltarOpciones(a, k+1, "--with", "--with-requirements", "--with-editable", "--python", "-p", "--extra",
					"--group", "--only-group", "--no-group", "--package", "--project", "--directory", "--env-file", "--index")
				if m := slices.Index(a[k+1:j], "-m"); m >= 0 { // uv run -m pytest
					j = k + 1 + m + 1
				}
			}
		case "python":
			k := i + 1
			for ; k < len(a) && strings.HasPrefix(a[k], "-") && a[k] != "-m" && a[k] != "-c"; k++ {
				if a[k] == "-X" || a[k] == "-W" {
					k++
				}
			}
			if k < len(a) && a[k] == "-m" {
				j = k + 1
			} else if k < len(a) && base(a[k]) == "django" { // python manage.py test
				j = k
			}
		}
		if j <= i {
			break
		}
		i = j
		niveles = append(niveles, i)
	}
	return niveles
}

var binarios = []string{"jest", "vitest", "playwright", "tsc", "vue-tsc", "next", "vite"}

func textoShell(a []string) (string, bool) {
	if !slices.Contains([]string{"sh", "bash", "zsh", "dash"}, base(a[0])) {
		return "", false
	}
	for i := 1; i+1 < len(a) && strings.HasPrefix(a[i], "-"); i++ {
		if !strings.HasPrefix(a[i], "--") && strings.HasSuffix(a[i], "c") {
			return a[i+1], true
		}
	}
	return "", false
}

// normalizar deja las palabras listas para comparar con un patrón: nombre base
// del ejecutable y, en los gestores de paquetes y Flutter, sin las opciones que
// van antes del subcomando.
func normalizar(a []string) []string {
	w := append([]string{base(a[0])}, a[1:]...)
	switch w[0] {
	case "npm", "pnpm", "yarn":
		k := saltarOpciones(w, 1, valorNPM...)
		w = append(w[:1], w[k:]...)
		if len(w) > 2 && (w[1] == "run" || w[1] == "run-script") {
			w[1] = "run"
			k = saltarOpciones(w, 2, valorNPM...)
			w = append(w[:2], w[k:]...)
		}
	case "flutter", "dart":
		k := saltarOpciones(w, 1, "-d", "--device-id")
		w = append(w[:1], w[k:]...)
	}
	return w
}

func casa(patron, w []string) bool {
	if len(patron) == 0 {
		return false
	}
	if len(patron) > 1 && patron[len(patron)-1] == "*" { // `ffmpeg *`: cualquier argumento
		patron = patron[:len(patron)-1]
	}
	if len(w) < len(patron) {
		return false
	}
	for i, p := range patron {
		v := w[i]
		if i == 0 && !strings.Contains(p, "/") {
			p, v = base(p), base(v)
		}
		if !glob(p, v) {
			return false
		}
	}
	return true
}

// glob compara con `*` como comodín de cualquier texto, barras incluidas.
func glob(p, s string) bool {
	partes := strings.Split(p, "*")
	if len(partes) == 1 {
		return p == s
	}
	if !strings.HasPrefix(s, partes[0]) {
		return false
	}
	s = s[len(partes[0]):]
	for _, m := range partes[1 : len(partes)-1] {
		i := strings.Index(s, m)
		if i < 0 {
			return false
		}
		s = s[i+len(m):]
	}
	return strings.HasSuffix(s, partes[len(partes)-1])
}

func antesDeGuiones(a []string) []string {
	if i := slices.Index(a, "--"); i >= 0 {
		return a[:i]
	}
	return a
}

func vigila(a []string) bool {
	tsc := base(a[0]) == "tsc" || base(a[0]) == "vue-tsc"
	for _, x := range antesDeGuiones(a)[1:] {
		switch x {
		case "--watch", "--watchAll", "--watch=true", "--watchAll=true":
			return true
		case "-w":
			if tsc {
				return true
			}
		}
	}
	return false
}

// soloInforma: `pytest --version` o `tsc --help` no pesan nada.
func soloInforma(a []string) bool {
	for _, x := range antesDeGuiones(a)[1:] {
		if x == "--version" || x == "--help" || x == "-h" {
			return true
		}
	}
	return false
}

// guion dice qué script de package.json lanza un comando de npm, pnpm o yarn, y desde
// qué carpeta. k es la posición de su nombre; 0 si no lanza ninguno.
func guion(a []string, cwd string) (dir, nombre string, k int) {
	if g := base(a[0]); g != "npm" && g != "pnpm" && g != "yarn" {
		return cwd, "", 0
	}
	k = saltarOpciones(a, 1, valorNPM...)
	dir = cwd
	for i := 1; i+1 < k; i++ {
		if slices.Contains([]string{"--prefix", "-C", "--dir", "--cwd"}, a[i]) {
			dir = a[i+1]
			if !filepath.IsAbs(dir) {
				dir = filepath.Join(cwd, dir)
			}
		}
	}
	if k < len(a) && (a[k] == "run" || a[k] == "run-script") {
		k = saltarOpciones(a, k+1, valorNPM...)
	}
	if k >= len(a) {
		return dir, "", 0
	}
	if nombre = a[k]; nombre == "t" {
		nombre = "test"
	}
	return dir, nombre, k
}

// resolverNPM averigua qué runner hay detrás de `npm test` leyendo package.json.
func (c *Clase) resolverNPM(a []string, ini int, cwd string) {
	dir, nombre, k := guion(a, cwd)
	linea := ""
	if k > 0 {
		linea = scriptDe(dir, nombre)
	}
	if linea == "" {
		return
	}
	segs := shell.Segmentos(linea)
	if len(segs) == 0 {
		return
	}
	// Los argumentos extra de `npm test` llegan al último comando del script.
	ps, _ := sinAsignaciones(segs[len(segs)-1].Palabras)
	if len(ps) == 0 {
		return
	}
	n := desenvolver(ps)
	u := n[len(n)-1]
	if u >= len(ps) || !slices.Contains([]string{"pytest", "vitest", "jest", "playwright", "flutter", "dart"}, base(ps[u])) {
		return
	}
	c.Runner, c.gestor, c.enNPM = base(ps[u]), base(a[0]), ini+k
	c.propios = tieneWorkers(c.Runner, ps[u:])
}

func scriptDe(dir, nombre string) string {
	for d := dir; ; {
		if b, err := os.ReadFile(filepath.Join(d, "package.json")); err == nil {
			var pj struct {
				Scripts map[string]string `json:"scripts"`
			}
			_ = json.Unmarshal(b, &pj)
			return pj.Scripts[nombre]
		}
		if padre := filepath.Dir(d); padre != d {
			d = padre
			continue
		}
		return ""
	}
}

type flagsWorkers struct {
	flag    string   // el que se añade si no hay ninguno; "" = no añadir
	largos  []string // `--x=N` o `--x N`
	corto   string   // `-n N` o `-nN`
	excluye []string // si aparecen, no se añade nada
	sub     string   // subcomando exigido
}

var workers = map[string]flagsWorkers{
	"pytest":     {largos: []string{"--numprocesses"}, corto: "-n"},
	"django":     {largos: []string{"--parallel"}, sub: "test"},
	"jest":       {flag: "--maxWorkers", largos: []string{"--maxWorkers", "--max-workers"}, corto: "-w", excluye: []string{"--runInBand", "-i", "--run-in-band"}},
	"vitest":     {flag: "--maxWorkers", largos: []string{"--maxWorkers", "--max-workers"}, excluye: []string{"--no-file-parallelism", "--fileParallelism=false"}},
	"playwright": {flag: "--workers", largos: []string{"--workers"}, corto: "-j", sub: "test"},
	"flutter":    {flag: "--concurrency", largos: []string{"--concurrency"}, corto: "-j", sub: "test"},
	"dart":       {flag: "--concurrency", largos: []string{"--concurrency"}, corto: "-j", sub: "test"},
}

func tieneWorkers(runner string, a []string) bool {
	f := workers[runner]
	for i := range a {
		if _, _, ok := f.leer(a, i); ok || slices.Contains(f.excluye, a[i]) {
			return true
		}
	}
	return false
}

// leer reconoce el flag de workers en a[i]. junto indica que el valor va en la
// misma palabra.
func (f flagsWorkers) leer(a []string, i int) (valor string, junto, ok bool) {
	x := a[i]
	for _, l := range f.largos {
		if v, si := strings.CutPrefix(x, l+"="); si {
			return v, true, true
		}
		if x == l && i+1 < len(a) && !strings.HasPrefix(a[i+1], "-") { // Django admite --parallel sin número
			return a[i+1], false, true
		}
	}
	if f.corto == "" {
		return "", false, false
	}
	if x == f.corto && i+1 < len(a) {
		return a[i+1], false, true
	}
	if v, si := strings.CutPrefix(x, f.corto); si && v != "" {
		v = strings.TrimPrefix(v, "=")
		if v == "auto" || v == "logical" || strings.Trim(v, "0123456789%") == "" {
			return v, true, true
		}
	}
	return "", false, false
}

// acotar nunca sube un número escrito a mano: `-n 1` o `-n 0` suelen querer
// decir que esos tests no se pueden paralelizar.
func acotar(v string, n int) string {
	if k, err := strconv.Atoi(v); err == nil && k < n {
		return v
	}
	return strconv.Itoa(n)
}

// Ajustar devuelve el comando con los workers limitados a n (RF-26). Lo que va
// detrás de `--` no se toca (RF-28).
func (c Clase) Ajustar(argv []string, n int) []string {
	f, ok := workers[c.Runner]
	if !ok || c.idx < 0 {
		return argv
	}
	if c.enNPM > 0 {
		if f.flag == "" || c.propios || slices.Contains(argv[c.enNPM:], "--") || tieneWorkers(c.Runner, argv[c.enNPM:]) {
			return argv
		}
		out := slices.Clone(argv)
		if c.gestor == "npm" {
			out = append(out, "--")
		}
		return append(out, f.flag+"="+strconv.Itoa(n))
	}
	if c.idx >= len(argv) || base(argv[c.idx]) != c.Runner {
		return argv
	}
	fin := len(argv)
	if i := slices.Index(argv[c.idx:], "--"); i >= 0 {
		fin = c.idx + i
	}
	if f.sub != "" && !slices.Contains(argv[c.idx+1:fin], f.sub) || soloInforma(argv[c.idx:fin]) {
		return argv
	}
	out := slices.Clone(argv[:c.idx+1])
	hallado := false
	for i := c.idx + 1; i < fin; i++ {
		v, junto, si := f.leer(argv[:fin], i)
		if !si {
			hallado = hallado || slices.Contains(f.excluye, argv[i])
			out = append(out, argv[i])
			continue
		}
		hallado = true
		if junto {
			out = append(out, strings.TrimSuffix(argv[i], v)+acotar(v, n))
		} else {
			out = append(out, argv[i], acotar(v, n))
			i++
		}
	}
	if !hallado && f.flag != "" {
		out = append(out, f.flag+"="+strconv.Itoa(n))
	}
	return append(out, argv[fin:]...)
}
