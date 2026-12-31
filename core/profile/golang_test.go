package profile

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"trun/core/config"
	"trun/core/shell"
)

func words(s string) []string { return shell.Segments(s)[0].Words }

// 0014, R-1 to R-6: what each command of Go is, what it uses and whether it leaves.
func TestGoCommands(t *testing.T) {
	const test, check, script = "test", "check", "script"
	for _, c := range []struct {
		cmd, is string
		stays   string
		back    string
	}{
		{cmd: "go test ./...", is: test},
		{cmd: "go test", is: test},
		{cmd: "env X=1 go test -race -run 'TestA|TestB' ./api", is: test},
		{cmd: "timeout 60 go test -count=1 ./api", is: test},
		{cmd: "go -C api test ./...", is: test},
		{cmd: "go test -C api ./...", is: test},
		{cmd: "sh -c 'cd api && go test ./...'", is: test},
		{cmd: "go test ./api -args -c -o x", is: test},
		{cmd: "go test -c=false ./api", is: test},
		{cmd: "go test -mod=vendor ./api", is: test},
		{cmd: "go test -coverprofile=cover.out ./api", is: test, back: "cover.out"},
		{cmd: "go test --coverprofile cover.out ./api", is: test, back: "cover.out"},
		{cmd: "go -C api test -coverprofile=cover.out", is: test, back: "api/cover.out"},
		{cmd: "go vet ./...", is: check},
		{cmd: "go vet -c=2 ./...", is: check},

		{cmd: "go test -c ./api", is: script, stays: "trun does not know"},
		{cmd: "go test -fuzz=FuzzX ./api", is: script, stays: "trun does not know"},
		{cmd: "go test --cpuprofile cpu.out ./api", is: script, stays: "trun does not know"},
		{cmd: "go test -test.memprofile=m.out ./api", is: script, stays: "trun does not know"},
		{cmd: "go test -exec ./run.sh ./api", is: script, stays: "trun does not know"},
		{cmd: "go test -mod=mod ./...", is: script, stays: "trun does not know"},
		{cmd: "go test -mod mod ./...", is: script, stays: "trun does not know"},
		{cmd: "go test ./api -args -test.cpuprofile=cpu.out", is: script, stays: "trun does not know"},
		{cmd: "sh -c 'GOFLAGS=-v go test ./...'", is: script, stays: "trun does not know"},
		{cmd: "sh -c 'export GOFLAGS=-v; go test ./...'", is: script, stays: "trun does not know"},
		{cmd: "go test -bench=. ./api", is: script, stays: "it measures how long this machine takes"},
		{cmd: "go test -bench . -benchmem ./api", is: script, stays: "it measures how long this machine takes"},
		{cmd: "go test ./api -args -test.gocoverdir=cov", is: script, stays: "trun does not know"},
		{cmd: "GOFLAGS=-bench=. go test ./api", is: script, stays: "it measures how long this machine takes"},
		{cmd: "GOFLAGS='\"-cpuprofile=a b\"' go test ./api", is: script, stays: "trun does not know"},
		{cmd: "go test ./api -args -test.bench=.", is: script, stays: "it measures how long this machine takes"},
		{cmd: "go test ./api -args -test.bench .", is: script, stays: "it measures how long this machine takes"},
		{cmd: "go test -run X -bench=^$ -benchtime=1x ./api", is: script, stays: "trun does not know"},
		{cmd: "sh -c 'export UPDATE_GOLDEN=1; go test ./...'", is: test, stays: "it rewrites files of the project (UPDATE_GOLDEN=1)"},
		{cmd: "go -C api test ../web", is: test},
		{cmd: "timeout 60 go test --C=api ../web", is: test},
		{cmd: "go -C api test ../../web", is: test, stays: "it names a path outside the project"},
		{cmd: "go vet -fix ./...", is: script, stays: "trun does not know"},
		{cmd: "go vet -vettool=bin/x ./...", is: script, stays: "trun does not know"},
		{cmd: "go vet -mod=mod ./...", is: script, stays: "trun does not know"},
		{cmd: "GOFLAGS=-mod=mod go vet ./...", is: script, stays: "trun does not know"},
		{cmd: "GOFLAGS='-race -coverprofile=x.out' go test ./...", is: script, stays: "trun does not know"},
		{cmd: "GOFLAGS=-race go test ./...", is: test},
		{cmd: "UPDATE_SNAPS=true go test ./api", is: test, stays: "it rewrites files of the project (UPDATE_SNAPS=true)"},
		{cmd: "UPDATE_SNAPS=false go test ./api", is: test},
		{cmd: "go test ./api -update", is: test, stays: "it rewrites files of the project (-update)"},
		{cmd: "go test ./api -args -update-golden", is: test, stays: "it rewrites files of the project (-update-golden)"},
		{cmd: "go test ./api -update=false", is: test},
		{cmd: "go -C ../other test ./...", is: test, stays: "it names a path outside the project"},
	} {
		d := homeWith(t, map[string]string{"go.mod": "module x\n", "api/x.go": "package api\n"})
		vars, argv := Assignments(words(c.cmd))
		u := Uses(argv, vars, nil, d, Declares{})
		is := script
		if u.Checks {
			is = check
		} else if u.Repeatable {
			is = test
		}
		if is != c.is {
			t.Errorf("%s counts as %s, and not as %s", c.cmd, is, c.is)
		}
		if len(u.Resources) > 0 || u.Unknown != (c.is == script) || u.Writes != strings.Contains(c.cmd, "vet -fix") { // 0016, R-1 and R-2
			t.Errorf("%s uses %v, needs its folder: %v, and is unknown: %v", c.cmd, u.Resources, u.Writes, u.Unknown)
		}
		kind, reason, back := decide(words(c.cmd), d)
		if heavy := Classify(Rules(config.Default(), nil), argv, d).Heavy; heavy != strings.Contains(c.cmd, "test") {
			t.Errorf("%s: heavy is %v", c.cmd, heavy)
		} else if heavy && kind != Test {
			t.Errorf("%s has the profile %s", c.cmd, kind)
		}
		if !strings.HasPrefix(reason, c.stays) || c.stays == "" && reason != "" {
			t.Errorf("%s stays because %q, and not because %q", c.cmd, reason, c.stays)
		}
		if c.back != "" && back != c.back {
			t.Errorf("from %s comes back %s", c.cmd, back)
		}
		cores := 4 // whatever it leaves (R-2)
		if strings.Contains(c.cmd, "go vet") {
			cores = 2
		}
		if n := Classify(Rules(config.Default(), nil), argv, d).Cores; n != cores {
			t.Errorf("%s asks for %d cores", c.cmd, n)
		}
		if c.is != script {
			if got := Classify(Rules(config.Default(), nil), argv, d).Adjust(argv, 1); !slices.Equal(got, argv) {
				t.Errorf("%s becomes %v", c.cmd, got)
			}
			if !slices.Contains(Tools(argv, d, d, nil), "go") {
				t.Errorf("%s does not ask for go", c.cmd)
			}
		}
	}
}

