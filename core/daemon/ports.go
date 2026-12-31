package daemon

import (
	"context"
	"slices"
	"time"

	"trun/core/outcome"
	"trun/core/plan"
	"trun/core/proc"
)

// This file looks at which TCP ports the jobs that run here open, and keeps what it learns of each
// command: two that open the same one wait for each other (0016, R-6 to R-8).

const (
	lookEach  = time.Second            // to see whose turn it is
	lookFirst = 700 * time.Millisecond // after its process is seen: at the next one
	lookAgain = 5 * time.Second        // and then
	atRandom  = 32768                  // from here on, the system gives them to whoever asks for any
	portTTL   = 30 * 24 * time.Hour
	forgotten = 2                // runs in a row without opening it
	enough    = 2                // looks at a run to say that it did not open something: with only the first, it was early
	keepRuns  = 10 * time.Minute // how long one that has ended waits to know how it went
)

// Ran is how a run ended, for the machine where it ran.
type Ran struct {
	Origin string `json:"origin,omitempty"`
	ID     int    `json:"id"`
	OK     bool   `json:"ok,omitempty"`
	Busy   bool   `json:"busy,omitempty"` // its output speaks of a port in use
}

// portsOf is what is known here of the ports of a command, whatever its variables.
type portsOf struct {
	Project string      `json:"project"`
	Command string      `json:"command"`
	Open    []knownPort `json:"open,omitempty"`
	Last    [][]int     `json:"last,omitempty"` // what its last two runs that ended well opened
	Moves   time.Time   `json:"moves,omitzero"` // it changes from one run to another: until then only Last counts
	When    time.Time   `json:"when"`
}

type knownPort struct {
	N       int       `json:"port"`
	Seen    time.Time `json:"seen"`
	Without int       `json:"without,omitempty"` // runs in a row that did not open it
}

func (k *portsOf) find(n int) int {
	return slices.IndexFunc(k.Open, func(p knownPort) bool { return p.N == n })
}

// knows notes a port down, and says whether it was not known.
func (k *portsOf) knows(n int, now time.Time) (news bool) {
	k.When = now
	if i := k.find(n); i >= 0 {
		k.Open[i].Seen, k.Open[i].Without = now, 0
		return false
	}
	k.Open = append(k.Open, knownPort{N: n, Seen: now})
	return true
}

// inBoth are the ports of its last two runs.
func (k *portsOf) inBoth() (r []int) {
	if len(k.Last) < 2 {
		return nil
	}
	for _, n := range k.Last[0] {
		if slices.Contains(k.Last[1], n) {
			r = append(r, n)
		}
	}
	return r
}

func (s *knowledge) portsOf(project, command string) *portsOf {
	for _, k := range s.Ports {
		if k.Project == project && k.Command == command {
			return k
		}
	}
	return nil
}

func (s *knowledge) portsFrom(project, command string) *portsOf {
	k := s.portsOf(project, command)
	if k == nil {
		k = &portsOf{Project: project, Command: command}
		s.Ports = append(s.Ports, k)
	}
	return k
}

// ports are the ones that count for a command (R-7 and R-8).
func (s *knowledge) ports(project, command string, now time.Time) (r []int) {
	k := s.portsOf(project, command)
	if k == nil || command == "" {
		return nil
	}
	if now.Before(k.Moves) {
		return k.inBoth()
	}
	for _, p := range k.Open {
		if now.Sub(p.Seen) < portTTL {
			r = append(r, p.N)
		}
	}
	slices.Sort(r)
	return r
}

// forgetPorts drops what no longer holds.
func (s *knowledge) forgetPorts(now time.Time) {
	for _, k := range s.Ports {
		k.Open = slices.DeleteFunc(k.Open, func(p knownPort) bool { return now.Sub(p.Seen) >= portTTL })
	}
	s.Ports = slices.DeleteFunc(s.Ports, func(k *portsOf) bool { return now.Sub(k.When) >= portTTL })
}

