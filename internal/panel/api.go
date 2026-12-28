package panel

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"trun/internal/daemon"
	"trun/internal/historial"
	"trun/internal/instalar"
)

type object = map[string]any

// api are the routes of 7.3. Machine names also hold by their key.
func (p *panel) api() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/session", func(w http.ResponseWriter, r *http.Request) {
		if q := p.l.de(r); q == nobody {
			failWith(w, http.StatusUnauthorized, "sin_sesion", "open the panel with `trun panel`")
		} else {
			reply(w, object{"persona": q == person})
		}
	})
	m.HandleFunc("POST /api/session", func(w http.ResponseWriter, r *http.Request) {
		var c struct {
			Code string `json:"codigo"`
		}
		if !read(w, r, &c) {
			return
		}
		token, expires, ok := p.l.enter(c.Code)
		if !ok {
			failWith(w, http.StatusUnauthorized, "sin_sesion", "that code is no longer valid: open the panel with `trun panel`")
			return
		}
		reply(w, object{"llave": token, "vence": expires.UnixMilli()})
	})
	m.HandleFunc("DELETE /api/session", func(w http.ResponseWriter, r *http.Request) {
		if p.l.de(r) != person {
			failWith(w, http.StatusUnauthorized, "sin_sesion", "there is no session to close")
			return
		}
		answer(w, nil, p.l.leave(r.Header.Get(HeaderSession)))
	})

	m.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) { reply(w, p.d.Snapshot()) })
	m.HandleFunc("GET /api/machines", func(w http.ResponseWriter, r *http.Request) { reply(w, p.d.Snapshot().Peers) })
	m.HandleFunc("GET /api/events", p.events)
	m.HandleFunc("POST /api/events/{conexion}/follow", p.follow)
	m.HandleFunc("POST /api/events/{conexion}/unfollow", p.giveUp)

	m.HandleFunc("GET /api/jobs", p.jobs)
	m.HandleFunc("GET /api/jobs/{equipo}/{id}", p.job)
	m.HandleFunc("GET /api/jobs/{equipo}/{id}/log", p.registry)
	m.HandleFunc("POST /api/jobs/{equipo}/{id}/download", p.askDownload)
	for path, what := range map[string]string{"cancel": "cancelar", "bump": "subir", "rerun": "relanzar"} {
		m.HandleFunc("POST /api/jobs/{equipo}/{id}/"+path, func(w http.ResponseWriter, r *http.Request) {
			if k, id, ok := p.which(w, r); ok {
				b, _, err := p.d.QueryPeer(r.Context(), k, daemon.Query{What: what, ID: id})
				if what == "relanzar" && err == nil {
					answer(w, object{"equipo": k, "id": b}, nil)
					return
				}
				answer(w, nil, err)
			}
		})
	}
	m.HandleFunc("GET /api/stats", p.accounts)
	m.HandleFunc("GET /api/timeline", p.line)

	for path, si := range map[string]bool{"pause": true, "resume": false} {
		m.HandleFunc("POST /api/queue/"+path, func(w http.ResponseWriter, r *http.Request) {
			p.do(w, r, "pausa", object{"si": si})
		})
	}
	m.HandleFunc("PUT /api/order", func(w http.ResponseWriter, r *http.Request) {
		var c struct {
			Peers []string `json:"equipos"`
			Mode  string   `json:"modo"`
		}
		if read(w, r, &c) {
			p.do(w, r, "orden", object{"equipos": c.Peers, "modo": c.Mode})
		}
	})
	m.HandleFunc("PATCH /api/config", func(w http.ResponseWriter, r *http.Request) {
		var c struct {
			Settings map[string]string `json:"ajustes"`
			Days     [2]int            `json:"dias"` // if the clean-up is lowered: the ones the person has seen
		}
		if read(w, r, &c) {
			p.do(w, r, "ajustar", object{"ajustes": c.Settings, "dias": c.Days})
		}
	})
	m.HandleFunc("GET /api/cleanup", func(w http.ResponseWriter, r *http.Request) {
		s, k := integer(r, "salidas", 0), integer(r, "copias", 0)
		if s < 1 || k < 1 {
			failWith(w, http.StatusBadRequest, "", "the days of outputs and copies are missing")
			return
		}
		reply(w, p.d.WouldBeSurplus(r.Context(), [2]int{s, k}))
	})
	m.HandleFunc("POST /api/cleanup", func(w http.ResponseWriter, r *http.Request) {
		var c struct {
			Si   bool   `json:"si"`
			Days [2]int `json:"dias"` // the ones the person has seen: outputs and copies
		}
		if read(w, r, &c) {
			p.do(w, r, "limpieza", object{"si": c.Si, "dias": c.Days})
		}
	})
	m.HandleFunc("POST /api/notices/{id}/close", func(w http.ResponseWriter, r *http.Request) {
		if p.l.de(r) != person {
			fails(w, daemon.ErrPerson)
			return
		}
		p.d.DismissNotice(r.PathValue("id"))
		p.inV.look()
		reply(w, nil)
	})
	m.HandleFunc("GET /api/agents", func(w http.ResponseWriter, r *http.Request) { reply(w, object{"texto": install.Instructions}) })
	m.HandleFunc("POST /api/hook", func(w http.ResponseWriter, r *http.Request) { // on all the connected ones
		var c struct{ Si bool }
		if read(w, r, &c) {
			p.do(w, r, "aviso", object{"si": c.Si})
		}
	})
	p.apiPeers(m)
	p.apiLink(m)
	m.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { failWith(w, http.StatusNotFound, "", "no existe") })
	return m
}

