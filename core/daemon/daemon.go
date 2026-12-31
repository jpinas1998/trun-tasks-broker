// Package daemon is trund: one process per machine that decides when each job starts. Clients
// talk to it over a Unix socket and run the command themselves; the grant of cores lasts as long
// as their connection.
package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"trun/core/channel"
	"trun/core/config"
	"trun/core/history"
	"trun/core/legacy"
	"trun/core/link"
	"trun/core/plan"
	"trun/core/proc"
	"trun/core/programs"
	"trun/core/repo"
	"trun/core/store"
	"trun/core/system"
	"trun/core/text"
	"trun/core/version"
)

const (
	tick           = 500 * time.Millisecond // RF-13 to RF-16: how often it is re-evaluated
	comeBack       = 10                     // ticks that what was running is waited for
	warnQueueEvery = 15 * time.Second       // RF-03
	saveWaitEvery  = 15 * time.Second       // and when the cause changes (0005, R-3)
)

type job struct {
	reg       history.Job
	request   *Request
	plan      *plan.Job
	cx        *connection
	alive     *channel.Live // the reservation on the machine that runs it, if it is not this one
	pid       int
	startMark int64 // start mark of pid, in case the system reuses it
	aside     *aside

	position int // the last one that was said; -1, none
	warnedAt time.Time
	reason   string // last reason recorded

	trials map[string]*asked // what it has asked other machines to try, by key (0007, R-8)
	help   *helping          // the second machine of a test suite, or that one is being asked for
	noHelp string            // why there was none the last time

	ranUntil time.Time // when what it ran ended, if it waits to be repeated

	savedAt    time.Time // when its wait was last stored, and what it was waiting for
	savedCause plan.Wait
}

// waits puts in its row what it has waited so far.
func (t *job) waits() {
	if m := t.reg.Measures; m != nil {
		m.Waited, m.WithRoom = slices.Clone(t.plan.Waited), slices.Clone(t.plan.WithRoom)
	}
}

type connection struct {
	net.Conn
	mu  sync.Mutex
	old bool // the client is from before RNF-18
}

func (c *connection) read(b []byte, m *Msg) error {
	if err := json.Unmarshal(b, m); err == nil && m.V >= Words {
		return nil
	}
	c.mu.Lock()
	c.old = true
	c.mu.Unlock()
	*m = Msg{}
	return json.Unmarshal(legacy.Modern(b), m)
}

func (c *connection) send(m Msg) {
	b, err := json.Marshal(m)
	if err != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.old {
		b = legacy.Old(b)
	}
	// A stopped client (Ctrl-Z) must not block the daemon.
	_ = c.SetWriteDeadline(time.Now().Add(time.Second))
	_, _ = c.Write(append(b, '\n'))
}

type Daemon struct {
	mu      sync.Mutex
	cfg     config.Global
	plan    *plan.Plan
	local   *plan.Machine
	caps    []string
	jobs    map[int]*job
	hist    *history.DB
	lastID  int // only if there is no history
	reg     *logFile
	cpu     system.CPU
	end     chan struct{}
	startup time.Time

	network        *link.Manager // nil if the connection between machines could not be prepared
	remotePeers    map[string]*remotePeer
	updateFailures map[string]string // why each machine could not be updated
	updating       map[string]bool   // which ones are being updated
	guests         map[plan.Key]*guest
	serial         int
	letGoAt        time.Time // the last job that left the efficiency cores
	left           []*aside  // the ones that have just left them
	prepared       int       // trials somebody has asked for with trun recipe prepare
	knowledge      *knowledge
	said           map[string]time.Time // when it was last said that a recipe is broken on a machine
	loaded         []loadedOne          // what has loaded here, for the machines where the same code does not
	overlaps       map[string]*Overlap  // who ran with whom here, by machine/number
	runs           map[plan.Key]*run    // what the ones that run here have open (ports.go)
	looking        sync.Mutex           // before mu: one look at the ports at a time
	names          repo.Names           // the projects of each short name
	environ        []string             // what the person's terminal sees; nil until it is read
	disk           int64
	changedCh      chan struct{}
	reread         chan struct{} // the terminal's environment, without waiting for the hour
	cleaning       sync.Mutex
	seenList       []link.Neighbour // the last list of machines that can be linked
	renewing       string           // with which one, if this program is being changed
	settings       sync.Mutex       // before mu: a change from the panel does not cross with the reading of config.toml
	configMark     string           // how config.toml was the last time it was read
	configError    string
	seen           map[string]string // the common settings that config.toml says

	cleaned     cleaned
	withDeps    []withDeps  // the copies with something installed, as of the last look
	kept        []store.Env // what there was then in the store
	cannotShare bool        // this disk cannot clone (0012, R-14)
	dropping    sync.Mutex  // one deletes what was set aside
	setAside    atomic.Bool // since then, there is more
	lookedDeps  bool
	makingRoom  bool
	roomAt      time.Time

	days         [2]int // the ones used to clean outputs and copies (0004, R-25)
	cleanup      *Cleanup
	hour         cpuHour
	ram          [2]int64
	claude       Claude
	starts       string
	noSession    string
	finishedJobs int // it changes when there is something new in the history
	cards        map[string]chan int
	stillMissing []int           // running at start-up, and not back yet (RF-99)
	dismissed    map[string]bool // notices somebody has closed
	downPeers    map[string]drop
	openPanel    func() (string, error)
	stopped      bool // nothing new starts or is stored: the history is about to be closed
	usage        usage
}

