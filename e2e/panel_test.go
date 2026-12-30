package e2e

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"trun/internal/history"
)

// Criteria of 0004 through the API the browser uses, with the token `trun panel` gives it.

// browser is an open session in a machine's panel.
type browser struct {
	t     *testing.T
	root  string // http://127.0.0.1:puerto
	token string
}

// address runs `trun panel` as a person would, and gives what would be opened.
func (e *pc) address() string {
	e.t.Helper()
	bin, f := filepath.Join(e.ts, "bin"), filepath.Join(e.ts, "opened")
	for _, n := range []string{"open", "xdg-open"} {
		e.write(filepath.Join(bin, n), "#!/bin/sh\nprintf %s \"$1\" > "+f+"\n")
	}
	e.env = append(e.env, "PATH="+bin+":/usr/bin:/bin:/usr/sbin:/sbin")
	if code, s := e.terminal("panel").end(); code != 0 {
		e.t.Fatalf("trun panel: %d\n%s", code, s)
	}
	return reads(f)
}

func (e *pc) panel() *browser {
	e.t.Helper()
	root, code, ok := strings.Cut(e.address(), "/#c=")
	n := &browser{t: e.t, root: root}
	var r struct {
		Key string `json:"key"`
	}
	if !ok || n.asks("POST", "/session", map[string]string{"code": code}, &r) != 200 || r.Key == "" {
		e.t.Fatalf("%s cannot be entered", root)
	}
	n.token = r.Key
	return n
}

// asks makes a request to the API and leaves the answer in v.
func (n *browser) asks(method, path string, body, v any) int {
	n.t.Helper()
	r := n.petition(method, "/api"+path, body)
	r.Header.Set("X-Trun-Session", n.token)
	return n.sends(r, v)
}

func (n *browser) petition(method, path string, body any) *http.Request {
	n.t.Helper()
	var b io.Reader
	if body != nil {
		j, _ := json.Marshal(body)
		b = bytes.NewReader(j)
	}
	r, err := http.NewRequest(method, n.root+path, b)
	if err != nil {
		n.t.Fatal(err)
	}
	return r
}

func (n *browser) sends(r *http.Request, v any) int {
	n.t.Helper()
	x, err := (&http.Client{Timeout: 20 * time.Second}).Do(r)
	if err != nil {
		n.t.Fatal(err)
	}
	defer x.Body.Close()
	b, _ := io.ReadAll(x.Body)
	if s, ok := v.(*string); ok {
		*s = string(b)
	} else if v != nil && len(b) > 0 {
		if err := json.Unmarshal(b, v); err != nil {
			n.t.Fatalf("%s %s: %v\n%s", r.Method, r.URL.Path, err, b)
		}
	}
	return x.StatusCode
}

// fine is asks for what has to go well.
func (n *browser) fine(method, path string, body, v any) {
	n.t.Helper()
	var s string
	if c := n.asks(method, path, body, &s); c >= 300 {
		n.t.Fatalf("%s %s: %d %s", method, path, c, s)
	}
	if v != nil {
		if err := json.Unmarshal([]byte(s), v); err != nil {
			n.t.Fatalf("%s %s: %v\n%s", method, path, err, s)
		}
	}
}

type panelSnapshot struct {
	Self     string `json:"self"`
	Config   string
	Mode     string            `json:"mode"`
	Paused   bool              `json:"paused"`
	Peers    []panelPeer       `json:"peers"`
	Jobs     []panelJob        `json:"jobs"`
	Colours  map[string]int    `json:"colours"`
	Notices  []panelNotice     `json:"notices"`
	Settings map[string]string `json:"settings"`
	Behind   []string          `json:"behind"`
}

type panelNotice struct {
	ID       string
	Kind     string `json:"kind"`
	TextLine string `json:"text"`
}

type panelPeer struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	State       string `json:"state"`
	Use         bool   `json:"use"`
	HeldBack    bool   `json:"held_back"`
	Budget      int    `json:"budget"`
	Logical     int    `json:"logical_cores"`
	CPU         float64
	RunningJobs []struct {
		ID      int
		Cores   int    `json:"cores"`
		Project string `json:"project"`
		Origin  string `json:"origin"`
	} `json:"running_jobs"`
	Claude struct {
		Folders    int `json:"folders"`
		WithNotice int `json:"with"`
	}
	Cleanup *struct {
		Uses    [2]int  `json:"uses"`
		Asks    *[2]int `json:"asks"`
		Outputs int     `json:"outputs"`
	} `json:"cleanup"`
}

type panelJob struct {
	From       string `json:"from"`
	State      string `json:"state"`
	Repo       string
	Runner     string
	Peer       string `json:"peer"`
	Project    string `json:"project"`
	Reason     string `json:"reason"`
	ID         int
	Bad        bool   `json:"bad"`
	Machine    string `json:"machine"`
	Key        string `json:"machine_key"`
	Cancelled  string `json:"cancelled_from"`
	Exit       *int   `json:"exit_code"`
	NoOutput   string `json:"no_output"`
	NoRelaunch string `json:"no_relaunch"`
	Repeatable bool   `json:"repeatable"`
	Tests      *struct {
		Passed   int `json:"passed"`
		Failed   int `json:"failed"`
		Failures []struct {
			File string `json:"file"`
			Test string
			Msg  string `json:"message"`
			Line int    `json:"line"`
		} `json:"failures"`
	}
}

func (n *browser) snapshot() (f panelSnapshot) {
	n.t.Helper()
	n.fine("GET", "/status", nil, &f)
	return f
}

// key of a machine by its name.
func (n *browser) key(name string) string {
	n.t.Helper()
	for _, m := range n.snapshot().Peers {
		if m.Name == name {
			return m.Key
		}
	}
	n.t.Fatalf("%s is not there", name)
	return ""
}

// sseEvents opens the live changes, and sends each one with the moment it arrives.
type sseEvent struct {
	kind, datum string
	t           time.Time
}

func (n *browser) sseEvents() <-chan sseEvent {
	n.t.Helper()
	r := n.petition("GET", "/api/events", nil)
	r.Header.Set("X-Trun-Session", n.token)
	x, err := http.DefaultClient.Do(r)
	if err != nil || x.StatusCode != 200 {
		n.t.Fatalf("events: %v %v", x, err)
	}
	n.t.Cleanup(func() { x.Body.Close() })
	ch := make(chan sseEvent, 4096)
	go func() {
		defer close(ch)
		l := bufio.NewScanner(x.Body)
		l.Buffer(nil, 32<<20)
		kind := ""
		for l.Scan() {
			if t, ok := strings.CutPrefix(l.Text(), "event: "); ok {
				kind = t
			} else if d, ok := strings.CutPrefix(l.Text(), "data: "); ok {
				ch <- sseEvent{kind, d, time.Now()}
			}
		}
	}()
	return ch
}

// arrives waits for an event that meets something.
func (n *browser) arrives(ch <-chan sseEvent, what string, max time.Duration, f func(sseEvent) bool) sseEvent {
	n.t.Helper()
	end := time.After(max)
	for {
		select {
		case s, ok := <-ch:
			if !ok {
				n.t.Fatalf("%s: it was cut off", what)
			}
			if f(s) {
				return s
			}
		case <-end:
			n.t.Fatalf("%s: it did not arrive in %s", what, max)
		}
	}
}

// job reads one, with everything known about it.
func (n *browser) job(from string, id int) (t panelJob) {
	n.t.Helper()
	n.fine("GET", fmt.Sprintf("/jobs/%s/%d", from, id), nil, &t)
	return t
}

func (n *browser) finishedJobs(q string) (ts []panelJob) {
	n.t.Helper()
	var r struct {
		Jobs []panelJob `json:"jobs"`
	}
	n.fine("GET", "/jobs?state=finished"+q, nil, &r)
	return r.Jobs
}

