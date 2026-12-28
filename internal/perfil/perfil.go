// Package perfil reconoce qué tipo de trabajo es un comando (RF-29 a RF-32) y
// ajusta sus workers a los núcleos concedidos (RF-26 a RF-28).
package profile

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
	Interactive = "interactivo"
)

// Regla es un perfil ya combinado: base + global + repo.
type Rule struct {
	Name          string
	Patterns      []string // propios del usuario
	base          []string
	Cores         int
	Remote        bool
	Requires      []string
	LocalFallback string
	Outputs       []string // lo que deja en el proyecto; nil si no lo dice
	Repeat        bool     // un script que se puede lanzar dos veces
}

// Clase es el resultado de clasificar un comando.
type Class struct {
	Rule
	Heavy    bool   // coincide con un perfil test, build, script o propio
	Runner   string // pytest, vitest, jest, playwright, flutter, dart… o el binario
	idx      int    // posición del runner en argv
	inNPM    int    // posición tras la que se añaden flags en `npm test`; 0 si no aplica
	manager  string // npm, pnpm o yarn cuando el runner sale de package.json
	ownFiles bool   // el script de package.json ya fija sus workers
}

var order = []string{Interactive, Test, Build, Script}

func baseRules() map[string]*Rule {
	return map[string]*Rule{
		Interactive: {Name: Interactive, LocalFallback: "permitir", base: []string{
			"next dev", "vite", "vite dev", "vite serve", "vite preview", "vitest watch", "vitest dev",
			"flutter run", "flutter attach", "flutter emulators", "xcrun simctl", "emulator",
			"npm start*", "npm run start*", "npm run dev*", "npm run *watch*",
			"pnpm start*", "pnpm dev*", "pnpm run start*", "pnpm run dev*", "pnpm run *watch*",
			"yarn start*", "yarn dev*", "yarn run start*", "yarn run dev*", "yarn run *watch*"}},
		Test: {Name: Test, Cores: 2, Remote: true, LocalFallback: "permitir", base: []string{
			"pytest", "py.test", "vitest", "jest", "playwright test", "flutter test", "dart test", "manage.py test",
			"npm test*", "npm t", "npm run test*", "pnpm test*", "pnpm t", "pnpm run test*", "yarn test*", "yarn run test*"}},
		Build: {Name: Build, Cores: 4, Remote: true, LocalFallback: "permitir", base: []string{
			"next build", "tsc", "vue-tsc", "vite build", "flutter build",
			"npm run build*", "pnpm build*", "pnpm run build*", "yarn build*", "yarn run build*"}},
		Script: {Name: Script, Cores: 4, Remote: true, LocalFallback: "permitir"},
	}
}

// Reglas combina los perfiles base con los globales y los del repo.
func Rules(g config.Global, p *config.Project) []Rule {
	m := baseRules()
	names := slices.Clone(order)
	apply := func(ps map[string]config.Profile) {
		var newOnes []string
		for n, c := range ps {
			r := m[n]
			if r == nil {
				r = &Rule{Name: n, Cores: 4, Remote: true, LocalFallback: "permitir"}
				m[n] = r
				newOnes = append(newOnes, n)
			}
			r.Patterns = append(slices.Clone(c.Patterns), r.Patterns...)
			if c.Cores != nil {
				r.Cores = *c.Cores
			}
			if c.Remote != nil && n != Interactive { // el interactivo nunca va a remoto
				r.Remote = *c.Remote
			}
			if c.Requires != nil {
				r.Requires = c.Requires
			}
			if c.LocalFallback != "" {
				r.LocalFallback = c.LocalFallback
			}
			if c.Outputs != nil {
				r.Outputs = c.Outputs
			}
			if c.Repeat != nil {
				r.Repeat = *c.Repeat
			}
		}
		slices.Sort(newOnes)
		names = append(names, newOnes...)
	}
	apply(g.Profiles)
	if p != nil {
		apply(p.Profiles)
	}
	rs := make([]Rule, 0, len(names))
	for _, n := range names {
		rs = append(rs, *m[n])
	}
	return rs
}

func Find(rs []Rule, name string) (Rule, bool) {
	for _, r := range rs {
		if r.Name == name {
			return r, true
		}
	}
	return Rule{}, false
}

// Clasificar reconoce el comando. Si no coincide con ningún perfil devuelve
// `script` con Pesado=false: quien escribe `trun algo` ya ha decidido que pesa,
// pero el hook no debe bloquearlo.
func Classify(rs []Rule, argv []string, cwd string) Class {
	argv, removedOnes := withoutAssignments(argv)
	c := classify(rs, argv, cwd, 0)
	c.idx += removedOnes
	if c.inNPM > 0 {
		c.inNPM += removedOnes
	}
	return c
}

