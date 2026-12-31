package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"trun/core/channel"
	"trun/core/config"
	"trun/core/environ"
	"trun/core/history"
	"trun/core/link"
	"trun/core/mirror"
	"trun/core/plan"
	"trun/core/proc"
	"trun/core/profile"
	"trun/core/remote"
	"trun/core/system"
)

// guest is a job from another machine that runs on this one.
type guest struct {
	runs RunningJob
	e    *channel.Conn

	aside *aside
	pid   int // of its executor

	// Only if it is a trial (trials.go)
	trying  []plan.Ready
	stop    chan struct{} // closed to cancel it
	stopped bool
}

// receiveJob decides whether there is room for a job from another machine and, if there is, runs
// it. It returns when nothing of it is left.
func (d *Daemon) receiveJob(e *channel.Conn, c link.Header) {
	defer e.Close()
	var x asksRoom
	if json.Unmarshal(c.Body, &x) != nil || x.Request == nil {
		return
	}
	k, helps := plan.Key{Origin: e.Key, ID: x.RunningJob.ID}, x.RunningJob.Helps
	if helps {
		k.ID = -k.ID // it does not clash with the job itself
	}
	p := x.Request.plan(k.ID)
	p.Origin, p.Helps = e.Key, helps
	looked := false // at what the variables of this machine make it use
	var r givesRoom
	var a remote.HostInfo
	var g *guest
	var held []plan.Wait
	var cause plan.Wait
	last := time.Now()
	for limit := time.Now().Add(roomWait); ; time.Sleep(50 * time.Millisecond) {
		d.mu.Lock()
		if n := time.Since(last).Milliseconds(); n > 0 {
			last = last.Add(time.Duration(n) * time.Millisecond)
			if cause.MS = n; cause.Cause != "" {
				held = plan.AddWait(held, cause)
			}
		}
		r = givesRoom{}
		switch {
		case d.stopped:
			r.Reason = "it is stopping"
		case d.guests[k] != nil:
			r.Reason, r.Waits, r.Cause = "it is still finishing that same job", true, plan.Wait{Cause: plan.CauseReply}
		case d.environ == nil:
			r.Reason, r.Waits, r.Cause = "it is starting", true, plan.Wait{Cause: plan.CauseStopped}
		case d.lowDisk():
			r.Reason, r.Cause = d.noRoom(), plan.Wait{Cause: plan.CauseMachine}
		default:
			d.setMachines()
			p.Ports = d.knowledge.ports(p.Project, p.Command, time.Now())
			if u := x.Request.Use; !looked && u != nil && u.Open {
				if v := profile.OfMachine(d.environ, d.cfg.Copy.StayHere, u.Names); v != "" {
					p.Uses = append(slices.Clip(p.Uses), profile.Database)
					d.reg.Printf("#%d from %s uses the database of its project here, because of %s", k.ID, d.name(e.Key), v)
				}
			}
			looked = true
			if w := d.finishing(k, p, x); w != nil && time.Now().Before(limit) {
				r.Reason, r.Waits, r.Cause = "it is finishing the previous job", true, *w
				break
			}
			if helps && !d.hasPassed(p.Project, p.Runner) {
				r.Reason, r.Cause = neverPassed, plan.Wait{Cause: plan.CauseMachine}
				break
			}
			if helps && len(p.Uses) > 0 {
				r.Reason, r.Cause = "it uses what others use there", plan.Wait{Cause: plan.CauseMachine}
				break
			}
			cede := d.plan.Cede
			if helps {
				cede = d.plan.Help
			}
			y := cede(p, time.Now())
			r.Cores, r.Takes, r.Reason, r.Waits, r.Cause = y.Cores, y.Takes, y.Reason, y.Retry, y.Cause
		}
		if r.Cores > 0 {
			d.serial++ // the name of the systemd unit must not clash with that of one of our own
			lim := system.Limiting(d.cfg.OS, d.local.CPU, r.Cores, 1_000_000+d.serial)
			r.Uses, x.RunningJob.Uses = p.Uses, p.Uses
			r.Limit, r.FirstRun = lim.TextLine, d.knowledge.trial(x.Request)
			x.RunningJob.Origin, x.RunningJob.Since, x.RunningJob.Cores, x.RunningJob.Takes, x.RunningJob.StartedAt = e.Key, d.name(e.Key), r.Cores, r.Takes, time.Now()
			g = &guest{runs: x.RunningJob, e: e, aside: asideFor(lim, fmt.Sprintf("#%d from %s", k.ID, x.RunningJob.Since), true)}
			d.guests[k] = g
			d.getsIn(p, false)
			a = remote.HostInfo{Peer: folderOf(x.RunningJob.Since, e.Key), Key: e.Key, Limit: lim, Threads: d.cfg.OS.OneBlasThread, Environ: d.environ}
			d.reg.Printf("#%d from %s: %d of %d cores, %s: %s [%s@%s %s]", k.ID, x.RunningJob.Since, r.Cores, p.Requested, lim.TextLine, x.RunningJob.CommandLine,
				x.RunningJob.Repo, x.RunningJob.Worktree, x.RunningJob.Runner)
			d.tellOthers()
		}
		d.mu.Unlock()
		// Until the next look, the request is held for this.
		if r.Cores > 0 || !r.Waits || time.Now().After(limit) {
			break
		}
		cause = r.Cause
	}
	r.Held = held
	if r.Cores < 1 {
		_ = e.Send(r)
		return
	}
	t0 := time.Now()
	err := e.Send(r)
	if err == nil {
		err = d.execute(e, a, g)
	}
	go d.dropAside()
	d.mu.Lock()
	g.leavesECores(d, time.Now())
	delete(d.guests, k)
	d.plan.Remove(k)
	d.reg.Printf("#%d from %s: finishes after %s%s", k.ID, x.RunningJob.Since, time.Since(t0).Round(time.Millisecond), ifErr(err))
	d.evaluate()
	d.tellOthers()
	d.mu.Unlock()
}

