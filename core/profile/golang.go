package profile

import (
	"bytes"
	"cmp"
	"go/build"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

// This file knows what `go test` and `go vet` leave behind, and what a module of Go needs that is
// not in its project (0014).

// goLeaves are the options of `go test` that leave something trun does not bring back, or that run
// another program, or measure (R-3); goVetLeaves, the ones of `go vet` (R-6).
var (
	goLeaves    = []string{"c", "o", "bench", "fuzz", "exec", "toolexec", "outputdir", "gocoverdir", "artifacts", "trace", "cpuprofile", "memprofile", "blockprofile", "mutexprofile"}
	goVetLeaves = []string{"fix", "vettool", "toolexec"}
)

// goOptions goes over the options of a go command: their name without dashes nor `test.`, and their
// value, or the next word if it is not in the same one. args says that it comes after -args, and is
// for the program of the tests.
func goOptions(w []string, see func(name, value string, args bool)) {
	args := false
	for i, x := range w {
		if !strings.HasPrefix(x, "-") || x == "-" || x == "--" {
			continue
		}
		n, v, together := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(x, "-"), "-"), "=")
		if n == "args" && !args {
			args = true
			continue
		}
		if !together && i+1 < len(w) {
			v = w[i+1]
		}
		see(strings.TrimPrefix(n, "test."), v, args)
	}
}

func isGo(w []string, sub string) bool { return w[0] == "go" && len(w) > 1 && w[1] == sub }

// goLeavesFiles says whether a normalized go command leaves files that trun does not know, or can do
// anything because it runs another program. The GOFLAGS it is launched with are options too, and so
// are, after -args, the ones the program of the tests understands on its own (R-3).
func goLeavesFiles(w, vars []string) (leaves bool) {
	which := goLeaves
	if isGo(w, "vet") {
		which = goVetLeaves
	}
	if f := goFlags(vars); len(f) > 0 {
		leaves = goLeavesFiles(append([]string{"go", w[1]}, f...), nil) || isGo(w, "test") && slices.ContainsFunc(f, func(x string) bool { return strings.Contains(x, "-coverprofile") })
	}
	if i := slices.IndexFunc(w, isArgs); i > 0 && isGo(w, "test") {
		leaves = leaves || slices.ContainsFunc(w[i:], func(x string) bool {
			n, _, _ := strings.Cut(strings.TrimLeft(x, "-"), "=")
			n, own := strings.CutPrefix(n, "test.")
			return own && x[0] == '-' && (n == "coverprofile" || slices.Contains(which, n))
		})
	}
	goOptions(w, func(n, v string, args bool) {
		leaves = leaves || !args && (slices.Contains(which, n) && v != "false" || n == "mod" && v == "mod")
	})
	return leaves
}

// valueIn is the last value of a variable in a list of NAME=value, as it is; empty if it is not there.
func valueIn(vars []string, name string) (v string) {
	for _, x := range vars {
		if s, ok := strings.CutPrefix(x, name+"="); ok {
			v = s
		}
	}
	return v
}

func sets(vars []string, name string) bool {
	return slices.ContainsFunc(vars, func(x string) bool { return strings.HasPrefix(x, name+"=") })
}

// goFlags are the options of a GOFLAGS, as go reads them: one with spaces goes whole between quotes.
func goFlags(vars []string) (r []string) {
	for v := strings.TrimSpace(valueIn(vars, "GOFLAGS")); v != ""; v = strings.TrimSpace(v) {
		if i := strings.IndexByte(v[1:], v[0]); (v[0] == '"' || v[0] == '\'') && i >= 0 {
			r, v = append(r, v[1:i+1]), v[i+2:]
			continue
		}
		n := len(v)
		if i := strings.IndexAny(v, " \t\n"); i > 0 {
			n = i
		}
		r, v = append(r, v[:n]), v[n:]
	}
	return r
}

// goRewrites is the option, or the variable, that makes the tests of Go rewrite the files they
// compare with; empty if there is none (R-4).
func goRewrites(w, vars []string) (which string) {
	goOptions(w, func(n, v string, _ bool) {
		if which == "" && strings.HasPrefix(n, "update") && v != "false" {
			which = "-" + n
		}
	})
	for _, x := range vars {
		if n, v, _ := strings.Cut(x, "="); which == "" && strings.Contains(n, "UPDATE") && !slices.Contains([]string{"", "0", "false", "no", "off"}, strings.ToLower(v)) {
			which = x
		}
	}
	return which
}

