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
	if us[0] != (history.Usage{Day: "2026-12-20", OnMS: 120_000, BudgetMS: 480_000, ReservedMS: 240_000}) {
		t.Errorf("%+v", us[0])
	}
	if us[1] != (history.Usage{Day: "2026-12-21"}) || us[2] != (history.Usage{Day: "2026-12-22"}) {
		t.Errorf("%+v", us[1:])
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
	// Nothing is read until the start has to be on disk: the pipe holds the message back.
	b, err := bufio.NewReader(theirs).ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	stored, _ := d.hist.One(x.reg.ID)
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
	d.stop()
	d.hist.Shut()
	d.noteUsage(time.Now())
	d.saveWaits(time.Now(), true)
	d.measuresArrive("b", measured{Usage: []history.Usage{{Day: "2026-12-20"}}})
	if err := d.save(&job{}); err != errStopping {
		t.Error(err)
	}
	if b, _ := os.ReadFile(config.Path("daemon.log")); strings.Contains(string(b), "could not") {
		t.Errorf("%s", b)
	}
}
