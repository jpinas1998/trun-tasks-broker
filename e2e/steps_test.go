package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"trun/internal/history"
)

// More cores for the test suites that use them up (docs/specs/0011-more-cores-for-long-suites.md).

const sixCores = "budget = 6\nconcurrency = 60\ntest_cores_max = 8\nfree_ram_pct = 0\n" // two thirds of 6 are 4

// needsSix: a machine with fewer has no more cores to give than the 2 a test asks for.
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
		x.Measures = &history.Measures{CPUMS: int64(used * 300_000), RanMS: 300_000}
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
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"-c", "user.name=x", "-c", "user.email=x@x", "commit", "-qm", "one"}} {
		if out, err := exec.Command("git", append([]string{"-C", d}, args...)...).CombinedOutput(); err != nil {
			b.t.Fatalf("git: %v %s", err, out)
		}
	}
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
	b.trun("--dry-run", "vitest", "run").es(t, "what it would do", 0, "cores     4, all reserved for it: what it uses is not known yet with 4", "if free   up to 4 cores: it used up 2 the last time", "--maxWorkers=4")
	b.trun("--dry-run", "vitest", "run", "--maxWorkers=2").es(t, "the ones it says", 0, "cores     2", "!if free")
	b.trun("--dry-run", "--cores", "2", "vitest", "run").es(t, "the ones it is told", 0, "cores     2", "!if free")
	b.trun("--quiet", "vitest", "run").es(t, "the second time", 0, "4 cores: run --maxWorkers=4")
	b.wasLong(3.3)
	b.trun("--quiet", "vitest", "run").es(t, "the third", 0, "4 cores: run --maxWorkers=4")
	b.wasLong(3.3)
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
	b.onPath("vitest", `echo "$TRUN_CORES cores"; [ $TRUN_CORES -le 2 ] || { echo "it was too much" >&2; exit 1; }`)
	d := b.repo("web")
	in := func(args ...string) output { return runCmd(b.en("web", args...)) }
	in("vitest", "run").es(t, "with 2 it passes", 0, "2 cores")
	b.wasLong(2)
	const notice = "It has passed with fewer cores, but never with 4 cores. To check whether that is why it fails: trun --cores 2 vitest run"
	in("vitest", "run").es(t, "with 4 it does not", 1, "4 cores", notice)
	time.Sleep(20 * time.Millisecond)
	b.write(filepath.Join(d, "a.txt"), "somebody changes the code")
	in("--cores", "2", "vitest", "run").es(t, "but it is not the same code", 0, "2 cores", "!The same code")
	in("vitest", "run").es(t, "its step stays", 1, "4 cores", notice)
	time.Sleep(20 * time.Millisecond)
	in("--cores", "2", "vitest", "run").es(t, "the same code", 0, "The same code failed with 4 cores. For 30 days it gets 2 at most, and so do the new vitest commands of this project. To give it more: trun --cores 4 vitest run")
	in("vitest", "run").es(t, "the next one", 0, "2 cores", "!The same code")
	in("vitest", "run", "other").es(t, "and a new one of its runner", 0, "2 cores")
	in("--dry-run", "vitest", "run").es(t, "why", 0, "if free   up to 2 cores: it went worse with more than 2; it stays there until ")
}

// 0011, R-7: one that fails with any number of cores is told once how to check it, and not again until
// the code changes.
func TestStepsAlwaysFails(t *testing.T) {
	needsSix(t)
	b := newOne(t, sixCores)
	b.onPath("vitest", `echo "$TRUN_CORES cores"; [ "$2" != broken ] || { echo "it is broken" >&2; exit 1; }`)
	d := b.repo("web")
	if err := os.Chtimes(filepath.Join(d, "a.txt"), time.Now(), time.Now().Add(-time.Hour)); err != nil { // nobody touches it
		t.Fatal(err)
	}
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
	a.agent("web", "pytest", "-n", "auto", "red").es(t, "another one, that has the step of its runner", 1, "it is repeated here", "as good")
	a.agent("web", "pytest", "-n", "auto", "red").es(t, "it is not repeated any more", 1, "runs on b", "!it is repeated")
}