// CA-2: without a session there is nothing; with the token, what belongs to a person gives 403;
// the code is good once; and another page, another name or another machine do not get in.
func TestPanelEnter(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a")
	a := c.eq["a"]
	if r := a.trun("panel"); r.code != 2 || strings.Contains(r.out+r.err, "#c=") {
		t.Errorf("without a terminal: %+v", r)
	}
	dir := a.address()
	root, invite, _ := strings.Cut(dir, "/#c=")
	n := &browser{t: t, root: root}
	token := strings.TrimSpace(reads(filepath.Join(a.home, "token")))
	asks := func(method, path string, head map[string]string, body any) (int, string) {
		t.Helper()
		r := n.petition(method, path, body)
		for k, v := range head {
			if k == "Host" {
				r.Host = v
			} else {
				r.Header.Set(k, v)
			}
		}
		var s string
		return n.sends(r, &s), s
	}
	with := map[string]string{"X-Trun-Token": token}
	key := func() string {
		_, s := asks("GET", "/api/status", with, nil)
		var f panelSnapshot
		json.Unmarshal([]byte(s), &f)
		return f.Self
	}()
	if key == "" {
		t.Fatal("with the token one can look")
	}
	for _, r := range [][2]string{{"GET", "/api/status"}, {"GET", "/api/machines"}, {"GET", "/api/jobs"}, {"GET", "/api/jobs/" + key + "/1"}, {"GET", "/api/jobs/" + key + "/1/log"},
		{"GET", "/api/events"}, {"GET", "/api/stats"}, {"GET", "/api/timeline"}, {"GET", "/api/link"}, {"GET", "/api/install"}, {"GET", "/api/session"}, {"GET", "/api/agents"},
		{"POST", "/api/queue/pause"}, {"PATCH", "/api/config"}, {"PUT", "/api/order"}, {"POST", "/api/link/start"}, {"GET", "/api/not/there"}} {
		for _, head := range []map[string]string{nil, {"X-Trun-Token": "no"}, {"X-Trun-Session": token}, {"X-Trun-Token": ""}} {
			if code, s := asks(r[0], r[1], head, nil); code != 401 || strings.Contains(s, key) {
				t.Errorf("%v with %v: %d %s", r, head, code, s)
			}
		}
	}
	// R-21: with the token, nothing that belongs to a person.
	for _, r := range []struct {
		method, path string
		body         any
	}{{"POST", "/api/link/start", map[string]any{"ids": []string{"x"}}}, {"POST", "/api/link/answer", map[string]any{"id": "x", "yes": true}}, {"POST", "/api/link/undo", map[string]any{"id": "x"}},
		{"POST", "/api/link/cancel", nil}, {"POST", "/api/machines/" + key + "/unlink", nil}, {"POST", "/api/machines/" + key + "/update", nil}, {"POST", "/api/hook", map[string]any{"yes": true}},
		{"POST", "/api/machines/" + key + "/hook", map[string]any{"yes": true}}, {"POST", "/api/cleanup", map[string]any{"yes": true}}, {"POST", "/api/notices/x/close", nil},
		{"PATCH", "/api/config", map[string]any{"settings": map[string]string{"log_days": "1"}, "days": []int{1, 30}}}} {
		if code, s := asks(r.method, r.path, with, r.body); code != 403 || !strings.Contains(s, "person") {
			t.Errorf("%s with the token: %d %s", r.path, code, s)
		}
	}
	// The code: once, and nothing with a made-up one.
	enters := func(c string) (int, string) { return asks("POST", "/api/session", nil, map[string]string{"code": c}) }
	if code, _ := enters("NOTVALID"); code != 401 {
		t.Errorf("with a made-up code: %d", code)
	}
	code, s := enters(invite)
	var x struct {
		Key string `json:"key"`
	}
	json.Unmarshal([]byte(s), &x)
	if code != 200 || x.Key == "" {
		t.Fatalf("it does not get in: %d %s", code, s)
	}
	if code, _ := enters(invite); code != 401 {
		t.Errorf("the code is valid twice: %d", code)
	}
	mine := map[string]string{"X-Trun-Session": x.Key}
	if code, _ := asks("GET", "/api/status", mine, nil); code != 200 {
		t.Errorf("with the session: %d", code)
	}
	if b := reads(filepath.Join(a.home, "sessions.json")); strings.Contains(b, x.Key) || b == "" {
		t.Error("the key is on the disk")
	}
	// Another page of the same browser, and another name that leads to this machine.
	for _, head := range []map[string]string{{"Origin": "http://127.0.0.1:9"}, {"Origin": "https://bad.example"}, {"Origin": "null"}, {"Host": "bad.example"}, {"Host": "bad.example:" + root[strings.LastIndex(root, ":")+1:]}} {
		head["X-Trun-Session"] = x.Key
		if code, _ := asks("GET", "/api/status", head, nil); code != 403 {
			t.Errorf("with %v: %d", head, code)
		}
	}
	r := n.petition("GET", "/", nil)
	p, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	p.Body.Close()
	if q := p.Header.Get("Content-Security-Policy"); !strings.Contains(q, "default-src 'none'") || strings.Contains(q, "unsafe") || p.Header.Get("Access-Control-Allow-Origin") != "" || p.Header.Get("Set-Cookie") != "" {
		t.Errorf("headers: %v", p.Header)
	}
	// From another machine of the network there is no connection.
	port := root[strings.LastIndex(root, ":")+1:]
	ds, _ := net.InterfaceAddrs()
	for _, d := range ds {
		if ip, ok := d.(*net.IPNet); ok && !ip.IP.IsLoopback() && !ip.IP.IsLinkLocalUnicast() {
			if c, err := net.DialTimeout("tcp", net.JoinHostPort(ip.IP.String(), port), time.Second); err == nil {
				c.Close()
				t.Errorf("the panel can be reached over %s", ip.IP)
			}
		}
	}
	if code, _ := asks("DELETE", "/api/session", mine, nil); code != 204 {
		t.Errorf("closing the session: %d", code)
	}
	if code, _ := asks("GET", "/api/status", mine, nil); code != 401 {
		t.Errorf("the closed session is valid: %d", code)
	}
}

// RNF-18: a page left open by a version that spoke Spanish keeps its session, finds out that there
// is another version, which makes it reload, and its address leads to the new one.
func TestPanelOldPage(t *testing.T) {
	t.Parallel()
	n := freshHome(t, "a").eq["a"].panel()
	r := n.petition("GET", "/api/events", nil)
	r.Header.Set("X-Trun-Sesion", n.token)
	x, err := http.DefaultClient.Do(r)
	if err != nil || x.StatusCode != 200 {
		t.Fatalf("%v %v", x, err)
	}
	defer x.Body.Close()
	for l := bufio.NewScanner(x.Body); l.Scan(); {
		if l.Text() == "event: estado" {
			if l.Scan(); !strings.Contains(l.Text(), `"version":"0.`) {
				t.Errorf("it is told %s", l.Text())
			}
			break
		}
	}
	c := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for old, now := range map[string]string{"/historial": "/history", "/equipos/k%2Fj": "/machines/k%2Fj", "/trabajos/k/7": "/jobs/k/7", "/vincular?instalar": "/link"} {
		x, err := c.Get(n.root + old)
		if err != nil {
			t.Fatal(err)
		}
		x.Body.Close()
		if d := x.Header.Get("Location"); d != now {
			t.Errorf("%s leads to %q", old, d)
		}
	}
}

// CA-1, CA-5 and CA-18: what happens on another machine is seen in less than a second, and
// cancelling one does not touch the one with its same number on another machine.
func TestPanelLive(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	b, q := c.eq["b"], t.TempDir()
	n := a.panel()
	var chs []<-chan sseEvent
	for range 8 { // eight tabs
		chs = append(chs, n.sseEvents())
	}
	x := b.en("things", "--local", "--cores", "1", "sh", "-c", "echo $$ > "+q+"/one; sleep 60")
	x.Start()
	defer x.Process.Kill()
	state := func(what func(panelSnapshot) bool) func(sseEvent) bool {
		return func(s sseEvent) bool {
			var f panelSnapshot
			return s.kind == "state" && json.Unmarshal([]byte(s.datum), &f) == nil && what(f)
		}
	}
	runs := func(from string) func(panelSnapshot) bool {
		return func(f panelSnapshot) bool {
			return slices.ContainsFunc(f.Jobs, func(t panelJob) bool { return t.From == from && t.State == "running" })
		}
	}
	kb, ka := n.key("b"), n.key("a")
	pid := pidOfPath(b.bench, filepath.Join(q, "one"))
	t0 := time.Now() // it is already running: how long it takes to be seen from here
	for i, ch := range chs {
		if s := n.arrives(ch, fmt.Sprintf("tab %d sees it", i), 5*time.Second, state(runs(kb))); s.t.Sub(t0) > time.Second {
			t.Errorf("it takes %s to show", s.t.Sub(t0))
		}
	}
	y := a.en("things", "--local", "--cores", "1", "sh", "-c", "echo $$ > "+q+"/two; sleep 60")
	y.Start()
	defer y.Process.Kill()
	other := pidOfPath(a.bench, filepath.Join(q, "two"))
	n.arrives(chs[0], "the one here", 3*time.Second, state(runs(ka)))
	f := n.snapshot()
	if len(f.Jobs) != 2 || f.Jobs[0].ID != 1 || f.Jobs[1].ID != 1 {
		t.Fatalf("both are number 1: %+v", f.Jobs)
	}
	t0 = time.Now()
	n.fine("POST", "/jobs/"+kb+"/1/cancel", nil, nil)
	x.Wait()
	if d := time.Since(t0); x.ProcessState.ExitCode() != 143 || d > 12*time.Second {
		t.Errorf("whoever launched it gets %d after %s", x.ProcessState.ExitCode(), d)
	}
	end := time.Now()
	s := n.arrives(chs[7], "it ends in the last tab", 5*time.Second, state(func(f panelSnapshot) bool { return len(f.Jobs) == 1 && f.Jobs[0].From == ka }))
	if s.t.Sub(end) > time.Second {
		t.Errorf("it takes %s to show that it ended", s.t.Sub(end))
	}
	if alive(pid) || !alive(other) {
		t.Errorf("the cancelled one goes on: %v; the other, alive: %v", alive(pid), alive(other))
	}
	if z := n.job(kb, 1); z.State != "cancelled" || z.Cancelled != "a" {
		t.Errorf("%+v", z)
	}
	n.fine("POST", "/jobs/"+ka+"/1/cancel", nil, nil)
	y.Wait()
	// Launched on one and done on another, it counts once.
	a.project("p", map[string]string{"pytest.sh": passes})
	a.launches("p", "--host", "b", "pytest").es(t, "on b", 0)
	var cs struct {
		Summary history.Summary `json:"summary"`
		Today   struct {
			Jobs  int `json:"jobs"`
			Peers []struct {
				Key string `json:"key"`
				N   int
			} `json:"peers"`
		} `json:"today"`
	}
	for _, e := range []*pc{a, b} {
		p := n
		if e == b {
			p = b.panel()
		}
		e.until("the figures of "+e.name, 5*time.Second, func() bool { p.fine("GET", "/stats", nil, &cs); return cs.Today.Jobs >= 3 })
		e.until("the summary of "+e.name, 10*time.Second, func() bool { p.fine("GET", "/stats", nil, &cs); return cs.Summary.Now.Jobs >= 3 })
		if cs.Today.Jobs != 3 || cs.Today.Peers[0].Key != kb || cs.Today.Peers[0].N != 2 || len(cs.Summary.Goals) != 3 {
			t.Errorf("on %s: %+v", e.name, cs)
		}
	}
}

