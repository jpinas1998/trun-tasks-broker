package daemon

import (
	"context"
	"encoding/json"
	"io"
	"regexp"
	"time"

	"trun/core/channel"
	"trun/core/config"
	"trun/core/group"
	"trun/core/link"
	"trun/core/plan"
	"trun/core/system"
)

const (
	roomDeadline = 5 * time.Second // how long it takes at most to reach the other machine
	roomWait     = 5 * time.Second // how long the other one may hold the request if only the spacing is missing
	noAsk        = 3 * time.Second // to one that has said no
	noCall       = 10 * time.Second
)

// asksRoom and givesRoom are the request for cores to another machine (R-6). The connection it
// is made on is the reservation: it lasts as long as that does, and the job goes over it
// afterwards.
type asksRoom struct {
	Request    *Request   `json:"request"`
	RunningJob RunningJob `json:"running_job"`
	Alive      []int      `json:"alive,omitempty"` // the ones it already has there; the rest are ending
	Now        bool       `json:"now,omitempty"`   // it is to be tried even if it has just been (0007, R-24)
}

type givesRoom struct {
	Cores    int         `json:"cores"`
	Takes    plan.Tenths `json:"cores_taken,omitempty"`
	Reason   string      `json:"reason,omitempty"`
	Waits    bool        `json:"waits,omitempty"` // only the pause between two jobs is missing
	Limit    string      `json:"limit,omitempty"`
	FirstRun *FirstRun   `json:"first_run,omitempty"`

	Cause plan.Wait   `json:"cause,omitzero"` // why not (0005, R-4)
	Held  []plan.Wait `json:"held,omitempty"` // how long the request was held, by cause

	Uses []string `json:"uses,omitempty"` // what it shares there, with the variables of that machine
}

// seenFrom names the jobs in an answer as this machine does: the other one leaves out the
// owner of its own jobs, and here that means the ones launched here.
func seenFrom(self, other string, w plan.Wait) plan.Wait {
	switch {
	case w.ID == 0:
	case w.From == "":
		w.From = other
	case w.From == self:
		w.From = ""
	}
	return w
}

// asksMachine makes the request over a new connection, which is not nil if there is one to close.
func (d *Daemon) asksMachine(key, kind string, body []byte) (e *channel.Conn, r givesRoom, err error) {
	ctx, end := context.WithTimeout(context.Background(), roomDeadline)
	defer end()
	if e, err = d.network.Open(ctx, key, link.Header{Kind: kind, Body: body}); err == nil {
		err = e.Receive(&r, roomDeadline+roomWait)
	}
	return e, r, err
}

// reserve asks the machine the planner has chosen for room. Without d.mu.
func (d *Daemon) reserve(t *job, key string) {
	d.mu.Lock()
	p, id := *t.request, t.reg.ID
	p.Folder = d.network.Self() + ":" + p.Folder // the same path on two machines is two folders
	p.UsualMS, p.Expected = t.plan.Usual.Milliseconds(), t.plan.Expected
	if m := d.plan.Machine(key); m != nil {
		s := t.plan.StepOn(m)
		p.Step, p.StepExpected = s.Cores, s.Expected
	}
	p.Mode, p.Max = t.plan.Mode, t.plan.Max // the setting may have changed while it waited
	x := asksRoom{Request: &p, RunningJob: RunningJob{ID: id, Project: p.Project, Folder: p.Folder, Repo: t.reg.Repo, Worktree: t.reg.Worktree,
		Runner: t.reg.Runner, CommandLine: t.reg.CmdOriginal, Writes: t.plan.Writes, Kind: t.plan.Kind,
		Toml: p.Toml, UsualMS: t.plan.Usual.Milliseconds()}}
	for n, o := range d.jobs {
		if n != id && o.plan.Machine == key && (o.alive != nil || o.plan.Reserving) {
			x.Alive = append(x.Alive, n)
		}
		if o.help != nil && o.help.alive != nil && o.help.plan.Machine == key {
			x.Alive = append(x.Alive, -n)
		}
	}
	b, _ := json.Marshal(x)
	d.mu.Unlock()

	e, r, err := d.asksMachine(key, "job", b)

	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopped { // it will ask for its turn again
		if e != nil {
			e.Close()
		}
		return
	}
	now := time.Now()
	r.Cause = seenFrom(d.local.Key, key, r.Cause)
	for i := range r.Held {
		r.Held[i] = seenFrom(d.local.Key, key, r.Held[i])
	}
	m := d.plan.Machine(key)
	if d.jobs[id] != t || !t.plan.Reserving || t.plan.Machine != key || m == nil || err != nil || r.Cores < 1 {
		if e != nil {
			e.Close()
		}
		if d.jobs[id] != t || !t.plan.Reserving || t.plan.Machine != key {
			return // it was cancelled in the meantime
		}
		name := key
		if m != nil {
			name = m.Name
		}
		until, reason := now.Add(noAsk), name+" cannot now: "+numbers.ReplaceAllString(r.Reason, name+"/$1")
		switch {
		case err != nil:
			until, reason = now.Add(noCall), name+" does not answer"
			d.reg.Printf("#%d: %s does not answer: %v", id, name, err)
		case r.Waits:
			until = now // it is waited for: the order does not change because of the pause between two jobs (R-2)
		}
		d.plan.Refuse(t.plan, plan.Refusal{Reason: reason, Cause: r.Cause, Held: r.Held, Until: until}, now)
		d.evaluate()
		return
	}
	d.plan.Confirm(t.plan, r.Cores, r.Takes, r.Held, now)
	t.plan.Uses = r.Uses
	t.alive = e.Live()
	d.admit(t, m, system.Limit{TextLine: r.Limit}, e.Network, r.FirstRun)
	d.trials(t, now)
	d.evaluate()
}