// run is a job that runs here, or has just ended.
type run struct {
	project, command string
	next, ended      time.Time // next: when it is its turn to be looked at; zero until it has a process
	looks            int
	half             bool // it was taken back after a restart: what it opened before is not known
	told             bool
	open             []int
	with             []*run
	seen             map[int]int64 // start mark of its processes, by PID: one that detaches is no longer in the tree
}

// low are the ports that the system does not give at random.
func low(ns []int) (r []int) {
	for _, n := range ns {
		if n < atRandom {
			r = append(r, n)
		}
	}
	return r
}

// around are the ports that the ones it overlapped with had open.
func (r *run) around() (ns []int) {
	for _, o := range r.with {
		ns = append(ns, o.open...)
	}
	return ns
}

// noteRun learns from how a run ended (R-8).
func (s *knowledge) noteRun(r *run, x Ran, now time.Time) {
	if r.command == "" {
		return
	}
	around := r.around()
	if x.Busy && !slices.Contains(s.muted(r.project, r.command, now), outcome.PortInUse) {
		// It may be the one that could not open it, and may have passed against the server of the
		// other: what it opened itself says nothing.
		if len(r.with) == 0 && !r.half {
			s.Muted[ofCommand(r.project, r.command)+"\n"+outcome.PortInUse] = now
		}
		for _, n := range around {
			s.portsFrom(r.project, r.command).knows(n, now)
		}
		return
	}
	k := s.portsOf(r.project, r.command)
	if !x.OK || r.looks == 0 || r.half || len(r.open) == 0 && (k == nil || r.looks < enough) {
		return
	}
	k = s.portsFrom(r.project, r.command)
	k.When = now
	opened, last, missing := slices.Clone(r.open), []int{}, false
	slices.Sort(opened)
	if n := len(k.Last); n > 0 {
		last = low(k.Last[n-1])
	}
	for i := range k.Open {
		p := &k.Open[i]
		if slices.Contains(r.open, p.N) {
			p.Seen, p.Without = now, 0
			continue
		}
		missing = true
		if !slices.Contains(around, p.N) && r.looks >= enough {
			p.Without++
		}
	}
	// One at random says nothing: next to it, the one that is always the same may not have been seen.
	other := slices.ContainsFunc(low(opened), func(n int) bool { return !slices.Contains(last, n) })
	if len(k.Last) > 0 && (other && missing || now.Before(k.Moves) && !slices.Equal(last, low(opened))) {
		k.Moves = now.Add(portTTL)
	}
	k.Open = slices.DeleteFunc(k.Open, func(p knownPort) bool { return p.Without >= forgotten })
	k.Last = append(k.Last, opened)
	k.Last = k.Last[max(0, len(k.Last)-2):]
	for _, n := range k.inBoth() {
		k.knows(n, now)
	}
}

// startsRun begins to look at a job that gets in here, next to the ones that already run. With d.mu
// held.
func (d *Daemon) startsRun(t *plan.Job, takenBack bool) {
	if t.Helps || t.Trial { // it runs a part of the command, or something else
		return
	}
	r := &run{project: t.Project, command: t.Command, half: takenBack, seen: map[int]int64{}}
	for _, x := range d.local.Running() {
		if o := d.runs[plan.Key{Origin: x.Origin, ID: x.ID}]; o != nil && (x.ID != t.ID || x.Origin != t.Origin) {
			r.with, o.with = append(r.with, o), append(o.with, r)
		}
	}
	if d.runs == nil {
		d.runs = map[plan.Key]*run{}
	}
	d.runs[plan.Key{Origin: t.Origin, ID: t.ID}] = r
}

// pidOf is the process of a job that runs here; 0 if it has not started. With d.mu held.
func (d *Daemon) pidOf(k plan.Key) int {
	if t := d.jobs[k.ID]; k.Origin == "" && t != nil {
		return t.pid
	}
	if g := d.guests[k]; g != nil {
		return g.pid
	}
	return 0
}

func (d *Daemon) watchPorts(ctx context.Context) {
	t := time.NewTicker(lookEach)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			d.lookPorts(time.Now(), false)
		}
	}
}