func pidOfPath(b *bench, f string) (pid int) {
	b.until("start-up of "+f, 10*time.Second, func() bool { pid, _ = strconv.Atoi(strings.TrimSpace(reads(f))); return pid > 0 })
	return pid
}

// CA-6 and CA-7: the pause and the order hold on all of them, and are still there after
// restarting one.
func TestPanelPauseAndOrder(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b", "c")
	b := c.eq["b"]
	n := a.panel()
	q := t.TempDir()
	x := b.en("things", "--local", "--cores", "1", "sh", "-c", "echo $$ > "+q+"/one; sleep 3; echo end")
	var leavesTo strings.Builder
	x.Stdout = &leavesTo
	x.Start()
	pidOfPath(b.bench, filepath.Join(q, "one"))
	n.fine("POST", "/queue/pause", nil, nil)
	for _, e := range c.eq {
		e.until("pause on "+e.name, 3*time.Second, func() bool { return strings.Contains(e.trun("status").out, "paused") })
	}
	b.shutDownAndWait(x)
	if !strings.Contains(leavesTo.String(), "end") {
		t.Errorf("the one there did not end: %s", leavesTo.String())
	}
	if s := b.trun("status").out; !strings.Contains(s, "paused") {
		t.Errorf("after restarting b:\n%s", s)
	}
	for _, e := range c.eq {
		e.launches("things", "--max-wait", "1", "sh", "-c", "echo $MACHINE > "+q+"/enters").es(t, "paused, on "+e.name, 75)
	}
	if reads(filepath.Join(q, "enters")) != "" {
		t.Error("one was admitted while paused")
	}
	n.fine("POST", "/queue/resume", nil, nil)
	// The order: c first, whoever launches it.
	ks := []string{n.key("c"), n.key("a"), n.key("b")}
	n.fine("PUT", "/order", map[string]any{"peers": ks, "mode": "order"}, nil)
	for _, e := range c.eq {
		e.until("the order on "+e.name, 5*time.Second, func() bool { return e.ve() == "c a b" })
		e.until("all connected with "+e.name, 15*time.Second, func() bool { return !strings.Contains(e.trun("status").out, "takes no") })
	}
	for _, e := range []*pc{a, b} {
		e.until("nothing running, seen from "+e.name, 5*time.Second, func() bool {
			return !slices.ContainsFunc(e.state().Machines, func(m struct {
				InUse int `json:"cores_in_use"`
			}) bool {
				return m.InUse > 0
			})
		})
		e.project("p", map[string]string{"pytest.sh": "echo runs on $MACHINE; " + passes})
		e.launches("p", "pytest").es(t, "from "+e.name, 0, "runs on c")
	}
}

// shutDownAndWait waits for what is running to end, and restarts trund.
func (b *bench) shutDownAndWait(x interface{ Wait() error }) {
	_ = x.Wait()
	b.shutDown()
	b.trun("status")
}

// CA-8 and CA-24: what fails, with its file and line; if it cannot be read, the code. The output
// can be searched and downloaded whole.
func TestPanelResult(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	for _, e := range c.eq {
		e.program("flutter", `exec sh ./flutter.sh`)
	}
	n := a.panel()
	ka := n.key("a")
	fails := "echo '=== FAILURES ==='\necho '___ test_one ___'\necho 'tests/test_a.py:12: in test_one'\necho 'E   assert 402 == 200'\necho '___ test_two ___'\necho 'tests/test_b.py:7: in test_two'\necho \"E   KeyError: 'x'\"\n" +
		"echo '=== short test summary info ==='\necho 'FAILED tests/test_a.py::test_one - assert 402 == 200'\necho \"FAILED tests/test_b.py::test_two - KeyError: 'x'\"\necho '2 failed, 5 passed, 1 skipped in 1.00s'\nexit 1\n"
	a.project("p", map[string]string{"pytest.sh": "i=0; while [ $i -lt 6000 ]; do echo line $i; i=$((i+1)); done\n" + fails, "flutter.sh": "echo compiling; echo it breaks here >&2; exit 65\n"})
	r := a.launches("p", "pytest")
	r.es(t, "it fails", 1)
	x := n.job(ka, 1)
	if x.Tests == nil || x.Tests.Failed != 2 || x.Tests.Passed != 5 || len(x.Tests.Failures) != 2 || !x.Bad {
		t.Fatalf("%+v", x)
	}
	for i, q := range []struct {
		f string
		l int
	}{{"tests/test_a.py", 12}, {"tests/test_b.py", 7}} {
		if g := x.Tests.Failures[i]; g.File != q.f || g.Line != q.l || g.Msg == "" {
			t.Errorf("%+v", g)
		}
	}
	var s struct {
		TextLine string `json:"text"`
		Lines    int    `json:"lines"`
		Total    int
	}
	n.fine("GET", "/jobs/"+ka+"/1/log", nil, &s)
	if ls := strings.Count(s.TextLine, "\n") + 1; ls != 5000 || s.Lines < 6000 || !strings.HasSuffix(strings.TrimSpace(s.TextLine), "in 1.00s") {
		t.Errorf("it shows %d of %d lines", ls, s.Lines)
	}
	var h struct {
		Total int
		Lines []struct {
			Line     int    `json:"line"`
			TextLine string `json:"text"`
		} `json:"lines"`
	}
	n.fine("GET", "/jobs/"+ka+"/1/log?q="+url.QueryEscape("LINE 17"), nil, &h) // it is before what is shown
	if h.Total != 111 || h.Lines[0].TextLine != "line 17" || h.Lines[0].Line != 18 {
		t.Errorf("search: %+v", h.Total)
	}
	var d struct {
		Path string `json:"path"`
	}
	n.fine("POST", "/jobs/"+ka+"/1/download", nil, &d)
	var everything string
	if code := n.sends(n.petition("GET", d.Path, nil), &everything); code != 200 || everything != r.out {
		t.Errorf("the download: %d, %d of %d bytes", code, len(everything), len(r.out))
	}
	if code := n.sends(n.petition("GET", d.Path, nil), &everything); code != 410 {
		t.Errorf("the address of the download is valid twice: %d", code)
	}
	a.launches("p", "flutter", "test").es(t, "flutter", 65)
	x = n.job(ka, 2)
	n.fine("GET", "/jobs/"+ka+"/2/log", nil, &s)
	if x.Exit == nil || *x.Exit != 65 || x.State != "failed" || !strings.Contains(s.TextLine, "it breaks here") {
		t.Errorf("%+v %q", x, s.TextLine)
	}
	if ts := n.finishedJobs(""); len(ts) != 2 || !ts[0].Bad || ts[0].ID != 2 {
		t.Errorf("%+v", ts)
	}
}

// CA-9: relaunching, and when it cannot be done.
func TestPanelRelaunch(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b")
	n := a.panel()
	ka := n.key("a")
	a.project("p", map[string]string{"pytest.sh": passes})
	a.launches("p", "--cores", "1", "pytest", "-q").es(t, "p", 0)
	var r struct {
		Peer string `json:"peer"`
		ID   int
	}
	n.fine("POST", "/jobs/"+ka+"/1/rerun", nil, &r)
	a.until("the relaunched one ends", 15*time.Second, func() bool { return n.job(ka, r.ID).State == "ok" })
	if x := n.job(ka, 1); !x.Repeatable || x.NoRelaunch != "" {
		t.Errorf("a test is repeated without asking: %+v", x)
	}
	a.launches("things", "sh", "-c", "exit 0").es(t, "script", 0)
	if x := n.job(ka, 3); x.Repeatable || x.NoRelaunch != "" {
		t.Errorf("a script asks for another click: %+v", x)
	}
	no := func(id int, part string) {
		t.Helper()
		x := n.job(ka, id)
		var s string
		if code := n.asks("POST", fmt.Sprintf("/jobs/%s/%d/rerun", ka, id), nil, &s); code < 400 || !strings.Contains(strings.ToLower(x.NoRelaunch), part) {
			t.Errorf("%d can be relaunched (%d): %q %s", id, code, x.NoRelaunch, s)
		}
	}
	a.launches("things", "sh", "-c", "true", "MI_TOKEN=hunter2secreto").es(t, "secret", 0)
	no(4, "secret")
	a.launches("outside", "--local", "true").es(t, "folder", 0)
	os.RemoveAll(filepath.Join(a.dir, "outside"))
	no(5, "folder")
}