func read(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil && !errors.Is(err, io.EOF) {
		failWith(w, http.StatusBadRequest, "", "the request cannot be understood")
		return false
	}
	return true
}

func answer(w http.ResponseWriter, v any, err error) {
	if err != nil {
		fails(w, err)
		return
	}
	reply(w, v)
}

func integer(r *http.Request, n string, si int) int {
	if v, err := strconv.Atoi(r.URL.Query().Get(n)); err == nil {
		return v
	}
	return si
}

// do asks the service for something, with the identity of whoever asks.
func (p *panel) do(w http.ResponseWriter, r *http.Request, what string, c object) {
	v, err := p.d.Action(r.Context(), what, c, p.l.de(r) == person)
	p.inV.look()
	answer(w, v, err)
}

// which is the job in the address: machine and number (R-3).
func (p *panel) which(w http.ResponseWriter, r *http.Request) (key string, id int, ok bool) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id < 1 {
		failWith(w, http.StatusNotFound, daemon.NotThere, "that job does not exist")
		return "", 0, false
	}
	k, err := p.d.Peer(r.PathValue("equipo"))
	if err != nil {
		// The digests of an unlinked machine are kept (R-23).
		if t, _ := p.d.Guest(r.PathValue("equipo"), id); t == nil {
			fails(w, err)
			return "", 0, false
		}
		k = r.PathValue("equipo")
	}
	return k, id, true
}

type listedJob struct {
	history.Job
	Bad bool `json:"mal,omitempty"`
}

// jobs are the finished ones, from newest to oldest, as far back as their output is kept (R-10).
// With state=active, the ones queued or running.
func (p *panel) jobs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	repo := q.Get("repo")
	es := func(project, name string) bool {
		return repo == "" || project == repo || strings.EqualFold(name, repo)
	}
	state := q.Get("state")
	if state == "active" {
		ts := slices.DeleteFunc(p.d.Snapshot().Jobs, func(l daemon.Launched) bool { return !es(l.Project, l.Repo) })
		reply(w, object{"trabajos": ts})
		return
	}
	if state != "" && state != "finished" && state != "failed" {
		failWith(w, http.StatusBadRequest, "", "state is active, finished or failed")
		return
	}
	since := time.Now().AddDate(0, 0, -p.d.KeepsDays())
	if s := int64(integer(r, "since", 0)); s > since.UnixMilli() {
		since = time.UnixMilli(s)
	}
	n := min(max(integer(r, "n", 50), 1), 500)
	x := history.Filter{Failures: state == "failed", Since: since, N: n + 1}
	if a := int64(integer(r, "before", 0)); a > 0 {
		x.Before = time.UnixMilli(a)
	}
	if repo != "" {
		x.N = 0
	}
	ts, err := p.d.Finished(x)
	if err != nil {
		fails(w, err)
		return
	}
	yo, row := p.d.Yo(), []listedJob{}
	for _, t := range ts {
		if !es(t.Project, t.Repo) {
			continue
		}
		t.De = cmp.Or(t.De, yo)
		row = append(row, listedJob{t.Digest(), t.Bad()})
	}
	more := len(row) > n
	reply(w, object{"trabajos": row[:min(n, len(row))], "mas": more})
}

