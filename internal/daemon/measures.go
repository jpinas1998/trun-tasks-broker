package daemon

import (
	"slices"
	"time"

	"trun/internal/history"
	"trun/internal/plan"
)

// This file measures how the jobs are being shared out and takes it to the other machines (0005):
// what each job waited and used, and how much of this machine was given to them.

const (
	saveUsageEvery = time.Minute
	asleep         = 5 * time.Second // between two ticks: the machine was suspended
	askEvery       = 10 * time.Minute
)

// usage is what has been spent and is not stored yet.
type usage struct {
	last    time.Time
	savedAt time.Time
	day     string                   // the last one that has its row, and those before
	triedAt time.Time                // when it was last tried to write them
	pending map[string]history.Usage // by day
}

// noteUsage adds the time since the last tick, with d.mu held.
func (d *Daemon) noteUsage(now time.Time) {
	if d.hist == nil || d.stopped {
		return
	}
	u := &d.usage
	if day := now.Format(history.Day); day != u.day && now.Sub(u.triedAt) >= saveUsageEvery { // also the ones it was suspended for whole
		if u.triedAt = now; d.hist.FillUsage(now) == nil {
			u.day = day
		} else {
			d.reg.Printf("the days this machine was off could not be saved")
		}
	}
	if u.pending == nil {
		u.last, u.savedAt, u.pending = now, now, map[string]history.Usage{}
		return
	}
	n := now.Sub(u.last).Milliseconds()
	u.last = u.last.Add(time.Duration(n) * time.Millisecond) // keeps what does not make a full ms
	if n <= 0 || n > asleep.Milliseconds() {
		return
	}
	day := now.Format(history.Day)
	x := u.pending[day]
	x.Day, x.ByTaken, x.OnMS = day, true, x.OnMS+n
	x.BudgetMS, x.ReservedMS = x.BudgetMS+n*int64(d.local.Budget), x.ReservedMS+int64(float64(n)*d.local.Taken().Cores())
	if u.pending[day] = x; now.Sub(u.savedAt) >= saveUsageEvery {
		u.savedAt = now
		d.saveUsage()
	}
}

// saveUsage with d.mu held.
func (d *Daemon) saveUsage() {
	if d.hist == nil || len(d.usage.pending) == 0 || d.usage.day != d.usage.last.Format(history.Day) { // after those before it
		return
	}
	var us []history.Usage
	for _, x := range d.usage.pending {
		us = append(us, x)
	}
	if err := d.hist.AddUsage(us); err != nil {
		d.reg.Printf("how much this machine is used could not be saved: %v", err)
		return // it goes with the next one
	}
	clear(d.usage.pending)
}

// measured is what a machine tells the others: the jobs that changed after the turn it is asked
// for, and all of its days.
type measured struct {
	Jobs  []history.Job   `json:"jobs"`
	Usage []history.Usage `json:"usage,omitempty"`
	More  bool            `json:"more,omitempty"`
}

func (d *Daemon) askMeasures(key string) {
	if d.hist != nil {
		_ = d.network.Send(key, "give_measures", d.hist.MeasuredTurnOf(key))
	}
}

// askAllMeasures asks every machine: what they are used for goes on changing even if no job
// finishes.
func (d *Daemon) askAllMeasures() {
	if d.network == nil || d.hist == nil {
		return
	}
	for _, m := range d.network.Doc().Members(d.network.Self()) {
		if m.Key != d.network.Self() {
			d.askMeasures(m.Key)
		}
	}
}

func (d *Daemon) giveMeasures(key string, turn int64) {
	if d.hist == nil {
		return
	}
	d.mu.Lock()
	if !d.stopped {
		d.saveUsage()
	}
	d.mu.Unlock()
	now := time.Now()
	ts, err := d.hist.MeasuredSince(turn, now.AddDate(0, 0, -history.MeasuredDays), digestBatch)
	if err != nil {
		return
	}
	us, err := d.hist.UsageOf("", now.AddDate(0, 0, -history.MeasuredDays).Format(history.Day))
	if err == nil {
		_ = d.network.Send(key, "measures", measured{ts, us, len(ts) == digestBatch})
	}
}

// notSaved is said unless it is because it is stopping: the others will tell it again.
func (d *Daemon) notSaved(what string, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.stopped {
		d.reg.Printf("%s could not be saved: %v", what, err)
	}
}

func (d *Daemon) measuresArrive(key string, r measured) {
	if skew := d.skewOf(key); skew != 0 {
		for i := range r.Jobs {
			r.Jobs[i].Shift(skew)
		}
	}
	before := d.hist.MeasuredTurnOf(key)
	if err := d.hist.ReceiveMeasures(key, r.Jobs, r.Usage); err != nil {
		d.notSaved("what another machine measured", err)
		return
	}
	if len(r.Jobs) > 0 {
		d.mu.Lock()
		d.finishedJobs++
		d.mu.Unlock()
	}
	if r.More && d.hist.MeasuredTurnOf(key) > before {
		d.askMeasures(key)
	}
}

// waiting is what a job in the queue has waited so far. With d.mu held.
func (t *job) waiting() *history.Measures {
	if t.reg.Measures == nil {
		return nil
	}
	return &history.Measures{Waited: slices.Clone(t.plan.Waited), WithRoom: slices.Clone(t.plan.WithRoom), LocalReason: t.reg.Measures.LocalReason}
}

// present are the machines of the group and the jobs that are in the queue now on any of them.
func (d *Daemon) present() (self string, members []history.Member, queued []history.Job) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.stopped {
		d.saveUsage()
	}
	self = d.local.Key
	for _, m := range d.machines() {
		if members = append(members, history.Member{Key: m.Key, Name: m.Name}); m.State == Down {
			continue
		}
		for _, l := range m.LaunchedJobs {
			if l.State != "queued" || l.Measures == nil {
				continue
			}
			j := history.Job{ID: l.ID, Project: l.Project, Repo: l.Repo, Worktree: l.Worktree, Loose: l.Loose, Runner: l.Runner, State: l.State, QueuedAt: l.QueuedAt, Measures: l.Measures}
			if m.Key != self {
				j.From = m.Key
			}
			queued = append(queued, j)
		}
	}
	return self, members, queued
}

// Summary of how the jobs of every machine are being shared out, over some days (0005, R-8).
// Without d.mu: reading the history may take a while.
func (d *Daemon) Summary(days int) (*history.Summary, error) {
	if d.hist == nil {
		return nil, errNoHistory
	}
	self, members, queued := d.present()
	return d.hist.Summary(time.Now(), min(days, history.MeasuredDays), self, members, queued)
}

// Waited are the jobs of those days that waited because of a cause, or with room for a reason.
func (d *Daemon) Waited(days int, cause plan.Cause, room string) ([]history.Waited, error) {
	if d.hist == nil {
		return nil, errNoHistory
	}
	_, _, queued := d.present()
	now := time.Now()
	ts, err := d.hist.Measured(now.AddDate(0, 0, -min(days, history.MeasuredDays)), now.Add(time.Minute))
	return history.WaitedFor(append(ts, queued...), cause, room), err
}

// Known is what is known here about a job of any machine; nil if nothing is.
func (d *Daemon) Known(from string, id int) *history.Job {
	if d.hist == nil {
		return nil
	}
	if from == "" || from == d.Self() {
		t, _ := d.hist.One(id)
		return t
	}
	t, _ := d.hist.Guest(from, id)
	return t
}