func Socket() string { return config.Path("trun.sock") }

// ServeAll starts trund and does not return until it is asked to stop.
func ServeAll() error {
	syscall.Umask(0o077)
	if err := os.MkdirAll(config.Path("logs"), 0o700); err != nil {
		return err
	}
	lockFile, err := os.OpenFile(config.Path("trund.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lockFile.Close()
	if syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return nil // there is another trund running already
	}

	converted := legacy.Home(config.Dir()) // before anything is read
	d := &Daemon{cards: map[string]chan int{}, downPeers: map[string]drop{}, jobs: map[int]*job{}, plan: &plan.Plan{}, end: make(chan struct{}), startup: time.Now(), remotePeers: map[string]*remotePeer{},
		updateFailures: map[string]string{}, updating: map[string]bool{}, guests: map[plan.Key]*guest{}, knowledge: readKnown(), overlaps: readOverlaps(), disk: -1, changedCh: make(chan struct{}, 1), reread: make(chan struct{}, 1),
		reg: &logFile{path: config.Path("daemon.log")}, cpu: system.CPU{Window: time.Second}}
	d.local = &plan.Machine{Name: system.Name(), Self: true}
	d.setCapabilities(system.PresentOnes(os.Environ())) // until the terminal's environment is read
	d.plan.Add(d.local)
	d.noteDisk(freeDisk(config.Dir()))
	d.reload()
	d.readDays()
	d.readCleaned()
	d.readSeen()
	d.readDismissed()
	// Two measures before accepting anything: without them the first job would be admitted
	// believing that the CPU is free.
	d.cpu.Measure()
	for i := 0; i < 10 && !d.measure(); i++ {
		time.Sleep(150 * time.Millisecond)
	}
	if d.hist, err = history.Open(); err != nil {
		d.reg.Printf("no history: %v", err)
	} else {
		defer d.hist.Shut()
		d.noteUsage(time.Now()) // before anybody asks for it
	}
	d.readNames()

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	if converted != nil { // without its key it would be another machine for the rest
		d.reg.Printf("no connection with other machines: what the earlier version stored could not be converted: %v", converted)
	} else if err := d.startPeers(ctx); err != nil {
		d.reg.Printf("no connection with other machines: %v", err)
	} else {
		go d.counting(ctx)
	}
	d.adjustDays()
	if d.hist != nil {
		d.mu.Lock()
		if d.stillMissing, err = d.hist.StillRunning(d.local.Key); err != nil {
			d.reg.Printf("it is not known what was running: %v", err)
		}
		d.plan.StillMissing = len(d.stillMissing) > 0
		d.mu.Unlock()
	}
	go d.readingEnviron(ctx)
	go d.watchPorts(ctx)
	d.looksWhetherItShares() // before anybody asks for it
	go d.cleaningUp(ctx)
	go func() {
		if err := programs.SaveOwn(); err != nil {
			d.reg.Printf("the program for other machines could not be saved: %v", err)
		}
	}()

	_ = os.Remove(Socket())
	l, err := net.Listen("unix", Socket())
	if err != nil {
		return err
	}
	defer l.Close()
	if err := os.Chmod(Socket(), 0o600); err != nil {
		return err
	}
	if Panel != nil {
		d.openPanel = Panel(ctx, d)
	}
	d.reg.Printf("trund %s running: %s, %d cores for trun", version.Full(), d.local.Name, d.local.Budget)

	signalsOf := make(chan os.Signal, 1)
	signal.Notify(signalsOf, syscall.SIGTERM, syscall.SIGINT)
	signal.Ignore(syscall.SIGHUP)
	go func() {
		for {
			c, err := l.Accept()
			if errors.Is(err, net.ErrClosed) {
				return
			}
			if err != nil {
				time.Sleep(50 * time.Millisecond)
				continue
			}
			go d.serve(&connection{Conn: c})
		}
	}()
	d.cleanLogs()
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	cleanup := time.NewTicker(6 * time.Hour)
	defer cleanup.Stop()
	for n := 1; ; n++ {
		select {
		case <-ticker.C:
			d.mu.Lock()
			d.measure()
			d.eCores(time.Now())
			d.evaluate()
			d.noteUsage(time.Now())
			edited := n%4 == 0 && markOf(config.Path("config.toml")) != d.configMark
			if n%4 == 0 && len(d.dismissed) > 0 {
				d.panelNotices(d.machines()) // it forgets the closed ones that have been fixed
			}
			asks := d.cleanup != nil && (d.cleanup.Asks != nil || d.cleanup.Deps != nil && d.cleanup.Deps.Asks)
			pending := n%int(10*time.Minute/tick) == 0 || asks && n%int(time.Minute/tick) == 0
			d.mu.Unlock()
			if edited {
				d.reload()
			}
			if pending {
				go d.lookAgain(ctx) // there is more every day
			}
			if n == comeBack {
				d.mu.Lock()
				d.plan.StillMissing = false
				d.mu.Unlock()
				d.closeOrphans()
			}
			if n%int(askEvery/tick) == 0 {
				go d.askAllMeasures()
			}
			if n%60 == 0 {
				d.lookDisk(ctx)
				go d.lookInstallation()
			}
		case <-cleanup.C:
			d.cleanLogs()
			d.countCleanup()
			if d.hist != nil {
				if err := d.hist.ForgetOldMeasures(time.Now()); err != nil {
					d.reg.Printf("old measures could not be deleted: %v", err)
				}
			}
		case <-signalsOf:
			d.reg.Printf("trund ends")
			d.onStop()
			return nil
		case <-d.end:
			d.reg.Printf("trund stops on request")
			d.onStop()
			return nil
		}
	}
}

// closeOrphans takes as finished the ones that were running when trund stopped and have not come
// back. The ones that go on register again within a second: closing them earlier would tell the
// other machines an end that is not true (0004, R-3).
func (d *Daemon) closeOrphans() {
	if d.hist == nil {
		return
	}
	d.mu.Lock()
	n, err := d.hist.Orphans(slices.Collect(maps.Keys(d.jobs)))
	if n > 0 {
		d.reg.Printf("history: %d left halfway that have not come back", n)
		d.finishedJobs++
	}
	d.mu.Unlock()
	if err != nil {
		d.reg.Printf("what was left halfway could not be closed: %v", err)
	}
	if n > 0 {
		d.tellOthers()
		d.announce()
	}
}

// onStop stores what is halfway: the last thing known about the others and what each job has
// waited. From then on nothing starts and nothing is written: whoever launched a job will store
// its end, or ask for its turn again (0005, R-2 and R-3).
func (d *Daemon) onStop() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stop()
}

