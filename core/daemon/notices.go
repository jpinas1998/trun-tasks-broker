package daemon

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"time"

	"trun/core/config"
	"trun/core/link"
	"trun/core/network"
)

// PanelNotice is what comes up at the top of the panel, one at a time (0004, R-18).
type PanelNotice struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	TextLine string `json:"text"`
	Detail   string `json:"detail,omitempty"`
	Peer     string `json:"peer,omitempty"`  // key
	Job      string `json:"job,omitempty"`   // machine/number
	Order    string `json:"order,omitempty"` // to copy it
	Union    string `json:"union,omitempty"`
}

// drop is a machine that was lost with other people's jobs halfway.
type drop struct {
	since time.Time
	from  string
	id    int
	more  int
}

func dismissedPath() string { return config.Path("notices.json") }

func (d *Daemon) readDismissed() {
	d.dismissed = map[string]bool{}
	var ids []string
	if b, err := os.ReadFile(dismissedPath()); err == nil && json.Unmarshal(b, &ids) == nil {
		for _, i := range ids {
			d.dismissed[i] = true
		}
	}
}

// saveDismissed with d.mu held.
func (d *Daemon) saveDismissed() {
	b, _ := json.Marshal(slices.Sorted(maps.Keys(d.dismissed)))
	if err := config.WriteAtomic(dismissedPath(), b, 0o600); err != nil {
		d.reg.Printf("the dismissed notices could not be saved: %v", err)
	}
}

// itDrops records what a machine was doing for the others. With d.mu held.
func (d *Daemon) itDrops(key string) {
	delete(d.updating, key)
	c := drop{since: time.Now()}
	for _, x := range d.remotePeers[key].state.RunningJobs {
		if x.Origin == key || x.Helps {
			continue // it launched it: it is not known whether it goes on. If it only helped, the suite goes on
		}
		if c.id == 0 || x.Origin == d.local.Key && c.from != d.local.Key {
			c.from, c.id = x.Origin, x.ID
		}
		c.more++
	}
	if c.more > 0 {
		d.downPeers[key] = c
	}
}

func (d *Daemon) comesBack(key string) { delete(d.downPeers, key) }

