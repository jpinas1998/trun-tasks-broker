package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// What is installed on a machine is reused by the other copies of the project
// (docs/specs/0008-shared-dependencies.md). npm is a false one that notes down where it runs, and its
// vitest says with which lockfile it was installed.

const falseNpm = `[ "$1" = --version ] && { echo 11.0.0; exit; }
[ "$1" = ci ] || exit 1
echo "$(basename "$PWD") NODE_ENV=$NODE_ENV TOKEN=$TOKEN" >> Q/npm
while [ -f Q/hold ] && [ ! -f Q/go ]; do sleep 0.05; done
[ -f Q/fails ] && exit 1
mkdir -p node_modules/.bin node_modules/big
head -c 400000 /dev/zero > node_modules/big/data
cat package-lock.json > node_modules/big/version
printf '#!/bin/sh\necho "vitest on $MACHINE with $(cat node_modules/big/version)"; cat generated/client.ts 2>/dev/null; cat src.ts; [ ! -f test.sh ] || sh ./test.sh; echo " Tests  1 passed (1)"\n' > node_modules/.bin/vitest
chmod +x node_modules/.bin/vitest
grep -q 'prisma generate' package.json && exec prisma generate
exit 0`

const falsePrisma = `echo "$(basename "$PWD")" >> Q/prisma; mkdir -p generated; cat schema.prisma > generated/client.ts`

type sharedBench struct {
	*pc
	b *pc
	q string // where the installers note down
}

func sharedOnB(t *testing.T) *sharedBench {
	t.Helper()
	t.Parallel()
	c, a := sharing(t, "a", "b")
	s := &sharedBench{a, c.eq["b"], t.TempDir()}
	for _, e := range c.eq {
		e.program("npm", strings.ReplaceAll(falseNpm, "Q/", s.q+"/"))
		e.program("prisma", strings.ReplaceAll(falsePrisma, "Q/", s.q+"/"))
	}
	a.program("vitest", "echo \"vitest on a\"; cat src.ts; echo ' Tests  1 passed (1)'") // what is installed here
	for i, e := range []*pc{a, s.b} {
		e.trun("config", "set", "cleanup.log_ttl_days", []string{"16", "17"}[i]) // on changing, it looks again at what it has
	}
	a.until("b has npm", 10*time.Second, func() bool {
		return slices.ContainsFunc(a.relaunched("b").Capabilities, func(x string) bool { return strings.HasPrefix(x, "npm") })
	})
	return s
}

func web(more map[string]string) map[string]string {
	r := map[string]string{"package.json": `{"scripts":{"test":"vitest"}}`, "package-lock.json": "lock-1", ".gitignore": "node_modules\ngenerated\n", "src.ts": "main\n"}
	for n, c := range more {
		r[n] = c
	}
	return r
}

// worktree of a project, with these files changed.
func (s *sharedBench) worktree(of, name string, files map[string]string) {
	s.t.Helper()
	s.git(filepath.Join(s.dir, of), "worktree", "add", "-q", "../"+name)
	for n, c := range files {
		s.write(filepath.Join(s.dir, name, n), c)
	}
}

// installs are the ones that have run on b since the last time; those of a do not go through npm.
func (s *sharedBench) installs() []string {
	f := filepath.Join(s.q, "npm")
	r := strings.Split(strings.TrimSpace(reads(f)), "\n")
	_ = os.Remove(f)
	return slices.DeleteFunc(r, func(x string) bool { return x == "" })
}

func (s *sharedBench) prepared(dir string) {
	s.t.Helper()
	if r := s.inside(dir, "recipe", "prepare"); r.code != 0 {
		s.t.Fatalf("%+v", r)
	}
}

// cleaned is b after a person has deleted there everything that is installed (CA-18).
func (s *sharedBench) cleaned() {
	s.t.Helper()
	at := time.Now().Add(-48 * time.Hour)
	for _, p := range []string{"work/*/*", "store/*/card.json"} {
		fs, _ := filepath.Glob(filepath.Join(s.b.home, p))
		for _, f := range fs {
			if err := os.Chtimes(f, at, at); err != nil {
				s.t.Fatal(err)
			}
		}
	}
	s.b.trun("config", "set", "cleanup.deps_max_gb", "0.0001")
	if code, x := s.b.terminal("prune").waits("Keep to that maximum", "y\n").end(); code != 0 || !strings.Contains(x, "It would delete the dependencies of 3 copies") {
		s.t.Errorf("%d %s", code, x)
	}
	if es, _ := filepath.Glob(filepath.Join(s.b.home, "store", "*", "card.json")); len(es) > 0 {
		s.t.Errorf("they are still there: %q", es)
	}
	s.b.trun("config", "set", "cleanup.deps_max_gb", "10")
}

