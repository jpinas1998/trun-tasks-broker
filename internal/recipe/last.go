package recipe

import (
	"encoding/json"
	"os"
	"path"
	"slices"
	"syscall"

	"trun/internal/config"
)

// Saved is the last recipe that worked for a folder and a language: names of files, version of
// Python and path of the environment. No values (R-6).
type Saved struct {
	Python       *Python  `json:"python,omitempty"`
	Requirements []string `json:"requirements,omitempty"` // relative to the project
}

type book map[string]map[string]Saved // by project, and by language and folder

func file() string { return config.Path("recipes.json") }

func read() book {
	b := book{}
	c, _ := os.ReadFile(file())
	_ = json.Unmarshal(c, &b)
	return b
}

// Last looks for the last recipe that worked in a folder of a project.
func Last(project, folder string) func(string) *Saved {
	return func(language string) *Saved {
		if s, ok := read()[project][language+" "+folder]; ok {
			return &s
		}
		return nil
	}
}

// Remember keeps the recipes a job has just worked with.
func Remember(project, folder string, rs []Recipe) error {
	b, changed := read(), false
	for _, r := range rs {
		if r.Python == nil || r.Python.Version == "" { // the rest does not depend on what there is here
			continue
		}
		s := Saved{Python: r.Python}
		for _, x := range r.Steps {
			if x.ToolName != "python" {
				continue
			}
			for i, w := range x.Install {
				if w == "-r" && i+1 < len(x.Install) {
					s.Requirements = append(s.Requirements, path.Join(x.Dir, x.Install[i+1]))
				}
			}
		}
		k := r.Language + " " + folder
		if o, ok := b[project][k]; ok && *o.Python == *s.Python && slices.Equal(o.Requirements, s.Requirements) {
			continue
		}
		if b[project] == nil {
			b[project] = map[string]Saved{}
		}
		b[project][k], changed = s, true
	}
	if !changed {
		return nil
	}
	if err := os.MkdirAll(config.Dir(), 0o700); err != nil {
		return err
	}
	// Two jobs that end at once: the last one wins, and the other comes back with its next job.
	f, err := os.OpenFile(file()+".new", os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil
	}
	c, _ := json.MarshalIndent(b, "", " ")
	if err := f.Truncate(0); err != nil {
		return err
	}
	if _, err := f.Write(c); err != nil {
		return err
	}
	return os.Rename(file()+".new", file())
}