// finishing is what holds back a job when the one that asks already gave another as done:
// between two in a row there is a moment when the first is still closing here. Nil if nothing
// does. Call it with d.mu held.
func (d *Daemon) finishing(k plan.Key, p *plan.Job, x asksRoom) *plan.Wait {
	for o, a := range d.guests {
		if o.Origin != k.Origin || o == k || a.runs.Trial || slices.Contains(x.Alive, o.ID) {
			continue
		}
		w := &plan.Wait{Cause: plan.CauseResource, From: o.Origin, ID: o.ID, Project: a.runs.Project}
		if d.local.InTheWay(p, o) {
			return w
		}
		if !d.local.GivesAll(p) {
			w.Cause = plan.CauseCores
			return w
		}
	}
	return nil
}

func ifErr(err error) string {
	if err == nil {
		return ""
	}
	return ": " + err.Error()
}

// executor starts `trun executor` and passes it what only this machine knows.
func (d *Daemon) executor(a remote.HostInfo, g *guest) (c *exec.Cmd, enters io.WriteCloser, leaves io.ReadCloser, err error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, nil, nil, err
	}
	c = exec.Command(exe, "executor")
	c.Dir, c.Env, c.Stderr = "/", append(a.Environ[:len(a.Environ):len(a.Environ)], "TRUN_HOME="+config.Dir()), d.reg
	if v := os.Getenv("GOCOVERDIR"); v != "" { // scripts/coverage.sh: what it goes through counts too
		c.Env = append(c.Env, "GOCOVERDIR="+v)
	}
	if v := os.Getenv(system.TestClone); v != "" {
		c.Env = append(c.Env, system.TestClone+"="+v)
	}
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	enters, err = c.StdinPipe()
	if err != nil {
		return nil, nil, nil, err
	}
	leaves, err = c.StdoutPipe()
	if err != nil {
		return nil, nil, nil, err
	}
	if err := c.Start(); err != nil {
		return nil, nil, nil, err
	}
	d.mu.Lock()
	if g.pid = c.Process.Pid; g.aside != nil {
		g.aside.pid = c.Process.Pid
	}
	d.mu.Unlock()
	if err := remote.NewPipe(nil, enters).SendJSON(remote.THost, a); err != nil {
		enters.Close()
	}
	return c, enters, leaves, nil
}