// 0014, R-1: a database makes it wait for the others, and the project says otherwise.
func TestGoWithDatabase(t *testing.T) {
	d := t.TempDir()
	a := words("go test ./...")
	if u := Uses(a, []string{"DATABASE_URL=postgres://x"}, nil, d, Declares{}); !slices.Equal(u.Resources, []string{Database}) {
		t.Errorf("with a database it uses %v", u.Resources)
	}
	for _, c := range []string{"go test ./...", "go build ./..."} {
		if u := Uses(words(c), nil, nil, d, Declares{Runners: map[string][]string{"go": {"db"}}}); !slices.Equal(u.Resources, []string{"db"}) {
			t.Errorf("%s: the project says db, and it uses %v", c, u.Resources)
		}
	}
}

// 0014, R-8.
func TestGoModule(t *testing.T) {
	system, processor, other := []string{runtime.GOOS}, []string{runtime.GOARCH}, "linux && amd64"
	if runtime.GOOS == "darwin" {
		system[0] = "macos"
	} else if other = "darwin && arm64"; runtime.GOARCH == "arm64" {
		other = "darwin && amd64"
	}
	for _, c := range []struct {
		what, cmd string
		lost      []string // the settings of this machine
		says      string
		files     map[string]string
		why       string // the start of the reason
		looks     []string
		needs     []string // what the machine has to be
		c         bool
	}{
		{what: "a module on its own", files: map[string]string{"go.mod": "module x\n\ngo 1.27\n"}},
		{what: "no module", files: map[string]string{"x.go": "package x\n"}},
		{what: "a folder out of the project", files: map[string]string{"go.mod": "module x\nreplace example.com/x => ../../other\n"}, why: "its go.mod uses a folder out of the project: ../../other"},
		{what: "the same, in a block", files: map[string]string{"go.mod": "module x\nreplace (\n\ta.b/c => a.b/d v1.2.0\n\texample.com/x v1.0.0 => \"../other\" // mine\n)\n"}, why: "its go.mod uses a folder out of the project: ../other"},
		{what: "a folder of the project", files: map[string]string{"go.mod": "module x\nreplace example.com/x => ./other\n", "other/go.mod": "module example.com/x\n"}, looks: []string{"other"}},
		{what: "another version", files: map[string]string{"go.mod": "module x\nreplace example.com/x => example.com/y v1.2.0\n"}},
		{what: "a comment", files: map[string]string{"go.mod": "module x\n// replace example.com/x => ../other\n"}},
		{what: "from a folder of the module", cmd: "go -C api test ./...", files: map[string]string{"go.mod": "module x\nreplace example.com/x => ../other\n", "api/x.go": "package api\n"}, why: "its go.mod uses"},
		{what: "a go.work", files: map[string]string{"go.mod": "module x\n", "go.work": "go 1.27\nuse .\n"}, looks: []string{"go.work"}},
		{what: "a go.work that uses something out", files: map[string]string{"go.mod": "module x\n", "go.work": "use (\n\t.\n\t../lib\n)\n"}, why: "its go.mod is out of the project"},
		{what: "a module of the go.work that uses something out", files: map[string]string{"go.mod": "module x\n", "go.work": "use (\n\t.\n\t./b\n)\n", "b/go.mod": "module b\nreplace c => ../../c\n"}, why: "its go.mod uses a folder out of the project: ../../c"},
		{what: "without the go.work", cmd: "GOWORK=off go test ./...", files: map[string]string{"go.mod": "module x\n", "go.work": "use ../lib\n"}},
		{what: "another go.work", cmd: "GOWORK=ci/go.work go test ./...", files: map[string]string{"go.mod": "module x\n", "ci/go.work": "use ..\n"}, looks: []string{"ci/go.work"}},
		{what: "a replace of the go.work", files: map[string]string{"go.mod": "module x\n", "go.work": "use .\nreplace c => ../c\n"}, why: "its go.work uses a folder out of the project: ../c"},
		{what: "a file only for this system", files: map[string]string{"go.mod": "module x\n", "api/a_" + runtime.GOOS + ".go": "package api\n"}, needs: system},
		{what: "the same, by its first line", files: map[string]string{"go.mod": "module x\n", "a.go": "//go:build " + runtime.GOOS + "\n\npackage x\n"}, needs: system},
		{what: "a file for both, and one for another", files: map[string]string{"go.mod": "module x\n", "a.go": "//go:build unix\n\npackage x\n", "a_windows.go": "package x\n"}},
		{what: "in another module, or in what go does not build", files: map[string]string{"go.mod": "module x\n", "b/go.mod": "module b\n", "b/a_" + runtime.GOOS + ".go": "package b\n", "testdata/a_" + runtime.GOOS + ".go": "package c\n"}},
		{what: "a test that asks for the system", files: map[string]string{"go.mod": "module x\n", "a_test.go": "package x\n\nvar mac = runtime.GOOS == \"darwin\"\n"}, needs: system},
		{what: "a file that is not a test asks", files: map[string]string{"go.mod": "module x\n", "a.go": "package x\n\nvar mac = runtime.GOOS == \"darwin\"\n"}},
		{what: "a file only for this processor", files: map[string]string{"go.mod": "module x\n", "a_" + runtime.GOARCH + "_test.go": "package x\n"}, needs: processor},
		{what: "a file for all but the other one", files: map[string]string{"go.mod": "module x\n", "a.go": "//go:build !(" + other + ")\n\npackage x\n"}, needs: system},
		{what: "a test that asks for the processor", files: map[string]string{"go.mod": "module x\n", "a_test.go": "package x\n\nvar arm = runtime.GOARCH == \"arm64\"\n"}, needs: processor},
		{what: "with a tag, and it is given", cmd: "go test -tags=a,b ./...", files: map[string]string{"go.mod": "module x\n", "a.go": "//go:build b && " + runtime.GOOS + "\n\npackage x\n"}, needs: system},
		{what: "with a tag, in its GOFLAGS", cmd: "GOFLAGS=-tags=b go test ./...", files: map[string]string{"go.mod": "module x\n", "a.go": "//go:build b && " + runtime.GOOS + "\n\npackage x\n"}, needs: system},
		{what: "with a tag, and it is not", files: map[string]string{"go.mod": "module x\n", "a.go": "//go:build b && " + runtime.GOOS + "\n\npackage x\n"}},
		{what: "a test that go builds with C", files: map[string]string{"go.mod": "module x\n", "a_test.go": "//go:build cgo\n\npackage x\n"}, c: true},
		{what: "a file that uses C", files: map[string]string{"go.mod": "module x\n", "a.go": "package x\n\nimport (\n\t\"C\"\n)\n"}, c: true},
		{what: "in a module of its go.work", files: map[string]string{"go.work": "use ./web\n", "web/go.mod": "module web\n", "web/a_" + runtime.GOOS + "_test.go": "package web\n"}, needs: system, looks: []string{"go.work", "web"}},
		{what: "in the folder of a replace", files: map[string]string{"go.mod": "module x\nreplace o => ./o\n", "o/go.mod": "module o\n", "o/a_" + runtime.GOOS + ".go": "package o\n"}, needs: system, looks: []string{"o"}},
		{what: "a folder that is not there", files: map[string]string{"go.mod": "module x\nreplace o => ./o\n", "go.work": "use (\n\t.\n\t./web\n)\n"}, looks: []string{"go.work", "web", "o"}},
		{what: "the tags of the command win", cmd: "GOFLAGS=-tags=a go test -tags=b ./...", files: map[string]string{"go.mod": "module x\n", "a.go": "//go:build b && " + runtime.GOOS + "\n\npackage x\n"}, needs: system},
		{what: "as it was written before go 1.17", files: map[string]string{"go.mod": "module x\n", "a.go": "// +build " + runtime.GOOS + "\n\npackage x\n"}, needs: system},
		{what: "what helps the tests asks", files: map[string]string{"go.mod": "module x\n", "u/u.go": "package u\n\nimport \"testing\"\n\nfunc OnlyMac(t *testing.T) { _ = runtime.GOOS }\n"}, needs: system},
		{what: "C, with a comment", files: map[string]string{"go.mod": "module x\n", "a.go": "package x\n\nimport \"C\" // for the driver\n"}, c: true},
		{what: "loose files next to a go.work", files: map[string]string{"go.work": "use ./web\n", "web/go.mod": "module web\n", "tools/a_" + runtime.GOOS + ".go": "package tools\n"}, looks: []string{"go.work", "web"}},
		{what: "with no module", files: map[string]string{"a_" + runtime.GOOS + ".go": "package x\n"}},
		{what: "a build", cmd: "go build ./...", files: map[string]string{"go.mod": "module x\n", "a_" + runtime.GOOS + ".go": "package x\n"}},
		{what: "GOWORK=auto", cmd: "GOWORK=auto go test ./...", files: map[string]string{"go.mod": "module x\n", "go.work": "use .\nreplace c => ../c\n"}, why: "its go.work uses a folder out of the project: ../c"},
		{what: "options of this machine", lost: []string{"GOFLAGS=-tags=integration"}, files: map[string]string{"go.mod": "module x\n"}, says: "it uses the GOFLAGS of this machine: -tags=integration"},
		{what: "no go.work, and nothing to leave out", lost: []string{"GOWORK=off"}, files: map[string]string{"go.mod": "module x\n"}},
		{what: "a go.work this machine leaves out", lost: []string{"GOWORK=off"}, files: map[string]string{"go.mod": "module x\n", "go.work": "use .\n"}, looks: []string{"go.work"}, says: "it uses the GOWORK of this machine: off"},
		{what: "not a command of Go", cmd: "make test", files: map[string]string{"go.mod": "module x\nreplace example.com/x => ../other\n"}},
	} {
		if c.cmd == "" {
			c.cmd = "go test ./..."
		}
		d := homeWith(t, c.files)
		vars, argv := Assignments(words(c.cmd))
		m := Module(argv, vars, c.lost, d, d)
		if m.Lost != c.says {
			t.Errorf("%s: it loses %q", c.what, m.Lost)
		}
		if !slices.Equal(m.Needs, c.needs) || m.C != c.c {
			t.Errorf("%s: it needs %v, and C: %v", c.what, m.Needs, m.C)
		}
		if !strings.HasPrefix(m.Why, c.why) || c.why == "" && m.Why != "" {
			t.Errorf("%s: %q, and not %q", c.what, m.Why, c.why)
		}
		var looks []string
		for _, f := range m.Files {
			r, _ := filepath.Rel(d, f)
			looks = append(looks, filepath.ToSlash(r))
		}
		if c.why == "" && !slices.Equal(looks, c.looks) {
			t.Errorf("%s: it needs %v, and not %v", c.what, looks, c.looks)
		}
	}
	up := homeWith(t, map[string]string{"go.work": "use ./app\n", "app/go.mod": "module app\n"})
	if m := Module(words("go test ./..."), nil, nil, filepath.Join(up, "app"), filepath.Join(up, "app")); !strings.HasPrefix(m.Why, "its go.work is out of the project") {
		t.Errorf("a go.work above the project: %q", m.Why)
	}
}