// lookPorts looks at what the jobs that run here have open, all of them in one go, when it is the
// turn of one of them (R-6). Without d.mu.
func (d *Daemon) lookPorts(now time.Time, already bool) {
	d.looking.Lock()
	defer d.looking.Unlock()
	pids, guests, due := map[*run]int{}, map[*run]bool{}, false
	d.mu.Lock()
	for k, r := range d.runs {
		if !d.running(keyText(k)) {
			if r.ended.IsZero() {
				r.ended = now
			}
			if now.Sub(r.ended) > keepRuns {
				r.with, r.seen = nil, nil // whoever overlapped with it still looks at what it had open
				delete(d.runs, k)
			}
			continue
		}
		if pid := d.pidOf(k); pid > 0 {
			pids[r], guests[r] = pid, k.Origin != ""
			due = due || !now.Before(r.next)
		}
	}
	d.mu.Unlock()
	if !already && !due || len(pids) == 0 {
		return
	}
	list, of := proc.List(), map[*run][]int{}
	var all []int
	for r, pid := range pids {
		if of[r] = r.processes(list, pid, guests[r]); len(of[r]) == 0 {
			continue // the copy of a guest is still being made
		}
		all = append(all, of[r]...)
		if r.next.IsZero() {
			r.next = now.Add(lookFirst)
		}
		already = already || !now.Before(r.next)
	}
	if !already || len(all) == 0 {
		return
	}
	ports, ok := proc.Listening(all)
	if !ok {
		return // it is tried again in a second, and meanwhile nobody has looked
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	changed := false
	for r, ps := range of {
		if len(ps) == 0 {
			continue
		}
		if !now.Before(r.next) {
			r.looks, r.next = r.looks+1, now.Add(lookAgain)
		}
		for _, p := range ps {
			changed = d.knowledge.sees(r, ports[p], now) || changed
		}
	}
	if changed {
		d.portsChange()
		d.saveKnown()
	}
}

// sees notes down the ports a run has open, and says whether there was one that nobody knew of its
// command.
func (s *knowledge) sees(r *run, ns []int, now time.Time) (news bool) {
	for _, n := range ns {
		if slices.Contains(r.open, n) {
			continue
		}
		if r.open = append(r.open, n); n < atRandom && r.command != "" {
			news = s.portsFrom(r.project, r.command).knows(n, now) || news
		}
	}
	return news
}

// processes are the ones of a run in a list of all of them. The executor of a job from another
// machine is not the command yet: what it launches has a group of its own.
func (r *run) processes(list []proc.Proc, pid int, guest bool) (pids []int) {
	for _, p := range list {
		if p.PID == pid && r.seen[pid] != 0 && r.seen[pid] != p.StartedAt {
			return nil // it has ended, and its number is now of somebody else
		}
	}
	for _, p := range proc.TreeIn(list, pid) {
		r.seen[p.PID] = p.StartedAt
	}
	for _, p := range list {
		if r.seen[p.PID] == p.StartedAt && !p.Zombie && !(guest && p.PGID == pid) {
			pids = append(pids, p.PID)
		}
	}
	return pids
}

// told is the run that somebody says how it went; nil if it was not here or it is already known. It is
// taken before looking at anything: the same number may start again meanwhile. Without d.mu.
func (d *Daemon) told(x *Ran) *run {
	if x == nil {
		return nil
	}
	d.mu.Lock()
	r := d.runs[plan.Key{Origin: x.Origin, ID: x.ID}]
	if r != nil && r.told {
		r = nil
	} else if r != nil {
		r.told = true
	}
	d.mu.Unlock()
	if r != nil && x.Busy {
		d.lookPorts(time.Now(), true) // the other one may not have been looked at since it opened it
	}
	return r
}

// ran learns from how a run that was here ended; whoever calls it saves it. With d.mu held.
func (d *Daemon) ran(r *run, x *Ran) {
	if r != nil {
		d.knowledge.noteRun(r, *x, time.Now())
		d.portsChange()
	}
}

// portsChange passes the planner what is known now. With d.mu held.
func (d *Daemon) portsChange() {
	now := time.Now()
	d.plan.EachJob(func(t *plan.Job) { t.Ports = d.knowledge.ports(t.Project, t.Command, now) })
}
