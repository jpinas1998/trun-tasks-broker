package e2e

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"trun/core/history"
)

// What each job waited and used (docs/specs/0005-measure-the-split.md).

func (b *bench) summary() (s history.Summary) {
	b.t.Helper()
	r := b.trun("stats", "--summary", "--json")
	if err := json.Unmarshal([]byte(r.out), &s); err != nil {
		b.t.Fatalf("summary: %v\n%s%s", err, r.out, r.err)
	}
	return s
}

// row of the table of a project.
func (b *bench) row(repo string) history.Row {
	b.t.Helper()
	var rs []history.Row
	r := b.trun("stats", "--json")
	if err := json.Unmarshal([]byte(r.out), &rs); err != nil {
		b.t.Fatalf("stats: %v\n%s%s", err, r.out, r.err)
	}
	for _, x := range rs {
		if x.Repo == repo {
			return x
		}
	}
	b.t.Fatalf("there is no row of %s:\n%s", repo, r.out)
	return history.Row{}
}

func share(ss []history.Share, what string) (r history.Share) {
	for _, s := range ss {
		if string(s.Cause) == what || s.Reason != "" && s.Reason == what {
			return s
		}
	}
	return r
}

func near(t *testing.T, what string, is, want, margin float64) {
	t.Helper()
	if math.Abs(is-want) > margin {
		t.Errorf("%s: %.1f, and it should be %.1f", what, is, want)
	}
}

// oneByOne makes the scripts of a folder wait for each other, as its project may declare (0016, R-3).
func (b *bench) oneByOne(dir string) {
	b.t.Helper()
	b.write(filepath.Join(b.dir, dir, ".trun.toml"), "[uses]\nscript = [\"common\"]\n")
}

// holds launches a job that ends when it is told to, and waits until it runs.
func (b *bench) holds(dir string, args ...string) (end func()) {
	b.t.Helper()
	mark := filepath.Join(b.t.TempDir(), "go")
	c := b.en(dir, append(args, "sh", "-c", "echo > "+mark+"-on; while [ ! -f "+mark+" ]; do sleep 0.05; done")...)
	if err := c.Start(); err != nil {
		b.t.Fatal(err)
	}
	b.until("it holds the cores", 10*time.Second, func() bool { _, err := os.Stat(mark + "-on"); return err == nil })
	return func() { b.write(mark, ""); _ = c.Wait() }
}

func (b *bench) queued(n int) {
	b.t.Helper()
	b.until(fmt.Sprintf("%d in the queue", n), 10*time.Second, func() bool { return len(b.state().Queue) == n })
}

func (b *bench) kills() {
	b.t.Helper()
	pid, _ := strconv.Atoi(regexp.MustCompile(`"pid": (\d+)`).FindStringSubmatch(b.trun("status", "--json").out)[1])
	syscall.Kill(pid, syscall.SIGKILL)
}

// CA-1: one that leaves the queue is counted apart, here and on the others.
func TestStatsLeft(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	a.oneByOne("p")
	end := a.holds("p", "--local", "--cores", "1")
	gone := a.en("p", "--local", "--cores", "1", "sh", "-c", "sleep 0")
	gone.Start()
	a.queued(1)
	time.Sleep(3 * time.Second)
	gone.Process.Signal(syscall.SIGINT)
	gone.Wait()
	end()
	for n, e := range c.eq {
		e.until(n+" knows it", 10*time.Second, func() bool { return e.summary().Now.Jobs == 2 })
		p := e.summary().Now
		w := share(p.Causes, "resource")
		if p.Left != 1 || w.ID != 1 || w.Jobs != 1 || w.From != a.relaunched("a").Key {
			t.Errorf("%s: %+v", n, p)
		}
		near(t, n+": resource", w.S, 3, 1)
		if r := e.row("p"); r.Runs != 1 || r.Left != 1 {
			t.Errorf("%s: %+v", n, r)
		}
	}
	a.trun("stats").es(t, "what a person reads", 0, "2, 1 left without starting", "another job uses the same", "#1 of a", "there are not enough jobs yet", "RESERVED")
}