// 0014, R-9: the terminal holds over what `go env -w` keeps, and the command over the terminal.
func TestGoSettings(t *testing.T) {
	f := "GOENV=" + filepath.Join(homeWith(t, map[string]string{"env": "GOPROXY=direct\nGOFLAGS=-tags=a\n"}), "env")
	for _, c := range []struct{ env, vars, want []string }{
		{env: []string{f}, want: []string{"GOFLAGS=-tags=a"}},
		{env: []string{f, "GOFLAGS=-race", "GOWORK=off"}, want: []string{"GOFLAGS=-race", "GOWORK=off"}},
		{env: []string{f, "GOFLAGS=-race", "GOWORK=off"}, vars: []string{"GOFLAGS=-v", "GOWORK=auto"}},
		{env: []string{f, "GOFLAGS=-race"}, vars: []string{"GOFLAGS="}, want: []string{"GOFLAGS=-tags=a"}},
		{env: []string{f, "GOFLAGS= ", "GOWORK=auto"}},
		{env: []string{"GOENV=off"}},
	} {
		if r := GoSettings(c.env, c.vars); !slices.Equal(r, c.want) {
			t.Errorf("%v and %v give %v, and not %v", c.env, c.vars, r, c.want)
		}
	}
}

// 0014, R-8: a link to somewhere else would not be there.
func TestGoLinkedModule(t *testing.T) {
	d, other := homeWith(t, map[string]string{"go.mod": "module x\nreplace o => ./o\n"}), homeWith(t, map[string]string{"go.mod": "module o\n"})
	if err := os.Symlink(other, filepath.Join(d, "o")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(d, "link")); err != nil {
		t.Fatal(err)
	}
	if s := StaysHere(words("go -C link test"), nil, d, d); !strings.HasPrefix(s, "it names a path outside the project") {
		t.Errorf("in the link it stays because %q", s)
	}
	in := homeWith(t, map[string]string{"go.mod": "module x\nreplace o => ./link\n", "o/go.mod": "module o\n", "o/a_" + runtime.GOOS + ".go": "package o\n"})
	if err := os.Symlink("o", filepath.Join(in, "link")); err != nil {
		t.Fatal(err)
	}
	if m := Module(words("go test ./..."), nil, nil, in, in); m.Why != "" || len(m.Needs) != 1 {
		t.Errorf("a link inside the project: %+v", m)
	}
	if m := Module(words("go test ./..."), nil, nil, d, d); m.Why != "its go.mod uses a folder out of the project: ./o" {
		t.Errorf("%+v", m)
	}
}

