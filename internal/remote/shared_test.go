package remote

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"trun/internal/config"
	"trun/internal/mirror"
	"trun/internal/process"
	"trun/internal/recipe"
	"trun/internal/store"
	"trun/internal/system"
)

// installer is a false npm: it notes down each time it runs and leaves a tool that says which
// lockfile it was installed with.
const installer = `#!/bin/sh
echo "npm $NODE_ENV $TOKEN" >> "$LOG"
[ -e fails ] && exit 1
[ -n "$SLOW" ] && sleep "$SLOW"
mkdir -p node_modules/.bin node_modules/a
echo "$(cat package-lock.json)" > node_modules/a/version
printf '#!/bin/sh\necho "with $(cat node_modules/a/version)"\n' > node_modules/.bin/vitest
chmod +x node_modules/.bin/vitest
if grep -q 'prisma generate' package.json; then node_modules/.bin/prisma generate || prisma generate || grep -q '|| true' package.json; fi
if grep -q tsc package.json; then mkdir -p packages/ui/dist; cat packages/ui/src.ts > packages/ui/dist/out.js; echo done > packages/ui/tsconfig.tsbuildinfo; fi
exit 0
`

// generator is a false Prisma: its code goes out of node_modules, where git ignores it.
const generator = `#!/bin/sh
echo prisma >> "$LOG"
grep -q broken schema.prisma && exit 1
mkdir -p src/generated && cat schema.prisma > src/generated/client.ts
`

type sharedBench struct {
	*bench
	log string
}

// sharing is a bench with a project of Node that is shared; each `Copy` is another worktree.
func sharing(t *testing.T, fs map[string]string) *sharedBench {
	if runtime.GOOS != "darwin" {
		t.Setenv(system.TestClone, "copy")
	}
	files := map[string]string{"package.json": "{}", "package-lock.json": "1", ".gitignore": "node_modules\nsrc/generated\ndist\n*.tsbuildinfo\n.venv\n", "src/a.ts": "a"}
	for n, c := range fs {
		files[n] = c
	}
	b := &sharedBench{newOne(t, files), filepath.Join(t.TempDir(), "log")}
	bin := t.TempDir()
	writes(t, bin, map[string]string{"npm": installer, "prisma": generator})
	b.ent = append(b.ent, "LOG="+b.log, "PATH="+bin+":/usr/bin:/bin")
	r := npm(".")
	r.Steps[0].Files = []string{"package.json"}
	b.o.Recipes, b.o.Project = []recipe.Recipe{r}, "web"
	return b
}

// in runs a command in the copy of a worktree with these files, and says how many times the
// installer and the generator have run for it.
func (b *sharedBench) in(tree string, fs map[string]string, argv ...string) (out string, ran []string) {
	b.Helper()
	writes(b.T, b.o.Root, fs)
	_ = os.Remove(b.log)
	b.o.Copy = tree
	end, _, err := b.runs(argv...)
	if err != nil || end.Stage != "" {
		b.Fatalf("%s: %+v %v: %s %s", tree, end, err, end.Output, b.bad.String())
	}
	l, _ := os.ReadFile(b.log)
	for _, x := range strings.Split(strings.TrimSpace(string(l)), "\n") {
		if x = strings.TrimSpace(x); x != "" {
			ran = append(ran, x)
		}
	}
	return strings.TrimSpace(b.stdout.String()), ran
}

func (b *sharedBench) expect(tree string, fs map[string]string, out string, ran ...string) {
	b.Helper()
	if o, r := b.in(tree, fs, "/bin/sh", "-c", "vitest; cat src/generated/client.ts 2>/dev/null; true"); o != out || !slices.Equal(r, ran) {
		b.Errorf("%s: %q with %q, and %q with %q were expected", tree, o, r, out, ran)
	}
}

func (b *sharedBench) said(what string) bool {
	return slices.ContainsFunc(b.phases, func(f Phase) bool { return f.TextLine == what })
}

func note(b *sharedBench, tree string) doneTask {
	b.Helper()
	_, _ = b.in(tree, nil, "/bin/echo")
	n := readNotes(target(tree))
	return n["node ."]
}

// CA-1 and CA-2: the second copy does not install, and another lockfile is another environment.
func TestSharedEnvironment(t *testing.T) {
	b := sharing(t, nil)
	b.expect("one", nil, "with 1", "npm")
	b.peer = "another machine"
	b.expect("sent from there", nil, "with 1")
	if _, err := os.Stat(config.Path("work", b.peer, "sent from there", "node_modules")); err != nil {
		t.Error(err)
	}
	b.peer = ""
	b.expect("two", nil, "with 1")
	if !b.said(saysReuses) {
		t.Errorf("%+v", b.phases)
	}
	b.expect("two", nil, "with 1") // and it is no longer even cloned
	if len(b.phases) != 1 {
		t.Errorf("%+v", b.phases)
	}
	b.expect("three", map[string]string{"package-lock.json": "2"}, "with 2", "npm")
	if es := store.List(); len(es) != 2 || es[0].Project != "web" {
		t.Errorf("%+v", es)
	}
	b.expect("one", nil, "with 2") // that branch changes its lockfile, too
	b.expect("two", map[string]string{"package-lock.json": "1"}, "with 1")

	// CA-9: another project with the same lockfile, or whoever sends it is of an earlier version.
	b.o.Project = "other"
	b.expect("of another", nil, "with 1", "npm")
	b.o.Project = ""
	b.expect("of an earlier one", nil, "with 1", "npm")
	if n := len(store.List()); n != 3 {
		t.Errorf("%d environments", n)
	}
}

