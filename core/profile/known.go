package profile

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// This file is what trun knows of each program: what it shares with others, and the ones that check
// the code (0016, R-1, R-2 and R-9).

// What a job shares with others of its project, as it comes (R-1).
const (
	Database     = "database"
	Browser      = "browser"
	Device       = "device"
	Dependencies = "dependencies"
)

// What two jobs of one folder both write, besides the reports and the outputs they name (R-2).
const (
	flutterAssets = "build/unit_test_assets" // Flutter makes it again for each `flutter test`, where it runs
	ofTypeScript  = "what tsc leaves"
)

// deed is what a part of a command does, as far as trun knows.
type deed struct {
	runner, kind string
	test         bool   // of a framework trun knows, whatever it leaves: a variable may give it a database
	types        bool   // it only reads the code
	shares       string // in its project, as it comes; empty, nothing
	whole        bool   // it needs the whole folder
	writes       string // what it writes there, if another one could write the same
	unknown      bool   // trun does not know what it does
}

// what says what a part of a command does.
func what(o part, w []string) deed {
	n := w[0]
	sub := func(s string) bool { return len(w) > 1 && w[1] == s }
	switch check, because := verdict(w, o.dir); {
	case isGo(w, "test"):
		if goLeavesFiles(w, o.vars) {
			return deed{runner: n, kind: Script, test: true, unknown: true}
		}
		return deed{runner: n, kind: Test, test: true}
	case isGo(w, "vet") && goLeavesFiles(w, o.vars):
		return deed{runner: n, kind: Script, whole: check == rewritesCode, unknown: true}
	case check == onlyChecks:
		return deed{runner: n, kind: Check, types: true}
	case check != notCheck:
		return deed{runner: n, kind: Script, whole: check == rewritesCode, unknown: slices.Contains(asksAll, because)}
	case n == "tsc" || n == "vue-tsc":
		if !slices.Contains(w, "-b") && !slices.Contains(w, "--build") && noEmit(w, o.dir) {
			return deed{runner: n, kind: Build, types: true}
		}
		return deed{runner: n, kind: Build, writes: ofTypeScript}
	case slices.Contains(ownKinds, n), n == "vue-cli-service" && sub("test:unit"), n == "dart" && sub("test"):
		return deed{runner: n, kind: Test, test: true}
	case n == "flutter" && sub("test"):
		d := deed{runner: n, kind: Test, test: true, writes: filepath.Join(o.dir, flutterAssets)}
		if onDevice(o.word) {
			d.shares = Device
		}
		return d
	case n == "django":
		if slices.Contains(w, "test") {
			return deed{runner: n, kind: Test, test: true, shares: Database}
		}
		return deed{runner: n, kind: Script, shares: Database, unknown: true}
	case n == "playwright" && sub("test"):
		return deed{runner: n, kind: Test, test: true, shares: Browser}
	case (n == "next" || n == "vite" || n == "flutter" || n == "vue-cli-service") && sub("build"):
		return deed{runner: n, kind: Build, whole: true}
	case n == "xcodebuild":
		return deed{runner: n, kind: Script, whole: true}
	case Installer(o.word) != "", n == "mypy" && slices.Contains(w, installTypes):
		return deed{runner: n, kind: Script, shares: Dependencies, whole: true}
	case migrates(w):
		return deed{runner: n, kind: Script, shares: Database, unknown: true}
	}
	return deed{runner: n, kind: Script, unknown: true}
}

// migrates says whether a command changes, or reads, the database of the project with one of the
// usual tools.
func migrates(w []string) bool {
	switch w[0] {
	case "alembic", "knex", "drizzle-kit", "sequelize", "sequelize-cli", "typeorm":
		return true
	case "flask":
		return orderOf(w, "--app", "-A", "--env-file", "-e") == "db"
	case "prisma":
		return slices.Contains([]string{"migrate", "db"}, orderOf(w))
	}
	return false
}

// orderOf is the first word of a command that is not an option of the program itself.
func orderOf(w []string, withValue ...string) string {
	if i := skipOptions(w, 1, withValue...); i < len(w) {
		return w[i]
	}
	return ""
}

// What a program that checks the code does with the options it is given.
type isCheck int

const (
	notCheck     isCheck = iota
	onlyChecks           // it only reads the code
	rewritesCode         // and changes it
	leavesFile           // it only reads the code, and leaves a file
)

// checker is a program, or one of its orders, that says what is wrong with the code. In its options, *
// is any text.
type checker struct {
	only     []string // without one of these, it rewrites the code; nil, as it comes it does not
	rewrites []string // with one of these, it does
	leaves   []string // with one of these, it leaves a file
	stays    string   // why it never leaves where it is launched
}

const installTypes = "--install-types" // mypy installs with it what it lacks

var asksAll = []string{"--init", "--inspect-config"} // with them, ESLint runs something else

var analyzer = checker{rewrites: []string{"--fix*"}, leaves: []string{"--write", "--cache", "--output-file", "-o"}}

