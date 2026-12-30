package store

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var large = strings.Repeat("x", worthIt)

func names(ps []Package) (r []string) {
	for _, p := range ps {
		r = append(r, p.Path)
	}
	slices.Sort(r)
	return r
}

func TestWhichPackagesAreCompared(t *testing.T) {
	c := place(t, map[string]string{
		"node_modules/big/index.js":                                       large,
		"node_modules/small/index.js":                                     "x",
		"node_modules/@scope/big/index.js":                                large,
		"node_modules/.bin/tool":                                          large,
		"node_modules/big/node_modules/x/a.js":                            large,
		".venv/lib/python3.13/site-packages/lib/a.py":                     large,
		".venv/lib/python3.13/site-packages/__pycache__/a.cpython-313.py": large,
	})
	want := []string{".venv/lib/python3.13/site-packages/lib", "node_modules/@scope/big", "node_modules/big"}
	if got := names(Packages(c, []string{"node_modules/", ".venv/"}, 4)); !slices.Equal(got, want) {
		t.Errorf("%v", got)
	}
}

// Two are the same one only if everything in them is (R-20).
func TestTheSamePackage(t *testing.T) {
	base := func() map[string]string {
		return map[string]string{"node_modules/p/index.js": large, "node_modules/p/lib/a.js": "a"}
	}
	first := place(t, base())
	digest := func(c string) string {
		ps := Packages(c, []string{"node_modules/"}, 1)
		if len(ps) != 1 {
			t.Fatalf("%v", ps)
		}
		return ps[0].Digest
	}
	of := digest(first)
	for name, x := range map[string]struct {
		same   bool
		change func(p string) error
	}{
		"nothing":            {true, func(string) error { return nil }},
		"other permissions":  {true, func(p string) error { return os.Chmod(filepath.Join(p, "lib/a.js"), 0o600) }},
		"what Python caches": {true, func(p string) error { return os.MkdirAll(filepath.Join(p, "__pycache__"), 0o755) }},
		"it can be run":      {false, func(p string) error { return os.Chmod(filepath.Join(p, "lib/a.js"), 0o755) }},
		"a patch":            {false, func(p string) error { return os.WriteFile(filepath.Join(p, "lib/a.js"), []byte("b"), 0o644) }},
		"another name":       {false, func(p string) error { return os.Rename(filepath.Join(p, "lib/a.js"), filepath.Join(p, "lib/b.js")) }},
		"one more file":      {false, func(p string) error { return os.WriteFile(filepath.Join(p, "c.js"), nil, 0o644) }},
		"a link": {false, func(p string) error {
			return os.Symlink("lib/a.js", filepath.Join(p, "link"))
		}},
	} {
		c := another(t, base())
		if err := x.change(filepath.Join(c, "node_modules/p")); err != nil {
			t.Fatal(err)
		}
		if got := digest(c) == of; got != x.same {
			t.Errorf("%s: the same, %v", name, got)
		}
	}
}

// swapped are the ones that share the disk with one of the store.
func swapped(ps []Package) []Package {
	e, _ := Get("k")
	return slices.DeleteFunc(slices.Clone(ps), func(p Package) bool {
		return !slices.ContainsFunc(e.Packages, func(o Package) bool { return o.Same == p.Same })
	})
}

// What two projects have in common is a clone; the rest stays as it was installed (R-20, R-21).
func TestSwap(t *testing.T) {
	first := place(t, map[string]string{"node_modules/common/index.js": large, "node_modules/other/index.js": large + "1"})
	e := Env{Key: "k", ID: "1", Left: []Path{{Name: "node_modules/", Deps: true}}}
	e.Packages, _ = Swap(first, Packages(first, []string{"node_modules/"}, 2))
	keep(t, e, first)

	second := func() (string, []Package) {
		c := another(t, map[string]string{"web/node_modules/common/index.js": large, "web/node_modules/other/index.js": large + "2"})
		return c, Packages(c, []string{"web/node_modules/"}, 2)
	}
	c, ps := second()
	now, waiting := Swap(c, ps)
	if got := names(swapped(now)); !slices.Equal(got, []string{"web/node_modules/common"}) || len(waiting) != 1 || len(now) != 2 {
		t.Fatalf("%v %v", got, waiting)
	}
	if read(t, c, "web/node_modules/common/index.js") != large || read(t, c, "web/node_modules/other/index.js") != large+"2" {
		t.Error("a package has changed")
	}
	if es, _ := os.ReadDir(filepath.Join(c, "web/node_modules")); len(es) != 2 {
		t.Errorf("%v", es)
	}

	c, ps = second()
	l := Take("k") // it is being deleted: the one installed stays, without waiting
	if s, _ := Swap(c, ps); len(swapped(s)) != 0 || read(t, c, "web/node_modules/common/index.js") != large {
		t.Errorf("%v", s)
	}
	l.Release()
	if err := os.WriteFile(filepath.Join(folderOf("k"), files, "node_modules/common/extra.js"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if s, _ := Swap(c, ps); len(swapped(s)) != 0 { // the one stored is not what its card says
		t.Errorf("%v", s)
	}
}