// CA-18: what Yarn leaves outside node_modules, with no folder of dependencies, gets to the second copy too.
func TestSharedWithPnP(t *testing.T) {
	b := sharing(t, map[string]string{"yarn.lock": "1", ".yarnrc.yml": "nodeLinker: pnp\n", ".gitignore": ".pnp.*\n.yarn\n"})
	bin := t.TempDir()
	writes(t, bin, map[string]string{"yarn": "#!/bin/sh\necho yarn >> \"$LOG\"\nmkdir -p .yarn/cache && echo zip > .yarn/cache/a.zip && echo \"loads .yarn/cache/a.zip\" > .pnp.cjs\n"})
	b.ent = append(b.ent, "PATH="+bin+":/usr/bin:/bin")
	r := npm(".")
	r.Steps[0].ToolName, r.Steps[0].Install, r.Steps[0].Lockfiles, r.Steps[0].Files = "yarn", []string{"yarn", "install", "--immutable"}, []string{"yarn.lock"}, []string{"package.json"}
	b.o.Recipes = []recipe.Recipe{r}
	for _, x := range []struct {
		tree string
		ran  []string
	}{{"one", []string{"yarn"}}, {"two", nil}, {"two", nil}} {
		if out, ran := b.in(x.tree, nil, "/bin/sh", "-c", "cat .pnp.cjs .yarn/cache/a.zip"); out != "loads .yarn/cache/a.zip\nzip" || !slices.Equal(ran, x.ran) {
			t.Errorf("%s: %q with %q", x.tree, out, ran)
		}
	}
	b.expect("other", map[string]string{".yarnrc.yml": "nodeLinker: node-modules\n"}, "", "yarn") // it installs otherwise
}

// CA-3: each copy generates its own code from its Prisma files, over the same dependencies.
func TestSharedWithPrisma(t *testing.T) {
	b := sharing(t, map[string]string{"package.json": `{"scripts":{"postinstall":"prisma generate || true"}}`, "schema.prisma": "s1"})
	b.expect("one", nil, "with 1\ns1", "npm", "prisma", "prisma") // the second time, because its script hides whether it fails
	b.expect("two", map[string]string{"schema.prisma": "s2"}, "with 1\ns2", "prisma")
	b.expect("two", nil, "with 1\ns2")
	b.expect("one", map[string]string{"schema.prisma": "s1"}, "with 1\ns1")
	b.expect("three", nil, "with 1\ns1")
	b.expect("one", map[string]string{"schema.prisma": "s3"}, "with 1\ns3", "prisma") // only its schema changes
	b.expect("one", map[string]string{"package-lock.json": "2"}, "with 2\ns3", "npm", "prisma", "prisma")
	b.expect("two", map[string]string{"schema.prisma": "s2"}, "with 2\ns2", "prisma")
	b.o.FromScratch = true
	b.expect("two", nil, "with 2\ns2", "npm", "prisma", "prisma")
	b.o.FromScratch = false
	b.expect("four", nil, "with 2\ns2")
	if n := len(store.List()); n != 2 {
		t.Errorf("%d environments", n)
	}
	// If it cannot be generated, the copy installs its own, although the script hides it.
	b.expect("five", map[string]string{"schema.prisma": "broken"}, "with 2", "prisma", "npm", "prisma", "prisma")
	if x := note(b, "five"); x.Store != "" {
		t.Errorf("%+v", x)
	}

	// In a copy where git tracks what is generated, it installs its own too.
	writes(t, b.o.Root, map[string]string{".gitignore": "node_modules\n", "schema.prisma": "s2"})
	b.expect("six", map[string]string{"src/generated/client.ts": "s0"}, "with 2\ns2", "npm", "prisma", "prisma")
}

// path puts these programs before the others.
func (b *sharedBench) path(programs map[string]string) {
	bin := b.TempDir()
	writes(b.T, bin, programs)
	was, _ := strings.CutPrefix(b.ent[len(b.ent)-1], "PATH=")
	b.ent = append(b.ent, "PATH="+bin+":"+was)
}

func (b *sharedBench) reads(tree, what string, fs map[string]string) (out string, ran []string) {
	b.Helper()
	return b.in(tree, fs, "/bin/sh", "-c", "cat "+what+" 2>&1; true")
}

