package panel

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"trun/internal/daemon"
	"trun/internal/historial"
	"trun/internal/plan"
	"trun/internal/red"
	"trun/internal/vincular"
)

// apiEquipos son las acciones sobre un equipo (R-12, R-13 y R-16).
func (p *panel) apiEquipos(m *http.ServeMux) {
	accion := func(ruta, what string, con func(*pide) mapa) {
		m.HandleFunc("POST /api/machines/{equipo}/"+ruta, func(w http.ResponseWriter, r *http.Request) {
			var c pide
			if !leer(w, r, &c) {
				return
			}
			k, err := p.d.Peer(r.PathValue("equipo"))
			if err != nil {
				falla(w, err)
				return
			}
			x := mapa{}
			if con != nil {
				x = con(&c)
			}
			x["equipo"] = k
			p.hacer(w, r, what, x)
		})
	}
	accion("drain", "usar", func(*pide) mapa { return mapa{"si": false} })
	accion("undrain", "usar", func(*pide) mapa { return mapa{"si": true} })
	accion("unlock", "soltar", nil)
	accion("rename", "renombrar", func(c *pide) mapa { return mapa{"nombre": c.Name} })
	accion("update", "actualizar", nil)
	accion("retry", "probar", func(c *pide) mapa { return mapa{"proyecto": c.Project} })
	accion("hook", "aviso", func(c *pide) mapa { return mapa{"si": c.Si} })
	accion("cores", "nucleos", func(c *pide) mapa { return mapa{"n": c.Cores} })
	accion("unlink", "desvincular", func(c *pide) mapa { return mapa{"borrar": c.Delete} })
	m.HandleFunc("GET /api/machines/{equipo}/networks", func(w http.ResponseWriter, r *http.Request) {
		if k, err := p.d.Peer(r.PathValue("equipo")); err != nil {
			falla(w, err)
		} else {
			responder(w, p.d.Measure(r.Context(), k))
		}
	})
	m.HandleFunc("GET /api/machines/{equipo}/projects", p.proyectos)
}

type pide struct {
	Name    string `json:"nombre"`
	Project string `json:"proyecto"`
	Si      bool
	Delete  bool `json:"borrar"`
	Cores   int  `json:"nucleos"`
}

// Proyecto dice si un equipo puede con uno, y si no, por qué (R-13).
type Project struct {
	Project string      `json:"proyecto"`
	Name    string      `json:"nombre"`
	Missing string      `json:"falta,omitempty"`
	Marks   []plan.Mark `json:"marcas,omitempty"`
}