// CA-10 and CA-19: linking from the panel leaves the same as `trun link`; the notice of the one
// that receives it is closed and does not come back.
func TestPanelLink(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b", "c")
	a, b := c.eq["a"], c.eq["b"]
	n, m := a.panel(), b.panel()
	c.eq["c"].trun("status")
	var v struct {
		Peers []struct {
			ID    string
			Name  string
			State string `json:"state"`
		} `json:"peers"`
		Missing string `json:"missing"`
	}
	var ids []string
	a.until("both show up", 15*time.Second, func() bool {
		n.fine("GET", "/link", nil, &v)
		ids = nil
		for _, e := range v.Peers {
			if e.State == "wifi" {
				ids = append(ids, e.ID)
			}
		}
		return len(ids) == 2
	})
	var p struct {
		Stay []string `json:"stay"`
	}
	n.fine("POST", "/link/preview", map[string]any{"ids": ids}, &p)
	ch := n.sseEvents()
	n.fine("POST", "/link/start", map[string]any{"ids": ids}, nil)
	if code := n.asks("POST", "/link/start", map[string]any{"ids": ids}, nil); code < 400 {
		t.Errorf("two at once: %d", code)
	}
	for _, x := range []*browser{m, c.eq["c"].panel()} {
		a.until("the request", 15*time.Second, func() bool {
			for _, y := range x.snapshot().Notices {
				if y.Kind == "request" {
					x.fine("POST", "/link/answer", map[string]any{"id": y.ID, "yes": true}, nil)
					return true
				}
			}
			return false
		})
	}
	n.arrives(ch, "it ends", 30*time.Second, func(s sseEvent) bool {
		var x struct {
			Active bool `json:"active"`
			Steps  []struct {
				Phase string `json:"phase"`
			} `json:"steps"`
		}
		json.Unmarshal([]byte(s.datum), &x)
		return s.kind == "link.update" && !x.Active && len(x.Steps) == 2 && x.Steps[0].Phase == "done" && x.Steps[1].Phase == "done"
	})
	for _, e := range c.eq {
		e.until("they are all seen from "+e.name, 10*time.Second, func() bool { return len(e.machines()) == 3 && !strings.Contains(e.trun("status").out, "offline") })
	}
	// Two notices: the linked one and one more. Once the first is closed, the second comes up.
	os.WriteFile(filepath.Join(b.home, "config.toml"), []byte("[admission\n"), 0o600)
	var before []panelNotice
	b.until("two notices", 8*time.Second, func() bool {
		// Not a passing one, like the one about going over Tailscale: it would not be there later.
		before = m.snapshot().Notices
		return len(before) >= 2 && before[1].Kind == "config"
	})
	if before[0].Kind != "linked" {
		t.Errorf("%+v", before)
	}
	m.fine("POST", "/notices/"+url.PathEscape(before[0].ID)+"/close", nil, nil)
	for range 2 {
		// Without counting them: there may be a passing one behind.
		if y := m.snapshot().Notices; len(y) == 0 || y[0].ID != before[1].ID {
			t.Errorf("after dismissing it: %+v; before: %+v", y, before)
		}
		b.shutDown() // it does not come back on restarting either
		b.trun("status")
		b.until("the panel comes back", 10*time.Second, func() bool { return m.responds() })
	}
}

func (n *browser) responds() bool {
	r := n.petition("GET", "/api/status", nil)
	r.Header.Set("X-Trun-Session", n.token)
	x, err := http.DefaultClient.Do(r)
	if err != nil {
		return false
	}
	x.Body.Close()
	return x.StatusCode == 200
}

// CA-13: the session is still good when trund comes back.
func TestPanelComesBack(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a")
	a := c.eq["a"]
	n := a.panel()
	ch := n.sseEvents()
	n.arrives(ch, "it connects", 5*time.Second, func(s sseEvent) bool { return s.kind == "state" })
	a.shutDown()
	for shuts := time.After(5 * time.Second); ; {
		select {
		case _, ok := <-ch:
			if ok {
				continue
			}
		case <-shuts:
			t.Fatal("the connection is not cut off")
		}
		break
	}
	a.trun("status")
	a.until("the session is valid", 10*time.Second, n.responds)
}

// CA-11 and CA-23: settings hold on all of them at once; an impossible one is not stored; and
// nothing is deleted for keeping fewer days until a person confirms it.
func TestPanelSettings(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b")
	a, b := c.eq["a"], c.eq["b"]
	for i, e := range []*pc{a, b, b} { // outputs from 90 days ago, and from 5 days ago
		e.trun("sh", "-c", "echo hello").es(t, "a job", 0)
		_ = i
	}
	oldOne := func(e *pc, id, days int) string {
		f := filepath.Join(e.home, "logs", fmt.Sprintf("%d.log", id))
		x := time.Now().AddDate(0, 0, -days)
		if err := os.Chtimes(f, x, x); err != nil {
			t.Fatal(err)
		}
		return f
	}
	this := func(f string) bool { _, err := os.Stat(f); return err == nil }
	b.trun("config", "set", "cleanup.log_ttl_days", "120").es(t, "b keeps more", 0)
	a5, b5, b90 := oldOne(a, 1, 5), oldOne(b, 1, 5), oldOne(b, 2, 90)
	c.linkTo("a", "b")
	n, m := a.panel(), b.panel()
	kb := n.key("b")
	cleanup := func(p *browser, k string) *struct {
		Uses    [2]int  `json:"uses"`
		Asks    *[2]int `json:"asks"`
		Outputs int     `json:"outputs"`
	} {
		for _, e := range p.snapshot().Peers {
			if e.Key == k {
				return e.Cleanup
			}
		}
		return nil
	}
	b.until("b waits for the confirmation", 8*time.Second, func() bool {
		l := cleanup(m, kb)
		return l != nil && l.Asks != nil && l.Asks[0] == 7 && l.Uses[0] == 120 && l.Outputs == 1
	})
	restarts := func() {
		b.shutDown()
		b.trun("status")
		b.until("it comes back", 10*time.Second, m.responds)
		time.Sleep(300 * time.Millisecond)
	}
	restarts()
	if !this(b90) {
		t.Fatal("on linking, what was 90 days old was deleted")
	}
	adjusts := func(p *browser, kv ...string) (int, string) {
		x := map[string]string{}
		for i := 0; i < len(kv); i += 2 {
			x[kv[i]] = kv[i+1]
		}
		var s string
		return p.asks("PATCH", "/config", map[string]any{"settings": x}, &s), s
	}
	// Typing 14 does not go through 1: the panel only sends the whole value, and raising asks
	// nothing.
	if code, s := adjusts(n, "log_days", "14"); code != 204 {
		t.Errorf("14: %d %s", code, s)
	}
	// Lowering to 3 without confirming stays pending; with the second click, it is deleted.
	var x struct {
		Outputs int  `json:"outputs"`
		Peers   int  `json:"peers"`
		Removal bool `json:"removal"`
	}
	n.fine("GET", "/cleanup?outputs=3&copies=30", nil, &x)
	if x.Outputs != 3 || x.Peers != 2 || !x.Removal {
		t.Errorf("%+v would be deleted", x)
	}
	r := a.agent(".", "config", "set", "cleanup.log_ttl_days", "3")
	r.es(t, "an agent lowers it", 0)
	time.Sleep(time.Second)
	restarts()
	if !this(a5) || !this(b5) || !this(b90) {
		t.Fatalf("it was deleted without confirming: %v %v %v", this(a5), this(b5), this(b90))
	}
	var s string
	if code := n.asks("POST", "/cleanup", map[string]any{"yes": true, "days": []int{5, 30}}, &s); code == 204 || !strings.Contains(s, "the days changed") {
		t.Errorf("it confirms other days than the ones asked for: %d %s", code, s)
	}
	n.fine("POST", "/cleanup", map[string]any{"yes": true, "days": []int{3, 30}}, nil)
	a.until("now it is", 10*time.Second, func() bool { return !this(a5) && !this(b5) && !this(b90) })

	// Imposibles.
	for _, kv := range [][]string{{"cpu", "[20, 50]"}, {"cpu", "[150, 70]"}, {"pause_s", "-1"}, {"log_days", "0"}, {"log_days", "400"}, {"notthere", "1"}} {
		if code, s := adjusts(n, kv...); code != 400 || s == "" {
			t.Errorf("%v: %d %s", kv, code, s)
		}
	}
	value := func(e *pc, k string) string { return strings.TrimSpace(e.trun("config", "get", k).out) }
	en := func(what, k, v string) {
		t.Helper()
		for _, e := range c.eq {
			e.until(what+" on "+e.name, 8*time.Second, func() bool { return value(e, k) == v })
		}
	}
	// Both limits at once, from the panel; from `config set`; and by hand.
	if code, s := adjusts(n, "cpu", "[60, 40]"); code != 204 {
		t.Fatalf("cpu: %d %s", code, s)
	}
	en("cpu from the panel", "admission.cpu_high", "60")
	en("cpu from the panel", "admission.cpu_low", "40")
	b.trun("config", "set", "admission.cpu_high", "90").es(t, "config set", 0)
	en("config set", "admission.cpu_high", "90")
	path := filepath.Join(a.home, "config.toml")
	good := reads(path)
	os.WriteFile(path, []byte(strings.Replace(good, "cpu_high = 90", "cpu_high = 95", 1)), 0o600)
	en("a mano", "admission.cpu_high", "95")
	good = reads(path)
	// Empty, broken or deleted: nobody changes anything, and there is a notice.
	for _, bad := range []string{"", "[admission]\ncpu_high = = 3\n", "-"} {
		if bad == "-" {
			os.Remove(path)
		} else {
			os.WriteFile(path, []byte(bad), 0o600)
		}
		a.until("it is said", 8*time.Second, func() bool { return n.snapshot().Config != "" })
		if s := n.snapshot().Config; strings.Contains(bad, "=") && !strings.Contains(s, "line 2") {
			t.Errorf("it does not say where: %q", s)
		}
		a.shutDown()
		a.trun("status")
		a.until("it comes back", 10*time.Second, n.responds)
		if v := value(b, "admission.cpu_high"); v != "95" || n.snapshot().Settings["cpu"] != "[95,40]" && n.snapshot().Settings["cpu"] != "[95, 40]" {
			t.Errorf("with %q: b has %s and a %s", bad, v, n.snapshot().Settings["cpu"])
		}
		os.WriteFile(path, []byte(good), 0o600)
		a.until("it is fixed", 8*time.Second, func() bool { return n.snapshot().Config == "" })
	}
}

