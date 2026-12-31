package daemon

import (
	"encoding/json"
	"os"
	"time"

	"trun/core/config"
	"trun/core/history"
)

// This file takes to each machine what the others have finished and the last thing known about
// the ones that are not there (0004, R-3).

const digestBatch = 200

// A machine says "there are finished jobs" and the others ask it from the last one they have:
// that way it does not matter how many get lost on the way.
type digests struct {
	Jobs []history.Job `json:"jobs"`
	More bool          `json:"more,omitempty"`
}

// announce tells the others that there is one more job in the history. Without d.mu.
func (d *Daemon) announce() {
	if d.network == nil || d.hist == nil {
		return
	}
	for _, m := range d.network.Doc().Members(d.network.Self()) {
		if m.Key != d.network.Self() {
			_ = d.network.Send(m.Key, "finished", nil)
		}
	}
}

func (d *Daemon) askDigests(key string) {
	if d.hist != nil {
		_ = d.network.Send(key, "give", d.hist.TurnOf(key))
	}
}

func (d *Daemon) giveDigests(key string, turn int64) {
	if d.hist == nil {
		return
	}
	ts, err := d.hist.ClosedSince(turn, d.keepsSince(), digestBatch)
	if err != nil || len(ts) == 0 {
		return
	}
	_ = d.network.Send(key, "digests", digests{ts, len(ts) == digestBatch})
}

// keepsSince: what spends the most CPU is looked at over 7 days, even if the output is deleted
// earlier.
func (d *Daemon) keepsSince() time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	return time.Now().AddDate(0, 0, -max(7, d.days[0]))
}

// skewOf is what has to be added to the times of a machine to get the ones here.
func (d *Daemon) skewOf(key string) time.Duration {
	d.mu.Lock()
	defer d.mu.Unlock()
	if l := d.remotePeers[key]; l != nil {
		return l.skew
	}
	return 0
}

func (d *Daemon) digestsArrive(key string, r digests) {
	if skew := d.skewOf(key); skew != 0 {
		for i := range r.Jobs {
			r.Jobs[i].Shift(skew)
		}
	}
	if err := d.hist.Receive(key, r.Jobs); err != nil {
		d.notSaved("what the others have finished", err)
		return
	}
	d.mu.Lock()
	d.finishedJobs++
	d.mu.Unlock()
	if r.More {
		d.askDigests(key)
	}
}

// leavesGroup: this machine has been unlinked, or it has left. The others keep its digests, and
// it deletes theirs (R-23).
func (d *Daemon) leavesGroup() {
	if d.hist != nil {
		if err := d.hist.ForgetPeers(); err != nil {
			d.reg.Printf("the others' history could not be deleted: %v", err)
		}
	}
	d.mu.Lock()
	d.finishedJobs++
	d.mu.Unlock()
}

// The last thing known about each machine, in case trund restarts with one of them offline.

type seenOne struct {
	State MachineState `json:"state"`
	Since int64        `json:"since"`
}

func seenPath() string { return config.Path("machines.json") }

func (d *Daemon) readSeen() {
	var vs map[string]seenOne
	if b, err := os.ReadFile(seenPath()); err != nil || json.Unmarshal(b, &vs) != nil {
		return
	}
	for k, v := range vs {
		d.remotePeers[k] = &remotePeer{state: v.State, since: time.UnixMilli(v.Since)}
	}
}

// saveSeen with d.mu held.
func (d *Daemon) saveSeen() {
	if d.network == nil {
		return
	}
	vs := map[string]seenOne{}
	for k, l := range d.remotePeers {
		v := seenOne{l.state, l.since.UnixMilli()}
		if l.since.IsZero() {
			v.Since = time.Now().UnixMilli()
		}
		v.State.LaunchedJobs, v.State.RunningJobs = nil, nil
		vs[k] = v
	}
	b, _ := json.Marshal(vs)
	if err := config.WriteAtomic(seenPath(), b, 0o600); err != nil {
		d.reg.Printf("the last thing known about the others could not be saved: %v", err)
	}
}

// launched are the jobs of this machine that are queued or running. With d.mu held.
func (d *Daemon) launched() []Launched {
	r := []Launched{}
	one := func(t *job) Launched {
		x := t.reg
		return Launched{From: d.local.Key, ID: x.ID, Project: x.Project, Loose: x.Loose, Repo: x.Repo, Worktree: x.Worktree, Runner: x.Runner, CommandLine: x.Digest().CmdOriginal,
			Origin: x.Origin, State: x.State, Peer: x.Key, Cores: x.CoresGranted, Takes: x.Taken, QueuedAt: x.QueuedAt, StartedAt: x.StartedAt, Help: x.Help}
	}
	for _, t := range d.jobs {
		if t.plan.Granted > 0 && !t.plan.Reserving {
			l := one(t)
			if h := t.help; h != nil && h.plan != nil && h.plan.Granted > 0 {
				l.Helper, l.HelperCores = h.plan.Machine, h.plan.Granted
			}
			r = append(r, l)
		}
	}
	for i, p := range d.plan.Queue {
		l := one(d.jobs[p.ID])
		l.State, l.Peer, l.Cores, l.Takes, l.Position, l.Reason, l.StartedAt = "queued", "", 0, 0, i+1, p.Reason, time.Time{}
		l.Measures = d.jobs[p.ID].waiting()
		r = append(r, l)
	}
	return r
}

// noteCPU stores the average of each minute of the last hour. With d.mu held.
func (d *Daemon) noteCPU(c float64, now time.Time) {
	const minutes = 60
	h := &d.hour
	if m := now.Unix() / 60; m != h.minute {
		if h.n > 0 {
			h.halves = append(h.halves, int(h.sum/float64(h.n)+0.5))
			for i := h.minute + 1; i < m && len(h.halves) < 2*minutes; i++ { // the machine was asleep
				h.halves = append(h.halves, -1)
			}
			h.halves = h.halves[max(0, len(h.halves)-minutes):]
		}
		h.minute, h.sum, h.n = m, 0, 0
	}
	h.sum += c
	h.n++
}

type cpuHour struct {
	halves []int
	minute int64
	sum    float64
	n      int
}

// setExtras adds what only the panel uses. With d.mu held.
func (d *Daemon) setExtras(e *MachineState) {
	e.LaunchedJobs, e.CPUHour, e.Cleanup, e.Claude, e.Startup, e.NoSession = d.launched(), d.hour.halves, d.cleanup, d.claude, d.starts, d.noSession
	e.RAM, e.RAMUsed = float64(d.ram[0]>>20)/1024, float64(d.ram[1]>>20)/1024
	e.Clock = time.Now().UnixMilli()
}
