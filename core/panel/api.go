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

	"trun/core/daemon"
	"trun/core/history"
	"trun/core/install"
	"trun/core/plan"
)

type object = map[string]any

// api are the routes of 7.3. Machine names also hold by their key.
func (p *panel) api() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/session", func(w http.ResponseWriter, r *http.Request) {
		if q := p.l.from(r); q == nobody {
			failWith(w, http.StatusUnauthorized, "no_session", "open the panel with `trun panel`")
		} else {
			reply(w, object{"person": q == person})
		}
	})
	m.HandleFunc("POST /api/session", func(w http.ResponseWriter, r *http.Request) {
		var c struct {
			Code string `json:"code"`
		}
		if !read(w, r, &c) {
			return
		}
		token, expires, ok := p.l.enter(c.Code)
		if !ok {
			failWith(w, http.StatusUnauthorized, "no_session", "that code is no longer valid: open the panel with `trun panel`")
			return
		}
		reply(w, object{"key": token, "expires_at": expires.UnixMilli()})
	})
	m.HandleFunc("DELETE /api/session", func(w http.ResponseWriter, r *http.Request) {
		if p.l.from(r) != person {
			failWith(w, http.StatusUnauthorized, "no_session", "there is no session to close")
			return
		}
		answer(w, nil, p.l.leave(sessionOf(r)))
	})

	m.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) { reply(w, p.d.Snapshot()) })
	m.HandleFunc("GET /api/machines", func(w http.ResponseWriter, r *http.Request) { reply(w, p.d.Snapshot().Peers) })
	m.HandleFunc("GET /api/events", p.events)
	m.HandleFunc("POST /api/events/{connection}/follow", p.follow)
	m.HandleFunc("POST /api/events/{connection}/unfollow", p.giveUp)

	m.HandleFunc("GET /api/jobs", p.jobs)
	m.HandleFunc("GET /api/jobs/{peer}/{id}", p.job)
	m.HandleFunc("GET /api/jobs/{peer}/{id}/log", p.output)
	m.HandleFunc("POST /api/jobs/{peer}/{id}/download", p.askDownload)
	for path, what := range map[string]string{"cancel": "cancel", "bump": "bump", "rerun": "relaunch"} {
		m.HandleFunc("POST /api/jobs/{peer}/{id}/"+path, func(w http.ResponseWriter, r *http.Request) {
			if k, id, ok := p.which(w, r); ok {
				b, _, err := p.d.QueryPeer(r.Context(), k, daemon.Query{What: what, ID: id})
				if what == "relaunch" && err == nil {
					answer(w, object{"peer": k, "id": b}, nil)
					return
				}
				answer(w, nil, err)
			}
		})
	}
	m.HandleFunc("GET /api/stats", p.accounts)
	m.HandleFunc("GET /api/waits", p.waits)
	m.HandleFunc("GET /api/timeline", p.line)

	for path, yes := range map[string]bool{"pause": true, "resume": false} {
		m.HandleFunc("POST /api/queue/"+path, func(w http.ResponseWriter, r *http.Request) {
			p.do(w, r, "pause", object{"yes": yes})
		})
	}
	m.HandleFunc("PUT /api/order", func(w http.ResponseWriter, r *http.Request) {
		var c struct {
			Peers []string `json:"peers"`
			Mode  string   `json:"mode"`
		}
		if read(w, r, &c) {
			p.do(w, r, "order", object{"peers": c.Peers, "mode": c.Mode})
		}
	})
	m.HandleFunc("PATCH /api/config", func(w http.ResponseWriter, r *http.Request) {
		var c struct {
			Settings map[string]string `json:"settings"`
			Days     [2]int            `json:"days"` // if the clean-up is lowered: the ones the person has seen
		}
		if read(w, r, &c) {
			p.do(w, r, "settings", object{"settings": c.Settings, "days": c.Days})
		}
	})
	m.HandleFunc("GET /api/cleanup", func(w http.ResponseWriter, r *http.Request) {
		s, k := integer(r, "outputs", 0), integer(r, "copies", 0)
		if s < 1 || k < 1 {
			failWith(w, http.StatusBadRequest, "", "the days of outputs and copies are missing")
			return
		}
		reply(w, p.d.WouldBeSurplus(r.Context(), [2]int{s, k}))
	})
	m.HandleFunc("POST /api/cleanup", func(w http.ResponseWriter, r *http.Request) {
		var c struct {
			Yes  bool   `json:"yes"`
			Days [2]int `json:"days"` // the ones the person has seen: outputs and copies
		}
		if read(w, r, &c) {
			p.do(w, r, "cleanup", object{"yes": c.Yes, "days": c.Days})
		}
	})
	m.HandleFunc("POST /api/notices/{id}/close", func(w http.ResponseWriter, r *http.Request) {
		if p.l.from(r) != person {
			fails(w, daemon.ErrPerson)
			return
		}
		p.d.DismissNotice(r.PathValue("id"))
		p.inV.look()
		reply(w, nil)
	})
	m.HandleFunc("GET /api/agents", func(w http.ResponseWriter, r *http.Request) { reply(w, object{"text": install.Instructions}) })
	m.HandleFunc("POST /api/hook", func(w http.ResponseWriter, r *http.Request) { // on all the connected ones
		var c struct {
			Yes bool `json:"yes"`
		}
		if read(w, r, &c) {
			p.do(w, r, "notice", object{"yes": c.Yes})
		}
	})
	p.apiPeers(m)
	p.apiLink(m)
	m.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		failWith(w, http.StatusNotFound, "", "that does not exist")
	})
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

