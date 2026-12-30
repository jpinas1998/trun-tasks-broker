package e2e

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Recipes that are tried on a machine before it takes their jobs (docs/specs/0007-ready-environments.md).

type recipeThere struct {
	Project string `json:"project"`
	Runner  string `json:"runner"`
	State   string `json:"state"`
	Cause   string `json:"cause"`
}

// recipe is how the one of a project is on another machine, as this one sees it.
func (e *pc) recipe(on, project string) (r recipeThere) {
	e.t.Helper()
	for _, x := range e.relaunched(on).Recipes {
		if strings.Contains(x.Project, project) {
			r = x
		}
	}
	return r
}

func (e *pc) recipeIs(on, project, state string) recipeThere {
	e.t.Helper()
	e.until(project+" "+state+" on "+on, 20*time.Second, func() bool { return e.recipe(on, project).State == state })
	return e.recipe(on, project)
}

// held makes a program wait where it is launched for as long as the test says (tries).
const held = "[ -z \"$HOLD\" ] || while [ ! -f \"$HOLD\" ]; do sleep 0.05; done\n"

// tries launches a job that does not end here until the other machine has tried its recipe: with one
// that ends before its copy has arrived, the trial would be for the next one.
func (e *pc) tries(on, project, state string, c *exec.Cmd) output {
	e.t.Helper()
	hold := filepath.Join(e.t.TempDir(), "hold")
	c.Env = append(c.Env, "HOLD="+hold)
	l := e.starts(c)
	e.recipeIs(on, project, state)
	e.write(hold, "")
	return l.ends(e.t)
}

// needy is a project with something to install, which waits for q/go on b. Its tests answer
// `--collect-only` with what check says.
func needy(q, check, run string) map[string]string {
	return map[string]string{"x.lock": "1", ".gitignore": ".env\nenviron\nscratch\n", ".trun.toml": "[dependencies]\ninstall = \"sh ./i.sh\"\nlockfiles = [\"x.lock\"]\n",
		"i.sh":      "[ $MACHINE = a ] && exit\necho $$ >> " + q + "/installing; echo \"$(pwd)\" >> " + q + "/where\nwhile [ ! -f " + q + "/go ]; do sleep 0.05; done\necho ok > environ\n",
		"pytest.sh": "case \"$*\" in *--collect-only*) " + check + ";; esac\necho \"runs on $MACHINE\"; ls\n" + run}
}

const lists = "echo 'a.py::test_a'; exit 0"

// CA-5, CA-6 and CA-7: nobody waits for a trial, a queued job uses it as soon as it is over, and
// another folder with the same recipe goes straight there and installs its own.
func TestReadyTriesFirst(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b")
	q := t.TempDir()
	d := a.project("p", needy(q, lists, "[ \"$1\" != wait ] || while [ ! -f "+q+"/installing ]; do sleep 0.05; done\n[ \"$1\" != full ] || while [ ! -f "+q+"/free ]; do sleep 0.05; done\n"+passes))
	a.launches("p", "pytest", "wait").es(t, "the first one", 0, "runs on a", "b: its environment is not ready yet")
	a.recipeIs("b", "p", "trying") // it goes on although the job is over
	full := a.starts(a.en("p", "--local", "--cores", "3", "pytest", "full"))
	a.until("this machine full", 10*time.Second, func() bool { return a.state().Machines[1].InUse == 3 || a.state().Machines[0].InUse == 3 })
	a.git(d, "worktree", "add", "-q", "../p-2")
	queued := a.starts(a.en("p-2", "pytest", "two"))
	a.until("the second one queued", 10*time.Second, func() bool { return len(a.state().Queue) == 1 })
	a.write(filepath.Join(q, "go"), "")
	queued.ends(t).es(t, "queued until b is ready", 0, "runs on b", "environ")
	a.recipeIs("b", "p", "ready")
	a.write(filepath.Join(q, "free"), "")
	full.ends(t).es(t, "the one that filled it", 0, "runs on a")
	a.git(d, "worktree", "add", "-q", "../p-3")
	a.launches("p-3", "pytest", "three").es(t, "another folder", 0, "runs on b", "environ")
	if w := strings.Fields(reads(filepath.Join(q, "where"))); len(w) != 3 || w[1] == w[0] || w[2] == w[1] || w[2] == w[0] {
		t.Errorf("each folder installs its own: %q", w)
	}
}

