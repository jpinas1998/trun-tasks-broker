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

// apiPeers are the actions on a machine (R-12, R-13 and R-16).
func (p *panel) apiPeers(m *http.ServeMux) {
	action := func(path, what string, con func(*asks) object) {
		m.HandleFunc("POST /api/machines/{equipo}/"+path, func(w http.ResponseWriter, r *http.Request) {
			var c asks
			if !read(w, r, &c) {
				return
			}
			k, err := p.d.Peer(r.PathValue("equipo"))
			if err != nil {
				fails(w, err)
				return
			}
			x := object{}
			if con != nil {
				x = con(&c)
			}
			x["equipo"] = k
			p.do(w, r, what, x)
		})
	}
	action("drain", "usar", func(*asks) object { return object{"si": false} })
	action("undrain", "usar", func(*asks) object { return object{"si": true} })
	action("unlock", "soltar", nil)
	action("rename", "renombrar", func(c *asks) object { return object{"nombre": c.Name} })
	action("update", "actualizar", nil)
	action("retry", "probar", func(c *asks) object { return object{"proyecto": c.Project} })
	action("hook", "aviso", func(c *asks) object { return object{"si": c.Si} })
	action("cores", "nucleos", func(c *asks) object { return object{"n": c.Cores} })
	action("unlink", "desvincular", func(c *asks) object { return object{"borrar": c.Delete} })
	m.HandleFunc("GET /api/machines/{equipo}/networks", func(w http.ResponseWriter, r *http.Request) {
		if k, err := p.d.Peer(r.PathValue("equipo")); err != nil {
			fails(w, err)
		} else {
			reply(w, p.d.Measure(r.Context(), k))
		}
	})
	m.HandleFunc("GET /api/machines/{equipo}/projects", p.projects)
}

type asks struct {
	Name    string `json:"nombre"`
	Project string `json:"proyecto"`
	Si      bool
	Delete  bool `json:"borrar"`
	Cores   int  `json:"nucleos"`
}

// Project says whether a machine can do one, and if not, why (R-13).
type Project struct {
	Project string      `json:"proyecto"`
	Name    string      `json:"nombre"`
	Missing string      `json:"falta,omitempty"`
	Marks   []plan.Mark `json:"marcas,omitempty"`
}