// CA-1, CA-2, CA-8, CA-9 and CA-19: the other worktrees do not install; with another lockfile there is
// another environment, and another project has its own.
func TestSharedByWorktrees(t *testing.T) {
	s := sharedOnB(t)
	s.project("web", web(nil))
	s.launches("web", "vitest").es(t, "while it is prepared", 0, "vitest on a")
	s.prepared("web")
	s.launches("web", "NODE_ENV=production", "vitest").es(t, "the first one", 0, "vitest on b with lock-1", "main")
	if n := s.installs(); len(n) != 1 || !strings.Contains(n[0], "NODE_ENV= TOKEN=") {
		t.Errorf("%q", n)
	}
	s.worktree("web", "web-2", map[string]string{"src.ts": "two\n"})
	s.launches("web-2", "vitest").es(t, "the second one", 0, "vitest on b with lock-1", "two", "reusing dependencies, on b", "!installing")
	s.launches("web-2", "vitest").es(t, "and again", 0, "vitest on b with lock-1", "!reusing")
	if n := s.installs(); len(n) != 0 {
		t.Errorf("it installed: %q", n)
	}
	s.inside("web-2", "recipe").es(t, "what it says", 0, "On b, shared by 2 copies.")
	s.b.trun("prune", "--dry-run").es(t, "nothing is left over", 0, "nothing to delete")

	s.worktree("web", "web-3", map[string]string{"package-lock.json": "lock-3"})
	s.prepared("web-3")
	s.launches("web-3", "vitest").es(t, "with another lockfile", 0, "vitest on b with lock-3")
	s.launches("web", "vitest").es(t, "the first one has its own", 0, "vitest on b with lock-1")
	if n := s.installs(); len(n) != 1 {
		t.Errorf("%q", n)
	}

	s.cleaned()
	s.launches("web", "vitest").es(t, "after a clean-up", 0, "vitest on b with lock-1", "installing the dependencies on b")
	s.launches("web-2", "vitest").es(t, "and the others", 0, "vitest on b with lock-1", "reusing dependencies, on b", "!installing")
	if n := s.installs(); len(n) != 1 {
		t.Errorf("%q", n)
	}

	s.project("other", web(nil))
	s.prepared("other")
	s.launches("other", "vitest").es(t, "another project", 0, "vitest on b with lock-1")
	if n := s.installs(); len(n) != 1 {
		t.Errorf("%q", n)
	}

	// A variable only reaches the installation if the project names it, and it makes it another one.
	toml := "[dependencies]\nvariables = [\"TOKEN\"]\n"
	s.worktree("web", "web-4", map[string]string{".trun.toml": toml})
	s.launches("web-4", "TOKEN=registry-token-1234", "vitest").es(t, "with its token", 0, "vitest on b", "!registry-token-1234")
	if n := s.installs(); len(n) != 1 || !strings.HasSuffix(n[0], "TOKEN=registry-token-1234") {
		t.Errorf("%q", n)
	}
	s.write(filepath.Join(s.dir, "web-4", ".trun.toml"), "[dependencies]\nshare = false\n")
	s.launches("web-4", "vitest").es(t, "without sharing", 0, "vitest on b")
	s.inside("web-4", "recipe").es(t, "why not", 0, "Each copy installs its own: the project says so, with `share = false`.")
}

