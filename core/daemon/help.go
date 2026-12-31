package daemon

import (
	"bufio"
	"encoding/json"
	"fmt"
	"time"

	"trun/core/channel"
	"trun/core/history"
	"trun/core/plan"
	"trun/core/proc"
	"trun/core/share"
	"trun/core/system"
)

// This file gives a test suite that is running the room of a second machine, which runs some of its files
// (docs/specs/0015-share-a-suite.md, R-4). Whoever launched the suite holds a connection meanwhile: when it
// is closed, that room is free again.

// HelpTunnel is what the tunnel of a helper is asked with, in the place of the machine of a trial.
const HelpTunnel = "help"

// helping is the second machine of a job.
type helping struct {
	plan  *plan.Job
	alive *channel.Live // nil if it is this one
	pid   int
	start int64 // start mark of pid
}

// SuiteFiles is what is known of the test files of a project on a machine, for a command.
type SuiteFiles struct {
	share.Known
	UsualMS int64    `json:"usual_ms,omitempty"` // how long the command usually takes on any machine; 0, it is not known
	Not     []string `json:"not,omitempty"`      // they failed there and passed where the main run was (R-15)
}

// suiteFiles looks it up. Without d.mu: a history may take a moment.
func (d *Daemon) suiteFiles(p *Request, key string) (*SuiteFiles, error) {
	if d.hist == nil {
		return nil, fmt.Errorf("there is no history")
	}
	now := time.Now()
	k, err := d.hist.KnownSuite(history.Of{Project: p.Project, Fingerprint: p.Fingerprint}, key, now)
	if err != nil {
		return nil, err
	}
	not, err := d.hist.Banned(p.Project, key, now)
	lasts, _ := d.hist.Usual(p.Project, p.Fingerprint)
	return &SuiteFiles{Known: k, Not: not, UsualMS: lasts.Milliseconds()}, err
}

// hasPassed says whether a runner has ever passed on this machine in a project. With d.mu held.
func (d *Daemon) hasPassed(project, runner string) bool {
	for _, p := range d.knowledge.PastOnes {
		if p.Project == project && p.Runner == runner {
			return true
		}
	}
	return d.hist != nil && d.hist.PassedOn(project, runner, d.local.Key, true)
}

const neverPassed = "that runner has never passed there in this project"

// help looks for a machine for a suite and, if there is one, holds its room until the connection is
// closed. Without d.mu.
func (d *Daemon) help(c *connection, s *bufio.Scanner, m Msg) {
	d.mu.Lock()
	t, now := d.jobs[m.ID], time.Now()
	if t == nil || d.stopped || t.help != nil || t.reg.State != "running" {
		d.mu.Unlock()
		c.send(Msg{T: "none", Reason: "it is not running"})
		return
	}
	if len(t.plan.Uses) > 0 { // where it runs, which is what this machine did not know
		d.mu.Unlock()
		c.send(Msg{T: "none", Reason: "it shares something with other jobs of its project"})
		return
	}
	h := &helping{}
	t.help = h // nobody else asks meanwhile
	d.setMachines()
	ms := d.plan.Helpers(t.plan, now)
	d.mu.Unlock()

	why := "no other machine can now"
	for _, x := range ms {
		r, refused := d.askHelp(t, h, x)
		if refused != "" {
			why = refused
			continue
		}
		c.send(r)
		for s.Scan() {
			var m Msg
			if json.Unmarshal(s.Bytes(), &m) != nil || m.PID <= 0 {
				continue
			}
			d.mu.Lock()
			h.pid, h.start = m.PID, proc.StartedAt(m.PID)
			if g := d.guests[plan.Key{ID: h.plan.ID}]; g != nil && g.aside != nil {
				g.aside.pid = m.PID
			}
			d.mu.Unlock()
		}
		d.helpEnds(t, h)
		return
	}
	d.mu.Lock()
	t.help = nil
	if why != t.noHelp { // it asks every few seconds
		d.reg.Printf("#%d has no help: %s", m.ID, why)
	}
	t.noHelp = why
	d.mu.Unlock()
	c.send(Msg{T: "none", Reason: why})
}