// GoMeasures says whether a command runs benchmarks of Go: two machines do not compare (R-3).
func GoMeasures(argv, vars []string, cwd string) bool {
	return slices.ContainsFunc(goParts(argv, cwd), func(o part) (is bool) {
		w := normalize(o.word)
		if !isGo(w, "test") {
			return false
		}
		if i := slices.IndexFunc(w, isArgs); i > 0 && slices.ContainsFunc(w[i:], func(x string) bool { return strings.TrimLeft(strings.SplitN(x, "=", 2)[0], "-") == "test.bench" }) {
			return true
		}
		goOptions(slices.Concat(goFlags(slices.Concat(vars, o.vars)), w), func(n, v string, args bool) { is = is || n == "bench" && !args && v != "" && v != "^$" })
		return is
	})
}

func isArgs(x string) bool { return x == "-args" || x == "--args" }

// goC finds the -C of a go command, which goes first, before its name or after it: where it is, how
// many words it takes and its folder.
func goC(w []string) (at, size int, dir string) {
	for i := 1; i < min(len(w), 3); i++ {
		x, option := strings.CutPrefix(w[i], "-")
		if !option {
			continue
		}
		n, v, together := strings.Cut(strings.TrimPrefix(x, "-"), "=")
		switch {
		case n != "C":
			return 0, 0, ""
		case together || i+1 == len(w):
			return i, 1, v
		}
		return i, 2, w[i+1]
	}
	return 0, 0, ""
}

// goDir is the folder a command works in, if it is one of go with its -C (R-1).
func goDir(a []string, cwd string) string {
	if base(a[0]) == "go" {
		if _, n, d := goC(a); n > 0 {
			return place(d, cwd)
		}
	}
	return cwd
}

func withoutC(w []string) []string {
	at, n, _ := goC(w)
	return slices.Concat(w[:at], w[at+n:])
}

// LeavesUnknown says whether a `go test` or a `go vet` leaves files that trun does not know (R-3).
func LeavesUnknown(argv, vars []string, cwd string) bool {
	return slices.ContainsFunc(goParts(argv, cwd), func(o part) bool {
		w := normalize(o.word)
		return (isGo(w, "test") || isGo(w, "vet")) && (goInside(o.vars) || goLeavesFiles(w, slices.Concat(vars, o.vars)))
	})
}

// goInside says whether the GOFLAGS are set further in than the start of the command, as in a `sh -c`
// or an npm script: the ones trun adds would not reach it (R-3).
func goInside(vars []string) bool { return sets(vars, "GOFLAGS") }

// goParts are the commands of Go inside a command, with what is exported before them.
func goParts(argv []string, cwd string) (r []part) {
	var exported []string
	for _, o := range parts(argv, cwd, 0) {
		switch base(o.word[0]) {
		case "export":
			exported = append(exported, o.word[1:]...)
		case "go":
			o.vars = slices.Concat(exported, o.vars)
			r = append(r, o)
		}
	}
	return r
}

// GoVars are the variables a command of Go runs with, besides its own; none if it is not one. When it
// is repeated, its tests run again: go would give back the result it keeps (R-11). On another machine,
// the GOFLAGS and the GOWORK of that one do not count (R-9): a blank one is what go takes as set, and
// not an empty one.
func GoVars(argv, vars, settings []string, cwd string, repeated, away bool) (r []string) {
	if len(goParts(argv, cwd)) == 0 {
		return nil
	}
	of := func(n string) string { return cmp.Or(valueIn(vars, n), valueIn(settings, n)) } // an empty one is as none
	flags := of("GOFLAGS")
	if repeated { // in front: what it says of its own is still what counts, and does not come from what go keeps either
		flags = strings.TrimSpace("-count=1 " + flags)
	}
	if repeated || away {
		r = append(r, "GOFLAGS="+cmp.Or(flags, " "))
	}
	if away {
		r = append(r, "GOWORK="+cmp.Or(of("GOWORK"), "auto"))
	}
	return r
}

// Go says whether there is some command of Go in it.
func Go(argv []string, cwd string) bool { return len(goParts(argv, cwd)) > 0 }

