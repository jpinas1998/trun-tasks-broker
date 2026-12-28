package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"slices"
	"strings"
	"time"

	"trun/internal/config"
	"trun/internal/history"
	"trun/internal/link"
	"trun/internal/plan"
	"trun/internal/version"
)

// This file is what the service offers the panel (0004). The panel depends on nothing else from
// here.

// Panel serves the browser as soon as trund is ready. Whoever starts the service provides it, so
// as not to depend here on the package that does it. It returns how to open it: the address,
// with a single-use code.
var Panel func(ctx context.Context, d *Daemon) (open func() (string, error))

// Snapshot is what is happening now on every connected machine.
type Snapshot struct {
	Self     string            `json:"self"`
	Version  string            `json:"version"`
	Paused   bool              `json:"paused"`
	Mode     string            `json:"mode"`
	Peers    []MachineState    `json:"peers"`
	Jobs     []Launched        `json:"jobs"`
	Colours  map[string]int    `json:"colours"` // of each project; the one that is not there goes in grey
	Notices  []PanelNotice     `json:"notices"`
	Config   string            `json:"config,omitempty"` // what is wrong in config.toml
	Port     string            `json:"port,omitempty"`   // why the machines' one cannot be opened
	Settings map[string]string `json:"settings"`
	Behind   []string          `json:"behind,omitempty"` // machines that do not understand concurrency = "resource" yet
	Changes  int               `json:"changes"`          // another number: there is something new in the history
}

// Snapshot carries nothing that changes without what is seen changing: two equal ones are the
// same.
func (d *Daemon) Snapshot() *Snapshot {
	d.mu.Lock()
	defer d.mu.Unlock()
	ms := d.machines()
	f := &Snapshot{Self: d.local.Key, Version: version.Full(), Paused: d.plan.Paused, Mode: "order", Config: d.configError, Colours: map[string]int{},
		Settings: d.cfg.Shared(), Behind: d.behind(false), Changes: d.finishedJobs, Notices: d.panelNotices(ms), Jobs: []Launched{}, Peers: ms}
	if d.network != nil {
		doc := d.network.Doc()
		f.Mode = doc.Mode.V
		for p, c := range doc.Colours {
			f.Colours[p] = c.V.C
		}
		if _, err := d.network.Port(); err != nil {
			f.Port = err.Error()
		}
	}
	for i := range ms {
		m := &ms[i]
		if m.State != Down {
			f.Jobs = append(f.Jobs, m.LaunchedJobs...)
		}
		m.LaunchedJobs, m.Clock = nil, 0
		m.CPU, m.MS = math.Round(m.CPU), math.Ceil(m.MS)
		m.RAMUsed, m.DiskGB = math.Round(m.RAMUsed*10)/10, math.Round(m.DiskGB)
	}
	for i := range f.Jobs {
		f.Jobs[i].Measures = nil
	}
	slices.SortStableFunc(f.Jobs, func(a, b Launched) int {
		return cmp.Or(a.QueuedAt.Compare(b.QueuedAt), strings.Compare(a.From, b.From), a.ID-b.ID)
	})
	return f
}

// Self is the key of this machine.
func (d *Daemon) Self() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.local.Key
}

// PanelPort is the one the configuration says.
func (d *Daemon) PanelPort() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cfg.Panel.Port
}