// stop with d.mu held.
func (d *Daemon) stop() {
	if d.stopped {
		return
	}
	d.saveSeen()
	now := time.Now()
	for _, p := range d.plan.Queue {
		d.plan.Settle(p, now)
	}
	d.saveWaits(now, true)
	d.saveUsage()
	for _, t := range d.jobs { // the jobs go on, and it is not known whether it starts again
		if t.aside != nil {
			t.leavesECores(d, now)
			d.save(t)
		}
	}
	d.stopped = true
}

// saveWaits stores what the ones in the queue have waited, if it is time or their cause has
// changed. With d.mu held.
func (d *Daemon) saveWaits(now time.Time, every bool) {
	if d.hist == nil || d.stopped {
		return
	}
	var ts []*history.Job
	for _, p := range d.plan.Queue {
		if t := d.jobs[p.ID]; t != nil && (every || p.Cause != t.savedCause || now.Sub(t.savedAt) >= saveWaitEvery) {
			t.savedCause, t.savedAt = p.Cause, now
			t.waits()
			ts = append(ts, &t.reg)
		}
	}
	if err := d.hist.SaveWaits(ts, now); err != nil {
		d.reg.Printf("what the ones in the queue have waited could not be saved: %v", err)
	}
}

// measure says whether there was a new measure; if not, the previous one stays.
func (d *Daemon) measure() bool {
	c := d.cpu.Measure()
	if c >= 0 {
		before := d.local.HeldBack
		d.plan.MeasureCPU(d.local, c)
		d.noteCPU(c, time.Now())
		if d.local.HeldBack != before {
			d.reg.Printf("CPU at %.0f %%: admission %s", c, map[bool]string{true: "held back", false: "open"}[d.local.HeldBack])
		}
	}
	return c >= 0
}

// use puts a configuration to work. With d.mu held, or before serving.
func (d *Daemon) use(g config.Global) {
	d.cfg = g
	d.local.Budget, d.local.ByUse, d.local.TestCores = g.CoresBudget(config.Logical()), g.Admission.Reserve != "asked", g.Admission.TestCoresMax
	d.plan.U = plan.Thresholds{High: g.Admission.CPUHigh, Low: g.Admission.CPULow,
		Spacing: time.Duration(g.Admission.AdmitSpacingS * float64(time.Second)), FreeRAM: g.Admission.FreeRAMPct}
	d.plan.EachJob(d.cap) // also for the ones already in the queue
}

