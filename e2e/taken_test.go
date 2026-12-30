package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"trun/internal/history"
	"trun/internal/plan"
)

// What each job takes from the budget (docs/specs/0009-reserve-what-is-used.md).

// nowTaken is what is taken of each machine, and what each running job takes and was granted.
func (b *bench) nowTaken() (machines map[string]plan.Tenths, jobs map[string][2]plan.Tenths, reasons []string) {
	b.t.Helper()
	var e struct {
		Machines []struct {
			Name  string
			Taken plan.Tenths `json:"cores_taken"`
			Jobs  []struct {
				CommandLine string      `json:"command_line"`
				Cores       int         `json:"cores"`
				Takes       plan.Tenths `json:"cores_taken"`
			} `json:"running_jobs"`
		}
		Queue []struct{ Reason string }
	}
	r := b.trun("status", "--json")
	if err := json.Unmarshal([]byte(r.out), &e); err != nil {
		b.t.Fatalf("status: %v\n%s%s", err, r.out, r.err)
	}
	machines, jobs = map[string]plan.Tenths{}, map[string][2]plan.Tenths{}
	for _, m := range e.Machines {
		machines[m.Name] = m.Taken
		for _, j := range m.Jobs {
			jobs[j.CommandLine] = [2]plan.Tenths{j.Takes, plan.Cores(j.Cores)}
		}
	}
	for _, q := range e.Queue {
		reasons = append(reasons, q.Reason)
	}
	return machines, jobs, reasons
}

// taken here, where there is only this machine.
func (b *bench) taken() plan.Tenths {
	b.t.Helper()
	ms, _, _ := b.nowTaken()
	for _, n := range ms {
		return n
	}
	return 0
}

// each goes through the history of here, with its trund stopped.
func (b *bench) each(f func(*history.DB, *history.Job)) {
	b.t.Helper()
	b.shutDown()
	b.t.Setenv("TRUN_HOME", b.home)
	d, err := history.Open()
	if err != nil {
		b.t.Fatal(err)
	}
	defer d.Shut()
	for id := 1; ; id++ {
		x, err := d.One(id)
		if err != nil {
			b.t.Fatal(err)
		}
		if x == nil {
			return
		}
		f(d, x)
	}
}

// uses rewrites what the jobs so far used, as if they had really needed those cores.
func (b *bench) uses(cores float64) {
	b.t.Helper()
	b.each(func(d *history.DB, x *history.Job) {
		if x.Measures == nil || x.Measures.CPUMS == 0 || x.Measures.RanMS == 0 {
			b.t.Fatalf("not measured: %+v", x)
		}
		x.Measures.CPUMS, x.Measures.InvalidMS = int64(cores*float64(x.Measures.RanMS)), 0
		if err := d.Save(x); err != nil {
			b.t.Fatal(err)
		}
	})
}

// waits launches a test that uses hardly anything and does not end until it is told to. The command
// is the same each time: trun knows it from the second one on.
func (b *bench) waits(dir string, args ...string) (c *exec.Cmd, end func()) {
	b.t.Helper()
	b.tests(dir, "echo $TRUN_CORES >> cores\nwhile [ ! -f go ]; do sleep 0.05; done\n")
	c = b.en(dir, append(args, "pytest")...)
	if err := c.Start(); err != nil {
		b.t.Fatal(err)
	}
	return c, func() { b.write(filepath.Join(b.dir, dir, "go"), ""); _ = c.Wait() }
}

// tests makes pytest be a script of the folder: several of the same one can run at once.
func (b *bench) tests(dir, script string) {
	b.t.Helper()
	b.onPath("pytest", "exec sh ./pytest.sh")
	b.write(filepath.Join(b.dir, dir, "pytest.sh"), script)
}

func (b *bench) onPath(name, script string) {
	b.t.Helper()
	bin := filepath.Join(b.dir, "bin")
	b.write(filepath.Join(bin, name), "#!/bin/sh\n"+script+"\n")
	if p := "PATH=" + bin + ":" + os.Getenv("PATH"); !slices.Contains(b.env, p) {
		b.env = append(b.env, p)
	}
}

// known leaves two runs of that same test, which last a second and use hardly anything.
func (b *bench) known(dir string, args ...string) {
	b.t.Helper()
	for range 2 {
		_, end := b.waits(dir, args...)
		time.Sleep(1200 * time.Millisecond)
		end()
		if err := os.Remove(filepath.Join(b.dir, dir, "go")); err != nil {
			b.t.Fatal(err)
		}
	}
}

func (b *bench) untilTaken(what string, n float64) {
	b.t.Helper()
	b.until(fmt.Sprintf("%s: %.1f cores taken", what, n), 15*time.Second, func() bool { return b.taken() == plan.TenthsOf(n) })
}

