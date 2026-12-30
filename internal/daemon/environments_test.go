package daemon

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"trun/internal/config"
	"trun/internal/plan"
	"trun/internal/remote"
	"trun/internal/store"
	"trun/internal/system"
)

const mb = 1 << 20

// sharesIt puts in the store what a copy has installed, and clones it in others: the same that an
// executor leaves.
type sharesIt struct {
	*testing.T
	d        *Daemon
	copyWith func(name string, mb int, ago time.Duration) string
}

func shares(t *testing.T) *sharesIt {
	d, copyWith, _ := cleaner(t)
	if runtime.GOOS != "darwin" {
		t.Setenv(system.TestClone, "copy")
	}
	d.cleaned.DepsMax, d.cfg.Cleanup.DepsMaxGB = 10, 10
	return &sharesIt{t, d, copyWith}
}

func (s *sharesIt) max(mbs float64) {
	s.d.cleaned.DepsMax, s.d.cfg.Cleanup.DepsMaxGB = mbs/1024, mbs/1024
}

// environment of a project with files of these MB; the folder is that of a copy.
func (s *sharesIt) environment(key string, ps []store.Package, mbs int, from string) store.Env {
	s.Helper()
	l := store.Take(key)
	defer l.Release()
	e, _, err := store.Keep(store.Env{Key: key, ID: store.NewID(), Project: "web", Language: "node", Dir: ".", Left: []store.Path{{Name: "node_modules/", Deps: true}}, Packages: ps}, from)
	if err != nil || e.Bytes < int64(mbs)*mb {
		s.Fatalf("%+v %v", e, err)
	}
	s.noted(from, e)
	return e
}

func (s *sharesIt) noted(copy string, e store.Env) {
	s.Helper()
	st, err := os.Stat(copy)
	if err != nil {
		s.Fatal(err)
	}
	n, _ := json.Marshal(map[string]any{"node .": map[string]any{"fingerprint": "f", "inputs": "i", "leaves": []string{"node_modules/"}, "left": []string{"node_modules/"},
		"store": e.ID, "key": e.Key, "cloned": time.Now(), "bytes": e.Bytes, "packages": e.Packages}})
	put(s.T, remote.Notes(target(copy)), n)
	_ = os.Chtimes(copy, st.ModTime(), st.ModTime())
}

// clone is another copy with that environment.
func (s *sharesIt) clone(name string, e store.Env, ago time.Duration) string {
	s.Helper()
	c := s.copyWith(name, 0, ago)
	if err := os.RemoveAll(filepath.Join(c, "node_modules")); err != nil {
		s.Fatal(err)
	}
	if _, err := e.Give(c, nil); err != nil {
		s.Fatal(err)
	}
	s.noted(c, e)
	f := time.Now().Add(-ago)
	_ = os.Chtimes(c, f, f)
	return c
}

func (s *sharesIt) unused(key string, ago time.Duration) {
	f := time.Now().Add(-ago)
	if err := os.Chtimes(filepath.Join(store.Dir(), key, "card.json"), f, f); err != nil {
		s.Fatal(err)
	}
}

func (s *sharesIt) total() int64 {
	s.d.lookDeps(context.Background())
	s.d.mu.Lock()
	defer s.d.mu.Unlock()
	return s.d.depsBytes()
}

func (s *sharesIt) about(what string, got int64, mbs int) {
	s.Helper()
	if got < int64(mbs)*mb || got > int64(mbs)*mb+mb/2 {
		s.Errorf("%s: %.1f MB, and about %d were expected", what, float64(got)/mb, mbs)
	}
}