// CA-4 and CA-22: what does not load there and does here leaves the recipe broken, with the cause;
// with a test value it is ready. Nothing of a .env gets anywhere.
func TestReadyValues(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	q := t.TempDir()
	a.write(filepath.Join(q, "go"), "")
	loads := "[ -f .env ] && . ./.env\n[ -n \"$SECRET_KEY\" ] || { echo \"KeyError: 'SECRET_KEY'\"; exit 4; }\n"
	files := needy(q, lists, "echo \"with $SECRET_KEY\"\n"+passes)
	files["pytest.sh"] = loads + files["pytest.sh"]
	d := a.project("dj", files)
	a.write(filepath.Join(d, ".env"), "SECRET_KEY=the-real-one-1234\n")
	a.tries("b", "dj", "unchecked", a.en("dj", "pytest")).es(t, "here", 0, "runs on a") // and with the same code it loads
	if r := a.recipeIs("b", "dj", "broken"); r.Cause != "KeyError: 'SECRET_KEY'" || r.Runner != "pytest" {
		t.Errorf("%+v", r)
	}
	a.starts(a.en("dj", "recipe")).ends(t).es(t, "how to fix it", 0, "b: does not work: KeyError: 'SECRET_KEY'", "SECRET_KEY is in .env", "values = { SECRET_KEY = ", "!the-real-one")
	a.launches("dj", "pytest").es(t, "broken there", 0, "runs on a", "KeyError: 'SECRET_KEY'", "!repeated here", "`trun recipe` says how to fix it")
	a.launches("dj", "pytest").es(t, "it is said once a day", 0, "runs on a", "!`trun recipe`")
	a.write(filepath.Join(d, ".trun.toml"), files[".trun.toml"]+"[copy]\nvalues = { SECRET_KEY = \"only-for-tests\" }\n")
	a.tries("b", "dj", "ready", a.en("dj", "pytest")).es(t, "while it is tried again", 0, "runs on a")
	a.launches("dj", "pytest").es(t, "with the test value", 0, "runs on b", "with only-for-tests")
	a.launches("dj", "SECRET_KEY=mine-567", "pytest").es(t, "the one of the command", 0, "with mine-567")
	for _, e := range c.eq {
		_ = filepath.WalkDir(e.home, func(f string, x fs.DirEntry, err error) error {
			if err == nil && x.Type().IsRegular() && !strings.Contains(f, "/logs/") && strings.Contains(reads(f), "the-real-one") {
				t.Errorf("the value of the .env is in %s of %s", f, e.name)
			}
			return nil
		})
	}
}

// CA-10: a branch that loads nowhere, or something git ignores, does not break the recipe.
func TestReadyNotBroken(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b")
	q := t.TempDir()
	a.write(filepath.Join(q, "go"), "")
	files := needy(q, "[ ! -f bad ] || { echo 'SyntaxError: conftest'; exit 4; }; "+lists, "[ ! -f bad ] || { echo 'SyntaxError: conftest'; exit 4; }\n"+passes)
	d := a.project("p", files)
	a.write(filepath.Join(d, "scratch/a.py"), "")
	a.launches("p", "pytest", "scratch/a.py").es(t, "one that does not travel", 0, "runs on a")
	if r := a.recipe("b", "p"); r.State != "" {
		t.Errorf("it is not tried with that: %+v", r)
	}
	a.write(filepath.Join(d, "bad"), "")
	a.tries("b", "p", "unchecked", a.en("p", "pytest", "-q")).es(t, "it loads nowhere", 4, "SyntaxError")
	time.Sleep(300 * time.Millisecond)
	if r := a.recipe("b", "p"); r.State != "unchecked" {
		t.Errorf("nor does it load here: %+v", r)
	}
	os.Remove(filepath.Join(d, "bad"))
	a.launches("p", "pytest", "-q").es(t, "mended", 0, "runs on b") // it takes jobs all the same
	a.recipeIs("b", "p", "ready")
}

