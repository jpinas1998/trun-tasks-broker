package daemon

import (
	"bufio"
	"encoding/json"
	"io"
	"maps"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"trun/core/config"
	"trun/core/history"
	"trun/core/plan"
	"trun/core/system"
)

// serving is a daemon with its history and nothing else running.
func serving(t *testing.T) *Daemon {
	t.Helper()
	t.Setenv("TRUN_HOME", t.TempDir())
	h, err := history.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Shut)
	local := &plan.Machine{Key: "a", Name: "mac", Self: true, Budget: 4}
	d := &Daemon{local: local, hist: h, reg: &logFile{path: config.Path("daemon.log")}, jobs: map[int]*job{}, plan: &plan.Plan{}}
	d.plan.Add(local)
	return d
}

// R-8 and CA-11: the cores count where they were reserved, whoever the job belongs to and whether
// it was valid or not; and the days it was suspended for whole are zeros, not missing.
func TestNoteUsage(t *testing.T) {
	d := serving(t)
	d.plan.Adopt(&plan.Job{ID: 1, Origin: "b", Granted: 2, Takes: plan.TenthsOf(1.5)}, d.local)
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.Local)
	for range 241 {
		d.noteUsage(now)
		now = now.Add(tick)
	}
	now = now.AddDate(0, 0, 2) // the lid was closed
	d.noteUsage(now)
	d.saveUsage()
	us, err := d.hist.UsageOf("", "")
	if err != nil || len(us) != 3 {
		t.Fatalf("%v %+v", err, us)
	}
	if us[0] != (history.Usage{Day: "2026-12-20", OnMS: 120_000, BudgetMS: 480_000, ReservedMS: 180_000, ByTaken: true}) {
		t.Errorf("%+v", us[0])
	}
	if us[1] != (history.Usage{Day: "2026-12-21", ByTaken: true}) || us[2] != (history.Usage{Day: "2026-12-22", ByTaken: true}) {
		t.Errorf("%+v", us[1:])
	}
}

// A disk that fails for a while does not leave the days before today without their zeros.
func TestDaysAreTriedAgain(t *testing.T) {
	d := serving(t)
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.Local)
	d.noteUsage(now)
	good := d.hist
	bad, err := history.Open()
	if err != nil {
		t.Fatal(err)
	}
	bad.Shut()
	d.hist, now = bad, now.AddDate(0, 0, 3)
	d.noteUsage(now)
	d.hist = good
	for range 130 { // it is not tried on every tick
		now = now.Add(tick)
		d.noteUsage(now)
	}
	d.saveUsage()
	if us, err := d.hist.UsageOf("", ""); err != nil || len(us) != 4 || us[1].OnMS != 0 || us[3].OnMS == 0 {
		t.Errorf("%v %+v", err, us)
	}
}