// CA-2: whatever happens to trund right after admitting a job, the others know how it ended.
func TestStatsRestart(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	b := c.eq["b"]
	n := 6
	if s := os.Getenv("TRUN_RESTARTS"); s != "" { // by hand, many more
		n, _ = strconv.Atoi(s)
	}
	for i := range n {
		mark := filepath.Join(a.dir, fmt.Sprintf("on-%d", i))
		x := a.en("p", "--local", "sh", "-c", "echo > "+mark+"; sleep 1; exit 3")
		x.Start()
		a.until("it starts", 10*time.Second, func() bool { _, err := os.Stat(mark); return err == nil })
		if i%2 == 0 {
			a.shutDown()
		} else {
			a.kills()
		}
		x.Wait()
		if c := x.ProcessState.ExitCode(); c != 3 {
			t.Errorf("exit %d", c)
		}
		a.trun("status")
	}
	b.until("b knows all of them", 15*time.Second, func() bool { return b.summary().Now.Jobs == n })
	if r := b.row("p"); r.Runs != n || r.FailuresPct != 100 {
		t.Errorf("%+v", r)
	}
	if s := reads(filepath.Join(a.home, "daemon.log")); strings.Contains(s, "could not be saved") {
		t.Errorf("%s", s)
	}
}

// CA-3: the ones in the queue are the same ones after a restart.
func TestStatsQueueRestart(t *testing.T) {
	t.Parallel()
	b := newOne(t, "budget = 2\n")
	b.oneByOne("p")
	end := b.holds("p", "--cores", "1")
	var cs []*exec.Cmd
	for i := range 3 {
		x := b.en("p", "--cores", "1", "sh", "-c", fmt.Sprintf("sleep 0; echo %d $TRUN_JOB >> %s/ids", i+2, b.dir))
		x.Start()
		b.queued(i + 1)
		cs = append(cs, x)
	}
	t0 := time.Now()
	time.Sleep(2 * time.Second)
	b.kills()
	b.queued(3)
	b.until("the one running is back", 10*time.Second, func() bool { return strings.Contains(b.state().Queue[0].Reason, "waits for #1 (script)") })
	time.Sleep(2 * time.Second)
	b.shutDown()
	b.queued(3)
	end()
	for _, x := range cs {
		x.Wait()
	}
	d := time.Since(t0).Seconds()
	ids := strings.Fields(strings.ReplaceAll(reads(filepath.Join(b.dir, "ids")), " ", "=")) // in any order
	if slices.Sort(ids); !slices.Equal(ids, []string{"2=2", "3=3", "4=4"}) {
		t.Errorf("their numbers: %v", ids)
	}
	b.until("all closed", 5*time.Second, func() bool { return b.summary().Now.Queued == 0 })
	p := b.summary().Now
	if p.Jobs != 4 || p.Left != 0 {
		t.Errorf("%+v", p)
	}
	near(t, "the wait of the three", p.WaitS, 3*d, 3)
	sum := 0.0
	for _, c := range p.Causes {
		sum += c.S
	}
	near(t, "the causes add up", sum, p.WaitS, 0.1)
	if share(p.Causes, "stopped").S == 0 || share(p.Causes, "resource").S < 5 {
		t.Errorf("%+v", p.Causes)
	}
	if r := b.row("p"); r.Runs != 4 || r.FailuresPct != 0 {
		t.Errorf("%+v", r)
	}

	// It does not come back: somebody has the lock.
	end = b.holds("p", "--cores", "1")
	x := b.en("p", "--cores", "1", "sh", "-c", "sleep 0; echo $TRUN_JOB > "+b.dir+"/alone")
	x.Start()
	b.queued(1)
	time.Sleep(time.Second)
	b.shutDown()
	f, err := os.Create(filepath.Join(b.home, "trund.lock"))
	if err != nil {
		t.Fatal(err)
	}
	b.until("the lock", 5*time.Second, func() bool { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil })
	x.Wait()
	f.Close()
	end()
	if s := strings.TrimSpace(reads(filepath.Join(b.dir, "alone"))); s != "6" {
		t.Errorf("without trund it is #%s", s)
	}
	b.until("all closed again", 5*time.Second, func() bool { p := b.summary().Now; return p.Jobs == 6 && p.Queued == 0 })
	if p := b.summary().Now; p.Left != 0 || p.WaitS < 3*d+0.5 {
		t.Errorf("%+v", p)
	}
}

