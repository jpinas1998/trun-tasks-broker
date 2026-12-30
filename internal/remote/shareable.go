package remote

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"trun/internal/mirror"
	"trun/internal/recipe"
	"trun/internal/shell"
)

// This file says which installations are good for the other copies of a project (0008, R-6 to R-10).
// In doubt they are not shared: a copy could end up testing the code of another.

// Sharing is whether what a recipe installs is shared.
type Sharing struct {
	Why  string `json:"why,omitempty"`  // not, because of this
	Line string `json:"line,omitempty"` // what changes it, in [dependencies]

	apart    bool     // nor are its packages compared (R-21)
	generate []step   // what each copy generates from its own Prisma files (R-9)
	outputs  []string // and where it leaves it
}

type step struct {
	dir   string
	argv  []string
	hides bool // the script goes on although it fails
}

// ShareOf looks at the files of a project without installing anything. files are its paths.
func ShareOf(root string, files []string, r recipe.Recipe, project string, share *bool) Sharing {
	tool := func(ns ...string) bool {
		return slices.ContainsFunc(r.Steps, func(s recipe.Step) bool {
			return slices.Contains(ns, s.ToolName) || len(s.Install) > 0 && slices.Contains(ns, path.Base(s.Install[0]))
		})
	}
	const line = "share = true"
	switch {
	case project == "":
		return Sharing{Why: "the machine that sends the job has an earlier version of trun", apart: true}
	case r.Language == recipe.Dart || tool("flutter", "dart"):
		return Sharing{Why: "Dart already has a store of its own", apart: true}
	case tool("pnpm"):
		return Sharing{Why: "pnpm already has a store of its own", apart: true}
	case share != nil && !*share:
		return Sharing{Why: "the project says so, with `share = false`", Line: line, apart: true}
	}
	declared, said := r.From != "" && r.From != recipe.Detected && r.From != recipe.Remembered, share != nil
	if declared && !said {
		return Sharing{Why: "it is installed with a command of the configuration, which may read the code", Line: line}
	}
	s := Sharing{}
	for _, x := range r.Steps {
		for _, l := range x.Lockfiles {
			if p := localIn(filepath.Join(root, filepath.FromSlash(x.Dir)), l); p != "" {
				return Sharing{Why: fmt.Sprintf("%s installs a path of the project: %s", path.Join(x.Dir, l), p)}
			}
		}
		if r.Language == recipe.Python3 {
			continue
		}
		for _, p := range packagesOf(root, files, x) {
			why, gs := scriptsOf(root, p)
			if why != "" {
				if !said {
					return Sharing{Why: why, Line: line}
				}
				declared = true // what it generates is not known: its Prisma files name it
			}
			s.generate = append(s.generate, gs...)
		}
	}
	if len(s.generate) > 0 {
		outputs, why := generators(root, files)
		if why != "" && !said {
			return Sharing{Why: why, Line: line}
		}
		s.outputs, declared = outputs, declared || why != ""
	}
	if declared {
		s.generate, s.outputs = nil, nil
	}
	return s
}

var (
	reGenerator = regexp.MustCompile(`(?m)^[ \t]*generator[ \t]+[^\s{]+[ \t]*\{`)
	reSettings  = regexp.MustCompile(`(?m)^[ \t]*(provider|output)[ \t]*=[ \t]*(.*?)[ \t\r]*$`)
	reComment   = regexp.MustCompile(`(?m)(^|[ \t])//.*$`)
	ofPrisma    = []string{"prisma-client", "prisma-client-js"}
)

// generators are the folders where Prisma leaves the code it makes from its files, empty for the one it
// uses if nothing is said, in node_modules; and why that code may
// depend on something else: any other generator may read files that trun does not know.
func generators(root string, files []string) (outputs []string, why string) {
	for _, f := range files {
		if !strings.HasSuffix(f, ".prisma") {
			continue
		}
		b, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(f)))
		s := reComment.ReplaceAllString(string(b), "")
		for _, at := range reGenerator.FindAllStringIndex(s, -1) {
			block, _, _ := strings.Cut(s[at[1]:], "}")
			provider, output := "", ""
			for _, m := range reSettings.FindAllStringSubmatch(block, -1) {
				v, err := strconv.Unquote(m[2])
				switch {
				case m[1] == "provider":
					provider = cmp.Or(v, m[2])
				case err != nil || filepath.IsAbs(v):
					return nil, fmt.Sprintf("%s generates its code in a folder that is not known (%s)", f, m[2])
				default:
					output = path.Join(path.Dir(f), filepath.ToSlash(v))
				}
			}
			outputs = append(outputs, output)
			if !slices.Contains(ofPrisma, provider) {
				return nil, fmt.Sprintf("%s generates with something that is not of Prisma (%s)", f, provider)
			}
		}
	}
	return outputs, ""
}