// CA-3 and CA-7: each worktree has the code of its own schema, and what a script of the project
// compiles is not shared unless it says so.
func TestSharedWithItsOwnCode(t *testing.T) {
	s := sharedOnB(t)
	s.project("app", web(map[string]string{"package.json": `{"scripts":{"test":"vitest","postinstall":"prisma generate"}}`, "schema.prisma": "schema-1\n"}))
	s.prepared("app")
	s.launches("app", "vitest").es(t, "the first one", 0, "on b with lock-1", "schema-1")
	s.worktree("app", "app-2", map[string]string{"schema.prisma": "schema-2\n"})
	for range 2 {
		s.launches("app-2", "vitest").es(t, "with another schema", 0, "on b with lock-1", "schema-2", "!schema-1", "!installing")
	}
	if n, p := s.installs(), strings.Fields(reads(filepath.Join(s.q, "prisma"))); len(n) != 1 || len(p) != 2 {
		t.Errorf("%q %q", n, p)
	}

	s.project("own", web(map[string]string{"package.json": `{"scripts":{"test":"vitest","prepare":"node scripts/x.js"}}`}))
	s.prepared("own")
	s.launches("own", "vitest").es(t, "with a script of its own", 0, "on b")
	s.worktree("own", "own-2", nil)
	s.launches("own-2", "vitest").es(t, "it installs", 0, "on b", "installing the dependencies on b", "!reusing")
	s.inside("own-2", "recipe").es(t, "why", 0, "package.json runs a script of its own when it is installed (prepare: node scripts/x.js)", "[dependencies]", "share = true")
}

// live is a job in the background that is read while it runs.
type live struct {
	cmd  *exec.Cmd
	file string
	done chan struct{}
}

func (s *sharedBench) follows(name string, args ...string) *live {
	s.t.Helper()
	l := &live{s.en(name, args...), filepath.Join(s.t.TempDir(), "out"), make(chan struct{})}
	f, err := os.Create(l.file)
	if err != nil {
		s.t.Fatal(err)
	}
	l.cmd.Stdout, l.cmd.Stderr = f, f
	if err := l.cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	go func() { defer close(l.done); _ = l.cmd.Wait(); f.Close() }()
	return l
}

func (l *live) said() string { return reads(l.file) }

func (l *live) ends(t *testing.T) output {
	t.Helper()
	select {
	case <-l.done:
	case <-time.After(60 * time.Second):
		t.Fatalf("it does not end: %s", l.said())
	}
	return output{out: l.said(), code: l.cmd.ProcessState.ExitCode()}
}

// CA-10: of several that need the same thing at once, one installs and the others wait.
func TestSharedAtOnce(t *testing.T) {
	s := sharedOnB(t)
	s.project("web", web(nil))
	s.prepared("web")
	names := []string{"web-1", "web-2", "web-3"}
	for _, n := range names {
		s.worktree("web", n, nil)
	}
	again := func() {
		s.installs()
		for _, d := range []string{"work", "mirrors", "store"} {
			if err := os.RemoveAll(filepath.Join(s.b.home, d)); err != nil {
				t.Fatal(err)
			}
		}
		_ = os.Remove(filepath.Join(s.q, "go"))
		s.write(filepath.Join(s.q, "hold"), "")
	}
	atOnce := func() (ls []*live) {
		for _, n := range names {
			ls = append(ls, s.follows(n, "--cores", "1", "vitest"))
		}
		s.until("one installs", 10*time.Second, func() bool { return reads(filepath.Join(s.q, "npm")) != "" })
		s.until("the others wait", 10*time.Second, func() bool {
			n := 0
			for _, l := range ls {
				if strings.Contains(l.said(), "waiting for another job to install the same dependencies, on b") {
					n++
				}
			}
			return n == 2
		})
		return ls
	}
	again()
	ls := atOnce()
	s.write(filepath.Join(s.q, "go"), "")
	for _, l := range ls {
		l.ends(t).es(t, "at once", 0, "vitest on b with lock-1")
	}
	if n := s.installs(); len(n) != 1 {
		t.Errorf("%q", n)
	}

	// The one that installs is cancelled: another takes over, only one.
	again()
	ls = atOnce()
	i := slices.IndexFunc(ls, func(l *live) bool { return !strings.Contains(l.said(), "waiting for another job") })
	_ = ls[i].cmd.Process.Signal(os.Interrupt)
	ls[i].ends(t)
	s.until("another one takes over", 15*time.Second, func() bool { return len(strings.Fields(reads(filepath.Join(s.q, "npm")))) == 6 })
	s.write(filepath.Join(s.q, "go"), "")
	for j, l := range ls {
		if j != i {
			l.ends(t).es(t, "after the cancelled one", 0, "vitest on b with lock-1")
		}
	}
	if n := s.installs(); len(n) != 2 {
		t.Errorf("%q", n)
	}
}