// CA-23: what a person confirmed holds for that lowering, and not for a later one.
func TestPanelOldConfirmation(t *testing.T) {
	adjusts := func(n *browser, confirms bool, days string) {
		n.t.Helper()
		x := map[string]any{"settings": map[string]string{"log_days": days}}
		if v, _ := strconv.Atoi(days); confirms {
			x["days"] = []int{v, 0}
		}
		n.fine("PATCH", "/config", x, nil)
	}
	oldOne := func(t *testing.T, e *pc) (this func() bool) {
		f := filepath.Join(e.home, "logs", "1.log")
		x := time.Now().AddDate(0, 0, -20)
		if err := os.Chtimes(f, x, x); err != nil {
			t.Fatal(err)
		}
		return func() bool { _, err := os.Stat(f); return err == nil }
	}
	keeps := func(e *pc, days string) {
		e.t.Helper()
		e.until(days+" on "+e.name, 8*time.Second, func() bool { return strings.TrimSpace(e.trun("config", "get", "cleanup.log_ttl_days").out) == days })
	}
	waits := func(n *browser, k string, days int) func() bool {
		return func() bool {
			return slices.ContainsFunc(n.snapshot().Peers, func(m panelPeer) bool {
				return m.Key == k && m.Cleanup != nil && m.Cleanup.Asks != nil && m.Cleanup.Asks[0] == days
			})
		}
	}
	t.Run("on linking", func(t *testing.T) {
		t.Parallel()
		c := freshHome(t, "a", "b", "c")
		c.linkTo("a", "b")
		a, b := c.eq["a"], c.eq["b"]
		a.trun("true")
		b.trun("true")
		n := a.panel()
		adjusts(n, true, "3")
		adjusts(c.eq["c"].panel(), true, "3")
		keeps(b, "3")
		adjusts(n, false, "90")
		keeps(b, "90")
		time.Sleep(time.Second)
		ea, eb, kb := oldOne(t, a), oldOne(t, b), n.key("b")
		a.agent(".", "config", "set", "cleanup.log_ttl_days", "7").es(t, "agent", 0)
		a.until("it stays pending", 8*time.Second, waits(n, kb, 7))
		c.linkTo("a", "c")
		time.Sleep(3 * time.Second)
		if !ea() || !eb() {
			t.Errorf("deleted without confirming: a %v, b %v", !ea(), !eb())
		}
	})
	t.Run("the same days", func(t *testing.T) {
		t.Parallel()
		a := freshHome(t, "a").eq["a"]
		a.trun("true")
		n := a.panel()
		adjusts(n, true, "3")
		adjusts(n, false, "90")
		keeps(a, "90")
		time.Sleep(time.Second)
		ea := oldOne(t, a)
		a.agent(".", "config", "set", "cleanup.log_ttl_days", "3").es(t, "agent", 0)
		a.until("it stays pending", 8*time.Second, waits(n, n.key("a"), 3))
		// Whoever confirms another setting does not confirm this one, which they have not seen.
		var s string
		if code := n.asks("PATCH", "/config", map[string]any{"settings": map[string]string{"copy_days": "20"}, "days": []int{90, 20}}, &s); code == 204 || !strings.Contains(s, "the days changed") {
			t.Errorf("it confirms what has not been seen: %d %s", code, s)
		}
		if x := n.snapshot().Settings["copy_days"]; x != "30" {
			t.Errorf("it says no, and keeps %s", x)
		}
		n.fine("PATCH", "/config", map[string]any{"settings": map[string]string{"copy_days": "20"}, "days": []int{0, 20}}, nil)
		a.until("only the one that has seen it", 5*time.Second, func() bool { return n.snapshot().Peers[0].Cleanup.Uses == [2]int{90, 20} })
		time.Sleep(2 * time.Second)
		if !ea() {
			t.Error("deleted without confirming")
		}
		adjusts(n, true, "3")
		a.until("confirmed", 5*time.Second, func() bool { l := n.snapshot().Peers[0].Cleanup; return l.Uses[0] == 3 && l.Asks == nil })
	})
	// It is confirmed on b, offline, while a brings c into the group, which keeps more.
	t.Run("another one joins", func(t *testing.T) {
		t.Parallel()
		c := freshHome(t, "a", "b", "c")
		c.linkTo("a", "b")
		a, b, z := c.eq["a"], c.eq["b"], c.eq["c"]
		z.trun("config", "set", "cleanup.log_ttl_days", "90").es(t, "c", 0)
		z.trun("true")
		time.Sleep(time.Second)
		ez, m := oldOne(t, z), b.panel()
		a.agent(".", "config", "set", "cleanup.log_ttl_days", "30").es(t, "30", 0)
		a.agent(".", "config", "set", "cleanup.log_ttl_days", "7").es(t, "7", 0)
		b.until("it arrives", 8*time.Second, func() bool { return m.snapshot().Settings["log_days"] == "7" })
		a.shutDown()
		adjusts(m, true, "7")
		adjusts(m, true, "7")
		b.shutDown()
		a.trun("status")
		c.linkTo("a", "c")
		b.trun("status")
		n := a.panel()
		a.until("b comes back, and c waits for a person", 20*time.Second, func() bool { return a.relaunched("b").State != "down" && waits(n, n.key("c"), 7)() })
		time.Sleep(3 * time.Second)
		if !ez() {
			t.Error("deleted without anybody seeing what c had")
		}
	})
	t.Run("off", func(t *testing.T) {
		t.Parallel()
		c := freshHome(t, "a", "b")
		c.linkTo("a", "b")
		a, b := c.eq["a"], c.eq["b"]
		b.trun("true")
		n := a.panel()
		adjusts(n, false, "90")
		keeps(b, "90")
		time.Sleep(time.Second)
		eb, kb := oldOne(t, b), n.key("b")
		b.shutDown()
		a.until("down", 20*time.Second, func() bool { return a.relaunched("b").State == "down" })
		adjusts(n, true, "3")
		a.until("it no longer waits for anyone", 5*time.Second, func() bool {
			return !slices.ContainsFunc(n.snapshot().Peers, func(m panelPeer) bool { return m.Cleanup.Asks != nil || m.Cleanup.Uses[0] != 3 })
		})
		adjusts(n, false, "90")
		a.agent(".", "config", "set", "cleanup.log_ttl_days", "7").es(t, "agent", 0)
		b.trun("status")
		a.until("it comes back and waits", 20*time.Second, waits(n, kb, 7))
		time.Sleep(2 * time.Second)
		if !eb() {
			t.Error("deleted without confirming")
		}
	})
}

// CA-11: with config.toml deleted, changing one setting does not take the others back to the
// factory ones.
func TestPanelConfigDeleted(t *testing.T) {
	for name, changes := range map[string]func(a, b *pc, n *browser){
		"config set": func(a, _ *pc, _ *browser) { a.trun("config", "set", "admission.admit_spacing_s", "2") },
		"panel": func(_, _ *pc, n *browser) {
			n.fine("PATCH", "/config", map[string]any{"settings": map[string]string{"pause_s": "2"}}, nil)
		},
		"another machine and a restart": func(a, b *pc, _ *browser) {
			b.trun("config", "set", "admission.admit_spacing_s", "2")
			a.until("made again", 8*time.Second, func() bool { _, err := os.Stat(filepath.Join(a.home, "config.toml")); return err == nil })
			a.shutDown()
			a.trun("status")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := freshHome(t, "a", "b")
			c.linkTo("a", "b")
			a, b := c.eq["a"], c.eq["b"]
			value := func(e *pc, k string) string { return strings.TrimSpace(e.trun("config", "get", k).out) }
			for _, kv := range [][2]string{{"admission.cpu_low", "40"}, {"admission.cpu_high", "60"}, {"cleanup.log_ttl_days", "90"}} {
				a.trun("config", "set", kv[0], kv[1]).es(t, kv[0], 0)
			}
			b.until("they arrive", 8*time.Second, func() bool { return value(b, "admission.cpu_high") == "60" && value(b, "cleanup.log_ttl_days") == "90" })
			n, port := a.panel(), value(a, "panel.port")
			os.Remove(filepath.Join(a.home, "config.toml"))
			a.until("it is said", 8*time.Second, func() bool { return n.snapshot().Config != "" })
			changes(a, b, n)
			for _, e := range []*pc{a, b} {
				e.until("the pause arrives", 10*time.Second, func() bool { return value(e, "admission.admit_spacing_s") == "2" })
			}
			a.until("the panel is still there", 10*time.Second, func() bool { return n.responds() && n.snapshot().Config == "" })
			for _, e := range []*pc{a, b} {
				if x := []string{value(e, "admission.cpu_high"), value(e, "admission.cpu_low"), value(e, "cleanup.log_ttl_days")}; !slices.Equal(x, []string{"60", "40", "90"}) {
					t.Errorf("on %s they have changed: %v", e.name, x)
				}
			}
			if p := value(a, "panel.port"); p != port {
				t.Errorf("the port was %s and is %s", port, p)
			}
		})
	}
}

// CA-22: a cut stays with its machine even if it is renamed and another takes the name it had.
func TestPanelCutsAndNames(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b", "c")
	n := a.panel()
	kb, kc := n.key("b"), n.key("c")
	q := t.TempDir()
	a.project("api", map[string]string{"pytest.sh": slow(q, "c")})
	x := a.en("api", "--cores", "1", "pytest")
	if err := x.Start(); err != nil {
		t.Fatal(err)
	}
	notedOnes(a.bench, filepath.Join(q, "b"))
	c.eq["b"].shutDown()
	x.Wait()
	bars := func(what string) {
		t.Helper()
		var r struct {
			Peers map[string][]struct {
				State string `json:"state"`
				After string `json:"after"`
			} `json:"peers"`
		}
		n.fine("GET", "/timeline?minutes=60", nil, &r)
		if b, c := r.Peers[kb], r.Peers[kc]; len(b) != 1 || b[0].State != "cut_off" || len(c) != 1 || c[0].State != "ok" {
			t.Errorf("%s: b %+v, c %+v", what, b, c)
		}
	}
	bars("antes")
	n.fine("POST", "/machines/"+kb+"/rename", map[string]string{"name": "old"}, nil)
	n.fine("POST", "/machines/"+kc+"/rename", map[string]string{"name": "b"}, nil)
	bars("with the names changed")
}