// CA-4 and CA-7: each second goes to its cause, and what is wasted, to its reason.
func TestStatsCauses(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	a.oneByOne("p")
	same := a.holds("p", "--local", "--cores", "1") // #1
	other := a.holds("q", "--local", "--cores", "1")
	x := a.en("p", "--local", "--reason", "one", "--cores", "1", "sleep", "0")
	x.Start()
	a.queued(1)
	time.Sleep(4 * time.Second)
	a.trun("config", "set", "admission.budget", "1").es(t, "less budget", 0) // what the first one frees is no longer there
	same()
	time.Sleep(3 * time.Second)
	other()
	x.Wait()
	a.trun("config", "set", "admission.budget", "3").es(t, "as before", 0)
	p := a.summary().Now
	w := share(p.Causes, "resource")
	near(t, "resource", w.S, 4, 1)
	near(t, "cores", share(p.Causes, "cores").S, 3, 1)
	if w.ID != 1 || w.From != a.relaunched("a").Key {
		t.Errorf("it waited for %+v", w)
	}

	// This one is full and the other one has them all free, also if it asks for more than it has.
	full := a.holds("q", "--local", "--cores", "3")
	x = a.en("p", "--local", "--reason", "uses localhost:3000", "--cores", "4", "true")
	x.Start()
	a.queued(1)
	time.Sleep(3 * time.Second)
	full()
	x.Wait()
	near(t, "with room", share(a.summary().Now.WithRoom, "can only run where it was launched: uses localhost:3000").S, 3, 1)

	// Both of them full: nothing is wasted.
	full, there := a.holds("q", "--local", "--cores", "3"), c.eq["b"].holds("r", "--local", "--cores", "3")
	a.until("a sees b full", 5*time.Second, func() bool { e := a.state(); return e.Machines[0].InUse+e.Machines[1].InUse == 6 })
	x = a.en("p", "--local", "--reason", "nothing free", "--cores", "1", "true")
	x.Start()
	a.queued(1)
	time.Sleep(2 * time.Second)
	full()
	x.Wait()
	near(t, "with nothing free", share(a.summary().Now.WithRoom, "can only run where it was launched: nothing free").S, 0, 0.5)

	// It waits for one that uses the same, with free cores here.
	same = a.holds("p", "--local", "--cores", "1")
	before := share(a.summary().Now.WithRoom, "uses the same as another job").S
	x = a.en("p", "--local", "--cores", "1", "sleep", "0")
	x.Start()
	a.queued(1)
	time.Sleep(3 * time.Second)
	same()
	x.Wait()
	there()
	near(t, "the same", share(a.summary().Now.WithRoom, "uses the same as another job").S-before, 3, 1)
}

// CA-5: the time queued to be repeated is wait, and not part of how long it takes.
func TestStatsRepeated(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	for _, n := range []string{"one", "two"} {
		a.project(n, map[string]string{"pytest.sh": `[ $MACHINE = a ] || { sleep 3; echo "FAILED t.py::t_db - no database"; echo "1 failed in 0.01s"; exit 1; }
` + passes})
	}
	full := a.holds("q", "--local", "--cores", "3")
	r := make(chan output, 1)
	go func() { r <- a.agent("one", "pytest") }()
	a.until("it runs on b", 10*time.Second, func() bool { return len(a.state().Running) == 2 }) // it is also queued before that
	a.queued(1)
	time.Sleep(3 * time.Second)
	full()
	(<-r).es(t, "repeated", 0, "1 passed")
	p := a.summary().Now
	near(t, "the wait", p.WaitS, 3, 1)
	if p.Away != 1 || p.Repeated != 1 || len(p.RepeatedFor) != 1 || p.RepeatedFor[0].What != history.WorseThere {
		t.Errorf("%+v", p)
	}
	full = a.holds("q", "--local", "--cores", "3")
	out := a.agent("two", "--max-wait", "4", "pytest")
	out.es(t, "it runs out", 1, "1 failed")
	full()
	x := a.row("two")
	near(t, "how long it took", x.MeanS, out.d.Seconds()-4, 1)
	near(t, "its wait", x.WaitS, 4, 1)
	b := c.eq["b"]
	b.until("b knows it", 10*time.Second, func() bool { return b.summary().Now.Jobs == 4 })
	if x, y := fmt.Sprintf("%+v", a.summary().Now), fmt.Sprintf("%+v", b.summary().Now); x != y {
		t.Errorf("they do not say the same:\n%s\n%s", x, y)
	}
	// CA-11: what it ran was not valid, and its cores count there all the same.
	for _, m := range b.summary().Machines {
		if m.Name == "b" && m.UsedPct <= 0 {
			t.Errorf("%+v", m)
		}
	}
}