// execute runs `trun executor` with the connection as input and output (0003, Design). If it is
// cut off, the executor terminates what it launched; if it does not do so in 8 s, it is
// terminated itself.
func (d *Daemon) execute(e *channel.Conn, a remote.HostInfo, g *guest) error {
	c, enters, leavesTo, err := d.executor(a, g)
	if err != nil {
		return err
	}
	v := e.Live()
	defer v.Close()
	cutting := make(chan error, 1)
	go func() {
		_, err := io.Copy(enters, v)
		enters.Close()
		cutting <- err
	}()
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		if _, err := io.Copy(v, leavesTo); err != nil {
			_, _ = io.Copy(io.Discard, leavesTo) // with nobody to read it, the executor has to be able to end
		}
		_ = v.EndWrite()
	}()
	select {
	case <-readDone:
	case err = <-cutting:
		select {
		case <-readDone:
		case <-time.After(8 * time.Second):
			proc.Terminate(c.Process.Pid, time.Second)
			<-readDone
		}
	}
	return joinEnd(err, c.Wait())
}

func joinEnd(cutting, end error) error {
	if cutting != nil {
		return cutting
	}
	return end
}

var notName = regexp.MustCompile(`[^\p{L}\p{N}._-]+`)

// folderOf is where a machine's copies are kept: with its name in sight, but the same one even
// if it is renamed.
func folderOf(name, key string) string {
	h := "-" + mirror.Fingerprint(key)
	es, _ := os.ReadDir(config.Path("work"))
	for _, e := range es {
		if strings.HasSuffix(e.Name(), h) {
			return e.Name()
		}
	}
	return strings.Trim(notName.ReplaceAllString(name, "-"), ".-") + h
}

// readingEnviron keeps up to date what the person's terminal sees (R-17) and, with it, which
// tools there are.
func (d *Daemon) readingEnviron(ctx context.Context) {
	exe, _ := os.Executable()
	for {
		env, err := environ.Load(ctx, exe)
		if ctx.Err() != nil {
			return
		}
		d.mu.Lock()
		if err != nil {
			d.reg.Printf("%v", err)
			if env = d.environ; env == nil {
				env = os.Environ()
			}
		}
		d.mu.Unlock()
		caps := system.Capabilities(env)
		d.mu.Lock()
		d.environ = env
		d.setCapabilities(caps)
		d.evaluate()
		d.tellOthers()
		d.mu.Unlock()
		d.lookInstallation()
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Hour):
		case <-d.reread: // something has just been installed
		}
	}
}

func (d *Daemon) rereadEnviron() {
	select {
	case d.reread <- struct{}{}:
	default:
	}
}

func (d *Daemon) setCapabilities(caps []string) {
	d.caps, d.local.Capabilities = caps, capabilities(caps)
}

// capabilities separates the name from the version: "python 3.12.4".
func capabilities(caps []string) map[string]string {
	r := make(map[string]string, len(caps))
	for _, c := range caps {
		n, v, _ := strings.Cut(c, " ")
		r[n] = v
	}
	return r
}

// lowDisk with d.mu held (R-15).
func (d *Daemon) lowDisk() bool { return d.isLow(d.disk) }

func (d *Daemon) isLow(free int64) bool { return free >= 0 && d.lacks(free) > 0 }

// lacks is how much has to be freed to reach min_free_gb. With d.mu held.
func (d *Daemon) lacks(free int64) int64 {
	if free < 0 {
		return 0
	}
	return max(0, int64(d.cfg.Cleanup.MinFreeGB*(1<<30))-free)
}

// lookDisk measures the disk. If it is short, it first tries to make room, and meanwhile the machine
// still takes jobs (0007, R-19).
func (d *Daemon) lookDisk(ctx context.Context) {
	n := freeDisk(config.Dir())
	total, usedOne := system.Memory()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ram = [2]int64{total, usedOne}
	if d.isLow(n) && !d.makingRoom && time.Since(d.roomAt) >= lookAtDisk {
		d.makingRoom, d.roomAt = true, time.Now()
		go d.makeRoom(ctx)
	}
	if !d.makingRoom || !d.isLow(n) {
		d.noteDisk(n)
	}
}

