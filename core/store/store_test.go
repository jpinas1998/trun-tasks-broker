package store

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// place makes a trun folder and a copy with these files.
func place(t *testing.T, files map[string]string) (copy string) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Setenv("TRUN_TEST_CLONE", "copy")
	}
	t.Setenv("TRUN_HOME", t.TempDir())
	return another(t, files)
}

func another(t *testing.T, files map[string]string) (copy string) {
	t.Helper()
	copy = t.TempDir()
	for name, text := range files {
		f := filepath.Join(copy, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(f), 0o755), os.WriteFile(f, []byte(text), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	return copy
}

func read(t *testing.T, parts ...string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(parts...))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func keep(t *testing.T, e Env, copy string) Env {
	t.Helper()
	l := Take(e.Key)
	if l == nil {
		t.Fatal("the lock was taken")
	}
	defer l.Release()
	e, _, err := Keep(e, copy)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

var modules = []Path{{Name: "node_modules/", Deps: true}, {Name: "src/generated/"}}

// Each copy has its own: what one writes is seen neither by another one nor by the store (R-5).
func TestEachCopyHasItsOwn(t *testing.T) {
	first := place(t, map[string]string{"node_modules/a/index.js": "a", "src/generated/client.ts": "c", "src/mine.ts": "m"})
	keep(t, Env{Key: "k", ID: "1", Project: "p", Left: modules}, first)

	e, ok := Get("k")
	if !ok || e.Project != "p" || e.Left[0].Files != 1 || e.Bytes == 0 || e.Used.IsZero() {
		t.Fatalf("%+v %v", e, ok)
	}
	second, third := t.TempDir(), t.TempDir()
	for _, c := range []string{second, third} {
		if _, err := e.Give(c, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(second, "node_modules/a/index.js"), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if a, b := read(t, third, "node_modules/a/index.js"), read(t, Dir(), "k", files, "node_modules/a/index.js"); a != "a" || b != "a" {
		t.Errorf("another one has seen it: %q %q", a, b)
	}
	if read(t, second, "src/generated/client.ts") != "c" {
		t.Error("what it generated outside node_modules is missing")
	}
	if _, err := os.Stat(filepath.Join(second, "src/mine.ts")); err == nil {
		t.Error("something that the installation did not leave has been stored")
	}
}

// Nothing is left halfway: neither in the copy nor in the store (R-12).
func TestNothingHalfway(t *testing.T) {
	first := place(t, map[string]string{"node_modules/a/index.js": "a", "src/generated/client.ts": "c"})
	e := keep(t, Env{Key: "k", ID: "1", Left: modules}, first)

	t.Run("a file is missing in the store", func(t *testing.T) {
		broken := e
		broken.Left = []Path{e.Left[0], {Name: "src/generated/", Files: 2}}
		c := t.TempDir()
		undone, err := broken.Give(c, nil)
		if err == nil || len(undone) != 1 {
			t.Fatalf("%v %v", undone, err)
		}
		for _, p := range []string{"node_modules", "src/generated", "node_modules" + Halfway, "src/generated" + Halfway} {
			if _, err := os.Lstat(filepath.Join(c, p)); err == nil {
				t.Errorf("%s was left", p)
			}
		}
	})
	t.Run("the copy already has that path", func(t *testing.T) {
		c := another(t, map[string]string{"src/generated/client.ts": "its own"})
		if _, err := e.Give(c, nil); !errors.Is(err, ErrOfCopy) {
			t.Fatal(err)
		}
		if read(t, c, "src/generated/client.ts") != "its own" {
			t.Error("what the copy had was changed")
		}
	})
	t.Run("what has to be fixed cannot be", func(t *testing.T) {
		c := t.TempDir()
		if _, err := e.Give(c, func(string, Path) error { return errors.New("no") }); err == nil {
			t.Fatal("it went on")
		}
		if es, _ := os.ReadDir(c); len(es) != 0 {
			t.Errorf("%v was left", es)
		}
	})
	t.Run("a path cannot be stored", func(t *testing.T) {
		_, _, err := Keep(Env{Key: "other", Left: []Path{{Name: "node_modules/"}, {Name: "missing/"}}}, first)
		if _, ok := Get("other"); err == nil || ok {
			t.Fatalf("%v %v", err, ok)
		}
		if _, err := os.Stat(folderOf("other") + Halfway); err == nil {
			t.Error("half of it was left")
		}
	})
	t.Run("it was cut off while storing", func(t *testing.T) {
		if err := os.MkdirAll(filepath.Join(folderOf("cut")+Halfway, files), 0o700); err != nil {
			t.Fatal(err)
		}
		if gone := Tidy(); len(gone) != 1 {
			t.Errorf("%v", gone)
		}
		if _, ok := Get("k"); !ok {
			t.Error("a whole one was taken out")
		}
	})
}

// Installing it from scratch replaces it, and it is another one (R-13).
func TestAnotherInstallationReplacesIt(t *testing.T) {
	c := place(t, map[string]string{"node_modules/a/index.js": "a", "src/generated/client.ts": "c"})
	keep(t, Env{Key: "k", ID: "1", Left: modules}, c)
	if err := os.WriteFile(filepath.Join(c, "node_modules/a/index.js"), []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, old, err := Keep(Env{Key: "k", ID: "2", Left: modules}, c)
	if err != nil || old == "" {
		t.Fatalf("%q %v", old, err)
	}
	if e, _ := Get("k"); e.ID != "2" || read(t, Dir(), "k", files, "node_modules/a/index.js") != "b" {
		t.Errorf("%+v", e)
	}
	if len(List()) != 1 {
		t.Errorf("%v", List())
	}
}

// Only one installs; whoever reads does not get in the way of others that read (R-11).
func TestLocks(t *testing.T) {
	place(t, nil)
	start := time.Now()
	l := Take("k")
	if l == nil || Take("k") != nil || Share("k") != nil {
		t.Fatal("two have it")
	}
	if !Since("k").IsZero() {
		t.Error("it is not installing yet")
	}
	l.Installing()
	if Since("k").Before(start) || FailedAfter("k", start) {
		t.Errorf("%v", Since("k"))
	}
	l.Failed()
	l.Release()
	if !FailedAfter("k", start) || FailedAfter("k", time.Now().Add(time.Hour)) {
		t.Error("the failure is not known")
	}
	a, b := Share("k"), Share("k")
	if a == nil || b == nil || Take("k") != nil {
		t.Fatal("two that read are not compatible, or one that writes got in")
	}
	a.Release()
	b.Release()

	Tidy() // there is no such environment: its lock goes
	if es, _ := os.ReadDir(Dir()); len(es) != 0 {
		t.Errorf("%v was left", es)
	}
	if l := Take("k"); l == nil {
		t.Error("the lock is not made again")
	}
}

func TestWhatIsNotAnEnvironmentIsNotRead(t *testing.T) {
	place(t, nil)
	for name, card := range map[string]string{"broken": "{", "moved": `{"key":"another"}`} {
		if err := os.MkdirAll(folderOf(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folderOf(name), cardName), []byte(card), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if l := List(); len(l) != 0 {
		t.Errorf("%v", l)
	}
}

func TestWorks(t *testing.T) {
	c := place(t, nil)
	if !Works(c) {
		t.Error("it cannot, here")
	}
	if es, _ := os.ReadDir(c); len(es) != 0 {
		t.Errorf("%v was left", es)
	}
	if !strings.HasPrefix(Dir(), os.Getenv("TRUN_HOME")) {
		t.Error("the store is outside trun's folder")
	}
}

// What is known of an installation that is only good for its copy is forgotten (R-11).
func TestApartIsForgotten(t *testing.T) {
	place(t, nil)
	l := Take("k")
	l.Apart("why")
	l.Release()
	if Tidy(); IsApart("k") != "why" {
		t.Error("it is too soon")
	}
	old := time.Now().Add(-forget - time.Hour)
	if err := os.Chtimes(folderOf("k")+apartName, old, old); err != nil {
		t.Fatal(err)
	}
	if IsApart("k") != "" {
		t.Error("it is still said")
	}
	Tidy()
	if es, _ := os.ReadDir(Dir()); len(es) != 0 {
		t.Errorf("%v", es)
	}
}

// Through a link, nothing is written outside the copy, not even an empty folder.
func TestGiveThroughALink(t *testing.T) {
	first := place(t, map[string]string{"gen/sub/x/a.js": "a"})
	e := keep(t, Env{Key: "k", ID: "1", Left: []Path{{Name: "gen/sub/x/"}}}, first)
	out, c := t.TempDir(), t.TempDir()
	if err := os.Symlink(out, filepath.Join(c, "gen")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Give(c, nil); !errors.Is(err, ErrOfCopy) {
		t.Errorf("it has been put outside: %v", err)
	}
	if es, _ := os.ReadDir(out); len(es) != 0 {
		t.Errorf("%v", es)
	}
}