// CA-6: what is the fault of a machine that does not answer, and what is the pause.
func TestStatsReply(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	for _, e := range c.eq {
		e.trun("config", "set", "admission.admit_spacing_s", "1.5").es(t, "the pause", 0)
	}
	var cs []*exec.Cmd
	for _, n := range []string{"p1", "p2", "p3"} {
		a.project(n, map[string]string{"pytest.sh": "sleep 1\n" + passes})
	}
	time.Sleep(1600 * time.Millisecond)
	for _, n := range []string{"p1", "p2", "p3"} {
		x := a.en(n, "--cores", "1", "pytest")
		x.Start()
		cs = append(cs, x)
	}
	for _, x := range cs {
		x.Wait()
	}
	p := a.summary().Now
	near(t, "pause", share(p.Causes, "pause").S, 4.5, 1.5)
	if s := share(p.Causes, "reply").S; s > 1 || p.WithRoomS > 1 || p.Away != 3 {
		t.Errorf("%.1f s of reply: %+v", s, p)
	}
	time.Sleep(1600 * time.Millisecond)
	c.eq["b"].wifi.freeze(true)
	r := a.launches("p1", "--cores", "1", "pytest")
	c.eq["b"].wifi.freeze(false)
	r.es(t, "it runs here", 0)
	got, last := share(a.summary().Now.Causes, "reply").S, a.state().Recent[0]
	ran := last.End.Sub(last.Start) // more than its second, if the machine is busy
	near(t, "reply", got-share(p.Causes, "reply").S, (r.d - ran).Seconds(), 1.5)
	if got < 2 {
		t.Errorf("%.1f s of reply in %s", got, r.d)
	}
}

const spins = `import os, time
child = os.fork()
data = None if child == 0 else b"x" * (500 << 20)
while time.process_time() < 6: pass
if child: os.wait()
`

// CA-8: the CPU of the whole tree and its memory, here and there.
func TestStatsUse(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	for _, n := range []string{"here", "there", "short"} {
		a.project(n, map[string]string{".trun.toml": "[profile.script]\noutputs = []\n", "spin.py": spins, "x.sh": "exec python3 spin.py\n"})
	}
	x := a.en("here", "--local", "--cores", "2", "sh", "x.sh")
	x.Start()
	a.launches("there", "--host", "b", "--cores", "2", "sh", "x.sh").es(t, "there", 0)
	x.Wait()
	for _, n := range []string{"here", "there"} {
		r := a.row(n)
		if r.UsedHours == nil {
			t.Fatalf("%s: not measured: %+v", n, r)
		}
		near(t, n+": CPU", *r.UsedHours*3600, 13, 2)
		if r.MaxRAMMB < 450 || r.MaxRAMMB > 600 {
			t.Errorf("%s: %d MB", n, r.MaxRAMMB)
		}
	}
	a.launches("short", "--local", "sh", "-c", "sleep 0.5").es(t, "short", 0)
	if r := a.row("short"); r.MaxRAMMB != 0 {
		t.Errorf("one of half a second: %+v", r)
	}
	if s := a.trun("stats").out; !regexp.MustCompile(`(?m)^short .* –$`).MatchString(s) {
		t.Errorf("it is not said that it is not measured:\n%s", s)
	}
	// Cut short: the system does not count its child.
	b := c.eq["b"]
	b.write(filepath.Join(b.dir, "cut", "spin.py"), "import time\nwhile time.process_time() < 5: pass\nopen('spun', 'w').write('1')\ntime.sleep(60)\n")
	y := b.en("cut", "--local", "sh", "-c", "python3 spin.py; true")
	y.Start()
	b.until("it has used it", 60*time.Second, func() bool { _, err := os.Stat(filepath.Join(b.dir, "cut", "spun")); return err == nil })
	y.Process.Signal(syscall.SIGINT)
	y.Wait()
	if r := b.row("cut"); r.UsedHours == nil || *r.UsedHours*3600 < 5 || *r.UsedHours*3600 > 7 {
		t.Errorf("cut short: %+v", r)
	}
}