// PeersPort is the one trun is installed on another through.
func (d *Daemon) PeersPort() int {
	if d.network != nil {
		if n, err := d.network.Port(); err == nil {
			return n
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cfg.Network.Port
}

func (d *Daemon) Log(f string, a ...any) { d.reg.Printf(f, a...) }

// Peer looks one up by its name or its key.
func (d *Daemon) Peer(s string) (string, error) {
	if s == "" {
		return "", &Failure{NotThere, "the machine is missing"}
	}
	k, err := d.peer(s)
	if err != nil {
		return "", &Failure{NotThere, err.Error()}
	}
	return k, nil
}

func (d *Daemon) QueryPeer(ctx context.Context, key string, c Query) (json.RawMessage, io.ReadCloser, error) {
	return d.query(ctx, key, c)
}

func (d *Daemon) Action(ctx context.Context, name string, body any, person bool) (any, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return d.action(ctx, name, b, person)
}

// Link links the ones chosen in the last list of "neighbours".
func (d *Daemon) Link(ctx context.Context, ids []string, person bool, progress func(link.Step)) ([]link.Step, error) {
	return d.link(ctx, ids, person, progress)
}

func (d *Daemon) DismissNotice(id string) { d.dismissNotice(id) }

// Measure is how long a machine takes to answer over each network.
func (d *Daemon) Measure(ctx context.Context, key string) map[string]float64 {
	r := map[string]float64{}
	if d.network != nil {
		for network, t := range d.network.Measure(ctx, key) {
			r[network] = math.Ceil(float64(t.Microseconds()) / 1000)
		}
	}
	return r
}

var errNoHistory = errors.New("there is no history: check `trun doctor`")

// Finished jobs of every machine, as far back as their output is kept. What belongs to one that
// is not connected is a digest.
func (d *Daemon) Finished(x history.Filter) ([]history.Job, error) {
	if d.hist == nil {
		return nil, errNoHistory
	}
	return d.hist.Finished(x)
}

func (d *Daemon) Stats(since time.Time) ([]history.Row, error) {
	if d.hist == nil {
		return nil, errNoHistory
	}
	return d.hist.Stats(since)
}

// Guest is what is known here about a job of another machine that is not connected.
func (d *Daemon) Guest(key string, id int) (*history.Job, error) {
	if d.hist == nil {
		return nil, errNoHistory
	}
	return d.hist.Guest(key, id)
}

// KeepsDays are the days outputs are kept here.
func (d *Daemon) KeepsDays() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.days[0]
}

// Can says whether a machine has what a project requires (R-13): the tool it is missing, or
// empty.
func Can(m MachineState, needs []string) string {
	return (&plan.Job{Requires: needs}).Missing(&plan.Machine{Key: m.Key, Name: m.Name, Capabilities: capabilities(m.Capabilities)})
}

// SurplusOnes are the outputs and copies each connected machine would delete by keeping fewer
// days.
type SurplusOnes struct {
	Outputs int      `json:"outputs"`
	Copies  int      `json:"copies"`
	Peers   int      `json:"peers"`             // the ones that would delete something
	Without []string `json:"without,omitempty"` // offline: they will do it on coming back
	Uses    [2]int   `json:"uses"`              // the most any of them keeps now
	Days    [2]int   `json:"days"`              // the ones that were counted with
	Removal bool     `json:"removal,omitempty"` // some would keep less than now
}

// WouldBeSurplus asks all of them (R-15).
func (d *Daemon) WouldBeSurplus(ctx context.Context, days [2]int) SurplusOnes {
	r := SurplusOnes{Days: days}
	d.mu.Lock()
	ms := d.machines()
	d.mu.Unlock()
	type account struct {
		n   [2]int
		err error
	}
	ch := make([]chan account, len(ms))
	for i, m := range ms {
		ch[i] = make(chan account, 1)
		go func() {
			b, _, err := d.query(ctx, m.Key, Query{What: "surplus", Days: days})
			var c account
			if c.err = err; err == nil {
				c.err = json.Unmarshal(b, &c.n)
			}
			ch[i] <- c
		}()
	}
	for i, m := range ms {
		if m.Cleanup != nil {
			for j, u := range m.Cleanup.Uses {
				r.Uses[j] = max(r.Uses[j], u)
				r.Removal = r.Removal || days[j] < u
			}
		}
		c := <-ch[i]
		switch {
		case c.err != nil:
			r.Without = append(r.Without, m.Name)
		case c.n[0]+c.n[1] > 0:
			r.Outputs, r.Copies, r.Peers = r.Outputs+c.n[0], r.Copies+c.n[1], r.Peers+1
		}
	}
	return r
}

var errChange = errors.New("the days changed while you were looking: look again")

// confirmCleanup answers whether what is surplus with the days the person has seen gets deleted.
// With a "no" the ones in use come back (R-25).
func (d *Daemon) confirmCleanup(yes bool, seenList [2]int) error {
	d.settings.Lock()
	defer d.settings.Unlock()
	d.mu.Lock()
	asks, uses := d.asks(), [2]int{}
	for _, m := range d.machines() {
		if m.Cleanup != nil {
			uses = [2]int{max(uses[0], m.Cleanup.Uses[0]), max(uses[1], m.Cleanup.Uses[1])}
		}
	}
	bad := d.configError
	d.mu.Unlock()
	switch {
	case yes && seenList != asks:
		return errChange
	case yes:
		d.network.ConfirmCleanup(asSettings(asks))
	case bad != "":
		return errors.New(bad)
	default:
		d.network.Adjust(asSettings([2]int{max(asks[0], uses[0]), max(asks[1], uses[1])}))
	}
	return nil
}

// Placed says how Claude Code's notice has ended up on a machine.
type Placed struct {
	Peer  string `json:"peer"`
	Error string `json:"error,omitempty"`
}

// putNotice puts or removes Claude Code's notice on a machine or, without saying which, on all
// the connected ones (R-16).
func (d *Daemon) putNotice(ctx context.Context, key string, yes bool) []Placed {
	d.mu.Lock()
	ms := slices.DeleteFunc(d.machines(), func(m MachineState) bool {
		return m.State == Down || key != "" && m.Key != key || m.Claude.Folders == 0
	})
	d.mu.Unlock()
	r := []Placed{}
	for _, m := range ms {
		x := Placed{Peer: m.Name}
		if _, _, err := d.query(ctx, m.Key, Query{What: "notice", Yes: yes}); err != nil {
			x.Error = err.Error()
		}
		r = append(r, x)
	}
	return r
}

// changeCores is done by the machine itself: it is a setting of its own, not of the group
// (R-15).
func (d *Daemon) changeCores(ctx context.Context, key string, n int) error {
	_, _, err := d.query(ctx, key, Query{What: "cores", N: n})
	return err
}

// adjust changes common settings from the panel: all of them hold or none does. seenList are the
// days with which the person has seen what gets deleted, if they lower them; zero for the one
// they have not seen, which is not confirmed (R-25).
func (d *Daemon) adjust(changesList map[string]string, seenList [2]int) error {
	d.settings.Lock()
	defer d.settings.Unlock()
	d.mu.Lock()
	n, err := d.cfg.Try(changesList)
	if late := d.behind(false); changesList[config.SettingAtOnce] == byResource && len(late) > 0 {
		err = errors.New(strings.Join(late, " and ") + " has to be updated first")
	}
	remain, yes := asSettings([2]int{n.Cleanup.LogTTLDays, n.Cleanup.WorkTTLDays}), map[string]string{}
	for i, k := range ofCleanup {
		if seenList[i] == 0 {
			continue
		}
		if yes[k] = remain[k]; err == nil && yes[k] != itoa(seenList[i]) {
			err = errChange
		}
	}
	d.mu.Unlock()
	if err != nil {
		return err
	}
	every, shown := n.Shared(), map[string]string{}
	for k := range changesList {
		shown[k] = every[k]
	}
	d.network.Adjust(shown)
	if len(yes) > 0 {
		d.network.ConfirmCleanup(yes)
	}
	d.groupChanges() // it writes it in config.toml; if it cannot, it holds all the same (R-24)
	return nil
}