// CA-14: what several copies share counts once; what one writes, or installs on its own, apart.
func TestSharedCountsOnce(t *testing.T) {
	s := shares(t)
	first := s.copyWith("one", 10, 2*time.Hour)
	e := s.environment("k", nil, 10, first)
	var c string
	for i := range 9 {
		c = s.clone(fmt.Sprintf("copy%d", i), e, 2*time.Hour)
	}
	s.about("ten copies", s.total(), 10)
	if g := s.d.cleanCopies(context.Background()); len(g) != 0 {
		t.Errorf("%+v", g)
	}

	f := filepath.Join(c, "node_modules", "written")
	put(t, f, make([]byte, 5*mb))
	old := time.Now().AddDate(-1, 0, 0)
	_ = os.Chtimes(f, old, old) // as uv and tar leave them
	_ = os.Chtimes(c, time.Now(), time.Now())
	s.about("one writes 5 MB", s.total(), 15)

	n, _ := json.Marshal(map[string]any{"node .": map[string]any{"fingerprint": "f", "inputs": "i", "leaves": []string{"node_modules/"}, "left": []string{"node_modules/"}}})
	put(t, remote.Notes(target(first)), n) // it ran `npm ci && …`
	_ = os.Chtimes(first, time.Now(), time.Now())
	s.about("another installs its own", s.total(), 25)
}

// CA-15: the environment unused for longest goes, with all its clones; the code and what other recipes
// installed stay, and the disk recovers what was said.
func TestOldestEnvironmentGoes(t *testing.T) {
	s := shares(t)
	a, b := s.copyWith("a1", 10, 72*time.Hour), s.copyWith("b1", 10, 48*time.Hour)
	ea, eb := s.environment("a", nil, 10, a), s.environment("b", nil, 10, b)
	a2, b2 := s.clone("a2", ea, 73*time.Hour), s.clone("b2", eb, 49*time.Hour)
	s.unused("a", 72*time.Hour)
	s.unused("b", 48*time.Hour)
	venv := filepath.Join(a, ".venv")
	if err := os.MkdirAll(venv, 0o755); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(venv, "x"), []byte("python"))
	b1, _ := os.ReadFile(remote.Notes(target(a)))
	put(t, remote.Notes(target(a)), []byte(strings.Replace(string(b1), "{", `{"python .venv":{"fingerprint":"p","leaves":[".venv/"],"left":[".venv/"]},`, 1)))
	_ = os.Chtimes(a, time.Now().Add(-72*time.Hour), time.Now().Add(-72*time.Hour))

	s.max(15)
	rs := s.d.rubbish(context.Background(), nil)
	if len(rs) != 1 || rs[0].Name != "web, Node" || len(rs[0].In) != 2 || !rs[0].Shared || rs[0].Asks {
		t.Fatalf("%+v", rs)
	}
	s.about("what it frees", rs[0].Bytes, 10)
	if g := s.d.cleanCopies(context.Background()); len(g) != 1 || Summary(g) != "the dependencies of 2 copies (10 MB)" {
		t.Errorf("%s", Summary(g))
	}
	if _, ok := store.Get("a"); ok || installed(a) || installed(a2) || !installed(b) || !installed(b2) {
		t.Error("the wrong ones")
	}
	if _, ok := store.Get("b"); !ok {
		t.Error("the other one is no longer in the store")
	}
	if _, err := os.Stat(filepath.Join(venv, "x")); err != nil {
		t.Errorf("Python's: %v", err)
	}
	if b, err := os.ReadFile(remote.Notes(target(a))); err != nil || strings.Contains(string(b), "node") || !strings.Contains(string(b), "python") {
		t.Errorf("the note: %s %v", b, err)
	}
	s.about("afterwards", s.total(), 10)
}

// CA-15 and CA-16: when several go at once, each one is the one that was announced, and not the next in
// the store.
func TestSeveralEnvironmentsGo(t *testing.T) {
	for _, keys := range [][3]string{{"a", "b", "c"}, {"b", "c", "a"}, {"c", "a", "b"}} { // the two oldest, and the one in use
		s := shares(t)
		var copies []string
		for i, k := range keys {
			c := s.copyWith("copy-"+k, 10+i, time.Duration(72-i)*time.Hour)
			s.environment(k, nil, 10+i, c)
			s.unused(k, time.Duration(72-i)*time.Hour)
			copies = append(copies, c)
		}
		s.d.guests[plan.Key{Origin: "k", ID: 1}] = &guest{runs: RunningJob{Origin: "k", Folder: "k:/a/copy-" + keys[2]}}
		s.max(13)
		if g := s.d.cleanCopies(context.Background()); len(g) != 2 || g[0].Bytes < 10*mb || g[1].Bytes < 11*mb {
			t.Errorf("%v: %+v", keys, g)
		}
		for i, k := range keys {
			if _, ok := store.Get(k); ok != (i == 2) || installed(copies[i]) != (i == 2) {
				t.Errorf("%v: %s is in the store: %t; in its copy: %t", keys, k, ok, installed(copies[i]))
			}
		}
	}
}

