package daemon

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"trun/internal/config"
	"trun/internal/history"
	"trun/internal/plan"
	"trun/internal/system"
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
	d.plan.Adopt(&plan.Job{ID: 1, Origin: "b", Granted: 2}, d.local)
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
	if us[0] != (history.Usage{Day: "2026-12-20", OnMS: 120_000, BudgetMS: 480_000, ReservedMS: 240_000, ByTaken: true}) {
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
