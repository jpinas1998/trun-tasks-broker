package repo

import (
	"encoding/json"
	"os"
	"slices"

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
		if ids := Names()[short]; slices.ContainsFunc(ids, func(o string) bool { return o != id }) {
			k.Notice = "two projects are called " + short + ", so what [project.\"" + short + "\"] says in config.toml holds for neither: name this one \"" + id + "\" there"
			short = ""
		}
	}
	k.Config, err = g.Of(k.Config, k.Root, id, short)
	return k, err
}

// Names are the projects of each short name.
func Names() map[string][]string {
	r := map[string][]string{}
	if b, err := os.ReadFile(config.Path(namesFile)); err == nil {
		_ = json.Unmarshal(b, &r)
	}
	return r
}

// SaveNames is for trund only.
func SaveNames(ns map[string][]string) error {
	b, _ := json.Marshal(ns)
	return config.WriteAtomic(config.Path(namesFile), b, 0o600)
}