// CA-12: Claude Code's notice is put in each folder, once, without touching others; where there
// is no Claude Code nothing is created; and removing it leaves everything as it was.
func TestPanelClaudeNotice(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b", "c")
	a, b := c.eq["a"], c.eq["b"]
	homeDir := func(e *pc) string { return filepath.Join(e.home, "home") }
	relaunched := filepath.Join(homeDir(a), ".claude-work")
	myOne := `{"model":"x","hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"mi-aviso"}]}]}}` + "\n"
	fs := []string{filepath.Join(homeDir(a), ".claude", "settings.json"), filepath.Join(relaunched, "settings.json"), filepath.Join(homeDir(b), ".claude", "settings.json")}
	for _, f := range fs {
		a.write(f, myOne)
	}
	for _, f := range []string{".profile", ".zshrc", ".zshenv", ".bash_profile"} { // a's terminal uses another folder
		a.write(filepath.Join(homeDir(a), f), "export CLAUDE_CONFIG_DIR="+relaunched+"\n")
	}
	c.linkTo("a", "b", "c")
	n := a.panel()
	folders := func(k string) (int, int) {
		for _, e := range n.snapshot().Peers {
			if e.Name == k {
				return e.Claude.WithNotice, e.Claude.Folders
			}
		}
		return -1, -1
	}
	theyAre := func(k string, with, from int) func() bool {
		return func() bool { x, y := folders(k); return x == with && y == from }
	}
	a.until("the folders are seen", 40*time.Second, func() bool { return theyAre("a", 0, 2)() && theyAre("b", 0, 1)() && theyAre("c", 0, 0)() })
	for range 2 {
		n.fine("POST", "/hook", map[string]any{"yes": true}, nil)
	}
	for _, f := range fs {
		if s := reads(f); strings.Count(s, "trun hook")+strings.Count(s, "trun\\\" hook") != 1 && strings.Count(s, " hook") != 1 || !strings.Contains(s, "mi-aviso") || !strings.Contains(s, `"model"`) {
			t.Errorf("%s: %s", f, s)
		}
		if g, _ := filepath.Glob(f + "*"); len(g) < 2 {
			t.Errorf("without a backup of %s", f)
		}
	}
	if _, err := os.Stat(filepath.Join(homeDir(c.eq["c"]), ".claude")); err == nil {
		t.Error("Claude Code was created where it was not")
	}
	a.until("they are counted", 10*time.Second, func() bool { return theyAre("a", 2, 2)() && theyAre("b", 1, 1)() })
	n.fine("POST", "/hook", map[string]any{"yes": false}, nil)
	for _, f := range fs {
		var x, y any
		json.Unmarshal([]byte(reads(f)), &x)
		json.Unmarshal([]byte(myOne), &y)
		if p, _ := json.Marshal(x); string(p) != func() string { q, _ := json.Marshal(y); return string(q) }() {
			t.Errorf("it is not left as it was: %s", reads(f))
		}
	}
}

// CA-16: of a machine that goes away its digest remains, and the figures do not change.
func TestPanelOffline(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	b := c.eq["b"]
	n := a.panel()
	kb := n.key("b")
	b.launches("things", "--local", "sh", "-c", "echo hello; exit 3").es(t, "on b", 3)
	a.launches("things", "--local", "true").es(t, "on a", 0)
	a.until("the summary arrives", 5*time.Second, func() bool { return len(n.finishedJobs("")) == 2 })
	figures := func() string { // without how long each machine was on, which goes on being told
		var r struct {
			Rows    json.RawMessage `json:"rows"`
			Summary struct {
				Now json.RawMessage `json:"now"`
			} `json:"summary"`
		}
		n.fine("GET", "/stats", nil, &r)
		return string(r.Rows) + "\n" + string(r.Summary.Now)
	}
	before := figures()
	b.shutDown()
	a.until("it shows that it is not there", 15*time.Second, func() bool {
		for _, e := range n.snapshot().Peers {
			if e.Key == kb {
				return e.State == "down"
			}
		}
		return false
	})
	if later := figures(); later != before {
		t.Errorf("the figures change:\n%s\n%s", before, later)
	}
	x := n.job(kb, 1)
	if x.NoOutput != "offline" || x.Exit == nil || *x.Exit != 3 || !x.Bad || !strings.Contains(x.NoRelaunch, "b") {
		t.Errorf("%+v", x)
	}
	var s string
	if code := n.asks("GET", "/jobs/"+kb+"/1/log", nil, &s); code != 503 {
		t.Errorf("the output: %d %s", code, s)
	}
	n.fine("POST", "/machines/"+kb+"/rename", map[string]string{"name": "old"}, nil) // its history is still its own
	if y := n.job(kb, 1); y.ID != 1 || y.Exit == nil || *y.Exit != 3 {
		t.Errorf("after renaming it: %+v", y)
	}
}