// job gives everything known about one. If its machine is not there, what is left here is a
// digest, without the output (R-3).
func (p *panel) job(w http.ResponseWriter, r *http.Request) {
	k, id, ok := p.which(w, r)
	if !ok {
		return
	}
	b, _, err := p.d.QueryPeer(r.Context(), k, daemon.Query{What: "detalle", ID: id})
	var f *daemon.Failure
	if errors.As(err, &f) && (f.Code == daemon.SinConexion || f.Code == daemon.NotThere) {
		if t, _ := p.d.Guest(k, id); t != nil {
			x := daemon.Detail{Job: *t, NoOutput: daemon.SinConexion, NoRelaunch: upperFirst(f.TextLine) + "."}
			if f.Code == daemon.NotThere {
				x.NoOutput = daemon.NotThere
			}
			x.De = k
			reply(w, detail{&x, t.Bad()})
			return
		}
	}
	if err != nil {
		fails(w, err)
		return
	}
	var x daemon.Detail
	if err := json.Unmarshal(b, &x); err != nil {
		fails(w, err)
		return
	}
	reply(w, detail{&x, x.Bad()})
}

type detail struct {
	*daemon.Detail
	Bad bool `json:"mal,omitempty"`
}

func upperFirst(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return strings.ToUpper(string(r[0])) + string(r[1:])
}

// registry gives the end of the output; with q, the lines where a text appears; with follow=1,
// whatever gets written.
func (p *panel) registry(w http.ResponseWriter, r *http.Request) {
	k, id, ok := p.which(w, r)
	if !ok {
		return
	}
	c := daemon.Query{What: "salida", ID: id, N: integer(r, "n", 0)}
	if q := r.URL.Query().Get("q"); q != "" {
		c = daemon.Query{What: "buscar", ID: id, TextLine: q}
	}
	if r.URL.Query().Get("follow") == "1" {
		c = daemon.Query{What: "seguir", ID: id, Since: int64(integer(r, "from", 0))}
	}
	b, f, err := p.d.QueryPeer(r.Context(), k, c)
	switch {
	case err != nil:
		fails(w, err)
	case f == nil:
		reply(w, b)
	default:
		defer f.Close()
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if _, err := io.Copy(atOnce{w, http.NewResponseController(w)}, f); err != nil {
			panic(http.ErrAbortHandler) // cut off halfway: whoever reads it must know
		}
	}
}

// atOnce sends each chunk as soon as it arrives.
type atOnce struct {
	w io.Writer
	c *http.ResponseController
}

func (a atOnce) Write(b []byte) (int, error) {
	n, err := a.w.Write(b)
	_ = a.c.Flush()
	return n, err
}

// download is a requested download: the browser opens it with a single-use code, because a link
// cannot carry the token.
type download struct {
	key   string
	id    int
	until time.Time
}

func (p *panel) askDownload(w http.ResponseWriter, r *http.Request) {
	k, id, ok := p.which(w, r)
	if !ok {
		return
	}
	c := rand.Text()
	p.mu.Lock()
	for h, b := range p.downloads {
		if time.Now().After(b.until) {
			delete(p.downloads, h)
		}
	}
	p.downloads[fingerprint(c)] = download{k, id, time.Now().Add(codeTTL)}
	p.mu.Unlock()
	reply(w, object{"ruta": "/descarga/" + c})
}

