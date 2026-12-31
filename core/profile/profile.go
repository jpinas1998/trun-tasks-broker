// Package profile recognises what kind of job a command is (RF-29 to RF-32) and adjusts its
// workers to the granted cores (RF-26 to RF-28).
package profile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"trun/core/config"
	"trun/core/shell"
)

const (
	Test        = "test"
	Build       = "build"
	Script      = "script"
	Interactive = "interactive"
)

// Rule is a profile already combined: base + global + repo.
type Rule struct {
	Name          string
	Patterns      []string // the user's own
	base          []string
	Cores         int
	Remote        bool
	Requires      []string
	LocalFallback string
	Outputs       []string // what it leaves in the project; nil if it does not say
	Repeat        bool     // a script that can be launched twice
	Whole         bool     // its test suites are not shared between machines (0015, R-17)
	Hooks         bool     // they are, even with hooks of its own that sum the tests up
	ownCores      bool     // the configuration says how many
}

// Class is the result of classifying a command.
type Class struct {
	Rule
	Heavy    bool   // it matches a test, build, script or own profile
	Runner   string // pytest, vitest, jest, playwright, flutter, dart… or the binary
	idx      int    // position of the runner in argv
	inNPM    int    // position after which flags are added in `npm test`; 0 if it does not apply
	manager  string // npm, pnpm or yarn when the runner comes from package.json
	ownFiles bool   // the package.json script already sets its workers
}

var order = []string{Interactive, Test, Build, Script}

func baseRules() map[string]*Rule {
	return map[string]*Rule{
		Interactive: {Name: Interactive, LocalFallback: "allow", base: []string{
			"next dev", "vite", "vite dev", "vite serve", "vite preview", "vitest watch", "vitest dev",
			"flutter run", "flutter attach", "flutter emulators", "xcrun simctl", "emulator",
			"npm start*", "npm run start*", "npm run dev*", "npm run *watch*",
			"pnpm start*", "pnpm dev*", "pnpm run start*", "pnpm run dev*", "pnpm run *watch*",
			"yarn start*", "yarn dev*", "yarn run start*", "yarn run dev*", "yarn run *watch*"}},
		Test: {Name: Test, Cores: 2, Remote: true, LocalFallback: "allow", base: []string{
			"pytest", "py.test", "unittest", "vitest", "jest", "playwright test", "flutter test", "dart test", "manage.py test", "go test", "vue-cli-service test:unit",
			"npm test*", "npm t", "npm run test*", "pnpm test*", "pnpm t", "pnpm run test*", "yarn test*", "yarn run test*"}},
		Build: {Name: Build, Cores: 4, Remote: true, LocalFallback: "allow", base: []string{
			"next build", "tsc", "vue-tsc", "vite build", "flutter build", "vue-cli-service build",
			"npm run build*", "pnpm build*", "pnpm run build*", "yarn build*", "yarn run build*"}},
		Script: {Name: Script, Cores: 4, Remote: true, LocalFallback: "allow"},
	}
}

