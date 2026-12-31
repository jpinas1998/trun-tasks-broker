package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"trun/core/channel"
	"trun/core/config"
	"trun/core/group"
	"trun/core/link"
	"trun/core/network"
	"trun/core/plan"
	"trun/core/system"
	"trun/core/version"
)

// Installer serves the installation line to the other machines. Whoever starts the service
// provides it, so as not to depend here on the package that installs.
var Installer func(self string, port func() int) http.Handler

// remotePeer is the last thing known about another machine.
type remotePeer struct {
	state MachineState
	since time.Time     // offline since; zero if it is connected
	skew  time.Duration // what has to be added to its time to get the one here
}

// fromFactory are the values the common settings come with, and came with before 0006.
func fromFactory() group.Factory {
	f := group.Factory{}
	for k, v := range config.Default().Shared() {
		f[k] = []string{v}
	}
	f[config.SettingAtOnce] = append(f[config.SettingAtOnce], onePerRepo)
	return f
}

// startPeers reads the group and starts looking for the linked ones. It is called before serving
// anyone. If it fails, trun goes on working on this machine.
func (d *Daemon) startPeers(ctx context.Context) error {
	g := &link.Manager{Dir: config.Dir(), Version: version.Full(), Name: system.Name(), Log: d.reg.Printf, Delete: func() { go d.deleteCopies() }, OnLeave: d.leavesGroup,
		Factory: fromFactory(), State: func() any { return d.heartbeat() },
		OnHeartbeat: d.heartbeatArrives, OnDrop: d.peerDrops, OnMessage: d.messageArrives, OnChange: d.groupChanges, Serve: d.servePeer, PortTaker: system.WhoListens}
	if Installer != nil {
		id, err := channel.Identify(config.Path("key"))
		if err != nil {
			return err
		}
		g.Install = Installer(id.Key, func() int { p, _ := g.Port(); return p })
	}
	// With a typo it is not known which settings the file wants: none counts as a change. The
	// group's hold and, if there are none, the last good ones, which are these.
	myOnes, fine := d.cfg.Shared(), d.configError == ""
	d.seen = config.Seen()
	before := d.seen
	if !fine {
		before = myOnes
	}
	if err := g.Prepare(ctx, d.cfg.Network.Port, myOnes, before); err != nil {
		return err
	}
	if fine || d.seen == nil {
		d.readDone(myOnes)
	}
	d.network, d.local.Key = g, g.Self()
	d.groupChanges()
	go g.Start() // it asks Tailscale: it may take a while, and work can already go on here
	return nil
}

// groupChanges applies here what is decided in the group.
func (d *Daemon) groupChanges() {
	d.mu.Lock()
	doc := d.network.Doc() // with the lock: of two changes in a row the last one stays
	settings := map[string]string{}
	for k, v := range doc.Settings {
		settings[k] = v.V
	}
	before := d.cfg.Shared()
	n, err := d.cfg.Apply(settings)
	if err != nil {
		d.reg.Printf("the group's settings have not been written in config.toml: %v", err)
	}
	d.use(n)
	if stays := n.Shared(); !maps.Equal(before, stays) {
		_ = config.SaveValid(n)
		if err == nil {
			maps.DeleteFunc(stays, func(k, v string) bool { return before[k] == v })
			d.readDone(stays) // on seeing the file changed it is read again: none of this will be new
		}
		d.reg.Printf("group settings applied")
	}
	if d.plan.Paused != doc.Pause.V {
		d.plan.Paused = doc.Pause.V
		d.reg.Printf("queue %s", map[bool]string{true: "paused", false: "resumed"}[d.plan.Paused])
	}
	if n := doc.Names(d.network.Self())[d.network.Self()]; n != "" {
		d.local.Name = n
	}
	for k := range d.remotePeers {
		if doc.Member(d.network.Self(), k) == nil {
			if r, ok := doc.Why(d.network.Self(), k); ok && r.Reason == group.Undone && d.hist != nil {
				go func() { _ = d.hist.Forget(k) }() // "It wasn't me": it should never have been there
			}
			delete(d.remotePeers, k)
			delete(d.updateFailures, k)
			delete(d.updating, k)
		}
	}
	for k, g := range d.guests { // nothing of one that is no longer in the group goes on here (0002, R-16)
		if k.Origin != "" && doc.Member(d.network.Self(), k.Origin) == nil {
			g.ends(d)
		}
	}
	d.moveAtOnce()
	d.evaluate()
	d.mu.Unlock()
	d.adjustDays()
}