// evaluate admits whatever fits and tells the ones that wait. With d.mu held.
func (d *Daemon) evaluate() {
	if d.stopped {
		return
	}
	now := time.Now()
	d.setMachines()
	for _, p := range d.plan.Evaluate(now) {
		t := d.jobs[p.ID]
		switch {
		case p.End != "":
			d.reg.Printf("#%d does not run: %s, %s", p.ID, p.End, p.Reason)
			m := Msg{T: "none", ID: p.ID, Code: p.End, Reason: p.Reason}
			if p.End == plan.NotInstalled {
				go d.notInstalled(t, p.At, m)
				break
			}
			t.cx.send(m)
		case p.Reserving:
			go d.reserve(t, p.Machine)
		default:
			d.getsIn(p, false)
			lim := system.Limiting(d.cfg.OS, d.local.CPU, p.Granted, p.ID)
			t.aside = asideFor(lim, fmt.Sprintf("#%d", p.ID), false)
			d.admit(t, d.local, lim, "", nil)
			d.trials(t, now)
		}
	}
	for i, p := range d.plan.Queue {
		t := d.jobs[p.ID]
		d.trials(t, now)
		pos := i + 1
		if p.Reserving && !p.Knocks() {
			// Asking for room takes milliseconds: it is only said that the request was received.
			if pos = 0; t.position >= 0 && now.Sub(t.warnedAt) < warnQueueEvery {
				continue
			}
		} else if p.Reason != t.reason {
			t.reason = p.Reason
			d.reg.Printf("#%d waits (%d in the queue): %s", p.ID, i+1, p.Reason)
		}
		if t.position != pos || now.Sub(t.warnedAt) >= warnQueueEvery {
			t.position, t.warnedAt = pos, now
			t.cx.send(Msg{T: "queued", ID: p.ID, Position: pos, Reason: p.Reason, CPU: d.local.CPU, Running: d.runningDigest()})
		}
	}
	d.saveWaits(now, false)
}

func (d *Daemon) notices() []link.Notice {
	if d.network == nil {
		return nil
	}
	return d.network.Notices()
}

// runningJobs are the jobs launched from here that are already running, wherever it is.
func (d *Daemon) runningJobs() (r []history.Job) {
	for _, t := range d.jobs {
		if t.plan.Granted > 0 && !t.plan.Reserving {
			r = append(r, t.reg)
		}
	}
	slices.SortFunc(r, func(a, b history.Job) int { return a.ID - b.ID })
	return r
}

func (d *Daemon) runningDigest() []string {
	var r []string
	many := len(d.plan.Machines) > 1
	for _, t := range d.runningJobs() {
		s := fmt.Sprintf("#%d %s %s@%s", t.ID, t.Runner, t.Repo, t.Worktree)
		if many {
			s += " on " + t.Machine
		}
		r = append(r, s)
	}
	return r
}

func (d *Daemon) serve(c *connection) {
	defer c.Close()
	ctx, hangUp := context.WithCancel(context.Background())
	defer hangUp()
	var myOne *job
	s := bufio.NewScanner(c)
	s.Buffer(make([]byte, 64<<10), 8<<20)
	for s.Scan() {
		var m Msg
		if err := c.read(s.Bytes(), &m); err != nil {
			c.send(Msg{T: "error", Error: "invalid message"})
			continue
		}
		if m.T == "tunnel" && myOne == nil {
			d.tunnel(c, m.ID, m.Key)
			return
		}
		if m.T == "prepare" && myOne == nil {
			d.prepare(c, m)
			return
		}
		if m.T == "help" && myOne == nil {
			d.help(c, s, m)
			return
		}
		if d.withoutLock(ctx, c, m) {
			continue
		}
		d.mu.Lock()
		switch {
		case d.stopped: // whoever it is will see that the connection closes
			d.mu.Unlock()
			return
		case m.T == "run" && myOne == nil && m.Job != nil && m.Request != nil:
			myOne = d.enqueue(c, m)
		case m.T == "phase" && myOne != nil:
			if myOne.reg.State = m.Phase; m.PID > 0 {
				myOne.pid, myOne.startMark = m.PID, proc.StartedAt(m.PID)
				if myOne.aside != nil {
					myOne.aside.pid = m.PID
					d.eCores(time.Now())
				}
			}
			if m.CmdFinal != "" {
				myOne.reg.CmdFinal, myOne.reg.Log = m.CmdFinal, m.Log
			}
			d.save(myOne)
			d.tellOthers()
		case m.T == "again" && myOne != nil && m.Request != nil:
			d.again(myOne, m.Request)
		case m.T == "done" && myOne != nil:
			myOne.leavesECores(d, time.Now()) // before: what counts may be the row of another machine
			m.Record(&myOne.reg)
			r := Msg{T: "noted"}
			if err := d.shut(myOne, m.State); err != nil {
				r.Error = err.Error() // it is stopping: the client will record it
			}
			myOne = nil
			c.send(r)
		default:
			c.send(d.reply(m))
		}
		d.mu.Unlock()
	}
	if myOne == nil {
		return
	}
	// The client died without a goodbye: what it launched is terminated and its cores are freed
	// (RF-20). At most 1 s of courtesy, to meet the 2 s.
	d.mu.Lock()
	pid, startMark := myOne.pid, myOne.startMark
	d.mu.Unlock()
	if pid > 0 && (proc.StartedAt(pid) == startMark || proc.StartedAt(pid) == 0) {
		proc.Terminate(pid, time.Second)
	}
	d.mu.Lock()
	d.reg.Printf("#%d: the client disappeared", myOne.reg.ID)
	state := "cancelled"
	if myOne.reg.State == "queued" { // 0005, R-1
		state = "abandoned"
		if !myOne.reg.StartedAt.IsZero() { // it was going to be repeated
			if now := time.Now(); myOne.ranUntil.IsZero() { // it came back from before a restart
				d.plan.Settle(myOne.plan, now)
				myOne.waits()
				myOne.ranUntil = myOne.reg.RanUntil(now)
			}
			myOne.reg.End = myOne.ranUntil
		}
	}
	d.shut(myOne, state)
	d.mu.Unlock()
}