// CA-15, too: if a copy is in use, only what was written in the idle clones goes.
func TestEnvironmentInUse(t *testing.T) {
	s := shares(t)
	busy := s.copyWith("busy", 10, 72*time.Hour)
	e := s.environment("k", nil, 10, busy)
	idle, clean := s.clone("idle", e, 72*time.Hour), s.clone("clean", e, 72*time.Hour)
	put(t, filepath.Join(idle, "node_modules", "written"), make([]byte, 5*mb))
	put(t, filepath.Join(clean, "node_modules", "written"), make([]byte, 5<<10))
	_ = os.Chtimes(clean, time.Now().Add(-72*time.Hour), time.Now().Add(-72*time.Hour))
	_ = os.Chtimes(idle, time.Now().Add(-72*time.Hour), time.Now().Add(-72*time.Hour))
	s.unused("k", 72*time.Hour)
	s.d.guests[plan.Key{Origin: "k", ID: 1}] = &guest{runs: RunningJob{Origin: "k", Folder: "k:/a/busy"}}
	s.max(1)
	if g := s.d.cleanCopies(context.Background()); len(g) != 1 || g[0].folder != idle || g[0].Bytes < 5*mb || g[0].Bytes > 6*mb {
		t.Errorf("%+v", g)
	}
	if installed(idle) || !installed(clean) || !installed(busy) {
		t.Error("the wrong ones")
	}
	if _, ok := store.Get("k"); !ok {
		t.Error("the store has lost it")
	}
}

// CA-12, CA-15 and CA-17: the clones of one that was replaced, a whole copy, and one that nobody uses.
func TestWhatIsLeftOfAnEnvironment(t *testing.T) {
	s := shares(t)
	first := s.copyWith("one", 10, 2*time.Hour)
	e := s.environment("k", nil, 10, first)
	old := s.clone("old", e, 40*24*time.Hour)
	again := s.environment("k", nil, 10, first) // from scratch
	s.about("the new one and the clone of the old one", s.total(), 20)
	s.max(100)
	rs := s.d.rubbish(context.Background(), nil)
	if len(rs) != 1 || rs[0].Kind != WholeCopy || rs[0].folder != old {
		t.Fatalf("%+v", rs)
	}
	s.about("the only copy with the old one", rs[0].Bytes, 10)
	s.d.cleanCopies(context.Background())
	s.about("without it", s.total(), 10)

	s.clone("other", again, 40*24*time.Hour)
	if rs = s.d.rubbish(context.Background(), nil); len(rs) != 1 || rs[0].Bytes > mb {
		t.Errorf("a copy that shares frees only its code: %+v", rs)
	}
	s.d.cleanCopies(context.Background())
	s.d.surplus("k", filepath.Base(first)) // where it came from it no longer exists
	if installed(first) {
		t.Fatal("the copy is still there")
	}
	if g := s.d.cleanCopies(context.Background()); len(g) != 0 || len(store.List()) != 1 {
		t.Errorf("it has just been used: %+v", g)
	}
	s.unused("k", 31*24*time.Hour)
	if g := s.d.cleanCopies(context.Background()); len(g) != 1 || len(store.List()) != 0 || Summary(g) != "1 environment that no copy uses (10 MB)" {
		t.Errorf("%s", Summary(g))
	}
	s.environment("k", nil, 1, s.copyWith("last", 1, time.Hour))
	s.d.deleteCopies()
	if es, err := os.ReadDir(store.Dir()); len(es) != 0 || err == nil && len(store.List()) != 0 {
		t.Errorf("%v", es)
	}
}

