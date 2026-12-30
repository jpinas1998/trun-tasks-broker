package repo

import (
	"encoding/json"
	"maps"
	"os"
	"slices"
	"time"

	"trun/internal/config"
)

// namesFile says which projects have each short name, as this machine has seen them: under a
// name that belongs to two, config.toml holds for neither (0006, R-17).
const namesFile = "names.json"

// Known is what there is to know of the project of a folder.
type Known struct {
	Repo
	Config *config.Project // nil if nothing is said of it anywhere
	Notice string          // what the person has to be told
}

// ID is the name by which two folders are the same project (0003, R-28).
func (k Known) ID() string {
	if k.Config == nil {
		return k.Project("")
	}
	return k.Project(k.Config.Project.Name)
}

// Loose says whether the folder does not belong to any project: neither git nor .trun.toml.
func (k Known) Loose() bool { return (k.Config == nil || !k.Config.File) && !k.HasGit() }

// Load reads the project of a folder: its .trun.toml and, below it, its section in config.toml.
// With an error, Config is what could be read.
func Load(dir string, g config.Global) (k Known, err error) {
	k.Repo = Of(dir)
	if k.Config, err = config.LoadProject(dir); k.Config != nil && !k.HasGit() {
		k.Repo = Of(k.Config.Root)
	}
	if err != nil || len(g.Projects) == 0 {
		return k, err
	}
	declared := ""
	if k.Config != nil {
		declared = k.Config.Project.Name
	}
	id, short := k.Project(declared), k.Name
	if declared != "" {
		short = declared
	}
	if short != id && g.Projects[short] != nil {
		if ids := ReadNames().Of(short); slices.ContainsFunc(ids, func(o string) bool { return o != id }) {
			k.Notice = "two projects are called " + short + ", so what [project.\"" + short + "\"] says in config.toml holds for neither: name this one \"" + id + "\" there"
			short = ""
		}
	}
	k.Config, err = g.Of(k.Config, k.Root, id, short)
	return k, err
}

// Names are the projects of each short name, and when each was last used with it.
type Names map[string]map[string]time.Time

// nameLasts is how long a project that is no longer used still makes its short name ambiguous.
const nameLasts = 30 * 24 * time.Hour

// Of are the projects that use a short name.
func (ns Names) Of(name string) (ids []string) {
	for id, when := range ns[name] {
		if time.Since(when) < nameLasts {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

// Note says whether it is worth saving: once a day is enough.
func (ns Names) Note(name, project string, when time.Time) bool {
	if was, ok := ns[name][project]; ok && when.Sub(was) < 24*time.Hour {
		return false
	}
	if ns[name] == nil {
		ns[name] = map[string]time.Time{}
	}
	ns[name][project] = when
	maps.DeleteFunc(ns[name], func(_ string, last time.Time) bool { return time.Since(last) >= nameLasts })
	return true
}

func ReadNames() Names {
	r := Names{}
	if b, err := os.ReadFile(config.Path(namesFile)); err == nil {
		_ = json.Unmarshal(b, &r)
	}
	return r
}

// SaveNames is for trund only.
func SaveNames(ns Names) error {
	b, _ := json.Marshal(ns)
	return config.WriteAtomic(config.Path(namesFile), b, 0o600)
}