// panelNotices are the ones nobody has closed, the most serious first. Once closed, one does not
// come back for the same fact: if it depends on a state, it is forgotten when seen fixed. With
// d.mu held.
func (d *Daemon) panelNotices(ms []MachineState) []PanelNotice {
	r := []PanelNotice{}
	before := len(d.dismissed)
	putInto := func(a PanelNotice) {
		if !d.dismissed[a.ID] {
			r = append(r, a)
		}
	}
	dependingOn := func(yes bool, a PanelNotice) {
		if yes {
			putInto(a)
		} else {
			delete(d.dismissed, a.ID)
		}
	}
	for _, kind := range []string{link.NoticeLinked, link.NoticeRequest, link.NoticeUnlinked} {
		for _, a := range d.notices() {
			if a.Kind != kind {
				continue
			}
			x := PanelNotice{ID: a.ID, Kind: kind, Peer: a.Peer, Union: a.Union}
			switch kind {
			case link.NoticeLinked:
				x.TextLine, x.Detail = "This machine has been linked with "+a.Who, "You asked for it from there, with your account."
			case link.NoticeRequest:
				x.TextLine, x.Detail = a.Who+" wants to link with this machine", "It is from your account. It could run jobs here."
			case link.NoticeUnlinked:
				x.TextLine, x.Detail = "This machine has been unlinked", "It was from another of yours. It stays on its own, with its settings."
			}
			putInto(x)
		}
	}
	dependingOn(d.configError != "", PanelNotice{ID: "config", Kind: "config", TextLine: "config.toml has an error", Detail: "The previous settings still apply. " + d.configError})
	for _, n := range d.twoWithName() {
		putInto(PanelNotice{ID: "name:" + n, Kind: "name", TextLine: "Two of your projects are called " + n, Detail: "What config.toml says of it holds for neither. trun --dry-run shows the full name to use there."})
	}
	dependingOn(d.moved(), PanelNotice{ID: "at-once", Kind: "at_once", TextLine: "Jobs of the same project can now run at once", Detail: "On one machine, only those that get in each other's way wait."})
	others, respond := 0, 0
	for _, m := range ms {
		if m.Self {
			continue
		}
		others++
		if m.State != Down {
			respond++
		}
		if c, ok := d.downPeers[m.Key]; ok && m.State == Down {
			text, what, which := " disconnected halfway through a job", "", ""
			if c.more > 1 {
				text, what = fmt.Sprintf(" disconnected halfway through %d jobs", c.more), "trun launches tests, builds and checks again. A script, no."
			} else {
				what, which = d.whatWas(c, ms), fmt.Sprintf("%s/%d", c.from, c.id)
			}
			putInto(PanelNotice{ID: fmt.Sprintf("down:%s:%d", m.Key, c.since.UnixMilli()), Kind: "down", Peer: m.Key, TextLine: m.Name + text,
				Detail: what, Job: which})
		}
	}
	for _, m := range ms {
		if m.Self || m.State == Down {
			continue
		}
		v := PanelNotice{ID: "version:" + m.Key, Kind: "version", Peer: m.Key, TextLine: m.Name + " has another version of trun", Detail: "It will take no jobs until it is up to date."}
		if f := d.updateFailures[m.Key]; f != "" {
			v.Detail = "Could not update: " + f
		} else if d.updating[m.Key] {
			v.Detail = "Updating. It is applied when what is running finishes."
		}
		dependingOn(m.State == OtherVersion, v)
	}
	if time.Since(d.startup) > 20*time.Second || respond > 0 { // on starting there has been no time to connect yet
		dependingOn(others > 0 && respond == 0, PanelNotice{ID: "nobody", Kind: "nobody", TextLine: "No other machine answers", Detail: "Everything runs on this one until they come back."})
	}
	for _, m := range ms {
		if !m.Self && m.State != Down && m.Network != "" {
			dependingOn(m.Network == network.Tailscale && m.Notice != "" && m.State != OtherVersion, PanelNotice{ID: "tailscale:" + m.Key, Kind: "tailscale", Peer: m.Key,
				TextLine: "Traffic with " + m.Name + " goes over Tailscale", Detail: m.Notice})
		}
	}
	for _, m := range ms {
		if m.State != Down {
			who, where := m.Name, "run there: "
			if m.Self {
				who, where = "trun", "run here: "
			}
			dependingOn(m.NoSession != "", PanelNotice{ID: "session:" + m.Key, Kind: "session", Peer: m.Key, TextLine: who + " stops when the session closes",
				Detail: "To keep it going, " + where + m.NoSession, Order: m.NoSession})
		}
	}
	if len(d.dismissed) != before {
		d.saveDismissed()
	}
	return r
}

// whatWas tells what became of the job that was cut off.
func (d *Daemon) whatWas(c drop, ms []MachineState) string {
	for _, m := range ms {
		ls := m.LaunchedJobs
		if m.Self {
			ls = d.launched()
		}
		for _, l := range ls {
			if l.From != c.from || l.ID != c.id {
				continue
			}
			for _, o := range ms {
				if o.Key == l.Peer && l.State != "queued" {
					return "trun has launched it again on " + o.Name + "."
				}
			}
			return "trun launches it again as soon as there is room."
		}
	}
	return "Check how it ended."
}

func (d *Daemon) dismissNotice(id string) {
	if d.network != nil {
		d.network.DismissNotice(id)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.dismissed[id] = true
	d.saveDismissed()
}

func random() string { return rand.Text() }

// firstOnes keeps only the beginning of what is written.
type firstOnes struct {
	w interface{ WriteString(string) (int, error) }
}

func (p *firstOnes) Write(b []byte) (int, error) {
	if x, ok := p.w.(interface{ Len() int }); !ok || x.Len() < 2000 {
		_, _ = p.w.WriteString(string(b))
	}
	return len(b), nil
}