// checkers is the table of 0016, R-9, with the ones of 0008, R-6. `go vet` is in golang.go.
var checkers = map[string]checker{
	"eslint": {rewrites: []string{"--fix*"}, leaves: []string{"--cache", "--output-file", "-o", "--write", "--init", "--inspect-config",
		"--suppress-all", "--suppress-rule", "--prune-suppressions"}},
	"flutter analyze":      analyzer,
	"dart analyze":         analyzer,
	"ruff check":           {rewrites: []string{"--fix", "--fix-only", "--add-noqa"}, leaves: []string{"-o", "--output-file"}},
	"ruff format":          {only: []string{"--check", "--diff"}},
	"black":                {only: []string{"--check", "--diff"}},
	"isort":                {only: []string{"-c", "--check", "--check-only", "--diff"}},
	"flake8":               {leaves: []string{"--output-file", "--output"}},
	"pylint":               {leaves: []string{"--output-file", "--output"}},
	"mypy":                 {leaves: []string{"--junit-xml", "--*-report"}},
	"pyright":              {rewrites: []string{"--createstub", "--writebaseline"}},
	"prettier":             {rewrites: []string{"-w", "--write"}},
	"stylelint":            {rewrites: []string{"--fix"}, leaves: []string{"-o", "--output-file", "--cache"}, stays: "its configuration may ask stylelint to rewrite files of the project"},
	"vue-cli-service lint": {only: []string{"--no-fix"}},
}

// checkerOf finds the one a normalized command is.
func checkerOf(w []string) (c checker, ok bool) {
	if c, ok = checkers[w[0]]; !ok {
		c, ok = checkers[w[0]+" "+orderOf(w, "--config")]
	}
	return c, ok && !(w[0] == "mypy" && slices.Contains(w, installTypes))
}

// verdict says what a normalized command does as a check, and which of its options, or of the files of
// its configuration, says so.
func verdict(w []string, dir string) (is isCheck, because string) {
	if isGo(w, "vet") {
		switch {
		case !goLeavesFiles(w, nil):
			return onlyChecks, ""
		case slices.ContainsFunc(w, func(x string) bool { n := option(x); return n == "-fix" || n == "--fix" }):
			return rewritesCode, "-fix"
		}
		return leavesFile, ""
	}
	c, ok := checkerOf(w)
	if !ok {
		return notCheck, ""
	}
	has := func(ps []string) string {
		for _, x := range w[1:] {
			if n := option(x); slices.ContainsFunc(ps, func(p string) bool { return glob(p, n) }) {
				return n
			}
		}
		return ""
	}
	// Among others it counts for what it does to the code, and not to say that it only checks: it may
	// be the value of another one.
	glued := func(ps []string) string {
		for _, x := range w[1:] {
			if i := slices.IndexFunc(ps, func(p string) bool { _, ok := together(p, x); return ok }); i >= 0 {
				return ps[i]
			}
		}
		return ""
	}
	if x := cmpOr(has(c.rewrites), glued(c.rewrites)); x != "" {
		return rewritesCode, x
	}
	if c.only != nil && has(c.only) == "" {
		return rewritesCode, "without " + c.only[0]
	}
	if w[0] == "ruff" && has([]string{"--no-fix"}) == "" && orderOf(w, "--config") == "check" {
		if f := ruffFixes(w, dir); f != "" {
			return rewritesCode, "`fix = true` in " + f
		}
	}
	if x := cmpOr(has(c.leaves), glued(c.leaves)); x != "" {
		return leavesFile, x
	}
	if len(pylintFiles(w)) > 0 {
		return leavesFile, "--output-format"
	}
	return onlyChecks, ""
}

// together says whether an option of one letter is among others in one word, as in `-lw`, and what
// comes after it: in `-oout.txt`, its value.
func together(p, x string) (v string, ok bool) {
	if len(p) != 2 || p[1] == '-' || len(x) < 3 || x[0] != '-' || x[1] == '-' {
		return "", false
	}
	letters, _, _ := strings.Cut(x[1:], "=")
	i := strings.IndexByte(letters, p[1])
	if i < 0 {
		return "", false
	}
	return strings.TrimPrefix(x[i+2:], "="), true
}

// pylintFiles are the ones that its formats name, as in `--output-format=json:out.json,text`.
func pylintFiles(w []string) (fs []string) {
	if w[0] != "pylint" {
		return nil
	}
	formats := cmpOr(valueOf(w, "--output-format"), valueOf(w, "-f"))
	for _, x := range w[1:] {
		if v, ok := strings.CutPrefix(x, "-f"); ok && formats == "" {
			formats = v
		}
	}
	for f := range strings.SplitSeq(formats, ",") {
		if _, to, ok := strings.Cut(f, ":"); ok {
			fs = append(fs, to)
		}
	}
	return fs
}

// check says whether a part reads the code to say what is wrong with it, whatever else it does.
func check(w []string) bool {
	_, ok := checkerOf(w)
	return ok || isGo(w, "vet")
}

