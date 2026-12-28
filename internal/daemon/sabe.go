package daemon

import (
	"cmp"
	"encoding/json"
	"os"
	"slices"
	"time"

	"trun/internal/config"
	"trun/internal/plan"
	"trun/internal/sistema"
)

const (
	maxPast    = 2000
	forgetPast = 90 * 24 * time.Hour
	markTTL    = 24 * time.Hour
)

// sabe es lo que este equipo recuerda de cada proyecto, en ~/.trun/proyectos.json: para
// cuáles no sirve, qué comandos ya han pasado en él y qué builds no salen de aquí.
type knowledge struct {
	Marks    []plan.Mark       `json:"marcas,omitempty"`
	PastOnes map[string]past   `json:"pasados,omitempty"`
	Stay     map[string]string `json:"quedan,omitempty"`
}

type past struct {
	Project string    `json:"proyecto"`
	Runner  string    `json:"runner"`
	Skipped int       `json:"omitidos,omitempty"`
	When    time.Time `json:"cuando"`
}

func readKnown() *knowledge {
	s := &knowledge{}
	if b, err := os.ReadFile(config.Path("proyectos.json")); err == nil {
		_ = json.Unmarshal(b, s) // si no vale, se vuelve a aprender
	}
	if s.PastOnes == nil {
		s.PastOnes = map[string]past{}
	}
	if s.Stay == nil {
		s.Stay = map[string]string{}
	}
	return s
}

// marcas son las que siguen valiendo.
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
	return config.WriteAtomic(config.Path("proyectos.json"), b, 0o600)
}

func ofCommand(project, fingerprint string) string { return project + "\n" + fingerprint }

// estreno mira si ese mismo comando ya ha pasado aquí. Que pasen otros no dice nada de
// este: pueden ser los que no necesitan lo que falta.
func (s *knowledge) trial(p *Request) *FirstRun {
	c, ok := s.PastOnes[ofCommand(p.Project, p.Fingerprint)]
	return &FirstRun{Past: ok, Skipped: c.Skipped}
}

// apuntar guarda lo aprendido de un trabajo que corrió aquí.
func (s *knowledge) note(a Learned, now time.Time) {
	if a.Good {
		s.PastOnes[ofCommand(a.Project, a.Fingerprint)] = past{a.Project, a.Runner, a.Skipped, now}
		s.Marks = slices.DeleteFunc(s.Marks, func(m plan.Mark) bool { // aquello ya no le falta
			return m.Project == a.Project && (m.Runner != "" && m.Fingerprint == a.Fingerprint || m.Missing != "" && slices.Contains(a.Uses, m.Missing))
		})
	}
	if a.DidInstall {
		s.Marks = slices.DeleteFunc(s.Marks, func(m plan.Mark) bool { return m.Project == a.Project && m.Runner == "" && m.Missing == "" })
	}
	if m := a.Mark; m != nil {
		if m.When = now; m.Missing == "" || !system.Announces(m.Missing) { // un día, salvo si se va a saber que ya está
			m.Expires = now.Add(markTTL)
		}
		s.Marks = append(slices.DeleteFunc(s.Marks, func(o plan.Mark) bool {
			return o.Project == m.Project && o.Runner == m.Runner && (o.Missing == "") == (m.Missing == "") && (!m.Only || o.Only && o.Fingerprint == m.Fingerprint)
		}), *m)
		if m.Runner != "" { // la próxima cuenta otra vez como la primera
			for k, p := range s.PastOnes {
				if p.Project == m.Project && p.Runner == m.Runner && (!m.Only || k == ofCommand(m.Project, m.Fingerprint)) {
					delete(s.PastOnes, k)
				}
			}
		}
	}
}

// probar olvida las marcas de un proyecto, o todas: «Volver a probar».
func (s *knowledge) tryIt(project string) {
	s.Marks = slices.DeleteFunc(s.Marks, func(m plan.Mark) bool { return project == "" || m.Project == project })
}