// noteDisk with d.mu held.
func (d *Daemon) noteDisk(n int64) {
	before := d.lowDisk()
	if d.disk = n; d.lowDisk() != before {
		d.reg.Printf("disk: %.1f GB free", float64(n)/(1<<30))
		d.tellOthers()
	}
}

// noRoom is why a machine with a full disk takes no jobs. With d.mu held.
func (d *Daemon) noRoom() string {
	if d.cleaned.DepsMax == 0 && d.lookedDeps && d.depsBytes() > 0 {
		return "it is low on disk, and a person has to confirm its first clean-up with `trun prune`"
	}
	return "it is low on disk"
}

// deleteCopies removes the other machines' code, once no job uses it any more.
func (d *Daemon) deleteCopies() {
	for limit := time.Now().Add(time.Minute); time.Now().Before(limit); time.Sleep(200 * time.Millisecond) {
		d.mu.Lock()
		n := len(d.guests)
		d.mu.Unlock()
		if n == 0 {
			break
		}
	}
	var err error
	for _, x := range []string{"work", "mirrors", "store", "aside"} { // that one cannot be deleted does not save the others
		err = errors.Join(err, mirror.Remove(config.Path(x)))
	}
	if err != nil {
		d.reg.Printf("not all the copies could be deleted: %v", err)
		return
	}
	d.reg.Printf("copies of the other machines deleted")
}

// cancelGuest asks whoever launched a job to cancel it.
func (d *Daemon) cancelGuest(peer string, id int) error {
	k, err := d.peer(peer)
	if err != nil {
		return err
	}
	if id < 0 {
		_, _, err := d.query(context.Background(), k, Query{What: "cancel", ID: id})
		return err
	}
	if d.network == nil || k == d.network.Self() {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.cancelJob(id, d.local.Name)
	}
	if err := d.network.Send(k, "cancel", id); err != nil {
		return fmt.Errorf("there is no connection with %s", peer)
	}
	return nil
}

// cancelJob with d.mu held. since is the machine it is asked from.
func (d *Daemon) cancelJob(id int, since string) error {
	t := d.jobs[id]
	if t == nil {
		return fmt.Errorf("#%d is neither queued nor running", id)
	}
	d.reg.Printf("#%d: cancellation requested", id)
	t.reg.CancelledFrom = since
	t.cx.send(Msg{T: "cancel"})
	return nil
}

// inUse are the copies a job is using now. With d.mu held.
func (d *Daemon) inUse(folder string) bool {
	for _, a := range d.guests {
		_, root, _ := strings.Cut(a.runs.Folder, ":")
		if strings.HasSuffix(folder, "-"+mirror.Fingerprint(root)) && strings.HasSuffix(filepath.Dir(folder), "-"+mirror.Fingerprint(a.runs.Origin)) {
			return true
		}
	}
	return false
}

