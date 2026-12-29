package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"trun/internal/history"
	"trun/internal/plan"
)

// More cores for the test suites that use them up (docs/specs/0011-more-cores-for-long-suites.md).

const sixCores = "budget = 6\nconcurrency = 60\ntest_cores_max = 8\nfree_ram_pct = 0\n" // two thirds of 6 are 4

// needsSix: a machine with fewer has no more cores to give than the 2 a test asks for.
// vitestFails is what Vitest writes when a test fails.
const vitestFails = `printf ' FAIL  a.test.js > it works\nError: no\n\n Test Files  1 failed (1)\n      Tests  1 failed (1)\n'; exit 1;`

func needsSix(t *testing.T) {
	t.Helper()
	if runtime.NumCPU() < 6 {
		t.Skip("it needs 6 cores")
	}
}

// wasLong rewrites the last job as if it had lasted five minutes using all those cores.
func (b *bench) wasLong(used float64) {
	b.t.Helper()
	last := 0
	b.each(func(_ *history.DB, x *history.Job) { last = x.ID })
	b.each(func(d *history.DB, x *history.Job) {
		if x.ID != last {
			return
		}
		x.StartedAt, x.QueuedAt = x.End.Add(-5*time.Minute), x.End.Add(-5*time.Minute)
		x.Measures = &history.Measures{CPUMS: int64(used * 300_000), RanMS: 300_000, Files: x.Measures.Files}
		if err := d.Save(x); err != nil {
			b.t.Fatal(err)
		}
	})
}

// repo is a git repository with a file.
func (b *bench) repo(name string) string {
	b.t.Helper()
	d := filepath.Join(b.dir, name)
	b.write(filepath.Join(d, "a.txt"), "the code")
	git(d, "init", "-q", "-b", "main")
	git(d, "add", "-A")
	git(d, "commit", "-qm", "one")
	return d
}

// 0011, CA-1, CA-5, CA-7 and CA-14: one that used up its 2 cores gets 4 the next time, with 4 workers.
func TestStepsClimb(t *testing.T) {
	needsSix(t)
	b := newOne(t, sixCores)
	b.onPath("vitest", `echo "$TRUN_CORES cores: $*"`)
	b.trun("--quiet", "vitest", "run").es(t, "the first time", 0, "2 cores: run --maxWorkers=2")
	b.trun("--dry-run", "vitest", "run").es(t, "it was short", 0, "cores     2", "if free   up to 2 cores: it has had no run of more than a minute yet")
	b.wasLong(2)
	if r := b.trun("--dry-run", "--json", "vitest", "run"); !strings.Contains(r.out+r.err, `"cores_expected":null`) {
		t.Errorf("%s%s", r.out, r.err)
	}
	b.trun("--dry-run", "vitest", "run").es(t, "what it would do", 0, "cores     4, all reserved for it: what it uses is not known yet with 4", "if free   up to 4 cores: it used up 2 the last time", "--maxWorkers=4")
	b.trun("--dry-run", "vitest", "run", "--maxWorkers=2").es(t, "the ones it says", 0, "cores     2", "!if free")
	b.trun("--dry-run", "--cores", "2", "vitest", "run").es(t, "the ones it is told", 0, "cores     2", "!if free")
	b.trun("--dry-run", "--no-rewrite", "vitest", "run").es(t, "nobody would tell it", 0, "cores     2", "!if free")
	b.write(filepath.Join(b.dir, ".trun.toml"), "[task.web]\nrun = \"vitest run\"\ncores = 2\n")
	b.trun("--dry-run", "web").es(t, "the ones its task says", 0, "cores     2", "!if free")
	if err := os.Remove(filepath.Join(b.dir, ".trun.toml")); err != nil {
		t.Fatal(err)
	}
	b.trun("--quiet", "vitest", "run").es(t, "the second time", 0, "4 cores: run --maxWorkers=4")
	b.wasLong(3.3)
	b.trun("--quiet", "vitest", "run").es(t, "the third", 0, "4 cores: run --maxWorkers=4")
	b.wasLong(3.3)
	if r := b.trun("--dry-run", "--json", "vitest", "run"); !strings.Contains(r.out+r.err, `"cores_expected":3.3`) {
		t.Errorf("%s%s", r.out, r.err)
	}
	b.trun("--dry-run", "vitest", "run").es(t, "it is known what it uses", 0, "cores     4, expected to use 3.3: the last runs with 4 cores", "if free   up to 4 cores: it is the most that fits in two thirds of the 6 cores")
	b.trun("config", "set", "admission.free_ram_pct", "49").es(t, "with little memory it would get fewer", 0)
	if r := b.trun("--dry-run", "vitest", "run"); strings.Contains(r.err, "cores     2") { // if this machine has less than 98 % available, which is always
		r.es(t, "and why", 0, ". Now 2: less than 98 % of its memory is available")
	}
	b.trun("config", "set", "admission.free_ram_pct", "0").es(t, "it does not look at it", 0)
	b.trun("config", "set", "admission.test_cores_max", "2").es(t, "as before", 0, "Only on this machine")
	b.trun("--quiet", "vitest", "run").es(t, "no more than 2", 0, "2 cores: run --maxWorkers=2")
	b.trun("config", "set", "admission.test_cores_max", "3").es(t, "it is not one of them", 1, "admission.test_cores_max: 3 is not valid: it is 2, 4 or 8")
}