// What is not finished, or is not a folder, does not break anything.
func TestGoOddCommands(t *testing.T) {
	d := t.TempDir()
	for _, c := range []string{"go", "go -C", "go test -C", "go -C=", "go --C api", "go -", "go test -args", "go test -", "GOFLAGS=' go test", "GOFLAGS=\"'\" go test ./..."} {
		vars, argv := Assignments(words(c))
		if len(argv) == 0 {
			continue
		}
		Classify(Rules(config.Default(), nil), argv, d)
		Uses(argv, vars, nil, d, Declares{})
		StaysHere(argv, vars, d, d)
		LeavesUnknown(argv, vars, d)
		GoMeasures(argv, vars, d)
		Reports(argv, d, d)
		GoVars(argv, vars, nil, d, true, true)
		Module(argv, vars, nil, d, d)
	}
}

// 0014, R-9 and R-11.
func TestGoVars(t *testing.T) {
	for _, c := range []struct {
		cmd            string
		here           []string
		repeated, away bool
		want           []string
	}{
		{cmd: "go test ./..."},
		{cmd: "go test ./...", away: true, want: []string{"GOFLAGS= ", "GOWORK=auto"}},
		{cmd: "sh -c 'cd api && go vet ./...'", away: true, want: []string{"GOFLAGS= ", "GOWORK=auto"}},
		{cmd: "GOFLAGS=-race GOWORK=off go test ./...", away: true, want: []string{"GOFLAGS=-race", "GOWORK=off"}},
		{cmd: "go test ./...", repeated: true, want: []string{"GOFLAGS=-count=1"}},
		{cmd: "go test ./...", here: []string{"GOFLAGS=-tags=a"}, repeated: true, want: []string{"GOFLAGS=-count=1 -tags=a"}},
		{cmd: "GOFLAGS=-race go test ./...", here: []string{"GOFLAGS=-tags=a"}, repeated: true, away: true, want: []string{"GOFLAGS=-count=1 -race", "GOWORK=auto"}},
		{cmd: `GOFLAGS='"-ldflags=-X m.v=a -s" -race' go test ./...`, repeated: true, want: []string{`GOFLAGS=-count=1 "-ldflags=-X m.v=a -s" -race`}},
		{cmd: "GOFLAGS= go test ./...", here: []string{"GOFLAGS=-tags=a"}, repeated: true, want: []string{"GOFLAGS=-count=1 -tags=a"}},
		{cmd: "pytest", repeated: true, away: true},
	} {
		vars, argv := Assignments(words(c.cmd))
		if r := GoVars(argv, vars, c.here, t.TempDir(), c.repeated, c.away); !slices.Equal(r, c.want) {
			t.Errorf("%s: %q, and not %q", c.cmd, r, c.want)
		}
	}
}