// CA-16 and CA-17: with nowhere else to go, the job waits for the trial; if it is cancelled, it
// ends with 75.
func TestReadyOnlyThere(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	c.eq["b"].program("flutter", "true")
	c.eq["b"].trun("config", "set", "cleanup.log_ttl_days", "15") // it also rereads the environment
	a.until("a knows that b has flutter", 10*time.Second, func() bool { return strings.Contains(a.trun("status", "--json").out, `"flutter`) })
	q := t.TempDir()
	files := needy(q, lists, passes)
	files[".trun.toml"] = "[project]\nrequires = [\"flutter\"]\n" + files[".trun.toml"]
	d := a.project("p", files)
	x := a.starts(a.en("p", "pytest"))
	a.runs("it installs", filepath.Join(q, "installing"))
	a.until("it says who it waits for", 10*time.Second, func() bool {
		s := a.state().Queue
		return len(s) == 1 && strings.Contains(s[0].Reason, "b is preparing p's environment")
	})
	var id string
	for _, r := range a.relaunched("b").RunningJobs {
		if r.Trial {
			id = r.ID.String()
		}
	}
	t0 := time.Now()
	if r := a.trun("cancel", "a/"+id); r.code != 0 {
		t.Fatalf("cancel %s: %+v", id, r)
	}
	x.ends(t).es(t, "cancelled", 75, "somebody cancelled the preparation of its environment on b")
	if s := time.Since(t0); s > 12*time.Second {
		t.Errorf("cancelling takes %s", s)
	}
	for _, p := range strings.Fields(reads(filepath.Join(q, "installing"))) {
		if pid, _ := strconv.Atoi(p); alive(pid) {
			t.Errorf("%d is still installing", pid)
		}
	}
	a.trun("status")
	a.write(filepath.Join(d, "x.lock"), "2") // another recipe
	a.write(filepath.Join(q, "go"), "")
	a.launches("p", "pytest").es(t, "another recipe", 0, "runs on b")
}

// CA-6: in a new worktree with nothing installed, the job waits for the one that is preparing it.
func TestReadyBare(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	for _, e := range c.eq {
		e.program("npm", `[ "$1" = ci ] && { mkdir -p node_modules/.bin; printf '#!/bin/sh\necho "runs on $MACHINE"; echo; echo " Test Files  1 passed (1)"; echo "      Tests  3 passed | 1 skipped (4)"\n' > node_modules/.bin/vitest; chmod +x node_modules/.bin/vitest; exit; }
PATH="$PWD/node_modules/.bin:$PATH"; exec vitest run`)
	}
	c.eq["b"].trun("config", "set", "cleanup.log_ttl_days", "15")
	a.trun("config", "set", "cleanup.log_ttl_days", "15")
	a.until("b has npm", 10*time.Second, func() bool { return slices.Contains(a.relaunched("b").Capabilities, "npm") })
	a.order("a", "b")
	a.project("web", map[string]string{".gitignore": "node_modules\n", "package.json": `{"scripts":{"test":"vitest run"}}`, "package-lock.json": "{}"})
	a.launches("web", "npm", "test").es(t, "nothing installed here", 0, "runs on b", "!marked")
	a.launches("web", "npm", "test").es(t, "with it ready", 0, "runs on b")
	// The environment is named by its path, and it is not here either (CA-9).
	a.project("api", map[string]string{".gitignore": ".venv\n", "requirements.txt": "", "manage.py": "import os, sys\nprint('runs on', os.environ['MACHINE'], os.path.basename(sys.prefix))\nprint('Ran 1 test in 0.001s\\n\\nOK', file=sys.stderr)\n"})
	for _, x := range []string{"its environment is not here", "nor is it installed again"} {
		if exec.Command("/usr/bin/python3", "-c", "import ensurepip").Run() != nil {
			t.Log("this Python cannot make environments: it is not tried")
			break
		}
		a.launches("api", ".venv/bin/python", "manage.py", "test", "apps.web").es(t, x, 0, "runs on b .venv")
	}
	// If it cannot be there either, it says why.
	a.project("bad", map[string]string{".gitignore": ".venv\n", "requirements.txt": "./nothing-here\n", "manage.py": ""})
	a.launches("bad", ".venv/bin/python", "manage.py", "test").es(t, "it cannot be prepared", 127, "b takes no", "`trun recipe` says how to fix it", "command not found: .venv/bin/python")
	// A script of the root that goes into one of its packages needs the same as the package (R-1).
	a.project("mono", map[string]string{".gitignore": "node_modules\n", "package.json": `{"workspaces":["apps/*"],"scripts":{"test":"npm test -w web"}}`, "package-lock.json": "{}",
		"apps/web/package.json": `{"name":"web","scripts":{"test":"vitest run"}}`})
	a.launches("mono", "npm", "test").es(t, "a monorepo", 0, "runs on b")
}