// 0011, CA-11: a suite that only fails with more cores.
func TestStepsTooMany(t *testing.T) {
	needsSix(t)
	b := newOne(t, sixCores)
	b.onPath("vitest", `echo "$TRUN_CORES cores"; [ $TRUN_CORES -le 2 ] || { `+vitestFails+` }`)
	d := b.repo("web")
	b.write(filepath.Join(d, "b.txt"), "more code")
	git(d, "add", "b.txt")
	git(d, "commit", "-qm", "two")
	in := func(args ...string) output { return runCmd(b.en("web", args...)) }
	in("vitest", "run").es(t, "with 2 it passes", 0, "2 cores")
	b.wasLong(2)
	const notice = "It has passed with fewer cores, but never with 4 cores. To check whether that is why it fails: trun --cores 2 vitest run"
	in("vitest", "run").es(t, "with 4 it does not", 1, "4 cores", notice)
	time.Sleep(20 * time.Millisecond)
	b.write(filepath.Join(d, "a.txt"), "somebody changes the code")
	in("--cores", "2", "vitest", "run").es(t, "but it is not the same code", 0, "2 cores", "!The same code")
	in("vitest", "run").es(t, "its step stays", 1, "4 cores", notice)
	git(d, "rm", "-q", "b.txt")
	in("--cores", "2", "vitest", "run").es(t, "what was wrong may have been in the file that is gone", 0, "2 cores", "!The same code")
	git(d, "commit", "-qam", "three")
	git(d, "worktree", "add", "-q", "--detach", "../copy")
	time.Sleep(20 * time.Millisecond)
	in("vitest", "run").es(t, "its step stays too", 1, "4 cores", notice)
	time.Sleep(20 * time.Millisecond)
	runCmd(b.en("copy", "--cores", "2", "vitest", "run")).es(t, "in another folder it may be other code", 0, "2 cores", "!The same code")
	in("--cores", "2", "vitest", "run").es(t, "the same code", 0, "The same code failed with 4 cores. For 30 days it gets 2 at most, and so do the new vitest commands of this project. To give it more: trun --cores 4 vitest run")
	in("vitest", "run").es(t, "the next one", 0, "2 cores", "!The same code")
	in("vitest", "run", "other").es(t, "and a new one of its runner", 0, "2 cores")
	in("--dry-run", "vitest", "run").es(t, "why", 0, "if free   up to 2 cores: it went worse with more than 2; it stays there until ")

	// Without git nobody knows whether the code is the same.
	b.write(filepath.Join(b.dir, "loose", "a.txt"), "x")
	loose := func(args ...string) output { return runCmd(b.en("loose", args...)) }
	loose("vitest", "run").es(t, "with 2", 0, "2 cores")
	b.wasLong(2)
	loose("vitest", "run").es(t, "with 4", 1, "4 cores", notice)
	time.Sleep(20 * time.Millisecond)
	loose("--cores", "2", "vitest", "run").es(t, "it may be other code", 0, "2 cores", "!The same code")
}

// git runs git in a folder.
func git(d string, args ...string) {
	if out, err := exec.Command("git", append([]string{"-C", d, "-c", "user.name=x", "-c", "user.email=x@x"}, args...)...).CombinedOutput(); err != nil {
		panic(fmt.Sprintf("git %v: %v %s", args, err, out))
	}
}

// 0011, R-7: a file that is gone is other code, even if git was not told, or if it went while the first
// run was on.
func TestStepsDeleted(t *testing.T) {
	needsSix(t)
	for name, c := range map[string]struct {
		writes    string // what each run leaves in the folder
		tracked   bool
		meanwhile bool
	}{
		"git does not know":           {"", true, false},
		"and the suite writes there":  {": > .coverage.$$; rm .coverage.$$; ", true, false},
		"while the first one runs":    {"", false, true},
		"one that git does not track": {"", false, false},
	} {
		t.Run(name, func(t *testing.T) {
			b := &pc{bench: newOne(t, sixCores)}
			b.onPath("vitest", c.writes+`echo "$TRUN_CORES cores"; [ ! -e broken.test.js ] || { : > ../runs; while [ ! -e ../go ]; do sleep 0.05; done; `+vitestFails+` }`)
			d := b.repo("web")
			in := func(args ...string) output { return runCmd(b.en("web", args...)) }
			in("vitest", "run").es(t, "with 2 it passes", 0, "2 cores")
			b.wasLong(2)
			broken, goes := filepath.Join(d, "broken.test.js"), filepath.Join(b.dir, "go")
			b.write(broken, "x")
			if c.tracked {
				git(d, "add", "-A")
				git(d, "commit", "-qm", "broken")
			}
			remove := func() {
				if err := os.Remove(broken); err != nil {
					t.Fatal(err)
				}
			}
			time.Sleep(20 * time.Millisecond)
			x := b.starts(b.en("web", "vitest", "run"))
			b.runs("the first one", filepath.Join(b.dir, "runs"))
			if c.meanwhile {
				remove()
			}
			b.write(goes, "")
			x.ends(t).es(t, "with 4 it fails, because of that file", 1, "4 cores", "trun --cores 2 vitest run")
			time.Sleep(20 * time.Millisecond)
			if !c.meanwhile {
				remove()
			}
			time.Sleep(20 * time.Millisecond)
			in("--cores", "2", "vitest", "run").es(t, "it is other code", 0, "2 cores", "!The same code")
		})
	}
}