// Record puts in a job what its "done" says.
func (m Msg) Record(r *history.Job) {
	r.State, r.ExitCode, r.Tests = m.State, &m.Exit, m.Tests
	if m.Tests != nil {
		r.Runner = m.Tests.Runner
	}
	x := m.Job
	if x == nil {
		return
	}
	if x.Measures != nil && r.Measures != nil { // the wait is counted by the daemon
		x.Measures.Into(r.Measures)
	}
	if !x.StartedAt.IsZero() && !x.End.IsZero() { // of the execution that counts, not of the last one
		r.StartedAt, r.End = x.StartedAt, x.End
	}
	if x.Machine == "" {
		return // it left the queue
	}
	if x.Help != nil || m.State == "ok" || m.State == "failed" { // nil if in the end it ran nothing; if it was stopped, it is not known
		r.Help = x.Help
	}
	r.SyncMS, r.DepsMS, r.LocalFallback, r.SnapshotID, r.RelaunchedFrom, r.RepeatedFrom, r.Journey = x.SyncMS, x.DepsMS, x.LocalFallback, x.SnapshotID, x.RelaunchedFrom, x.RepeatedFrom, x.Journey
	if x.Key != "" && x.Key != r.Key { // what the other machine says counts, not the last execution
		r.Key, r.Machine, r.Network, r.OSLimit, r.CmdFinal = x.Key, x.Machine, x.Network, x.OSLimit, x.CmdFinal
	}
	if x.CoresGranted > 0 {
		r.CoresGranted = x.CoresGranted
		if x.Taken > 0 { // an earlier client does not know it
			r.Taken = x.Taken
		}
	}
}

// withoutLock serves what talks to other machines or changes the group: it may take a while and
// must not stop the queue.
func (d *Daemon) withoutLock(ctx context.Context, c *connection, m Msg) bool {
	switch m.T {
	case "action":
		go func() {
			v, err := d.action(ctx, m.Action, m.Body, m.Person)
			c.reply(v, err)
		}()
	case "link":
		go func() {
			var x Choice
			_ = json.Unmarshal(m.Body, &x)
			r, err := d.link(ctx, x.IDs, m.Person, func(p link.Step) { c.send(Msg{T: "step", Step: &p}) })
			c.reply(r, err)
		}()
	case "mark":
		if m.Learned != nil {
			d.note(*m.Learned)
		}
		c.send(Msg{T: "ok"})
	case "cores": // what is known of a command with that many (0011, R-7)
		if m.Request == nil || d.hist == nil {
			return false
		}
		r, of := Msg{T: "ok"}, history.Of{Project: m.Request.Project, Fingerprint: m.Request.Fingerprint}
		var err error
		if r.Passed, err = d.hist.Passed(of); err == nil {
			if r.Fewer, err = d.hist.FailedWithin(of, m.Request.Cores); err == nil {
				r.Job, err = d.hist.FailedWithMore(of, m.Cores)
			}
		}
		if err != nil {
			r = Msg{T: "error", Error: err.Error()}
		} else if r.Job != nil {
			r.Failing = whereItFailed(r.Job, m.Cores)
		}
		c.send(r)
	case "suite": // what is known of the files of a command (0015, R-14)
		if m.Request == nil {
			return false
		}
		k, err := d.suiteFiles(m.Request, m.Key)
		if err != nil {
			c.send(Msg{T: "error", Error: err.Error()})
			break
		}
		c.send(Msg{T: "ok", Suite: k})
	case "untried": // no copy of its project can be made here: the job itself will say why
		d.mu.Lock()
		if t := d.jobs[m.ID]; t != nil {
			t.plan.NoTrial = true
			d.evaluate()
		}
		d.mu.Unlock()
		c.send(Msg{T: "ok"})
	case "stats":
		r := Msg{T: "ok"}
		var err error
		if r.Rows, err = d.Stats(time.Now().AddDate(0, 0, -max(1, m.Days))); err == nil && m.SumUp {
			r.Summary, err = d.Summary(max(1, m.Days))
		}
		if err != nil {
			r = Msg{T: "error", Error: err.Error()}
		}
		c.send(r)
	case "cancel":
		if m.Host == "" {
			return false
		}
		c.reply(nil, d.cancelGuest(m.Host, m.ID))
	case "pause", "resume":
		if d.network == nil {
			return false
		}
		d.network.PauseAll(m.T == "pause")
		c.send(Msg{T: "ok"})
	case "reload":
		d.reload()
		d.rereadEnviron()
		d.mu.Lock()
		r := Msg{T: "ok"}
		if d.configError != "" {
			r = Msg{T: "error", Error: d.configError}
		}
		d.reg.Printf("configuration reloaded: %d cores, CPU %.0f–%.0f %%", d.local.Budget, d.plan.U.Low, d.plan.U.High)
		d.mu.Unlock()
		c.send(r)
	default:
		return false
	}
	return true
}