// CA-21: a huge output opens right away and is downloaded whole.
func TestPanelHugeOutput(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a")
	a := c.eq["a"]
	const mb = 199 // over 200, trun cuts the log
	line := strings.Repeat("x", 99) + "\n"
	a.write(filepath.Join(a.dir, "m.txt"), strings.Repeat(line, 1<<20/100+1))
	x := a.cmd("sh", "-c", fmt.Sprintf("i=0; while [ $i -lt %d ]; do cat m.txt; i=$((i+1)); done; echo final", mb))
	x.Stdout = io.Discard
	if err := x.Run(); err != nil {
		t.Fatal(err)
	}
	n := a.panel()
	ka := n.key("a")
	st, err := os.Stat(filepath.Join(a.home, "logs", "1.log"))
	if err != nil || st.Size() < mb<<20 {
		t.Fatalf("%v %v", st, err)
	}
	t0 := time.Now()
	n.job(ka, 1)
	var s struct {
		TextLine string `json:"text"`
		Lines    int    `json:"lines"`
	}
	n.fine("GET", "/jobs/"+ka+"/1/log", nil, &s)
	if d := time.Since(t0); d > 2*time.Second || !strings.HasSuffix(s.TextLine, "final") || s.Lines != mb*(1<<20/100+1)+1 {
		t.Errorf("it takes %s, %d lines", d, s.Lines)
	}
	var d struct {
		Path string `json:"path"`
	}
	n.fine("POST", "/jobs/"+ka+"/1/download", nil, &d)
	r, err := http.Get(n.root + d.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if k, err := io.Copy(io.Discard, r.Body); err != nil || k != st.Size() {
		t.Errorf("%d of %d are downloaded: %v", k, st.Size(), err)
	}
}

// The live output arrives whole, line by line, at two tabs at once.
func TestPanelLiveOutput(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	b, n := c.eq["b"], a.panel()
	kb := n.key("b")
	step := filepath.Join(t.TempDir(), "go")
	x := b.en("things", "--local", "sh", "-c", "echo one; while [ ! -f "+step+" ]; do sleep 0.1; done; echo two; printf three")
	x.Start()
	defer x.Process.Signal(syscall.SIGTERM)
	var w sync.WaitGroup
	a.until("it runs", 10*time.Second, func() bool { return len(n.snapshot().Jobs) == 1 && n.snapshot().Jobs[0].State == "running" })
	for range 2 {
		ch := n.sseEvents()
		var hello struct {
			Connection string `json:"connection"`
		}
		json.Unmarshal([]byte(n.arrives(ch, "hello", 5*time.Second, func(s sseEvent) bool { return s.kind == "hello" }).datum), &hello)
		n.fine("POST", "/events/"+hello.Connection+"/follow", map[string]any{"n": "x", "peer": kb, "id": 1, "since": 0}, nil)
		firstOne := make(chan struct{})
		w.Go(func() {
			everything, ready := "", false
			for s := range ch {
				var t1 struct {
					TextLine string `json:"text"`
					Rest     string `json:"rest"`
					Lines    int    `json:"lines"`
					Ends     bool   `json:"ends"`
				}
				if s.kind != "job.output" || json.Unmarshal([]byte(s.datum), &t1) != nil {
					continue
				}
				if t1.Lines > 0 {
					everything += t1.TextLine + "\n"
				}
				if everything == "one\n" && !ready {
					ready = true
					close(firstOne)
				}
				if t1.Ends {
					if everything += t1.Rest; everything != "one\ntwo\nthree" {
						t.Errorf("%q arrives", everything)
					}
					return
				}
			}
		})
		select {
		case <-firstOne:
		case <-time.After(10 * time.Second):
			t.Fatal("the first line does not arrive while it runs")
		}
	}
	a.write(step, "")
	w.Wait()
	x.Wait()
}

// CA-11: a config.toml written with "admission.cpu_high = …" is changed without spoiling it, and
// one trun cannot change stays as it is. And the notice that it was missing goes away on its
// own.
func TestPanelConfigWrittenOtherwise(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b")
	c.linkTo("a", "b")
	a, b := c.eq["a"], c.eq["b"]
	n, f := a.panel(), filepath.Join(a.home, "config.toml")
	_, panel, _ := strings.Cut(reads(f), "[panel]")
	a.write(f, "admission.cpu_high = 90 # top\nadmission.cpu_low = 80\nadmission.budget = 3\n[panel]"+panel)
	a.until("it is read", 8*time.Second, func() bool { return n.snapshot().Settings["cpu"] == "[90,80]" })
	n.fine("PATCH", "/config", map[string]any{"settings": map[string]string{"pause_s": "3", "cpu": "[91, 80]"}}, nil)
	a.until("it is changed", 5*time.Second, func() bool {
		x := reads(f)
		return strings.Contains(x, "admission.cpu_high = 91") && strings.Contains(x, "# top") && strings.Contains(x, "admission.admit_spacing_s = 3")
	})
	time.Sleep(3 * time.Second)
	if x := n.snapshot(); x.Config != "" || x.Settings["pause_s"] != "3" {
		t.Errorf("it is %q %v\n%s", x.Config, x.Settings, reads(f))
	}
	odd := "admission = { cpu_high = 92, cpu_low = 80, budget = 3, admit_spacing_s = 3 }\n[panel]" + panel
	a.write(f, odd)
	a.until("it is read", 8*time.Second, func() bool { return n.snapshot().Settings["cpu"] == "[92,80]" })
	n.fine("PATCH", "/config", map[string]any{"settings": map[string]string{"pause_s": "4"}}, nil)
	b.until("it applies just the same", 5*time.Second, func() bool { return b.panel().snapshot().Settings["pause_s"] == "4" })
	if v := strings.TrimSpace(a.trun("config", "get", "admission.admit_spacing_s").out); v != "4" || reads(f) != odd {
		t.Errorf("in use %s\n%s", v, reads(f))
	}
	// What is changed on the other one holds here all the same, and on restarting what the file
	// said does not come back.
	m := b.panel()
	m.fine("PATCH", "/config", map[string]any{"settings": map[string]string{"pause_s": "5", "cpu": "[60,40]"}}, nil)
	a.until("it applies on both", 8*time.Second, func() bool { return n.snapshot().Settings["cpu"] == "[60,40]" })
	a.shutDown()
	a.trun("status")
	a.until("they see each other again", 20*time.Second, func() bool { return n.responds() && a.relaunched("b").State != "down" })
	time.Sleep(3 * time.Second)
	for _, x := range []panelSnapshot{n.snapshot(), m.snapshot()} {
		if x.Settings["cpu"] != "[60,40]" || x.Settings["pause_s"] != "5" || reads(f) != odd {
			t.Errorf("on restart: %v\n%s", x.Settings, reads(f))
		}
	}
	n.fine("PATCH", "/config", map[string]any{"settings": map[string]string{"cpu": "[92,80]"}}, nil) // what the file already says
	b.until("one can also go back to that", 5*time.Second, func() bool { return m.snapshot().Settings["cpu"] == "[92,80]" })
	a.write(f, strings.Replace(odd, "= 92", "= 93", 1))
	b.until("and what somebody changes there does arrive", 8*time.Second, func() bool { x := m.snapshot().Settings; return x["cpu"] == "[93,80]" && x["pause_s"] == "5" })
	os.Remove(f)
	a.until("it is said", 8*time.Second, func() bool { return n.snapshot().Config != "" })
	b.trun("config", "set", "admission.admit_spacing_s", "2").es(t, "a change on b", 0)
	a.until("it is removed", 8*time.Second, func() bool { return n.snapshot().Config == "" && n.snapshot().Settings["pause_s"] == "2" })
}

// CA-11: with a typo in config.toml, what is changed on another machine is not lost on
// correcting it, even if trun does not know what the file said before nor its group.json is
// left.
func TestPanelTypoAndNoMemory(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b", "z")
	c.linkTo("a", "b")
	a, b := c.eq["a"], c.eq["b"]
	n, m, f := a.panel(), b.panel(), filepath.Join(a.home, "config.toml")
	withTypo := func(missing string) {
		t.Helper()
		a.shutDown()
		if err := os.Remove(filepath.Join(a.home, missing)); err != nil {
			t.Fatal(err)
		}
		a.write(f, reads(f)+"\n[not this\n")
		a.trun("status")
		a.until("it says so", 15*time.Second, func() bool { return n.responds() && n.snapshot().Config != "" })
	}
	corrects := func() {
		t.Helper()
		a.write(f, strings.Replace(reads(f), "\n[not this\n", "", 1))
		a.until("it is fixed", 8*time.Second, func() bool { return n.snapshot().Config == "" })
		time.Sleep(2 * time.Second)
	}
	are := func(what string, xs ...panelSnapshot) {
		t.Helper()
		for _, x := range xs {
			if x.Settings["cpu"] != "[60,40]" || x.Settings["pause_s"] != "7" {
				t.Errorf("%s: %v", what, x.Settings)
			}
		}
	}
	a.until("what was read is noted down", 5*time.Second, func() bool { _, err := os.Stat(filepath.Join(a.home, "config.seen.json")); return err == nil })
	withTypo("config.seen.json")
	b.until("they are seen", 20*time.Second, func() bool { return b.relaunched("a").State != "down" })
	m.fine("PATCH", "/config", map[string]any{"settings": map[string]string{"cpu": "[60,40]", "pause_s": "7"}}, nil)
	a.until("it applies on a", 8*time.Second, func() bool { return n.snapshot().Settings["pause_s"] == "7" })
	corrects()
	are("what the file says is back", n.snapshot(), m.snapshot())

	withTypo("group.json")
	corrects()
	are("on losing the group", n.snapshot())
	b.shutDown()
	c.linkTo("a", "z") // one that has never changed anything: a's lead
	a.until("they arrive", 8*time.Second, func() bool { return c.eq["z"].panel().snapshot().Settings["pause_s"] == "7" })
	are("on linking", n.snapshot(), c.eq["z"].panel().snapshot())
}

// atOnce is what config.toml ends up saying.
func (b *bench) atOnce() string {
	return strings.Trim(strings.TrimSpace(b.trun("config", "get", "admission.concurrency").out), `"`)
}

// asBefore leaves a machine as an earlier version did, with that setting and nobody having changed
// it: in the group, in config.toml and in what it remembers of the others.
func (b *bench) asBefore(atOnce string) {
	b.t.Helper()
	b.shutDown()
	change := func(name string, does func(doc map[string]any)) {
		f, doc := filepath.Join(b.home, name), map[string]any{}
		if err := json.Unmarshal([]byte(reads(f)), &doc); err != nil {
			b.t.Fatal(err)
		}
		does(doc)
		s, _ := json.Marshal(doc)
		b.write(f, string(s))
	}
	change("group.json", func(x map[string]any) {
		x["doc"].(map[string]any)["settings"].(map[string]any)["at_once"] = map[string]any{"v": atOnce, "m": map[string]any{"n": 0}}
	})
	change("config.seen.json", func(x map[string]any) { x["at_once"] = atOnce })
	f := filepath.Join(b.home, "config.toml")
	b.write(f, strings.Replace(reads(f), "[admission]", "[admission]\nconcurrency = "+atOnce, 1))
	if f = filepath.Join(b.home, "machines.json"); reads(f) != "" {
		b.write(f, strings.ReplaceAll(reads(f), `"by_resource":true`, `"by_resource":false`))
	}
}

// CA-18 (0006): a group that never changed the setting moves to the new one when all of them
// understand it, says so, and "Back to one" is for good. One that did change it stays.
func TestPanelAtOnce(t *testing.T) {
	t.Parallel()
	for _, before := range []string{"repo", "2"} {
		c := freshHome(t, "a", "b")
		c.linkTo("a", "b")
		a, b := c.eq["a"], c.eq["b"]
		for _, e := range c.eq {
			e.asBefore(map[string]string{"repo": `"repo"`, "2": "2"}[before])
		}
		n := a.panel()
		notice := func(n *browser) bool {
			return slices.ContainsFunc(n.snapshot().Notices, func(x panelNotice) bool { return x.Kind == "at_once" })
		}
		if f := n.snapshot(); a.atOnce() != before || !slices.Equal(f.Behind, []string{"b"}) || notice(n) {
			t.Errorf("%s: without knowing about b: %s %+v", before, a.atOnce(), f.Behind)
		}
		var s string
		if code := n.asks("PATCH", "/config", map[string]any{"settings": map[string]string{"at_once": `"resource"`}}, &s); code == 204 || !strings.Contains(s, "b has to be updated first") {
			t.Errorf("%s: it can be chosen: %d %s", before, code, s)
		}
		n.fine("PATCH", "/config", map[string]any{"settings": map[string]string{"pause_s": "3"}}, nil) // the others reach both
		m := b.panel()
		a.until("the other settings reach both", 10*time.Second, func() bool { return m.snapshot().Settings["pause_s"] == "3" })
		if before == "2" {
			time.Sleep(2 * time.Second)
			if a.atOnce() != "2" || b.atOnce() != "2" || notice(n) {
				t.Errorf("one that was changed stays: %s and %s", a.atOnce(), b.atOnce())
			}
			n.fine("PATCH", "/config", map[string]any{"settings": map[string]string{"at_once": `"resource"`}}, nil)
			b.until("now it can be chosen", 5*time.Second, func() bool { return b.atOnce() == "resource" })
			if notice(n) {
				t.Error("a person chose it: there is nothing to say")
			}
			continue
		}
		a.until("it moves by itself, and says so", 10*time.Second, func() bool {
			return a.atOnce() == "resource" && b.atOnce() == "resource" && notice(n) && notice(m)
		})
		m.fine("PATCH", "/config", map[string]any{"settings": map[string]string{"at_once": `"repo"`}}, nil)
		a.until("back to one", 5*time.Second, func() bool { return a.atOnce() == "repo" && b.atOnce() == "repo" })
		a.shutDown()
		a.trun("status")
		time.Sleep(2 * time.Second)
		if a.atOnce() != "repo" || b.atOnce() != "repo" || notice(m) {
			t.Errorf("it holds: %s and %s", a.atOnce(), b.atOnce())
		}
	}
}

// Two machines that do not know the same of a third one, which is off, do not undo each other's
// change (0006, R-16).
func TestAtOnceWithThree(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b", "c")
	c.linkTo("a", "b")
	c.linkTo("a", "c")
	a, b := c.eq["a"], c.eq["b"]
	a.until("they all see each other", 10*time.Second, func() bool {
		return a.relaunched("b").State == "online" && a.relaunched("c").State == "online" && b.relaunched("c").State == "online"
	})
	c.eq["c"].shutDown()
	a.until("c is off", 10*time.Second, func() bool { return a.relaunched("c").State == "down" && b.relaunched("c").State == "down" })
	for _, e := range []*pc{a, b} {
		e.asBefore(`"repo"`)
	}
	f := filepath.Join(a.home, "machines.json") // a heard c with this version; b, before it
	a.write(f, strings.ReplaceAll(reads(f), `"by_resource":false`, `"by_resource":true`))
	a.trun("status")
	b.trun("status")
	a.until("it moves", 10*time.Second, func() bool { return a.atOnce() == "resource" && b.atOnce() == "resource" })
	turns := func() string {
		var g struct {
			Doc struct {
				Settings map[string]struct {
					M struct{ N int }
				}
			}
		}
		_ = json.Unmarshal([]byte(reads(filepath.Join(b.home, "group.json"))), &g)
		return fmt.Sprint(g.Doc.Settings["at_once"].M.N)
	}
	time.Sleep(3 * time.Second)
	if s := turns(); s != "1" || a.atOnce() != "resource" || b.atOnce() != "resource" {
		t.Errorf("changed %s times: %s and %s", s, a.atOnce(), b.atOnce())
	}
}

// Once it has gone back, it moves again only with all of them connected: what was known of one that is
// off is not enough (0006, R-16).
func TestAtOnceMovesAgain(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b")
	c.linkTo("a", "b")
	a, b := c.eq["a"], c.eq["b"]
	b.shutDown()
	a.until("b is off", 10*time.Second, func() bool { return a.relaunched("b").State == "down" })
	a.asBefore(`"repo"`)
	for f, change := range map[string][2]string{"group.json": {`"at_once":{"m":{"n":0}`, `"at_once":{"m":{"n":1}`}, "machines.json": {`"by_resource":false`, `"by_resource":true`}} {
		f = filepath.Join(a.home, f)
		if s := strings.ReplaceAll(reads(f), change[0], change[1]); s != reads(f) {
			a.write(f, s)
		} else {
			t.Fatalf("%s does not have %s:\n%s", f, change[0], s)
		}
	}
	a.trun("status")
	time.Sleep(3 * time.Second)
	if s := a.atOnce(); s != "repo" {
		t.Errorf("with b off: %s", s)
	}
	b.trun("status")
	a.until("with b connected it moves", 20*time.Second, func() bool { return a.atOnce() == "resource" && b.atOnce() == "resource" })
}

// Two machines change settings at once: none is lost, and even less if "already applied" was
// said.
func TestPanelSettingsAtOnce(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b")
	c.linkTo("a", "b")
	a, b := c.eq["a"], c.eq["b"]
	n, m := a.panel(), b.panel()
	for i := 1; i <= 15; i++ {
		cpu, pause := fmt.Sprintf("[%d,40]", 50+i), fmt.Sprint(i)
		doneCh := make(chan struct{})
		go func() {
			defer close(doneCh)
			a.trun("config", "set", "admission.admit_spacing_s", pause)
		}()
		time.Sleep(time.Duration(i*3) * time.Millisecond)
		m.fine("PATCH", "/config", map[string]any{"settings": map[string]string{"cpu": cpu}}, nil)
		<-doneCh
		a.until("both apply", 5*time.Second, func() bool {
			x, y := n.snapshot().Settings, m.snapshot().Settings
			return x["cpu"] == cpu && y["cpu"] == cpu && x["pause_s"] == pause && y["pause_s"] == pause
		})
	}
}

// R-3: a script that was running on another machine when trund stopped is recorded as the person
// was told, cut off, and not as cancelled.
func TestPanelCutOffOnStopping(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	n, m := a.panel(), c.eq["b"].panel()
	ya := filepath.Join(t.TempDir(), "now")
	a.write(filepath.Join(a.dir, "lento", "x.sh"), "touch "+ya+"; sleep 60\n") // not in the command: a path from outside does not leave
	x := a.en("lento", "--host", "b", "--cores", "1", "sh", "x.sh")
	if err := x.Start(); err != nil {
		t.Fatal(err)
	}
	a.until("it runs", 10*time.Second, func() bool { ts := n.snapshot().Jobs; return len(ts) == 1 && ts[0].State == "running" })
	a.until("it has started there", 10*time.Second, func() bool { _, err := os.Stat(ya); return err == nil }) // not started, it would be relaunched
	id, ka := n.snapshot().Jobs[0].ID, n.key("a")
	a.shutDown()
	_ = x.Wait()
	if code := x.ProcessState.ExitCode(); code != 76 {
		t.Errorf("it exits %d", code)
	}
	a.trun("status")
	a.until("it comes back", 15*time.Second, n.responds)
	a.until("b sees it", 15*time.Second, func() bool { return c.eq["b"].relaunched("a").State == "online" })
	for _, q := range []*browser{n, m} {
		a.until("it is recorded as cut off", 15*time.Second, func() bool { return q.job(ka, id).State == "cut_off" })
	}
	time.Sleep(6 * time.Second) // the ones left halfway have been closed by now
	if e := n.job(ka, id).State; e != "cut_off" {
		t.Errorf("it ends as %s", e)
	}
}

// R-3 and R-9: what is running when trund restarts goes on, also what was relaunched from the
// panel, and the other machines find out how it ended and nothing else.
func TestPanelRestart(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	b, q := c.eq["b"], t.TempDir()
	n, kb := a.panel(), ""
	kb = n.key("b")
	present := func(f string) string { return filepath.Join(q, f) }
	script := "[ -f " + present("slow") + " ] && while [ ! -f " + present("end") + " ]; do echo passes; echo passes >&2; echo x >> " + present("goes") + "; sleep 0.1; done; exit 3"
	b.launches("things", "--local", "sh", "-c", script).es(t, "one", 3)
	a.write(present("slow"), "")
	m := b.panel()
	var r struct{ ID int }
	m.fine("POST", "/jobs/"+kb+"/1/rerun", nil, &r)
	b.until("it runs", 10*time.Second, func() bool { return reads(present("goes")) != "" })
	b.shutDown()
	b.trun("status")
	b.until("taken back", 15*time.Second, func() bool { return len(b.state().Running) == 1 })
	time.Sleep(7 * time.Second) // longer than trund waits for the ones that do not come back
	before := len(reads(present("goes")))
	b.until("go", 5*time.Second, func() bool { return len(reads(present("goes"))) > before })
	if ts := n.finishedJobs(""); len(ts) != 1 {
		t.Errorf("a considers finished what goes on: %+v", ts)
	}
	a.write(present("end"), "")
	a.until("a knows how it ended", 10*time.Second, func() bool {
		return slices.ContainsFunc(n.finishedJobs(""), func(x panelJob) bool { return x.ID == r.ID && x.State == "failed" })
	})
	runs := func() bool { ts := m.snapshot().Jobs; return len(ts) == 1 && ts[0].State == "running" }
	// And the one that does not come back, because a power cut took it, is closed.
	os.Remove(present("end"))
	x := b.en("things", "--local", "sh", "-c", script)
	if err := x.Start(); err != nil {
		t.Fatal(err)
	}
	b.until("it runs again", 10*time.Second, runs)
	b.shutDown()
	x.Process.Kill()
	a.write(present("end"), "")
	_ = x.Wait()
	b.trun("status")
	a.until("it is considered cancelled", 20*time.Second, func() bool {
		return slices.ContainsFunc(n.finishedJobs(""), func(x panelJob) bool { return x.ID == r.ID+1 && x.State == "cancelled" })
	})
	// And the one that ends just while trund is not there is recorded as it ended.
	os.Remove(present("end"))
	x = b.en("things", "--local", "sh", "-c", script)
	if err := x.Start(); err != nil {
		t.Fatal(err)
	}
	b.until("it runs again", 10*time.Second, runs)
	b.shutDown()
	a.write(present("end"), "")
	_ = x.Wait()
	b.trun("status")
	a.until("its exit code is recorded", 20*time.Second, func() bool {
		return slices.ContainsFunc(n.finishedJobs(""), func(x panelJob) bool { return x.ID == r.ID+2 && x.State == "failed" })
	})
}

// R-22: whoever asks for a job's output just as trund comes back, before the job has registered
// again, goes on receiving it.
func TestPanelGoesOnAfterRestart(t *testing.T) {
	t.Parallel()
	a := freshHome(t, "a").eq["a"]
	n, end := a.panel(), filepath.Join(t.TempDir(), "fin")
	a.until("it has a name", 5*time.Second, func() bool { return n.snapshot().Peers[0].Name == "a" })
	k := n.key("a")
	x := a.en("things", "--local", "sh", "-c", "while [ ! -f "+end+" ]; do echo line; sleep 0.1; done; echo LAST")
	if err := x.Start(); err != nil {
		t.Fatal(err)
	}
	a.until("it runs", 10*time.Second, func() bool { return len(n.snapshot().Jobs) == 1 })
	a.shutDown()
	go a.trun("status")
	a.until("responde", 15*time.Second, n.responds)
	ch := n.sseEvents()
	var hello struct {
		Connection string `json:"connection"`
	}
	_ = json.Unmarshal([]byte(n.arrives(ch, "hello", 5*time.Second, func(s sseEvent) bool { return s.kind == "hello" }).datum), &hello)
	n.fine("POST", "/events/"+hello.Connection+"/follow", map[string]any{"n": "x", "peer": k, "id": 1, "since": 0}, nil)
	limit, ends := time.After(8*time.Second), false
	for !ends {
		select {
		case s := <-ch:
			if s.kind == "job.output" && strings.Contains(s.datum, `"ends":true`) {
				t.Fatal("it says it has ended, and it goes on")
			}
		case <-limit:
			ends = true
		}
	}
	a.write(end, "")
	_ = x.Wait()
	n.arrives(ch, "the end", 10*time.Second, func(s sseEvent) bool { return s.kind == "job.output" && strings.Contains(s.datum, `"ends":true`) })
}
