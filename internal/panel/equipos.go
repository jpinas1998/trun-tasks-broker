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
	accion := func(ruta, que string, con func(*pide) mapa) {
		m.HandleFunc("POST /api/machines/{equipo}/"+ruta, func(w http.ResponseWriter, r *http.Request) {
			var c pide
			if !leer(w, r, &c) {
				return
			}
			k, err := p.d.Equipo(r.PathValue("equipo"))
			if err != nil {
				falla(w, err)
				return
			}
			x := mapa{}
			if con != nil {
				x = con(&c)
			}
			x["equipo"] = k
			p.hacer(w, r, que, x)
		})
	}
	accion("drain", "usar", func(*pide) mapa { return mapa{"si": false} })
	accion("undrain", "usar", func(*pide) mapa { return mapa{"si": true} })
	accion("unlock", "soltar", nil)
	accion("rename", "renombrar", func(c *pide) mapa { return mapa{"nombre": c.Nombre} })
	accion("update", "actualizar", nil)
	accion("retry", "probar", func(c *pide) mapa { return mapa{"proyecto": c.Proyecto} })
	accion("hook", "aviso", func(c *pide) mapa { return mapa{"si": c.Si} })
	accion("cores", "nucleos", func(c *pide) mapa { return mapa{"n": c.Nucleos} })
	accion("unlink", "desvincular", func(c *pide) mapa { return mapa{"borrar": c.Borrar} })
	m.HandleFunc("GET /api/machines/{equipo}/networks", func(w http.ResponseWriter, r *http.Request) {
		if k, err := p.d.Equipo(r.PathValue("equipo")); err != nil {
			falla(w, err)
		} else {
			responder(w, p.d.Medir(r.Context(), k))
		}
	})
	m.HandleFunc("GET /api/machines/{equipo}/projects", p.proyectos)
}

type pide struct {
	Nombre   string
	Proyecto string
	Si       bool
	Borrar   bool
	Nucleos  int
}

// Proyecto dice si un equipo puede con uno, y si no, por qué (R-13).
type Proyecto struct {
	Proyecto string       `json:"proyecto"`
	Nombre   string       `json:"nombre"`
	Falta    string       `json:"falta,omitempty"`
	Marcas   []plan.Marca `json:"marcas,omitempty"`
}

func (p *panel) proyectos(w http.ResponseWriter, r *http.Request) {
	k, err := p.d.Equipo(r.PathValue("equipo"))
	if err != nil {
		falla(w, err)
		return
	}
	ts, err := p.d.Terminados(historial.Filtro{Desde: time.Now().AddDate(0, 0, -max(7, p.d.Guarda()))})
	if err != nil {
		falla(w, err)
		return
	}
	equipos := p.d.Foto().Equipos
	i := slices.IndexFunc(equipos, func(m daemon.EstadoMaquina) bool { return m.Clave == k })
	if i < 0 {
		responder(w, []Proyecto{})
		return
	}
	m := equipos[i]
	rs, vistos := []Proyecto{}, map[string]bool{}
	for _, t := range ts { // del más nuevo al más viejo: vale lo que pide el último
		if t.Proyecto == "" || t.Suelto || vistos[t.Proyecto] {
			continue
		}
		vistos[t.Proyecto] = true
		x := Proyecto{Proyecto: t.Proyecto, Nombre: t.Repo, Falta: daemon.Puede(m, t.Exige)}
		for _, q := range m.Marcas {
			if q.Proyecto == t.Proyecto && !q.Solo {
				x.Marcas = append(x.Marcas, q)
			}
		}
		rs = append(rs, x)
	}
	slices.SortFunc(rs, func(a, b Proyecto) int { return cmp.Compare(strings.ToLower(a.Nombre), strings.ToLower(b.Nombre)) })
	responder(w, rs)
}

// vinculo es el asistente: uno a la vez, y lo ven todas las pestañas (R-14).
type vinculo struct {
	mu    sync.Mutex
	turno sync.Mutex // lo que se cuenta sale en orden
	pasos []vincular.Paso
	va    bool
	corta context.CancelFunc
	mal   string
}

// Vinculando es cómo va, para la pantalla.
type Vinculando struct {
	Va    bool            `json:"va"`
	Pasos []vincular.Paso `json:"pasos"`
	Error string          `json:"error,omitempty"`
}

func (v *vinculo) foto() Vinculando {
	v.mu.Lock()
	defer v.mu.Unlock()
	return Vinculando{v.va, append([]vincular.Paso{}, v.pasos...), v.mal}
}

func (p *panel) apiVincular(m *http.ServeMux) {
	m.HandleFunc("GET /api/link", func(w http.ResponseWriter, r *http.Request) {
		ctx, fin := plazo(r, 20*time.Second)
		defer fin()
		v, err := p.d.Accion(ctx, "vecinos", nil, false)
		if err != nil {
			falla(w, err)
			return
		}
		vs := v.(daemon.Vecinos)
		responder(w, mapa{"equipos": vs.Equipos, "falta": vs.Falta, "por": red.PorQueFalta(vs.Falta), "progreso": p.v.foto()})
	})
	m.HandleFunc("GET /api/install", func(w http.ResponseWriter, r *http.Request) {
		responder(w, mapa{"linea": red.LineaInstalar(r.Context(), p.d.PuertoEquipos())})
	})
	m.HandleFunc("POST /api/link/preview", func(w http.ResponseWriter, r *http.Request) {
		var c daemon.Eleccion
		if leer(w, r, &c) {
			p.hacer(w, r, "previo", mapa{"ids": c.IDs})
		}
	})
	m.HandleFunc("POST /api/link/start", func(w http.ResponseWriter, r *http.Request) {
		var c daemon.Eleccion
		if !leer(w, r, &c) {
			return
		}
		if p.l.de(r) != persona {
			falla(w, daemon.ErrPersona)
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
			falla(w, daemon.ErrPersona)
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
	v, err := p.d.Accion(p.ctx, "elegidos", mapa{"ids": ids}, true)
	if err != nil {
		return err
	}
	for _, x := range v.([]vincular.Vecino) {
		nombres[x.ID] = x.Nombre
	}
	p.v.mu.Lock()
	if p.v.va {
		p.v.mu.Unlock()
		return &daemon.Fallo{Texto: "ya se está vinculando: espera a que termine o cancélalo"}
	}
	ctx, corta := context.WithCancel(p.ctx)
	p.v.va, p.v.corta, p.v.mal, p.v.pasos = true, corta, "", nil
	for _, id := range ids {
		p.v.pasos = append(p.v.pasos, vincular.Paso{ID: id, Nombre: nombres[id], Fase: vincular.FaseConectando})
	}
	p.v.mu.Unlock()
	p.contarVinculo()
	poner := func(x vincular.Paso) {
		p.v.mu.Lock()
		if i := slices.IndexFunc(p.v.pasos, func(y vincular.Paso) bool { return y.ID == x.ID }); i >= 0 {
			p.v.pasos[i] = x
		}
		p.v.mu.Unlock()
		p.contarVinculo()
	}
	go func() {
		defer corta()
		rs, err := p.d.Vincular(ctx, ids, true, poner)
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