// numbers are those of the jobs that a machine names in its reasons: here, `mini/7`, as in the rest
// of the screens.
var numbers = regexp.MustCompile(`#(\d+)`)

// NoGap: it is not worth waiting to run alone (0006, R-8).
const NoGap = "NO_GAP"

// admit tells whoever launched it. With d.mu held.
func (d *Daemon) admit(t *job, m *plan.Machine, lim system.Limit, network string, firstRun *FirstRun) {
	p, now := t.plan, time.Now()
	t.reg.Machine, t.reg.Key, t.reg.Network, t.reg.CoresGranted, t.reg.Taken, t.reg.OSLimit = m.Name, m.Key, network, p.Granted, p.Taken(), lim.TextLine
	t.reg.State, t.reg.StartedAt, t.reg.ByUse = "running", now, m.ByUse
	d.save(t) // before telling it: if trund stops now, the others still know how it ends (0005, R-2)
	d.reg.Printf("#%d admitted on %s with %d of %d requested cores, %s of its budget, %s, after %s: %s [%s@%s %s]", p.ID, m.Name, p.Granted, p.Requested, p.Taken(),
		lim.TextLine, now.Sub(p.QueuedAt).Round(time.Millisecond), p.Assigned, t.reg.Repo, t.reg.Worktree, t.reg.Runner)
	t.cx.send(Msg{T: "admit", ID: p.ID, Machine: m.Name, Key: m.Key, Away: !m.Self, Network: network, Cores: p.Granted, Takes: p.Taken(), Reason: p.Assigned,
		CPU: m.CPU, Limit: &lim, Notice: p.Notice, Last: p.Last, Before: p.Before, FirstRun: firstRun, Notices: d.notices(), NotHere: p.Missing(d.local), Broken: d.saysBroken(p, now)})
	d.tellOthers()
}

// tunnel carries the bytes between the client and the machine that runs it. It does not look at
// them.
func (d *Daemon) tunnel(c *connection, id int, trial string) {
	d.mu.Lock()
	t := d.jobs[id]
	if t != nil && trial != "" && trial != HelpTunnel {
		v, over := t.trialTunnel(trial)
		if d.mu.Unlock(); v == nil {
			c.send(Msg{T: "error", Error: "the trial is no longer there"})
			return
		}
		c.send(Msg{T: "ok"})
		_ = c.SetWriteDeadline(time.Time{})
		carry(c, v)
		v.Close()
		d.mu.Lock()
		over()
		d.mu.Unlock()
		return
	}
	var v *channel.Live
	switch {
	case t == nil:
	case trial != HelpTunnel:
		v = t.alive
	case t.help != nil:
		v = t.help.alive
	}
	if v == nil {
		d.mu.Unlock()
		c.send(Msg{T: "error", Code: "LEASE_EXPIRED", Error: "the reservation is no longer there"})
		return
	}
	d.mu.Unlock()
	c.send(Msg{T: "ok"})
	_ = c.SetWriteDeadline(time.Time{}) // a stopped client only holds itself up
	err := carry(c, v)
	d.mu.Lock()
	cutOff := err != nil && t.alive == v // if not, this machine closed it at the end
	d.mu.Unlock()
	if cutOff {
		d.reg.Printf("#%d: cut off with %s: %v", id, t.reg.Machine, err)
	}
	v.Close()
}

