package remote

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"trun/internal/mirror"
	"trun/internal/plan"
	"trun/internal/process"
	"trun/internal/recipe"
	"trun/internal/system"
)

type bench struct {
	*testing.T
	o       Order
	or      mirror.Origin
	stdout  bytes.Buffer
	bad     bytes.Buffer
	phases  []Phase
	secrets []string
	peer    string   // whoever sends it; mac-1a if nothing is said
	ent     []string // environment of the machine that runs it
	limit   system.Limit
	cut     func() // closes the connection
	pipe    *Pipe
	ready   chan struct{}
}

func writes(t *testing.T, root string, fs map[string]string) {
	t.Helper()
	for n, c := range fs {
		f := filepath.Join(root, n)
		_ = os.MkdirAll(filepath.Dir(f), 0o755)
		if err := os.WriteFile(f, []byte(c), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func newOne(t *testing.T, fs map[string]string) *bench {
	d, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("TRUN_HOME", filepath.Join(d, "there"))
	root := filepath.Join(d, "my project")
	writes(t, root, fs)
	if b, err := exec.Command("git", "init", "-q", root).CombinedOutput(); err != nil {
		t.Fatal(string(b))
	}
	old := syscall.Umask(0o022)
	t.Cleanup(func() { syscall.Umask(old) })
	return &bench{T: t, or: mirror.Origin{Root: root, Common: filepath.Join(root, ".git"), Store: filepath.Join(d, "objects.git")},
		o: Order{ID: 7, Root: root, Copy: "web@main-1a", Umask: 0o022, Cores: 2}, ent: []string{"PATH=" + os.Getenv("PATH"), "FROM_THERE=1"}, ready: make(chan struct{})}
}

func (b *bench) runs(argv ...string) (End, Collected, error) {
	b.Helper()
	b.o.Argv = argv
	b.stdout.Reset()
	b.bad.Reset()
	b.phases = nil
	r1, w1 := io.Pipe() // from whoever launches to the executor
	r2, w2 := io.Pipe()
	doneCh := make(chan struct{})
	go func() {
		_ = Execute(r1, w2, nil)
		w2.Close()
		r1.Close()
		close(doneCh)
	}()
	b.cut = func() { w1.Close(); r2.Close() }
	b.pipe = NewPipe(r2, w1)
	if err := b.pipe.SendJSON(THost, HostInfo{Peer: cmp.Or(b.peer, "mac-1a"), Limit: b.limit, Threads: true, Environ: b.ent}); err != nil {
		b.Fatal(err)
	}
	l := &Launch{T: b.pipe, Order: b.o, Origin: b.or, Peer: "x", Output: &b.stdout, Error: &b.bad, OnPhase: func(f Phase) {
		b.phases = append(b.phases, f)
		if f.Phase == PhaseRunning {
			select {
			case b.ready <- struct{}{}:
			default:
			}
		}
	}, Secrets: func(ss []string) { b.secrets = ss }, Tracked: func([]string) ([]string, error) { return []string{"tracked.xml", "reports/tracked.md"}, nil }}
	end, collected, err := l.Run(context.Background())
	b.cut()
	select {
	case <-doneCh:
	case <-time.After(20 * time.Second):
		b.Fatal("the executor does not end")
	}
	return end, collected, err
}

// CA-5 and CA-6: both outputs byte by byte, the code and the paths from here.
func TestRun(t *testing.T) {
	b := newOne(t, map[string]string{"sub/x.sh": "#!/bin/sh\nprintf 'one\\033[1m\\r\\n'; printf 'bad\\n' >&2; pwd; echo \"$TRUN_CORES $OMP_NUM_THREADS $FROM_THERE $MINE $FORCE_COLOR\"; printf end; exit 3\n"})
	b.o.Cwd, b.o.Vars, b.o.Environ = "sub", []string{"MINE=" + b.o.Root + "/a"}, []string{"FORCE_COLOR=1"}
	end, _, err := b.runs("./x.sh")
	if err != nil {
		t.Fatal(err)
	}
	if q := "one\x1b[1m\r\n" + b.o.Root + "/sub\n2 1 1 " + b.o.Root + "/a 1\nend"; b.stdout.String() != q || b.bad.String() != "bad\n" || end.Code != 3 || end.Stage != "" {
		t.Errorf("output %q\nerror %q\n%+v", b.stdout.String(), b.bad.String(), end)
	}
	if end.DepsMS != 0 || len(end.Changed)+len(end.Added)+len(end.Ignored) != 0 {
		t.Errorf("%+v", end)
	}
}

// RF-37: there git gives the list of files, and there is no history.
func TestGitOfTheCopy(t *testing.T) {
	b := newOne(t, map[string]string{"a.js": "a", "sub/b.js": "b", ".gitignore": "dist\n", "dist/x": "x"})
	end, _, err := b.runs("/bin/sh", "-c", "cd sub; git ls-files --full-name :/; git rev-parse -q --verify HEAD || echo no commits; git rev-parse --show-toplevel")
	if q := ".gitignore\na.js\nsub/b.js\nno commits\n" + b.o.Root + "\n"; err != nil || b.stdout.String() != q || len(end.Added)+len(end.Changed)+len(end.Ignored) > 0 {
		t.Errorf("%q %+v %v", b.stdout.String(), end, err)
	}
}

// With a terminal, the command sees a terminal of the same size and receives what is typed.
func TestTerminal(t *testing.T) {
	b := newOne(t, map[string]string{"x.sh": "#!/bin/sh\n[ -t 0 ] && [ -t 1 ] && [ -t 2 ] && stty size; read x; echo \"read $x\"\n"})
	b.o.Terminal = process.Terminal{Input: true, Output: true, Error: true, Together: true, Rows: 31, Columns: 97}
	go func() { <-b.ready; time.Sleep(200 * time.Millisecond); _ = b.pipe.Send(TKeys, []byte("hello\r")) }()
	end, _, err := b.runs("./x.sh")
	if err != nil || end.Code != 0 || !strings.Contains(b.stdout.String(), "31 97\r\n") || !strings.Contains(b.stdout.String(), "read hello\r\n") {
		t.Errorf("%q %+v %v", b.stdout.String(), end, err)
	}
}

// CA-7: it installs when the lockfile changes, and only then; with its programs in front.
func TestDependencies(t *testing.T) {
	b := newOne(t, map[string]string{"lock.lock": "1", ".gitignore": "node_modules\ngenerated\n",
		"install.sh": "#!/bin/sh\necho installing\nmkdir -p node_modules/.bin generated; echo g > generated/g; printf '#!/bin/sh\\necho I am $(cat lock.lock)\\n' > node_modules/.bin/mine; chmod +x node_modules/.bin/mine; [ \"$(cat lock.lock)\" != bad ]\n"})
	b.o.Deps = []recipe.Step{{Dir: ".", Lockfiles: []string{"lock.lock"}, Install: []string{"./install.sh"}}}
	end, _, err := b.runs("mine")
	if err != nil || b.stdout.String() != "I am 1\n" || end.DepsMS == 0 || len(b.phases) != 2 || b.phases[0].Phase != PhaseInstalling {
		t.Fatalf("%q %+v %+v %v", b.stdout.String(), end, b.phases, err)
	}
	if end, _, _ = b.runs("/bin/cat", "generated/g"); end.DepsMS != 0 || len(b.phases) != 1 || b.stdout.String() != "g\n" {
		t.Errorf("without changes: %q %+v %+v", b.stdout.String(), end, b.phases)
	}
	writes(t, b.o.Root, map[string]string{"lock.lock": "bad"})
	if end, _, _ = b.runs("mine"); end.Stage != StageDeps || end.Code != 1 || string(end.Output) != "installing\n" || b.stdout.Len() > 0 {
		t.Errorf("installation that fails: %+v %q", end, end.Output)
	}
	writes(t, b.o.Root, map[string]string{"lock.lock": "2"})
	if end, _, _ = b.runs("mine"); end.DepsMS == 0 || b.stdout.String() != "I am 2\n" {
		t.Errorf("after fixing it: %+v %q", end, b.stdout.String())
	}
}

// Two lockfiles in the same folder do not reinstall each other for ever.
func TestTwoInstallations(t *testing.T) {
	b := newOne(t, map[string]string{"uv.lock": "1", "pnpm-lock.yaml": "1", "i.sh": "#!/bin/sh\nexit 0\n"})
	py := []recipe.Step{{Dir: ".", Lockfiles: []string{"uv.lock"}, Install: []string{"./i.sh", "py"}}}
	js := []recipe.Step{{Dir: ".", Lockfiles: []string{"pnpm-lock.yaml"}, Install: []string{"./i.sh", "js"}}}
	for i, ds := range [][]recipe.Step{py, js, py, js} {
		b.o.Deps = ds
		if end, _, err := b.runs("/bin/echo"); err != nil || (end.DepsMS > 0 || len(b.phases) > 1) != (i < 2) {
			t.Errorf("%d: %+v %+v %v", i, end, b.phases, err)
		}
	}
}

// RNF-14: whoever launches knows which secrets of the other machine cannot be stored, before
// seeing them.
func TestSecretsFromThere(t *testing.T) {
	b := newOne(t, map[string]string{"a": "a"})
	b.ent = append(b.ent, "API_TOKEN=very-secret-1", "NAME=ordinary-long")
	if _, _, err := b.runs("/bin/sh", "-c", "echo $API_TOKEN"); err != nil || b.stdout.String() != "very-secret-1\n" {
		t.Errorf("the output is not touched: %q %v", b.stdout.String(), err)
	}
	if !slices.Equal(b.secrets, []string{"very-secret-1"}) {
		t.Errorf("%q", b.secrets)
	}
}

// CA-10: what is missing is said by its name, whether known before or when running.
func TestMissing(t *testing.T) {
	b := newOne(t, map[string]string{"x.sh": "#!/bin/sh\nneither-does-this --version\n"})
	b.o.Repeats = true
	if end, _, err := b.runs("does-not-exist", "test"); err != nil || end.Stage != StageMissing || end.Missing != "does-not-exist" || end.Code != 127 {
		t.Errorf("%+v %v", end, err)
	}
	if end, _, err := b.runs("./x.sh"); err != nil || end.Stage != StageMissing || end.Missing != "neither-does-this" {
		t.Errorf("%+v %v %q", end, err, b.bad.String())
	}
	b.o.Deps = []recipe.Step{{Dir: ".", Lockfiles: []string{"x.sh"}, Install: []string{"uvx-does-not-exist", "sync"}}}
	if end, _, err := b.runs("/bin/echo"); err != nil || end.Stage != StageMissing || end.Missing != "uvx-does-not-exist" {
		t.Errorf("%+v %v", end, err)
	}
}

// CA-26, CA-13 and CA-36: what comes back, what is respected and what is told.
func TestComesBack(t *testing.T) {
	b := newOne(t, map[string]string{".gitignore": "dist\n.next\nr.xml\nextra\n", "a.txt": "a", "tracked.xml": "mine", "dist/old.js": "v", ".next/old": "v", ".next/cache/mine": "c",
		"x.sh": "#!/bin/sh\nmkdir -p dist/sub .next/cache extra; echo n > dist/sub/n.js; ln -s sub/n.js dist/l; echo b > .next/BUILD_ID; echo c > .next/cache/its-own\n" +
			"echo \"<f p='$PWD/a.py'/>\" > r.xml; echo other > tracked.xml; echo s > new.snap; echo b > a.txt; echo e > extra/e; chmod 750 dist/sub/n.js; exit 1\n"})
	b.o.ComesBack, b.o.Reports = []string{"dist", ".next", "stays-here"}, []string{"r.xml", "tracked.xml"}
	b.o.WholeOnes = true
	end, collected, err := b.runs("./x.sh")
	if err != nil || end.Code != 1 {
		t.Fatal(err, end)
	}
	reads := func(n string) string { x, _ := os.ReadFile(filepath.Join(b.o.Root, n)); return string(x) }
	if reads("dist/old.js") != "v" || reads("r.xml") != "" {
		t.Error("until it is known whether it counts, nothing changes here")
	}
	if err := collected.Put(); err != nil {
		t.Fatal(err)
	}
	for n, q := range map[string]string{"dist/sub/n.js": "n\n", "dist/l": "n\n", "dist/old.js": "", ".next/BUILD_ID": "b\n", ".next/old": "", ".next/cache/mine": "c", ".next/cache/its-own": "",
		"r.xml": "<f p='" + b.o.Root + "/a.py'/>\n", "tracked.xml": "mine", "a.txt": "a", "new.snap": ""} {
		if reads(n) != q {
			t.Errorf("%s: %q, expected %q", n, reads(n), q)
		}
	}
	if st, _ := os.Stat(filepath.Join(b.o.Root, "dist/sub/n.js")); st == nil || st.Mode().Perm() != 0o750 {
		t.Error("permissions of what comes back")
	}
	if !slices.Equal(collected.LeftAlone, []string{"tracked.xml"}) || !slices.Equal(collected.Roots, []string{".next", "dist", "r.xml"}) || !slices.Equal(end.StillMissing, []string{"stays-here"}) {
		t.Errorf("%+v %+v", collected, end)
	}
	if !slices.Equal(end.Changed, []string{"a.txt", "tracked.xml"}) || !slices.Equal(end.Added, []string{"new.snap"}) || !slices.Equal(end.Ignored, []string{".next/", "dist/", "extra/", "r.xml"}) {
		t.Errorf("%+v", end)
	}
	if m, _ := filepath.Glob(filepath.Join(b.o.Root, ".trun-*")); len(m) > 0 {
		t.Errorf("%q is left", m)
	}
	// The next time it starts clean: nothing from the previous one is left there.
	if _, _, err = b.runs("/bin/sh", "-c", "ls; ls dist extra; cat a.txt"); err != nil || strings.Contains(b.stdout.String(), "new.snap") || strings.Contains(b.stdout.String(), "n.js") {
		t.Errorf("%q %v", b.stdout.String(), err)
	}
}

// R-18 and CA-37: from a folder the person declares only what the job created or changed comes
// back. What is theirs is not deleted, nor overwritten if they touch it in the meantime.
func TestComesBackWithoutOverwriting(t *testing.T) {
	b := newOne(t, map[string]string{".gitignore": "reports/hist\n", "reports/notes.md": "mine", "reports/data.csv": "1", "reports/tracked.md": "s", "reports/hist/yesterday.html": "yesterday", "other.csv": "o",
		"x.sh": "#!/bin/sh\nmkdir -p reports/hist; echo \"$PWD\" > reports/r.xml; echo 2 >> reports/data.csv; echo x > reports/tracked.md; echo today > reports/hist/today.html; echo its-own > reports/later.md; touch reports/now\n" +
			"while [ ! -e \"$1\" ]; do sleep 0.05; done; exit 1\n"})
	b.o.ComesBack, b.o.Reports = []string{"reports", "*.csv"}, []string{"reports/r.xml"} // the report is inside: it travels once
	reads := func(n string) string { x, _ := os.ReadFile(filepath.Join(b.o.Root, n)); return string(x) }
	goOn := filepath.Join(t.TempDir(), "still")
	go func() {
		time.Sleep(300 * time.Millisecond) // the copy has already gone out
		writes(t, b.o.Root, map[string]string{"reports/notes.md": "changed", "reports/later.md": "mine", "reports/new.md": "n"})
		_ = os.WriteFile(goOn, nil, 0o600)
	}()
	end, collected, err := b.runs("./x.sh", goOn)
	if err != nil || end.Code != 1 {
		t.Fatal(err, end)
	}
	if err := collected.Put(); err != nil {
		t.Fatal(err)
	}
	for n, q := range map[string]string{"reports/notes.md": "changed", "reports/new.md": "n", "reports/later.md": "mine", "reports/data.csv": "12\n", "reports/tracked.md": "s",
		"reports/hist/yesterday.html": "yesterday", "reports/hist/today.html": "today\n", "reports/r.xml": b.o.Root + "\n", "other.csv": "o"} {
		if reads(n) != q {
			t.Errorf("%s: %q, expected %q", n, reads(n), q)
		}
	}
	if !slices.Equal(collected.Touched, []string{"reports/later.md"}) || !slices.Equal(collected.LeftAlone, []string{"reports/tracked.md"}) {
		t.Errorf("%+v", collected)
	}
	// What is discarded leaves no trace.
	if _, collected, err = b.runs("./x.sh", goOn); err != nil {
		t.Fatal(err)
	}
	if collected.Discard(); reads("reports/data.csv") != "12\n" {
		t.Error("throwing it away changes nothing")
	}
	if m, _ := filepath.Glob(filepath.Join(b.o.Root, ".trun-*")); len(m) > 0 {
		t.Errorf("%q is left", m)
	}
}

// R-25: a script that ends in 127 may have done things before: its code counts.
func TestMissing127(t *testing.T) {
	b := newOne(t, map[string]string{"x.sh": "#!/bin/sh\necho sends\nthis-does-not-exist\n"})
	if end, _, err := b.runs("./x.sh"); err != nil || end.Code != 127 || end.Stage != "" {
		t.Errorf("%+v %v", end, err)
	}
	b.o.Repeats = true
	if end, _, err := b.runs("./x.sh"); err != nil || end.Stage != StageMissing || end.Missing != "this-does-not-exist" {
		t.Errorf("%+v %v", end, err)
	}
}

// CA-29: if what is there is broken, the copy goes whole and the job comes out the same.
func TestBrokenCopy(t *testing.T) {
	b := newOne(t, map[string]string{"a.txt": strings.Repeat("one\n", 500), "b.txt": "b"})
	if _, _, err := b.runs("/bin/cat", "b.txt"); err != nil {
		t.Fatal(err)
	}
	packs, _ := filepath.Glob(filepath.Join(os.Getenv("TRUN_HOME"), "mirrors/*/*/objects/pack/*"))
	if len(packs) == 0 {
		t.Fatal("there is nothing to break")
	}
	for _, p := range packs {
		os.Remove(p)
	}
	writes(t, b.o.Root, map[string]string{"a.txt": strings.Repeat("one\n", 500) + "two"})
	end, _, err := b.runs("/usr/bin/tail", "-c", "3", "a.txt")
	if err != nil || end.Stage != "" || b.stdout.String() != "two" {
		t.Errorf("%+v %v %q", end, err, b.stdout.String())
	}
	os.Chmod(filepath.Join(os.Getenv("TRUN_HOME"), "mirrors", "mac-1a"), 0o500) // and if there is no way, it is said
	defer os.Chmod(filepath.Join(os.Getenv("TRUN_HOME"), "mirrors", "mac-1a"), 0o700)
	os.RemoveAll(filepath.Join(os.Getenv("TRUN_HOME"), "work"))
	b.o.Copy = "other@main-2b"
	if end, _, err = b.runs("/bin/echo"); err != nil || end.Stage != StageCopy {
		t.Errorf("%+v %v", end, err)
	}
}

func aliveIDs(mark string) string {
	b, _ := exec.Command("pgrep", "-fl", mark).Output()
	return strings.TrimSpace(string(b))
}

// CA-11 and CA-14: when cut off or when it ends, no process is left there.
func TestNoLeftovers(t *testing.T) {
	mark := strconv.Itoa(870000000 + os.Getpid()) // it fits in `sleep`, and is different in each copy of the test
	b := newOne(t, map[string]string{"x.sh": "#!/bin/bash\ntrap '' TERM\n(trap '' TERM; exec sleep " + mark + ") &\nsleep " + mark + "\n"})
	go func() { <-b.ready; time.Sleep(300 * time.Millisecond); b.cut() }()
	t0 := time.Now()
	if _, _, err := b.runs("./x.sh"); err == nil {
		t.Error("a cut-off is not noticed")
	}
	if d := time.Since(t0); d > 8*time.Second || aliveIDs("sleep "+mark) != "" {
		t.Errorf("after the cut-off, at %s there are still: %s", d, aliveIDs("sleep "+mark))
	}
	placed := filepath.Join(t.TempDir(), "placed") // without the trap set, Ctrl-C kills it without a word
	go func() {
		<-b.ready
		for i := 0; i < 500; i++ {
			if _, err := os.Stat(placed); err == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		_ = b.pipe.Send(TSignal, []byte{byte(syscall.SIGINT)})
	}()
	writes(t, b.o.Root, map[string]string{"x.sh": "#!/bin/bash\ntrap 'echo bye; exit 130' INT\nsleep " + mark + " &\n: > '" + placed + "'\nwait\n"})
	end, _, err := b.runs("./x.sh")
	if err != nil || end.Code != 130 || b.stdout.String() != "bye\n" || aliveIDs("sleep "+mark) != "" {
		t.Errorf("Ctrl-C: %+v %v %q, still there %s", end, err, b.stdout.String(), aliveIDs("sleep "+mark))
	}
	go func() { <-b.ready; time.Sleep(300 * time.Millisecond); _ = b.pipe.Send(TTerminate, nil) }()
	writes(t, b.o.Root, map[string]string{"x.sh": "#!/bin/bash\nsleep " + mark + " & sleep " + mark + "\n"})
	if end, _, err = b.runs("./x.sh"); err != nil || end.Code != 143 || aliveIDs("sleep "+mark) != "" {
		t.Errorf("end: %+v %v, still there %s", end, err, aliveIDs("sleep "+mark))
	}
}

// CA-31: the default permissions are those of whoever launches.
func TestUmask(t *testing.T) {
	b := newOne(t, map[string]string{"a": "a"})
	b.o.Umask = 0o027
	if _, _, err := b.runs("/bin/sh", "-c", "umask; touch n; ls -l n | cut -c1-10"); err != nil || b.stdout.String() != "0027\n-rw-r-----\n" {
		t.Errorf("%q %v", b.stdout.String(), err)
	}
}

// R-14: each installation counts on its own, and if a job deletes what was installed it is
// repeated.
func TestInstallationsLost(t *testing.T) {
	b := newOne(t, map[string]string{"one.lock": "1", "two.lock": "bad", ".gitignore": "generated\nnode_modules\n",
		"one.sh": "#!/bin/sh\nmkdir -p generated node_modules/.bin; echo g > generated/client.py\nprintf '#!/bin/sh\\necho 1 passed\\n' > node_modules/.bin/mytest; chmod +x node_modules/.bin/mytest\n",
		"two.sh": "#!/bin/sh\n[ \"$(cat two.lock)\" != bad ]\n"})
	b.o.Repeats = true
	b.o.Deps = []recipe.Step{{Dir: ".", Lockfiles: []string{"one.lock"}, Install: []string{"./one.sh"}}, {Dir: ".", Lockfiles: []string{"two.lock"}, Install: []string{"./two.sh"}}}
	if end, _, err := b.runs("/bin/cat", "generated/client.py"); err != nil || end.Stage != StageDeps {
		t.Fatalf("the second one had to fail: %+v %v", end, err)
	}
	writes(t, b.o.Root, map[string]string{"two.lock": "2"})
	for range 2 {
		if end, _, err := b.runs("/bin/cat", "generated/client.py"); err != nil || end.Code != 0 || end.Stage != "" {
			t.Fatalf("what the first one generated was lost: %+v %v %q", end, err, b.bad.String())
		}
	}
	if end, _, _ := b.runs("mytest"); end.Code != 0 || end.DepsMS != 0 {
		t.Fatalf("there was no need to install: %+v", end)
	}
	b.runs("rm", "-rf", "node_modules")
	if end, _, _ := b.runs("mytest"); end.Code != 0 || end.Stage != "" {
		t.Errorf("without node_modules: %+v", end)
	}
}

// python puts in the PATH of there a Python of that version that only knows how to make an
// environment, whose own python notes down in `log` what it is asked for.
func (b *bench) python(versions ...string) {
	dir := b.TempDir()
	for _, v := range versions {
		writes(b.T, dir, map[string]string{"python" + v: "#!/bin/sh\nmkdir -p \"$3/bin\"; echo 'version = " + v + ".1' > \"$3/pyvenv.cfg\"\n" +
			"printf '#!/bin/sh\\necho " + v + " \"$@\" >> \"$VIRTUAL_ENV/log\"\\n' > \"$3/bin/python\"; for n in pytest python3 python" + v + "; do cp \"$3/bin/python\" \"$3/bin/$n\"; done; chmod +x \"$3/bin/\"*\n"})
	}
	b.ent = append(b.ent, "PATH="+dir+":/usr/bin:/bin")
}

func pip(dir, environ, version string, files ...string) recipe.Recipe {
	return recipe.Recipe{ID: "x", Language: recipe.Python3, Dir: dir, Python: &recipe.Python{Version: version, Path: environ},
		Steps: []recipe.Step{{Dir: dir, ToolName: "python", Lockfiles: files, Install: append([]string{"python", "-m", "pip", "install", "-r"}, files[0])}}}
}

// 0007, CA-9: the environment is made with the version and in the path of here, or not at all.
func TestVersionOfPython(t *testing.T) {
	b := newOne(t, map[string]string{"api/r.txt": "1", ".gitignore": "venv\n"})
	b.python("3.12", "3.14")
	b.o.Recipes = []recipe.Recipe{pip("api", "api/venv", "3.14", "r.txt")}
	if end, _, err := b.runs("/bin/sh", "-c", "pytest a; cat api/venv/log"); err != nil || end.Code != 0 || b.stdout.String() != "3.14 -m pip install -r r.txt\n" {
		t.Errorf("%q %q %+v %v", b.stdout.String(), b.bad.String(), end, err)
	}
	b.o.Recipes = []recipe.Recipe{pip("api", "api/venv", "3.99", "r.txt")} // none has it
	if end, _, _ := b.runs("/bin/echo"); end.Stage != StageMissing || end.Missing != "python3.99" || end.Code != 127 || end.Recipe != "x" {
		t.Errorf("%+v", end)
	}
	// uv makes its own, with that version and without downloading any.
	writes(t, b.o.Root, map[string]string{"uv": "#!/bin/sh\nmkdir -p venv; echo $UV_PYTHON_DOWNLOADS $UV_PROJECT_ENVIRONMENT $(basename $UV_PYTHON) > ../got\n"})
	r := pip(".", ".venv", "3.12", "uv.lock")
	r.Steps[0].Install, r.Steps[0].ToolName = []string{"./uv", "sync"}, "uv"
	b.o.Recipes = []recipe.Recipe{r}
	writes(t, b.o.Root, map[string]string{"uv": "#!/bin/sh\necho $UV_PYTHON_DOWNLOADS $UV_PROJECT_ENVIRONMENT $(basename $UV_PYTHON) > venv\n"})
	if end, _, err := b.runs("/bin/cat", "venv"); err != nil || b.stdout.String() != "never "+b.o.Root+"/.venv python3.12\n" {
		t.Errorf("%q %+v %v", b.stdout.String(), end, err)
	}
}

// In Debian and Ubuntu, what makes environments comes in a package of its own (R-5). With uv it is not
// needed; without it, what is told is what has to be installed.
func TestPythonWithoutVenv(t *testing.T) {
	b := newOne(t, map[string]string{"r.txt": "1", ".gitignore": ".venv\n"})
	b.python("3.14")
	dir, _, _ := strings.Cut(process.ValueOf(b.ent, "PATH"), ":")
	if err := os.Rename(filepath.Join(dir, "python3.14"), filepath.Join(dir, "real")); err != nil {
		t.Fatal(err)
	}
	writes(t, dir, map[string]string{"python3.14": "#!/bin/sh\nmkdir -p \"$3/bin\"; touch \"$3/halfway\"; cat <<'E'\nThe virtual environment was not created successfully because ensurepip is not\navailable.  On Debian/Ubuntu systems, you need to install the python3-venv\npackage using the following command.\n\n    apt install python3.14-venv\n\nFailing command: x/python3.14\nE\nexit 1\n"})
	b.o.Recipes = []recipe.Recipe{pip(".", ".venv", "3.14", "r.txt")}
	if end, _, _ := b.runs("/bin/echo"); end.Stage != StageDeps || end.Code != 1 || Why(string(end.Output)) != "Python cannot make environments there: `sudo apt install python3.14-venv`" {
		t.Errorf("%+v: %s", end, Why(string(end.Output)))
	}
	writes(t, dir, map[string]string{"uv": "#!/bin/sh\n[ \"$1 $2 $3\" = 'venv --seed --python' ] && [ ! -e \"$5\" ] && exec " + dir + "/real -m venv \"$5\"\n"})
	if end, _, err := b.runs("/bin/cat", ".venv/log"); err != nil || end.Code != 0 || end.Stage != "" || b.stdout.String() != "3.14 -m pip install -r r.txt\n" {
		t.Errorf("%q %q %+v %v", b.stdout.String(), b.bad.String(), end, err)
	}
}

// 0007, CA-8: what makes it install again, and what does not.
func TestInstallsAgain(t *testing.T) {
	b := newOne(t, map[string]string{"r.txt": "-r base.txt", "base.txt": "1", "package-lock.json": "1", "package.json": "1", "db/schema.prisma": "1", ".gitignore": "node_modules\n.venv\ndone\nnode\n",
		"one.sh": "#!/bin/sh\nmkdir -p node_modules apps/a/node_modules; ls node_modules >> done; echo one >> done; touch node_modules/one\n", "two.sh": "#!/bin/sh\necho two >> done; touch node_modules/two\n"})
	b.python("3.12")
	js := recipe.Recipe{Language: recipe.Node, Dir: ".", Steps: []recipe.Step{{Dir: ".", Lockfiles: []string{"package-lock.json"}, Install: []string{"./one.sh"}},
		{Dir: ".", Install: []string{"./two.sh"}, Files: []string{"package.json", "db/schema.prisma"}}}}
	b.o.Recipes = []recipe.Recipe{pip(".", ".venv", "3.12", "r.txt", "base.txt"), js}
	node := t.TempDir()
	version := func(v string) { writes(t, node, map[string]string{"node": "#!/bin/sh\necho v" + v + "\n"}) }
	version("22.1.0")
	b.ent = append(b.ent, "PATH="+node+":"+process.ValueOf(b.ent, "PATH"))
	run := func(what, wanted string) {
		t.Helper()
		if end, _, err := b.runs("/bin/sh", "-c", "touch done; tr '\\n' ' ' < done; [ ! -f .venv/log ] || echo py; rm -f done .venv/log"); err != nil || end.Stage != "" || strings.TrimSpace(b.stdout.String()) != wanted {
			t.Errorf("%s: %q, not %q %+v %v", what, b.stdout.String(), wanted, end, err)
		}
	}
	run("the first time", "one two py")
	run("without changes", "")
	writes(t, b.o.Root, map[string]string{"base.txt": "2"})
	run("a file reached by a -r", "py")
	writes(t, b.o.Root, map[string]string{"db/schema.prisma": "2"}) // both, and over nothing: `ls` finds it empty
	run("only the schema", "one two")
	version("24.0.0")
	run("another version of Node", "one two")
	writes(t, b.o.Root, map[string]string{"package.json": "2"})
	run("package.json", "one two")
	b.o.FromScratch = true
	run("from scratch", "one two py")
	b.o.FromScratch = false
	if ds, _ := os.ReadDir(filepath.Join(os.Getenv("TRUN_HOME"), "work/mac-1a/web@main-1a")); !slices.ContainsFunc(ds, func(d os.DirEntry) bool { return d.Name() == "node_modules" }) {
		t.Errorf("%v", ds)
	}
}

// 0007, CA-13: what was left halfway is never used, not even on going back to the earlier lockfile.
func TestHalfwayInstallation(t *testing.T) {
	b := newOne(t, map[string]string{"p.lock": "1", ".gitignore": "node_modules\n",
		"i.sh": "#!/bin/sh\nmkdir -p node_modules\ncp p.lock node_modules/one\n[ \"$(cat p.lock)\" = 1 ] || { touch ../started; [ \"$(cat p.lock)\" = full ] && exit 1; sleep 60; }\ncp p.lock node_modules/two\n"})
	b.o.Recipes = []recipe.Recipe{{Language: recipe.Node, Dir: ".", Steps: []recipe.Step{{Dir: ".", Lockfiles: []string{"p.lock"}, Install: []string{"./i.sh"}}}}}
	whole := func(what string) {
		t.Helper()
		if end, _, err := b.runs("/bin/sh", "-c", "cat node_modules/one node_modules/two"); err != nil || end.Code != 0 || b.stdout.String() != "11" {
			t.Errorf("%s: %q %+v %v", what, b.stdout.String(), end, err)
		}
	}
	whole("the first time")
	started := filepath.Join(os.Getenv("TRUN_HOME"), "work/mac-1a/started")
	writes(t, b.o.Root, map[string]string{"p.lock": "2"})
	go func() {
		for range 200 {
			if _, err := os.Stat(started); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		b.cut()
	}()
	if _, _, err := b.runs("/bin/echo"); err == nil {
		t.Error("it had to be cut off")
	}
	writes(t, b.o.Root, map[string]string{"p.lock": "1"})
	whole("cut off halfway")
	writes(t, b.o.Root, map[string]string{"p.lock": "full"})
	if end, _, _ := b.runs("/bin/echo"); end.Stage != StageDeps {
		t.Errorf("%+v", end)
	}
	writes(t, b.o.Root, map[string]string{"p.lock": "1"})
	whole("without room on the disk")
}

// 0007, R-12: what an earlier version of trun noted down does not claim what is installed now, an
// environment may have any name, and an installation that is cut off in a job is not taken for good.
func TestNotesOfOthers(t *testing.T) {
	b := newOne(t, map[string]string{"r.txt": "1", "p.lock": "1", ".gitignore": "node_modules\nenv\ndone\n", "i.sh": "#!/bin/sh\nls node_modules 2>/dev/null >> done; mkdir -p node_modules; touch node_modules/new\n"})
	b.python("3.12")
	b.o.Deps = []recipe.Step{{Dir: ".", Lockfiles: []string{"p.lock"}, Install: []string{"/bin/sh", "-c", "mkdir -p node_modules && touch node_modules/old"}}}
	if end, _, err := b.runs("/bin/ls", "node_modules"); err != nil || b.stdout.String() != "old\n" {
		t.Fatalf("%+v %v", end, err)
	}
	b.o.Deps = nil
	js := recipe.Recipe{Language: recipe.Node, Dir: ".", Steps: []recipe.Step{{Dir: ".", Lockfiles: []string{"p.lock"}, Install: []string{"./i.sh"}}}}
	b.o.Recipes = []recipe.Recipe{pip(".", "env", "3.12", "r.txt"), js}
	run := func(what, wanted string, argv ...string) {
		t.Helper()
		if end, _, err := b.runs(argv...); err != nil || end.Stage != "" || b.stdout.String() != wanted {
			t.Errorf("%s: %q, not %q %+v %v", what, b.stdout.String(), wanted, end, err)
		}
	}
	look := []string{"/bin/sh", "-c", "cat done 2>/dev/null; ls node_modules; ls env | grep -c log; rm -f done"}
	run("over what an earlier version left", "new\n1\n", look...)
	notes := readNotes(mirror.Target{Folder: filepath.Join(os.Getenv("TRUN_HOME"), "work/mac-1a/web@main-1a"), Store: storeOfTest(t)})
	if len(notes) != 2 || !slices.Contains(notes["python env"].Leaves, "env/") || !slices.Contains(notes["node ."].Leaves, "node_modules/") {
		t.Errorf("%+v", notes)
	}
	// `npm ci` in the command itself: only if it ends well, and could not otherwise, it is still good.
	writes(t, b.o.Root, map[string]string{"npm": "#!/bin/sh\nrm -rf node_modules; mkdir node_modules; touch node_modules/half\n"})
	for cmd, stays := range map[string]bool{"./npm ci && true": true, "./npm ci && exit 4": false, "./npm ci; true": false, "./npm install x && true": false} {
		run("first of all", "", "true")
		if end, _, err := b.runs("/bin/sh", "-c", cmd); err != nil || end.Stage != "" {
			t.Errorf("%s: %+v %v", cmd, end, err)
		}
		notes := readNotes(mirror.Target{Store: storeOfTest(t)})
		if _, ok := notes["node ."]; ok != stays || notes["python env"].Fingerprint == "" {
			t.Errorf("%s: %+v", cmd, notes)
		}
	}
	if _, _, err := b.runs("/bin/sh", "-c", "./npm ci; true"); err != nil {
		t.Error(err)
	}
	run("after one that did not end well", "new\n1\n", "/bin/sh", "-c", "ls node_modules; ls env | grep -c log")
	// Nothing is taken out through a link to somewhere else.
	theirs := t.TempDir()
	writes(t, theirs, map[string]string{"node_modules/theirs": ""})
	in := filepath.Join(os.Getenv("TRUN_HOME"), "work/mac-1a/web@main-1a")
	if err := os.Symlink(theirs, filepath.Join(in, "linked")); err != nil {
		t.Fatal(err)
	}
	if to, err := TakeOut(filepath.Join(in, "linked/node_modules")); err == nil || to != "" {
		t.Errorf("%q %v", to, err)
	}
	if _, err := os.Stat(filepath.Join(theirs, "node_modules/theirs")); err != nil {
		t.Error(err)
	}
	if to, err := TakeOut(filepath.Join(in, "not/there")); err != nil || to != "" {
		t.Errorf("%q %v", to, err)
	}
	// The folder of the copies may be a link itself.
	home := os.Getenv("TRUN_HOME")
	if err := errors.Join(os.Rename(filepath.Join(home, "work"), filepath.Join(home, "moved")), os.Symlink(filepath.Join(home, "moved"), filepath.Join(home, "work"))); err != nil {
		t.Fatal(err)
	}
	if to, err := TakeOut(filepath.Join(in, "node_modules")); err != nil || to == "" {
		t.Errorf("%q %v", to, err)
	}
}

// storeOfTest is the store of the only copy there is.
func storeOfTest(t *testing.T) string {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(os.Getenv("TRUN_HOME"), "mirrors/*/*.git"))
	if len(m) != 1 {
		t.Fatalf("%q", m)
	}
	return m[0]
}

// 0007, R-7 and R-13: the values of the tests reach the checks and the command, never what is
// installed; and in a workspace the runner may be in its own folder.
func TestValuesOfTests(t *testing.T) {
	b := newOne(t, map[string]string{".gitignore": "node_modules\n", "p.lock": "1", "ws/x": "",
		"i.sh": "#!/bin/sh\nmkdir -p node_modules ws/node_modules/.bin; echo \"[$A_VALUE]\" > node_modules/saw\nprintf '#!/bin/sh\\necho \"$A_VALUE $ITS_KEY\"; exit 1\\n' > ws/node_modules/.bin/runs; chmod +x ws/node_modules/.bin/runs\n"})
	b.o.Values = []string{"A_VALUE=of-the-tests", "ITS_TOKEN=a-secret-of-tests"}
	b.o.Recipes = []recipe.Recipe{{ID: "r1", Language: recipe.Node, Dir: ".", Steps: []recipe.Step{{Dir: ".", Lockfiles: []string{"p.lock"}, Install: []string{"./i.sh"}}}}}
	if end, _, err := b.runs("/bin/sh", "-c", "cat node_modules/saw; echo $A_VALUE"); err != nil || b.stdout.String() != "[]\nof-the-tests\n" {
		t.Errorf("%q %+v %v", b.stdout.String(), end, err)
	}
	b.o.Trial = &Trial{Checks: []recipe.Check{{Need: plan.Need{Recipe: "r1", Runner: "runs"}, Argv: []string{"runs"}, Dir: "ws", Vars: []string{"ITS_KEY=a-secret-of-the-command"}}}}
	end, _, err := b.runs("true")
	if err != nil || len(end.Tried) != 1 || end.Tried[0].Missing != "" || end.Tried[0].Cause != "of-the-tests ***" {
		t.Errorf("%+v %v", end, err)
	}
}

// 0007, R-13: what a trial says of each runner, and that the command is never run.
func TestTrial(t *testing.T) {
	b := newOne(t, map[string]string{".gitignore": "node_modules\n", "p.lock": "1", "i.sh": "#!/bin/sh\nmkdir -p node_modules; echo installed\n",
		"py.sh": "#!/bin/sh\ncase \"$1\" in\nall) echo 'tests/a.py::test_a[x: y]'; echo; echo '1 test collected in 0.1s';;\nsome) echo 'tests/a.py: 3'; echo 'E   ModuleNotFoundError: No module named pydantic'; exit 2;;\n" +
			"none) printf 'Traceback\\n  File \"x\", line 3\\nKeyError: \"SECRET_KEY\"\\n\\n=== 1 error in 0.1s ===\\n'; exit 2;;\nzero) echo 'no tests collected in 0.1s'; exit 5;;\nprog) exec neither-does-this;;\nsecret) echo \"Error: $API_TOKEN\"; exit 1;; esac\n"})
	b.o.Environ = []string{"API_TOKEN=only-for-tests"}
	b.o.Recipes = []recipe.Recipe{{ID: "r1", Language: recipe.Node, Dir: ".", Steps: []recipe.Step{{Dir: ".", Lockfiles: []string{"p.lock"}, Install: []string{"./i.sh"}}}}}
	b.o.Trial = &Trial{}
	add := func(argv ...string) {
		b.o.Trial.Checks = append(b.o.Trial.Checks, recipe.Check{Need: plan.Need{Recipe: "r1", Runner: argv[len(argv)-1]}, Argv: argv, Dir: ".", Lists: true})
	}
	for _, x := range []string{"all", "some", "none", "zero", "prog", "secret"} {
		add("./py.sh", x)
	}
	add("not-there")
	end, _, err := b.runs("/bin/sh", "-c", "echo ran > ../ran")
	if err != nil || end.Stage != "" || end.Commit == "" || len(end.Tried) != 7 || b.phases[0].Phase != PhaseTaken || b.phases[1].Phase != PhaseInstalling || len(b.phases) != 2 {
		t.Fatalf("%+v %+v %v", end, b.phases, err)
	}
	for i, q := range []Tried{{Loads: LoadsAll}, {Loads: LoadsSome, Cause: "ModuleNotFoundError: No module named pydantic"}, {Loads: LoadsNone, Cause: "KeyError: \"SECRET_KEY\""},
		{Loads: LoadsNone, Cause: "no tests collected in 0.1s"}, {Loads: LoadsNone, Missing: "neither-does-this"}, {Loads: LoadsNone, Cause: "Error: ***"}, {Loads: LoadsNone, Missing: "not-there", Cause: "it does not have not-there"}} {
		if x := end.Tried[i]; x.Loads != q.Loads || x.Missing != q.Missing || q.Cause != "" && x.Cause != q.Cause || x.Runner == "" || strings.Contains(string(x.Output), "only-for") {
			t.Errorf("%s: %+v %s", x.Runner, x, x.Output)
		}
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("TRUN_HOME"), "work/mac-1a/ran")); err == nil {
		t.Error("the command ran")
	}
	writes(t, b.o.Root, map[string]string{"p.lock": "2", "i.sh": "#!/bin/sh\necho $API_TOKEN; exit 3\n"})
	if end, _, _ := b.runs("true"); end.Stage != StageDeps || end.Code != 3 || end.Recipe != "r1" || string(end.Output) != "***\n" || len(end.Tried) > 0 {
		t.Errorf("%+v %s", end, end.Output)
	}
}

// R-18: from a declared output the dependencies installed there do not come back; those the
// build itself has put do.
func TestDependenciesInAnOutput(t *testing.T) {
	b := newOne(t, map[string]string{".gitignore": "node_modules\nlib\n", "p.lock": "1", "functions/index.ts": "x", "functions/node_modules/native/a.node": "from here",
		"i.sh": "#!/bin/sh\nmkdir -p functions/node_modules/native; printf '\\177ELFthere' > functions/node_modules/native/a.node\n",
		"x.sh": "#!/bin/sh\nmkdir -p functions/lib/node_modules/y; echo js > functions/lib/i.js; echo y > functions/lib/node_modules/y/y.js\n"})
	b.o.ComesBack = []string{"functions"}
	b.o.Deps = []recipe.Step{{Dir: ".", Lockfiles: []string{"p.lock"}, Install: []string{"./i.sh"}}}
	end, collected, err := b.runs("./x.sh")
	if err != nil || end.Code != 0 || collected.Put() != nil {
		t.Fatalf("%+v %v %+v", end, err, collected)
	}
	for n, q := range map[string]string{"node_modules/native/a.node": "from here", "lib/i.js": "js\n", "lib/node_modules/y/y.js": "y\n"} {
		if x, _ := os.ReadFile(filepath.Join(b.o.Root, "functions", n)); string(x) != q {
			t.Errorf("%s: %q", n, x)
		}
	}
}

// `next build` does not touch what belongs to the development server, and a repository is never
// replaced.
func TestWhatIsNotReplaced(t *testing.T) {
	b := newOne(t, map[string]string{".gitignore": ".next\ndist\n", ".next/dev/lock": "running", ".next/old": "v", ".next/lock": "mine", "dist/old": "v",
		"x.sh": "#!/bin/sh\nmkdir -p .next/dev dist; echo b > .next/BUILD_ID; echo l > .next/lock; echo d > .next/dev/lock; echo n > dist/new\n"})
	b.o.ComesBack, b.o.WholeOnes = []string{".next"}, true
	_, collected, err := b.runs("./x.sh")
	if err != nil || collected.Put() != nil {
		t.Fatalf("%v %+v", err, collected)
	}
	for n, q := range map[string]string{"dev/lock": "running", "lock": "mine", "BUILD_ID": "b\n", "old": ""} {
		if x, _ := os.ReadFile(filepath.Join(b.o.Root, ".next", n)); string(x) != q {
			t.Errorf(".next/%s: %q", n, x)
		}
	}
	b.o.ComesBack = []string{"dist"}
	_, collected, _ = b.runs("./x.sh")
	writes(t, b.o.Root, map[string]string{"dist/.git/HEAD": "ref: x"})
	if collected.Put() == nil {
		t.Error("it replaced a repository")
	}
	if x, _ := os.ReadFile(filepath.Join(b.o.Root, "dist/.git/HEAD")); string(x) != "ref: x" {
		t.Errorf("the repository: %q", x)
	}
}

// Thousands of outputs from one pattern: they come back, and it does not look as if the
// connection had been cut.
func TestManyOutputs(t *testing.T) {
	b := newOne(t, map[string]string{"x.sh": "#!/bin/sh\nmkdir -p data; cd data; i=0; while [ $i -lt 6000 ]; do : > " + strings.Repeat("n", 200) + "$i.json; i=$((i+1)); done\n"})
	b.o.ComesBack = []string{"data/*.json"}
	end, collected, err := b.runs("./x.sh")
	if err != nil || end.Code != 0 || collected.Error != nil || len(collected.Roots) != 6000 {
		t.Fatalf("%+v %v %v %d", end, err, collected.Error, len(collected.Roots))
	}
}