// askHelp asks a machine for room to help a job, this one included. refused says why not.
func (d *Daemon) askHelp(t *job, h *helping, x *plan.Machine) (r Msg, refused string) {
	d.mu.Lock()
	id, p := t.reg.ID, *t.request
	p.Host = "" // it was not asked for
	var e *channel.Conn
	network := ""
	var lim system.Limit
	if x.Self {
		h.plan = d.planFor(-id, &p)
		h.plan.Helps = true
		if !d.hasPassed(p.Project, p.Runner) {
			d.mu.Unlock()
			return r, neverPassed
		}
		g := d.plan.Help(h.plan, time.Now())
		if g.Cores < 1 {
			d.mu.Unlock()
			return r, g.Reason
		}
		d.serial++
		lim = system.Limiting(d.cfg.OS, d.local.CPU, g.Cores, 1_000_000+d.serial)
		d.guests[plan.Key{ID: -id}] = &guest{runs: d.helperOf(t, h.plan), aside: asideFor(lim, h.plan.Name(), false)}
		d.getsIn(h.plan, false)
	} else {
		key, name := x.Key, x.Name
		p.Folder = d.network.Self() + ":" + p.Folder
		p.UsualMS, p.Expected = t.plan.Usual.Milliseconds(), t.plan.Expected
		s := t.plan.StepOn(x)
		p.Step, p.StepExpected, p.Mode, p.Max = s.Cores, s.Expected, t.plan.Mode, t.plan.Max
		a := asksRoom{Request: &p, RunningJob: d.helperOf(t, t.plan)}
		a.RunningJob.Folder = p.Folder
		for n, o := range d.jobs {
			if o.plan.Machine == key && (o.alive != nil || o.plan.Reserving) {
				a.Alive = append(a.Alive, n)
			}
			if o.help != nil && o.help.alive != nil && o.help.plan.Machine == key {
				a.Alive = append(a.Alive, -n)
			}
		}
		b, _ := json.Marshal(a)
		d.mu.Unlock()
		var g givesRoom
		var err error
		e, g, err = d.asksMachine(key, "job", b)
		d.mu.Lock()
		gone := d.jobs[id] != t || d.stopped || d.plan.Machine(key) == nil
		if err != nil || g.Cores < 1 || gone {
			d.mu.Unlock()
			if e != nil {
				e.Close()
			}
			switch {
			case err != nil:
				return r, name + " does not answer"
			case gone:
				return r, "it is not running"
			}
			return r, g.Reason
		}
		h.plan = t.request.plan(-id)
		h.plan.Helps, h.plan.Uses, h.alive, network = true, g.Uses, e.Live(), e.Network
		lim = system.Limit{TextLine: g.Limit}
		d.plan.Joins(h.plan, key, g.Cores, g.Takes, time.Now())
	}
	defer d.mu.Unlock()
	t.reg.Help = &history.Help{Key: x.Key, Machine: x.Name, Cores: h.plan.Granted, Began: time.Now()}
	d.save(t)
	d.reg.Printf("#%d: %s helps, with %d cores, %s", id, x.Name, h.plan.Granted, lim.TextLine)
	d.tellOthers()
	return Msg{T: "admit", ID: id, Machine: x.Name, Key: x.Key, Away: !x.Self, Network: network, Cores: h.plan.Granted, Takes: h.plan.Taken(), Limit: &lim}, ""
}

// helperOf is what the others are told of the help for a job. With d.mu held.
func (d *Daemon) helperOf(t *job, p *plan.Job) RunningJob {
	return RunningJob{Origin: d.local.Key, Since: d.local.Name, ID: t.reg.ID, Helps: true, Project: p.Project, Folder: d.local.Key + ":" + p.Folder, Repo: t.reg.Repo, Worktree: t.reg.Worktree,
		Runner: t.reg.Runner, CommandLine: t.reg.CmdOriginal, Cores: p.Granted, Takes: p.Taken(), StartedAt: time.Now(), Uses: p.UsesHere, Writes: p.Writes, Kind: p.Kind, Toml: p.Toml}
}

// helpEnds frees the room of a helper. If it runs here and whoever launched it has gone without a
// goodbye, it is terminated (RF-20). Without d.mu.
func (d *Daemon) helpEnds(t *job, h *helping) {
	d.mu.Lock()
	pid, start := h.pid, h.start
	d.mu.Unlock()
	if pid > 0 && start != 0 && proc.StartedAt(pid) == start {
		proc.Terminate(pid, time.Second)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if h.alive != nil {
		go h.alive.Close()
	}
	k := plan.Key{ID: h.plan.ID}
	if g := d.guests[k]; g != nil {
		g.leavesECores(d, time.Now())
		delete(d.guests, k)
	}
	d.plan.Remove(k)
	if t.help == h {
		t.help = nil
	}
	if d.jobs[t.reg.ID] == t && t.reg.Help != nil {
		x := *t.reg.Help // another one: whoever is telling of the job may still be reading that one
		x.End = time.Now()
		t.reg.Help = &x
		d.save(t)
	}
	d.reg.Printf("#%d: the help ends", -k.ID)
	d.evaluate()
	d.tellOthers()
}