func integer(r *http.Request, n string, yes int) int {
	if v, err := strconv.Atoi(r.URL.Query().Get(n)); err == nil {
		return v
	}
	return yes
}

// do asks the service for something, with the identity of whoever asks.
func (p *panel) do(w http.ResponseWriter, r *http.Request, what string, c object) {
	v, err := p.d.Action(r.Context(), what, c, p.l.from(r) == person)
	p.inV.look()
	answer(w, v, err)
}

// which is the job in the address: machine and number (R-3).
func (p *panel) which(w http.ResponseWriter, r *http.Request) (key string, id int, ok bool) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id == 0 || id < 0 && !strings.HasSuffix(r.URL.Path, "/cancel") { // a trial has a negative one (0007, R-10)
		failWith(w, http.StatusNotFound, daemon.NotThere, "that job does not exist")
		return "", 0, false
	}
	k, err := p.d.Peer(r.PathValue("peer"))
	if err != nil {
		// The digests of an unlinked machine are kept (R-23).
		if t, _ := p.d.Guest(r.PathValue("peer"), id); t == nil {
			fails(w, err)
			return "", 0, false
		}
		k = r.PathValue("peer")
	}
	return k, id, true
}

type listedJob struct {
	history.Job
	Bad bool `json:"bad,omitempty"`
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
		reply(w, object{"jobs": ts})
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
	self, row := p.d.Self(), []listedJob{}
	for _, t := range ts {
		if !es(t.Project, t.Repo) {
			continue
		}
		t.From = cmp.Or(t.From, self)
		row = append(row, listedJob{t.Digest(), t.Bad()})
	}
	more := len(row) > n
	reply(w, object{"jobs": row[:min(n, len(row))], "more": more})
}