func (p *panel) proyectos(w http.ResponseWriter, r *http.Request) {
	k, err := p.d.Peer(r.PathValue("equipo"))
	if err != nil {
		falla(w, err)
		return
	}
	ts, err := p.d.Finished(historial.Filter{Since: time.Now().AddDate(0, 0, -max(7, p.d.KeepsDays()))})
	if err != nil {
		falla(w, err)
		return
	}
	equipos := p.d.Snapshot().Peers
	i := slices.IndexFunc(equipos, func(m daemon.MachineState) bool { return m.Key == k })
	if i < 0 {
		responder(w, []Project{})
		return
	}
	m := equipos[i]
	rs, vistos := []Project{}, map[string]bool{}
	for _, t := range ts { // del más nuevo al más viejo: vale lo que pide el último
		if t.Project == "" || t.Loose || vistos[t.Project] {
			continue
		}
		vistos[t.Project] = true
		x := Project{Project: t.Project, Name: t.Repo, Missing: daemon.Can(m, t.Needs)}
		for _, q := range m.Marks {
			if q.Project == t.Project && !q.Only {
				x.Marks = append(x.Marks, q)
			}
		}
		rs = append(rs, x)
	}
	slices.SortFunc(rs, func(a, b Project) int { return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	responder(w, rs)
}

// vinculo es el asistente: uno a la vez, y lo ven todas las pestañas (R-14).
type vinculo struct {
	mu    sync.Mutex
	turno sync.Mutex // lo que se cuenta sale en orden
	pasos []vincular.Step
	va    bool
	corta context.CancelFunc
	mal   string
}

// Vinculando es cómo va, para la pantalla.
type Linking struct {
	Va    bool            `json:"va"`
	Steps []vincular.Step `json:"pasos"`
	Error string          `json:"error,omitempty"`
}

func (v *vinculo) foto() Linking {
	v.mu.Lock()
	defer v.mu.Unlock()
	return Linking{v.va, append([]vincular.Step{}, v.pasos...), v.mal}
}

func (p *panel) apiVincular(m *http.ServeMux) {
	m.HandleFunc("GET /api/link", func(w http.ResponseWriter, r *http.Request) {
		ctx, end := plazo(r, 20*time.Second)
		defer end()
		v, err := p.d.Action(ctx, "vecinos", nil, false)
		if err != nil {
			falla(w, err)
			return
		}
		vs := v.(daemon.Neighbours)
		responder(w, mapa{"equipos": vs.Peers, "falta": vs.Missing, "por": red.WhyMissing(vs.Missing), "progreso": p.v.foto()})
	})
	m.HandleFunc("GET /api/install", func(w http.ResponseWriter, r *http.Request) {
		responder(w, mapa{"linea": red.InstallLine(r.Context(), p.d.PeersPort())})
	})
	m.HandleFunc("POST /api/link/preview", func(w http.ResponseWriter, r *http.Request) {
		var c daemon.Choice
		if leer(w, r, &c) {
			p.hacer(w, r, "previo", mapa{"ids": c.IDs})
		}
	})
	m.HandleFunc("POST /api/link/start", func(w http.ResponseWriter, r *http.Request) {
		var c daemon.Choice
		if !leer(w, r, &c) {
			return
		}
		if p.l.de(r) != persona {
			falla(w, daemon.ErrPerson)
			return
		}
		if err := p.empezar(c.IDs); err != nil {
			falla(w, err)
			return
		}
		responder(w, p.v.foto())
	})
	m.HandleFunc("POST /api/link/cancel", func(w http.ResponseWriter, r *http.Request) {
		if p.l.de(r) != persona {
			falla(w, daemon.ErrPerson)
			return
		}
		p.v.mu.Lock()
		if p.v.corta != nil {
			p.v.corta() // los que ya estaban se quedan
		}
		p.v.mu.Unlock()
		responder(w, nil)
	})
	m.HandleFunc("POST /api/link/answer", func(w http.ResponseWriter, r *http.Request) {
		var c struct {
			ID string
			Si bool
		}
		if leer(w, r, &c) {
			p.hacer(w, r, "responder", mapa{"id": c.ID, "si": c.Si})
		}
	})
	m.HandleFunc("POST /api/link/undo", func(w http.ResponseWriter, r *http.Request) { // «No he sido yo»
		var c struct{ ID string }
		if leer(w, r, &c) {
			p.hacer(w, r, "deshacer", mapa{"id": c.ID})
		}
	})
}

// contarVinculo manda cómo va a todas las pestañas. Sin p.v.mu.
func (p *panel) contarVinculo() {
	p.v.turno.Lock()
	defer p.v.turno.Unlock()
	p.enV.contar("link.update", p.v.foto())
}

func (p *panel) empezar(ids []string) error {
	nombres := map[string]string{}
	v, err := p.d.Action(p.ctx, "elegidos", mapa{"ids": ids}, true)
	if err != nil {
		return err
	}
	for _, x := range v.([]vincular.Neighbour) {
		nombres[x.ID] = x.Name
	}
	p.v.mu.Lock()
	if p.v.va {
		p.v.mu.Unlock()
		return &daemon.Failure{TextLine: "ya se está vinculando: espera a que termine o cancélalo"}
	}
	ctx, corta := context.WithCancel(p.ctx)
	p.v.va, p.v.corta, p.v.mal, p.v.pasos = true, corta, "", nil
	for _, id := range ids {
		p.v.pasos = append(p.v.pasos, vincular.Step{ID: id, Name: nombres[id], Phase: vincular.PhaseConnecting})
	}
	p.v.mu.Unlock()
	p.contarVinculo()
	poner := func(x vincular.Step) {
		p.v.mu.Lock()
		if i := slices.IndexFunc(p.v.pasos, func(y vincular.Step) bool { return y.ID == x.ID }); i >= 0 {
			p.v.pasos[i] = x
		}
		p.v.mu.Unlock()
		p.contarVinculo()
	}
	go func() {
		defer corta()
		rs, err := p.d.Link(ctx, ids, true, poner)
		for _, x := range rs {
			poner(x)
		}
		p.v.mu.Lock()
		p.v.va, p.v.corta = false, nil
		if err != nil {
			p.v.mal = err.Error()
		}
		p.v.mu.Unlock()
		p.contarVinculo()
	}()
	return nil
}
