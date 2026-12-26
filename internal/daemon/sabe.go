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
	Marcas  []plan.Marca      `json:"marcas,omitempty"`
	Pasados map[string]pasado `json:"pasados,omitempty"`
	Quedan  map[string]string `json:"quedan,omitempty"`
}

type pasado struct {
	Proyecto string    `json:"proyecto"`
	Runner   string    `json:"runner"`
	Omitidos int       `json:"omitidos,omitempty"`
	Cuando   time.Time `json:"cuando"`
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
func (s *sabe) marcas(ahora time.Time) (r []plan.Marca) {
	for _, m := range s.Marcas {
		if m.Caduca.IsZero() || !ahora.After(m.Caduca) {
			r = append(r, m)
		}
	}
	return r
}

func (s *sabe) guardar(ahora time.Time) error {
	s.Marcas = s.marcas(ahora)
	for k, p := range s.Pasados {
		if ahora.Sub(p.Cuando) > olvidaPasado {
			delete(s.Pasados, k)
		}
	}
	if len(s.Pasados) > maxPasados {
		ks := make([]string, 0, len(s.Pasados))
		for k := range s.Pasados {
			ks = append(ks, k)
		}
		slices.SortFunc(ks, func(a, b string) int {
			return cmp.Compare(s.Pasados[a].Cuando.UnixNano(), s.Pasados[b].Cuando.UnixNano())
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

func delComando(proyecto, huella string) string { return proyecto + "\n" + huella }

// estreno mira si ese mismo comando ya ha pasado aquí. Que pasen otros no dice nada de
// este: pueden ser los que no necesitan lo que falta.
func (s *sabe) estreno(p *Pedido) *Estreno {
	c, ok := s.Pasados[delComando(p.Proyecto, p.Huella)]
	return &Estreno{Pasado: ok, Omitidos: c.Omitidos}
}

// apuntar guarda lo aprendido de un trabajo que corrió aquí.
func (s *sabe) apuntar(a Apunte, ahora time.Time) {
	if a.Bueno {
		s.Pasados[delComando(a.Proyecto, a.Huella)] = pasado{a.Proyecto, a.Runner, a.Omitidos, ahora}
		s.Marcas = slices.DeleteFunc(s.Marcas, func(m plan.Marca) bool { // aquello ya no le falta
			return m.Proyecto == a.Proyecto && (m.Runner != "" && m.Huella == a.Huella || m.Falta != "" && slices.Contains(a.Usa, m.Falta))
		})
	}
	if a.Instalo {
		s.Marcas = slices.DeleteFunc(s.Marcas, func(m plan.Marca) bool { return m.Proyecto == a.Proyecto && m.Runner == "" && m.Falta == "" })
	}
	if m := a.Marca; m != nil {
		if m.Cuando = ahora; m.Falta == "" || !sistema.Anuncia(m.Falta) { // un día, salvo si se va a saber que ya está
			m.Caduca = ahora.Add(duraMarca)
		}
		s.Marcas = append(slices.DeleteFunc(s.Marcas, func(o plan.Marca) bool {
			return o.Proyecto == m.Proyecto && o.Runner == m.Runner && (o.Falta == "") == (m.Falta == "") && (!m.Solo || o.Solo && o.Huella == m.Huella)
		}), *m)
		if m.Runner != "" { // la próxima cuenta otra vez como la primera
			for k, p := range s.Pasados {
				if p.Proyecto == m.Proyecto && p.Runner == m.Runner && (!m.Solo || k == delComando(m.Proyecto, m.Huella)) {
					delete(s.Pasados, k)
				}
			}
		}
	}
}

// probar olvida las marcas de un proyecto, o todas: «Volver a probar».
func (s *sabe) probar(proyecto string) {
	s.Marcas = slices.DeleteFunc(s.Marcas, func(m plan.Marca) bool { return proyecto == "" || m.Proyecto == proyecto })
}