func (c *connection) reply(v any, err error) {
	r := Msg{T: "ok"}
	if err != nil {
		r = Msg{T: "error", Error: err.Error()}
	} else if v != nil {
		r.Body, _ = json.Marshal(v)
	}
	c.send(r)
}

// planFor passes a request to the planner, with how long it usually takes (R-4) and what it is
// expected to use (0009).
func (d *Daemon) planFor(id int, p *Request) *plan.Job {
	t := p.plan(id)
	d.cap(t)
	d.fill(t, p)
	t.Short = t.Usual > 0 && len(d.plan.Machines) > 1 && t.Usual.Seconds() < d.cfg.Admission.LocalPreference
	return t
}

// fill puts in the planner's job what the history says of it.
func (d *Daemon) fill(t *plan.Job, p *Request) {
	t.Usual, t.Expected, _ = d.expects(p)
	t.Steps = d.steps(p)
	t.Ports = d.knowledge.ports(t.Project, t.Command, time.Now())
}

// steps is how many cores a test is worth giving on each machine (0011, R-1 to R-5).
func (d *Daemon) steps(p *Request) map[string]plan.Step {
	asks := max(1, p.Cores)
	if p.Most <= asks || d.hist == nil {
		return nil
	}
	now, r := time.Now(), map[string]plan.Step{}
	var mine, alike map[string][]plan.Ran
	if p.Same == 0 {
		mine = d.hist.Ran(history.Of{Project: p.Project, Fingerprint: p.Fingerprint}, asks, now)
		alike = d.hist.Ran(history.Of{Project: p.Project, Runner: p.Runner}, asks, now)
	}
	for _, m := range d.plan.Machines {
		s := plan.Step{Cores: p.Same, Why: "the ones it had the first time"}
		if p.Same == 0 {
			s = plan.StepOf(ofMachine(mine, m), ofMachine(alike, m), p.Runner, p.Most, m, now)
		}
		if s.Cores > asks {
			s.Expected = d.hist.ExpectedAt(p.Project, p.Fingerprint, p.Kind(), s.Cores, now)
		}
		r[m.Key] = s
	}
	return r
}

// whereItFailed are the machines where a job failed with more than some cores: one that failed on another
// one and was repeated here may have failed on both, and the history only keeps the last run.
func whereItFailed(x *history.Job, cores int) map[string]string {
	r := map[string]string{x.Key: x.Machine}
	for _, s := range x.Journey {
		if s.FailedWith > cores {
			r[s.Key] = s.Peer
		}
	}
	return r
}

// ofMachine are the runs on a machine. The ones from here before it was linked do not say where.
func ofMachine(runs map[string][]plan.Ran, m *plan.Machine) []plan.Ran {
	if m.Self && m.Key != "" && len(runs[""]) > 0 {
		return slices.Concat(runs[""], runs[m.Key])
	}
	return runs[m.Key]
}

// NotKnown is where what a job is expected to use comes from if nothing says it.
const NotKnown = "not known yet"

// expects is how long a job usually takes and the cores it is expected to use, with where that
// comes from; 0, it is not known.
func (d *Daemon) expects(p *Request) (lasts time.Duration, uses plan.Tenths, from string) {
	if from = NotKnown; d.hist == nil {
		return 0, 0, from
	}
	lasts, _ = d.hist.Usual(p.Project, p.Fingerprint)
	kind := p.Kind()
	uses, ofCommand := d.hist.Expected(p.Project, p.Fingerprint, kind, min(max(1, p.Cores), d.local.Budget), time.Now())
	switch {
	case ofCommand:
		from = "its last runs"
	case uses > 0:
		from = kind + " in this project"
	}
	return lasts, uses, from
}

func (d *Daemon) enqueue(c *connection, m Msg) *job {
	t := &job{reg: *m.Job, request: m.Request, cx: c, position: -1}
	t.reg.Relaunch, t.reg.Kind = m.Relaunch, m.Request.Kind()
	if m.Adopt {
		if t.reg.ID == 0 || d.jobs[t.reg.ID] != nil {
			return nil
		}
		t.plan = d.planFor(t.reg.ID, m.Request)
		t.plan.Granted, t.plan.Takes = t.reg.CoresGranted, t.reg.Reserved()
		t.pid, t.startMark = m.PID, proc.StartedAt(m.PID)
		if d.hist != nil { // whoever launched it does not know how its machine counted
			if x, err := d.hist.One(t.reg.ID); err == nil && x != nil {
				t.reg.ByUse = x.ByUse
			}
		}
		d.jobs[t.reg.ID] = t
		d.plan.Adopt(t.plan, d.local)
		if t.reg.Key == "" || t.reg.Key == d.local.Key {
			t.plan.Started = t.reg.StartedAt
			d.getsIn(t.plan, true)
			d.stillAside(t)
		}
		d.reg.Printf("#%d taken back after restarting trund", t.reg.ID)
		d.stillMissing = slices.DeleteFunc(d.stillMissing, func(id int) bool { return id == t.reg.ID })
		if d.plan.StillMissing && len(d.stillMissing) == 0 {
			d.plan.StillMissing = false
			d.evaluate()
		}
		d.save(t) // if it had already been taken as finished, it is open again
		d.tellOthers()
		return t
	}
	if !d.takesBack(t, m) {
		t.reg.State, t.reg.QueuedAt = "queued", time.Now()
		if d.hist == nil || d.hist.Create(&t.reg) != nil {
			d.lastID--
			t.reg.ID = d.lastID // negative: it does not clash with those of the history
		}
		t.plan = d.planFor(t.reg.ID, m.Request)
	}
	d.jobs[t.reg.ID] = t
	if !m.Request.Loose {
		d.nameIt(t.reg.Repo, m.Request.Project, time.Now())
	}
	d.plan.Enqueue(t.plan)
	d.evaluate()
	d.trials(t, time.Now())
	d.tellOthers()
	if ch := d.cards[m.Card]; ch != nil {
		delete(d.cards, m.Card)
		ch <- t.reg.ID
	}
	if d.network != nil && !m.Request.Loose {
		go d.network.Colour(m.Request.Project)
	}
	return t
}

