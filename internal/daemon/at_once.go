package daemon

import (
	"slices"
	"strings"
	"time"

	"trun/internal/config"
	"trun/internal/group"
	"trun/internal/history"
	"trun/internal/repo"
)

// This file takes a group to the setting of 0006 by itself (R-16), and keeps the names under which
// config.toml describes a project (R-17).

const (
	byResource = `"resource"` // as the common setting is written
	onePerRepo = `"repo"`
)

// behind are the other machines that do not understand "resource": an earlier version would apply
// none of the settings if it received it. With certain, only the ones that are saying so now; if not,
// also the ones it is not known of. With d.mu held.
func (d *Daemon) behind(certain bool) (names []string) {
	if d.network == nil {
		return nil
	}
	doc, self := d.network.Doc(), d.network.Self()
	ns := doc.Names(self)
	for _, m := range doc.Members(self) {
		l := d.remotePeers[m.Key]
		if m.Key == self || l != nil && l.state.ByResource || certain && (l == nil || !l.since.IsZero()) {
			continue
		}
		names = append(names, ns[m.Key])
	}
	return names
}

// moveAtOnce changes the setting without a person: to the new one when all the machines
// understand it and nobody ever changed it; and back when one that does not is heard. What was last
// known of a machine that is off is not enough to go back, nor to move again once it has gone back:
// another one may know better, and the two would undo each other's change for ever. With d.mu held.
func (d *Daemon) moveAtOnce() {
	if d.network == nil {
		return
	}
	a := d.network.Doc().Settings[config.SettingAtOnce]
	switch {
	case a.V == byResource && len(d.behind(true)) > 0:
		go d.network.Move(config.SettingAtOnce, a, onePerRepo)
	case a.V == onePerRepo && a.M.Automatic() && len(d.behind(false)) == 0 && (a.M.N == 0 || d.allHere()):
		go d.network.Move(config.SettingAtOnce, a, byResource)
	}
}

// allHere says whether all the machines of the group are connected. With d.mu held.
func (d *Daemon) allHere() bool {
	self := d.network.Self()
	return !slices.ContainsFunc(d.network.Doc().Members(self), func(m *group.Peer) bool {
		l := d.remotePeers[m.Key]
		return m.Key != self && (l == nil || !l.since.IsZero())
	})
}

// moved says that it changed by itself, and nobody has touched it since. With d.mu held.
func (d *Daemon) moved() bool {
	if d.network == nil {
		return false
	}
	a := d.network.Doc().Settings[config.SettingAtOnce]
	return a.V == byResource && a.M.N > 0 && a.M.Automatic()
}

// notYet takes the new setting out of what somebody has written in config.toml while a machine does
// not understand it: it cannot be chosen yet, and the file goes back to what the group has. With d.mu
// held.
func (d *Daemon) notYet(changing map[string]string) {
	if changing[config.SettingAtOnce] != byResource {
		return
	}
	if late := d.behind(false); len(late) > 0 {
		delete(changing, config.SettingAtOnce)
		d.reg.Printf("concurrency = \"resource\" cannot be chosen yet: %s has to be updated first", strings.Join(late, " and "))
	}
}

// nameIt notes down which project has a short name. With d.mu held.
func (d *Daemon) nameIt(name, project string, when time.Time) {
	if name == "" || project == "" || !d.names.Note(name, project, when) {
		return
	}
	if err := repo.SaveNames(d.names); err != nil {
		d.reg.Printf("the names of the projects could not be saved: %v", err)
	}
}

// readNames takes them from the history the first time.
func (d *Daemon) readNames() {
	if d.names = repo.ReadNames(); len(d.names) > 0 || d.hist == nil {
		return
	}
	ts, err := d.hist.Finished(history.Filter{Since: time.Now().Add(-pairTTL)})
	if err != nil {
		return
	}
	for _, t := range ts {
		if t.From == "" && !t.Loose {
			d.nameIt(t.Repo, t.Project, t.QueuedAt)
		}
	}
}

// twoWithName are the names of config.toml that belong to two projects. With d.mu held.
func (d *Daemon) twoWithName() (names []string) {
	for n := range d.names {
		if len(d.names.Of(n)) > 1 && d.cfg.Projects[n] != nil {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	return names
}
