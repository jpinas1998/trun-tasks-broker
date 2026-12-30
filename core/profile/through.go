package profile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// This file knows the programs that launch another one with a version of their own: fvm, with the
// Flutter a project pins, and node, with a program of node_modules (0008).

// ofPackages are the files of a package that are its program.
var ofPackages = map[string]string{"typescript/bin/tsc": "tsc", "vue-tsc/bin/vue-tsc.js": "vue-tsc", "vitest/vitest.mjs": "vitest", "jest/bin/jest.js": "jest",
	"@playwright/test/cli.js": "playwright", "playwright/cli.js": "playwright", "vite/bin/vite.js": "vite", "next/dist/bin/next": "next", "eslint/bin/eslint.js": "eslint"}

// ofModules says which program a file of node_modules is; empty if trun does not know it.
func ofModules(file string) string {
	const in = "/node_modules/"
	file = "/" + filepath.ToSlash(file)
	i := strings.LastIndex(file, in)
	if i < 0 {
		return ""
	}
	file = file[i+len(in):]
	if n, ok := strings.CutPrefix(file, ".bin/"); ok && slices.Contains(binaries, n) {
		return n
	}
	return ofPackages[file]
}

// envFiles are the options of node, and of uv, that read variables from a file.
var envFiles = []string{"--env-file", "--env-file-if-exists"}

// ofNode says whether its own options make node wait for something of this machine, a change or a
// debugger, or leave a profile of its own (R-5).
func ofNode(options []string) bool {
	return slices.ContainsFunc(options, func(x string) bool {
		return slices.ContainsFunc([]string{"--watch", "--inspect", "--prof", "--cpu-prof", "--heap-prof", "--heapsnapshot"}, func(p string) bool { return strings.HasPrefix(x, p) })
	})
}

// EnvFiles are the files a command asks node, or uv, to read variables from (R-5).
func EnvFiles(argv []string, cwd string) (r []string) {
	for _, o := range parts(argv, cwd, 0) {
		for i, x := range o.before {
			n, v, together := strings.Cut(x, "=")
			if !slices.Contains(envFiles, n) {
				continue
			}
			if !together && i+1 < len(o.before) {
				v = o.before[i+1]
			}
			v = place(v, o.dir)
			if _, err := os.Stat(v); err != nil && n != "--env-file" {
				continue // with -if-exists, neither here nor there
			}
			r = append(r, v)
		}
	}
	return r
}

// check says whether a part only reads the code to say what is wrong with it, and whether one of
// its options makes it write something (R-6).
func check(w []string) (is, writes bool) {
	if isGo(w, "vet") {
		return true, goLeavesFiles(w, nil)
	}
	is = w[0] == "eslint" || (w[0] == "flutter" || w[0] == "dart") && len(w) > 1 && w[1] == "analyze"
	return is, is && slices.ContainsFunc(w[1:], func(x string) bool {
		n := option(x)
		return strings.HasPrefix(n, "--fix") || slices.Contains([]string{"--cache", "--output-file", "-o", "--write", "--init", "--inspect-config", "--suppress-all", "--suppress-rule", "--prune-suppressions"}, n)
	})
}

func onlyReads(w []string) bool { is, writes := check(w); return is && !writes }

// Fvm are the folders a command starts fvm from to launch something else with the Flutter of the
// project; empty if it does not (R-3).
func Fvm(argv []string, cwd string) (r []string) {
	for _, o := range parts(argv, cwd, 0) {
		if o.fvm != "" && !slices.Contains(r, o.fvm) {
			r = append(r, o.fvm)
		}
	}
	return r
}

// onDevice says whether a test of Flutter names a device, or the folder of the ones that need it.
func onDevice(word []string) bool {
	for i, x := range word {
		if x = option(x); strings.HasPrefix(x, "-d") || x == "--device-id" { // -d linux and -dlinux
			return true
		}
		named := i > 0 && slices.Contains([]string{"--name", "-n", "--plain-name", "-N", "--tags", "-t", "--exclude-tags", "-x"}, word[i-1])
		if !named && slices.Contains(strings.Split(filepath.ToSlash(x), "/"), "integration_test") {
			return true
		}
	}
	return false
}

// OnDevice says whether a command has a test of Flutter that needs a device of the machine (R-1).
func OnDevice(argv []string, cwd string) bool {
	return slices.ContainsFunc(parts(argv, cwd, 0), func(o part) bool {
		_, kind, alone := what(o, normalize(o.word))
		return base(o.word[0]) == "flutter" && kind == Test && !alone
	})
}

// Pin is the version of Flutter a project asks fvm for.
type Pin struct {
	File    string // the .fvmrc it comes from; empty if there is none
	Says    string // as it is written: it may be the name of a channel
	Version string // empty if what it says is not a plain number
}

var plainNumber = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// Pinned looks for the version in the closest .fvmrc, from the folder fvm starts from upwards, without
// leaving the project (R-3).
func Pinned(dir, root string) (p Pin) {
	for d := dir; inside(d, root); d = filepath.Dir(d) {
		f := filepath.Join(d, ".fvmrc")
		if b, err := os.ReadFile(f); err == nil {
			var c struct {
				Flutter string `json:"flutter"`
			}
			_ = json.Unmarshal(b, &c)
			if p.File, p.Says = f, c.Flutter; plainNumber.MatchString(c.Flutter) {
				p.Version = c.Flutter
			}
			return p
		}
		if d == root || d == filepath.Dir(d) {
			break
		}
	}
	return p
}

// FlutterTool is the name a machine announces a version of Flutter with, as python3.12.
func FlutterTool(version string) string { return "flutter" + version }