// readDone records what config.toml says of the common settings, and returns the ones somebody
// has changed. With d.mu held, or before serving.
func (d *Daemon) readDone(says map[string]string) map[string]string {
	changing := map[string]string{}
	for k, v := range says {
		if d.seen[k] != v {
			changing[k] = v
		}
	}
	if len(changing) > 0 {
		if d.seen == nil {
			d.seen = map[string]string{}
		}
		maps.Copy(d.seen, changing)
		if err := config.SaveSeen(d.seen); err != nil {
			d.reg.Printf("what config.toml says could not be recorded: %v", err)
		}
	}
	return changing
}

// heartbeat is what the others are told.
func (d *Daemon) heartbeat() MachineState {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.myState()
}

// myState with d.mu held.
func (d *Daemon) myState() MachineState {
	e := MachineState{Name: d.local.Name, System: network.System(), CPU: d.local.CPU, InUse: d.local.Taken().Up(), Taken: d.local.Taken(), ByUse: d.local.ByUse, TestCores: d.local.TestCores, Budget: d.local.Budget,
		Logical: config.Logical(), State: OnlineState, Use: true, Capabilities: d.caps, Version: version.Full(), ByResource: true, ByRecipe: true, ByFile: true}
	e.Key, e.Marks, e.Apart = d.local.Key, d.knowledge.marks(time.Now()), d.knowledge.keptApart(time.Now())
	e.Recipes = d.recipes(time.Now())
	if d.local.HeldBack {
		e.State, e.HeldBack = HeldBack, true
	}
	if d.disk >= 0 {
		e.DiskGB = float64(d.disk>>20) / 1024
	}
	if d.lowDisk() {
		e.NotTaking = d.noRoom()
	}
	for _, p := range d.local.Running() {
		if a := d.guests[plan.Key{Origin: p.Origin, ID: p.ID}]; a != nil {
			e.RunningJobs = append(e.RunningJobs, a.runs)
		} else if t := d.jobs[p.ID]; t != nil && p.Origin == "" {
			e.RunningJobs = append(e.RunningJobs, RunningJob{Origin: e.Key, Since: e.Name, ID: p.ID, Project: p.Project, Folder: e.Key + ":" + p.Folder, Repo: t.reg.Repo,
				Worktree: t.reg.Worktree, Runner: t.reg.Runner, CommandLine: t.reg.CmdOriginal, Cores: p.Granted, Takes: p.Taken(), StartedAt: t.reg.StartedAt,
				Uses: p.UsesHere, Writes: p.Writes, Kind: p.Kind, Toml: p.Toml, UsualMS: p.Usual.Milliseconds()})
		}
	}
	d.setExtras(&e)
	return e
}

// name of a machine of the group. With d.mu held.
func (d *Daemon) name(key string) string {
	if d.network != nil {
		if n := d.network.Doc().Names(d.network.Self())[key]; n != "" {
			return n
		}
	}
	return "another machine"
}

