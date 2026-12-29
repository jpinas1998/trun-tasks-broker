package daemon

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"trun/internal/config"
	"trun/internal/mirror"
	"trun/internal/plan"
	"trun/internal/system"
)

// CA-30: unused copies are deleted on their own; the one that has a job, not.
func TestCleanCopies(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	cfg, _ := config.Load()
	d := &Daemon{cfg: cfg, days: [2]int{30, 30}, reg: &logFile{path: config.Path("daemon.log")}, guests: map[plan.Key]*guest{}}
	peer := "nuc-" + mirror.Fingerprint("k")
	add := func(root string, days int) string {
		n := "web@main-" + mirror.Fingerprint(root)
		c := config.Path("work", peer, n)
		for _, x := range []string{c, config.Path("mirrors", peer, n+".git")} {
			if err := os.MkdirAll(filepath.Join(x, "inside"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		// The caches of Go and others leave read-only folders.
		_ = os.WriteFile(filepath.Join(c, "inside", "f"), nil, 0o400)
		_ = os.Chmod(filepath.Join(c, "inside"), 0o500)
		t.Cleanup(func() { _ = os.Chmod(filepath.Join(c, "inside"), 0o700) })
		f := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
		_ = os.Chtimes(c, f, f)
		return c
	}
	oldOne, newer, busyOne := add("/a/old", 31), add("/a/new", 29), add("/a/busy", 40)
	d.guests[plan.Key{Origin: "k", ID: 1}] = &guest{runs: RunningJob{Origin: "k", Folder: "k:/a/busy"}}
	_ = os.MkdirAll(config.Path("aside", "left"), 0o755) // whoever set it aside did not get to delete it
	if g := d.cleanCopies(context.Background()); len(g) != 1 || g[0].Kind != WholeCopy || g[0].Name != "web@main from nuc" {
		t.Errorf("deleted %+v", g)
	}
	if isFolder(oldOne) || isFolder(config.Path("mirrors", peer, filepath.Base(oldOne)+".git")) {
		t.Error("the old one is still there")
	}
	for limit := time.Now().Add(5 * time.Second); isFolder(config.Path("aside", "left")); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(limit) {
			t.Fatal("what was set aside stays for ever")
		}
	}
	if !isFolder(newer) || !isFolder(busyOne) {
		t.Error("it deleted one it should not have")
	}
}

// cleaner is a trund that only cleans, with a disk that is played.
func cleaner(t *testing.T) (d *Daemon, copyWith func(name string, mb int, ago time.Duration) string, free *int64) {
	t.Helper()
	t.Setenv("TRUN_HOME", t.TempDir())
	cfg, _ := config.Load()
	d = &Daemon{cfg: cfg, days: [2]int{30, 30}, reg: &logFile{path: config.Path("daemon.log")}, guests: map[plan.Key]*guest{}, local: &plan.Machine{}, disk: 100 << 30}
	room := int64(100 << 30)
	freeDisk = func(string) int64 { return room }
	t.Cleanup(func() { freeDisk = system.FreeDisk })
	peer := "nuc-" + mirror.Fingerprint("k")
	return d, func(name string, mb int, ago time.Duration) string {
		n := name + "@main-" + mirror.Fingerprint("/a/"+name)
		c, store := config.Path("work", peer, n), config.Path("mirrors", peer, n+".git")
		for _, x := range []string{filepath.Join(c, "node_modules", "x"), store} {
			if err := os.MkdirAll(x, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if b, err := exec.Command("git", "init", "-q", "--bare", store).CombinedOutput(); err != nil {
			t.Fatalf("%s", b)
		}
		put(t, filepath.Join(c, "node_modules", "x", "big"), make([]byte, mb<<20))
		put(t, filepath.Join(c, "app.ts"), []byte("code"))
		put(t, filepath.Join(store, "dependencies.json"), []byte(`{"node .":{"fingerprint":"f","leaves":["node_modules/"]}}`))
		f := time.Now().Add(-ago)
		_ = os.Chtimes(c, f, f)
		return c
	}, &room
}

func put(t *testing.T, file string, b []byte) {
	t.Helper()
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func installed(c string) bool { return isFolder(filepath.Join(c, "node_modules")) }

// CA-19: above the maximum the least used go, never those in use or used in the last hour, and the
// code stays.
func TestTooManyDependencies(t *testing.T) {
	d, copyWith, _ := cleaner(t)
	d.cleaned.DepsMax, d.cfg.Cleanup.DepsMaxGB = 8.0/1024, 8.0/1024 // 8 MB
	oldest, old, busy, recent := copyWith("oldest", 3, 72*time.Hour), copyWith("old", 3, 48*time.Hour), copyWith("busy", 3, 96*time.Hour), copyWith("recent", 3, time.Minute)
	d.guests[plan.Key{Origin: "k", ID: 1}] = &guest{runs: RunningJob{Origin: "k", Folder: "k:/a/busy"}}
	st, _ := os.Stat(oldest)
	if g := d.cleanCopies(context.Background()); len(g) != 2 || g[0].folder != oldest || g[1].folder != old || g[0].Kind != Dependencies || g[0].Bytes < 3<<20 {
		t.Errorf("deleted %+v", g)
	}
	if installed(oldest) || installed(old) || !installed(busy) || !installed(recent) {
		t.Error("the wrong ones")
	}
	if _, err := os.Stat(filepath.Join(oldest, "app.ts")); err != nil {
		t.Errorf("its code: %v", err)
	}
	if _, err := os.Stat(filepath.Join(storeOf(oldest), "dependencies.json")); err == nil {
		t.Error("the note says that they are still there")
	}
	if now, _ := os.Stat(oldest); !now.ModTime().Equal(st.ModTime()) {
		t.Error("cleaning is not using it")
	}
	// Under the maximum, but with the disk short: until there is room.
	d, copyWith, _ = cleaner(t)
	d.cleaned.DepsMax = 10
	oldest, old = copyWith("oldest", 3, 72*time.Hour), copyWith("old", 3, 48*time.Hour)
	freeDisk = func(string) int64 {
		if installed(oldest) {
			return 5<<30 - 2<<20
		}
		return 5<<30 + 1<<20
	}
	d.lookDisk(context.Background())
	for limit := time.Now().Add(5 * time.Second); time.Now().Before(limit); time.Sleep(5 * time.Millisecond) {
		d.mu.Lock()
		ends := !d.makingRoom
		d.mu.Unlock()
		if ends {
			break
		}
	}
	d.cleaning.Lock() // until it ends
	defer d.cleaning.Unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	b, _ := os.ReadFile(config.Path("daemon.log"))
	if d.lowDisk() || d.makingRoom || !installed(old) || strings.Contains(string(b), "GB free") {
		t.Errorf("low: %v, making room: %v, the second one is there: %v\n%s", d.lowDisk(), d.makingRoom, installed(old), b)
	}
}

// CA-20: the first time nothing is deleted without a person, not even with the disk short; and
// afterwards, neither with a lower maximum.
func TestDependenciesAsk(t *testing.T) {
	d, copyWith, free := cleaner(t)
	d.cfg.Cleanup.DepsMaxGB = 11
	a, b := copyWith("a", 3, 72*time.Hour), copyWith("b", 3, 48*time.Hour)
	*free = 1 << 30
	if g := d.cleanCopies(context.Background()); len(g) != 0 || !installed(a) || !installed(b) {
		t.Fatalf("deleted %+v", g)
	}
	if x := d.cleanup.Deps; x == nil || !x.Asks || x.Frees < 6<<20 || x.Bytes != x.Frees {
		t.Errorf("it says %+v", x)
	}
	if d.noRoom() == "it is low on disk" {
		t.Error("it has to say why it takes no jobs")
	}
	if err := d.confirmDeps(true, 10, true); err != errChange {
		t.Errorf("one that nobody has seen: %v", err)
	}
	// With room, there is nothing to ask.
	*free = 100 << 30
	d.lookDeps(context.Background())
	if d.cleaned.DepsMax != 11 || d.depsAsk() {
		t.Errorf("in use: %+v", d.cleaned)
	}
	d.cfg.Cleanup.DepsMaxGB = 4.0 / 1024
	rs := d.rubbish(context.Background(), nil)
	if len(rs) != 1 || !rs[0].Asks || rs[0].folder != a {
		t.Errorf("with a lower one: %+v", rs)
	}
	if d.cleanCopies(context.Background()); !installed(a) {
		t.Error("nobody has confirmed it")
	}
	if err := d.confirmDeps(true, 4.0/1024, false); err != nil {
		t.Fatal(err)
	}
	if rs := d.rubbish(context.Background(), nil); len(rs) != 1 || rs[0].Asks || !installed(a) {
		t.Errorf("whoever confirms it to clean at once finds it all there: %+v", rs)
	}
	if err := d.confirmDeps(true, 4.0/1024, true); err != nil {
		t.Fatal(err)
	}
	for limit := time.Now().Add(5 * time.Second); installed(a) && time.Now().Before(limit); time.Sleep(5 * time.Millisecond) {
	}
	d.cleaning.Lock() // until it ends
	if installed(a) || !installed(b) {
		t.Error("once confirmed, the least used one goes")
	}
	d.cleaning.Unlock()

	// What a person sees before saying yes is what is there, also what has arrived since the last time.
	copyWith("c", 5, 24*time.Hour)
	d.cfg.Cleanup.DepsMaxGB = 1.0 / 1024
	if d.lookAgain(context.Background()); d.cleanup.Deps == nil || d.cleanup.Deps.Frees < 8<<20 {
		t.Errorf("it would say %+v", d.cleanup.Deps)
	}
}

// CA-14: a job that arrives while its dependencies are being deleted finds them whole or does not
// find them, and then the note is gone too.
func TestCleaningAndArriving(t *testing.T) {
	d, copyWith, _ := cleaner(t)
	d.cleaned.DepsMax, d.cfg.Cleanup.DepsMaxGB = 1.0/(1<<20), 1.0/(1<<20)
	whole, none := 0, 0
	for i := range 100 {
		c := copyWith("web", 0, 72*time.Hour)
		put(t, filepath.Join(c, "node_modules", "x", "big"), make([]byte, 64<<10))
		f := time.Now().Add(-72 * time.Hour)
		_ = os.Chtimes(c, f, f)
		rs, done := d.rubbish(context.Background(), nil), make(chan []string)
		if len(rs) != 1 {
			t.Fatalf("%d: %+v", i, rs)
		}
		go func() { _, w := d.delete(rs); done <- w }()
		if i%2 == 0 {
			time.Sleep(time.Duration(i) * 10 * time.Microsecond)
		}
		k := plan.Key{Origin: "k", ID: i}
		d.mu.Lock() // this is how a job enters
		d.guests[k] = &guest{runs: RunningJob{Origin: "k", Folder: "k:/a/web"}}
		d.mu.Unlock()
		_, note := os.Stat(filepath.Join(storeOf(c), "dependencies.json"))
		_, big := os.Stat(filepath.Join(c, "node_modules", "x", "big"))
		w := <-done
		if _, after := os.Stat(filepath.Join(c, "node_modules", "x", "big")); (big == nil) != (after == nil) || (note == nil) != (big == nil) || (big == nil) != (len(w) == 0) {
			t.Fatalf("%d: halfway: the note %v, the files %v and then %v", i, note, big, after)
		}
		if discard(w); big == nil {
			whole++
		} else {
			none++
		}
		d.mu.Lock()
		delete(d.guests, k)
		d.mu.Unlock()
	}
	t.Logf("%d found them whole and %d did not find them", whole, none)
}

// CA-18: every so many days, by the clock on the wall.
func TestCleanUpDue(t *testing.T) {
	d, copyWith, _ := cleaner(t)
	now := time.Now()
	if !d.cleanUpDue(now) {
		t.Error("the first time")
	}
	d.cfg.Cleanup.EveryDays = 2
	for ago, due := range map[time.Duration]bool{47 * time.Hour: false, 49 * time.Hour: true, 300 * time.Hour: true, -time.Hour: true} {
		if d.cleaned.Last = now.Add(-ago); d.cleanUpDue(now) != due {
			t.Errorf("%s ago: %v", ago, !due)
		}
	}
	// What was used since then is compacted, however long ago that was.
	c := copyWith("web", 0, 40*time.Hour)
	refs := filepath.Join(storeOf(c), "refs", "trun")
	if err := os.MkdirAll(refs, 0o700); err != nil {
		t.Fatal(err)
	}
	at := now.Add(-40 * time.Hour)
	_ = os.Chtimes(refs, at, at)
	if !usedSince(storeOf(c), now.Add(-48*time.Hour)) || usedSince(storeOf(c), now.Add(-24*time.Hour)) {
		t.Error("since the last one")
	}
	d.cleanCopies(context.Background())
	e := &Daemon{reg: d.reg}
	if e.readCleaned(); time.Since(e.cleaned.Last) > time.Minute {
		t.Errorf("it is remembered: %+v", e.cleaned)
	}
}