// CA-1: what it is expected to use fits, so it gets in with all the cores it asks for.
func TestTakenFits(t *testing.T) {
	b := newOne(t, "budget = 4\nconcurrency = 60\n")
	b.known("known", "--cores", "2")
	b.uses(0.8)
	free := b.holds("other", "--cores", "3")
	b.untilTaken("the other one", 3)
	contains(t, runCmd(b.en("known", "--dry-run", "--cores", "2", "pytest")).err, "cores     2, expected to use 0.8: its last runs")
	c, end := b.waits("known", "--cores", "2")
	b.untilTaken("both", 3.8)
	_, jobs, _ := b.nowTaken()
	if got := jobs["pytest"]; got != [2]plan.Tenths{8, 20} {
		t.Errorf("it takes %v of what it was granted, %v", got[0], got[1])
	}
	s := b.trun("status").out
	contains(t, s, "cores 3.8 of 4", "2 cores, about 0.8")
	if strings.Contains(s, "CPUQuota=300%") { // the system limits it by what it was granted, not by what it takes
		contains(t, s, "2 cores, about 0.8 · CPUQuota=200%")
	}
	end()
	free()
	if c.ProcessState.ExitCode() != 0 {
		t.Errorf("exit %d", c.ProcessState.ExitCode())
	}
	if s := reads(filepath.Join(b.dir, "known", "cores")); s != "2\n2\n2\n" {
		t.Errorf("its workers: %q", s)
	}
}

// R-2 and R-8: a command that nobody has seen takes what the ones of its runner used in that project; and
// one that asks for more than the budget, what it used with all of it.
func TestTakenByRunner(t *testing.T) {
	b := newOne(t, "budget = 4\nconcurrency = 60\n")
	b.tests("api", "sleep 0.05")
	in := func(args ...string) output { return runCmd(b.en("api", args...)) }
	for i := range 5 {
		in("--cores", "2", "pytest", strconv.Itoa(i)).es(t, "one of the five", 0)
	}
	for range 2 {
		in("--cores", "8", "pytest", "big").es(t, "one that asks for more than there is", 0)
	}
	b.uses(0.9)
	in("--dry-run", "--cores", "2", "pytest", "new").es(t, "a new one", 0, "cores     2, expected to use 0.9: pytest in this project")
	in("--dry-run", "--cores", "8", "pytest", "big").es(t, "the big one", 0, "cores     4, expected to use 0.9: its last runs")
	runCmd(b.en("other", "--dry-run", "--cores", "2", "pytest")).es(t, "in another project", 0, "cores     2, all reserved for it: what it uses is not known yet")
}

// CA-6 and CA-12: with "asked" it takes what it asks for, as before; the ones in the queue notice
// the change, the ones running keep what they took, and so they do when trund restarts.
func TestTakenSetting(t *testing.T) {
	t.Parallel()
	b := newOne(t, "budget = 2\nconcurrency = 60\nreserve = \"asked\"\n")
	b.known("known")
	b.known("later")
	x, endX := b.waits("known", "--cores", "1")
	b.untilTaken("as before", 1)
	b.trun("config", "set", "admission.reserve", "used").es(t, "back to used", 0)
	y, endY := b.waits("known", "--cores", "1")
	b.untilTaken("the first one keeps what it took", 1.5)
	b.trun("config", "set", "admission.reserve", "asked").es(t, "asked", 0)
	z, endZ := b.waits("later", "--cores", "1")
	b.queued(1)
	if _, _, why := b.nowTaken(); len(why) != 1 || !strings.Contains(why[0], "not enough cores free on") || !strings.Contains(why[0], "1.5 of 2 taken") {
		t.Errorf("it waits because of %q", why)
	}
	b.trun("config", "set", "admission.reserve", "used").es(t, "used again", 0)
	b.untilTaken("the one in the queue gets in", 2)
	b.kills()
	b.untilTaken("after restarting, the same", 2)
	if _, jobs, _ := b.nowTaken(); len(jobs) == 0 {
		t.Error("none is running")
	}
	endX()
	b.untilTaken("without them", 0.5)
	endY()
	endZ()
	b.untilTaken("none", 0)
	for _, c := range []*exec.Cmd{x, y, z} {
		if c.ProcessState.ExitCode() != 0 {
			t.Errorf("exit %d", c.ProcessState.ExitCode())
		}
	}
	var byUse []bool // the first of the three began with "asked", and what is noted outlives a restart
	var s struct {
		Recent []struct {
			ByUse bool `json:"by_use"`
		}
	}
	if err := json.Unmarshal([]byte(b.trun("status", "--json").out), &s); err != nil {
		t.Fatal(err)
	}
	for _, x := range s.Recent {
		byUse = append(byUse, x.ByUse)
	}
	if len(byUse) < 3 || !slices.Equal(byUse[:3], []bool{true, true, false}) {
		t.Errorf("by use: %v", byUse)
	}
	if r := b.trun("config", "set", "admission.reserve", "half"); r.code == 0 {
		t.Error("it accepts a value that does not exist")
	}
}

