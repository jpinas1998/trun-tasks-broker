package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"trun/internal/history"
	"trun/internal/plan"
	"trun/internal/shell"
)

// This file is what trund does for `trun recipe` (0007, R-24).

// OnMachine is how what a command needs is on another machine.
type OnMachine struct {
	Key     string    `json:"key"`
	Peer    string    `json:"peer"`
	System  string    `json:"system"`
	State   string    `json:"state"` // ready, broken, unchecked, trying or cancelled; empty, it has not been tried
	Cause   string    `json:"cause,omitempty"`
	Missing string    `json:"missing,omitempty"`
	When    time.Time `json:"when,omitzero"`
	Away    string    `json:"away,omitempty"` // why it cannot be tried there now
	Output  []byte    `json:"output,omitempty"`
}

// onMachines says how what each command needs is on each of the other machines. What came out is asked
// of the ones where it failed.
func (d *Daemon) onMachines(ctx context.Context, rs []*Request) [][]OnMachine {
	r := make([][]OnMachine, len(rs))
	var all sync.WaitGroup
	d.mu.Lock()
	d.setMachines()
	ms, now := d.machines(), time.Now()
	for i, x := range rs {
		if x == nil {
			continue
		}
		t := x.plan(0)
		for _, m := range ms {
			p := d.plan.Machine(m.Key)
			if m.Self || p == nil {
				continue
			}
			o := OnMachine{Key: m.Key, Peer: m.Name, System: m.System, Away: p.NotTaking}
			state, l := t.Stage(p, now)
			if l != nil {
				o.State, o.Cause, o.Missing, o.When = state, l.Cause, l.Missing, l.When
			} else if len(t.Needs) == 0 {
				o.State = plan.Prepared
			}
			if s := t.Missing(p); s != "" && o.Away == "" {
				o.Away = s
			}
			if p.SwitchedOff && o.Away == "" {
				o.Away = "\"Use\" is switched off"
			}
			if !m.ByRecipe && o.Away == "" {
				o.Away = "its version of trun does not try environments: update it"
			}
			r[i] = append(r[i], o)
		}
	}
	d.mu.Unlock()
	for i := range r {
		for j := range r[i] {
			if o := &r[i][j]; (o.State == plan.Broken || o.State == plan.Unchecked) && o.Missing == "" {
				all.Go(func() {
					var x *NotInstalled
					if b, _, err := d.query(ctx, o.Key, Query{What: "recipe", Project: rs[i].Project, Needs: rs[i].Needs}); err == nil && json.Unmarshal(b, &x) == nil && x != nil {
						o.Output = x.Output
					}
				})
			}
		}
	}
	all.Wait()
	return r
}

// lastCommands are the ones launched from a folder of here in the last month, without repeating them
// and from the last to the first.
func (d *Daemon) lastCommands(folder string) (r [][]string) {
	if d.hist == nil {
		return nil
	}
	ts, err := d.hist.Finished(history.Filter{Since: time.Now().AddDate(0, -1, 0), N: 500})
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	for _, t := range ts {
		if t.From != "" || t.Cwd != folder || seen[t.CmdOriginal] || strings.Contains(t.CmdOriginal, "***") {
			continue // with a secret in it, the command is not known
		}
		seen[t.CmdOriginal] = true
		if a, simple := shell.Split(t.CmdOriginal); simple && len(a) > 0 {
			r = append(r, a)
		}
	}
	return r
}

// prepare asks a machine to try now what a command needs, for somebody who waits for it. If it can,
// the connection becomes the one of its copy; if not, it says why.
func (d *Daemon) prepare(c *connection, m Msg) {
	if d.network == nil || m.Request == nil || m.Job == nil {
		c.send(Msg{T: "error", Error: "there are no other machines"})
		return
	}
	p := *m.Request
	d.mu.Lock()
	d.prepared++
	id := manyJobs + d.prepared
	p.Folder = d.network.Self() + ":" + p.Folder
	b, _ := json.Marshal(asksRoom{Request: &p, Now: true, RunningJob: RunningJob{ID: id, Project: p.Project, Folder: p.Folder, Repo: m.Job.Repo, Worktree: m.Job.Worktree,
		Runner: m.Job.Runner, CommandLine: m.Job.CmdOriginal, Kind: "trial", Trial: true}})
	name := d.name(m.Key)
	d.mu.Unlock()
	e, r, err := d.asksMachine(m.Key, "trial", b)
	if err != nil {
		if e != nil {
			e.Close()
		}
		c.send(Msg{T: "waits", Machine: name, Reason: "it does not answer"})
		return
	}
	if r.Cores < 1 {
		e.Close()
		c.send(Msg{T: "waits", Machine: name, Reason: r.Reason})
		return
	}
	d.reg.Printf("%s tries what %s needs, because it has been asked for", name, p.Project)
	c.send(Msg{T: "ok", Machine: name, Cores: r.Cores, ID: id})
	_ = c.SetWriteDeadline(time.Time{})
	v := e.Live()
	_ = carry(c, v)
	v.Close()
}

// manyJobs keeps the numbers of these trials away from those of the jobs.
const manyJobs = 1_000_000_000