func (d *Daemon) heartbeatArrives(key string, b json.RawMessage) {
	var e MachineState
	if json.Unmarshal(b, &e) != nil {
		return
	}
	l := &remotePeer{state: e}
	if x := time.Since(time.UnixMilli(e.Clock)); e.Clock > 0 && (x > 2*time.Second || x < -2*time.Second) {
		l.skew = x.Truncate(time.Second)
		for i := range l.state.RunningJobs {
			if t := &l.state.RunningJobs[i]; !t.StartedAt.IsZero() {
				t.StartedAt = t.StartedAt.Add(l.skew)
			}
		}
		for i := range l.state.Recipes {
			r := &l.state.Recipes[i]
			if r.When = r.When.Add(l.skew); !r.Expires.IsZero() {
				r.Expires = r.Expires.Add(l.skew)
			}
		}
		for i := range l.state.LaunchedJobs {
			t := &l.state.LaunchedJobs[i]
			t.QueuedAt = t.QueuedAt.Add(l.skew)
			if !t.StartedAt.IsZero() {
				t.StartedAt = t.StartedAt.Add(l.skew)
			}
			t.Help.Shift(l.skew)
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if before := d.remotePeers[key]; before == nil || !before.since.IsZero() {
		go d.askDigests(key)
		go d.askMeasures(key)
		d.comesBack(key)
	}
	d.remotePeers[key] = l
	d.loadedHere("", nil)
	d.moveAtOnce()
	var queued []int
	for _, x := range e.LaunchedJobs {
		if x.State == "queued" {
			queued = append(queued, x.ID)
		}
	}
	d.plan.KeepTurns(key, queued, time.Now()) // the rest run somewhere or are gone: their place here is free (0006, R-6)
	if e.Version == version.Full() {
		delete(d.updateFailures, key)
		delete(d.updating, key)
	}
	d.evaluate() // there may be room now
}

func (d *Daemon) peerDrops(key string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	l := d.remotePeers[key]
	if l == nil || !l.since.IsZero() {
		return
	}
	l.since = time.Now()
	d.itDrops(key)
	d.plan.KeepTurns(key, nil, time.Now())
	d.saveSeen()
}

func (d *Daemon) messageArrives(key, kind string, body json.RawMessage) {
	switch kind {
	case "update":
		go d.catchUp(key, true)
	case "not_updated":
		var why string
		_ = json.Unmarshal(body, &why)
		d.updateFailed(key, why)
	case "cancel":
		var id int
		if json.Unmarshal(body, &id) == nil {
			d.mu.Lock()
			_ = d.cancelJob(id, d.name(key))
			d.mu.Unlock()
		}
	case "learned":
		var a Learned
		if json.Unmarshal(body, &a) == nil && a.Project != "" {
			if a.Together != nil {
				a.Together.Origin = key
			}
			if a.Ran != nil {
				a.Ran.Origin = key
			}
			d.learn(a)
		}
	case "cancel_trial":
		var k plan.Key
		if json.Unmarshal(body, &k) == nil {
			d.stopTrial(k)
		}
	case "retry":
		var project string
		_ = json.Unmarshal(body, &project)
		d.tryAgain(project)
	case "surplus":
		var name string
		_ = json.Unmarshal(body, &name)
		go d.surplus(key, name)
	case "clean":
		go d.cleanCopies(context.Background())
	case "finished":
		go d.askDigests(key)
		go d.askMeasures(key)
	case "give_measures":
		var turn int64
		if json.Unmarshal(body, &turn) == nil {
			go d.giveMeasures(key, turn)
		}
	case "measures":
		var r measured
		if json.Unmarshal(body, &r) == nil && d.hist != nil {
			go d.measuresArrive(key, r)
		}
	case "give":
		var turn int64
		if json.Unmarshal(body, &turn) == nil {
			go d.giveDigests(key, turn)
		}
	case "digests":
		var r digests
		if json.Unmarshal(body, &r) == nil && d.hist != nil {
			go d.digestsArrive(key, r)
		}
	case "release":
		var aliveIDs []int
		if json.Unmarshal(body, &aliveIDs) == nil {
			d.releaseStuck(key, aliveIDs)
		}
	}
}

func (d *Daemon) servePeer(e *channel.Conn, c link.Header) {
	switch c.Kind {
	case "program":
		d.giveProgram(e, c)
	case "job":
		d.receiveJob(e, c)
	case "trial":
		d.receiveTrial(e, c)
	case "query":
		d.receiveQuery(e, c)
	default:
		e.Close()
	}
}

// machines is the list of machines in its order. With d.mu held.
func (d *Daemon) machines() []MachineState {
	mine := d.myState()
	mine.Self = true
	if d.network == nil {
		return []MachineState{mine}
	}
	doc := d.network.Doc()
	names := doc.Names(d.network.Self())
	var r []MachineState
	for _, m := range doc.Members(d.network.Self()) {
		e := mine
		if m.Key != d.network.Self() {
			s := d.network.Situation(m.Key)
			l := d.remotePeers[m.Key]
			if l == nil {
				l = &remotePeer{since: d.startup}
			}
			e = l.state
			e.Logical, e.System = m.Card.V.Cores, m.Card.V.System
			e.Network, e.MS, e.Direct, e.Repeater = s.Network, float64(s.Latency.Microseconds())/1000, s.Direct, s.Repeater
			switch {
			case !s.Connected:
				e.State, e.Cleanup = Down, d.cleanupOf(doc, m.Key, e.Cleanup)
				if !l.since.IsZero() {
					e.Since = l.since.UnixMilli()
				}
			case s.Version != version.Full():
				e.State = OtherVersion
			}
			switch {
			case s.Guest:
				e.Notice = "it does not know this machine: a person has to link it again with `trun link`, or unlink it"
			case d.updateFailures[m.Key] != "" && e.State != Down:
				e.Notice = "could not update: " + d.updateFailures[m.Key]
			case d.updating[m.Key] && e.State == OtherVersion:
				e.Updating = true
			default:
				e.Notice = link.TailscaleCause(s)
			}
		}
		e.Key, e.Name, e.Use = m.Key, names[m.Key], m.Use.V
		if !e.Use && e.State != Down && e.State != OtherVersion {
			e.State = SwitchedOff
		}
		r = append(r, e)
	}
	return r
}

// markOf recognises that a file has changed without reading it.
func markOf(path string) string {
	st, err := os.Stat(path)
	if err != nil {
		return "not there"
	}
	return fmt.Sprint(st.ModTime().UnixNano(), st.Size())
}

// reload reads config.toml. What somebody has changed in the common settings goes to the whole
// group; for the rest the group's hold, even if the file says otherwise.
func (d *Daemon) reload() {
	d.settings.Lock()
	defer d.settings.Unlock()
	d.mu.Lock() // before reading: what trun writes in the meantime would look like somebody's
	mark := markOf(config.Path("config.toml"))
	g, err := config.Load()
	d.configMark = mark
	d.configError = ""
	if err != nil {
		d.configError = err.Error()
		d.reg.Printf("configuration with errors, the previous settings still apply: %v", err)
	}
	d.use(g)
	var changing map[string]string
	if err == nil && d.network != nil {
		changing = d.readDone(g.Shared())
		d.notYet(changing)
	}
	d.evaluate()
	d.mu.Unlock()
	if err == nil && mark != "not there" { // if there never was one, its absence is not an error
		_ = config.SaveValid(g)
	}
	if d.network == nil {
		return // it is called on starting, and there the days have not been read yet
	}
	if err == nil {
		d.network.Adjust(changing)
		d.groupChanges()
	}
	d.network.ChangePort(g.Network.Port)
}

// ErrPerson: an agent does not do what opens access between machines or deletes data.
var ErrPerson = errors.New("only a person can do this: run it yourself in a terminal, or do it in the panel")

var onlyPerson = []string{"link", "answer", "undo", "unlink", "update", "close_notice", "prune", "cleanup", "deps", "notice", "panel"}

type petition struct {
	Peer    string             `json:"peer"`
	Peers   []string           `json:"peers"`
	ID      string             `json:"id"`
	IDs     []string           `json:"ids"`
	Name    string             `json:"name"`
	Project string             `json:"project"`
	GB      map[string]float64 `json:"gb"` // by machine, the maximum a person has seen
	Mode    string             `json:"mode"`
	Yes     bool               `json:"yes"`
	Delete  bool               `json:"delete"`

	Requests []*Request        `json:"requests"`
	Folder   string            `json:"folder"`
	Copy     string            `json:"copy"`
	N        int               `json:"n"`
	Days     [2]int            `json:"days"`
	Settings map[string]string `json:"settings"`
}

// action does what the console or the panel ask for. Without d.mu.
func (d *Daemon) action(ctx context.Context, name string, body json.RawMessage, person bool) (any, error) {
	if slices.Contains(onlyPerson, name) && !person {
		return nil, ErrPerson
	}
	if name == "panel" {
		if d.openPanel == nil {
			return nil, errors.New("the panel is not available")
		}
		return d.openPanel()
	}
	if d.network == nil {
		return nil, errors.New("the connection with other machines is not available: check `trun doctor`")
	}
	var p petition
	if len(body) > 0 {
		if err := json.Unmarshal(body, &p); err != nil {
			return nil, errors.New("invalid request")
		}
	}
	who := func() (string, error) { return d.peer(p.Peer) }
	switch name {
	case "neighbours":
		vs, missing := d.network.Neighbours(ctx)
		d.mu.Lock()
		d.seenList = vs
		d.mu.Unlock()
		return Neighbours{vs, missing}, nil
	case "preview":
		vs, err := d.chosenOnes(p.IDs)
		if err != nil {
			return nil, err
		}
		return d.network.Previous(vs), nil
	case "answer":
		if !d.network.Answer(p.ID, p.Yes) {
			return nil, errors.New("that request is no longer there: link again from the other machine")
		}
		return nil, nil
	case "undo":
		d.network.WasNotMe(p.ID)
		return nil, nil
	case "close_notice":
		d.network.DismissNotice(p.ID)
		return nil, nil
	case "unlink":
		k, err := who()
		if err == nil {
			d.network.Remove(k, p.Delete)
		}
		return nil, err
	case "rename":
		k, err := who()
		if err == nil {
			err = d.network.Rename(k, p.Name)
		}
		return nil, err
	case "use":
		k, err := who()
		if err == nil {
			d.network.Use(k, p.Yes)
		}
		return nil, err
	case "order":
		if p.Mode != "" && p.Mode != group.InOrder && p.Mode != group.ToFreest {
			return nil, fmt.Errorf("the mode is %q or %q", group.InOrder, group.ToFreest)
		}
		var ks []string
		for _, n := range p.Peers {
			k, err := d.peer(n)
			if err != nil {
				return nil, err
			}
			if slices.Contains(ks, k) {
				return nil, fmt.Errorf("%s appears twice", n)
			}
			ks = append(ks, k)
		}
		if ks != nil { // the ones that are not named go behind, as they were
			for _, m := range d.network.Doc().Members(d.network.Self()) {
				if !slices.Contains(ks, m.Key) {
					ks = append(ks, m.Key)
				}
			}
		}
		d.network.Sort(ks, p.Mode)
		return nil, nil
	case "pause":
		d.network.PauseAll(p.Yes)
		return nil, nil
	case "update":
		k, err := who()
		if err != nil {
			return nil, err
		}
		return nil, d.update(k)
	case "retry": // "Try again" (R-20 and R-21)
		k, err := who()
		if err != nil {
			return nil, err
		}
		if k == d.network.Self() {
			d.tryAgain(p.Project)
			return nil, nil
		}
		return nil, withNetwork(d.network.Send(k, "retry", p.Project))
	case "release":
		k, err := who()
		if err != nil {
			return nil, err
		}
		return d.unstick(k), nil
	case "prune":
		for _, n := range p.Peers { // the ones whose maximum a person has just confirmed
			k, err := d.peer(n)
			if err != nil {
				return nil, err
			}
			if k == d.network.Self() {
				err = d.confirmDeps(true, p.GB[k], false)
			} else {
				_, _, err = d.query(ctx, k, Query{What: "deps", Yes: true, GB: p.GB[k]})
			}
			if err != nil {
				return nil, fmt.Errorf("%s: %w", n, err)
			}
		}
		gone := d.cleanCopies(ctx)
		var a []string
		for _, m := range d.network.Doc().Members(d.network.Self()) {
			if m.Key != d.network.Self() && d.network.Send(m.Key, "clean", nil) == nil {
				d.mu.Lock()
				a = append(a, d.name(m.Key))
				d.mu.Unlock()
			}
		}
		return Cleaned{len(gone), gone, a}, nil
	case "recipes":
		return d.onMachines(ctx, p.Requests), nil
	case "shared":
		return d.sharedOn(ctx, p.Copy), nil
	case "last_commands":
		return d.lastCommands(p.Folder), nil
	case "rubbish": // what "prune" would delete
		return d.wouldDelete(ctx), nil
	case "deps":
		k, err := who()
		if err != nil {
			return nil, err
		}
		_, _, err = d.query(ctx, k, Query{What: "deps", Yes: p.Yes, GB: p.GB[k]})
		return nil, err
	case "deps_max":
		k, err := who()
		if err != nil {
			return nil, err
		}
		_, _, err = d.query(ctx, k, Query{What: "deps_max", GB: p.GB[k]})
		return nil, err
	case "surplus": // what would be deleted with the days asked for now
		d.mu.Lock()
		days := d.asks()
		d.mu.Unlock()
		return d.WouldBeSurplus(ctx, days), nil
	case "chosen":
		return d.chosenOnes(p.IDs)
	case "cleanup":
		return nil, d.confirmCleanup(p.Yes, p.Days)
	case "notice":
		k := ""
		if p.Peer != "" {
			var err error
			if k, err = who(); err != nil {
				return nil, err
			}
		}
		return d.putNotice(ctx, k, p.Yes), nil
	case "cores":
		k, err := who()
		if err != nil {
			return nil, err
		}
		return nil, d.changeCores(ctx, k, p.N)
	case "settings":
		if p.Days != [2]int{} && !person {
			return nil, ErrPerson
		}
		return nil, d.adjust(p.Settings, p.Days)
	}
	return nil, fmt.Errorf("unknown request: %s", name)
}

// peer looks up by name or by key.
func (d *Daemon) peer(s string) (string, error) {
	if d.network == nil {
		if strings.EqualFold(s, system.Name()) {
			return "", nil
		}
		return "", fmt.Errorf("there is no machine called %q", s)
	}
	doc, self := d.network.Doc(), d.network.Self()
	if doc.Member(self, s) != nil {
		return s, nil
	}
	if e := doc.ByName(self, s); e != nil {
		return e.Key, nil
	}
	if strings.EqualFold(s, system.Name()) {
		return self, nil
	}
	var present []string
	ns := doc.Names(self)
	for _, e := range doc.Members(self) {
		present = append(present, ns[e.Key])
	}
	return "", fmt.Errorf("there is no machine called %q; there are: %s", s, strings.Join(present, ", "))
}

func (d *Daemon) chosenOnes(ids []string) ([]link.Neighbour, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var r []link.Neighbour
	for _, id := range ids {
		i := slices.IndexFunc(d.seenList, func(v link.Neighbour) bool { return v.ID == id })
		if i < 0 {
			return nil, errors.New("that machine no longer shows up in your Tailscale account: look at the list again")
		}
		r = append(r, d.seenList[i])
	}
	if len(r) == 0 {
		return nil, errors.New("no machine has been chosen")
	}
	return r, nil
}

// link links the chosen ones and tells the progress as it goes.
func (d *Daemon) link(ctx context.Context, ids []string, person bool, progress func(link.Step)) ([]link.Step, error) {
	if !person {
		return nil, ErrPerson
	}
	if d.network == nil {
		return nil, errors.New("the connection with other machines is not available: check `trun doctor`")
	}
	vs, err := d.chosenOnes(ids)
	if err != nil {
		return nil, err
	}
	return d.network.Link(ctx, vs, progress), nil
}
