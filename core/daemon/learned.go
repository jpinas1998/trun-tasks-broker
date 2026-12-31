package daemon

import (
	"cmp"
	"encoding/json"
	"os"
	"slices"
	"time"

	"trun/core/config"
	"trun/core/plan"
	"trun/core/system"
)

const (
	maxPast    = 2000
	forgetPast = 90 * 24 * time.Hour
	markTTL    = 24 * time.Hour
)

// knowledge is what this machine remembers about each project, in ~/.trun/projects.json: which
// ones it is no good for, which commands have already passed on it and which builds do not leave
// here.
type knowledge struct {
	Marks    []plan.Mark       `json:"marks,omitempty"`
	PastOnes map[string]past   `json:"past_runs,omitempty"`
	Stay     map[string]string `json:"stay,omitempty"`

	Pairs   []*pair              `json:"pairs,omitempty"`   // runners that overlap here (0006, R-7 to R-9)
	Ports   []*portsOf           `json:"ports,omitempty"`   // the ones each command opens here (0016, R-8)
	Recipes []kept               `json:"recipes,omitempty"` // how the ones of other machines are here (0007, R-14)
	Muted   map[string]time.Time `json:"muted,omitempty"`   // signs of a clash that a command gives also when alone
}

type past struct {
	Project string    `json:"project"`
	Runner  string    `json:"runner"`
	Skipped int       `json:"skipped,omitempty"`
	When    time.Time `json:"when"`
}

func readKnown() *knowledge {
	s := &knowledge{}
	if b, err := os.ReadFile(config.Path("projects.json")); err == nil {
		_ = json.Unmarshal(b, s) // if it is not valid, it is learnt again
	}
	if s.PastOnes == nil {
		s.PastOnes = map[string]past{}
	}
	if s.Stay == nil {
		s.Stay = map[string]string{}
	}
	if s.Muted == nil {
		s.Muted = map[string]time.Time{}
	}
	return s
}

// marks are the ones that still hold.
func (s *knowledge) marks(now time.Time) (r []plan.Mark) {
	for _, m := range s.Marks {
		if m.Expires.IsZero() || !now.After(m.Expires) {
			r = append(r, m)
		}
	}
	return r
}

func (s *knowledge) save(now time.Time) error {
	s.Marks = s.marks(now)
	s.forgetPairs(now)
	s.forgetPorts(now)
	s.forgetRecipes(now)
	for k, p := range s.PastOnes {
		if now.Sub(p.When) > forgetPast {
			delete(s.PastOnes, k)
		}
	}
	if len(s.PastOnes) > maxPast {
		ks := make([]string, 0, len(s.PastOnes))
		for k := range s.PastOnes {
			ks = append(ks, k)
		}
		slices.SortFunc(ks, func(a, b string) int {
			return cmp.Compare(s.PastOnes[a].When.UnixNano(), s.PastOnes[b].When.UnixNano())
		})
		for _, k := range ks[:len(ks)-maxPast] {
			delete(s.PastOnes, k)
		}
	}
	b, err := json.MarshalIndent(s, "", " ")
	if err != nil {
		return err
	}
	return config.WriteAtomic(config.Path("projects.json"), b, 0o600)
}

func ofCommand(project, fingerprint string) string { return project + "\n" + fingerprint }

// trial looks at whether that same command has already passed here. Others passing says nothing
// about this one: they may be the ones that do not need what is missing.
func (s *knowledge) trial(p *Request) *FirstRun {
	c, ok := s.PastOnes[ofCommand(p.Project, p.Fingerprint)]
	return &FirstRun{Past: ok, Skipped: c.Skipped}
}

// note stores what was learnt from a job that ran here.
func (s *knowledge) note(a Learned, now time.Time) {
	if a.Good {
		s.PastOnes[ofCommand(a.Project, a.Fingerprint)] = past{a.Project, a.Runner, a.Skipped, now}
		s.Marks = slices.DeleteFunc(s.Marks, func(m plan.Mark) bool { // it is no longer missing that
			return m.Project == a.Project && (m.Runner != "" && m.Fingerprint == a.Fingerprint || m.Missing != "" && slices.Contains(a.Uses, m.Missing))
		})
	}
	if a.DidInstall {
		s.Marks = slices.DeleteFunc(s.Marks, func(m plan.Mark) bool { return m.Project == a.Project && m.Runner == "" && m.Missing == "" })
	}
	if m := a.Mark; m != nil {
		if m.When = now; m.Missing == "" || !system.Announces(m.Missing) { // a day, unless it is going to be known that it is there
			m.Expires = now.Add(markTTL)
		}
		s.Marks = append(slices.DeleteFunc(s.Marks, func(o plan.Mark) bool {
			return o.Project == m.Project && o.Runner == m.Runner && (o.Missing == "") == (m.Missing == "") && (!m.Only || o.Only && o.Fingerprint == m.Fingerprint)
		}), *m)
		if m.Runner != "" && m.Missing == "" { // the next one counts again as the first
			for k, p := range s.PastOnes {
				if p.Project == m.Project && p.Runner == m.Runner && (!m.Only || a.Forget || k == ofCommand(m.Project, m.Fingerprint)) {
					delete(s.PastOnes, k)
				}
			}
		}
	}
}

// tryIt forgets the marks of a project, or all of them: "Try again".
func (s *knowledge) tryIt(project string) {
	s.Marks = slices.DeleteFunc(s.Marks, func(m plan.Mark) bool { return project == "" || m.Project == project })
	s.Pairs = slices.DeleteFunc(s.Pairs, func(p *pair) bool { return project == "" || p.Project == project })
	s.Ports = slices.DeleteFunc(s.Ports, func(k *portsOf) bool { return project == "" || k.Project == project })
	if project == "" {
		s.Muted = map[string]time.Time{}
	}
}
