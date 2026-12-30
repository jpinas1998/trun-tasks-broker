package recipe

import (
	"bufio"
	"bytes"
	"cmp"
	"math/bits"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Python is the environment there is here, which is the one that is made there (R-5).
type Python struct {
	Version string `json:"version,omitempty"` // "3.14"; empty if there is none here to look at
	Path    string `json:"path"`              // relative to the project
}

// environs are the names a Python environment is looked for under when the command names none.
var environs = []string{".venv", "venv"}

// closest is the environment of the folder dir or of one above it, without leaving the project.
func closest(dir, root string) string {
	for d := dir; ; d = filepath.Dir(d) {
		for _, n := range environs {
			if isEnviron(filepath.Join(d, n)) {
				return filepath.Join(d, n)
			}
		}
		if d == root || d == filepath.Dir(d) || !strings.HasPrefix(d, root) {
			return ""
		}
	}
}

func isEnviron(d string) bool { _, err := os.Stat(filepath.Join(d, "pyvenv.cfg")); return err == nil }

var reVersion = regexp.MustCompile(`(?m)^\s*version(?:_info)?\s*=\s*(\d+\.\d+)`)

// versionOf an environment, without the last number.
func versionOf(environ string) string {
	b, _ := os.ReadFile(filepath.Join(environ, "pyvenv.cfg"))
	if m := reVersion.FindSubmatch(b); m != nil {
		return string(m[1])
	}
	return ""
}

// wanted is a package that a file or another package asks for.
type wanted struct {
	name    string
	extras  []string
	version string // the exact one, if it says it
	extra   string // it is only asked for with that extra
	some    bool   // only on some systems or versions: that it is not here means nothing
}

// pkg is one installed here.
type pkg struct {
	version string
	asks    []wanted
	local   bool // it was installed from a folder, such as the project itself
}

var (
	reName   = regexp.MustCompile(`^([A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9])?)\s*(?:\[([^\]]*)\])?\s*(.*)$`)
	reSep    = regexp.MustCompile(`[-_.]+`)
	reExact  = regexp.MustCompile(`^\(?\s*===?\s*([^\s,;*)]+)\s*\)?\s*$`)
	reExtra  = regexp.MustCompile(`extra\s*==\s*['"]([^'"]+)['"]`)
	reMarker = regexp.MustCompile(`sys_platform|platform_|os_name|python_version|python_full_version|implementation_name`)
	reEgg    = regexp.MustCompile(`[#&]egg=([A-Za-z0-9._-]+)`)
)

func normal(name string) string { return strings.ToLower(reSep.ReplaceAllString(name, "-")) }

// SameName says whether two names are of the same package, also as a module: ruamel_yaml, ruamel.yaml.
func SameName(a, b string) bool { return normal(a) == normal(b) }

// ask reads `name[extras]==1.2; marker`, as in a requirements file or in what a package says of
// itself.
func ask(s string) (w wanted, ok bool) {
	s, marker, _ := strings.Cut(s, ";")
	m := reName.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return w, false
	}
	w.name = normal(m[1])
	for x := range strings.SplitSeq(m[2], ",") {
		if x = normal(strings.TrimSpace(x)); x != "" {
			w.extras = append(w.extras, x)
		}
	}
	if v := reExact.FindStringSubmatch(m[3]); v != nil {
		w.version = v[1]
	}
	if x := reExtra.FindStringSubmatch(marker); x != nil {
		w.extra = normal(x[1])
	}
	w.some = reMarker.MatchString(marker)
	return w, true
}

// installed reads what there is in an environment. It only reads names and versions (R-3).
func installed(environ string) map[string]pkg {
	r := map[string]pkg{}
	infos, _ := filepath.Glob(filepath.Join(literal(environ), "lib*", "python3*", "site-packages", "*-info"))
	for _, d := range infos {
		f := filepath.Join(d, "METADATA")
		if strings.HasSuffix(d, ".egg-info") {
			f = filepath.Join(d, "PKG-INFO")
		}
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var name string
		var p pkg
		for l := range strings.Lines(string(b)) {
			l = strings.TrimRight(l, "\r\n")
			if l == "" { // the description comes after
				break
			}
			k, v, _ := strings.Cut(l, ": ")
			switch k {
			case "Name":
				name = normal(strings.TrimSpace(v))
			case "Version":
				p.version = strings.TrimSpace(v)
			case "Requires-Dist":
				if w, ok := ask(v); ok {
					p.asks = append(p.asks, w)
				}
			}
		}
		u, _ := os.ReadFile(filepath.Join(d, "direct_url.json"))
		p.local = bytes.Contains(u, []byte(`"dir_info"`))
		if name != "" {
			r[name] = p
		}
	}
	return r
}