// R-9: with other Prisma files, only what Prisma generates is made again. What a package leaves outside
// node_modules, or Yarn, would not come back.
func TestOnlyWhatPrismaGenerates(t *testing.T) {
	schema := func(s string) string {
		return "generator a {\n  provider = \"prisma-client\"\n  output = \"./src/generated\"\n}\n// " + s
	}
	b := sharing(t, map[string]string{"package.json": `{"scripts":{"postinstall":"prisma generate"}}`, "schema.prisma": schema("s1"), "public/index.html": "x",
		".gitignore": "node_modules\nsrc/generated\npublic/worker.js\n.pnp.cjs\n"})
	b.path(map[string]string{"npm": strings.Replace(installer, "exit 0\n", "echo worker > public/worker.js; echo loads > .pnp.cjs\nexit 0\n", 1),
		"prisma": "#!/bin/sh\necho prisma >> \"$LOG\"\nmkdir -p src/generated; tail -1 schema.prisma > src/generated/client.ts; echo > \"src/generated/$(tail -1 schema.prisma | cut -c4-)\"\n"})
	const all = "public/worker.js .pnp.cjs src/generated/client.ts; ls src/generated"
	for _, x := range []struct {
		tree, schema string
		ran          []string
	}{{"one", "s1", []string{"npm", "prisma"}}, {"two", "s2", []string{"prisma"}}, {"one", "s3", []string{"prisma"}}, {"one", "s3", nil}} {
		if out, ran := b.reads(x.tree, all, map[string]string{"schema.prisma": schema(x.schema)}); out != "worker\nloads\n// "+x.schema+"client.ts\n"+x.schema || !slices.Equal(ran, x.ran) {
			t.Errorf("%s with %s: %q with %q", x.tree, x.schema, out, ran)
		}
	}
}

// R-8: what fails in a script that goes on all the same does not reach the others.
func TestHiddenFailure(t *testing.T) {
	for _, s := range []string{"prisma generate || true", "prisma generate && husky || true"} {
		t.Run(s, func(t *testing.T) { hiddenFailure(t, s) })
	}
}

func hiddenFailure(t *testing.T, script string) {
	b := sharing(t, map[string]string{"package.json": `{"scripts":{"postinstall":"` + script + `"}}`, "schema.prisma": "s1"})
	mark := filepath.Join(t.TempDir(), "mark")
	b.path(map[string]string{"prisma": strings.Replace(generator, "grep -q broken schema.prisma && exit 1", "[ -e '"+mark+"' ] && exit 1", 1)})
	writes(t, filepath.Dir(mark), map[string]string{"mark": ""})
	b.expect("one", nil, "with 1", "npm", "prisma", "prisma")
	if x := note(b, "one"); !strings.Contains(x.Why, "could not be generated") || len(store.List()) != 0 {
		t.Errorf("%+v", x)
	}
	if err := os.Remove(mark); err != nil {
		t.Fatal(err)
	}
	b.expect("two", nil, "with 1\ns1", "npm", "prisma", "prisma")
	b.expect("three", nil, "with 1\ns1")
}

// What is generated halfway over the dependencies of others does not stay without an owner.
func TestGeneratedHalfway(t *testing.T) {
	b := sharing(t, map[string]string{"package.json": `{"scripts":{"postinstall":"prisma generate"}}`, "schema.prisma": "s1", "r.txt": "1"})
	b.python("3.12")
	b.ent[len(b.ent)-1] += ":" + strings.TrimPrefix(b.ent[len(b.ent)-2], "PATH=")
	mark := filepath.Join(t.TempDir(), "mark")
	b.path(map[string]string{"prisma": generator + "[ -e " + mark + " ] && rm " + mark + " && exit 1\nexit 0\n"})
	b.o.Recipes = append(b.o.Recipes, pip(".", ".venv", "3.12", "r.txt"))
	b.in("one", nil, "/bin/echo")
	writes(t, filepath.Dir(mark), map[string]string{"mark": ""})
	if out, ran := b.reads("two", "src/generated/client.ts", map[string]string{"schema.prisma": "s2"}); out != "s2" || !slices.Equal(ran, []string{"prisma", "npm", "prisma"}) {
		t.Errorf("%q with %q", out, ran)
	}
	if out, _ := b.reads("two", "src/generated/client.ts", map[string]string{"r.txt": "2"}); out != "s2" {
		t.Errorf("installing for Python has taken it away: %q", out)
	}
}