// admits a job and returns what the client is told, and the job as it was stored at that moment.
func admits(t *testing.T, d *Daemon) (Msg, *history.Job) {
	t.Helper()
	mine, theirs := net.Pipe()
	defer mine.Close()
	defer theirs.Close()
	x := &job{reg: history.Job{State: "queued", QueuedAt: time.Now(), Measures: &history.Measures{}}, plan: &plan.Job{Granted: 1}, cx: &connection{Conn: mine}}
	if err := d.hist.Create(&x.reg); err != nil {
		t.Fatal(err)
	}
	x.plan.ID = x.reg.ID
	if t.Name() == "TestAdmitWithoutDisk" {
		d.hist.Shut()
	}
	end := make(chan struct{})
	go func() {
		defer close(end)
		d.mu.Lock()
		defer d.mu.Unlock()
		d.admit(x, d.local, system.Limit{}, "", nil)
	}()
	// Nothing is read until the start is on disk: the pipe holds the message back.
	var stored *history.Job
	for range 40 {
		if stored, _ = d.hist.One(x.reg.ID); stored == nil || stored.State == "running" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	b, err := bufio.NewReader(theirs).ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	<-end
	var m Msg
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m, stored
}

// 0009, R-1 and R-2: what a job is expected to use is worked out again when it goes back to the queue,
// by the runs with the whole budget if it asks for more.
func TestExpectedAgain(t *testing.T) {
	d := serving(t)
	d.plan.Paused, d.knowledge = true, blank(t)
	cores := 8
	run := func() {
		x := &history.Job{Project: "p", Fingerprint: "f", CoresRequested: cores, QueuedAt: time.Now(), Measures: &history.Measures{}}
		if err := d.hist.Create(x); err != nil {
			t.Fatal(err)
		}
		x.State, x.CoresGranted, x.StartedAt, x.End, x.Measures.CPUMS = "ok", 4, time.Now().Add(-10*time.Second), time.Now(), 12_000
		if err := d.hist.Save(x); err != nil {
			t.Fatal(err)
		}
	}
	p := &Request{Project: "p", Fingerprint: "f", Cores: 8}
	run()
	mine, theirs := net.Pipe()
	defer mine.Close()
	defer theirs.Close()
	go func() { _, _ = io.Copy(io.Discard, theirs) }()
	x := &job{reg: history.Job{QueuedAt: time.Now()}, request: p, plan: d.planFor(1, p), cx: &connection{Conn: mine}}
	d.jobs[1] = x
	if x.plan.Expected != 0 {
		t.Fatalf("one run is not enough: %s", x.plan.Expected)
	}
	run()
	d.mu.Lock()
	defer d.mu.Unlock()
	x.reg.Help = &history.Help{Key: "b"}
	if d.again(x, p); x.plan.Expected != plan.TenthsOf(1.2) {
		t.Errorf("it is expected to use %s", x.plan.Expected)
	}
	if x.reg.Help != nil { // 0015, R-18
		t.Error("the machine that helped the first time is said to help now")
	}

	// 0011, R-1 and R-5: how many it is worth giving too, and what it uses with those.
	d.local.TestCores, d.local.Budget, cores = 8, 12, 2
	p.Fingerprint, p.Cores, p.Most = "g", 2, 1<<10
	was := func(granted int, used float64) {
		x := &history.Job{Project: "p", Fingerprint: "g", CoresRequested: 2, QueuedAt: time.Now(), Measures: &history.Measures{}}
		if err := d.hist.Create(x); err != nil {
			t.Fatal(err)
		}
		x.State, x.CoresGranted, x.StartedAt, x.End, x.Measures.CPUMS = "ok", granted, time.Now().Add(-100*time.Second), time.Now(), int64(used*100_000)
		if err := d.hist.Save(x); err != nil {
			t.Fatal(err)
		}
	}
	was(2, 1.9)
	was(2, 1.9)
	d.local.Key = "me"
	if d.again(x, p); x.plan.StepOn(d.local).Cores != 4 {
		t.Errorf("runs from before it was linked: %+v", x.plan.Steps)
	}
	was(4, 3)
	was(4, 3)
	if d.again(x, p); x.plan.StepOn(d.local) != (plan.Step{Cores: 4, Expected: plan.Cores(3), Why: x.plan.StepOn(d.local).Why}) {
		t.Errorf("%+v", x.plan.Steps)
	}
	if p.Same = 4; d.steps(p)["me"].Cores != 4 {
		t.Error("a repeat has the ones of the first one")
	}
}

// 0009, R-5: with what the previous one took there is room, so it is not waited for.
func TestFinishingByUse(t *testing.T) {
	d := serving(t)
	d.local.ByUse = true
	k := plan.Key{Origin: "b", ID: 1}
	before := &plan.Job{Origin: "b", ID: 1, Project: "p", Folder: "f", Granted: 4, Takes: plan.Cores(1)}
	d.plan.Adopt(before, d.local)
	d.guests = map[plan.Key]*guest{k: {}}
	x := &plan.Job{Origin: "b", ID: 2, Project: "q", Folder: "g", Requested: 4, Expected: plan.Cores(2)}
	if w := d.finishing(plan.Key{Origin: "b", ID: 2}, x, asksRoom{}); w != nil {
		t.Errorf("it waits because of %+v", w)
	}
	if x.Expected = plan.Cores(4); d.finishing(plan.Key{Origin: "b", ID: 2}, x, asksRoom{}) == nil {
		t.Error("there is no room for it until the other one ends")
	}
}

// 0009, R-8: the whole cores are rounded up; and R-9: what the run that counted took is noted, unless
// it was launched by an earlier version, which does not know.
func TestTakenIsNoted(t *testing.T) {
	d := serving(t)
	d.knowledge = blank(t)
	d.plan.Adopt(&plan.Job{ID: 1, Granted: 2, Takes: plan.TenthsOf(1.2)}, d.local)
	e := d.heartbeat()
	if e.InUse != 2 || e.Taken != plan.TenthsOf(1.2) {
		t.Errorf("%d cores in use, %s taken", e.InUse, e.Taken)
	}
	r := history.Job{CoresGranted: 4, Taken: plan.Cores(4)}
	x := history.Job{Machine: "nuc", CoresGranted: 2, Taken: plan.TenthsOf(0.5)}
	if (Msg{Job: &x}).Record(&r); r.CoresGranted != 2 || r.Taken != plan.TenthsOf(0.5) {
		t.Errorf("%d cores, %s taken", r.CoresGranted, r.Taken)
	}
	x.Taken = 0
	if (Msg{Job: &x}).Record(&r); r.Taken != plan.TenthsOf(0.5) {
		t.Errorf("an earlier version: %s taken", r.Taken)
	}
}

// R-2: the start is on disk before anybody is told to start.
func TestAdmitIsStoredFirst(t *testing.T) {
	m, stored := admits(t, serving(t))
	if m.T != "admit" || stored == nil || stored.State != "running" || stored.StartedAt.IsZero() {
		t.Errorf("%+v %+v", m, stored)
	}
}

// R-2: a disk that does not let it be stored does not stop anybody from working.
func TestAdmitWithoutDisk(t *testing.T) {
	d := serving(t)
	if m, _ := admits(t, d); m.T != "admit" {
		t.Errorf("%+v", m)
	}
	if b, _ := os.ReadFile(config.Path("daemon.log")); !strings.Contains(string(b), "could not be saved") {
		t.Errorf("%s", b)
	}
}

// R-2: once it is stopping nothing is written, and it does not say that it could not.
func TestNothingAfterStopping(t *testing.T) {
	d := serving(t)
	d.plan.Enqueue(&plan.Job{ID: 1})
	d.jobs[1] = &job{plan: d.plan.Queue[0], reg: history.Job{ID: 1, Measures: &history.Measures{}}}
	d.stop()
	if err := os.WriteFile(config.Path("daemon.log"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d.hist.Shut()
	d.noteUsage(time.Now())
	d.saveWaits(time.Now(), true)
	d.measuresArrive("b", measured{Usage: []history.Usage{{Day: "2026-12-20"}}})
	d.digestsArrive("b", digests{Jobs: []history.Job{{ID: 1, End: time.Now()}}})
	if err := d.save(&job{}); err != errStopping {
		t.Error(err)
	}
	if b, _ := os.ReadFile(config.Path("daemon.log")); strings.Contains(string(b), "could not") {
		t.Errorf("%s", b)
	}
}

// 0011, R-7: it failed where it was repeated and, with more cores than those, where it had been before;
// not where it passed, nor with other code, nor with as many.
func TestWhereItFailed(t *testing.T) {
	x := &history.Job{Key: "a", Machine: "one", RepeatedFrom: "two", Journey: []history.Stage{
		{Phase: "run", Peer: "two", Key: "b", FailedWith: 4}, {Phase: "run", Peer: "three", Key: "c", FailedWith: 2}, {Phase: "run", Peer: "four", Key: "d"}}}
	if r := whereItFailed(x, 2); !maps.Equal(r, map[string]string{"a": "one", "b": "two"}) {
		t.Errorf("%v", r)
	}
}