func literal(n string) string {
	return strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`).Replace(n)
}

// reqs is a requirements file, with the ones it includes.
type reqs struct {
	path    string // relative to the project, as all of them
	names   []wanted
	reads   []string // itself and the ones it reaches with -r and -c
	hashed  bool
	folders []string // the ones it installs, as it writes them: `-e .`
}

// readReqs reads a requirements file. seen are the ones already read on the way here.
func readReqs(root, file string, seen map[string]bool) (r reqs, ok bool) {
	r.path = file
	if seen[file] || !filepath.IsLocal(filepath.FromSlash(file)) {
		return r, false
	}
	seen[file] = true
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
	if err != nil {
		return r, false
	}
	r.reads = []string{file}
	s := bufio.NewScanner(strings.NewReader(strings.ReplaceAll(strings.ReplaceAll(string(b), "\r\n", "\n"), "\\\n", " ")))
	s.Buffer(nil, 1<<20)
	for s.Scan() {
		l := strings.TrimSpace(s.Text())
		if i := strings.Index(l, " #"); i >= 0 {
			l = strings.TrimSpace(l[:i])
		}
		if l == "" || l[0] == '#' {
			continue
		}
		if i := strings.Index(l, "--hash"); i > 0 {
			l, r.hashed = strings.TrimSpace(l[:i]), true
		}
		if f, constraint := included(l); f != "" {
			o, ok := readReqs(root, path.Join(path.Dir(file), f), seen)
			if r.reads = append(r.reads, o.reads...); ok && !constraint {
				r.names, r.hashed, r.folders = append(r.names, o.names...), r.hashed || o.hashed, append(r.folders, o.folders...)
			}
			continue
		}
		if m := reEgg.FindStringSubmatch(l); m != nil {
			r.names = append(r.names, wanted{name: normal(m[1])})
			continue
		}
		if e, ok := strings.CutPrefix(l, "--editable"); ok {
			l = "-e " + strings.TrimLeft(e, " =")
		}
		if e, ok := strings.CutPrefix(l, "-e"); ok || l[0] == '.' || l[0] == '/' {
			if e, _, _ = strings.Cut(strings.TrimSpace(e), "["); !strings.Contains(e, "://") {
				r.folders = append(r.folders, strings.TrimPrefix(e, "file:"))
			}
			continue
		}
		if l[0] == '-' || strings.Contains(l, "://") && !strings.Contains(l, " @ ") {
			continue
		}
		if w, ok := ask(l); ok {
			r.names = append(r.names, w)
		}
	}
	return r, true
}

// runsIn is the folder pip has to run in for the ones a file installs, which are relative to it and
// not to the file; empty if it makes no difference.
func (r reqs) runsIn(root string) string {
	if len(r.folders) == 0 {
		return ""
	}
	for d := path.Dir(r.path); ; d = path.Dir(d) {
		if !slices.ContainsFunc(r.folders, func(f string) bool {
			in := filepath.Join(root, filepath.FromSlash(d), filepath.FromSlash(f))
			_, a := os.Stat(filepath.Join(in, "pyproject.toml"))
			_, b := os.Stat(filepath.Join(in, "setup.py"))
			return a != nil && b != nil
		}) {
			return d
		}
		if d == "." {
			return path.Dir(r.path)
		}
	}
}

var reIncluded = regexp.MustCompile(`^(?:(-r|--requirement)|(-c|--constraint))[\s=]*(\S+)$`)

func included(l string) (file string, constraint bool) {
	if m := reIncluded.FindStringSubmatch(l); m != nil && !strings.Contains(m[3], "://") {
		return strings.Trim(m[3], `"'`), m[2] != ""
	}
	return "", false
}

// brings are the packages of here that end up installed with those: they and the ones they ask for.
func brings(is map[string]pkg, names []wanted) map[string]bool {
	r, seen := map[string]bool{}, map[string]bool{}
	var goIn func(w wanted)
	goIn = func(w wanted) {
		p, ok := is[w.name]
		if !ok {
			return
		}
		r[w.name] = true
		for _, x := range append([]string{""}, w.extras...) {
			if k := w.name + "[" + x + "]"; !seen[k] {
				seen[k] = true
				for _, o := range p.asks {
					if o.extra == x {
						goIn(o)
					}
				}
			}
		}
	}
	for _, w := range names {
		goIn(w)
	}
	return r
}

// maxTries bounds the search of choose: with more files than this allows, the one that brings the
// most is taken each time.
const maxTries = 200_000

