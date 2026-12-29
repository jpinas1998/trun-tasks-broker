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
	"trun/internal/history"
	"trun/internal/link"
	"trun/internal/network"
	"trun/internal/plan"
)

// apiPeers are the actions on a machine (R-12, R-13 and R-16).
func (p *panel) apiPeers(m *http.ServeMux) {
	action := func(path, what string, with func(*asks) object) {
		m.HandleFunc("POST /api/machines/{peer}/"+path, func(w http.ResponseWriter, r *http.Request) {
			var c asks
			if !read(w, r, &c) {
				return
			}
			k, err := p.d.Peer(r.PathValue("peer"))
			if err != nil {
				fails(w, err)
				return
			}
			x := object{}
			if with != nil {
				x = with(&c)
			}
			x["peer"] = k
			if gb, ok := x["gb"]; ok { // what a person has seen is told by machine
				x["gb"] = object{k: gb}
			}
			p.do(w, r, what, x)
		})
	}
	action("drain", "use", func(*asks) object { return object{"yes": false} })
	action("undrain", "use", func(*asks) object { return object{"yes": true} })
	action("unlock", "release", nil)
	action("rename", "rename", func(c *asks) object { return object{"name": c.Name} })
	action("update", "update", nil)
	action("retry", "retry", func(c *asks) object { return object{"project": c.Project} })
	action("hook", "notice", func(c *asks) object { return object{"yes": c.Yes} })
	action("cores", "cores", func(c *asks) object { return object{"n": c.Cores} })
	action("unlink", "unlink", func(c *asks) object { return object{"delete": c.Delete} })
	action("deps", "deps", func(c *asks) object { return object{"yes": c.Yes, "gb": c.GB} })
	action("deps_max", "deps_max", func(c *asks) object { return object{"gb": c.GB} })
	m.HandleFunc("GET /api/machines/{peer}/networks", func(w http.ResponseWriter, r *http.Request) {
		if k, err := p.d.Peer(r.PathValue("peer")); err != nil {
			fails(w, err)
		} else {
			reply(w, p.d.Measure(r.Context(), k))
		}
	})
	m.HandleFunc("GET /api/machines/{peer}/projects", p.projects)
}

type asks struct {
	Name    string `json:"name"`
	Project string `json:"project"`
	Yes     bool   `json:"yes"`
	Delete  bool   `json:"delete"`
	Cores   int    `json:"cores"`

	GB float64 `json:"gb"`
}

// Project says whether a machine can do one, and if not, why (R-13).
type Project struct {
	Project string      `json:"project"`
	Name    string      `json:"name"`
	Missing string      `json:"missing,omitempty"`
	Marks   []plan.Mark `json:"marks,omitempty"`
	Loose   bool        `json:"loose,omitempty"` // a folder with neither git nor .trun.toml: only for what clashed in it

	Recipes []plan.Ready       `json:"recipes,omitempty"` // how what it needs is there, by runner (0007, R-25)
	Apart   []daemon.ApartPair `json:"apart,omitempty"`   // runners that do not overlap there (0006, R-9)
}