// R-10: when no copy of the project can be made there is no trial, and the job goes and says why
// instead of waiting for one for ever.
func TestReadyNoCopy(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	c.eq["b"].program("flutter", "true")
	a.learns(c.eq["b"], "flutter")
	q := t.TempDir()
	a.write(filepath.Join(q, "go"), "")
	files := needy(q, lists, passes)
	files[".trun.toml"] = "[project]\nrequires = [\"flutter\"]\n" + files[".trun.toml"]
	d := a.project("p", files)
	a.write(filepath.Join(d, "closed"), "x")
	if err := os.Chmod(filepath.Join(d, "closed"), 0); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	r := a.launches("p", "pytest")
	if r.code == 0 || !strings.Contains(r.err, "SYNC_FAILED: the project could not be copied to b") || time.Since(t0) > 30*time.Second {
		t.Errorf("%d after %s: %s%s", r.code, time.Since(t0), r.out, r.err)
	}
	if err := os.Chmod(filepath.Join(d, "closed"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.launches("p", "pytest").es(t, "once it can be read", 0, "runs on b")
}

// R-11: a trial of a machine that is unlinked goes no further, and its copy is deleted (0002, R-16).
func TestReadyUnlinked(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	b, q := c.eq["b"], t.TempDir()
	a.project("p", needy(q, lists, passes))
	x, hold := a.en("p", "pytest"), filepath.Join(q, "hold")
	x.Env = append(x.Env, "HOLD="+hold)
	l := a.starts(x)
	a.runs("it installs", filepath.Join(q, "installing"))
	a.write(hold, "")
	l.ends(t).es(t, "nobody waits for it", 0, "runs on a")
	if code, s := a.terminal("unlink", "b").waits("copies of", "y\n").waits("Continue?", "y\n").end(); code != 0 {
		t.Fatalf("%d\n%s", code, s)
	}
	b.until("no copy is left", 15*time.Second, func() bool {
		g, _ := filepath.Glob(filepath.Join(b.home, "work", "*", "*"))
		return len(g) == 0
	})
	if pid, _ := strconv.Atoi(strings.TrimSpace(reads(filepath.Join(q, "installing")))); pid == 0 || syscall.Kill(pid, 0) == nil {
		t.Errorf("its installation goes on: %d", pid)
	}
}

// CA-11: what does not load there and does here counts here, and only that command stops going; two
// different ones in a row leave the runner broken.
func TestReadyDoesNotLoad(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b")
	q := t.TempDir()
	a.write(filepath.Join(q, "go"), "")
	d := a.project("p", needy(q, lists, `case "$1" in lost*) [ $MACHINE = a ] || { echo "ERROR: file or directory not found: $1"; echo; echo "no tests ran in 0.01s"; exit 4; };; esac
[ $# != 0 ] || [ $MACHINE = a ] || [ ! -f half ] || { echo "ERROR tests/b.py - ImportError: x"; echo "499 passed, 1 error in 0.01s"; exit 1; }
`+passes))
	a.tries("b", "p", "ready", a.en("p", "pytest"))
	a.launches("p", "pytest").es(t, "the whole of it", 0, "runs on b")
	a.write(filepath.Join(d, "half"), "")
	a.agent("p", "pytest").es(t, "one file out of 500, although it had passed", 0, "runs on a", "on b it did not load tests/b.py", "stops taking this command")
	a.agent("p", "pytest").es(t, "that one no longer goes", 0, "runs on a", "there it does not load tests/b.py", "!it is repeated")
	a.launches("p", "pytest", "tests/a.py").es(t, "the others do", 0, "runs on b")
	a.agent("p", "pytest", "lost-1").es(t, "the first one that loads nothing", 0, "runs on a", "stops taking this command")
	if r := a.recipe("b", "p"); r.State != "ready" {
		t.Errorf("one is about that command: %+v", r)
	}
	a.agent("p", "pytest", "lost-2").es(t, "the second one", 0, "runs on a")
	a.recipeIs("b", "p", "broken")
	a.agent("p", "pytest", "tests/a.py").es(t, "the third one", 0, "runs on a", "!it is repeated")
}

// CA-12: a test that fails there and passes here is about that command, but the others may have it
// too: what had passed is checked again.
func TestReadyFailsThere(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	for _, e := range c.eq {
		e.program("vitest", `exec sh ./vitest.sh "$@"`)
	}
	d := a.project("w", map[string]string{"vitest.sh": `echo "runs on $MACHINE"
if [ $MACHINE = b ] && [ -f fails ] && [ "$2" != src/other ]; then printf ' FAIL  src/pages/clients/c.test.ts > sums > bad\nAssertionError: 1\n\n Test Files  1 failed (1)\n      Tests  1 failed | 4 passed (5)\n'; exit 1; fi
printf ' Test Files  1 passed (1)\n      Tests  5 passed (5)\n'` + "\n"})
	a.agent("w", "vitest", "run").es(t, "the whole of it passes", 0, "runs on b")
	a.write(filepath.Join(d, "fails"), "")
	a.agent("w", "vitest", "run", "src/pages/clients").es(t, "the page", 0, "runs on a", "stops taking this command")
	a.agent("w", "vitest", "run", "src/pages/clients").es(t, "that one no longer goes", 0, "runs on a", "src/pages/clients/c.test.ts > sums > bad", "!it is repeated")
	a.agent("w", "vitest", "run", "src/other").es(t, "the others do", 0, "runs on b")
	a.agent("w", "vitest", "run").es(t, "it had passed, and is repeated", 0, "runs on a", "Repeated here")
}

// CA-3, CA-4 and CA-22: `trun recipe` says where each part comes from, how it is on each machine and
// the line that fixes it, without values; and `prepare` tries it now.
func TestReadyRecipe(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	q := t.TempDir()
	a.write(filepath.Join(q, "go"), "")
	files := needy(q, "[ -n \"$SECRET_KEY\" ] || { echo \"KeyError: 'SECRET_KEY'\"; exit 1; }; "+lists, "echo with $SECRET_KEY\n"+passes)
	files["conftest.py"] = ""
	d := a.project("dj", files)
	a.write(filepath.Join(d, ".env"), "DEBUG=1\nSECRET_KEY=the-real-one\n")
	in := func(args ...string) output { c := a.en("dj", args...); return a.starts(c).ends(t) }
	in("recipe").es(t, "nothing launched yet", 0, "dj\n", "  sh ./i.sh", "`install` in the configuration", "it depends on x.lock", "pytest (pytest)", "b: not tried yet", "trun recipe prepare")
	in("recipe", "prepare", "b").es(t, "it fails there", 1, "installing and checking", "b: it takes jobs, but when trying it nothing loaded: KeyError: 'SECRET_KEY'", "SECRET_KEY is in .env", "in .trun.toml", "values = { SECRET_KEY = ", "!the-real-one", "!DEBUG")
	a.write(filepath.Join(d, ".trun.toml"), files[".trun.toml"]+"[copy]\nvalues = { SECRET_KEY = \"only-for-tests\" }\n")
	in("recipe", "prepare").es(t, "with its value", 0, "b: ready", "with a value for the tests in SECRET_KEY", "!only-for-tests", "!does not work")
	if x := in("recipe", "--json").out; !strings.Contains(x, `"state": "ready"`) || strings.Contains(x, "only-for-tests") {
		t.Errorf("in JSON:\n%s", x)
	}
	a.launches("dj", "pytest", "one").es(t, "it goes straight there", 0, "runs on b", "with only-for-tests")
	in("recipe", "prepare", "nobody").es(t, "another one", 1, "no other machine called")
	in("recipe", "x").es(t, "a mistake", 2, "Usage: trun recipe")
	c.eq["b"].trun("config", "set", "cleanup.min_free_gb", "1000000")
	a.until("b is full", 10*time.Second, func() bool { return strings.Contains(a.trun("status").out, "low on disk") })
	in("recipe").es(t, "it cannot now", 0, "b: ready (it is low on disk")
}

// CA-23: `trun env` is still the program env.
func TestReadyEnv(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b")
	a.project("p", map[string]string{"pytest.sh": "echo CI is $CI; echo 'FAILED t.py::t_x - no'; echo '1 failed in 0.01s'; exit 1\n"})
	a.launches("p", "env", "CI=1", "pytest").es(t, "env", 1, "CI is 1", "1 failed")
}

// CA-15 and CA-17: what cuts a trial off does not leave the job waiting for ever, and nothing is tried
// where it should not be.
func TestReadyCutOff(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	b := c.eq["b"]
	b.program("flutter", "true")
	a.learns(b, "flutter")
	q := t.TempDir()
	files := needy(q, lists, passes)
	files[".trun.toml"] = "[project]\nrequires = [\"flutter\"]\n" + files[".trun.toml"]
	d := a.project("p", files)

	// trund is restarted there halfway: the job asks for it again and runs.
	x := a.starts(a.en("p", "pytest"))
	a.runs("it installs", filepath.Join(q, "installing"))
	b.kills()
	a.write(filepath.Join(q, "go"), "")
	b.until("trund of b again", 20*time.Second, func() bool { return b.trun("status").code == 0 })
	x.ends(t).es(t, "after the restart", 0, "runs on b")

	// It can never start: with "Use" switched off nothing is tried there.
	a.trun("config", "set", "admission.machine_wait_s", "2")
	a.trun("drain", "b")
	a.until("b takes no jobs", 5*time.Second, func() bool { return !a.relaunched("b").Use })
	a.write(filepath.Join(d, "x.lock"), "2")
	n := len(strings.Fields(reads(filepath.Join(q, "installing"))))
	a.launches("p", "pytest").es(t, "it cannot start", 75, "PEER_UNREACHABLE")
	if m := len(strings.Fields(reads(filepath.Join(q, "installing")))); m != n {
		t.Error("it has been tried with \"Use\" switched off")
	}
	a.trun("undrain", "b")

	// A script is installed for, but only what the agent launches runs.
	files[".trun.toml"] += "[profile.script]\noutputs = []\nremote = true\n"
	files["s.sh"] = "echo x >> " + q + "/scripts; echo runs on $MACHINE\n"
	a.project("s", files)
	a.launches("s", "sh", "s.sh").es(t, "a script", 0, "runs on b")
	if r := reads(filepath.Join(q, "scripts")); r != "x\n" {
		t.Errorf("it ran %d times", strings.Count(r, "x"))
	}
}
