package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// The tests and the checks of Go (docs/specs/0014), with a made-up go.

// CA-1 of 0014: they get in nobody's way, unless they use a database or trun does not know what they leave.
func TestGoAtOnce(t *testing.T) {
	t.Parallel()
	e, q := overlapping(t), t.TempDir()
	e.program("go", `exec sh ./go.sh "$@"`)
	e.clones(map[string]string{"go.mod": "module shop\n", "go.sh": "echo \"does $*\"; " + stays(q), "node.sh": stays(q)}, "one", "two")
	for _, c := range []together{
		{what: "two worktrees", jobs: [][]string{{"one", "--cores", "2", "go", "test", "./..."}, {"two", "--cores", "2", "go", "test", "./..."}}, in: 2},
		{what: "the same folder", jobs: [][]string{{"one", "--cores", "2", "go", "test", "./api"}, {"one", "--cores", "2", "go", "vet", "./..."}, {"one", "--cores", "2", "go", "test", "./web"}}, in: 3},
		{what: "with a database", jobs: [][]string{{"one", "node", "x.js"}, {"two", "--cores", "2", "DATABASE_URL=postgres://x", "go", "test", "./..."}}, in: 1, reason: "both use what is common in shop"},
		{what: "one that leaves a file", jobs: [][]string{{"one", "node", "x.js"}, {"two", "--cores", "2", "go", "test", "-c", "./api"}}, in: 1, reason: "both use what is common in shop"},
	} {
		c.check(e, q)
	}
	e.launches("one", "go", "test", "-p", "8", "./...").es(t, "as it was written", 0, "does test -p 8 ./...")
}

// CA-10 of 0014: go would give back the result it keeps, and nothing would have been checked.
func TestGoRepeatedAlone(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ flags, first, second string }{{"GOFLAGS=", "[]", "[-count=1]"}, {"GOFLAGS=-race", "[-race]", "[-count=1 -race]"}} {
		t.Run(c.first, func(t *testing.T) { // each with its own: the two that clash no longer overlap
			t.Parallel()
			e, q := overlapping(t), t.TempDir()
			e.program("go", `exec sh ./go.sh "$@"`)
			e.clones(map[string]string{"go.mod": "module shop\n", "vitest.sh": holding(q),
				"go.sh": "echo \"[$GOFLAGS]\" >> " + q + "/flags\n[ -e " + q + "/go ] || echo 'listen tcp :3000: bind: address already in use'\necho 'ok  	shop	0.01s'\n"}, "one", "two")
			e.around(q, "one", func() {
				l := e.starts(e.en("two", "--cores", "1", c.flags, "go", "test", "./..."))
				e.repeats("it waits to be repeated alone")
				e.write(q+"/go", "")
				l.ends(t).es(t, "repeated alone", 0, "repeated alone", "!address already in use")
			})
			if s := reads(q + "/flags"); s != c.first+"\n"+c.second+"\n" {
				t.Errorf("the two runs had %q", s)
			}
		})
	}
}