// checkLeaves are the files that a check leaves, from its folder.
func checkLeaves(w []string) (fs []string) {
	c, ok := checkerOf(w)
	if !ok {
		return nil
	}
	for i, x := range w {
		n, v, hasIt := strings.Cut(x, "=")
		if !slices.ContainsFunc(c.leaves, func(p string) bool { return glob(p, n) }) {
			for _, p := range c.leaves {
				if v, ok := together(p, x); ok {
					fs = append(fs, cmpOr(v, strings.Join(w[min(i+1, len(w)):min(i+2, len(w))], "")))
				}
			}
			continue
		}
		if !hasIt && i+1 < len(w) {
			v = w[i+1]
		}
		switch {
		case n == "--cache":
			v = cmpOr(valueOf(w, "--cache-location"), "."+w[0]+"cache")
		case strings.HasPrefix(n, "--suppress"), n == "--prune-suppressions":
			v = cmpOr(valueOf(w, "--suppressions-location"), "eslint-suppressions.json")
		case slices.Contains(asksAll, n):
			continue
		case strings.HasSuffix(n, "-report"): // mypy leaves a folder
			v = strings.TrimSuffix(v, "/") + "/"
		}
		fs = append(fs, v)
	}
	return append(fs, pylintFiles(w)...)
}

// ruffFixes is the configuration that makes `ruff check` rewrite the code, as it looks for it: the
// closest one from its folder upwards, and the ones it extends. Empty if none does (0016, D-19).
func ruffFixes(w []string, dir string) string {
	file := ""
	for i, x := range w {
		v, together := strings.CutPrefix(x, "--config=")
		if x == "--config" && i+1 < len(w) {
			v, together = w[i+1], true
		}
		if !together {
			continue
		}
		var c ruffConfig
		if _, err := toml.Decode(v, &c); err == nil { // `--config "fix = true"`
			if c.Fix != nil {
				return map[bool]string{true: "--config"}[*c.Fix]
			}
			continue
		}
		file = place(v, dir)
	}
	for d := dir; file == ""; d = filepath.Dir(d) {
		for _, n := range []string{".ruff.toml", "ruff.toml", "pyproject.toml"} {
			if c, ok := readRuff(filepath.Join(d, n)); ok && (n != "pyproject.toml" || c.is) {
				file = filepath.Join(d, n)
				break
			}
		}
		if d == filepath.Dir(d) {
			break
		}
	}
	for range 5 { // one that extends itself
		c, ok := readRuff(file)
		if !ok {
			return ""
		}
		if c.Fix != nil {
			return map[bool]string{true: filepath.Base(file)}[*c.Fix]
		}
		if c.Extend == "" {
			return ""
		}
		file = place(c.Extend, filepath.Dir(file))
	}
	return ""
}

type ruffConfig struct {
	Fix    *bool  `toml:"fix"`
	Extend string `toml:"extend"`
	is     bool   // it has something for ruff
}

func readRuff(file string) (c ruffConfig, ok bool) {
	b, err := os.ReadFile(file)
	if err != nil {
		return c, false
	}
	if filepath.Base(file) != "pyproject.toml" {
		_, err = toml.Decode(string(b), &c)
		c.is = true
		return c, err == nil
	}
	var p struct {
		Tool struct {
			Ruff *ruffConfig `toml:"ruff"`
		} `toml:"tool"`
	}
	if _, err = toml.Decode(string(b), &p); p.Tool.Ruff != nil {
		c, c.is = *p.Tool.Ruff, true
	}
	return c, err == nil
}

// Environs are the folders with the dependencies a command may use, where they really are: several
// worktrees may link to one (0016, R-2). One that is not there counts too: it may be being installed.
func Environs(argv []string, cwd, root string) (r []string) {
	add := func(d string) {
		x, err := filepath.EvalSymlinks(d)
		if err != nil {
			for range 10 { // a link to a link, or to itself
				to, err := os.Readlink(d)
				if err != nil {
					break
				}
				d = place(to, filepath.Dir(d))
			}
			if x, err = filepath.EvalSymlinks(filepath.Dir(d)); err != nil {
				return
			}
			x = filepath.Join(x, filepath.Base(d))
		}
		if !slices.Contains(r, x) {
			r = append(r, x)
		}
	}
	dirs := []string{root, cwd}
	for _, o := range parts(argv, cwd, 0) {
		dirs = append(dirs, o.dir)
		if o.environ != "" {
			add(place(o.environ, o.dir))
		}
	}
	slices.Sort(dirs)
	for _, d := range slices.Compact(dirs) {
		for _, n := range []string{"node_modules", "venv", ".venv"} {
			add(filepath.Join(d, n))
		}
	}
	return r
}

// Command are the words of a command without its variables nor the path of its programs: with others,
// it is still the same one (0016, R-6).
func Command(argv []string) (r []string) {
	_, argv = Assignments(argv)
	if len(argv) == 0 {
		return nil
	}
	levels := unwrap(argv)
	for i, x := range argv {
		switch {
		case i < levels[len(levels)-1] && isAssignment(x): // env PORT=3001 make e2e
			continue
		case slices.Contains(levels, i):
			x = base(x)
		}
		r = append(r, x)
	}
	return r
}