// npmLock is what matters here of a package-lock.json: its keys are the folders of what it installs.
type npmLock struct {
	Packages map[string]struct {
		Resolved any  `json:"resolved"`
		Link     bool `json:"link"`
	} `json:"packages"`
}

func readLock(dir string, s recipe.Step) (l npmLock, ok bool) {
	for _, n := range s.Lockfiles {
		if b := path.Base(n); b == "package-lock.json" || b == "npm-shrinkwrap.json" {
			b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(n)))
			return l, err == nil && json.Unmarshal(b, &l) == nil && len(l.Packages) > 0
		}
	}
	return l, false
}

// A path of the project, as each package manager writes it.
var local = map[string]*regexp.Regexp{
	"uv.lock":      regexp.MustCompile(`(?m)source = \{ ((?:editable|directory|path|registry) = "[^"]*")`),
	"poetry.lock":  regexp.MustCompile(`(?m)^(type = "(?:directory|file)")`),
	"Pipfile.lock": regexp.MustCompile(`("(?:path|file)": "[^"]*")`),
	"yarn.lock":    regexp.MustCompile(`(?m)^"?(\S+@file:[^",:#]*)`),   // it copies them; the ones with link: or portal: are links
	"package.json": regexp.MustCompile(`"[^"]+"\s*:\s*"(file:[^"]*)"`), // with no lockfile
	".txt":         regexp.MustCompile(`(?m)^\s*((?:-e|--editable|-f|--find-links|-i|--index-url|--extra-index-url)[ =].*|\.{0,2}/.*|\.|\S+\s*@\s*file:.*|file:.*)$`),
}

// localIn is the package that a lockfile takes from a path and would be left copied, or pointing to
// the copy (R-6 and R-7).
func localIn(dir, name string) string {
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
	if err != nil {
		return ""
	}
	if l, ok := readLock(dir, recipe.Step{Lockfiles: []string{name}}); ok {
		for _, k := range sortedKeys(l.Packages) {
			if to, _ := l.Packages[k].Resolved.(string); strings.HasPrefix(to, "file:") && !l.Packages[k].Link {
				return to
			}
		}
		return ""
	}
	re := local[path.Base(name)]
	if re == nil {
		re = local[path.Ext(name)]
	}
	if n := path.Base(name); n == "package-lock.json" || n == "npm-shrinkwrap.json" { // of an old npm, which does not say if it is a link
		re = regexp.MustCompile(`"(file:[^"]*)"`)
	}
	if re == nil {
		return ""
	}
	for _, m := range re.FindAllSubmatch(b, -1) {
		if x := strings.TrimSpace(string(m[1])); !strings.Contains(x, "://") || strings.Contains(x, "file:") { // `-e git+https://…` is not of the project
			return x
		}
	}
	return ""
}

func sortedKeys[V any](m map[string]V) (r []string) {
	for k := range m {
		r = append(r, k)
	}
	slices.Sort(r)
	return r
}

// packagesOf are the folders whose package.json is installed: that of the step and its workspaces.
func packagesOf(root string, files []string, s recipe.Step) (r []string) {
	dir := path.Clean(filepath.ToSlash(s.Dir))
	r = []string{dir}
	if l, ok := readLock(filepath.Join(root, filepath.FromSlash(dir)), s); ok {
		for _, k := range sortedKeys(l.Packages) {
			if k != "" && !strings.Contains("/"+k+"/", "/node_modules/") {
				r = append(r, path.Join(dir, k))
			}
		}
		return r
	}
	var p struct {
		Workspaces json.RawMessage `json:"workspaces"`
	}
	b, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(dir), "package.json"))
	_ = json.Unmarshal(b, &p)
	if len(p.Workspaces) == 0 && !bytes.Contains(b, []byte(`"link:`)) && !bytes.Contains(b, []byte(`"portal:`)) {
		return r
	}
	for _, f := range files { // which ones is not said anywhere else: all of them
		if d := path.Dir(f); path.Base(f) == "package.json" && !slices.Contains(r, d) {
			r = append(r, d)
		}
	}
	return r
}