func classify(rs []Rule, argv []string, cwd string, prof int) Class {
	script, _ := Find(rs, Script)
	c := Class{Rule: script}
	if len(argv) == 0 {
		return c
	}
	levels := unwrap(argv)
	lastIdx := levels[len(levels)-1]
	c.idx = lastIdx
	if lastIdx >= len(argv) {
		c.idx = 0
		c.Runner = base(argv[0])
		return c
	}
	internal := argv[lastIdx:]
	c.Runner = base(internal[0])

	// sh -c "…": el trabajo está dentro del texto.
	if t, ok := shellText(internal); ok && prof < 3 {
		better := c
		for _, s := range shell.Segments(t) {
			ps, _ := withoutAssignments(s.Words)
			d := classify(rs, ps, cwd, prof+1)
			if d.Heavy {
				d.idx, d.inNPM = -1, 0
				return d
			}
			if d.Name == Interactive {
				better = d
				better.idx, better.inNPM = -1, 0
			}
		}
		return better
	}

	c.resolveNPM(internal, lastIdx, cwd)
	if onlyReports(internal) {
		return c
	}
	matches := func(pats []string) bool {
		for _, n := range levels {
			if n < len(argv) {
				w := normalize(argv[n:])
				for _, p := range pats {
					if homeDir(strings.Fields(p), w) {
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
		if matches(r.Patterns) {
			c.Rule, c.Heavy = r, r.Name != Interactive
			return c
		}
	}
	for _, r := range rs {
		if r.Name == Interactive {
			if watches(internal) || matches(r.base) && !homeDir([]string{"vite", "build"}, normalize(internal)) {
				c.Rule = r
				return c
			}
			continue
		}
		if matches(r.base) {
			c.Rule, c.Heavy = r, true
			return c
		}
	}
	return c
}

func base(s string) string {
	b := filepath.Base(s)
	if rest, ok := strings.CutPrefix(b, "python"); ok && strings.Trim(rest, "0123456789.") == "" {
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

func isAssignment(s string) bool {
	n, _, ok := strings.Cut(s, "=")
	if !ok || n == "" || n[0] >= '0' && n[0] <= '9' {
		return false
	}
	return strings.IndexFunc(n, func(r rune) bool {
		return !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9')
	}) < 0
}

func withoutAssignments(argv []string) ([]string, int) {
	n := 0
	for n < len(argv) && isAssignment(argv[n]) {
		n++
	}
	return argv[n:], n
}

// Asignaciones separa los VAR=valor iniciales del comando.
func Assignments(argv []string) (vars, cmd []string) {
	cmd, n := withoutAssignments(argv)
	return argv[:n], cmd
}

// saltarOpciones avanza por las opciones de un envoltorio. conValor lista las
// que llevan su valor en la palabra siguiente.
func skipOptions(a []string, i int, withValue ...string) int {
	for i < len(a) && strings.HasPrefix(a[i], "-") {
		if a[i] == "--" {
			return i + 1
		}
		if slices.Contains(withValue, a[i]) {
			i++
		}
		i++
	}
	return i
}

var npmValue = []string{"--prefix", "-C", "--dir", "--cwd", "--filter", "-F", "--workspace", "-w", "--loglevel"}

// Envoltorios da las posiciones de argv donde empieza un comando: la primera y lo que va
// detrás de `env`, `timeout` y similares.
func Wrappers(argv []string) []int { return unwrap(argv) }

// desenvolver devuelve las posiciones de argv donde empieza un comando, desde
// el envoltorio más externo hasta el runner real (RF-29).
func unwrap(a []string) []int {
	levels := []int{0}
	i := 0
	for i < len(a) {
		j := i
		switch base(a[i]) {
		case "env":
			for j = i + 1; j < len(a); {
				if k := skipOptions(a, j, "-u", "--unset", "-C", "--chdir"); k != j {
					j = k
				} else if isAssignment(a[j]) {
					j++
				} else {
					break
				}
			}
		case "cross-env", "cross-env-shell":
			for j = i + 1; j < len(a) && isAssignment(a[j]); j++ {
			}
		case "time":
			j = skipOptions(a, i+1, "-f", "-o")
		case "nice":
			j = skipOptions(a, i+1, "-n", "--adjustment")
		case "timeout", "gtimeout":
			j = skipOptions(a, i+1, "-s", "--signal", "-k", "--kill-after") + 1
		case "npx", "bunx":
			j = skipOptions(a, i+1, "-p", "--package")
		case "npm", "pnpm", "yarn":
			k := skipOptions(a, i+1, npmValue...)
			if k < len(a) && (a[k] == "exec" || a[k] == "dlx" || a[k] == "x") {
				j = skipOptions(a, k+1, "-p", "--package", "-c")
			} else if k < len(a) && base(a[i]) != "npm" && slices.Contains(binaries, a[k]) {
				j = k // `pnpm jest`, `yarn vitest`
			}
		case "uv", "poetry", "pipenv":
			k := skipOptions(a, i+1, "--directory", "--project", "-C", "-P")
			if k < len(a) && a[k] == "run" {
				j = skipOptions(a, k+1, "--with", "--with-requirements", "--with-editable", "--python", "-p", "--extra",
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
		levels = append(levels, i)
	}
	return levels
}

var binaries = []string{"jest", "vitest", "playwright", "tsc", "vue-tsc", "next", "vite"}

func shellText(a []string) (string, bool) {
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
func normalize(a []string) []string {
	w := append([]string{base(a[0])}, a[1:]...)
	switch w[0] {
	case "npm", "pnpm", "yarn":
		k := skipOptions(w, 1, npmValue...)
		w = append(w[:1], w[k:]...)
		if len(w) > 2 && (w[1] == "run" || w[1] == "run-script") {
			w[1] = "run"
			k = skipOptions(w, 2, npmValue...)
			w = append(w[:2], w[k:]...)
		}
	case "flutter", "dart":
		k := skipOptions(w, 1, "-d", "--device-id")
		w = append(w[:1], w[k:]...)
	}
	return w
}

func homeDir(pattern, w []string) bool {
	if len(pattern) == 0 {
		return false
	}
	if len(pattern) > 1 && pattern[len(pattern)-1] == "*" { // `ffmpeg *`: cualquier argumento
		pattern = pattern[:len(pattern)-1]
	}
	if len(w) < len(pattern) {
		return false
	}
	for i, p := range pattern {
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
	parts := strings.Split(p, "*")
	if len(parts) == 1 {
		return p == s
	}
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]
	for _, m := range parts[1 : len(parts)-1] {
		i := strings.Index(s, m)
		if i < 0 {
			return false
		}
		s = s[i+len(m):]
	}
	return strings.HasSuffix(s, parts[len(parts)-1])
}

func beforeDashes(a []string) []string {
	if i := slices.Index(a, "--"); i >= 0 {
		return a[:i]
	}
	return a
}

func watches(a []string) bool {
	tsc := base(a[0]) == "tsc" || base(a[0]) == "vue-tsc"
	for _, x := range beforeDashes(a)[1:] {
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
func onlyReports(a []string) bool {
	for _, x := range beforeDashes(a)[1:] {
		if x == "--version" || x == "--help" || x == "-h" {
			return true
		}
	}
	return false
}

// guion dice qué script de package.json lanza un comando de npm, pnpm o yarn, y desde
// qué carpeta. k es la posición de su nombre; 0 si no lanza ninguno.
func script(a []string, cwd string) (dir, name string, k int) {
	if g := base(a[0]); g != "npm" && g != "pnpm" && g != "yarn" {
		return cwd, "", 0
	}
	k = skipOptions(a, 1, npmValue...)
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
		k = skipOptions(a, k+1, npmValue...)
	}
	if k >= len(a) {
		return dir, "", 0
	}
	if name = a[k]; name == "t" {
		name = "test"
	}
	return dir, name, k
}

// resolverNPM averigua qué runner hay detrás de `npm test` leyendo package.json.
func (c *Class) resolveNPM(a []string, ini int, cwd string) {
	dir, name, k := script(a, cwd)
	line := ""
	if k > 0 {
		line = scriptOf(dir, name)
	}
	if line == "" {
		return
	}
	segs := shell.Segments(line)
	if len(segs) == 0 {
		return
	}
	// Los argumentos extra de `npm test` llegan al último comando del script.
	ps, _ := withoutAssignments(segs[len(segs)-1].Words)
	if len(ps) == 0 {
		return
	}
	n := unwrap(ps)
	u := n[len(n)-1]
	if u >= len(ps) || !slices.Contains([]string{"pytest", "vitest", "jest", "playwright", "flutter", "dart"}, base(ps[u])) {
		return
	}
	c.Runner, c.manager, c.inNPM = base(ps[u]), base(a[0]), ini+k
	c.ownFiles = hasWorkers(c.Runner, ps[u:])
}

func scriptOf(dir, name string) string {
	for d := dir; ; {
		if b, err := os.ReadFile(filepath.Join(d, "package.json")); err == nil {
			var pj struct {
				Scripts map[string]string `json:"scripts"`
			}
			_ = json.Unmarshal(b, &pj)
			return pj.Scripts[name]
		}
		if parent := filepath.Dir(d); parent != d {
			d = parent
			continue
		}
		return ""
	}
}

type workerFlags struct {
	flag     string   // el que se añade si no hay ninguno; "" = no añadir
	longOnes []string // `--x=N` o `--x N`
	short    string   // `-n N` o `-nN`
	excludes []string // si aparecen, no se añade nada
	sub      string   // subcomando exigido
}

var workers = map[string]workerFlags{
	"pytest":     {longOnes: []string{"--numprocesses"}, short: "-n"},
	"django":     {longOnes: []string{"--parallel"}, sub: "test"},
	"jest":       {flag: "--maxWorkers", longOnes: []string{"--maxWorkers", "--max-workers"}, short: "-w", excludes: []string{"--runInBand", "-i", "--run-in-band"}},
	"vitest":     {flag: "--maxWorkers", longOnes: []string{"--maxWorkers", "--max-workers"}, excludes: []string{"--no-file-parallelism", "--fileParallelism=false"}},
	"playwright": {flag: "--workers", longOnes: []string{"--workers"}, short: "-j", sub: "test"},
	"flutter":    {flag: "--concurrency", longOnes: []string{"--concurrency"}, short: "-j", sub: "test"},
	"dart":       {flag: "--concurrency", longOnes: []string{"--concurrency"}, short: "-j", sub: "test"},
}

func hasWorkers(runner string, a []string) bool {
	f := workers[runner]
	for i := range a {
		if _, _, ok := f.read(a, i); ok || slices.Contains(f.excludes, a[i]) {
			return true
		}
	}
	return false
}

// leer reconoce el flag de workers en a[i]. junto indica que el valor va en la
// misma palabra.
func (f workerFlags) read(a []string, i int) (value string, together, ok bool) {
	x := a[i]
	for _, l := range f.longOnes {
		if v, si := strings.CutPrefix(x, l+"="); si {
			return v, true, true
		}
		if x == l && i+1 < len(a) && !strings.HasPrefix(a[i+1], "-") { // Django admite --parallel sin número
			return a[i+1], false, true
		}
	}
	if f.short == "" {
		return "", false, false
	}
	if x == f.short && i+1 < len(a) {
		return a[i+1], false, true
	}
	if v, si := strings.CutPrefix(x, f.short); si && v != "" {
		v = strings.TrimPrefix(v, "=")
		if v == "auto" || v == "logical" || strings.Trim(v, "0123456789%") == "" {
			return v, true, true
		}
	}
	return "", false, false
}

// acotar nunca sube un número escrito a mano: `-n 1` o `-n 0` suelen querer
// decir que esos tests no se pueden paralelizar.
func bound(v string, n int) string {
	if k, err := strconv.Atoi(v); err == nil && k < n {
		return v
	}
	return strconv.Itoa(n)
}

// Ajustar devuelve el comando con los workers limitados a n (RF-26). Lo que va
// detrás de `--` no se toca (RF-28).
func (c Class) Adjust(argv []string, n int) []string {
	f, ok := workers[c.Runner]
	if !ok || c.idx < 0 {
		return argv
	}
	if c.inNPM > 0 {
		if f.flag == "" || c.ownFiles || slices.Contains(argv[c.inNPM:], "--") || hasWorkers(c.Runner, argv[c.inNPM:]) {
			return argv
		}
		out := slices.Clone(argv)
		if c.manager == "npm" {
			out = append(out, "--")
		}
		return append(out, f.flag+"="+strconv.Itoa(n))
	}
	if c.idx >= len(argv) || base(argv[c.idx]) != c.Runner {
		return argv
	}
	end := len(argv)
	if i := slices.Index(argv[c.idx:], "--"); i >= 0 {
		end = c.idx + i
	}
	if f.sub != "" && !slices.Contains(argv[c.idx+1:end], f.sub) || onlyReports(argv[c.idx:end]) {
		return argv
	}
	out := slices.Clone(argv[:c.idx+1])
	found := false
	for i := c.idx + 1; i < end; i++ {
		v, together, si := f.read(argv[:end], i)
		if !si {
			found = found || slices.Contains(f.excludes, argv[i])
			out = append(out, argv[i])
			continue
		}
		found = true
		if together {
			out = append(out, strings.TrimSuffix(argv[i], v)+bound(v, n))
		} else {
			out = append(out, argv[i], bound(v, n))
			i++
		}
	}
	if !found && f.flag != "" {
		out = append(out, f.flag+"="+strconv.Itoa(n))
	}
	return append(out, argv[end:]...)
}
