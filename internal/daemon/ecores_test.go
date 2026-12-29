//go:build darwin && arm64

package daemon

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"trun/internal/config"
	"trun/internal/plan"
	"trun/internal/proc"
	"trun/internal/system"
)

// lowest is the priority the system gives to what is only on the efficiency cores.
const lowest = 4

func prioritiesOf(t *testing.T, ps []proc.Proc) (r []int) {
	t.Helper()
	for _, p := range ps {
		b, err := exec.Command("ps", "-o", "pri=", "-p", strconv.Itoa(p.PID)).Output()
		if err != nil {
			continue // it has just ended
		}
		n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		r = append(r, n)
	}
	return r
}

// free says that these tests can be told apart: with the whole of them held on the efficiency cores by
// the trun that has launched them, nothing here can leave.
func free(t *testing.T) {
	t.Helper()
	if ps := prioritiesOf(t, []proc.Proc{{PID: os.Getpid()}}); len(ps) == 0 || ps[0] == lowest {
		t.Skip("this very test is on the efficiency cores")
	}
}

func onlyThis(t *testing.T) *Daemon {
	t.Setenv("TRUN_HOME", t.TempDir())
	cfg, _ := config.Load()
	return &Daemon{cfg: cfg, reg: &logFile{path: config.Path("daemon.log")}, local: &plan.Machine{Self: true, CPU: 90}, plan: &plan.Plan{}, jobs: map[int]*job{}, guests: map[plan.Key]*guest{}}
}

// launches a command in a group of its own, as jobs are.
func launches(t *testing.T, script string) int {
	t.Helper()
	c := exec.Command("nice", "-n", "10", "sh", "-c", script)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = c.Wait() }()
	t.Cleanup(func() { proc.Terminate(c.Process.Pid, time.Second) })
	return c.Process.Pid
}

// RF-24: a job that starts with the CPU high uses the efficiency cores only while it is high. All
// of its processes come back, also the ones born there, and one job at a time.
func TestECores(t *testing.T) {
	free(t)
	d := onlyThis(t)
	d.plan.U.Spacing = 1500 * time.Millisecond
	lim := system.Limiting(d.cfg.OS, d.local.CPU, 2, 1)
	if lim.TextLine != "nice 10, E-cores while busy" || strings.Contains(strings.Join(lim.Prefix, " "), "taskpolicy") {
		t.Fatalf("%+v", lim) // from what taskpolicy puts there is no way back
	}
	t0 := time.Now()
	for id := 1; id <= 2; id++ {
		x := asideFor(lim, fmt.Sprintf("#%d", id), false)
		x.pid, x.since = launches(t, "sleep 60 & while :; do sleep 0.2; done"), t0.Add(time.Duration(id)*time.Second)
		d.jobs[id] = &job{aside: x}
		d.jobs[id].reg.OSLimit = lim.TextLine
	}
	slow := func(id int) (all, none bool) {
		ps := prioritiesOf(t, proc.Tree(d.jobs[id].pid))
		all, none = len(ps) > 1, len(ps) > 1
		for _, p := range ps {
			all, none = all && p == lowest, none && p != lowest
		}
		return all, none
	}
	for id := 1; id <= 2; id++ {
		d.jobs[id].pid = d.jobs[id].aside.pid
	}
	now := t0.Add(10 * time.Second)
	time.Sleep(300 * time.Millisecond)
	d.eCores(now)
	time.Sleep(400 * time.Millisecond) // others are born
	for id := 1; id <= 2; id++ {
		// As trund does all the time: one may be born between looking and putting it there.
		all := false
		for limit := time.Now().Add(5 * time.Second); !all && time.Now().Before(limit); {
			d.eCores(now)
			all, _ = slow(id)
		}
		if !all {
			t.Errorf("#%d is not on the efficiency cores: %v", id, prioritiesOf(t, proc.Tree(d.jobs[id].pid)))
		}
	}
	d.local.CPU = 40
	d.eCores(now.Add(time.Second))
	time.Sleep(300 * time.Millisecond)
	if _, none := slow(1); !none || d.jobs[1].aside != nil {
		t.Errorf("the one that has been there for longest does not come back: %v", prioritiesOf(t, proc.Tree(d.jobs[1].pid)))
	}
	if x := d.jobs[1].reg.OSLimit; x != "nice 10, 10.0 s on the E-cores" && x != "nice 10, 10 s on the E-cores" {
		t.Errorf("%q", x)
	}
	d.eCores(now.Add(2 * time.Second))
	if _, none := slow(2); none || d.jobs[2].aside == nil {
		t.Error("the second one comes back without waiting to see what the first one uses")
	}
	d.eCores(now.Add(3 * time.Second))
	time.Sleep(300 * time.Millisecond)
	if _, none := slow(2); !none {
		t.Error("the second one does not come back")
	}
	d.local.CPU = 95 // and none goes back there
	d.eCores(now.Add(5 * time.Second))
	if _, none := slow(1); !none {
		t.Error("it goes back to the efficiency cores")
	}
}