// CA-5 and CA-6: `install` of the configuration may make a Python environment, and nothing says so.
func TestPythonOfTheConfiguration(t *testing.T) {
	yes := true
	b := sharing(t, map[string]string{"uv.lock": "1"})
	const makes = "#!/bin/sh\necho uv >> \"$LOG\"\nmkdir -p .venv/bin .venv/lib/python3.12/site-packages\nprintf \"#!/bin/sh\\necho $PWD/.venv\\n\" > .venv/bin/where; chmod +x .venv/bin/where\necho \"home = $PWD\" > .venv/pyvenv.cfg\n"
	b.path(map[string]string{"uv": makes, "python3": "#!/bin/sh\necho Python 3.12.1\n"})
	b.o.Share = &yes
	b.o.Recipes = []recipe.Recipe{{Dir: ".", From: "`install` in the configuration", Steps: []recipe.Step{{Dir: ".", Lockfiles: []string{"uv.lock"}, Install: []string{"/bin/sh", "-c", "uv sync --frozen"}}}}}
	for i, tree := range []string{"one", "two"} {
		if _, ran := b.in(tree, nil, "/bin/echo"); len(ran) != 1-i {
			t.Errorf("%s: %q", tree, ran)
		}
		for _, f := range []string{"bin/where", "pyvenv.cfg"} {
			if s, _ := os.ReadFile(filepath.Join(target(tree).Folder, ".venv", f)); !strings.Contains(string(s), target(tree).Folder) {
				t.Errorf("%s: %s", tree, s)
			}
		}
	}

	// Another Python, or another Node, installs its own (R-1).
	b.path(map[string]string{"python3": "#!/bin/sh\necho Python 3.13.1\n"})
	if _, ran := b.in("three", nil, "/bin/echo"); len(ran) != 1 {
		t.Error("with another Python")
	}
	b.path(map[string]string{"node": "#!/bin/sh\necho v99\n"})
	if _, ran := b.in("four", nil, "/bin/echo"); len(ran) != 1 {
		t.Error("with another Node")
	}

	// And one with something installed from the copy is not shared.
	b.path(map[string]string{"uv": makes + "echo \"$PWD/src\" > .venv/lib/python3.12/site-packages/mine.pth\n"})
	for _, tree := range []string{"five", "six"} {
		if _, ran := b.in(tree, map[string]string{"uv.lock": "2"}, "/bin/echo"); len(ran) != 1 {
			t.Errorf("%s: %q", tree, ran)
		}
	}
}

// R-6: git may track something inside the environment, and then it arrives in several pieces.
func TestSharedPythonInPieces(t *testing.T) {
	b := sharing(t, map[string]string{"r.txt": "1", ".gitignore": "venv/*\n!venv/.gitkeep\n", "venv/.gitkeep": ""})
	b.o.Recipes = []recipe.Recipe{pip(".", "venv", "3.12", "r.txt")}
	b.or.Include = []string{"venv/.gitkeep"}
	b.python("3.12")
	dir, _, _ := strings.Cut(b.ent[len(b.ent)-1], ":")
	made := strings.TrimPrefix(dir, "PATH=") + "/python3.12"
	was, _ := os.ReadFile(made)
	writes(t, filepath.Dir(made), map[string]string{"python3.12": string(was) + "printf \"#!/bin/sh\\necho $PWD/$3\\n\" > \"$3/bin/where\"; chmod +x \"$3/bin/where\"; echo \"home = $PWD\" >> \"$3/pyvenv.cfg\"\n"})
	for _, tree := range []string{"one", "two"} {
		_, _ = b.in(tree, nil, "/bin/echo")
		for _, f := range []string{"bin/where", "pyvenv.cfg"} {
			if s, _ := os.ReadFile(filepath.Join(target(tree).Folder, "venv", f)); !strings.Contains(string(s), target(tree).Folder) {
				t.Errorf("%s: %s", tree, s)
			}
		}
	}
	if !b.said(saysReuses) {
		t.Errorf("%+v", b.phases)
	}
}

// R-4: what an installation leaves in a folder with the name of a cache is of the installation.
func TestLeftInACache(t *testing.T) {
	yes := true
	b := sharing(t, map[string]string{"package.json": `{"scripts":{"prepare":"tsc -b"}}`, ".gitignore": "node_modules\ndist\n.cache\npublic/vendor\n", "public/index.html": "x"})
	b.path(map[string]string{"npm": "#!/bin/sh\necho npm >> \"$LOG\"\nmkdir -p node_modules .cache public/vendor; cat package-lock.json > public/vendor/v\n[ -e .cache/x.tsbuildinfo ] || { mkdir dist; echo c > dist/out.js; echo done > .cache/x.tsbuildinfo; }\n"})
	b.o.Share = &yes
	for _, x := range []struct {
		tree, lock string
		ran        int
	}{{"one", "1", 1}, {"one", "2", 1}, {"two", "2", 0}} {
		if out, ran := b.reads(x.tree, "public/vendor/v dist/out.js", map[string]string{"package-lock.json": x.lock}); out != x.lock+"c" || len(ran) != x.ran {
			t.Errorf("%s with %s: %q with %q", x.tree, x.lock, out, ran)
		}
	}

	// If it was there before, of a job, what is new is not known: that copy gives nothing.
	b.in("three", nil, "/bin/echo")
	if err := os.Remove(Notes(target("three"))); err != nil {
		t.Fatal(err)
	}
	b.in("three", map[string]string{"package-lock.json": "3"}, "/bin/echo")
	if x := note(b, "three"); !strings.Contains(x.Why, "public/vendor/") {
		t.Errorf("%+v", x)
	}
	if out, ran := b.reads("four", "public/vendor/v dist/out.js", nil); out != "3c" || len(ran) != 1 {
		t.Errorf("%q with %q", out, ran)
	}
}