// choose picks the fewest files that, among them, bring every package installed here that some file
// names (R-3). In a tie, those that name fewer packages that are not here; then the closest ones to
// the folder of the command; and then the alphabetical order.
func choose(is map[string]pkg, files []reqs, near string) []reqs {
	target := map[string]int{}
	for _, f := range files {
		for _, w := range f.names {
			if _, ok := is[w.name]; ok {
				target[w.name] = 0
			}
		}
	}
	if len(target) == 0 {
		return nil
	}
	for i, n := range sorted(target) {
		target[n] = i
	}
	type option struct {
		f     reqs
		cover []uint64
		n     int
		away  int
	}
	words := (len(target) + 63) / 64
	var os []option
	for _, f := range files {
		o := option{f: f, cover: make([]uint64, words), away: steps(path.Dir(f.path), near)}
		for n := range brings(is, f.names) {
			if i, ok := target[n]; ok {
				o.cover[i/64] |= 1 << (i % 64)
				o.n++
			}
		}
		if o.n > 0 {
			os = append(os, o)
		}
	}
	slices.SortFunc(os, func(a, b option) int { return cmp.Compare(a.f.path, b.f.path) })
	covers := func(c []uint64) (n int) {
		for _, x := range c {
			n += bits.OnesCount64(x)
		}
		return n
	}
	type set struct {
		on            []int
		missing, away int
	}
	var best *set
	try := func(on []int) {
		c := &set{on: slices.Clone(on)}
		missing := map[string]bool{}
		for _, i := range on {
			c.away += os[i].away
			for _, w := range os[i].f.names {
				if _, ok := is[w.name]; !ok && !w.some {
					missing[w.name] = true
				}
			}
		}
		c.missing = len(missing)
		if best == nil || cmp.Or(cmp.Compare(c.missing, best.missing), cmp.Compare(c.away, best.away), slices.Compare(c.on, best.on)) < 0 {
			best = c
		}
	}
	tries := 0
	var search func(on []int, from, left int, c []uint64)
	search = func(on []int, from, left int, c []uint64) {
		if left == 0 {
			if covers(c) == len(target) {
				try(on)
			}
			return
		}
		for i := from; i <= len(os)-left && tries < maxTries; i++ {
			tries++
			d := slices.Clone(c)
			for k, x := range os[i].cover {
				d[k] |= x
			}
			search(append(on, i), i+1, left-1, d)
		}
	}
	for n := 1; n <= len(os) && best == nil && tries < maxTries; n++ {
		search(nil, 0, n, make([]uint64, words))
	}
	var r []reqs
	if best != nil {
		for _, i := range best.on {
			r = append(r, os[i].f)
		}
		return r
	}
	c := make([]uint64, words)
	for covers(c) < len(target) {
		which, more := -1, 0
		for i, o := range os {
			n := 0
			for k, x := range o.cover {
				n += bits.OnesCount64(x &^ c[k])
			}
			if n > more {
				which, more = i, n
			}
		}
		for k, x := range os[which].cover {
			c[k] |= x
		}
		r = append(r, os[which].f)
	}
	return r
}

// steps is how many folders there are from one to another.
func steps(a, b string) int {
	split := func(d string) []string {
		if d = path.Clean(d); d == "." {
			return nil
		}
		return strings.Split(d, "/")
	}
	x, y := split(a), split(b)
	for len(x) > 0 && len(y) > 0 && x[0] == y[0] {
		x, y = x[1:], y[1:]
	}
	return len(x) + len(y)
}

func sorted[V any](m map[string]V) (r []string) {
	for k := range m {
		r = append(r, k)
	}
	slices.Sort(r)
	return r
}

// Package is one that `trun recipe` has something to say about.
type Package struct {
	Name  string `json:"name"`
	Here  string `json:"here"`
	There string `json:"there,omitempty"` // the one the file says
}

// byHand are the ones installed here that are in no file and that nobody asks for (R-4).
func byHand(is map[string]pkg, files []reqs) (r []Package) {
	asked := map[string]bool{"pip": true, "setuptools": true, "wheel": true}
	folder := false
	for _, f := range files {
		folder = folder || len(f.folders) > 0
		for _, w := range f.names {
			asked[w.name] = true
		}
	}
	for _, p := range is {
		for _, w := range p.asks {
			asked[w.name] = true
		}
	}
	for _, n := range sorted(is) {
		if !asked[n] && !(is[n].local && folder) {
			r = append(r, Package{Name: n, Here: is[n].version})
		}
	}
	return r
}

// others are the ones whose version here is not the one that is going to be installed there.
func others(is map[string]pkg, files []reqs) (r []Package) {
	seen := map[string]bool{}
	for _, f := range files {
		for _, w := range f.names {
			if p, ok := is[w.name]; ok && w.version != "" && w.version != p.version && !w.some && !seen[w.name] {
				seen[w.name] = true
				r = append(r, Package{Name: w.name, Here: p.version, There: w.version})
			}
		}
	}
	slices.SortFunc(r, func(a, b Package) int { return cmp.Compare(a.Name, b.Name) })
	return r
}