// CA-3 to CA-5 and CA-8 to CA-12 of 0014.
func TestRemoteGo(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	b := c.eq["b"]
	a.trun("config", "set", "cleanup.log_ttl_days", "15") // it reads its environment again
	script := "echo \"runs on $MACHINE: $* [$GOFLAGS] [$GOWORK] [$CGO_ENABLED]\"\n[ $MACHINE = a ] || [ ! -e there-it-fails ] || { echo '--- FAIL: TestX'; exit 1; }\n[ \"$3\" != api ] || echo mode: set > api/cover.out\n"
	files := map[string]string{"go.mod": "module shop\n", "api/x.go": "package api\n", ".gitignore": "go.work\ncover.out\n"}
	d := a.project("shop", files)
	a.program("go", script)
	a.launches("shop", "--dry-run", "go", "test", "./...").es(t, "b has no go", 0, "b: it does not have go")
	for _, f := range []string{".profile", ".zshrc"} { // the settings of b do not count
		e := filepath.Join(b.ts, "home", f)
		b.write(e, reads(e)+"export GOFLAGS=-run=Nothing GOWORK=off\n")
	}
	b.program("go", script)
	a.has(b, "go")
	a.has(a, "go")

	a.launches("shop", "go", "test", "./...").es(t, "a test", 0, "runs on b: test ./... [ ] [auto] []")
	a.launches("shop", "go", "vet", "./...").es(t, "a check", 0, "runs on b: vet ./... [ ] [auto] []")
	a.launches("shop", "go", "test", "-C", "api", "-coverprofile=cover.out").es(t, "with -C", 0, "runs on b")
	if s := reads(filepath.Join(d, "api/cover.out")); s != "mode: set\n" {
		t.Errorf("the coverage came back as %q", s)
	}
	a.launches("shop", "go", "test", "-c", "./api").es(t, "it leaves a program", 0, "runs on a", "does not know which files it leaves")
	a.launches("shop", "--dry-run", "go", "test", "-bench=.", "./api").es(t, "it measures", 0, "it measures how long this machine takes")
	a.launches("shop", "UPDATE_SNAPS=true", "go", "test", "./...").es(t, "it rewrites", 0, "runs on a")
	a.write(filepath.Join(d, ".trun.toml"), "[profile.test]\noutputs = [\"api.test\"]\n[copy]\nvariables = [\"GOFLAGS\"]\n")
	a.launches("shop", "go", "test", "-c", "./api").es(t, "it says what it leaves", 0, "runs on b: test -c ./api")
	x := a.en("shop", "go", "test", "./...")
	x.Env = append(x.Env, "GOFLAGS=-tags=integration")
	runCmd(x).es(t, "options that travel", 0, "runs on b: test ./... [-tags=integration] [auto]")
	a.write(filepath.Join(d, "there-it-fails"), "")
	a.launches("shop", "go", "test", "-c", "./web").es(t, "what trun does not know is not launched twice", 1, "runs on b", "!runs on a")
	for _, f := range []string{".trun.toml", "there-it-fails"} {
		if err := os.Remove(filepath.Join(d, f)); err != nil {
			t.Fatal(err)
		}
	}
	a.launches("shop", "GOFLAGS=-race", "go", "test", "./...").es(t, "options in the command", 0, "runs on b: test ./... [-race] [auto]")
	x = a.en("shop", "go", "test", "./...")
	x.Env = append(x.Env, "GOFLAGS=-tags=integration")
	runCmd(x).es(t, "options of this machine", 0, "runs on a", "it uses the GOFLAGS of this machine: -tags=integration")

	y := a.en("shop", "--host", "b", "go", "test", "./...")
	y.Env = append(y.Env, "GOFLAGS=-tags=integration")
	runCmd(y).es(t, "the same, with --host", 0, "runs on b: test ./... [ ] [auto]", "It uses the GOFLAGS of this machine: -tags=integration, and there it runs without it")
	a.launches("shop", "--host", "b", "go", "test", "-bench=.", "./api").es(t, "it measures there, by hand", 0, "runs on b: test -bench=. ./api")

	// Its files: b is like a, so it goes; and with C it must not leave them out in silence.
	a.write(filepath.Join(d, "api/x_"+runtime.GOOS+"_test.go"), "//go:build cgo\n\npackage api\n")
	a.launches("shop", "go", "test", "./...").es(t, "with C", 0, "runs on b: test ./... [ ] [auto] [1]")
	a.launches("shop", "CGO_ENABLED=0", "go", "test", "./...").es(t, "without C", 0, "runs on b: test ./... [ ] [auto] [0]")

	// What fails there is repeated here, and not with the result that go keeps.
	a.write(filepath.Join(d, "there-it-fails"), "")
	a.launches("shop", "go", "test", "./web").es(t, "it fails there", 0, "runs on a: test ./web [-count=1] []")
	if err := os.Remove(filepath.Join(d, "there-it-fails")); err != nil {
		t.Fatal(err)
	}
	a.trun("machines", "retry")

	a.write(filepath.Join(d, "go.work"), "use .\n")
	a.launches("shop", "go", "test", "./...").es(t, "git ignores its go.work", 0, "runs on a", "its module needs go.work, which git ignores")
	x = a.en("shop", "go", "test", "./...")
	x.Env = append(x.Env, "GOWORK=off")
	runCmd(x).es(t, "a go.work this machine leaves out", 0, "runs on a", "it uses the GOWORK of this machine: off")
	a.launches("shop", "GOWORK=off", "go", "test", "./...").es(t, "without it", 0, "runs on b: test ./... [ ] [off]")
	if err := os.Remove(filepath.Join(d, "go.work")); err != nil {
		t.Fatal(err)
	}
	a.write(filepath.Join(d, "go.mod"), "module shop\nreplace example.com/x => ../other\n")
	a.launches("shop", "go", "test", "./...").es(t, "a folder out of the project", 0, "runs on a", "its go.mod uses a folder out of the project: ../other")
	a.write(filepath.Join(d, "go.mod"), "module shop\nreplace example.com/x => ./own\n")
	a.write(filepath.Join(d, "own/go.mod"), "module own\n")
	a.write(filepath.Join(d, ".gitignore"), "own\n")
	a.launches("shop", "go", "test", "./...").es(t, "a folder that git ignores", 0, "runs on a", "its module needs own, which git ignores")
	a.write(filepath.Join(d, "go.mod"), "module shop\nreplace example.com/x => ../other\n")
	a.launches("shop", "--host", "b", "go", "test", "./...").es(t, "the same, with --host", 2, "it cannot go to another machine", "!runs on")
}