// 0011, R-7: one that fails with any number of cores is told once how to check it, and not again until
// the code changes.
func TestStepsAlwaysFails(t *testing.T) {
	needsSix(t)
	b := newOne(t, sixCores)
	b.onPath("vitest", `echo "$TRUN_CORES cores"; [ "$2" != broken ] || { `+vitestFails+` }`)
	d := b.repo("web")
	untouched := func() {
		if err := os.Chtimes(filepath.Join(d, "a.txt"), time.Now(), time.Now().Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	untouched()
	in := func(args ...string) output { return runCmd(b.en("web", args...)) }
	in("vitest", "run").es(t, "with 2 it passes", 0, "2 cores")
	b.wasLong(2)
	const notice = "It ran with 4 cores, and it has never passed. If the code looks right, check it with 2: trun --cores 2 vitest run broken"
	in("vitest", "run", "broken").es(t, "a new one", 1, "4 cores", notice)
	time.Sleep(20 * time.Millisecond)
	in("--cores", "2", "vitest", "run", "broken").es(t, "it was not that", 1, "2 cores", "!trun --cores")
	b.wasLong(2)
	in("vitest", "run", "broken").es(t, "it is known already", 1, "4 cores", "!trun --cores")
	time.Sleep(20 * time.Millisecond)
	b.write(filepath.Join(d, "a.txt"), "somebody changes the code")
	in("vitest", "run", "broken").es(t, "it may be that now", 1, "4 cores", notice)

	// That it failed with the 3 that were left is not to have checked it with 2.
	untouched()
	e, goes := &pc{bench: b}, filepath.Join(b.dir, "go")
	x := e.starts(b.en(".", "--cores", "3", "sh", "-c", ": > holds; while [ ! -e go ]; do sleep 0.05; done"))
	e.runs("another one", filepath.Join(b.dir, "holds"))
	in("vitest", "run", "broken", "too").es(t, "with the ones left", 1, "3 cores", "trun --cores 2 vitest run broken too")
	b.write(goes, "")
	x.ends(t)
	b.wasLong(2.9)
	in("vitest", "run", "broken", "too").es(t, "and with 4", 1, "4 cores", "trun --cores 2 vitest run broken too")
}

// 0011, CA-12: what fails on another machine with more cores and passes here with fewer says nothing
// about that machine, but about the cores.
func TestRemoteSteps(t *testing.T) {
	needsSix(t)
	h, a := sharing(t, "a", "b")
	b := h.eq["b"]
	a.trun("config", "set", "admission.test_cores_max", "2").es(t, "here no more than 2", 0)
	b.trun("config", "set", "admission.budget", "6").es(t, "there, up to 4", 0)
	b.trun("config", "set", "admission.test_cores_max", "8").es(t, "there, up to 4", 0)
	b.trun("config", "set", "admission.free_ram_pct", "0").es(t, "however busy this machine is", 0)
	a.project("web", map[string]string{"pytest.sh": `echo "runs on $MACHINE with $TRUN_CORES: $*"
case "$*" in
*breaks*) [ $TRUN_CORES -le 2 ] || { echo "FAILED t.py::t_x - no"; echo "1 failed in 0.01s"; exit 1; };;
*red*) echo "FAILED t.py::t_y - never"; echo "1 failed in 0.01s"; exit 1;;
esac
` + passes})
	a.agent("web", "pytest", "-n", "auto").es(t, "a long one", 0, "runs on b with 2: -n 2")
	a.wasLong(2)
	a.until("b says what it can give", 15*time.Second, func() bool {
		return strings.Contains(a.agent("web", "--dry-run", "pytest", "-n", "auto", "breaks").err, "up to 4 cores: the last long pytest of this project used up 2")
	})
	a.agent("web", "pytest", "-n", "auto", "breaks").es(t, "it fails there and passes here", 0, "runs on a with 2", "with 4 cores on b it fails 1 test, and here, with 2 cores, it passes. For 30 days it gets 2 at most there, and so do the new pytest commands of this project.", "!stops taking")
	a.agent("web", "pytest", "-n", "auto", "breaks").es(t, "the next one", 0, "runs on b with 2", "!it is repeated")
	a.wasLong(2)
	a.until("b is back", 15*time.Second, func() bool {
		return strings.Contains(a.agent("web", "--dry-run", "pytest", "-n", "auto", "red").err, "machine   b")
	})
	a.agent("web", "pytest", "-n", "auto", "red").es(t, "another one, that has the step of its runner", 1, "it is repeated here", "as good")
	a.agent("web", "pytest", "-n", "auto", "red").es(t, "it is not repeated any more", 1, "runs on b", "!it is repeated")

	// With a sign that it clashed there, it is not put down to the cores.
	q := t.TempDir()
	for _, e := range h.eq {
		e.program("vitest", `exec sh ./vitest.sh "$@"`)
	}
	a.clones(map[string]string{"vitest.sh": ": > " + q + "/around; while [ ! -e " + q + "/go ]; do sleep 0.05; done\n" + passes, "pytest.sh": `echo "runs on $MACHINE with $TRUN_CORES"
[ "$3" != port ] || [ $TRUN_CORES -le 2 ] || { echo EADDRINUSE; echo "FAILED t.py::t_x - no"; echo "1 failed in 0.01s"; exit 1; }
` + passes}, "one", "two")
	a.agent("two", "pytest", "-n", "auto").es(t, "a long one", 0, "runs on b with 2")
	a.wasLong(2)
	a.until("b says what it can give", 15*time.Second, func() bool {
		return strings.Contains(a.agent("two", "--dry-run", "pytest", "-n", "auto", "port").err, "up to 4 cores")
	})
	v := a.starts(a.en("one", "--host", "b", "--cores", "1", "vitest", "run"))
	a.runs("the one around", q+"/around")
	a.agent("two", "pytest", "-n", "auto", "port").es(t, "it clashes there", 0, "runs on a with 2", "There it clashed with #", "!For 30 days", "!stops taking")
	a.write(q+"/go", "")
	v.ends(t)
}

// bothClimb are two machines that can give up to 4 cores, with a project that has had a long run on each.
func bothClimb(t *testing.T, script string) *pc {
	needsSix(t)
	h, a := sharing(t, "a", "b")
	for _, m := range h.eq {
		for k, v := range map[string]string{"budget": "6", "test_cores_max": "8", "free_ram_pct": "0"} {
			m.trun("config", "set", "admission."+k, v).es(t, k, 0)
		}
	}
	a.project("web", map[string]string{"pytest.sh": "echo \"runs on $MACHINE with $TRUN_CORES: $*\"\n" + script + passes})
	for _, where := range []string{"a", "b"} {
		a.agent("web", "--host", where, "pytest", "-n", "auto").es(t, "a long one on "+where, 0, "with 2: -n 2")
		a.wasLong(2)
	}
	return a
}

// gives waits for both machines to say how many cores a test would get.
func (e *pc) gives(test, what string) {
	e.t.Helper()
	for _, where := range []string{"a", "b"} {
		e.until(where+": "+what, 15*time.Second, func() bool {
			return strings.Contains(e.agent("web", "--dry-run", "--host", where, "pytest", "-n", "auto", test).err, what)
		})
	}
}

// 0011, R-7: one that failed on two machines and then passes with fewer cores on one of them gets fewer
// on both.
func TestRemoteStepsOnBoth(t *testing.T) {
	a := bothClimb(t, `[ "$3" != breaks ] || [ $TRUN_CORES -le 2 ] || { echo "FAILED t.py::t_x - no"; echo "1 failed in 0.01s"; exit 1; }
`)
	a.gives("breaks", "up to 4 cores")
	a.agent("web", "pytest", "-n", "auto", "breaks").es(t, "with 4 on both", 1, "runs on a with 4", "trun --cores 2 pytest -n auto breaks", "!To check it here")
	time.Sleep(20 * time.Millisecond)
	a.agent("web", "--cores", "2", "pytest", "-n", "auto", "breaks").es(t, "and with 2", 0, "The same code failed with 4 cores on a, b. For 30 days it gets 2 at most there")
	for _, where := range []string{"a", "b"} {
		a.agent("web", "--host", where, "pytest", "-n", "auto", "breaks").es(t, "the next one on "+where, 0, "runs on "+where+" with 2")
	}
}

// 0011, R-7: what says nothing of the cores: a program that was missing, a test that does not load, and
// one failure of a suite that had already passed with as many.
func TestStepsNotTheCores(t *testing.T) {
	needsSix(t)
	b := newOne(t, sixCores)
	b.onPath("vitest", `echo "$TRUN_CORES cores"; [ ! -f ../broken ] || { `+vitestFails+` }`)
	b.repo("web")
	in := func(args ...string) output { return runCmd(b.en("web", args...)) }
	in("vitest", "run").es(t, "with 2", 0, "2 cores")
	b.wasLong(2)
	bin := filepath.Join(b.dir, "bin")
	if err := os.Rename(filepath.Join(bin, "vitest"), filepath.Join(bin, "away")); err != nil {
		t.Fatal(err)
	}
	in("vitest", "run", "missing").es(t, "it is not there", 127, "!trun --cores")
	b.write(filepath.Join(bin, "vitest"), "#!/usr/bin/env no-such-shell\n")
	in("vitest", "run", "missing").es(t, "nor what it runs with", 127, "!trun --cores")
	if err := os.Rename(filepath.Join(bin, "away"), filepath.Join(bin, "vitest")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	in("--cores", "2", "vitest", "run", "missing").es(t, "now it is", 0, "2 cores", "!The same code")

	in("vitest", "run").es(t, "it passes with 4", 0, "4 cores")
	b.wasLong(4)
	b.write(filepath.Join(b.dir, "broken"), "")
	in("vitest", "run").es(t, "it fails once", 1, "4 cores", "!trun --cores")
	if err := os.Remove(filepath.Join(b.dir, "broken")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	in("--cores", "2", "vitest", "run").es(t, "and then it passes with 2", 0, "2 cores", "!The same code")
	in("vitest", "run").es(t, "its step stays", 0, "4 cores")

	b.onPath("pytest", `echo "$TRUN_CORES cores"; [ ! -f ../broken ] || { echo "ERROR tests/b.py - SyntaxError: invalid syntax"; echo "1 error in 0.01s"; exit 2; }; echo "1 passed in 0.01s"`)
	in("pytest", "-n", "auto").es(t, "another runner", 0, "2 cores")
	b.wasLong(2)
	b.write(filepath.Join(b.dir, "broken"), "")
	in("pytest", "-n", "auto", "new").es(t, "it does not load", 2, "4 cores", "!trun --cores")
	if err := os.Remove(filepath.Join(b.dir, "broken")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	in("--cores", "2", "pytest", "-n", "auto", "new").es(t, "and then it does", 0, "2 cores", "!The same code")
}

// 0011, R-7: with no summary no test loaded; but if it was killed, or if what prepares the tests did not
// end in time, it may be the cores.
func TestStepsNoSummary(t *testing.T) {
	needsSix(t)
	for name, c := range map[string]struct {
		command, fails string
		code           int
		learns         bool
	}{
		"it does not load":        {"pytest -n auto", `echo "ImportError while loading conftest 'conftest.py'."; exit 4`, 4, false},
		"it is out of memory":     {"pytest -n auto", `kill -9 $$`, 137, true},
		"it does not get to load": {"vitest run", `printf ' FAIL  a.test.js [ a.test.js ]\nError: Cannot find module x\n\n Test Files  1 failed (1)\n      Tests  1 passed (1)\n'; exit 1`, 1, false},
		"a hook takes too long":   {"vitest run", `printf ' FAIL  a.test.js [ a.test.js ]\nError: Hook timed out in 10000ms.\n\n Test Files  1 failed (1)\n      Tests  1 skipped (1)\n'; exit 1`, 1, true},
	} {
		t.Run(name, func(t *testing.T) {
			b := newOne(t, sixCores)
			command := strings.Fields(c.command)
			b.onPath(command[0], `echo "$TRUN_CORES cores"; [ $TRUN_CORES -le 2 ] || { `+c.fails+`; }; echo "1 passed in 0.01s"`)
			b.repo("web")
			in := func(args ...string) output { return runCmd(b.en("web", append(args, command...)...)) }
			in().es(t, "with 2", 0, "2 cores")
			b.wasLong(2)
			notice, learnt, then := "!trun --cores", "!The same code", "up to 4 cores"
			if c.learns {
				notice, learnt, then = "trun --cores 2 "+c.command, "The same code failed with 4 cores", "up to 2 cores"
			}
			in().es(t, "with 4", c.code, "4 cores", notice)
			time.Sleep(20 * time.Millisecond)
			in("--cores", "2").es(t, "and with 2 again", 0, "2 cores", learnt)
			in("--dry-run").es(t, "the next one", 0, then)
		})
	}
}

// 0011, R-7: it is not put down to the cores that it failed on another machine if there it passed, or if
// there a test did not load.
func TestRemoteStepsNotTheCores(t *testing.T) {
	a := bothClimb(t, `[ "$3" != skips ] || [ $MACHINE = a ] || { echo "40 passed, 2 skipped in 0.01s"; exit; }
[ "$3" != skips ] || [ $TRUN_CORES -le 2 ] || { echo "FAILED t.py::t_x - no"; echo "1 failed in 0.01s"; exit 1; }
[ "$3" != loads ] || [ $MACHINE = a ] || { echo "ERROR tests/b.py - ImportError: no module named x"; echo "1 error in 0.01s"; exit 2; }
[ "$3" != once ] || [ $MACHINE = a ] || { echo "FAILED t.py::t_x - no"; echo "1 failed in 0.01s"; exit 1; }
[ "$3" != fewer ] || { echo "FAILED t.py::t_y - never"; [ $MACHINE = a ] || { echo "FAILED t.py::t_x - no"; echo "2 failed in 0.01s"; exit 1; }; echo "1 failed in 0.01s"; exit 1; }
`)
	a.gives("once", "up to 4 cores")
	a.agent("web", "--host", "a", "pytest", "-n", "auto", "once").es(t, "it passes here with 4", 0, "runs on a with 4")
	a.trun("config", "set", "admission.test_cores_max", "2").es(t, "here no more than 2", 0)
	a.until("b can give it 4", 15*time.Second, func() bool {
		return strings.Contains(a.agent("web", "--dry-run", "pytest", "-n", "auto", "fewer").err, "up to 4 cores")
	})
	a.agent("web", "pytest", "-n", "auto", "loads").es(t, "with 4 there and 2 here", 0, "runs on a with 2", "stops taking this command", "!For 30 days")
	a.agent("web", "--dry-run", "--host", "b", "pytest", "-n", "auto", "another").es(t, "nor does this", 0, "up to 4 cores")

	a.agent("web", "pytest", "-n", "auto", "once").es(t, "it has passed with 4, so it is not that", 0, "runs on a with 2", "stops taking this command", "!For 30 days")

	a.agent("web", "pytest", "-n", "auto", "fewer").es(t, "it goes better here, but it does not pass", 1, "runs on a with 2", "For 30 days it gets 2 at most there.", "!stops taking")
	a.agent("web", "--dry-run", "--host", "b", "pytest", "-n", "auto", "fewer").es(t, "it gets fewer", 0, "up to 2 cores")
	a.agent("web", "--dry-run", "--host", "b", "pytest", "-n", "auto", "another").es(t, "and the new ones do not", 0, "up to 4 cores")

	a.trun("config", "set", "admission.test_cores_max", "8").es(t, "here up to 4 too", 0)
	a.gives("skips", "up to 4 cores")
	a.agent("web", "pytest", "-n", "auto", "skips").es(t, "there it passes, and here it does not", 1, "runs on a with 4", "trun --cores 2 pytest -n auto skips")
	time.Sleep(20 * time.Millisecond)
	a.agent("web", "--cores", "2", "pytest", "-n", "auto", "skips").es(t, "with 2 it does", 0, "The same code failed with 4 cores on a. For 30 days it gets 2 at most there")
	a.agent("web", "--dry-run", "--host", "b", "pytest", "-n", "auto", "another").es(t, "it says nothing of b", 0, "up to 4 cores")
}

// 0011, R-7: if there a test did not load, that it fails here because of the cores says nothing of there.
func TestRemoteStepsNotLoaded(t *testing.T) {
	a := bothClimb(t, `[ "$3" != both ] || [ $MACHINE = a ] || { echo "ERROR tests/b.py - ImportError: no module named x"; echo "1 error in 0.01s"; exit 2; }
[ "$3" != both ] || [ $TRUN_CORES -le 2 ] || { echo "FAILED t.py::t_x - no"; echo "1 failed in 0.01s"; exit 1; }
`)
	a.gives("both", "up to 4 cores")
	a.agent("web", "pytest", "-n", "auto", "both").es(t, "there it does not load, and here it fails", 1, "runs on a with 4", "trun --cores 2 pytest -n auto both")
	time.Sleep(20 * time.Millisecond)
	a.agent("web", "--cores", "2", "pytest", "-n", "auto", "both").es(t, "it is only known of a", 0, "The same code failed with 4 cores on a. ")
	a.agent("web", "--dry-run", "--host", "b", "pytest", "-n", "auto", "another").es(t, "the new ones on b", 0, "up to 4 cores")
}

// 0011, R-7: what has just been learnt of a machine does not hide what failed on another one.
func TestRemoteStepsOneByOne(t *testing.T) {
	a := bothClimb(t, `[ "$3" != breaks ] || [ $TRUN_CORES -le 2 ] || { echo "FAILED t.py::t_x - no"; echo "1 failed in 0.01s"; exit 1; }
`)
	a.gives("breaks", "up to 4 cores")
	a.agent("web", "--host", "a", "pytest", "-n", "auto", "breaks").es(t, "with 4 here", 1, "runs on a with 4", "trun --cores 2")
	time.Sleep(20 * time.Millisecond)
	a.trun("config", "set", "admission.test_cores_max", "2").es(t, "here no more than 2", 0)
	a.agent("web", "pytest", "-n", "auto", "breaks").es(t, "with 4 there and 2 here", 0, "runs on a with 2", "with 4 cores on b it fails 1 test", "The same code failed with 4 cores on a. ")
	a.trun("config", "set", "admission.test_cores_max", "8").es(t, "here, up to 4 again", 0)
	a.gives("breaks", "up to 2 cores: it went worse with more than 2")
}

// 0011, R-8: a repeat with other cores still teaches something: if not of the machine, of the cores, and
// the next time both have the same ones.
func TestRemoteStepsConverge(t *testing.T) {
	needsSix(t)
	h, a := sharing(t, "a", "b")
	b := h.eq["b"]
	b.trun("config", "set", "admission.budget", "1").es(t, "there, only 1", 0)
	leave := filepath.Join(a.dir, "leave")
	a.project("one", map[string]string{"pytest.sh": `echo "runs on $MACHINE with $TRUN_CORES"
[ $MACHINE = a ] || { : > '` + leave + `'; sleep 0.5; echo "FAILED t.py::t_db - no database"; echo "1 failed in 0.01s"; exit 1; }
` + passes})
	a.until("b says it has 1", 15*time.Second, func() bool {
		return strings.Contains(a.agent("one", "--dry-run", "--host", "b", "pytest").err, "cores     1")
	})
	busy := a.en("other", "--local", "--cores", "2", "sh", "-c", "until [ -f '"+leave+"' ]; do sleep 0.05; done") // here only 1 is left until it runs there
	if err := busy.Start(); err != nil {
		t.Fatal(err)
	}
	a.until("it runs", 5*time.Second, func() bool { return len(a.state().Running) == 1 })
	defer func() { _ = busy.Wait() }()
	a.agent("one", "pytest", "x").es(t, "with 1 there and 2 here, that nobody gave it on top", 0, "runs on a with 2", "stops taking this command")
	a.agent("one", "pytest", "x").es(t, "it no longer goes", 0, "runs on a", "!it is repeated")

	b.trun("config", "set", "admission.budget", "2").es(t, "there, the 2 it asks for", 0)
	a.until("b says it has 2", 15*time.Second, func() bool {
		return strings.Contains(a.agent("one", "--dry-run", "--host", "b", "pytest").err, "cores     2")
	})
	still := a.en("other", "--local", "--cores", "2", "sh", "-c", "until [ -f go ]; do sleep 0.05; done") // here only 1 is left
	if err := still.Start(); err != nil {
		t.Fatal(err)
	}
	a.until("it runs too", 5*time.Second, func() bool { return len(a.state().Running) == 1 })
	a.agent("one", "pytest", "y").es(t, "with 2 there and 1 here", 0, "runs on a with 1", "stops taking this command", "!For 30 days")
	a.write(filepath.Join(a.dir, "other", "go"), "")
	_ = still.Wait()

	a.trun("config", "set", "admission.test_cores_max", "2").es(t, "here no more than 2", 0)
	for k, v := range map[string]string{"budget": "6", "test_cores_max": "8", "free_ram_pct": "0"} {
		b.trun("config", "set", "admission."+k, v).es(t, "there, up to 4", 0)
	}
	a.project("web", map[string]string{"pytest.sh": `echo "runs on $MACHINE with $TRUN_CORES"
[ "$3" = "" ] || [ $MACHINE = a ] || { echo "40 passed, 2 skipped in 0.01s"; exit; }
echo "42 passed in 0.01s"
`})
	a.until("b says it has room", 15*time.Second, func() bool {
		return strings.Contains(a.agent("web", "--dry-run", "pytest", "-n", "auto").err, "machine   b")
	})
	a.agent("web", "pytest", "-n", "auto").es(t, "a long one", 0, "runs on b with 2")
	a.wasLong(2)
	a.until("b says what it can give", 15*time.Second, func() bool {
		return strings.Contains(a.agent("web", "--dry-run", "pytest", "-n", "auto", "skips").err, "up to 4 cores")
	})
	a.agent("web", "pytest", "-n", "auto", "skips").es(t, "with 4 there and 2 here", 0, "runs on a with 2", "with 4 cores on b", "For 30 days it gets 2 at most there.", "!stops taking")
	a.agent("web", "--dry-run", "--host", "b", "pytest", "-n", "auto", "another").es(t, "it says nothing of its runner", 0, "up to 4 cores")
	a.agent("web", "pytest", "-n", "auto", "skips").es(t, "with 2 on both", 0, "runs on a with 2", "stops taking")
	a.agent("web", "pytest", "-n", "auto", "skips").es(t, "it no longer goes", 0, "runs on a", "!it is repeated")
}

// 0011, R-5 and R-8: another machine gives a test the cores of its step and takes from its budget what it
// uses with them; the repeat here has as many.
func TestRemoteStepsRepeat(t *testing.T) {
	needsSix(t)
	h, a := sharing(t, "a", "b")
	b := h.eq["b"]
	for _, x := range []*pc{a, b} {
		for k, v := range map[string]string{"budget": "6", "test_cores_max": "8", "free_ram_pct": "0"} {
			x.trun("config", "set", "admission."+k, v).es(t, k, 0)
		}
	}
	leave := filepath.Join(a.dir, "leave")
	a.project("web", map[string]string{"pytest.sh": `echo "runs on $MACHINE with $TRUN_CORES"
case "$3" in fails*) [ $MACHINE = a ];; esac || { echo "FAILED t.py::t_x - no"; echo "1 failed in 0.01s"; exit 1; }
` + passes})
	climbs := func(says string) {
		t.Helper()
		a.until("b says what it can give", 15*time.Second, func() bool {
			return strings.Contains(a.agent("web", "--dry-run", "--host", "b", "pytest", "-n", "auto").err, says)
		})
	}
	a.agent("web", "--host", "b", "pytest", "-n", "auto").es(t, "a long one", 0, "runs on b with 2")
	a.wasLong(2)
	for range 2 {
		climbs("up to 4 cores")
		a.agent("web", "--host", "b", "pytest", "-n", "auto").es(t, "with 4", 0, "runs on b with 4")
		a.wasLong(3.3)
	}
	climbs("cores     4, expected to use 3.3")
	c := a.en("web", "--host", "b", "pytest", "-n", "auto")
	c.Env = append(c.Env, "HOLD="+leave)
	x := a.starts(c)
	b.until("it takes what it uses with 4", 15*time.Second, func() bool { ms, _, _ := b.nowTaken(); return ms["b"] == plan.TenthsOf(3.3) })
	a.write(leave, "")
	x.ends(t).es(t, "with 4", 0, "runs on b with 4")

	a.agent("web", "--host", "b", "pytest", "-n", "auto", "fails").es(t, "one thing to check at a time", 1, "runs on b with 4", "trun --cores 2 pytest -n auto fails", "!To check it here")
	a.agent("web", "pytest", "-n", "auto", "fails").es(t, "with 2 it fails there too, so it is not that", 0, "runs on a with 2", "stops taking this command", "!The same code")
	a.agent("web", "pytest", "-n", "auto", "fails", "too").es(t, "a new one that fails there", 0, "runs on a with 4", "it is repeated here", "stops taking this command", "!For 30 days")
}

// 0011, R-7: one that may have clashed and could not be repeated alone is only told that.
func TestStepsUnchecked(t *testing.T) {
	needsSix(t)
	e, q := overlapping(t), t.TempDir()
	e.trun("config", "set", "admission.free_ram_pct", "0").es(t, "however busy this machine is", 0)
	e.clones(map[string]string{
		"pytest.sh": "[ \"$3\" != new ] || [ ! -e " + q + "/busy ] || { echo 'Error: listen EADDRINUSE: address already in use'; echo \"FAILED t.py::t_x - no\"; echo \"1 failed in 0.01s\"; exit 1; }\n" + passes,
		"vitest.sh": ": > " + q + "/busy\nwhile [ ! -e " + q + "/go ]; do sleep 0.05; done\nrm " + q + "/busy\n" + passes,
	}, "one", "two")
	e.launches("two", "pytest", "-n", "auto").es(t, "a long one", 0)
	e.wasLong(2)
	v := e.starts(e.en("one", "--cores", "1", "vitest", "run"))
	e.runs("the one around", q+"/busy")
	e.launches("two", "--max-wait", "1", "pytest", "-n", "auto", "new").es(t, "it clashes and there is no time to repeat it", 1, "4 cores", "Unchecked", "trun --alone", "!trun --cores")
	e.write(q+"/go", "")
	v.ends(t)
	time.Sleep(50 * time.Millisecond)
	e.launches("two", "--cores", "2", "pytest", "-n", "auto", "new").es(t, "it was not the cores", 0, "!The same code")
	e.launches("two", "--dry-run", "pytest", "-n", "auto", "another").es(t, "its runner stays", 0, "up to 4 cores")
}

// 0011, R-8: one that is repeated alone has at most the cores of the first run; and if it goes better with
// fewer, it is the cores, unless there was a sign that it had clashed.
func TestStepsAlone(t *testing.T) {
	needsSix(t)
	for name, c := range map[string]struct {
		others    string // the cores another project has during the first run
		then      string // and during the second one
		fails     string
		cores     string // of its three runs
		says, not string
	}{
		"the cores": {"0", "4", "", "2 4 2", "with 4 cores it fails 1 test, and with 2 cores it passes. For 30 days it gets 2 at most, and so do the new pytest commands of this project.", "!it may be a flaky test"},
		"a clash":   {"0", "4", "echo EADDRINUSE;", "2 4 2", "it clashed with #", "!For 30 days"},
		"as many":   {"3", "0", "", "2 2 2", "it may be a flaky test", "!For 30 days"},
	} {
		t.Run(name, func(t *testing.T) {
			e, q := overlapping(t), t.TempDir()
			e.trun("config", "set", "admission.free_ram_pct", "0").es(t, "however busy this machine is", 0)
			waits := func(f string) string { return "while [ ! -e " + q + "/" + f + " ]; do sleep 0.05; done\n" }
			e.clones(map[string]string{
				"pytest.sh": "echo $TRUN_CORES >> " + q + "/cores\n[ \"$3\" = \"\" ] || [ -e " + q + "/failed ] || { : > " + q + "/runs; " + waits("fail") + ": > " + q + "/failed; " + c.fails + ` echo "FAILED t.py::t_x - no"; echo "1 failed in 0.01s"; exit 1; }` + "\n" + passes,
				"vitest.sh": ": > " + q + "/around\n" + waits("go") + passes,
			}, "one", "two")
			e.launches("two", "pytest", "-n", "auto").es(t, "a long one", 0)
			e.wasLong(2)
			e.trun("true").es(t, "trund is on", 0)
			holds := func(n, until string) *launched {
				if n == "0" {
					return nil
				}
				l := e.starts(e.en(e.dir, "--cores", n, "sh", "-c", ": > "+q+"/holds; "+waits(until)))
				e.runs("another project", q+"/holds")
				return l
			}
			first := holds(c.others, "first")
			v := e.starts(e.en("one", "--cores", "1", "vitest", "run"))
			e.runs("the one around", q+"/around")
			x := e.starts(e.en("two", "pytest", "-n", "auto", "new"))
			e.runs("the first run", q+"/runs")
			e.write(q+"/first", "")
			if first != nil {
				first.ends(t)
			}
			e.write(q+"/fail", "")
			e.repeats("it waits to be repeated")
			second := holds(c.then, "second")
			e.write(q+"/go", "")
			v.ends(t)
			x.ends(t).es(t, "it is repeated", 0, c.says, c.not)
			e.write(q+"/second", "")
			if second != nil {
				second.ends(t)
			}
			if b, _ := os.ReadFile(q + "/cores"); strings.Join(strings.Fields(string(b)), " ") != c.cores {
				t.Errorf("it had %q cores", b)
			}
		})
	}
}