// Several copies find the same broken one: the first that installs replaces it, and the others keep that.
func TestBrokenIsReplacedOnce(t *testing.T) {
	b := sharing(t, nil)
	b.expect("one", nil, "with 1", "npm")
	e := store.List()[0]
	give := func(store.Env) error { return errors.New("a file is missing") }
	x := &executor{o: Order{Copy: "two"}}
	if l, done, broken := x.turn(t.Context(), e.Key, false, give); l != nil || done || broken != e.ID {
		t.Errorf("%v %v %q", l, done, broken)
	}
	if _, _, broken := x.turn(t.Context(), e.Key, false, func(store.Env) error { return errGenerate }); broken != "" {
		t.Error("it is not the one in the store that fails")
	}
}

// CA-6 and CA-7: what a copy compiled with its code does not reach another.
func TestNotShared(t *testing.T) {
	yes, no := true, false
	b := sharing(t, map[string]string{"package.json": `{"scripts":{"prepare":"tsc -b"}}`, "packages/ui/src.ts": "one"})
	compiled := func(tree, code string) (string, []string) {
		return b.in(tree, map[string]string{"packages/ui/src.ts": code}, "/bin/cat", "packages/ui/dist/out.js")
	}
	if out, ran := compiled("one", "one"); out != "one" || len(ran) != 1 {
		t.Errorf("%q %q", out, ran)
	}
	if out, ran := compiled("two", "two"); out != "two" || len(ran) != 1 || len(store.List()) != 0 {
		t.Errorf("%q %q", out, ran)
	}
	if x := note(b, "two"); !strings.Contains(x.Why, "tsc -b") || x.Line != "share = true" {
		t.Errorf("%+v", x)
	}
	b.o.Share = &yes
	compiled("three", "three")
	if out, ran := compiled("four", "four"); out != "three" || len(ran) != 0 { // the project said it does not matter
		t.Errorf("%q %q", out, ran)
	}
	b.o.Share = &no
	if out, ran := compiled("five", "five"); out != "five" || len(ran) != 1 {
		t.Errorf("%q %q", out, ran)
	}
}

// A file of git that the installation changes would not reach the others: it is not kept.
func TestInstallationThatChangesTheCode(t *testing.T) {
	b := sharing(t, map[string]string{"node_modules.txt": "a"})
	bin := t.TempDir()
	writes(t, bin, map[string]string{"npm": "#!/bin/sh\necho npm >> \"$LOG\"; mkdir -p node_modules; echo b > node_modules.txt\n"})
	b.ent = append(b.ent, "PATH="+bin+":/usr/bin:/bin")
	b.in("one", nil, "/bin/echo")
	if _, ran := b.in("two", nil, "/bin/echo"); len(ran) != 1 || len(store.List()) != 0 {
		t.Errorf("%q", ran)
	}
	if x := note(b, "two"); !strings.Contains(x.Why, "node_modules.txt") {
		t.Errorf("%+v", x)
	}
	// It says nothing of the copies in which it is not in git: those share.
	if es, _ := filepath.Glob(filepath.Join(store.Dir(), "*.apart")); len(es) > 0 {
		t.Errorf("%q", es)
	}
}

// CA-8: what reaches the installation, and what makes it another one.
func TestWhatReachesTheInstallation(t *testing.T) {
	b := sharing(t, nil)
	b.o.Vars, b.o.Environ = []string{"NODE_ENV=production"}, []string{"TERM=dumb", "TOKEN=of the session"}
	b.expect("one", nil, "with 1", "npm")
	b.o.Vars, b.o.Environ = nil, []string{"TERM=xterm"}
	b.expect("two", nil, "with 1")
	b.o.Install = []string{"TOKEN=t1"}
	b.expect("three", nil, "with 1", "npm  t1")
	b.expect("two", nil, "with 1") // it is another one, and it is already there
	b.o.Install = []string{"TOKEN=t2"}
	b.expect("two", nil, "with 1", "npm  t2")
	b.o.Install = nil
	b.expect("two", map[string]string{"patches/a.patch": "1"}, "with 1", "npm")
	b.expect("two", map[string]string{".yarnrc.yml": "1"}, "with 1", "npm")
	b.expect("two", map[string]string{"uv.toml": "1"}, "with 1") // of Python
	no := false
	b.o.Share = &no // and also in one that does not share
	b.expect("alone", nil, "with 1", "npm")
	b.expect("alone", map[string]string{"patches/a.patch": "2"}, "with 1", "npm")
	b.o.Share = nil

	// A path of the project is that of each copy, and what counts is what is in it.
	b.o.Install = []string{"TOKEN=" + b.o.Root + "/npmrc"}
	if _, ran := b.in("three", map[string]string{"npmrc": "1"}, "/bin/echo"); len(ran) != 1 || ran[0] != "npm  "+target("three").Folder+"/npmrc" {
		t.Errorf("%q", ran)
	}
	b.expect("four", nil, "with 1")
	b.expect("four", map[string]string{"npmrc": "2"}, "with 1", "npm  "+target("four").Folder+"/npmrc")
	b.o.Install = nil
	node := t.TempDir()
	writes(t, node, map[string]string{"node": "#!/bin/sh\necho v${NODENV_VERSION:-99}\n"})
	b.o.Vars = []string{"PATH=" + node + ":" + process.ValueOf(b.ent, "PATH")}
	if _, ran := b.in("two", nil, "/bin/echo"); len(ran) != 1 || len(b.phases) < 2 {
		t.Errorf("another Node: %q %+v", ran, b.phases)
	}
	b.o.Vars = append(b.o.Vars, "NODENV_VERSION=18") // it does not reach the installer: it says nothing of what is installed
	if _, ran := b.in("two", nil, "/bin/echo"); len(ran) > 0 || len(b.phases) > 1 {
		t.Errorf("the Node of the command: %q %+v", ran, b.phases)
	}

	// An order of an earlier version still gets what it used to.
	b.o.Project, b.o.Vars = "", []string{"NODE_ENV=production"}
	b.expect("of an earlier one", nil, "with 1", "npm production")
}