// What the job itself uses does not keep it there: with the machine to itself, it leaves.
func TestECoresOwnUse(t *testing.T) {
	free(t)
	d := onlyThis(t)
	d.cpu.Window = 400 * time.Millisecond
	x := asideFor(system.Limiting(d.cfg.OS, d.local.CPU, 2, 1), "#1", false)
	x.pid = launches(t, "yes > /dev/null & yes > /dev/null & wait") // two whole cores
	d.jobs[1] = &job{aside: x, pid: x.pid}
	leaves := func(cpu func() float64) bool {
		for range 6 {
			d.local.CPU = cpu()
			d.eCores(time.Now())
			time.Sleep(150 * time.Millisecond)
		}
		return d.jobs[1].aside == nil
	}
	leaves(func() float64 { return 200 }) // until it is known what it uses
	if leaves(func() float64 { return 80 + x.uses }) {
		t.Fatal("it leaves with the others over the 60 %")
	}
	if x.uses < 2 {
		t.Skipf("this machine is too busy to see what it uses: %.1f %%", x.uses)
	}
	if !leaves(func() float64 { return 60 + x.uses/2 }) { // over it because of what it uses itself
		t.Fatalf("it does not leave, and it is what keeps the CPU high: it uses %.0f %%", x.uses)
	}
	if ps := prioritiesOf(t, proc.Tree(x.pid)); slices.Contains(ps, lowest) {
		t.Errorf("it says that it leaves, and it is at %v", ps)
	}
}

// What detaches from the job, as the server of a build tool, leaves too, even when the job ends.
func TestECoresDetached(t *testing.T) {
	free(t)
	d := onlyThis(t)
	out := filepath.Join(t.TempDir(), "pid")
	x := asideFor(system.Limiting(d.cfg.OS, d.local.CPU, 2, 1), "#1", false)
	x.pid = launches(t, `python3 -c 'import os,sys,time
time.sleep(0.5)
if os.fork(): time.sleep(0.6); sys.exit()
os.setsid()
open(sys.argv[1]+".tmp","w").write(str(os.getpid())); os.rename(sys.argv[1]+".tmp",sys.argv[1])
time.sleep(30)' `+out)
	d.jobs[1] = &job{aside: x, pid: x.pid}
	var server int
	for limit := time.Now().Add(8 * time.Second); time.Now().Before(limit) && (server == 0 || len(proc.Tree(x.pid)) > 0); time.Sleep(50 * time.Millisecond) {
		d.eCores(time.Now())
		b, _ := os.ReadFile(out)
		server, _ = strconv.Atoi(string(b))
	}
	if server == 0 {
		t.Skip("python3 does not start")
	}
	t.Cleanup(func() { _ = syscall.Kill(server, syscall.SIGKILL) })
	one := []proc.Proc{{PID: server}}
	if ps := prioritiesOf(t, one); len(ps) != 1 || ps[0] != lowest {
		t.Fatalf("the server is at %v", ps)
	}
	d.jobs[1].leavesECores(d, time.Now())
	if ps := prioritiesOf(t, one); len(ps) != 1 || ps[0] == lowest {
		t.Errorf("the job is over and its server stays there: %v", ps)
	}
}

// What the executor of a job from another machine does by itself, such as bringing the code, goes
// at full speed: only what it launches with a limit is kept there.
func TestECoresOfAGuest(t *testing.T) {
	free(t)
	d := onlyThis(t)
	c := exec.Command("python3", "-c", `import subprocess
own = subprocess.Popen(["sleep", "30"])
job = subprocess.Popen(["sh", "-c", "sleep 30 & wait"], start_new_session=True)
print(own.pid, job.pid, flush=True)
job.wait()`)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	out, _ := c.StdoutPipe()
	if err := c.Start(); err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { proc.Terminate(c.Process.Pid, time.Second); _ = c.Wait() })
	var own, launched int
	if _, err := fmt.Fscan(out, &own, &launched); err != nil {
		t.Fatal(err)
	}
	g := &guest{aside: asideFor(system.Limiting(d.cfg.OS, 90, 2, 1), "#1 from b", true)}
	g.aside.pid = c.Process.Pid
	d.guests[plan.Key{Origin: "b", ID: 1}] = g
	at := func(pid int) int {
		if r := prioritiesOf(t, []proc.Proc{{PID: pid}}); len(r) > 0 {
			return r[0]
		}
		return -1
	}
	// As trund does all the time: one that is still starting does not take it in at once.
	turns := func(ends func() bool) bool {
		for limit := time.Now().Add(5 * time.Second); time.Now().Before(limit); time.Sleep(20 * time.Millisecond) {
			if d.eCores(time.Now()); ends() {
				return true
			}
		}
		return false
	}
	if !turns(func() bool { return at(launched) == lowest }) || at(c.Process.Pid) == lowest || at(own) == lowest {
		t.Errorf("executor %d, its own %d, the job %d", at(c.Process.Pid), at(own), at(launched))
	}
	d.local.CPU = 30
	if !turns(func() bool { return at(launched) != lowest && g.aside == nil }) {
		t.Errorf("the job is still at %d", at(launched))
	}
}