func (p *panel) projects(w http.ResponseWriter, r *http.Request) {
	k, err := p.d.Peer(r.PathValue("peer"))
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
		if t.Project == "" || seenList[t.Project] {
			continue
		}
		seenList[t.Project] = true
		x := Project{Project: t.Project, Name: t.Repo, Missing: daemon.Can(m, t.Needs), Loose: t.Loose}
		for _, q := range m.Marks {
			if q.Project == t.Project && !q.Only {
				x.Marks = append(x.Marks, q)
			}
		}
		for _, q := range m.Apart {
			if q.Project == t.Project {
				x.Apart = append(x.Apart, q)
			}
		}
		if x.Loose && len(x.Apart) == 0 {
			continue
		}
		x.Recipes = lastOnes(m.Recipes, t.Project)
		rs = append(rs, x)
	}
	for _, q := range m.Recipes { // the first time, while its job is still in the queue
		if q.State == plan.Trying && !seenList[q.Project] {
			seenList[q.Project] = true
			rs = append(rs, Project{Project: q.Project, Name: plan.Short(q.Project), Recipes: lastOnes(m.Recipes, q.Project)})
		}
	}
	slices.SortFunc(rs, func(a, b Project) int { return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	reply(w, rs)
}

// lastOnes is the last thing known on a machine of each runner of a project. When installing fails
// it is for all the ones that use that recipe, and what was known of them before no longer counts.
func lastOnes(rs []plan.Ready, project string) (r []plan.Ready) {
	rs = slices.DeleteFunc(slices.Clone(rs), func(x plan.Ready) bool { return x.Project != project })
	slices.SortStableFunc(rs, func(a, b plan.Ready) int {
		if a.State == plan.Trying != (b.State == plan.Trying) { // it says more than anything from before
			return map[bool]int{true: -1, false: 1}[a.State == plan.Trying]
		}
		return b.When.Compare(a.When)
	})
	var said []string
	for _, x := range rs {
		of := x.Runners
		if x.Runner != "" {
			of = []string{x.Runner}
		}
		left := slices.DeleteFunc(slices.Clone(of), func(n string) bool { return slices.Contains(said, n) })
		if len(of) > 0 && len(left) == 0 {
			continue
		}
		x.Runners, said = left, append(said, left...)
		if r = append(r, x); len(of) == 0 {
			break // it is not known whose it is: of all of them
		}
	}
	slices.SortFunc(r, func(a, b plan.Ready) int { return slices.Compare(a.Runners, b.Runners) })
	return r
}

// linkMsg is the assistant: one at a time, and every tab sees it (R-14).
type linkMsg struct {
	mu     sync.Mutex
	turn   sync.Mutex // what is told comes out in order
	steps  []link.Step
	active bool
	cuts   context.CancelFunc
	bad    string
}

// Linking is how it is going, for the screen.
type Linking struct {
	Active bool        `json:"active"`
	Steps  []link.Step `json:"steps"`
	Error  string      `json:"error,omitempty"`
}

func (v *linkMsg) snapshot() Linking {
	v.mu.Lock()
	defer v.mu.Unlock()
	return Linking{v.active, append([]link.Step{}, v.steps...), v.bad}
}

func (p *panel) apiLink(m *http.ServeMux) {
	m.HandleFunc("GET /api/link", func(w http.ResponseWriter, r *http.Request) {
		ctx, end := deadline(r, 20*time.Second)
		defer end()
		v, err := p.d.Action(ctx, "neighbours", nil, false)
		if err != nil {
			fails(w, err)
			return
		}
		vs := v.(daemon.Neighbours)
		reply(w, object{"peers": vs.Peers, "missing": vs.Missing, "why": network.WhyMissing(vs.Missing), "progress": p.v.snapshot()})
	})
	m.HandleFunc("GET /api/install", func(w http.ResponseWriter, r *http.Request) {
		reply(w, object{"line": network.InstallLine(r.Context(), p.d.PeersPort())})
	})
	m.HandleFunc("POST /api/link/preview", func(w http.ResponseWriter, r *http.Request) {
		var c daemon.Choice
		if read(w, r, &c) {
			p.do(w, r, "preview", object{"ids": c.IDs})
		}
	})
	m.HandleFunc("POST /api/link/start", func(w http.ResponseWriter, r *http.Request) {
		var c daemon.Choice
		if !read(w, r, &c) {
			return
		}
		if p.l.from(r) != person {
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
		if p.l.from(r) != person {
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
			ID  string `json:"id"`
			Yes bool   `json:"yes"`
		}
		if read(w, r, &c) {
			p.do(w, r, "answer", object{"id": c.ID, "yes": c.Yes})
		}
	})
	m.HandleFunc("POST /api/link/undo", func(w http.ResponseWriter, r *http.Request) { // "It wasn't me"
		var c struct{ ID string }
		if read(w, r, &c) {
			p.do(w, r, "undo", object{"id": c.ID})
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
	v, err := p.d.Action(p.ctx, "chosen", object{"ids": ids}, true)
	if err != nil {
		return err
	}
	for _, x := range v.([]link.Neighbour) {
		names[x.ID] = x.Name
	}
	p.v.mu.Lock()
	if p.v.active {
		p.v.mu.Unlock()
		return &daemon.Failure{TextLine: "it is already linking: wait for it to finish or cancel it"}
	}
	ctx, cuts := context.WithCancel(p.ctx)
	p.v.active, p.v.cuts, p.v.bad, p.v.steps = true, cuts, "", nil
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
		p.v.active, p.v.cuts = false, nil
		if err != nil {
			p.v.bad = err.Error()
		}
		p.v.mu.Unlock()
		p.tellLink()
	}()
	return nil
}