// job gives everything known about one. If its machine is not there, what is left here is a
// digest, without the output (R-3).
func (p *panel) job(w http.ResponseWriter, r *http.Request) {
	k, id, ok := p.which(w, r)
	if !ok {
		return
	}
	b, _, err := p.d.QueryPeer(r.Context(), k, daemon.Query{What: "detail", ID: id})
	var f *daemon.Failure
	if errors.As(err, &f) && (f.Code == daemon.NoConnection || f.Code == daemon.NotThere) {
		if t, _ := p.d.Guest(k, id); t != nil {
			x := daemon.Detail{Job: *t, NoOutput: daemon.NoConnection, NoRelaunch: upperFirst(f.TextLine) + "."}
			if f.Code == daemon.NotThere {
				x.NoOutput = daemon.NotThere
			}
			x.From = k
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
	Bad bool `json:"bad,omitempty"`
}

func upperFirst(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return strings.ToUpper(string(r[0])) + string(r[1:])
}

// output gives the end of the output; with q, the lines where a text appears; with follow=1,
// whatever gets written.
func (p *panel) output(w http.ResponseWriter, r *http.Request) {
	k, id, ok := p.which(w, r)
	if !ok {
		return
	}
	c := daemon.Query{What: "output", ID: id, N: integer(r, "n", 0)}
	if q := r.URL.Query().Get("q"); q != "" {
		c = daemon.Query{What: "search", ID: id, TextLine: q}
	}
	if r.URL.Query().Get("follow") == "1" {
		c = daemon.Query{What: "follow", ID: id, Since: int64(integer(r, "from", 0))}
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
	reply(w, object{"path": "/download/" + c})
}

func (p *panel) downloadFrom(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	h := fingerprint(r.PathValue("code"))
	p.mu.Lock()
	b, ok := p.downloads[h]
	delete(p.downloads, h)
	p.mu.Unlock()
	if !ok || time.Now().After(b.until) {
		http.Error(w, "This download has expired: ask for it again from the panel.", http.StatusGone)
		return
	}
	_, f, err := p.d.QueryPeer(r.Context(), b.key, daemon.Query{What: "download", ID: b.id})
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
	days := min(max(integer(r, "days", 7), 1), 365)
	rows, err := p.d.Stats(time.Now().AddDate(0, 0, -days))
	if err != nil {
		fails(w, err)
		return
	}
	summary, err := p.d.Summary(days) // how the split is going (0005, R-8)
	if err != nil {
		fails(w, err)
		return
	}
	ts, err := p.d.Finished(history.Filter{Since: today()})
	if err != nil {
		fails(w, err)
		return
	}
	now, err := p.d.Stats(today())
	if err != nil {
		fails(w, err)
		return
	}
	type doneCh struct {
		Key  string `json:"key"`
		Name string `json:"name"`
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
		k := cmp.Or(t.Key, t.From, p.d.Self())
		i := slices.IndexFunc(ks, func(h doneCh) bool { return h.Key == k })
		if i < 0 {
			i = len(ks)
			ks = append(ks, doneCh{k, cmp.Or(names[k], t.Machine, "Another machine"), 0})
		}
		ks[i].N++
	}
	slices.SortStableFunc(ks, func(a, b doneCh) int { return b.N - a.N })
	for _, f := range now { // the wait that was measured: without what it ran elsewhere before being repeated
		waits += f.WaitS * float64(f.Runs) / float64(max(1, len(ts)))
	}
	reply(w, object{"rows": rows, "summary": summary, "blamed": p.blamed(summary.Now.Causes), "today": object{"jobs": len(ts), "failures": bad, "wait_s": waits, "peers": ks}})
}

// blamed are the jobs that made others wait, by their machine and number, to name them.
func (p *panel) blamed(cs []history.Share) map[string]listedJob {
	r := map[string]listedJob{}
	for _, c := range cs {
		if c.ID == 0 {
			continue
		}
		t := p.d.Known(c.From, c.ID)
		if t == nil {
			for _, l := range p.d.Snapshot().Jobs { // of another machine, and still going on
				if l.From == c.From && l.ID == c.ID {
					t = &history.Job{ID: l.ID, Project: l.Project, Repo: l.Repo, Worktree: l.Worktree, Loose: l.Loose, Runner: l.Runner}
				}
			}
		}
		if t != nil {
			t.From = c.From
			r[fmt.Sprintf("%s/%d", c.From, c.ID)] = listedJob{t.Digest(), t.Bad()}
		}
	}
	return r
}

// waits are the jobs that waited because of something (0005, R-11).
func (p *panel) waits(w http.ResponseWriter, r *http.Request) {
	cause, room := plan.Cause(r.URL.Query().Get("cause")), r.URL.Query().Get("room")
	if (cause == "") == (room == "") {
		failWith(w, http.StatusBadRequest, "", "either cause or room is needed")
		return
	}
	ts, err := p.d.Waited(min(max(integer(r, "days", 7), 1), history.MeasuredDays), cause, room)
	if err != nil {
		fails(w, err)
		return
	}
	type waited struct {
		listedJob
		MS int64 `json:"waited_ms"`
	}
	self, row, ms := p.d.Self(), []waited{}, int64(0)
	for i, t := range ts {
		if ms += t.MS; i >= min(max(integer(r, "n", 20), 1), 500) {
			continue
		}
		if t.From != "" { // of another machine: what is measured there says little of the job
			if x := p.d.Known(t.From, t.ID); x != nil {
				t.Job = *x
			}
		}
		t.From = cmp.Or(t.From, self)
		row = append(row, waited{listedJob{t.Digest(), t.Bad()}, t.MS})
	}
	reply(w, object{"jobs": row, "total": len(ts), "s": float64(ms) / 1000})
}

// Bar is a job on a machine, in the timeline.
type Bar struct {
	From      string `json:"from"`
	ID        int    `json:"id"`
	Project   string `json:"project"`
	Loose     bool   `json:"loose,omitempty"`
	Repo      string `json:"repo"`
	Worktree  string `json:"worktree,omitempty"`
	Runner    string `json:"runner"`
	StartedAt int64  `json:"started_at"`
	End       int64  `json:"ended_at,omitempty"` // zero: it goes on
	State     string `json:"state"`
	Bad       bool   `json:"bad,omitempty"`
	After     string `json:"after,omitempty"` // the machine where it went on after being cut off here
	Helps     string `json:"helps,omitempty"` // the machine of the job, on the one that runs some of its files (0015, R-18)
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
	r1 := map[string][]Bar{}
	helped := func(h *history.Help, b Bar, machine string) {
		if h == nil || h.Began.IsZero() || !h.End.IsZero() && h.End.Before(since) {
			return
		}
		b.StartedAt, b.Helps, b.Bad = h.Began.UnixMilli(), machine, false
		if !h.End.IsZero() {
			b.End = h.End.UnixMilli()
		}
		r1[h.Key] = append(r1[h.Key], b)
	}
	for _, t := range ts {
		b := Bar{From: cmp.Or(t.From, f.Self), ID: t.ID, Project: t.Project, Loose: t.Loose, Repo: t.Repo, Worktree: t.Worktree, Runner: t.Runner}
		for _, c := range cuttings(t) {
			if k := cmp.Or(c.key, keys[c.peer]); k != "" && c.end.After(since) {
				x := b
				x.StartedAt, x.End, x.State, x.After = c.began.UnixMilli(), c.end.UnixMilli(), "cut_off", cmp.Or(names[t.Key], t.Machine)
				r1[k] = append(r1[k], x)
			}
		}
		b.StartedAt, b.End, b.State, b.Bad = t.StartedAt.UnixMilli(), t.End.UnixMilli(), t.State, t.Bad()
		k := cmp.Or(t.Key, b.From)
		r1[k] = append(r1[k], b)
		helped(t.Help, b, cmp.Or(names[k], t.Machine))
	}
	for _, l := range f.Jobs {
		if l.Peer != "" && l.State != "queued" {
			b := Bar{From: l.From, ID: l.ID, Project: l.Project, Loose: l.Loose, Repo: l.Repo, Worktree: l.Worktree, Runner: l.Runner, StartedAt: l.StartedAt.UnixMilli(), State: l.State}
			if l.StartedAt.IsZero() {
				b.StartedAt = until.UnixMilli()
			}
			r1[l.Peer] = append(r1[l.Peer], b)
			helped(l.Help, b, names[l.Peer])
		}
	}
	reply(w, object{"since": since.UnixMilli(), "until": until.UnixMilli(), "peers": r1})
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
		if e.Phase == "cut" { // its time is that of the whole round, with the copy
			r = append(r, cutting{e.Key, e.Peer, now, now.Add(d)})
		}
		if e.Phase == "wait" || e.Phase == "cut" || e.Phase == "missing" {
			now = now.Add(d)
		}
	}
	return r
}

func deadline(r *http.Request, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), d)
}