// note stores what was learnt from a job, here or on the machine that ran it.
func (d *Daemon) note(a Learned) {
	here := a.Ran != nil && a.Peer == d.local.Key
	if here && a.Ran.Busy {
		d.lookPorts(time.Now(), true) // the other one may not have been looked at since it opened it
	}
	d.mu.Lock()
	if here {
		d.ran(*a.Ran)
	}
	if a.Stays != "" {
		d.knowledge.Stay[ofCommand(a.Project, a.Fingerprint)] = a.Stays
	}
	if a.Stays != "" || a.Peer == d.local.Key {
		d.saveKnown()
	}
	if a.Together != nil && a.Peer == d.local.Key {
		d.together(*a.Together)
	}
	if a.Fits > 0 && d.hist != nil { // whoever launches is the one that says the steps
		of := history.Of{Project: a.Project, Fingerprint: a.Fingerprint, Runner: a.Runner}
		if a.Unsure {
			of.Runner = ""
		}
		if err := d.hist.Fits(of, a.Peer, a.Fits, time.Now()); err != nil {
			d.reg.Printf("that it passes with %d cores could not be saved: %v", a.Fits, err)
		}
	}
	if a.Suite != nil && d.hist != nil {
		if err := d.hist.LearnSuite(*a.Suite, time.Now()); err != nil {
			d.reg.Printf("what the files of a suite take could not be saved: %v", err)
		}
	}
	if a.Loaded != nil && a.Peer == "" {
		d.loadedHere(a.Project, a.Loaded)
	}
	if l := d.remotePeers[a.Peer]; l != nil && a.Mark != nil { // without waiting for its next heartbeat
		m := *a.Mark
		m.When = time.Now()
		l.state.Marks = append(l.state.Marks, m)
	}
	d.mu.Unlock()
	if d.network == nil || a.Peer == "" || a.Peer == d.network.Self() || a.Mark == nil && !a.Good && !a.DidInstall && a.Together == nil && a.Ran == nil && a.NotInstalled == nil && a.LoadsNothing == "" {
		return
	}
	if err := d.network.Send(a.Peer, "learned", a); err != nil {
		d.reg.Printf("what was checked could not be recorded on another machine: %v", err)
	}
}

// learn: another machine tells how a job of its own that ran here went.
func (d *Daemon) learn(a Learned) {
	if a.Ran != nil && a.Ran.Busy {
		d.lookPorts(time.Now(), true)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	d.knowledge.note(a, now)
	d.knowledge.learnRecipes(a, now)
	d.knowledge.notMissing(d.local.Capabilities, now)
	if a.Together != nil {
		d.together(*a.Together)
	}
	if a.Ran != nil {
		d.ran(*a.Ran)
	}
	if a.Mark != nil {
		d.reg.Printf("this machine is marked for %s: %s", a.Project, a.Mark.Reason)
	}
	d.saveKnown()
	d.tellOthers()
}

func (d *Daemon) tryAgain(project string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.knowledge.tryIt(project)
	d.portsChange()
	d.knowledge.tryRecipes(project, time.Now())
	d.saveKnown()
	d.rereadEnviron()
	d.tellOthers()
}

func (d *Daemon) saveKnown() {
	if err := d.knowledge.save(time.Now()); err != nil {
		d.reg.Printf("projects.json could not be saved: %v", err)
	}
}

// unstick releases the reservations with a machine that no longer have a job behind them (those
// being asked for now do), and tells it which ones are still alive (RF-56). It returns how many
// there were here.
func (d *Daemon) unstick(key string) (n int) {
	d.mu.Lock()
	aliveIDs := []int{}
	if m := d.plan.Machine(key); m != nil {
		for _, p := range m.Running() {
			if t := d.jobs[-p.ID]; p.Origin == "" && p.Helps && t != nil && t.help != nil {
				aliveIDs = append(aliveIDs, p.ID)
			} else if t := d.jobs[p.ID]; p.Origin == "" && t != nil && (t.alive != nil || p.Reserving || m.Self) {
				aliveIDs = append(aliveIDs, p.ID)
			} else if d.guests[plan.Key{Origin: p.Origin, ID: p.ID}] == nil {
				d.plan.Remove(plan.Key{Origin: p.Origin, ID: p.ID})
				n++
			}
		}
	}
	d.evaluate()
	d.mu.Unlock()
	if d.network != nil && key != d.network.Self() {
		_ = d.network.Send(key, "release", aliveIDs)
	}
	return n
}

// releaseStuck cuts off the jobs of a machine that it no longer recognises.
func (d *Daemon) releaseStuck(key string, aliveIDs []int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for k, a := range d.guests {
		if k.Origin == key && !a.runs.Trial && !slices.Contains(aliveIDs, k.ID) {
			d.reg.Printf("#%d from %s: stuck reservation, released", k.ID, a.runs.Since)
			go a.e.Close()
		}
	}
}

func withNetwork(err error) error {
	if err != nil {
		return errors.New("it is not connected")
	}
	return nil
}