// CA-4 and CA-12: what a job does to its own is seen by nobody else.
func TestEachOneItsOwn(t *testing.T) {
	b := sharing(t, nil)
	b.expect("one", nil, "with 1", "npm")
	b.expect("two", nil, "with 1")
	b.in("one", nil, "/bin/sh", "-c", "echo changed > node_modules/a/version; rm node_modules/.bin/vitest; echo x > node_modules/new")
	b.expect("two", nil, "with 1")
	b.expect("three", nil, "with 1")
	if _, err := os.Stat(filepath.Join(target("three").Folder, "node_modules/new")); err == nil {
		t.Error("it got something from another copy")
	}
	before := note(b, "two")
	b.o.FromScratch = true
	b.expect("four", nil, "with 1", "npm")
	b.o.FromScratch = false
	b.expect("two", nil, "with 1")
	es := store.List()
	if len(es) != 1 || es[0].ID == before.Store || note(b, "two").Store != before.Store {
		t.Errorf("%+v, and the note says %+v", es, before)
	}

	// Although somebody is cloning the broken one just then, and it was installed long ago.
	if err := os.WriteFile(filepath.Join(store.Dir(), es[0].Key+".lock"), []byte(time.Now().Add(-time.Hour).Format(time.RFC3339Nano)), 0o600); err != nil {
		t.Fatal(err)
	}
	l := store.Share(es[0].Key)
	time.AfterFunc(2*time.Second, l.Release)
	b.o.FromScratch = true
	b.expect("five", nil, "with 1", "npm")
	if now := store.List(); len(now) != 1 || now[0].ID == es[0].ID {
		t.Errorf("the broken one is still there: %+v", now)
	}
}

// What was said to be only good for its copy may no longer be: installing from scratch finds out.
func TestAgainFromScratch(t *testing.T) {
	b := sharing(t, nil)
	b.expect("one", nil, "with 1", "npm")
	key := store.List()[0].Key
	_ = os.RemoveAll(store.Dir())
	l := store.Take(key)
	l.Apart("a reason of yesterday")
	l.Release()
	b.expect("two", nil, "with 1", "npm")
	if len(store.List()) != 0 {
		t.Fatal("it was only good for its copy")
	}
	b.o.FromScratch = true
	b.expect("two", nil, "with 1", "npm")
	b.o.FromScratch = false
	b.expect("three", nil, "with 1")
}

// R-6: an environment inside a folder in which there is nothing of git arrives whole with its folder, and
// also has to be made that of its copy.
func TestSharedPythonInAFolder(t *testing.T) {
	b := sharing(t, map[string]string{"r.txt": "1", ".gitignore": "envs\n"})
	b.python("3.12")
	dir, _, _ := strings.Cut(b.ent[len(b.ent)-1], ":")
	made := strings.TrimPrefix(dir, "PATH=") + "/python3.12"
	was, _ := os.ReadFile(made)
	writes(t, filepath.Dir(made), map[string]string{"python3.12": string(was) + "printf \"#!/bin/sh\\necho $PWD/$3\\n\" > \"$3/bin/where\"; chmod +x \"$3/bin/where\"\n"})
	b.o.Recipes = []recipe.Recipe{pip(".", "envs/ci/.venv", "3.12", "r.txt")}
	for _, tree := range []string{"one", "two"} {
		if out, _ := b.in(tree, nil, "/bin/cat", "envs/ci/.venv/bin/where"); !strings.HasSuffix(out, "echo "+b.o.Root+"/envs/ci/.venv") {
			t.Errorf("%s: %q", tree, out)
		}
	}
	if !b.said(saysReuses) {
		t.Errorf("%+v", b.phases)
	}
}