// onInstalling are the scripts of its own that a package runs when it is installed (R-8).
var onInstalling = []string{"preinstall", "install", "postinstall", "prepublish", "preprepare", "prepare", "postprepare", "predependencies", "dependencies", "postdependencies"}

// scriptsOf says why the scripts of a package of the project may read its code, or what they
// generate if they are known.
func scriptsOf(root, dir string) (why string, generate []step) {
	in, name := filepath.Join(root, filepath.FromSlash(dir)), path.Join(dir, "package.json")
	if _, err := os.Stat(filepath.Join(in, "binding.gyp")); err == nil {
		return path.Join(dir, "binding.gyp") + " is compiled when it is installed", nil
	}
	b, err := os.ReadFile(filepath.Join(in, "package.json"))
	if os.IsNotExist(err) {
		return "", nil
	}
	var p struct {
		Scripts map[string]any `json:"scripts"`
	}
	if err != nil || json.Unmarshal(b, &p) != nil {
		return name + " cannot be read", nil
	}
	for _, n := range onInstalling {
		s, ok := p.Scripts[n].(string)
		if !ok || strings.TrimSpace(s) == "" {
			continue
		}
		gs, known := knownScript(s)
		if !known {
			return fmt.Sprintf("%s runs a script of its own when it is installed (%s: %s)", name, n, s), nil
		}
		for _, g := range gs {
			g.dir = dir
			generate = append(generate, g)
		}
	}
	return "", generate
}

// harmless are the options that do not name a path.
var harmless = map[string][]string{
	"prisma":        {"--no-hints", "--no-engine", "--allow-no-models", "--require-models", "--data-proxy", "--accelerate"},
	"patch-package": {"--error-on-fail", "--error-on-warn", "--use-yarn"},
}

// knownScript says whether a script does not read the code of the project; and, of what it runs,
// what generates code from the Prisma files.
func knownScript(line string) (generate []step, ok bool) {
	for part := range strings.SplitSeq(line, "&&") {
		part = strings.TrimSpace(part)
		hides := false
		for _, whatever := range []string{"|| true", "|| :", "|| exit 0"} {
			if x, had := strings.CutSuffix(part, whatever); had {
				part, hides = strings.TrimSpace(x), true
				break
			}
		}
		ws, plain := shell.Split(part)
		if !plain || len(ws) == 0 || strings.Contains(strings.Fields(part)[0], "=") {
			return nil, false
		}
		if ws[0] == "npx" {
			if ws = ws[1:]; len(ws) > 0 && (ws[0] == "--no-install" || ws[0] == "--no") {
				ws = ws[1:]
			}
			if len(ws) == 0 {
				return nil, false
			}
		}
		only := func(options []string) bool {
			return !slices.ContainsFunc(options, func(o string) bool { return !slices.Contains(harmless[ws[0]], o) })
		}
		switch {
		case ws[0] == "husky", ws[0] == "git" && len(ws) > 1 && ws[1] == "config", ws[0] == "patch-package" && only(ws[1:]):
		case ws[0] == "prisma" && len(ws) > 1 && ws[1] == "generate" && only(ws[2:]):
			generate = append(generate, step{argv: ws})
		default:
			return nil, false
		}
		for i := range generate { // `a && b || true` also hides that a fails
			generate[i].hides = generate[i].hides || hides
		}
	}
	return generate, true
}

// tied says why what has just been installed in a copy is no good for another: it points to it, or
// it carries inside something of its code (R-6 and R-7). folder is the copy, without links.
//
// pythons are the Python environments there are, whoever made them: `install` of the configuration may
// have, and nothing says it before.
func tied(folder string, r recipe.Recipe, left []string) (pythons []string, why string) {
	for _, n := range left {
		_ = filepath.WalkDir(filepath.Join(folder, filepath.FromSlash(n)), func(f string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(folder, f)
			switch {
			case d.Name() == "pyvenv.cfg":
				pythons = append(pythons, path.Dir(filepath.ToSlash(rel)))
			case d.Name() == "conda-meta" && d.IsDir():
				why = filepath.Dir(rel) + " is an environment of conda, which carries the path of its copy"
			case d.Type()&fs.ModeSymlink != 0:
				if to, err := os.Readlink(f); err == nil && filepath.IsAbs(to) && inside(folder, to) {
					why = rel + " is a link with the whole path of its copy"
				}
			}
			if why != "" {
				return filepath.SkipAll
			}
			return nil
		})
		if why != "" {
			return nil, why
		}
	}
	for _, s := range r.Steps {
		if l, ok := readLock(filepath.Join(folder, filepath.FromSlash(s.Dir)), s); ok {
			for _, k := range sortedKeys(l.Packages) {
				st, err := os.Lstat(filepath.Join(folder, filepath.FromSlash(s.Dir), filepath.FromSlash(k)))
				if l.Packages[k].Link && err == nil && st.Mode()&fs.ModeSymlink == 0 {
					return nil, k + " is a copy of a folder of the project"
				}
			}
		}
	}
	all := pythons
	if r.Python != nil && !slices.Contains(all, path.Clean(r.Python.Path)) {
		all = append(slices.Clone(all), path.Clean(r.Python.Path))
	}
	for _, p := range all {
		if why := tiedPython(folder, p); why != "" {
			return nil, why
		}
	}
	return pythons, ""
}