func (p *panel) downloadFrom(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	h := fingerprint(r.PathValue("codigo"))
	p.mu.Lock()
	b, ok := p.downloads[h]
	delete(p.downloads, h)
	p.mu.Unlock()
	if !ok || time.Now().After(b.until) {
		http.Error(w, "This download has expired: ask for it again from the panel.", http.StatusGone)
		return
	}
	_, f, err := p.d.QueryPeer(r.Context(), b.key, daemon.Query{What: "bajar", ID: b.id})
	if err != nil {
		http.Error(w, upperFirst(err.Error())+".", http.StatusNotFound)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="trun-%d.log"`, b.id))
	if _, err := io.Copy(w, f); err != nil {
		panic(http.ErrAbortHandler) // cut off halfway: the browser must not take it as good
	}
}

// today starts at 00:00 on this machine.
func today() time.Time {
	a, m, d := time.Now().Date()
	return time.Date(a, m, d, 0, 0, 0, 0, time.Local)
}

// accounts are those of History: what spends the most in some days and how today is going
// (R-10).
func (p *panel) accounts(w http.ResponseWriter, r *http.Request) {
	rows, err := p.d.Stats(time.Now().AddDate(0, 0, -min(max(integer(r, "days", 7), 1), 365)))
	if err != nil {
		fails(w, err)
		return
	}
	ts, err := p.d.Finished(history.Filter{Since: today()})
	if err != nil {
		fails(w, err)
		return
	}
	type doneCh struct {
		Key  string `json:"clave"`
		Name string `json:"nombre"`
		N    int    `json:"n"`
	}
	names := map[string]string{}
	var ks []doneCh
	for _, m := range p.d.Snapshot().Peers {
		names[m.Key] = m.Name
		ks = append(ks, doneCh{m.Key, m.Name, 0})
	}
	bad, waits := 0, 0.0
	for _, t := range ts {
		if t.Bad() {
			bad++
		}
		waits += max(0, t.StartedAt.Sub(t.QueuedAt).Seconds())
		k := cmp.Or(t.Key, t.De, p.d.Yo())
		i := slices.IndexFunc(ks, func(h doneCh) bool { return h.Key == k })
		if i < 0 {
			i = len(ks)
			ks = append(ks, doneCh{k, cmp.Or(names[k], t.Machine, "Another machine"), 0})
		}
		ks[i].N++
	}
	slices.SortStableFunc(ks, func(a, b doneCh) int { return b.N - a.N })
	if len(ts) > 0 {
		waits /= float64(len(ts))
	}
	reply(w, object{"filas": rows, "hoy": object{"trabajos": len(ts), "fallos": bad, "espera_s": waits, "equipos": ks}})
}

// Slash is a job on a machine, in the timeline.
type Slash struct {
	De        string `json:"de"`
	ID        int    `json:"id"`
	Project   string `json:"proyecto"`
	Loose     bool   `json:"suelto,omitempty"`
	Repo      string `json:"repo"`
	Worktree  string `json:"worktree,omitempty"`
	Runner    string `json:"runner"`
	StartedAt int64  `json:"inicio"`
	End       int64  `json:"fin,omitempty"` // cero: sigue
	State     string `json:"estado"`
	Bad       bool   `json:"mal,omitempty"`
	After     string `json:"despues,omitempty"` // the machine where it went on after being cut off here
}

const maxBars = 3000

// line gives the bars of each machine, by its key.
func (p *panel) line(w http.ResponseWriter, r *http.Request) {
	until := time.Now()
	since := until.Add(-time.Duration(min(max(integer(r, "minutes", 60), 1), 24*60)) * time.Minute)
	ts, err := p.d.Finished(history.Filter{Since: since, N: maxBars})
	if err != nil {
		fails(w, err)
		return
	}
	f := p.d.Snapshot()
	keys, names := map[string]string{}, map[string]string{}
	for _, m := range f.Peers {
		keys[m.Name], names[m.Key] = m.Key, m.Name
	}
	r1 := map[string][]Slash{}
	for _, t := range ts {
		b := Slash{De: cmp.Or(t.De, f.Yo), ID: t.ID, Project: t.Project, Loose: t.Loose, Repo: t.Repo, Worktree: t.Worktree, Runner: t.Runner}
		for _, c := range cuttings(t) {
			if k := cmp.Or(c.key, keys[c.peer]); k != "" && c.end.After(since) {
				x := b
				x.StartedAt, x.End, x.State, x.After = c.began.UnixMilli(), c.end.UnixMilli(), "cortado", cmp.Or(names[t.Key], t.Machine)
				r1[k] = append(r1[k], x)
			}
		}
		b.StartedAt, b.End, b.State, b.Bad = t.StartedAt.UnixMilli(), t.End.UnixMilli(), t.State, t.Bad()
		k := cmp.Or(t.Key, b.De)
		r1[k] = append(r1[k], b)
	}
	for _, l := range f.Jobs {
		if l.Peer != "" && l.State != "en_cola" {
			b := Slash{De: l.De, ID: l.ID, Project: l.Project, Loose: l.Loose, Repo: l.Repo, Worktree: l.Worktree, Runner: l.Runner, StartedAt: l.StartedAt.UnixMilli(), State: l.State}
			if l.StartedAt.IsZero() {
				b.StartedAt = until.UnixMilli()
			}
			r1[l.Peer] = append(r1[l.Peer], b)
		}
	}
	reply(w, object{"desde": since.UnixMilli(), "hasta": until.UnixMilli(), "equipos": r1})
}

type cutting struct {
	key        string // the machine's; old ones did not have it, and it is looked up by its name
	peer       string
	began, end time.Time
}

// cuttings gets from the journey the machines on which a job was cut off before the last one.
func cuttings(t history.Job) (r []cutting) {
	if t.RelaunchedFrom == "" {
		return nil
	}
	now := t.QueuedAt
	for _, e := range t.Journey {
		d := time.Duration(e.MS) * time.Millisecond
		if e.Phase == "corte" { // its time is that of the whole round, with the copy
			r = append(r, cutting{e.Key, e.Peer, now, now.Add(d)})
		}
		if e.Phase == "espera" || e.Phase == "corte" || e.Phase == "falta" {
			now = now.Add(d)
		}
	}
	return r
}

func deadline(r *http.Request, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), d)
}