// What is written on this machine carries none of the secrets of an installation (RNF-14).
func TestSecretsOfAnInstallation(t *testing.T) {
	e := &executor{o: Order{Install: []string{"NPM_TOKEN=t0ps3cret-1"}}}
	e.end.Output, e.end.Detail = []byte("npm: 401 with t0ps3cret-1"), "t0ps3cret-1"
	if e.censored(); strings.Contains(string(e.end.Output)+e.end.Detail, "t0ps") {
		t.Errorf("%s %s", e.end.Output, e.end.Detail)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	e.log("it failed: %s", "with t0ps3cret-1")
	os.Stderr = old
	w.Close()
	if b, _ := io.ReadAll(r); strings.Contains(string(b), "t0ps") || !strings.Contains(string(b), "it failed") {
		t.Errorf("%s", b)
	}
}

// CA-11 and CA-13: with the store broken, or without being able to clone, the job installs.
func TestWithoutTheStore(t *testing.T) {
	b := sharing(t, nil)
	b.expect("one", nil, "with 1", "npm")
	e := store.List()[0]
	lost := filepath.Join(store.Dir(), e.Key, "files", "node_modules", "a", "version")
	if err := os.Remove(lost); err != nil {
		t.Fatal(err)
	}
	b.expect("two", nil, "with 1", "npm")
	if _, err := os.Stat(lost); err != nil {
		t.Error("the broken one is still there")
	}
	b.expect("three", nil, "with 1")

	t.Setenv(system.TestClone, "no")
	b.expect("four", nil, "with 1", "npm")
	b.expect("four", nil, "with 1")
	if x := note(b, "four"); x.Store != "" {
		t.Errorf("%+v", x)
	}
}

// CA-5: the environment of Python runs with its own Python, and names no other copy.
func TestSharedPython(t *testing.T) {
	b := sharing(t, map[string]string{"r.txt": "1"})
	b.python("3.12")
	dir, _, _ := strings.Cut(b.ent[len(b.ent)-1], ":")
	made := strings.TrimPrefix(dir, "PATH=") + "/python3.12"
	was, _ := os.ReadFile(made)
	writes(t, filepath.Dir(made), map[string]string{"python3.12": string(was) + "echo \"home = $PWD/$3\" >> \"$3/pyvenv.cfg\"; printf \"#!/bin/sh\\necho $PWD/$3\\n\" > \"$3/bin/where\"; chmod +x \"$3/bin/where\"\n"})
	b.o.Recipes = []recipe.Recipe{pip(".", ".venv", "3.12", "r.txt")}
	for _, tree := range []string{"one", "two"} {
		out, _ := b.in(tree, nil, "/bin/sh", "-c", "where; cat .venv/pyvenv.cfg; wc -l < .venv/log")
		if want := b.o.Root + "/.venv\nversion = 3.12.1\nhome = " + b.o.Root + "/.venv\n"; !strings.HasPrefix(out, want) || strings.TrimSpace(strings.TrimPrefix(out, want)) != "1" {
			t.Errorf("%s: %q", tree, out) // the paths of its copy are shown as those from here
		}
	}
	if !b.said(saysReuses) {
		t.Errorf("%+v", b.phases)
	}
}

// R-4: what an installation left before is not taken for new, and what another recipe left stays.
func TestNothingFromBefore(t *testing.T) {
	yes := true
	b := sharing(t, map[string]string{"package.json": `{"scripts":{"prepare":"tsc -b"}}`, "packages/ui/src.ts": "one", "r.txt": "1"})
	b.python("3.12")
	b.ent[len(b.ent)-1] = strings.Replace(b.ent[len(b.ent)-1], ":", ":"+strings.TrimPrefix(b.ent[len(b.ent)-2], "PATH=")+":", 1)
	b.o.Share = &yes
	b.o.Recipes = append(b.o.Recipes, pip(".", ".venv", "3.12", "r.txt"))
	b.in("one", nil, "/bin/echo")
	b.in("one", nil, "/bin/sh", "-c", "echo old > packages/ui/dist/old.js")
	if out, _ := b.in("one", map[string]string{"r.txt": "2"}, "/bin/ls", "packages/ui/dist"); out != "old.js\nout.js" {
		t.Errorf("installing for Python has touched what is Node's: %q", out)
	}
	if out, _ := b.in("one", map[string]string{"package-lock.json": "2"}, "/bin/ls", "packages/ui/dist", ".venv"); strings.Contains(out, "old.js") || !strings.Contains(out, "pyvenv.cfg") {
		t.Errorf("%q", out)
	}
}

// CA-18: what an earlier version installed is still good, and does not enter the store.
func TestNotesOfAnEarlierVersion(t *testing.T) {
	b := sharing(t, nil)
	b.path(map[string]string{"node": "#!/bin/sh\necho v22.1.0\n"}) // the earlier version only asked for that
	b.expect("one", nil, "with 1", "npm")
	x := note(b, "one")
	b.path(map[string]string{"node": "#!/bin/sh\n[ \"$1\" = --version ] && echo v22.1.0 || echo v22.1.0arm64\n"})
	if err := os.WriteFile(Notes(target("one")), fmt.Appendf(nil, `{"node .":{"fingerprint":%q,"leaves":["node_modules/"]}}`, x.Fingerprint), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(store.Dir()); err != nil {
		t.Fatal(err)
	}
	b.expect("one", nil, "with 1")
	if len(store.List()) != 0 {
		t.Error("it has entered the store")
	}
	b.expect("two", nil, "with 1", "npm")
	b.expect("one", map[string]string{"package-lock.json": "2"}, "with 2", "npm")
}

// CA-18, too: if one of two installations of an earlier version has to be done again, so has the other: what
// it generated is not in its note, and it would be lost.
func TestTwoNotesOfAnEarlierVersion(t *testing.T) {
	b := sharing(t, map[string]string{"package.json": `{"scripts":{"postinstall":"prisma generate"}}`, "schema.prisma": "s1", "r.txt": "1"})
	b.python("3.12")
	b.ent[len(b.ent)-1] = strings.Replace(b.ent[len(b.ent)-1], ":", ":"+strings.TrimPrefix(b.ent[len(b.ent)-2], "PATH=")+":", 1)
	b.o.Recipes = append(b.o.Recipes, pip(".", ".venv", "3.12", "r.txt"))
	b.in("one", nil, "/bin/echo")
	n := readNotes(target("one"))
	if err := os.WriteFile(Notes(target("one")), fmt.Appendf(nil, `{"node .":{"fingerprint":%q,"leaves":["node_modules/"]},"python .venv":{"fingerprint":%q,"leaves":[".venv/"]}}`, n["node ."].Fingerprint, n["python .venv"].Fingerprint), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ran := b.in("one", nil, "/bin/echo"); len(ran) != 0 {
		t.Errorf("nothing has changed: %q", ran)
	}
	if out, _ := b.in("one", map[string]string{"r.txt": "2"}, "/bin/cat", "src/generated/client.ts"); out != "s1" {
		t.Errorf("what Node generated: %q", out)
	}
}

// R-15: a command that installs on its own leaves something that is no longer a clone.
func TestInstallsOnItsOwn(t *testing.T) {
	b := sharing(t, nil)
	b.expect("one", nil, "with 1", "npm")
	b.expect("two", nil, "with 1")
	if x := note(b, "two"); x.Store == "" || x.Cloned.IsZero() {
		t.Fatalf("%+v", x)
	}
	b.in("two", nil, "npm", "ci")
	if x := note(b, "two"); x.Store != "" || x.Fingerprint == "" {
		t.Errorf("%+v", x)
	}
}

// CA-10: one installs and the others wait; if it fails or takes too long, they install.
func TestTurns(t *testing.T) {
	b := sharing(t, nil)
	b.expect("one", nil, "with 1", "npm")
	key := store.List()[0].Key
	if err := os.RemoveAll(store.Dir()); err != nil {
		t.Fatal(err)
	}
	l := store.Take(key)
	l.Installing()
	time.AfterFunc(500*time.Millisecond, l.Release) // it was cut off: the next one takes over
	b.expect("two", nil, "with 1", "npm")
	if !b.said(saysWaits) || !slices.ContainsFunc(b.phases, func(f Phase) bool { return f.Waits }) || len(store.List()) != 1 {
		t.Errorf("%+v", b.phases)
	}

	_ = os.RemoveAll(store.Dir())
	l = store.Take(key)
	l.Installing()
	time.AfterFunc(500*time.Millisecond, l.Failed) // the lock is still taken: it does not wait for it
	b.expect("three", nil, "with 1", "npm")
	l.Release()

	_ = os.RemoveAll(store.Dir())
	old := tooLong
	tooLong = 500 * time.Millisecond
	defer func() { tooLong = old }()
	l = store.Take(key)
	l.Installing()
	b.expect("four", nil, "with 1", "npm")
	l.Release()
	b.expect("five", nil, "with 1", "npm") // that one could not be kept

	// One that waits can be cancelled.
	tooLong = old
	_ = os.RemoveAll(store.Dir())
	l = store.Take(key)
	l.Installing()
	defer l.Release()
	time.AfterFunc(time.Second, func() { _ = b.pipe.Send(TTerminate, []byte{1}) })
	b.o.Copy = "six"
	start := time.Now()
	if end, _, err := b.runs("vitest"); err != nil || end.Code != 143 || end.Stage != StageDeps || time.Since(start) > 5*time.Second {
		t.Errorf("%+v %v in %v", end, err, time.Since(start))
	}
}

// An installation that is only good for its copy is made by all of them at once.
func TestOnlyForItsCopy(t *testing.T) {
	b := sharing(t, map[string]string{"packages/ui/a": "a"})
	bin := t.TempDir()
	writes(t, bin, map[string]string{"npm": "#!/bin/sh\necho npm >> \"$LOG\"; mkdir -p node_modules; ln -s \"$PWD/packages/ui\" node_modules/ui\n"})
	b.ent = append(b.ent, "PATH="+bin+":/usr/bin:/bin")
	for _, tree := range []string{"one", "two"} {
		if out, ran := b.in(tree, map[string]string{"packages/ui/a": tree}, "/bin/cat", "node_modules/ui/a"); out != tree || len(ran) != 1 {
			t.Errorf("%q %q", out, ran)
		}
	}
	if x := note(b, "two"); !strings.Contains(x.Why, "whole path") || len(store.List()) != 0 {
		t.Errorf("%+v", x)
	}
}

func target(tree string) mirror.Target {
	return mirror.Target{Store: config.Path("mirrors", "mac-1a", tree+".git"), Folder: config.Path("work", "mac-1a", tree)}
}