func tiedPython(folder, python string) string {
	environ := filepath.Join(folder, filepath.FromSlash(python))
	for _, pattern := range []string{"*.pth", "*.egg-link", "*.dist-info/direct_url.json"} {
		fs, _ := filepath.Glob(filepath.Join(mirror.Literal(environ), "lib", "python*", "site-packages", pattern))
		for _, f := range fs {
			b, _ := os.ReadFile(f)
			if path.Base(pattern) == "direct_url.json" && bytes.Contains(b, []byte(`"file:`)) || bytes.Contains(b, []byte(folder)) {
				n, _, _ := strings.Cut(filepath.Base(filepath.Dir(f)), "-")
				if path.Base(pattern) != "direct_url.json" {
					n = filepath.Base(f)
				}
				return n + " is installed from a path of the project"
			}
		}
	}
	es, _ := os.ReadDir(filepath.Join(environ, "bin"))
	for _, x := range es {
		if b, err := readBin(filepath.Join(environ, "bin"), x); err == nil && bytes.Contains(b, []byte(folder)) && isBinary(b) {
			return path.Join(python, "bin", x.Name()) + " carries inside the path of its copy"
		}
	}
	return ""
}

// inside says whether a path is in a folder, or is the folder itself.
func inside(folder, p string) bool {
	rel, err := filepath.Rel(folder, p)
	return err == nil && filepath.IsLocal(rel)
}

func isBinary(b []byte) bool { return bytes.IndexByte(b, 0) >= 0 }

func readBin(dir string, x fs.DirEntry) ([]byte, error) {
	if !x.Type().IsRegular() {
		return nil, fs.ErrInvalid
	}
	return os.ReadFile(filepath.Join(dir, x.Name()))
}

// rehome makes the Python environments that were made in one copy those of another: each carries its own
// path in its settings and in the programs of its bin (R-6). at is where name is now, one of the paths
// that were left; git may track something in there, and then the environment comes in several.
func rehome(at, name string, pythons []string, from, to string) error {
	var files []string
	place := func(n string) string {
		if rel, err := filepath.Rel(path.Clean(name), n); err == nil && filepath.IsLocal(rel) {
			return filepath.Join(at, rel)
		}
		return ""
	}
	for _, p := range pythons {
		if f := place(path.Join(p, "pyvenv.cfg")); f != "" {
			files = append(files, f)
		}
		bin := path.Join(p, "bin")
		if path.Dir(path.Clean(name)) == bin {
			if st, err := os.Lstat(at); err == nil && st.Mode().IsRegular() {
				files = append(files, at)
			}
		}
		if d := place(bin); d != "" {
			es, err := os.ReadDir(d)
			if err != nil && !os.IsNotExist(err) { // it comes in another of the paths
				return err
			}
			for _, x := range es {
				if x.Type().IsRegular() {
					files = append(files, filepath.Join(d, x.Name()))
				}
			}
		}
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		if isBinary(b) || !bytes.Contains(b, []byte(from)) {
			continue
		}
		st, err := os.Stat(f)
		if err != nil {
			return err
		}
		if err := os.Chmod(f, st.Mode()|0o200); err != nil {
			return err
		}
		if err := os.WriteFile(f, bytes.ReplaceAll(b, []byte(from), []byte(to)), st.Mode()); err != nil {
			return err
		}
		if err := os.Chmod(f, st.Mode()); err != nil {
			return err
		}
	}
	return nil
}
