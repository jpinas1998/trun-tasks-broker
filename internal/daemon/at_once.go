package daemon

import (
	"slices"
	"time"

	"trun/internal/config"
	"trun/internal/history"
	"trun/internal/repo"
)

// This file takes a group to the setting of 0006 by itself (R-16), and keeps the names under which
// config.toml describes a project (R-17).

const (
	byResource = `"resource"` // as the common setting is written
	onePerRepo = `"repo"`
)

// behind are the other machines that are not known to understand "resource". An earlier version
// would apply none of the settings if it received it. With d.mu held.
func (d *Daemon) behind(known bool) (names []string) {
	if d.network == nil {
		return nil
	}
	doc, self := d.network.Doc(), d.network.Self()
	ns := doc.Names(self)
	for _, m := range doc.Members(self) {
		if l := d.remotePeers[m.Key]; m.Key != self && (l == nil && !known || l != nil && !l.state.ByResource) {
			names = append(names, ns[m.Key])
		}
	}
	return names
}

// moveAtOnce changes the setting without a person: to the new one when all the machines
// understand it and nobody ever changed it, or somebody asked for it before; and back while one does
// not. With d.mu held.
func (d *Daemon) moveAtOnce() {
	if d.network == nil {
		return
	}
	a := d.network.Doc().Settings[config.SettingAtOnce]
	switch {
	case a.V == byResource && len(d.behind(true)) > 0:
		go d.network.Move(config.SettingAtOnce, byResource, onePerRepo)
	case len(d.behind(false)) > 0 || a.V == byResource:
	case d.wantsResource:
		d.wantsResource = false
		go d.network.Adjust(map[string]string{config.SettingAtOnce: byResource})
	case a.V == onePerRepo && a.M.Automatic():
		go d.network.Move(config.SettingAtOnce, onePerRepo, byResource)
	}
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
// not understand it: it is applied later, by itself. With d.mu held.
func (d *Daemon) notYet(changing map[string]string) {
	if changing[config.SettingAtOnce] != byResource {
		return
	}
	if late := d.behind(false); len(late) > 0 {
		delete(changing, config.SettingAtOnce)
		d.wantsResource = true
		d.reg.Printf("concurrency = \"resource\" waits until it is known that %v have this version", late)
	}
}

// nameIt notes down which project has a short name. With d.mu held.
func (d *Daemon) nameIt(name, project string) {
	if name == "" || project == "" || name == project || slices.Contains(d.names[name], project) {
		return
	}
	d.names[name] = append(d.names[name], project)
	if err := repo.SaveNames(d.names); err != nil {
		d.reg.Printf("the names of the projects could not be saved: %v", err)
	}
}

// readNames takes them from the history the first time.
func (d *Daemon) readNames() {
	if d.names = repo.Names(); len(d.names) > 0 || d.hist == nil {
		return
	}
	ts, err := d.hist.Finished(history.Filter{Since: time.Now().Add(-pairTTL)})
	if err != nil {
		return
	}
	for _, t := range ts {
		if t.From == "" && !t.Loose {
			d.nameIt(t.Repo, t.Project)
		}
	}
}

// twoWithName are the names of config.toml that belong to two projects. With d.mu held.
func (d *Daemon) twoWithName() (names []string) {
	for n, ids := range d.names {
		if len(ids) > 1 && d.cfg.Projects[n] != nil {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	return names
}
