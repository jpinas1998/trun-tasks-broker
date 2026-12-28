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
	maxPasados   = 2000
	olvidaPasado = 90 * 24 * time.Hour
	duraMarca    = 24 * time.Hour
)

// sabe es lo que este equipo recuerda de cada proyecto, en ~/.trun/proyectos.json: para
// cuáles no sirve, qué comandos ya han pasado en él y qué builds no salen de aquí.
type sabe struct {
	Marks   []plan.Mark       `json:"marcas,omitempty"`
	Pasados map[string]pasado `json:"pasados,omitempty"`
	Quedan  map[string]string `json:"quedan,omitempty"`
}

type pasado struct {
	Project  string    `json:"proyecto"`
	Runner   string    `json:"runner"`
	Omitidos int       `json:"omitidos,omitempty"`
	When     time.Time `json:"cuando"`
}

func leerSabe() *sabe {
	s := &sabe{}
	if b, err := os.ReadFile(config.Ruta("proyectos.json")); err == nil {
		_ = json.Unmarshal(b, s) // si no vale, se vuelve a aprender
	}
	if s.Pasados == nil {
		s.Pasados = map[string]pasado{}
	}
	if s.Quedan == nil {
		s.Quedan = map[string]string{}
	}
	return s
}

// marcas son las que siguen valiendo.
func (s *sabe) marcas(now time.Time) (r []plan.Mark) {
	for _, m := range s.Marks {
		if m.Expires.IsZero() || !now.After(m.Expires) {
			r = append(r, m)
		}
	}
	return r
}

func (s *sabe) guardar(now time.Time) error {
	s.Marks = s.marcas(now)
	for k, p := range s.Pasados {
		if now.Sub(p.When) > olvidaPasado {
			delete(s.Pasados, k)
		}
	}
	if len(s.Pasados) > maxPasados {
		ks := make([]string, 0, len(s.Pasados))
		for k := range s.Pasados {
			ks = append(ks, k)
		}
		slices.SortFunc(ks, func(a, b string) int {
			return cmp.Compare(s.Pasados[a].When.UnixNano(), s.Pasados[b].When.UnixNano())
		})
		for _, k := range ks[:len(ks)-maxPasados] {
			delete(s.Pasados, k)
		}
	}
	b, err := json.MarshalIndent(s, "", " ")
	if err != nil {
		return err
	}
	return config.EscribirAtomico(config.Ruta("proyectos.json"), b, 0o600)
}

func delComando(project, huella string) string { return project + "\n" + huella }

// estreno mira si ese mismo comando ya ha pasado aquí. Que pasen otros no dice nada de
// este: pueden ser los que no necesitan lo que falta.
func (s *sabe) estreno(p *Pedido) *Estreno {
	c, ok := s.Pasados[delComando(p.Project, p.Fingerprint)]
	return &Estreno{Pasado: ok, Omitidos: c.Omitidos}
}

// apuntar guarda lo aprendido de un trabajo que corrió aquí.
func (s *sabe) apuntar(a Apunte, now time.Time) {
	if a.Bueno {
		s.Pasados[delComando(a.Project, a.Fingerprint)] = pasado{a.Project, a.Runner, a.Omitidos, now}
		s.Marks = slices.DeleteFunc(s.Marks, func(m plan.Mark) bool { // aquello ya no le falta
			return m.Project == a.Project && (m.Runner != "" && m.Fingerprint == a.Fingerprint || m.Missing != "" && slices.Contains(a.Usa, m.Missing))
		})
	}
	if a.Instalo {
		s.Marks = slices.DeleteFunc(s.Marks, func(m plan.Mark) bool { return m.Project == a.Project && m.Runner == "" && m.Missing == "" })
	}
	if m := a.Mark; m != nil {
		if m.When = now; m.Missing == "" || !sistema.Anuncia(m.Missing) { // un día, salvo si se va a saber que ya está
			m.Expires = now.Add(duraMarca)
		}
		s.Marks = append(slices.DeleteFunc(s.Marks, func(o plan.Mark) bool {
			return o.Project == m.Project && o.Runner == m.Runner && (o.Missing == "") == (m.Missing == "") && (!m.Only || o.Only && o.Fingerprint == m.Fingerprint)
		}), *m)
		if m.Runner != "" { // la próxima cuenta otra vez como la primera
			for k, p := range s.Pasados {
				if p.Project == m.Project && p.Runner == m.Runner && (!m.Only || k == delComando(m.Project, m.Fingerprint)) {
					delete(s.Pasados, k)
				}
			}
		}
	}
}

// probar olvida las marcas de un proyecto, o todas: «Volver a probar».
func (s *sabe) probar(project string) {
	s.Marks = slices.DeleteFunc(s.Marks, func(m plan.Mark) bool { return project == "" || m.Project == project })
}
