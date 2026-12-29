package e2e

import (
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

// 0011, CA-1, CA-5, CA-7 and CA-14: one that used up its 2 cores gets 4 the next time, with 4 workers.
func TestStepsClimb(t *testing.T) {
	needsSix(t)
	b := newOne(t, sixCores)
	b.onPath("vitest", `echo "$TRUN_CORES cores: $*"`)
	b.trun("--quiet", "vitest", "run").es(t, "the first time", 0, "2 cores: run --maxWorkers=2")
	b.trun("--dry-run", "vitest", "run").es(t, "it was short", 0, "cores     2", "step      up to 2 cores: no long run has used up 2 yet")
	b.wasLong(2)
	b.trun("--dry-run", "vitest", "run").es(t, "what it would do", 0, "cores     4, all of them taken: what it uses is not known yet with that many", "step      up to 4 cores: it used up 2 the last time", "--maxWorkers=4")
	b.trun("--dry-run", "vitest", "run", "--maxWorkers=2").es(t, "the ones it says", 0, "cores     2", "!step")
	b.trun("--dry-run", "--cores", "2", "vitest", "run").es(t, "the ones it is told", 0, "cores     2", "!step")
	b.trun("--quiet", "vitest", "run").es(t, "the second time", 0, "4 cores: run --maxWorkers=4")
	b.wasLong(3.3)
	b.trun("--quiet", "vitest", "run").es(t, "the third", 0, "4 cores: run --maxWorkers=4")
	b.wasLong(3.3)
	b.trun("--dry-run", "vitest", "run").es(t, "it is known what it uses", 0, "cores     4, expected to use 3.3: the last runs with that many", "step      up to 4 cores: it used 3.3 of 4 the last time")
	b.trun("config", "set", "admission.test_cores_max", "2").es(t, "as before", 0)
	b.trun("--quiet", "vitest", "run").es(t, "no more than 2", 0, "2 cores: run --maxWorkers=2")
	b.trun("config", "set", "admission.test_cores_max", "3").es(t, "it is not one of them", 1, "admission.test_cores_max: 3 is not 2, 4 or 8")
}

// 0011, CA-11: a suite that only fails with more cores.
func TestStepsTooMany(t *testing.T) {
	needsSix(t)
	b := newOne(t, sixCores)
	b.onPath("vitest", `echo "$TRUN_CORES cores"; [ $TRUN_CORES -le 2 ] || { echo "it was too much" >&2; exit 1; }`)
	d := filepath.Join(b.dir, "web")
	b.write(filepath.Join(d, "a.txt"), "the code")
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"-c", "user.name=x", "-c", "user.email=x@x", "commit", "-qm", "one"}} {
		if out, err := exec.Command("git", append([]string{"-C", d}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git: %v %s", err, out)
		}
	}
	in := func(args ...string) output { return runCmd(b.en("web", args...)) }
	in("vitest", "run").es(t, "with 2 it passes", 0, "2 cores")
	b.wasLong(2)
	const notice = "It has never passed with 4 cores. To check whether that is why it fails: trun --cores 2 vitest run"
	in("vitest", "run").es(t, "with 4 it does not", 1, "4 cores", notice)
	time.Sleep(20 * time.Millisecond)
	b.write(filepath.Join(d, "a.txt"), "somebody changes the code")
	in("--cores", "2", "vitest", "run").es(t, "but it is not the same code", 0, "2 cores", "!From now on")
	in("vitest", "run").es(t, "its step stays", 1, "4 cores", notice)
	time.Sleep(20 * time.Millisecond)
	in("--cores", "2", "vitest", "run").es(t, "the same code", 0, "The same code failed with 4 cores: from now on it gets 2.")
	in("vitest", "run").es(t, "the next one", 0, "2 cores", "!from now on")
	in("vitest", "run", "other").es(t, "and a new one of its runner", 0, "2 cores")
	in("--dry-run", "vitest", "run").es(t, "why", 0, "step      up to 2 cores: the same code failed with more, and passed with 2")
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
	a.agent("web", "pytest", "-n", "auto", "breaks").es(t, "it fails there and passes here", 0, "runs on a with 2", "with 4 cores on b it fails 1 test, and here, with 2 cores, it passes. From now on it gets 2 there.", "!stops taking")
	a.agent("web", "pytest", "-n", "auto", "breaks").es(t, "the next one", 0, "runs on b with 2", "!it is repeated")
	a.wasLong(2)
	a.agent("web", "pytest", "-n", "auto", "red").es(t, "another one, that has the step of its runner", 1, "it is repeated here", "as good")
	a.agent("web", "pytest", "-n", "auto", "red").es(t, "it is not repeated any more", 1, "runs on b", "!it is repeated")
}