func carry(c *connection, v *channel.Live) error {
	go func() {
		_, _ = io.Copy(v, c.Conn)
		_ = v.EndWrite()
	}()
	_, err := io.Copy(c.Conn, v)
	return err
}

// release closes the reservation it has on another machine. With d.mu held.
func (t *job) release() {
	if t.alive != nil {
		go t.alive.Close()
		t.alive = nil
	}
}

// again gives back to the queue a job that had already left: it was cut off, something was
// missing there or it has to be checked here. With d.mu held.
func (d *Daemon) again(t *job, p *Request) {
	if p.Again { // it ran with others of its project around it, and is repeated alone (0006, R-8; 0016, R-5)
		m := d.local
		if x := d.plan.Machine(p.Host); x != nil && p.Here == "" {
			m = x
		}
		if why := d.noGap(t.plan, m, !p.Alone); why != "" {
			t.release()
			t.cx.send(Msg{T: "none", ID: t.reg.ID, Code: NoGap, Reason: why})
			return
		}
	}
	t.release()
	t.request, t.pid, t.aside = p, 0, nil
	p.putInto(t.plan)
	d.cap(t.plan)
	d.fill(t.plan, p)
	t.reg.State, t.reg.Help, t.position, t.ranUntil = "queued", nil, -1, time.Now()
	d.plan.Requeue(t.plan)
	d.save(t)
	d.reg.Printf("#%d goes back to the queue: check here %v, without %d machines", t.reg.ID, p.Recheck, len(p.Avoid))
	d.evaluate()
}

// setMachines passes the planner the last thing known about each machine, in the group's order.
// With d.mu held.
func (d *Daemon) setMachines() {
	d.local.Marks, d.local.FreeRAM, d.local.Apart = d.knowledge.Marks, freeRAM(), apartOnes(d.knowledge.keptApart(time.Now()))
	d.plan.Waits = time.Duration(d.cfg.Admission.MachineWaitS * float64(time.Second))
	if d.network == nil {
		return
	}
	d.plan.ToFreest = d.network.Doc().Mode.V == group.ToFreest
	var ms []*plan.Machine
	for _, e := range d.machines() {
		m := d.plan.Machine(e.Key)
		if m == nil {
			m = &plan.Machine{Key: e.Key, FreeRAM: -1} // it says so itself when it is asked for room
			d.plan.Add(m)
		}
		m.Name, m.SwitchedOff = e.Name, !e.Use
		ms = append(ms, m)
		if e.Self {
			continue
		}
		m.Budget, m.CPU, m.HeldBack, m.NotTaking, m.Marks, m.Capabilities, m.Apart = e.Budget, e.CPU, e.HeldBack, e.NotTaking, e.Marks, capabilities(e.Capabilities), apartOnes(e.Apart)
		m.ByRecipe, m.ByFile, m.Recipes, m.ByUse, m.TestCores = e.ByRecipe, e.ByFile, e.Recipes, e.ByUse, e.TestCores
		m.Offline = false
		switch e.State {
		case Down:
			m.NotTaking, m.Offline = "offline", true
		case OtherVersion:
			m.NotTaking = "it has another version of trun"
		}
		m.Guests = nil
		for _, c := range e.RunningJobs {
			if c.Origin != d.local.Key { // the ones from here are already counted
				m.Guests = append(m.Guests, c.job())
			}
		}
	}
	d.plan.Machines = ms
}

// freeRAM is the % of the memory that is available, looked at when it is asked (0006, R-13);
// negative if it is not known.
func freeRAM() float64 {
	total, used := system.Memory()
	if total <= 0 {
		return -1
	}
	return 100 * float64(total-used) / float64(total)
}

// cap puts the common setting on a job whose project does not have its own (0006, R-15).
func (d *Daemon) cap(t *plan.Job) {
	if !t.OwnMode {
		t.Mode, t.Max, _ = config.Concurrency(d.cfg.Admission.Concurrency)
	}
}

// tellOthers tells the others that something has changed here, without waiting for the
// heartbeat.
func (d *Daemon) tellOthers() {
	select {
	case d.changedCh <- struct{}{}:
	default:
	}
}

func (d *Daemon) counting(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.changedCh:
			time.Sleep(50 * time.Millisecond) // what changes at once goes together
			d.network.Beat()
		}
	}
}