func (p *panel) projects(w http.ResponseWriter, r *http.Request) {
	k, err := p.d.Peer(r.PathValue("equipo"))
	if err != nil {
		fails(w, err)
		return
	}
	ts, err := p.d.Finished(history.Filter{Since: time.Now().AddDate(0, 0, -max(7, p.d.KeepsDays()))})
	if err != nil {
		fails(w, err)
		return
	}
	peers := p.d.Snapshot().Peers
	i := slices.IndexFunc(peers, func(m daemon.MachineState) bool { return m.Key == k })
	if i < 0 {
		reply(w, []Project{})
		return
	}
	m := peers[i]
	rs, seenList := []Project{}, map[string]bool{}
	for _, t := range ts { // from newest to oldest: what the last one asks for counts
		if t.Project == "" || t.Loose || seenList[t.Project] {
			continue
		}
		seenList[t.Project] = true
		x := Project{Project: t.Project, Name: t.Repo, Missing: daemon.Can(m, t.Needs)}
		for _, q := range m.Marks {
			if q.Project == t.Project && !q.Only {
				x.Marks = append(x.Marks, q)
			}
		}
		rs = append(rs, x)
	}
	slices.SortFunc(rs, func(a, b Project) int { return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	reply(w, rs)
}

// linkMsg is the assistant: one at a time, and every tab sees it (R-14).
type linkMsg struct {
	mu    sync.Mutex
	turn  sync.Mutex // what is told comes out in order
	steps []link.Step
	va    bool
	cuts  context.CancelFunc
	bad   string
}

// Linking is how it is going, for the screen.
type Linking struct {
	Va    bool        `json:"va"`
	Steps []link.Step `json:"pasos"`
	Error string      `json:"error,omitempty"`
}

func (v *linkMsg) snapshot() Linking {
	v.mu.Lock()
	defer v.mu.Unlock()
	return Linking{v.va, append([]link.Step{}, v.steps...), v.bad}
}

func (p *panel) apiLink(m *http.ServeMux) {
	m.HandleFunc("GET /api/link", func(w http.ResponseWriter, r *http.Request) {
		ctx, end := deadline(r, 20*time.Second)
		defer end()
		v, err := p.d.Action(ctx, "vecinos", nil, false)
		if err != nil {
			fails(w, err)
			return
		}
		vs := v.(daemon.Neighbours)
		reply(w, object{"equipos": vs.Peers, "falta": vs.Missing, "por": network.WhyMissing(vs.Missing), "progreso": p.v.snapshot()})
	})
	m.HandleFunc("GET /api/install", func(w http.ResponseWriter, r *http.Request) {
		reply(w, object{"linea": network.InstallLine(r.Context(), p.d.PeersPort())})
	})
	m.HandleFunc("POST /api/link/preview", func(w http.ResponseWriter, r *http.Request) {
		var c daemon.Choice
		if read(w, r, &c) {
			p.do(w, r, "previo", object{"ids": c.IDs})
		}
	})
	m.HandleFunc("POST /api/link/start", func(w http.ResponseWriter, r *http.Request) {
		var c daemon.Choice
		if !read(w, r, &c) {
			return
		}
		if p.l.de(r) != person {
			fails(w, daemon.ErrPerson)
			return
		}
		if err := p.begin(c.IDs); err != nil {
			fails(w, err)
			return
		}
		reply(w, p.v.snapshot())
	})
	m.HandleFunc("POST /api/link/cancel", func(w http.ResponseWriter, r *http.Request) {
		if p.l.de(r) != person {
			fails(w, daemon.ErrPerson)
			return
		}
		p.v.mu.Lock()
		if p.v.cuts != nil {
			p.v.cuts() // the ones that were already there stay
		}
		p.v.mu.Unlock()
		reply(w, nil)
	})
	m.HandleFunc("POST /api/link/answer", func(w http.ResponseWriter, r *http.Request) {
		var c struct {
			ID string
			Si bool
		}
		if read(w, r, &c) {
			p.do(w, r, "responder", object{"id": c.ID, "si": c.Si})
		}
	})
	m.HandleFunc("POST /api/link/undo", func(w http.ResponseWriter, r *http.Request) { // "It wasn't me"
		var c struct{ ID string }
		if read(w, r, &c) {
			p.do(w, r, "deshacer", object{"id": c.ID})
		}
	})
}

// tellLink sends to every tab how it is going. Without p.v.mu.
func (p *panel) tellLink() {
	p.v.turn.Lock()
	defer p.v.turn.Unlock()
	p.inV.tellOthers("link.update", p.v.snapshot())
}

func (p *panel) begin(ids []string) error {
	names := map[string]string{}
	v, err := p.d.Action(p.ctx, "elegidos", object{"ids": ids}, true)
	if err != nil {
		return err
	}
	for _, x := range v.([]link.Neighbour) {
		names[x.ID] = x.Name
	}
	p.v.mu.Lock()
	if p.v.va {
		p.v.mu.Unlock()
		return &daemon.Failure{TextLine: "it is already linking: wait for it to finish or cancel it"}
	}
	ctx, cuts := context.WithCancel(p.ctx)
	p.v.va, p.v.cuts, p.v.bad, p.v.steps = true, cuts, "", nil
	for _, id := range ids {
		p.v.steps = append(p.v.steps, link.Step{ID: id, Name: names[id], Phase: link.PhaseConnecting})
	}
	p.v.mu.Unlock()
	p.tellLink()
	putInto := func(x link.Step) {
		p.v.mu.Lock()
		if i := slices.IndexFunc(p.v.steps, func(y link.Step) bool { return y.ID == x.ID }); i >= 0 {
			p.v.steps[i] = x
		}
		p.v.mu.Unlock()
		p.tellLink()
	}
	go func() {
		defer cuts()
		rs, err := p.d.Link(ctx, ids, true, putInto)
		for _, x := range rs {
			putInto(x)
		}
		p.v.mu.Lock()
		p.v.va, p.v.cuts = false, nil
		if err != nil {
			p.v.bad = err.Error()
		}
		p.v.mu.Unlock()
		p.tellLink()
	}()
	return nil
}