// CA-15: several whole copies that share what no other has. The last one frees it, and what goes with the
// disk short is only what it takes.
func TestWholeCopiesThatShare(t *testing.T) {
	s := shares(t)
	first := s.copyWith("one", 10, 2*time.Hour)
	e := s.environment("k", nil, 10, first)
	s.clone("old1", e, 40*24*time.Hour)
	s.clone("old2", e, 40*24*time.Hour)
	s.environment("k", nil, 10, first) // from scratch
	s.unused("k", 2*time.Hour)
	_ = os.Chtimes(first, time.Now().Add(-2*time.Hour), time.Now().Add(-2*time.Hour))
	other := s.copyWith("other", 10, 72*time.Hour)
	s.max(100)
	freeDisk = func(string) int64 { return int64(s.d.cfg.Cleanup.MinFreeGB*(1<<30)) - 5*mb } // 5 MB short
	before := s.total()
	g := s.d.cleanCopies(context.Background())
	var said int64
	for _, x := range g {
		said += x.Bytes
	}
	if len(g) != 2 || g[0].Kind != WholeCopy || g[1].Kind != WholeCopy || !installed(other) || len(store.List()) != 1 {
		t.Errorf("%+v", g)
	}
	s.about("what it says that it deletes", said, 10)
	s.about("and what it takes off", before-s.total(), 10)
}

// CA-16: whoever asks for the clean-up leaves before everything is looked at, or a copy that had expired is
// used again: nothing of what they have goes.
func TestCleaningThatIsCutOff(t *testing.T) {
	s := shares(t)
	a := s.copyWith("a", 10, 40*24*time.Hour)
	s.environment("k", nil, 10, a)
	s.unused("k", 40*24*time.Hour)
	s.max(1)
	gone, end := context.WithCancel(context.Background())
	end()
	if g := s.d.cleanCopies(gone); len(g) != 0 || len(store.List()) != 1 || !s.d.cleaned.Last.IsZero() {
		t.Errorf("%+v", g)
	}

	rs := s.d.rubbish(context.Background(), nil)
	if len(rs) != 2 || rs[0].Kind != WholeCopy || !rs[1].Shared {
		t.Fatalf("%+v", rs)
	}
	s.d.guests[plan.Key{Origin: "k", ID: 1}] = &guest{runs: RunningJob{Origin: "k", Folder: "k:/a/a"}}
	g, waiting := s.d.delete(rs)
	if discard(waiting); len(g) != 0 || len(store.List()) != 1 || !installed(a) {
		t.Errorf("%+v", g)
	}
}