// takesBack puts back in its place a job that was already in the queue when trund stopped: it is
// the same one, with its number and what it had waited (0005, R-3). It is false if it is new.
func (d *Daemon) takesBack(t *job, m Msg) bool {
	id := t.reg.ID
	if id <= 0 || d.hist == nil || d.jobs[id] != nil {
		return false
	}
	was, err := d.hist.One(id)
	if err != nil || was == nil || was.Measures == nil || was.CmdOriginal != t.reg.CmdOriginal || was.Cwd != t.reg.Cwd {
		return false
	}
	gap := time.Duration(m.LostMS) * time.Millisecond
	if was.State == "queued" || was.State == "abandoned" { // nothing is known since the last time it was stored
		gap = time.Since(was.Seen())
	}
	mine := t.reg
	t.reg = *was
	t.reg.State, t.reg.End, t.reg.ExitCode, t.reg.Relaunch = "queued", time.Time{}, nil, mine.Relaunch
	t.plan = d.planFor(id, m.Request)
	t.plan.QueuedAt = was.QueuedAt
	t.plan.Waited = plan.AddWait(was.Measures.Waited, plan.Wait{Cause: plan.CauseStopped, MS: max(0, gap.Milliseconds())})
	t.plan.WithRoom = was.Measures.WithRoom
	d.save(t)
	d.reg.Printf("#%d comes back to the queue after restarting trund", id)
	return true
}

func (d *Daemon) save(t *job) (err error) {
	if d.stopped {
		return errStopping
	}
	t.waits()
	if d.hist != nil {
		if err = d.hist.Save(&t.reg); err != nil {
			d.reg.Printf("#%d could not be saved: %v", t.reg.ID, err)
		}
	}
	return err
}

var errStopping = errors.New("trund is stopping")

func (d *Daemon) shut(t *job, state string) error {
	if d.stopped {
		return errStopping
	}
	d.plan.Settle(t.plan, time.Now())
	if t.reg.State = state; t.reg.End.IsZero() {
		t.reg.End = time.Now()
	}
	if t.reg.StartedAt.IsZero() && len(t.reg.Journey) == 0 && t.reason != "" {
		t.reg.Journey = []history.Stage{{Phase: "wait", MS: t.reg.End.Sub(t.reg.QueuedAt).Milliseconds(), TextLine: t.reason}}
	}
	t.leavesECores(d, t.reg.End)
	t.release()
	for _, x := range t.trials {
		if x.alive != nil { // once its copy has arrived, it goes on there
			go x.alive.Close()
		}
	}
	d.plan.Remove(plan.Key{ID: t.reg.ID})
	delete(d.jobs, t.reg.ID)
	err := d.save(t)
	code := "—"
	if t.reg.ExitCode != nil {
		code = fmt.Sprint(*t.reg.ExitCode)
	}
	d.reg.Printf("#%d %s, exit %s", t.reg.ID, text.State(state), code)
	d.finishedJobs++
	d.evaluate()
	d.tellOthers()
	go d.announce()
	return err
}