// GoSettings are the GOFLAGS and the GOWORK a command gets from its machine: the ones of the
// terminal, over the ones kept with `go env -w`. The ones the command says are not there, nor the
// ones that change nothing.
func GoSettings(env, vars []string) (r []string) {
	f := valueIn(slices.Concat(env, vars), "GOENV")
	if d, err := os.UserConfigDir(); f == "" && err == nil {
		f = filepath.Join(d, "go", "env")
	}
	b, _ := os.ReadFile(f) // with GOENV=off there is none
	kept := strings.Split(string(b), "\n")
	for _, n := range []string{"GOFLAGS", "GOWORK"} {
		v := valueIn(env, n)
		if sets(vars, n) { // an empty one takes the place of the one of the terminal, and not of the kept one
			v = valueIn(vars, n)
		}
		if v == "" {
			v = strings.TrimSpace(valueIn(kept, n))
		} else if sets(vars, n) {
			continue
		}
		if strings.TrimSpace(v) != "" && (n != "GOWORK" || v != "auto") {
			r = append(r, n+"="+v)
		}
	}
	return r
}

// GoModule is what a command of Go needs besides its folder.
type GoModule struct {
	Lost  string   // the setting of this machine it would not have there (R-9)
	Why   string   // it needs something out of the project; empty if it does not
	Files []string // its go.work, and the folders of the project it uses: git must not ignore them
	Needs []string // the system and the processor its files are for; none if they are the same on all (R-10)
	C     bool     // it has files that go leaves out, without saying so, if there is no compiler of C (R-10)
}

// Module looks at the go.mod and the go.work that a command of Go uses (R-8), at which of the settings
// that do not travel, lost, it would miss (R-9) and at the machines its files are for (R-10).
func Module(argv, vars, lost []string, cwd, root string) (m GoModule) {
	for _, o := range goParts(argv, cwd) {
		o.vars = slices.Concat(vars, o.vars)
		for _, s := range lost {
			n, v, _ := strings.Cut(s, "=")
			if m.Lost == "" && valueIn(o.vars, n) == "" && (s != "GOWORK=off" || upwards(o.dir, "go.work") != "") {
				m.Lost = "it uses the " + n + " of this machine: " + v
			}
		}
		mods := []string{}
		if f := upwards(o.dir, "go.mod"); f != "" {
			mods = append(mods, f)
		}
		if f := workOf(o); f != "" {
			if !inside(f, root) {
				return GoModule{Why: "its go.work is out of the project: " + f}
			}
			m.Files = append(m.Files, f)
			for _, d := range directives(f, "use") {
				d = place(d, filepath.Dir(f))
				if d != root {
					m.Files = append(m.Files, d)
				}
				if x := filepath.Join(d, "go.mod"); !slices.Contains(mods, x) {
					mods = append(mods, x)
				}
			}
			mods = append(mods, f) // it can have its own replace
		}
		for _, f := range mods {
			if !inside(f, root) || perConn(filepath.Dir(f), root) {
				return GoModule{Why: "its " + filepath.Base(f) + " is out of the project: " + f}
			}
			for _, r := range directives(f, "replace") {
				_, to, _ := strings.Cut(r, "=>")
				to = strings.Trim(strings.TrimSpace(to), "\"`")
				if !strings.HasPrefix(to, "./") && !strings.HasPrefix(to, "../") && !filepath.IsAbs(to) && to != "." && to != ".." {
					continue // another module, with its version
				}
				d := place(to, filepath.Dir(f))
				if !inside(d, root) || perConn(d, root) {
					return GoModule{Why: "its " + filepath.Base(f) + " uses a folder out of the project: " + to}
				}
				m.Files = append(m.Files, d)
				mods = append(mods, filepath.Join(d, "go.mod"))
			}
		}
		if w := normalize(o.word); !isGo(w, "test") && !isGo(w, "vet") {
			continue
		}
		tags := []string{}
		goOptions(slices.Concat(goFlags(o.vars), o.word), func(n, v string, args bool) {
			if n == "tags" && !args {
				tags = strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' })
			}
		})
		seen := map[string]bool{}
		for _, f := range mods {
			if d := filepath.Dir(f); !seen[d] {
				seen[d] = true
				m.look(d, tags)
			}
		}
	}
	return m
}