// CA-9: 50 jobs at once, known to use hardly anything: more of them run at once than the cores of
// the budget, and never more than twice as many.
func TestTakenMany(t *testing.T) {
	t.Parallel()
	b := newOne(t, "budget = 3\nconcurrency = 60\n")
	b.tests("p", ": > began-$TRUN_JOB; sleep 1.2; : > ended-$TRUN_JOB\n")
	for range 2 {
		runCmd(b.en("p", "--cores", "1", "pytest")).es(t, "so that it is known", 0)
	}
	const n = 50
	cs := make([]*exec.Cmd, n)
	for i := range n {
		cs[i] = b.en("p", "--cores", "1", "pytest")
		if err := cs[i].Start(); err != nil {
			t.Fatal(err)
		}
	}
	for i, c := range cs {
		if err := c.Wait(); err != nil {
			t.Errorf("job %d: %v", i, err)
		}
	}
	at := func(name string, id int) time.Time {
		f, err := os.Stat(filepath.Join(b.dir, "p", name+"-"+strconv.Itoa(id)))
		if err != nil {
			t.Fatal(err)
		}
		return f.ModTime()
	}
	most := 0
	for i := 3; i <= n+2; i++ {
		together := 0
		for o := 3; o <= n+2; o++ {
			if !at("began", o).After(at("began", i)) && at("ended", o).After(at("began", i)) {
				together++
			}
		}
		most = max(most, together)
	}
	if most <= 3 || most > 6 {
		t.Errorf("%d at once, with 3 cores", most)
	}
}

// CA-13: 0.5, 1.2 and 1 cores of 4 are 2.7, with 1.3 free, and that is what is reserved.
func TestTakenAddsUp(t *testing.T) {
	b := newOne(t, "budget = 4\nconcurrency = 60\n")
	b.known("busy", "--cores", "2")
	b.uses(1.15)
	b.known("light", "--cores", "2")
	_, endA := b.waits("light", "--cores", "2")
	_, endB := b.waits("busy", "--cores", "2")
	free := b.holds("new", "--cores", "1")
	b.untilTaken("the three of them", 2.7)
	contains(t, b.trun("status").out, "cores 2.7 of 4")
	time.Sleep(3 * time.Second)
	endA()
	endB()
	free()
	rows := map[string]history.Row{}
	for _, repo := range []string{"light", "busy", "new"} {
		rows[repo] = b.row(repo)
	}
	for repo, takes := range map[string]float64{"light": 0.5, "busy": 1.2, "new": 1} {
		r := rows[repo]
		var ran, granted float64
		b.each(func(_ *history.DB, x *history.Job) {
			if x.Repo == repo {
				d := x.End.Sub(x.StartedAt).Hours()
				ran, granted = ran+d*x.Reserved().Cores(), granted+d*float64(x.CoresGranted)
				if x.ID > 4 && x.Reserved() != plan.TenthsOf(takes) {
					t.Errorf("%s took %v", repo, x.Reserved())
				}
			}
		})
		near(t, repo+": reserved, in s", r.ReservedHours*3600, ran*3600, 0.1)
		near(t, repo+": granted, in s", r.GrantedHours*3600, granted*3600, 0.1)
	}
}

// CA-7: it takes there what whoever launched it expects, and both say the same.
func TestRemoteTaken(t *testing.T) {
	t.Parallel()
	h, a := sharing(t, "a", "b")
	hold := filepath.Join(t.TempDir(), "hold")
	a.project("api", map[string]string{"pytest.sh": "sleep 1.2; " + passes})
	for range 2 {
		a.launches("api", "--host", "b", "--cores", "2", "pytest").es(t, "so that it is known", 0)
	}
	c := a.en("api", "--host", "b", "--cores", "2", "pytest")
	c.Env = append(c.Env, "HOLD="+hold)
	c.Start()
	b := h.eq["b"]
	for who, e := range map[string]*pc{"where it was launched": a, "where it runs": b} {
		e.until(who+", what b has taken", 20*time.Second, func() bool { ms, _, _ := e.nowTaken(); return ms["b"] == 5 })
	}
	a.write(hold, "")
	if c.Wait(); c.ProcessState.ExitCode() != 0 {
		t.Errorf("exit %d", c.ProcessState.ExitCode())
	}
	// R-5: each machine says how it counts.
	says := func() bool {
		return strings.Contains(a.launches("api", "--dry-run", "--host", "b", "--cores", "2", "pytest").err, "expected to use")
	}
	if !says() {
		t.Error("b counts what is used")
	}
	b.trun("config", "set", "admission.reserve", "asked").es(t, "there, by what is asked for", 0, "Only on this machine")
	a.until("it knows how b counts", 15*time.Second, func() bool { return !says() })
}