// A job that ends while what another one set aside is being deleted leaves nothing behind either.
func TestSetAsideTwice(t *testing.T) {
	s := shares(t)
	aside := func(name string, files int) {
		d := filepath.Join(config.Path("aside"), name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		for i := range files {
			put(t, filepath.Join(d, fmt.Sprint(i)), nil)
		}
	}
	aside("first", 3000)
	var both sync.WaitGroup
	both.Go(s.d.dropAside)
	time.Sleep(10 * time.Millisecond)
	aside("second", 3)
	s.d.dropAside()
	both.Wait()
	if es, _ := os.ReadDir(config.Path("aside")); len(es) != 0 {
		t.Errorf("%v", es)
	}
}

// R-15: what uv installs also stays in its cache, and that is said wherever it is announced.
func TestUpTo(t *testing.T) {
	s := shares(t)
	noted := func(c string, ago time.Duration) {
		put(t, remote.Notes(target(c)), []byte(`{"python .venv":{"fingerprint":"f","inputs":"i","cached":true,"leaves":["node_modules/"],"left":["node_modules/"]}}`))
		_ = os.Chtimes(c, time.Now().Add(-ago), time.Now().Add(-ago))
	}
	noted(s.copyWith("whole", 10, 0), 40*24*time.Hour)
	noted(s.copyWith("b", 10, 0), 3*time.Hour)
	s.max(1)
	rs := s.d.rubbish(context.Background(), nil)
	if len(rs) != 2 || !rs[0].UpTo || !rs[1].UpTo || Summary(rs) != "1 copy, the dependencies of 1 copy (up to 20 MB)" {
		t.Errorf("%s: %+v", Summary(rs), rs)
	}
}

func modTime(t *testing.T, f string) time.Time {
	st, err := os.Stat(f)
	if err != nil {
		t.Fatal(err)
	}
	return st.ModTime()
}

// CA-21 and CA-23: a package that several environments have counts once, and deleting one of them says
// only what no other has.
func TestCommonPackages(t *testing.T) {
	s := shares(t)
	common := store.Package{Digest: "d", Same: "s", Bytes: 6 * mb}
	a, b := s.copyWith("a", 10, 72*time.Hour), s.copyWith("b", 10, 48*time.Hour)
	s.environment("a", []store.Package{common, {Digest: "a", Same: "a", Bytes: mb}}, 10, a)
	s.environment("b", []store.Package{common}, 10, b)
	s.unused("a", 72*time.Hour)
	s.unused("b", 48*time.Hour)
	s.about("both", s.total(), 14)
	s.max(12)
	rs := s.d.rubbish(context.Background(), nil)
	if len(rs) != 1 {
		t.Fatalf("%+v", rs)
	}
	s.about("what the other does not have", rs[0].Bytes, 4)
	s.max(1)
	if rs = s.d.rubbish(context.Background(), nil); len(rs) != 2 {
		t.Fatalf("%+v", rs)
	}
	s.about("and the last one, all of it", rs[1].Bytes, 10)
}

// Whoever asks may leave before everything is measured: what was known is not lost, nor taken for all
// there is.
func TestMeasuringCutOff(t *testing.T) {
	s := shares(t)
	a := s.copyWith("a", 2, 2*time.Hour)
	s.environment("a", nil, 2, a)
	gone, end := context.WithCancel(context.Background())
	end()
	if s.d.lookDeps(gone); s.d.lookedDeps {
		t.Error("it has not looked at anything")
	}
	s.about("everything", s.total(), 2)
	_ = os.Chtimes(a, time.Now(), time.Now())
	s.d.lookDeps(gone)
	if n := s.d.depsBytes(); n < 2*mb || len(s.d.withDeps) != 1 {
		t.Errorf("%d bytes in %d copies", n, len(s.d.withDeps))
	}
}

// What a clone that was cut off left in a copy goes when trund starts, except in one that is in use (CA-11).
func TestHalfwayInACopy(t *testing.T) {
	s := shares(t)
	a, b := s.copyWith("a", 1, 2*time.Hour), s.copyWith("b", 1, 2*time.Hour)
	s.environment("a", nil, 1, a)
	for _, c := range []string{a, b} {
		if err := os.Mkdir(filepath.Join(c, "node_modules"+store.Halfway), 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(c, time.Now().Add(-2*time.Hour), time.Now().Add(-2*time.Hour))
	}
	s.d.guests[plan.Key{Origin: "k", ID: 1}] = &guest{runs: RunningJob{Origin: "k", Folder: "k:/a/b"}}
	used := modTime(t, a)
	discard(s.d.halfway())
	for c, there := range map[string]bool{a: false, b: true} {
		if _, err := os.Stat(filepath.Join(c, "node_modules"+store.Halfway)); (err == nil) != there {
			t.Errorf("%s: %v", c, err)
		}
	}
	if !installed(a) || !modTime(t, a).Equal(used) {
		t.Error("the good one, or the date")
	}
}

// What several clones or several folders of one environment have in common is not counted twice, nor
// taken off twice.
func TestAccounts(t *testing.T) {
	p := func(same string, mbs int64) store.Package { return store.Package{Same: same, Bytes: mbs * mb} }
	part := func(name, id string, base, own int64, ps ...store.Package) remote.Part {
		return remote.Part{Name: name, Store: id, Base: base * mb, Bytes: base * mb, Own: own * mb, Packages: ps}
	}
	for _, x := range []struct {
		what  string
		all   []withDeps
		kept  []store.Env
		total int64
		frees []int64
		names string
	}{
		{"replaced, with no big package", []withDeps{{folder: "/w/nuc-1/web@a-1", parts: []remote.Part{part("node .", "old", 600, 1)}}, {folder: "/w/nuc-1/web@b-1", parts: []remote.Part{part("node .", "old", 600, 0)}}}, nil, 601, []int64{601}, "web@a from nuc, Node"},
		{"the same package twice in one", []withDeps{{folder: "/w/nuc-1/web@a-1", parts: []remote.Part{part("node .", "", 100, 0, p("s", 10), p("s", 10), p("s", 10))}}}, nil, 80, []int64{80}, "web@a from nuc, Node"},
		{"and in another one", []withDeps{{folder: "/w/nuc-1/web@a-1", parts: []remote.Part{part("node .", "", 100, 0, p("s", 10), p("s", 10))}}}, []store.Env{{ID: "k", Project: "shop", Bytes: 50 * mb, Packages: []store.Package{p("s", 10)}}}, 130, []int64{40, 80}, "shop; web@a from nuc, Node"},
		{"many files", nil, []store.Env{{ID: "k", Project: "shop", Bytes: 50 * mb, Left: []store.Path{{Files: mb}}}}, 50 + system.PerFile, []int64{50 + system.PerFile}, "shop"},
		{"two languages in a copy", []withDeps{{folder: "/w/nuc-1/web@a-1", parts: []remote.Part{part("node .", "", 10, 0), part("python api/.venv", "", 20, 0)}}}, nil, 30, []int64{10, 20}, "web@a from nuc, Node; web@a from nuc, Python in api"},
	} {
		es := environments(x.all, x.kept)
		u := takesUp(es)
		if u.total != x.total*mb || len(es) != len(x.frees) {
			t.Fatalf("%s: %d MB in %d", x.what, u.total/mb, len(es))
		}
		var names []string
		for i, e := range es {
			if n := u.frees(e); n != x.frees[i]*mb {
				t.Errorf("%s: %s would free %d MB", x.what, e.name(), n/mb)
			}
			names = append(names, e.name())
		}
		if n := strings.Join(names, "; "); n != x.names {
			t.Errorf("%s: %s", x.what, n)
		}
		for _, e := range es {
			u.without(e)
		}
		if u.total != 0 {
			t.Errorf("%s: %d MB are left without any of them", x.what, u.total/mb)
		}
	}
}

// CA-16: a job that is storing or cloning an environment as it is deleted never finds it halfway, and
// neither of the two holds the other up. One that waits is in TestTurns, of internal/remote.
func TestCleaningAndCloning(t *testing.T) {
	s := shares(t)
	from := s.copyWith("one", 1, 72*time.Hour)
	for i := range 20 {
		put(t, filepath.Join(from, "node_modules", fmt.Sprint(i)), []byte(rand.Text()))
	}
	other := filepath.Join(t.TempDir(), "other") // one that installs it again from scratch
	if err := system.Clone(from, other); err != nil {
		t.Fatal(err)
	}
	s.max(0.5)
	slowest := time.Duration(0)
	for i := range 100 {
		e := s.environment("k", nil, 1, from)
		s.unused("k", 72*time.Hour)
		to := filepath.Join(t.TempDir(), "copy")
		if err := os.Mkdir(to, 0o755); err != nil {
			t.Fatal(err)
		}
		var both sync.WaitGroup
		both.Go(func() {
			t0 := time.Now()
			_, waiting := s.d.delete(s.d.rubbish(context.Background(), nil))
			discard(waiting)
			slowest = max(slowest, time.Since(t0))
		})
		both.Go(func() {
			time.Sleep(time.Duration(i%10) * time.Millisecond)
			if i%4 == 0 {
				if l := store.Take("k"); l != nil {
					again := e
					again.ID = store.NewID()
					_, old, err := store.Keep(again, other)
					if l.Release(); err != nil {
						t.Errorf("%d: %v", i, err)
					}
					discard([]string{old})
				}
			}
			l := store.Share("k")
			if l == nil {
				return // it is being deleted: it would install
			}
			defer l.Release()
			if now, ok := store.Get("k"); ok {
				if _, err := now.Give(to, nil); err != nil {
					t.Errorf("%d: %v", i, err)
				}
			}
		})
		both.Wait()
		if es, err := os.ReadDir(filepath.Join(to, "node_modules")); err == nil && len(es) != 21 {
			t.Fatalf("%d: halfway, with %d", i, len(es))
		}
		if es, err := os.ReadDir(filepath.Join(store.Dir(), "k", "files", "node_modules")); err == nil && len(es) != 21 {
			t.Fatalf("%d: the store has it halfway, with %d", i, len(es))
		}
		if !installed(from) { // its clone went with it
			if err := os.MkdirAll(filepath.Join(from, "node_modules", "x"), 0o755); err != nil {
				t.Fatal(err)
			}
			put(t, filepath.Join(from, "node_modules", "x", "big"), make([]byte, mb))
			for i := range 20 {
				put(t, filepath.Join(from, "node_modules", fmt.Sprint(i)), []byte(rand.Text()))
			}
			f := time.Now().Add(-72 * time.Hour)
			_ = os.Chtimes(from, f, f)
		}
		_ = e
	}
	if slowest > 2*time.Second {
		t.Errorf("it held the other up for %v", slowest)
	}
}

// R-19: each copy says how many share what it has, or why not.
func TestSharedIn(t *testing.T) {
	s := shares(t)
	a := s.copyWith("a", 1, time.Hour)
	e := s.environment("k", nil, 1, a)
	s.clone("b", e, time.Hour)
	c := s.copyWith("c", 1, time.Hour)
	put(t, remote.Notes(target(c)), []byte(`{"node .":{"fingerprint":"f","leaves":["node_modules/"],"left":[],"why":"a script","line":"share = true"}}`))
	if x := s.d.sharedIn(a)["node ."]; x.Copies != 2 || x.Why != "" {
		t.Errorf("%+v", x)
	}
	if x := s.d.sharedIn(c)["node ."]; x.Copies != 0 || x.Why != "a script" || x.Line != "share = true" {
		t.Errorf("%+v", x)
	}
	s.d.lookDeps(context.Background())
	if l, others := s.d.shown(); len(l) != 2 || l[0].Copies+l[1].Copies != 3 || others != 0 {
		t.Errorf("%+v", l)
	}
	t.Setenv(system.TestClone, "no")
	if s.d.looksWhetherItShares(); !s.d.cannotShare {
		t.Error("it says that it can")
	}
}

// CA-10: what a trial waits for another installation does not count in its 15 minutes.
func TestClock(t *testing.T) {
	now := time.Now()
	c := &clock{left: time.Hour}
	if c.over() != nil {
		t.Error("it has not started")
	}
	c.goes(now)
	c.goes(now.Add(time.Minute)) // it was already going
	c.stops(now.Add(20 * time.Minute))
	c.stops(now.Add(50 * time.Minute))
	if c.left != 40*time.Minute || c.over() != nil {
		t.Errorf("%v left", c.left)
	}
	c.left = time.Millisecond
	c.goes(time.Now())
	select {
	case <-c.over():
	case <-time.After(5 * time.Second):
		t.Error("it never ends")
	}
}

// CA-10, too: and the trial that waits is not ended for being late, but one that installs is.
func TestTrialThatWaits(t *testing.T) {
	ended, waits := make(chan struct{}), make(chan bool)
	how := make(chan string, 1)
	go func() {
		h, _ := trialEnds(&clock{left: 100 * time.Millisecond}, ended, nil, nil, waits, func() bool { return true })
		how <- h
	}()
	waits <- true
	select {
	case h := <-how:
		t.Fatalf("it ends while it waits: %q", h)
	case <-time.After(400 * time.Millisecond):
	}
	waits <- false
	select {
	case h := <-how:
		if h != trialLate {
			t.Errorf("%q", h)
		}
	case <-time.After(5 * time.Second):
		t.Error("it never ends")
	}
}