var usesC = regexp.MustCompile(`(?m)^\s*(?:import\s*\(?\s*)?"C"\s*(?:$|[;)/])`)

// look goes over the files of a module that this machine builds: which ones another system, or
// another processor, would leave out without saying so, and which ones need the compiler of C (R-10).
func (m *GoModule) look(dir string, tags []string) {
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		dir = r
	}
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		return // the folder of a go.work, or one that is not there
	}
	const mac, linux, arm, intel = "darwin", "linux", "arm64", "amd64"
	so, cpu := map[string]string{mac: linux, linux: mac}[runtime.GOOS], map[string]string{arm: intel, intel: arm}[runtime.GOARCH]
	_ = filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		n := e.Name()
		switch {
		case e.IsDir() && p != dir:
			if _, err := os.Stat(filepath.Join(p, "go.mod")); err == nil || n[0] == '.' || n[0] == '_' || n == "testdata" || n == "vendor" || n == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		case e.IsDir() || !strings.HasSuffix(n, ".go"):
			return nil
		}
		text, _ := os.ReadFile(p)
		withC := bytes.Contains(text, []byte(`"C"`)) && usesC.Match(text)
		ofTests := strings.HasSuffix(n, "_test.go") || bytes.Contains(text, []byte(`"testing"`)) // also what helps them
		asks := func(what string) bool { return ofTests && bytes.Contains(text, []byte(what)) }
		if !bytes.Contains(text, []byte("//go:build")) && !bytes.Contains(text, []byte("+build")) && !strings.Contains(strings.TrimSuffix(n, "_test.go"), "_") && !asks("runtime.GO") && !withC {
			return nil // nearly all of them: they are for any machine
		}
		built := func(so, cpu string, c bool) bool {
			x := build.Default
			x.GOOS, x.GOARCH, x.CgoEnabled, x.BuildTags = so, cpu, c, tags
			x.OpenFile = func(string) (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(text)), nil }
			is, _ := x.MatchFile(filepath.Dir(p), n)
			return is
		}
		if !built(runtime.GOOS, runtime.GOARCH, true) {
			return nil
		}
		onSystem, onProcessor := !built(so, runtime.GOARCH, true) || asks("runtime.GOOS"), !built(runtime.GOOS, cpu, true) || asks("runtime.GOARCH")
		if onSystem || !onProcessor && !built(so, cpu, true) {
			m.needs(map[string]string{mac: "macos"}[runtime.GOOS], runtime.GOOS)
		}
		if onProcessor {
			m.needs(runtime.GOARCH)
		}
		m.C = m.C || !built(runtime.GOOS, runtime.GOARCH, false) || withC
		return nil
	})
}

// needs notes down the first name that is not empty, once.
func (m *GoModule) needs(names ...string) {
	if n := cmp.Or(names...); !slices.Contains(m.Needs, n) {
		m.Needs = append(m.Needs, n)
	}
}

// workOf is the go.work a command uses: the closest one upwards, also out of the project, unless the
// command says another one, or none.
func workOf(o part) string {
	switch f := valueIn(o.vars, "GOWORK"); f {
	case "off":
		return ""
	case "", "auto":
		return upwards(o.dir, "go.work")
	default:
		return place(f, o.dir)
	}
}

func upwards(dir, name string) string {
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		if st, err := os.Stat(filepath.Join(d, name)); err == nil && !st.IsDir() {
			return filepath.Join(d, name)
		}
		if d == filepath.Dir(d) {
			return ""
		}
	}
}

// directives are the values of one directive of a go.mod or a go.work, alone or in a block.
func directives(file, name string) (r []string) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	block := false
	for l := range strings.Lines(string(b)) {
		l, _, _ = strings.Cut(l, "//")
		l = strings.TrimSpace(l)
		switch rest, ok := strings.CutPrefix(l, name); {
		case block && l == ")":
			block = false
		case block && l != "":
			r = append(r, strings.Trim(l, "\"`"))
		case ok && strings.TrimSpace(rest) == "(":
			block = true
		case ok && strings.HasPrefix(rest, " ") || ok && strings.HasPrefix(rest, "\t"):
			r = append(r, strings.Trim(strings.TrimSpace(rest), "\"`"))
		}
	}
	return r
}