// Rules combines the base profiles with the global ones and those of the repo.
func Rules(g config.Global, p *config.Project) []Rule {
	m := baseRules()
	names := slices.Clone(order)
	apply := func(ps map[string]config.Profile) {
		var newOnes []string
		for n, c := range ps {
			r := m[n]
			if r == nil {
				r = &Rule{Name: n, Cores: 4, Remote: true, LocalFallback: "allow"}
				m[n] = r
				newOnes = append(newOnes, n)
			}
			r.Patterns = append(slices.Clone(c.Patterns), r.Patterns...)
			if c.Cores != nil {
				r.Cores, r.ownCores = *c.Cores, true
			}
			if c.Remote != nil && n != Interactive { // interactive never goes to another machine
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
			if c.Share != nil {
				r.Whole, r.Hooks = !*c.Share, *c.Share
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

// Classify recognises the command. If it matches no profile it returns `script` with
// Heavy=false: whoever writes `trun something` has already decided that it is heavy, but the
// hook must not block it.
func Classify(rs []Rule, argv []string, cwd string) Class {
	argv, removedOnes := withoutAssignments(argv)
	c := classify(rs, argv, cwd, 0)
	c.idx += removedOnes
	if c.inNPM > 0 {
		c.inNPM += removedOnes
	}
	return c
}

func classify(rs []Rule, argv []string, cwd string, prof int) (c Class) {
	script, _ := Find(rs, Script)
	c = Class{Rule: script}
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

	// sh -c "…": the work is inside the text.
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
		better.coresOf(rs, argv, cwd)
		return better
	}

	c.resolveNPM(internal, lastIdx, cwd)
	if onlyReports(internal) {
		return c
	}
	own := false
	defer func() {
		if !own {
			c.coresOf(rs, argv, cwd)
		}
	}()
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
	// The user's patterns take precedence over the base ones; within each level, interactive is
	// looked at first so as not to queue servers or watch modes.
	for _, r := range rs {
		if matches(r.Patterns) {
			c.Rule, c.Heavy, own = r, r.Name != Interactive, true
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

// coresOf asks for the cores of what is really going to run, if it is a single thing that trun knows
// (0008, R-2, R-5 and R-6). What the configuration says of its profile still rules.
func (c *Class) coresOf(rs []Rule, argv []string, cwd string) {
	if w, name := single(argv, cwd); name != "" && !c.ownCores && (c.Name == Test || c.Name == Build || c.Name == Script) {
		c.Cores = coresFor(rs, w, name)
	}
}

// As puts the command under the profile its task names. If it is the one of what it runs, its cores
// are still the ones of that.
func (c *Class) As(rs []Rule, r Rule, argv []string, cwd string) {
	c.Rule = r
	if _, name := single(argv, cwd); name == r.Name {
		c.coresOf(rs, argv, cwd)
	}
}

// single is the only thing a command does and its profile, if trun knows it.
func single(argv []string, cwd string) (w []string, name string) {
	ps := Works(Parts(argv, cwd))
	if len(ps) != 1 {
		return nil, ""
	}
	w, name = normalize(ps[0].Word), ps[0].Kind
	if isGo(w, "test") { // whatever it leaves (0014, R-2)
		return w, Test
	}
	if check(w) {
		return w, Script
	} else if name == Script {
		return nil, ""
	}
	return w, name
}

func coresFor(rs []Rule, w []string, name string) int {
	r, _ := Find(rs, name)
	switch {
	case r.ownCores:
	case check(w):
		r.Cores = 2
	case (w[0] == "flutter" || w[0] == "go") && name == Test:
		r.Cores = 4
	}
	return r.Cores
}

func base(s string) string {
	if n := ofModules(s); n != "" {
		return n
	}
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

// Assignments separates the initial VAR=value of the command.
func Assignments(argv []string) (vars, cmd []string) {
	cmd, n := withoutAssignments(argv)
	return argv[:n], cmd
}

// skipOptions moves past the options of a wrapper. withValue lists the ones that take their
// value in the next word.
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

// Wrappers gives the positions of argv where a command starts: the first one and what comes
// after `env`, `timeout` and the like.
func Wrappers(argv []string) []int { return unwrap(argv) }

// unwrap returns the positions of argv where a command starts, from the outermost wrapper to the
// real runner (RF-29).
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
			k := skipOptions(a, i+1, valuesOf(base(a[i]))...)
			if k < len(a) && (a[k] == "exec" || a[k] == "dlx" || a[k] == "x") {
				j = skipOptions(a, k+1, "-p", "--package", "-c")
			} else if k < len(a) && base(a[i]) != "npm" && slices.Contains(binaries, a[k]) {
				j = k // `pnpm jest`, `yarn vitest`
			}
		case "fvm":
			if k := skipOptions(a, i+1); k < len(a) && (a[k] == "flutter" || a[k] == "dart") {
				j = k
			} else if k+1 < len(a) && a[k] == "exec" && a[k+1] != "--" {
				j = k + 1
			}
		case "node":
			k := skipOptions(a, i+1, slices.Concat([]string{"-r", "--require", "--import", "--loader", "-C", "--conditions"}, envFiles)...)
			if k < len(a) && ofModules(a[k]) != "" && !ofNode(a[i+1:k]) {
				j = k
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

var binaries = []string{"jest", "vitest", "playwright", "tsc", "vue-tsc", "next", "vite", "eslint", "prettier", "stylelint", "pyright", "vue-cli-service",
	"prisma", "knex", "drizzle-kit", "sequelize", "sequelize-cli", "typeorm"}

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

// normalize leaves the words ready to be compared with a pattern: base name of the executable
// and, for package managers and Flutter, without the options that go before the subcommand.
func normalize(a []string) []string {
	w := append([]string{base(a[0])}, a[1:]...)
	switch w[0] {
	case "npm", "pnpm", "yarn":
		k := skipOptions(w, 1, valuesOf(w[0])...)
		w = append(w[:1], w[k:]...)
		if len(w) > 2 && (w[1] == "run" || w[1] == "run-script") {
			w[1] = "run"
			k = skipOptions(w, 2, valuesOf(w[0])...)
			w = append(w[:2], w[k:]...)
		}
	case "flutter", "dart":
		k := skipOptions(w, 1, "-d", "--device-id")
		w = append(w[:1], w[k:]...)
	case "go":
		w = withoutC(w)
	}
	return w
}

func homeDir(pattern, w []string) bool {
	if len(pattern) == 0 {
		return false
	}
	if len(pattern) > 1 && pattern[len(pattern)-1] == "*" { // `ffmpeg *`: any argument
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

// glob compares with `*` as a wildcard for any text, slashes included.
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
	if i := slices.Index(a[1:], "--"); i >= 0 {
		return a[:i+1]
	}
	return a
}

// waitWithW are the ones that wait with `-w`, which for the rest is something else, and their letters with a
// value: what goes after one is not an option. A `*`: they do not take several letters in one word.
var waitWithW = map[string]string{"tsc": "*", "vue-tsc": "*", "pyright": "ptv", "ruff": "o"}

func watches(a []string) bool {
	valued, short := waitWithW[base(a[0])]
	for _, x := range beforeDashes(a)[1:] {
		switch x {
		case "--watch", "--watchAll", "--watch=true", "--watchAll=true":
			return true
		}
		if x == "-w" && short {
			return true
		}
		if short && valued != "*" && len(x) > 2 && x[0] == '-' && x[1] != '-' {
			letters := x[1:]
			if i := strings.IndexAny(letters, valued); i >= 0 {
				letters = letters[:i]
			}
			if strings.Contains(letters, "w") {
				return true
			}
		}
	}
	return false
}

// onlyReports: `pytest --version` or `tsc --help` weigh nothing.
func onlyReports(a []string) bool {
	for _, x := range beforeDashes(a)[1:] {
		if x == "--version" || x == "--help" || x == "-h" {
			return true
		}
	}
	return false
}

// script says which package.json script an npm, pnpm or yarn command launches, and from which
// folder. k is the position of its name; 0 if it launches none, or it is not known from where.
func script(a []string, cwd string) (dir, name string, k int) {
	g := base(a[0])
	if g != "npm" && g != "pnpm" && g != "yarn" {
		return cwd, "", 0
	}
	k = skipOptions(a, 1, valuesOf(g)...)
	dir = cwd
	for i := 1; i+1 < k; i++ {
		if slices.Contains([]string{"--prefix", "-C", "--dir", "--cwd"}, a[i]) {
			dir = a[i+1]
			if !filepath.IsAbs(dir) {
				dir = filepath.Join(cwd, dir)
			}
		}
	}
	in, some := inWorkspace(g, a[1:min(k, len(a))])
	if g == "yarn" && k+2 < len(a) && a[k] == "workspace" {
		in, some, k = a[k+1], true, k+2
	}
	if k < len(a) && (a[k] == "run" || a[k] == "run-script") {
		k = skipOptions(a, k+1, valuesOf(g)...)
	}
	if k >= len(a) {
		return dir, "", 0
	}
	if name = a[k]; name == "t" {
		name = "test"
	}
	if g == "npm" && !some { // npm also takes its own options after the name, up to --
		in, some = inWorkspace(g, ownOnes(a[k+1:]))
	}
	if some {
		if dir = workspace(dir, in); dir == "" {
			return cwd, "", 0
		}
	}
	return dir, name, k
}

// valuesOf are the options of a package manager that take their value in the next word.
func valuesOf(manager string) []string {
	if manager == "pnpm" { // its -w is the root of the workspace
		return slices.DeleteFunc(slices.Clone(npmValue), func(x string) bool { return x == "-w" })
	}
	return npmValue
}

func ownOnes(a []string) []string {
	if i := slices.Index(a, "--"); i >= 0 {
		return a[:i]
	}
	return a
}

// inWorkspace says whether some options choose a package of a monorepo, and which one: empty if
// there are several.
func inWorkspace(manager string, options []string) (which string, some bool) {
	for i, x := range options {
		n, v, together := strings.Cut(x, "=")
		switch {
		case slices.Contains([]string{"-r", "--recursive", "--workspaces", "-ws"}, n):
			return "", true
		case n == "--workspace" || n == "--filter" || n == "-F" || n == "-w" && manager == "npm":
			if some {
				return "", true
			}
			if some = true; together {
				which = v
			} else if i+1 < len(options) {
				which = options[i+1]
			}
		case n == "-w" && manager == "pnpm", n == "--workspace-root":
			return ".", true
		}
	}
	return which, some
}

// withoutWorkspace takes out of an `npm test -w web` what npm keeps for itself.
func withoutWorkspace(a []string, k int) []string {
	r := slices.Clone(a[:k+1])
	if base(a[0]) != "npm" {
		return append(r, a[k+1:]...)
	}
	own := ownOnes(a[k+1:])
	for i := 0; i < len(own); i++ {
		switch n, _, together := strings.Cut(own[i], "="); n {
		case "-w", "--workspace":
			if !together {
				i++
			}
		case "--workspaces", "-ws":
		default:
			r = append(r, own[i])
		}
	}
	return append(r, a[k+1+len(own):]...)
}

var ofYAML = regexp.MustCompile(`(?m)^\s*-\s*["']?([^"'#\n]+?)["']?\s*(?:#.*)?$`)

// workspace is the folder of a package of a monorepo, by its name or its path; empty if it is not
// known, or there are several.
func workspace(cwd, which string) string {
	for d := cwd; which != ""; d = filepath.Dir(d) {
		var pj struct {
			Workspaces json.RawMessage `json:"workspaces"`
		}
		b, _ := os.ReadFile(filepath.Join(d, "package.json"))
		_ = json.Unmarshal(b, &pj)
		var globs []string
		if json.Unmarshal(pj.Workspaces, &globs) != nil {
			var x struct {
				Packages []string `json:"packages"`
			}
			_ = json.Unmarshal(pj.Workspaces, &x)
			globs = x.Packages
		}
		if y, err := os.ReadFile(filepath.Join(d, "pnpm-workspace.yaml")); err == nil {
			_, list, _ := strings.Cut(string(y), "packages:")
			for _, m := range ofYAML.FindAllStringSubmatch(list, -1) {
				globs = append(globs, m[1])
			}
		}
		if len(globs) > 0 {
			return packageIn(d, which, globs)
		}
		if d == filepath.Dir(d) {
			break
		}
	}
	return ""
}

func packageIn(root, which string, globs []string) (found string) {
	has := func(d string) bool { _, err := os.Stat(filepath.Join(d, "package.json")); return err == nil }
	if f := filepath.Join(root, strings.Trim(which, "{}")); has(f) {
		return f
	}
	for _, g := range globs {
		ms, _ := filepath.Glob(filepath.Join(root, strings.ReplaceAll(g, "**", "*")))
		for _, m := range ms {
			var pj struct {
				Name string `json:"name"`
			}
			b, _ := os.ReadFile(filepath.Join(m, "package.json"))
			if _ = json.Unmarshal(b, &pj); pj.Name == which {
				return m
			}
			if _, short, _ := strings.Cut(pj.Name, "/"); short == which { // pnpm lets one leave out its scope
				if found != "" {
					return ""
				}
				found = m
			}
		}
	}
	return found
}

// resolveNPM finds out which runner is behind `npm test` by reading package.json.
func (c *Class) resolveNPM(a []string, first int, cwd string) {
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
	// The extra arguments of `npm test` reach the last command of the script.
	ps, _ := withoutAssignments(segs[len(segs)-1].Words)
	if len(ps) == 0 {
		return
	}
	n := unwrap(ps)
	u := n[len(n)-1]
	if u >= len(ps) || !slices.Contains([]string{"pytest", "vitest", "jest", "playwright", "flutter", "dart"}, base(ps[u])) {
		return
	}
	c.Runner, c.manager, c.inNPM = base(ps[u]), base(a[0]), first+k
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
	flag     string   // the one added if there is none; "" = do not add
	longOnes []string // `--x=N` or `--x N`
	short    string   // `-n N` or `-nN`
	excludes []string // if they appear, nothing is added
	sub      string   // subcommand it needs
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

// Workers says whether it is a pytest that trun launches directly, with its workers written in the command,
// and how many words of it launch pytest itself (0015, R-1).
func (c Class) Workers(argv []string) (words int, ok bool) {
	if c.Runner != "pytest" || c.idx < 0 || c.inNPM > 0 || c.idx >= len(argv) || base(argv[c.idx]) != c.Runner {
		return 0, false
	}
	return c.idx + 1, hasWorkers(c.Runner, argv[c.idx+1:])
}

// read recognises the workers flag in a[i]. together says that the value is in the same word.
func (f workerFlags) read(a []string, i int) (value string, together, ok bool) {
	x := a[i]
	for _, l := range f.longOnes {
		if v, ok := strings.CutPrefix(x, l+"="); ok {
			return v, true, true
		}
		if x == l && i+1 < len(a) && !strings.HasPrefix(a[i+1], "-") { // Django accepts --parallel without a number
			return a[i+1], false, true
		}
	}
	if f.short == "" {
		return "", false, false
	}
	if x == f.short && i+1 < len(a) {
		return a[i+1], false, true
	}
	if v, ok := strings.CutPrefix(x, f.short); ok && v != "" {
		v = strings.TrimPrefix(v, "=")
		if v == "auto" || v == "logical" || strings.Trim(v, "0123456789%") == "" {
			return v, true, true
		}
	}
	return "", false, false
}

// bound never raises a number written by hand: `-n 1` or `-n 0` usually mean that those tests
// cannot be run in parallel.
func bound(v string, n int) string {
	if k, err := strconv.Atoi(v); err == nil && k < n {
		return v
	}
	return strconv.Itoa(n)
}

// Asks sets the cores a task says it needs.
func (c *Class) Asks(cores int) { c.Cores, c.ownCores = cores, true }

// steps are the runners that share their tests out among more workers without starting to fail (0011,
// D-2).
var steps = []string{"pytest", "vitest", "jest"}

// Most is how many workers a test can be given: all of them if trun sets them, or the ones the person
// wrote. 0, it always runs with the ones it asks for (0011, R-1 and R-6).
func (c Class) Most(argv []string) int {
	const all = 1 << 10
	if c.Name != Test || c.ownCores || !slices.Contains(steps, c.Runner) {
		return 0
	}
	most := 0
	c.setWorkers(argv, func(written string) string {
		switch k, err := strconv.Atoi(written); {
		case written == "", written == "auto", written == "logical":
			most = all
		case err == nil:
			most = k
		default: // a percentage
			most = 0
		}
		return written
	})
	return most
}

// Adjust returns the command with its workers limited to n (RF-26). What comes after `--` is not
// touched (RF-28).
func (c Class) Adjust(argv []string, n int) []string {
	return c.setWorkers(argv, func(written string) string { return bound(written, n) })
}

// setWorkers returns the command with the workers that set says, from the ones written; empty if there
// are none.
func (c Class) setWorkers(argv []string, set func(written string) string) []string {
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
		return append(out, f.flag+"="+set(""))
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
		v, together, ok := f.read(argv[:end], i)
		if !ok {
			found = found || slices.Contains(f.excludes, argv[i])
			out = append(out, argv[i])
			continue
		}
		found = true
		if together {
			out = append(out, strings.TrimSuffix(argv[i], v)+set(v))
		} else {
			out = append(out, argv[i], set(v))
			i++
		}
	}
	if !found && f.flag != "" {
		out = append(out, f.flag+"="+set(""))
	}
	return append(out, argv[end:]...)
}