// CA-9: a history from the earlier version. TRUN_OLD_BIN is its program, as in TestOldVersion.
func TestStatsEarlier(t *testing.T) {
	old := os.Getenv("TRUN_OLD_BIN")
	if old == "" {
		t.Skip("TRUN_OLD_BIN is not set")
	}
	t.Parallel()
	b := newOne(t, "budget = 2\n")
	b.env = append(b.env, "TRUN_SIN_SERVICIO=1")
	b.bin = old
	b.write(filepath.Join(b.home, "config.toml"), fmt.Sprintf("[admision]\ncpu_high = 100\ncpu_low = 100\npresupuesto = 2\n[panel]\npuerto = %d\n", freePort(t)))
	b.trun("--cores", "2", "sh", "-c", "sleep 1; exit 3").es(t, "with the earlier one", 3)
	var before []map[string]any
	if err := json.Unmarshal([]byte(b.trun("stats", "--json").out), &before); err != nil || len(before) != 1 {
		t.Fatal(err, before)
	}
	b.shutDown()
	b.bin = binary
	var now []map[string]any
	r := b.trun("stats", "--json")
	if err := json.Unmarshal([]byte(r.out), &now); err != nil || len(now) != 1 {
		t.Fatalf("%v %+v", err, r)
	}
	for was, is := range map[string]string{"proyecto": "project", "repo": "repo", "runner": "runner", "ejecuciones": "runs", "media_s": "mean_s",
		"maximo_s": "max_s", "fallos_pct": "failures_pct", "horas_cpu": "cpu_hours", "espera_media_s": "mean_wait_s"} {
		if x, y := before[0][was], now[0][is]; x == nil || x != y {
			t.Errorf("%s was %v and %s is %v", was, x, is, y)
		}
	}
	if _, ok := now[0]["cpu_used_h"]; ok {
		t.Errorf("it was not measured: %v", now[0])
	}
	b.trun("stats").es(t, "what a person reads", 0, "Nothing has been measured yet", "–")
	if s := b.summary(); s.Now.Jobs != 0 || !s.MeasuredSince.IsZero() {
		t.Errorf("%+v", s)
	}
}

// CA-16: 50 jobs of 5 projects at once, with the pause that comes by default. What this machine
// has is fixed, so that it is the same on any of them: 4 cores and the CPU never held back. The
// first ones last long enough for five to coincide if the budget did not count.
func TestLoad(t *testing.T) {
	b := newOne(t, "[admission]\nbudget = 4\ncpu_high = 100\ncpu_low = 100\n")
	b.trun("true")
	const n = 50
	t0 := time.Now()
	launched := make([]time.Time, n)
	cs := make([]*exec.Cmd, n)
	for i := range n {
		lasts := "0.1"
		if i < 20 {
			lasts = "7.5"
		}
		cs[i] = b.en(fmt.Sprintf("p%d", i%5), "--cores", "1", "sh", "-c", fmt.Sprintf("echo $TRUN_JOB > %[1]s/began-%[2]d; sleep %[3]s; : > %[1]s/ended-%[2]d", b.dir, i, lasts))
		launched[i] = time.Now()
		if err := cs[i].Start(); err != nil {
			t.Fatal(err)
		}
	}
	for i, c := range cs {
		if err := c.Wait(); err != nil {
			t.Errorf("job %d: %v", i, err)
		}
	}
	if d := time.Since(t0); d > 120*time.Second {
		t.Errorf("they take %s", d)
	}
	p := b.summary().Now
	b.shutDown()
	t.Setenv("TRUN_HOME", b.home)
	h, err := history.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer h.Shut()
	at := func(name string, i int) time.Time {
		f, err := os.Stat(filepath.Join(b.dir, fmt.Sprintf("%s-%d", name, i)))
		if err != nil {
			t.Fatal(err)
		}
		return f.ModTime()
	}
	most, off := 0, make([]float64, n)
	for i := range n {
		began := at("began", i)
		together := 0
		for o := range n {
			if !at("began", o).After(began) && at("ended", o).After(began) {
				together++
			}
		}
		most = max(most, together)
		id, _ := strconv.Atoi(strings.TrimSpace(reads(filepath.Join(b.dir, fmt.Sprintf("began-%d", i)))))
		x, err := h.One(id)
		if err != nil || x == nil || x.Measures == nil {
			t.Fatalf("job %d: %v %+v", i, err, x)
		}
		waited, outside := x.Measures.Wait("").Seconds(), began.Sub(launched[i]).Seconds()
		off[i] = math.Abs(waited - outside)
		// With the machine loaded, a program that has been let in may take more than 1 s to start: it is not wait.
		starts := min(max(began.Sub(x.StartedAt).Seconds(), 0), 5)
		near(t, fmt.Sprintf("the wait of job %d, which took %.1f s to start once admitted", i, starts), waited, outside-starts, 1)
	}
	if slices.Sort(off); off[n/2] > 1 { // and most of them, without leaving anything out
		t.Errorf("half of them are more than %.2f s off", off[n/2])
	}
	if most != 4 {
		t.Errorf("%d at once, with 4 cores", most)
	}
	sum := 0.0
	for _, c := range p.Causes {
		sum += c.S
	}
	near(t, "the causes add up to the wait", sum, p.WaitS, 0.1)
	if p.Jobs != n+1 || p.Left != 0 {
		t.Errorf("%+v", p)
	}
	t.Logf("%s, %d at once, %.0f s of wait and at most %.2f s of difference: %+v", time.Since(t0).Round(time.Second), most, p.WaitS, off[n-1], p.Causes)
}