// 0011, R-7: one that failed on two machines and then passes with fewer cores on one of them gets fewer
// on both.
func TestRemoteStepsOnBoth(t *testing.T) {
	needsSix(t)
	h, a := sharing(t, "a", "b")
	for _, m := range h.eq {
		for k, v := range map[string]string{"budget": "6", "test_cores_max": "8", "free_ram_pct": "0"} {
			m.trun("config", "set", "admission."+k, v).es(t, k, 0)
		}
	}
	a.project("web", map[string]string{"pytest.sh": `echo "runs on $MACHINE with $TRUN_CORES: $*"
[ "$3" != breaks ] || [ $TRUN_CORES -le 2 ] || { echo "FAILED t.py::t_x - no"; echo "1 failed in 0.01s"; exit 1; }
` + passes})
	for _, where := range []string{"a", "b"} {
		a.agent("web", "--host", where, "pytest", "-n", "auto").es(t, "a long one on "+where, 0, "with 2: -n 2")
		a.wasLong(2)
	}
	a.until("both can give it 4", 15*time.Second, func() bool {
		return strings.Contains(a.agent("web", "--dry-run", "--host", "b", "pytest", "-n", "auto", "breaks").err, "up to 4 cores") && strings.Contains(a.agent("web", "--dry-run", "--host", "a", "pytest", "-n", "auto", "breaks").err, "up to 4 cores")
	})
	a.agent("web", "pytest", "-n", "auto", "breaks").es(t, "with 4 on both", 1, "runs on a with 4", "trun --cores 2 pytest -n auto breaks", "!To check it here")
	time.Sleep(20 * time.Millisecond)
	a.agent("web", "--cores", "2", "pytest", "-n", "auto", "breaks").es(t, "and with 2", 0, "The same code failed with 4 cores on a, b. For 30 days it gets 2 at most there")
	for _, where := range []string{"a", "b"} {
		a.agent("web", "--host", where, "pytest", "-n", "auto", "breaks").es(t, "the next one on "+where, 0, "runs on "+where+" with 2")
	}
}

// 0011, R-7: what says nothing of the cores: a program that was missing, and one failure of a suite that
// had already passed with as many.
func TestStepsNotTheCores(t *testing.T) {
	needsSix(t)
	b := newOne(t, sixCores)
	b.onPath("vitest", `echo "$TRUN_CORES cores"; [ ! -f broken ] || { echo "it is broken" >&2; exit 1; }`)
	d := b.repo("web")
	in := func(args ...string) output { return runCmd(b.en("web", args...)) }
	in("vitest", "run").es(t, "with 2", 0, "2 cores")
	b.wasLong(2)
	bin := filepath.Join(b.dir, "bin")
	if err := os.Rename(filepath.Join(bin, "vitest"), filepath.Join(bin, "away")); err != nil {
		t.Fatal(err)
	}
	in("vitest", "run", "missing").es(t, "it is not there", 127, "!trun --cores")
	if err := os.Rename(filepath.Join(bin, "away"), filepath.Join(bin, "vitest")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	in("--cores", "2", "vitest", "run", "missing").es(t, "now it is", 0, "2 cores", "!The same code")

	in("vitest", "run").es(t, "it passes with 4", 0, "4 cores")
	b.wasLong(4)
	b.write(filepath.Join(d, "broken"), "")
	in("vitest", "run").es(t, "it fails once", 1, "4 cores", "!trun --cores")
	if err := os.Remove(filepath.Join(d, "broken")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	in("--cores", "2", "vitest", "run").es(t, "and then it passes with 2", 0, "2 cores", "!The same code")
	in("vitest", "run").es(t, "its step stays", 0, "4 cores")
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
	a.agent("web", "pytest", "-n", "auto", "skips").es(t, "with 2 on both", 0, "runs on a with 2", "stops taking")
	a.agent("web", "pytest", "-n", "auto", "skips").es(t, "it no longer goes", 0, "runs on a", "!it is repeated")
}
