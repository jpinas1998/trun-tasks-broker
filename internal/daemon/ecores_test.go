//go:build darwin && arm64

package daemon

import (
	"fmt"
	"os/exec"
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

// launches a command that goes on having children, in a group of its own as jobs are.
func launches(t *testing.T) int {
	t.Helper()
	c := exec.Command("nice", "-n", "10", "sh", "-c", "sleep 60 & while :; do sleep 0.2; done")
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
	t.Setenv("TRUN_HOME", t.TempDir())
	cfg, _ := config.Load()
	d := &Daemon{cfg: cfg, reg: &logFile{path: config.Path("daemon.log")}, local: &plan.Machine{Self: true}, plan: &plan.Plan{}, jobs: map[int]*job{}, guests: map[plan.Key]*guest{}}
	d.plan.U.Spacing = 1500 * time.Millisecond
	d.local.CPU = 90
	lim := system.Limiting(cfg.OS, d.local.CPU, 2, 1)
	if lim.TextLine != "nice 10, E-cores while busy" || strings.Contains(strings.Join(lim.Prefix, " "), "taskpolicy") {
		t.Fatalf("%+v", lim) // from what taskpolicy puts there is no way back
	}
	t0 := time.Now()
	for id := 1; id <= 2; id++ {
		x := asideFor(lim, fmt.Sprintf("#%d", id), false)
		x.pid, x.since = launches(t), t0.Add(time.Duration(id)*time.Second)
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
	d.eCores(now)                      // as trund does all the time: one may be born between looking and putting it there
	for id := 1; id <= 2; id++ {
		if all, _ := slow(id); !all {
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
	if all, _ := slow(2); !all {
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

// What the executor of a job from another machine does by itself, such as bringing the code, goes
// at full speed: only what it launches with a limit is kept there.
func TestECoresOfAGuest(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	cfg, _ := config.Load()
	d := &Daemon{cfg: cfg, reg: &logFile{path: config.Path("daemon.log")}, local: &plan.Machine{Self: true, CPU: 90}, plan: &plan.Plan{}, guests: map[plan.Key]*guest{}}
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
	g := &guest{aside: asideFor(system.Limiting(cfg.OS, 90, 2, 1), "#1 from b", true)}
	g.aside.pid = c.Process.Pid
	d.guests[plan.Key{Origin: "b", ID: 1}] = g
	d.eCores(time.Now())
	at := func(pid int) int {
		if r := prioritiesOf(t, []proc.Proc{{PID: pid}}); len(r) > 0 {
			return r[0]
		}
		return -1
	}
	if at(c.Process.Pid) == lowest || at(own) == lowest || at(launched) != lowest {
		t.Errorf("executor %d, its own %d, the job %d", at(c.Process.Pid), at(own), at(launched))
	}
	d.local.CPU = 30
	d.eCores(time.Now().Add(time.Minute))
	if at(launched) == lowest || g.aside != nil {
		t.Errorf("the job is still at %d", at(launched))
	}
}