func (d *Daemon) reply(m Msg) Msg {
	switch m.T {
	case "status":
		return Msg{T: "ok", All: d.state(m.Project)}
	case "dry":
		if m.Request == nil {
			break
		}
		d.setMachines()
		p := d.planFor(0, m.Request)
		mach, n, reason := d.plan.Try(p, time.Now())
		r := Msg{T: "ok", Reason: reason, CPU: d.local.CPU, Cores: min(p.Requested, d.local.Budget)}
		if mach != nil {
			r.Machine, r.Cores, r.Key, r.CPU, r.Away = mach.Name, n, mach.Key, mach.CPU, !mach.Self
		} else {
			mach = d.local
		}
		if mach.ByUse {
			_, _, r.From = d.expects(m.Request)
			r.Takes = mach.Reserves(p, r.Cores)
		}
		if s := p.StepOn(mach); s.Cores > 0 {
			if r.Machine != "" && r.Cores < s.Cores && p.Fewer != "" {
				s.Why += fmt.Sprintf(". Now %d: %s", r.Cores, p.Fewer)
			}
			r.Climbs = &s
			if mach.ByUse && r.Cores > p.Requested {
				if r.Takes, r.From = p.Takes, fmt.Sprintf("%s with %d", NotKnown, r.Cores); s.Expected > 0 && r.Cores == s.Cores {
					r.From = fmt.Sprintf("the last runs with %d cores", r.Cores)
				}
			}
		}
		if !r.Away {
			l := system.Limiting(d.cfg.OS, d.local.CPU, r.Cores, 0)
			if r.Limit = &l; !p.Says {
				r.Ports = p.Ports
			}
		}
		return r
	case "hello":
		// --host accepts the name ignoring letter case (0002, R-14).
		r := Msg{T: "ok", Machine: d.local.Name, Key: d.local.Key}
		if m.Host != "" {
			k, err := d.peer(m.Host)
			if err != nil {
				return Msg{T: "error", Code: plan.NoCapable, Error: err.Error()}
			}
			r.Key, r.Away = k, k != d.local.Key
		}
		if d.network != nil {
			r.Others = len(d.network.Doc().Members(d.network.Self())) - 1
		}
		if m.Request != nil {
			r.Stays = d.knowledge.Stay[ofCommand(m.Request.Project, m.Request.Fingerprint)]
			r.NotHere = m.Request.plan(0).Missing(d.local)
		}
		return r
	case "overlap": // of a job that ran here, launched by the machine with that key; without one, by this one
		return Msg{T: "ok", Overlap: d.overlapOf(m.Key, m.ID)}
	case "job":
		if t := d.jobs[m.ID]; t != nil {
			return Msg{T: "ok", Job: &t.reg}
		}
		if d.hist != nil {
			if t, _ := d.hist.One(m.ID); t != nil {
				return Msg{T: "ok", Job: t}
			}
		}
		return Msg{T: "error", Error: fmt.Sprintf("job #%d does not exist", m.ID)}
	case "cancel":
		if err := d.cancelJob(m.ID, d.local.Name); err != nil {
			return Msg{T: "error", Error: err.Error()}
		}
		return Msg{T: "ok"}
	case "bump":
		if !d.plan.Bump(m.ID) {
			return Msg{T: "error", Error: fmt.Sprintf("#%d is not in the queue", m.ID)}
		}
		d.reg.Printf("#%d moves to the front of the queue", m.ID)
		d.evaluate()
		return Msg{T: "ok"}
	case "pause", "resume":
		d.plan.Paused = m.T == "pause"
		d.reg.Printf("queue %s", map[bool]string{true: "paused", false: "resumed"}[d.plan.Paused])
		d.evaluate()
		return Msg{T: "ok"}
	case "stop":
		select {
		case <-d.end:
		default:
			d.stop() // before answering: afterwards it no longer writes anything
			close(d.end)
		}
		return Msg{T: "ok"}
	}
	return Msg{T: "error", Error: "unknown request: " + m.T}
}

// state is the snapshot; with a project, what finished lately is only its own (0013, R-20).
func (d *Daemon) state(project string) *State {
	e := &State{Version: version.Full(), PID: os.Getpid(), Paused: d.plan.Paused, Running: append([]history.Job{}, d.runningJobs()...), Queue: []InQueue{},
		Machines: d.machines(), Config: d.configError}
	if d.network != nil {
		e.Mode, e.Notices = d.network.Doc().Mode.V, d.network.Notices()
		if _, err := d.network.Port(); err != nil {
			e.Port = err.Error()
		}
	}
	for i, p := range d.plan.Queue {
		e.Queue = append(e.Queue, InQueue{d.jobs[p.ID].reg, i + 1, p.Reason})
	}
	switch {
	case d.hist == nil:
	case project != "":
		e.Recent, _ = d.hist.RecentOf(project, 5)
	default:
		e.Recent, _ = d.hist.Recent(5)
	}
	return e
}

// logFile is daemon.log: 5 files of 10 MB at most (RNF-24).
type logFile struct {
	mu   sync.Mutex
	path string
	f    *os.File
	n    int64
}

const (
	maxLog = 10 << 20
	files  = 5
)

// Write records what an executor writes.
func (r *logFile) Write(b []byte) (int, error) {
	if s := strings.TrimSpace(string(b)); s != "" {
		r.Printf("executor: %s", s)
	}
	return len(b), nil
}

func (r *logFile) Printf(f string, a ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f != nil && r.n > maxLog {
		r.f.Close()
		r.f = nil
		for i := files - 1; i > 0; i-- {
			from := r.path
			if i > 1 {
				from = fmt.Sprintf("%s.%d", r.path, i-1)
			}
			_ = os.Rename(from, fmt.Sprintf("%s.%d", r.path, i))
		}
	}
	if r.f == nil {
		g, err := os.OpenFile(r.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return
		}
		r.f, r.n = g, 0
		if st, err := g.Stat(); err == nil {
			r.n = st.Size()
		}
	}
	l := time.Now().Format("2006-01-02 15:04:05.000 ") + strings.ReplaceAll(fmt.Sprintf(f, a...), "\n", " ") + "\n"
	n, _ := r.f.WriteString(l)
	r.n += int64(n)
}
