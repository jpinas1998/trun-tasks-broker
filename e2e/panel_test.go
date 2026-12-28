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
	bin, f := filepath.Join(e.ts, "bin"), filepath.Join(e.ts, "abierto")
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
		Lockkey string `json:"llave"`
	}
	if !ok || n.asks("POST", "/session", map[string]string{"codigo": code}, &r) != 200 || r.Lockkey == "" {
		e.t.Fatalf("no se puede entrar en %s", root)
	}
	n.token = r.Lockkey
	return n
}

// asks makes a request to the API and leaves the answer in v.
func (n *browser) asks(method, path string, body, v any) int {
	n.t.Helper()
	r := n.petition(method, "/api"+path, body)
	r.Header.Set("X-Trun-Sesion", n.token)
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
	Yo, Config string
	Mode       string         `json:"modo"`
	Paused     bool           `json:"pausada"`
	Peers      []panelPeer    `json:"equipos"`
	Jobs       []panelJob     `json:"trabajos"`
	Colours    map[string]int `json:"colores"`
	Notices    []struct {
		ID       string
		Kind     string `json:"tipo"`
		TextLine string `json:"texto"`
	} `json:"avisos"`
	Settings map[string]string `json:"ajustes"`
}

type panelPeer struct {
	Key         string `json:"clave"`
	Name        string `json:"nombre"`
	State       string `json:"estado"`
	Use         bool   `json:"usar"`
	HeldBack    bool   `json:"frenada"`
	Budget      int    `json:"presupuesto"`
	Logical     int    `json:"nucleos_logicos"`
	CPU         float64
	RunningJobs []struct {
		ID      int
		Cores   int    `json:"nucleos"`
		Project string `json:"proyecto"`
		Origin  string `json:"origen"`
	} `json:"corren"`
	Claude struct {
		Folders    int `json:"carpetas"`
		WithNotice int `json:"con"`
	}
	Cleanup *struct {
		Uses    [2]int  `json:"usa"`
		Asks    *[2]int `json:"pide"`
		Outputs int     `json:"salidas"`
	} `json:"limpieza"`
}

type panelJob struct {
	De         string
	State      string `json:"estado"`
	Repo       string
	Runner     string
	Peer       string `json:"equipo"`
	Project    string `json:"proyecto"`
	Reason     string `json:"motivo"`
	ID         int
	Bad        bool   `json:"mal"`
	Machine    string `json:"maquina"`
	Key        string `json:"maquina_clave"`
	Cancelled  string `json:"cancelado_desde"`
	Exit       *int   `json:"exit_code"`
	NoOutput   string `json:"sin_salida"`
	NoRelaunch string `json:"sin_relanzar"`
	Repeatable bool   `json:"repetible"`
	Tests      *struct {
		Passed   int `json:"aprobados"`
		Failed   int `json:"fallidos"`
		Failures []struct {
			File string `json:"fichero"`
			Test string
			Msg  string `json:"mensaje"`
			Line int    `json:"linea"`
		} `json:"fallos"`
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
	n.t.Fatalf("no está %s", name)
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
	r.Header.Set("X-Trun-Sesion", n.token)
	x, err := http.DefaultClient.Do(r)
	if err != nil || x.StatusCode != 200 {
		n.t.Fatalf("eventos: %v %v", x, err)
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
				n.t.Fatalf("%s: se cortó", what)
			}
			if f(s) {
				return s
			}
		case <-end:
			n.t.Fatalf("%s: no llegó en %s", what, max)
		}
	}
}

// job reads one, with everything known about it.
func (n *browser) job(de string, id int) (t panelJob) {
	n.t.Helper()
	n.fine("GET", fmt.Sprintf("/jobs/%s/%d", de, id), nil, &t)
	return t
}

func (n *browser) finishedJobs(q string) (ts []panelJob) {
	n.t.Helper()
	var r struct {
		Jobs []panelJob `json:"trabajos"`
	}
	n.fine("GET", "/jobs?state=finished"+q, nil, &r)
	return r.Jobs
}

// CA-2: without a session there is nothing; with the token, what belongs to a person gives 403;
// the code is good once; and another page, another name or another machine do not get in.
func TestPanelEntrar(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a")
	a := c.eq["a"]
	if r := a.trun("panel"); r.code != 2 || strings.Contains(r.out+r.err, "#c=") {
		t.Errorf("sin un terminal: %+v", r)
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
	con := map[string]string{"X-Trun-Token": token}
	key := func() string {
		_, s := asks("GET", "/api/status", con, nil)
		var f panelSnapshot
		json.Unmarshal([]byte(s), &f)
		return f.Yo
	}()
	if key == "" {
		t.Fatal("con el token se puede mirar")
	}
	for _, r := range [][2]string{{"GET", "/api/status"}, {"GET", "/api/machines"}, {"GET", "/api/jobs"}, {"GET", "/api/jobs/" + key + "/1"}, {"GET", "/api/jobs/" + key + "/1/log"},
		{"GET", "/api/events"}, {"GET", "/api/stats"}, {"GET", "/api/timeline"}, {"GET", "/api/link"}, {"GET", "/api/install"}, {"GET", "/api/session"}, {"GET", "/api/agents"},
		{"POST", "/api/queue/pause"}, {"PATCH", "/api/config"}, {"PUT", "/api/order"}, {"POST", "/api/link/start"}, {"GET", "/api/no/existe"}} {
		for _, head := range []map[string]string{nil, {"X-Trun-Token": "no"}, {"X-Trun-Sesion": token}, {"X-Trun-Token": ""}} {
			if code, s := asks(r[0], r[1], head, nil); code != 401 || strings.Contains(s, key) {
				t.Errorf("%v con %v: %d %s", r, head, code, s)
			}
		}
	}
	// R-21: with the token, nothing that belongs to a person.
	for _, r := range []struct {
		method, path string
		body         any
	}{{"POST", "/api/link/start", map[string]any{"ids": []string{"x"}}}, {"POST", "/api/link/answer", map[string]any{"id": "x", "si": true}}, {"POST", "/api/link/undo", map[string]any{"id": "x"}},
		{"POST", "/api/link/cancel", nil}, {"POST", "/api/machines/" + key + "/unlink", nil}, {"POST", "/api/machines/" + key + "/update", nil}, {"POST", "/api/hook", map[string]any{"si": true}},
		{"POST", "/api/machines/" + key + "/hook", map[string]any{"si": true}}, {"POST", "/api/cleanup", map[string]any{"si": true}}, {"POST", "/api/notices/x/close", nil},
		{"PATCH", "/api/config", map[string]any{"ajustes": map[string]string{"dias_salidas": "1"}, "dias": []int{1, 30}}}} {
		if code, s := asks(r.method, r.path, con, r.body); code != 403 || !strings.Contains(s, "persona") {
			t.Errorf("%s con el token: %d %s", r.path, code, s)
		}
	}
	// The code: once, and nothing with a made-up one.
	enters := func(c string) (int, string) { return asks("POST", "/api/session", nil, map[string]string{"codigo": c}) }
	if code, _ := enters("NOVALE"); code != 401 {
		t.Errorf("con un código inventado: %d", code)
	}
	code, s := enters(invite)
	var x struct {
		Lockkey string `json:"llave"`
	}
	json.Unmarshal([]byte(s), &x)
	if code != 200 || x.Lockkey == "" {
		t.Fatalf("no entra: %d %s", code, s)
	}
	if code, _ := enters(invite); code != 401 {
		t.Errorf("el código vale dos veces: %d", code)
	}
	mine := map[string]string{"X-Trun-Sesion": x.Lockkey}
	if code, _ := asks("GET", "/api/status", mine, nil); code != 200 {
		t.Errorf("con la sesión: %d", code)
	}
	if b := reads(filepath.Join(a.home, "sesiones.json")); strings.Contains(b, x.Lockkey) || b == "" {
		t.Error("la llave está en el disco")
	}
	// Another page of the same browser, and another name that leads to this machine.
	for _, head := range []map[string]string{{"Origin": "http://127.0.0.1:9"}, {"Origin": "https://malo.example"}, {"Origin": "null"}, {"Host": "malo.example"}, {"Host": "malo.example:" + root[strings.LastIndex(root, ":")+1:]}} {
		head["X-Trun-Sesion"] = x.Lockkey
		if code, _ := asks("GET", "/api/status", head, nil); code != 403 {
			t.Errorf("con %v: %d", head, code)
		}
	}
	r := n.petition("GET", "/", nil)
	p, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	p.Body.Close()
	if q := p.Header.Get("Content-Security-Policy"); !strings.Contains(q, "default-src 'none'") || strings.Contains(q, "unsafe") || p.Header.Get("Access-Control-Allow-Origin") != "" || p.Header.Get("Set-Cookie") != "" {
		t.Errorf("cabeceras: %v", p.Header)
	}
	// From another machine of the network there is no connection.
	port := root[strings.LastIndex(root, ":")+1:]
	ds, _ := net.InterfaceAddrs()
	for _, d := range ds {
		if ip, ok := d.(*net.IPNet); ok && !ip.IP.IsLoopback() && !ip.IP.IsLinkLocalUnicast() {
			if c, err := net.DialTimeout("tcp", net.JoinHostPort(ip.IP.String(), port), time.Second); err == nil {
				c.Close()
				t.Errorf("se llega al panel por %s", ip.IP)
			}
		}
	}
	if code, _ := asks("DELETE", "/api/session", mine, nil); code != 204 {
		t.Errorf("cerrar la sesión: %d", code)
	}
	if code, _ := asks("GET", "/api/status", mine, nil); code != 401 {
		t.Errorf("la sesión cerrada vale: %d", code)
	}
}

// CA-1, CA-5 and CA-18: what happens on another machine is seen in less than a second, and
// cancelling one does not touch the one with its same number on another machine.
func TestPanelEnVivo(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	b, q := c.eq["b"], t.TempDir()
	n := a.panel()
	var chs []<-chan sseEvent
	for range 8 { // eight tabs
		chs = append(chs, n.sseEvents())
	}
	x := b.en("cosas", "--local", "--cores", "1", "sh", "-c", "echo $$ > "+q+"/uno; sleep 60")
	x.Start()
	defer x.Process.Kill()
	state := func(what func(panelSnapshot) bool) func(sseEvent) bool {
		return func(s sseEvent) bool {
			var f panelSnapshot
			return s.kind == "estado" && json.Unmarshal([]byte(s.datum), &f) == nil && what(f)
		}
	}
	runs := func(de string) func(panelSnapshot) bool {
		return func(f panelSnapshot) bool {
			return slices.ContainsFunc(f.Jobs, func(t panelJob) bool { return t.De == de && t.State == "ejecutando" })
		}
	}
	kb, ka := n.key("b"), n.key("a")
	pid := pidOfPath(b.bench, filepath.Join(q, "uno"))
	t0 := time.Now() // it is already running: how long it takes to be seen from here
	for i, ch := range chs {
		if s := n.arrives(ch, fmt.Sprintf("la pestaña %d lo ve", i), 5*time.Second, state(runs(kb))); s.t.Sub(t0) > time.Second {
			t.Errorf("tarda %s en verse", s.t.Sub(t0))
		}
	}
	y := a.en("cosas", "--local", "--cores", "1", "sh", "-c", "echo $$ > "+q+"/dos; sleep 60")
	y.Start()
	defer y.Process.Kill()
	other := pidOfPath(a.bench, filepath.Join(q, "dos"))
	n.arrives(chs[0], "el de aquí", 3*time.Second, state(runs(ka)))
	f := n.snapshot()
	if len(f.Jobs) != 2 || f.Jobs[0].ID != 1 || f.Jobs[1].ID != 1 {
		t.Fatalf("los dos son el 1: %+v", f.Jobs)
	}
	t0 = time.Now()
	n.fine("POST", "/jobs/"+kb+"/1/cancel", nil, nil)
	x.Wait()
	if d := time.Since(t0); x.ProcessState.ExitCode() != 143 || d > 12*time.Second {
		t.Errorf("quien lo lanzó recibe %d a los %s", x.ProcessState.ExitCode(), d)
	}
	end := time.Now()
	s := n.arrives(chs[7], "acaba en la última", 5*time.Second, state(func(f panelSnapshot) bool { return len(f.Jobs) == 1 && f.Jobs[0].De == ka }))
	if s.t.Sub(end) > time.Second {
		t.Errorf("tarda %s en verse que acabó", s.t.Sub(end))
	}
	if alive(pid) || !alive(other) {
		t.Errorf("el cancelado sigue: %v; el otro, vivo: %v", alive(pid), alive(other))
	}
	if z := n.job(kb, 1); z.State != "cancelado" || z.Cancelled != "a" {
		t.Errorf("%+v", z)
	}
	n.fine("POST", "/jobs/"+ka+"/1/cancel", nil, nil)
	y.Wait()
	// Launched on one and done on another, it counts once.
	a.project("p", map[string]string{"pytest.sh": passes})
	a.launches("p", "--host", "b", "pytest").es(t, "en b", 0)
	var cs struct {
		Today struct {
			Jobs  int `json:"trabajos"`
			Peers []struct {
				Key string `json:"clave"`
				N   int
			} `json:"equipos"`
		} `json:"hoy"`
	}
	for _, e := range []*pc{a, b} {
		p := n
		if e == b {
			p = b.panel()
		}
		e.until("las cuentas de "+e.name, 5*time.Second, func() bool { p.fine("GET", "/stats", nil, &cs); return cs.Today.Jobs >= 3 })
		if cs.Today.Jobs != 3 || cs.Today.Peers[0].Key != kb || cs.Today.Peers[0].N != 2 {
			t.Errorf("en %s: %+v", e.name, cs)
		}
	}
}

func pidOfPath(b *bench, f string) (pid int) {
	b.until("arranque de "+f, 10*time.Second, func() bool { pid, _ = strconv.Atoi(strings.TrimSpace(reads(f))); return pid > 0 })
	return pid
}

// CA-6 and CA-7: the pause and the order hold on all of them, and are still there after
// restarting one.
func TestPanelPausaYOrden(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b", "c")
	b := c.eq["b"]
	n := a.panel()
	q := t.TempDir()
	x := b.en("cosas", "--local", "--cores", "1", "sh", "-c", "echo $$ > "+q+"/uno; sleep 3; echo fin")
	var leavesTo strings.Builder
	x.Stdout = &leavesTo
	x.Start()
	pidOfPath(b.bench, filepath.Join(q, "uno"))
	n.fine("POST", "/queue/pause", nil, nil)
	for _, e := range c.eq {
		e.until("pausa en "+e.name, 3*time.Second, func() bool { return strings.Contains(strings.ToLower(e.trun("status").out), "pausa") })
	}
	b.shutDownAndWait(x)
	if !strings.Contains(leavesTo.String(), "fin") {
		t.Errorf("el que estaba no terminó: %s", leavesTo.String())
	}
	if s := b.trun("status").out; !strings.Contains(strings.ToLower(s), "pausa") {
		t.Errorf("tras reiniciar b:\n%s", s)
	}
	for _, e := range c.eq {
		e.launches("cosas", "--max-wait", "1", "sh", "-c", "echo $EQUIPO > "+q+"/entra").es(t, "en pausa, en "+e.name, 75)
	}
	if reads(filepath.Join(q, "entra")) != "" {
		t.Error("ha entrado uno en pausa")
	}
	n.fine("POST", "/queue/resume", nil, nil)
	// The order: c first, whoever launches it.
	ks := []string{n.key("c"), n.key("a"), n.key("b")}
	n.fine("PUT", "/order", map[string]any{"equipos": ks, "modo": "orden"}, nil)
	for _, e := range c.eq {
		e.until("el orden en "+e.name, 5*time.Second, func() bool { return e.ve() == "c a b" })
		e.until("todos conectados con "+e.name, 15*time.Second, func() bool { return !strings.Contains(e.trun("status").out, "no recibe") })
	}
	for _, e := range []*pc{a, b} {
		e.until("nada en marcha, visto desde "+e.name, 5*time.Second, func() bool {
			return !slices.ContainsFunc(e.state().Machines, func(m struct {
				InUse int `json:"nucleos_en_uso"`
			}) bool {
				return m.InUse > 0
			})
		})
		e.project("p", map[string]string{"pytest.sh": "echo corre en $EQUIPO; " + passes})
		e.launches("p", "pytest").es(t, "desde "+e.name, 0, "corre en c")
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
func TestPanelResultado(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	for _, e := range c.eq {
		e.program("flutter", `exec sh ./flutter.sh`)
	}
	n := a.panel()
	ka := n.key("a")
	fails := "echo '=== FAILURES ==='\necho '___ test_uno ___'\necho 'tests/test_a.py:12: in test_uno'\necho 'E   assert 402 == 200'\necho '___ test_dos ___'\necho 'tests/test_b.py:7: in test_dos'\necho \"E   KeyError: 'x'\"\n" +
		"echo '=== short test summary info ==='\necho 'FAILED tests/test_a.py::test_uno - assert 402 == 200'\necho \"FAILED tests/test_b.py::test_dos - KeyError: 'x'\"\necho '2 failed, 5 passed, 1 skipped in 1.00s'\nexit 1\n"
	a.project("p", map[string]string{"pytest.sh": "i=0; while [ $i -lt 6000 ]; do echo linea $i; i=$((i+1)); done\n" + fails, "flutter.sh": "echo compilando; echo se rompe aquí >&2; exit 65\n"})
	r := a.launches("p", "pytest")
	r.es(t, "falla", 1)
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
		TextLine string `json:"texto"`
		Lines    int    `json:"lineas"`
		Total    int
	}
	n.fine("GET", "/jobs/"+ka+"/1/log", nil, &s)
	if ls := strings.Count(s.TextLine, "\n") + 1; ls != 5000 || s.Lines < 6000 || !strings.HasSuffix(strings.TrimSpace(s.TextLine), "in 1.00s") {
		t.Errorf("enseña %d de %d líneas", ls, s.Lines)
	}
	var h struct {
		Total int
		Lines []struct {
			Line     int    `json:"linea"`
			TextLine string `json:"texto"`
		} `json:"lineas"`
	}
	n.fine("GET", "/jobs/"+ka+"/1/log?q="+url.QueryEscape("LINEA 17"), nil, &h) // it is before what is shown
	if h.Total != 111 || h.Lines[0].TextLine != "linea 17" || h.Lines[0].Line != 18 {
		t.Errorf("busca: %+v", h.Total)
	}
	var d struct {
		Path string `json:"ruta"`
	}
	n.fine("POST", "/jobs/"+ka+"/1/download", nil, &d)
	var everything string
	if code := n.sends(n.petition("GET", d.Path, nil), &everything); code != 200 || everything != r.out {
		t.Errorf("la descarga: %d, %d de %d bytes", code, len(everything), len(r.out))
	}
	if code := n.sends(n.petition("GET", d.Path, nil), &everything); code != 410 {
		t.Errorf("la dirección de la descarga vale dos veces: %d", code)
	}
	a.launches("p", "flutter", "test").es(t, "flutter", 65)
	x = n.job(ka, 2)
	n.fine("GET", "/jobs/"+ka+"/2/log", nil, &s)
	if x.Exit == nil || *x.Exit != 65 || x.State != "fallido" || !strings.Contains(s.TextLine, "se rompe aquí") {
		t.Errorf("%+v %q", x, s.TextLine)
	}
	if ts := n.finishedJobs(""); len(ts) != 2 || !ts[0].Bad || ts[0].ID != 2 {
		t.Errorf("%+v", ts)
	}
}

// CA-9: relaunching, and when it cannot be done.
func TestPanelRelanzar(t *testing.T) {
	t.Parallel()
	_, a := sharing(t, "a", "b")
	n := a.panel()
	ka := n.key("a")
	a.project("p", map[string]string{"pytest.sh": passes})
	a.launches("p", "--cores", "1", "pytest", "-q").es(t, "p", 0)
	var r struct {
		Peer string `json:"equipo"`
		ID   int
	}
	n.fine("POST", "/jobs/"+ka+"/1/rerun", nil, &r)
	a.until("termina el relanzado", 15*time.Second, func() bool { return n.job(ka, r.ID).State == "ok" })
	if x := n.job(ka, 1); !x.Repeatable || x.NoRelaunch != "" {
		t.Errorf("un test se repite sin preguntar: %+v", x)
	}
	a.launches("cosas", "sh", "-c", "exit 0").es(t, "script", 0)
	if x := n.job(ka, 3); x.Repeatable || x.NoRelaunch != "" {
		t.Errorf("un script pide otro clic: %+v", x)
	}
	no := func(id int, part string) {
		t.Helper()
		x := n.job(ka, id)
		var s string
		if code := n.asks("POST", fmt.Sprintf("/jobs/%s/%d/rerun", ka, id), nil, &s); code < 400 || !strings.Contains(strings.ToLower(x.NoRelaunch), part) {
			t.Errorf("se puede relanzar el %d (%d): %q %s", id, code, x.NoRelaunch, s)
		}
	}
	a.launches("cosas", "sh", "-c", "true", "MI_TOKEN=hunter2secreto").es(t, "secreto", 0)
	no(4, "secreto")
	a.launches("fuera", "--local", "true").es(t, "carpeta", 0)
	os.RemoveAll(filepath.Join(a.dir, "fuera"))
	no(5, "carpeta")
}

// CA-10 and CA-19: linking from the panel leaves the same as `trun link`; the notice of the one
// that receives it is closed and does not come back.
func TestPanelVincular(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b", "c")
	a, b := c.eq["a"], c.eq["b"]
	n, m := a.panel(), b.panel()
	c.eq["c"].trun("status")
	var v struct {
		Peers []struct {
			ID    string
			Name  string
			State string `json:"estado"`
		} `json:"equipos"`
		Missing string `json:"falta"`
	}
	var ids []string
	a.until("salen los dos", 15*time.Second, func() bool {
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
		Stay []string `json:"quedan"`
	}
	n.fine("POST", "/link/preview", map[string]any{"ids": ids}, &p)
	ch := n.sseEvents()
	n.fine("POST", "/link/start", map[string]any{"ids": ids}, nil)
	if code := n.asks("POST", "/link/start", map[string]any{"ids": ids}, nil); code < 400 {
		t.Errorf("dos a la vez: %d", code)
	}
	for _, x := range []*browser{m, c.eq["c"].panel()} {
		a.until("la petición", 15*time.Second, func() bool {
			for _, y := range x.snapshot().Notices {
				if y.Kind == "solicitud" {
					x.fine("POST", "/link/answer", map[string]any{"id": y.ID, "si": true}, nil)
					return true
				}
			}
			return false
		})
	}
	n.arrives(ch, "termina", 30*time.Second, func(s sseEvent) bool {
		var x struct {
			Va    bool
			Steps []struct {
				Phase string `json:"fase"`
			} `json:"pasos"`
		}
		json.Unmarshal([]byte(s.datum), &x)
		return s.kind == "link.update" && !x.Va && len(x.Steps) == 2 && x.Steps[0].Phase == "hecho" && x.Steps[1].Phase == "hecho"
	})
	for _, e := range c.eq {
		e.until("se ven todos desde "+e.name, 10*time.Second, func() bool { return len(e.machines()) == 3 && !strings.Contains(e.trun("status").out, "sin conexión") })
	}
	// Two notices: the linked one and one more. Once the first is closed, the second comes up.
	os.WriteFile(filepath.Join(b.home, "config.toml"), []byte("[admision\n"), 0o600)
	var before []struct {
		ID       string
		Kind     string `json:"tipo"`
		TextLine string `json:"texto"`
	}
	b.until("dos avisos", 8*time.Second, func() bool { before = m.snapshot().Notices; return len(before) >= 2 })
	if before[0].Kind != "vinculado" {
		t.Errorf("%+v", before)
	}
	m.fine("POST", "/notices/"+url.PathEscape(before[0].ID)+"/close", nil, nil)
	for range 2 {
		// Without counting them: there may be a passing one behind, like the one about going
		// over Tailscale.
		if y := m.snapshot().Notices; len(y) == 0 || y[0].ID != before[1].ID {
			t.Errorf("tras cerrarlo: %+v; antes: %+v", y, before)
		}
		b.shutDown() // it does not come back on restarting either
		b.trun("status")
		b.until("vuelve el panel", 10*time.Second, func() bool { return m.responds() })
	}
}

func (n *browser) responds() bool {
	r := n.petition("GET", "/api/status", nil)
	r.Header.Set("X-Trun-Sesion", n.token)
	x, err := http.DefaultClient.Do(r)
	if err != nil {
		return false
	}
	x.Body.Close()
	return x.StatusCode == 200
}

// CA-13: the session is still good when trund comes back.
func TestPanelVuelve(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a")
	a := c.eq["a"]
	n := a.panel()
	ch := n.sseEvents()
	n.arrives(ch, "conecta", 5*time.Second, func(s sseEvent) bool { return s.kind == "estado" })
	a.shutDown()
	for shuts := time.After(5 * time.Second); ; {
		select {
		case _, ok := <-ch:
			if ok {
				continue
			}
		case <-shuts:
			t.Fatal("la conexión no se corta")
		}
		break
	}
	a.trun("status")
	a.until("la sesión vale", 10*time.Second, n.responds)
}

// CA-11 and CA-23: settings hold on all of them at once; an impossible one is not stored; and
// nothing is deleted for keeping fewer days until a person confirms it.
func TestPanelAjustes(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b")
	a, b := c.eq["a"], c.eq["b"]
	for i, e := range []*pc{a, b, b} { // outputs from 90 days ago, and from 5 days ago
		e.trun("sh", "-c", "echo hola").es(t, "un trabajo", 0)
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
	b.trun("config", "set", "limpieza.log_ttl_days", "120").es(t, "b guarda más", 0)
	a5, b5, b90 := oldOne(a, 1, 5), oldOne(b, 1, 5), oldOne(b, 2, 90)
	c.linkTo("a", "b")
	n, m := a.panel(), b.panel()
	kb := n.key("b")
	cleanup := func(p *browser, k string) *struct {
		Uses    [2]int  `json:"usa"`
		Asks    *[2]int `json:"pide"`
		Outputs int     `json:"salidas"`
	} {
		for _, e := range p.snapshot().Peers {
			if e.Key == k {
				return e.Cleanup
			}
		}
		return nil
	}
	b.until("b espera a que se confirme", 8*time.Second, func() bool {
		l := cleanup(m, kb)
		return l != nil && l.Asks != nil && l.Asks[0] == 7 && l.Uses[0] == 120 && l.Outputs == 1
	})
	restarts := func() {
		b.shutDown()
		b.trun("status")
		b.until("vuelve", 10*time.Second, m.responds)
		time.Sleep(300 * time.Millisecond)
	}
	restarts()
	if !this(b90) {
		t.Fatal("al vincularse se borró lo de 90 días")
	}
	adjusts := func(p *browser, kv ...string) (int, string) {
		x := map[string]string{}
		for i := 0; i < len(kv); i += 2 {
			x[kv[i]] = kv[i+1]
		}
		var s string
		return p.asks("PATCH", "/config", map[string]any{"ajustes": x}, &s), s
	}
	// Typing 14 does not go through 1: the panel only sends the whole value, and raising asks
	// nothing.
	if code, s := adjusts(n, "dias_salidas", "14"); code != 204 {
		t.Errorf("14: %d %s", code, s)
	}
	// Lowering to 3 without confirming stays pending; with the second click, it is deleted.
	var x struct {
		Outputs int  `json:"salidas"`
		Peers   int  `json:"equipos"`
		Removal bool `json:"baja"`
	}
	n.fine("GET", "/cleanup?salidas=3&copias=30", nil, &x)
	if x.Outputs != 3 || x.Peers != 2 || !x.Removal {
		t.Errorf("se borrarían %+v", x)
	}
	r := a.agent(".", "config", "set", "limpieza.log_ttl_days", "3")
	r.es(t, "un agente lo baja", 0)
	time.Sleep(time.Second)
	restarts()
	if !this(a5) || !this(b5) || !this(b90) {
		t.Fatalf("se borró sin confirmar: %v %v %v", this(a5), this(b5), this(b90))
	}
	var s string
	if code := n.asks("POST", "/cleanup", map[string]any{"si": true, "dias": []int{5, 30}}, &s); code == 204 || !strings.Contains(s, "han cambiado") {
		t.Errorf("confirma otros días de los que se piden: %d %s", code, s)
	}
	n.fine("POST", "/cleanup", map[string]any{"si": true, "dias": []int{3, 30}}, nil)
	a.until("ahora sí", 10*time.Second, func() bool { return !this(a5) && !this(b5) && !this(b90) })

	// Imposibles.
	for _, kv := range [][]string{{"cpu", "[20, 50]"}, {"cpu", "[150, 70]"}, {"pausa_s", "-1"}, {"dias_salidas", "0"}, {"dias_salidas", "400"}, {"noexiste", "1"}} {
		if code, s := adjusts(n, kv...); code != 400 || s == "" {
			t.Errorf("%v: %d %s", kv, code, s)
		}
	}
	value := func(e *pc, k string) string { return strings.TrimSpace(e.trun("config", "get", k).out) }
	en := func(what, k, v string) {
		t.Helper()
		for _, e := range c.eq {
			e.until(what+" en "+e.name, 8*time.Second, func() bool { return value(e, k) == v })
		}
	}
	// Both limits at once, from the panel; from `config set`; and by hand.
	if code, s := adjusts(n, "cpu", "[60, 40]"); code != 204 {
		t.Fatalf("cpu: %d %s", code, s)
	}
	en("cpu desde el panel", "admision.cpu_high", "60")
	en("cpu desde el panel", "admision.cpu_low", "40")
	b.trun("config", "set", "admision.cpu_high", "90").es(t, "config set", 0)
	en("config set", "admision.cpu_high", "90")
	path := filepath.Join(a.home, "config.toml")
	good := reads(path)
	os.WriteFile(path, []byte(strings.Replace(good, "cpu_high = 90", "cpu_high = 95", 1)), 0o600)
	en("a mano", "admision.cpu_high", "95")
	good = reads(path)
	// Empty, broken or deleted: nobody changes anything, and there is a notice.
	for _, bad := range []string{"", "[admision]\ncpu_high = = 3\n", "-"} {
		if bad == "-" {
			os.Remove(path)
		} else {
			os.WriteFile(path, []byte(bad), 0o600)
		}
		a.until("se avisa", 8*time.Second, func() bool { return n.snapshot().Config != "" })
		if s := n.snapshot().Config; strings.Contains(bad, "=") && !strings.Contains(s, "línea 2") {
			t.Errorf("no dice dónde: %q", s)
		}
		a.shutDown()
		a.trun("status")
		a.until("vuelve", 10*time.Second, n.responds)
		if v := value(b, "admision.cpu_high"); v != "95" || n.snapshot().Settings["cpu"] != "[95,40]" && n.snapshot().Settings["cpu"] != "[95, 40]" {
			t.Errorf("con %q: b tiene %s y a %s", bad, v, n.snapshot().Settings["cpu"])
		}
		os.WriteFile(path, []byte(good), 0o600)
		a.until("se arregla", 8*time.Second, func() bool { return n.snapshot().Config == "" })
	}
}

// CA-23: what a person confirmed holds for that lowering, and not for a later one.
func TestPanelConfirmacionVieja(t *testing.T) {
	adjusts := func(n *browser, confirms bool, days string) {
		n.t.Helper()
		x := map[string]any{"ajustes": map[string]string{"dias_salidas": days}}
		if v, _ := strconv.Atoi(days); confirms {
			x["dias"] = []int{v, 0}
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
		e.until(days+" en "+e.name, 8*time.Second, func() bool { return strings.TrimSpace(e.trun("config", "get", "limpieza.log_ttl_days").out) == days })
	}
	waits := func(n *browser, k string, days int) func() bool {
		return func() bool {
			return slices.ContainsFunc(n.snapshot().Peers, func(m panelPeer) bool {
				return m.Key == k && m.Cleanup != nil && m.Cleanup.Asks != nil && m.Cleanup.Asks[0] == days
			})
		}
	}
	t.Run("al vincular", func(t *testing.T) {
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
		a.agent(".", "config", "set", "limpieza.log_ttl_days", "7").es(t, "agente", 0)
		a.until("queda pendiente", 8*time.Second, waits(n, kb, 7))
		c.linkTo("a", "c")
		time.Sleep(3 * time.Second)
		if !ea() || !eb() {
			t.Errorf("borradas sin confirmar: a %v, b %v", !ea(), !eb())
		}
	})
	t.Run("los mismos días", func(t *testing.T) {
		t.Parallel()
		a := freshHome(t, "a").eq["a"]
		a.trun("true")
		n := a.panel()
		adjusts(n, true, "3")
		adjusts(n, false, "90")
		keeps(a, "90")
		time.Sleep(time.Second)
		ea := oldOne(t, a)
		a.agent(".", "config", "set", "limpieza.log_ttl_days", "3").es(t, "agente", 0)
		a.until("queda pendiente", 8*time.Second, waits(n, n.key("a"), 3))
		// Whoever confirms another setting does not confirm this one, which they have not seen.
		var s string
		if code := n.asks("PATCH", "/config", map[string]any{"ajustes": map[string]string{"dias_copias": "20"}, "dias": []int{90, 20}}, &s); code == 204 || !strings.Contains(s, "han cambiado") {
			t.Errorf("confirma lo que no se ha visto: %d %s", code, s)
		}
		if x := n.snapshot().Settings["dias_copias"]; x != "30" {
			t.Errorf("dice que no, y guarda %s", x)
		}
		n.fine("PATCH", "/config", map[string]any{"ajustes": map[string]string{"dias_copias": "20"}, "dias": []int{0, 20}}, nil)
		a.until("solo el que ha visto", 5*time.Second, func() bool { return n.snapshot().Peers[0].Cleanup.Uses == [2]int{90, 20} })
		time.Sleep(2 * time.Second)
		if !ea() {
			t.Error("borrada sin confirmar")
		}
		adjusts(n, true, "3")
		a.until("confirmado", 5*time.Second, func() bool { l := n.snapshot().Peers[0].Cleanup; return l.Uses[0] == 3 && l.Asks == nil })
	})
	// It is confirmed on b, offline, while a brings c into the group, which keeps more.
	t.Run("entra otro", func(t *testing.T) {
		t.Parallel()
		c := freshHome(t, "a", "b", "c")
		c.linkTo("a", "b")
		a, b, z := c.eq["a"], c.eq["b"], c.eq["c"]
		z.trun("config", "set", "limpieza.log_ttl_days", "90").es(t, "c", 0)
		z.trun("true")
		time.Sleep(time.Second)
		ez, m := oldOne(t, z), b.panel()
		a.agent(".", "config", "set", "limpieza.log_ttl_days", "30").es(t, "30", 0)
		a.agent(".", "config", "set", "limpieza.log_ttl_days", "7").es(t, "7", 0)
		b.until("llega", 8*time.Second, func() bool { return m.snapshot().Settings["dias_salidas"] == "7" })
		a.shutDown()
		adjusts(m, true, "7")
		adjusts(m, true, "7")
		b.shutDown()
		a.trun("status")
		c.linkTo("a", "c")
		b.trun("status")
		n := a.panel()
		a.until("vuelve b, y c espera a una persona", 20*time.Second, func() bool { return a.relaunched("b").State != "caida" && waits(n, n.key("c"), 7)() })
		time.Sleep(3 * time.Second)
		if !ez() {
			t.Error("borrada sin que nadie viera lo de c")
		}
	})
	t.Run("apagado", func(t *testing.T) {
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
		a.until("caída", 20*time.Second, func() bool { return a.relaunched("b").State == "caida" })
		adjusts(n, true, "3")
		a.until("ya no espera a nadie", 5*time.Second, func() bool {
			return !slices.ContainsFunc(n.snapshot().Peers, func(m panelPeer) bool { return m.Cleanup.Asks != nil || m.Cleanup.Uses[0] != 3 })
		})
		adjusts(n, false, "90")
		a.agent(".", "config", "set", "limpieza.log_ttl_days", "7").es(t, "agente", 0)
		b.trun("status")
		a.until("vuelve y espera", 20*time.Second, waits(n, kb, 7))
		time.Sleep(2 * time.Second)
		if !eb() {
			t.Error("borrada sin confirmar")
		}
	})
}

// CA-11: with config.toml deleted, changing one setting does not take the others back to the
// factory ones.
func TestPanelConfigBorrado(t *testing.T) {
	for name, changes := range map[string]func(a, b *pc, n *browser){
		"config set": func(a, _ *pc, _ *browser) { a.trun("config", "set", "admision.admit_spacing_s", "2") },
		"panel": func(_, _ *pc, n *browser) {
			n.fine("PATCH", "/config", map[string]any{"ajustes": map[string]string{"pausa_s": "2"}}, nil)
		},
		"otro equipo y reinicio": func(a, b *pc, _ *browser) {
			b.trun("config", "set", "admision.admit_spacing_s", "2")
			a.until("rehecho", 8*time.Second, func() bool { _, err := os.Stat(filepath.Join(a.home, "config.toml")); return err == nil })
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
			for _, kv := range [][2]string{{"admision.cpu_low", "40"}, {"admision.cpu_high", "60"}, {"limpieza.log_ttl_days", "90"}} {
				a.trun("config", "set", kv[0], kv[1]).es(t, kv[0], 0)
			}
			b.until("llegan", 8*time.Second, func() bool { return value(b, "admision.cpu_high") == "60" && value(b, "limpieza.log_ttl_days") == "90" })
			n, port := a.panel(), value(a, "panel.puerto")
			os.Remove(filepath.Join(a.home, "config.toml"))
			a.until("se avisa", 8*time.Second, func() bool { return n.snapshot().Config != "" })
			changes(a, b, n)
			for _, e := range []*pc{a, b} {
				e.until("la pausa llega", 10*time.Second, func() bool { return value(e, "admision.admit_spacing_s") == "2" })
			}
			a.until("sigue el panel", 10*time.Second, func() bool { return n.responds() && n.snapshot().Config == "" })
			for _, e := range []*pc{a, b} {
				if x := []string{value(e, "admision.cpu_high"), value(e, "admision.cpu_low"), value(e, "limpieza.log_ttl_days")}; !slices.Equal(x, []string{"60", "40", "90"}) {
					t.Errorf("en %s han cambiado: %v", e.name, x)
				}
			}
			if p := value(a, "panel.puerto"); p != port {
				t.Errorf("el puerto era %s y es %s", port, p)
			}
		})
	}
}

// CA-22: a cut stays with its machine even if it is renamed and another takes the name it had.
func TestPanelCorteYNombres(t *testing.T) {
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
				State string `json:"estado"`
				After string `json:"despues"`
			} `json:"equipos"`
		}
		n.fine("GET", "/timeline?minutes=60", nil, &r)
		if b, c := r.Peers[kb], r.Peers[kc]; len(b) != 1 || b[0].State != "cortado" || len(c) != 1 || c[0].State != "ok" {
			t.Errorf("%s: b %+v, c %+v", what, b, c)
		}
	}
	bars("antes")
	n.fine("POST", "/machines/"+kb+"/rename", map[string]string{"nombre": "viejo"}, nil)
	n.fine("POST", "/machines/"+kc+"/rename", map[string]string{"nombre": "b"}, nil)
	bars("con los nombres cambiados")
}

// CA-12: Claude Code's notice is put in each folder, once, without touching others; where there
// is no Claude Code nothing is created; and removing it leaves everything as it was.
func TestPanelAvisoClaude(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b", "c")
	a, b := c.eq["a"], c.eq["b"]
	homeDir := func(e *pc) string { return filepath.Join(e.home, "casa") }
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
	theyAre := func(k string, con, de int) func() bool {
		return func() bool { x, y := folders(k); return x == con && y == de }
	}
	a.until("se ven las carpetas", 40*time.Second, func() bool { return theyAre("a", 0, 2)() && theyAre("b", 0, 1)() && theyAre("c", 0, 0)() })
	for range 2 {
		n.fine("POST", "/hook", map[string]any{"si": true}, nil)
	}
	for _, f := range fs {
		if s := reads(f); strings.Count(s, "trun hook")+strings.Count(s, "trun\\\" hook") != 1 && strings.Count(s, " hook") != 1 || !strings.Contains(s, "mi-aviso") || !strings.Contains(s, `"model"`) {
			t.Errorf("%s: %s", f, s)
		}
		if g, _ := filepath.Glob(f + "*"); len(g) < 2 {
			t.Errorf("sin copia de seguridad de %s", f)
		}
	}
	if _, err := os.Stat(filepath.Join(homeDir(c.eq["c"]), ".claude")); err == nil {
		t.Error("se ha creado Claude Code donde no estaba")
	}
	a.until("se cuentan", 10*time.Second, func() bool { return theyAre("a", 2, 2)() && theyAre("b", 1, 1)() })
	n.fine("POST", "/hook", map[string]any{"si": false}, nil)
	for _, f := range fs {
		var x, y any
		json.Unmarshal([]byte(reads(f)), &x)
		json.Unmarshal([]byte(myOne), &y)
		if p, _ := json.Marshal(x); string(p) != func() string { q, _ := json.Marshal(y); return string(q) }() {
			t.Errorf("no queda como estaba: %s", reads(f))
		}
	}
}

// CA-16: of a machine that goes away its digest remains, and the figures do not change.
func TestPanelSinConexion(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	b := c.eq["b"]
	n := a.panel()
	kb := n.key("b")
	b.launches("cosas", "--local", "sh", "-c", "echo hola; exit 3").es(t, "en b", 3)
	a.launches("cosas", "--local", "true").es(t, "en a", 0)
	a.until("llega el resumen", 5*time.Second, func() bool { return len(n.finishedJobs("")) == 2 })
	var before, later string
	n.fine("GET", "/stats", nil, nil)
	n.asks("GET", "/stats", nil, &before)
	b.shutDown()
	a.until("se ve que no está", 15*time.Second, func() bool {
		for _, e := range n.snapshot().Peers {
			if e.Key == kb {
				return e.State == "caida"
			}
		}
		return false
	})
	if n.asks("GET", "/stats", nil, &later); later != before {
		t.Errorf("las cifras cambian:\n%s\n%s", before, later)
	}
	x := n.job(kb, 1)
	if x.NoOutput != "sin_conexion" || x.Exit == nil || *x.Exit != 3 || !x.Bad || !strings.Contains(x.NoRelaunch, "b") {
		t.Errorf("%+v", x)
	}
	var s string
	if code := n.asks("GET", "/jobs/"+kb+"/1/log", nil, &s); code != 503 {
		t.Errorf("la salida: %d %s", code, s)
	}
	n.fine("POST", "/machines/"+kb+"/rename", map[string]string{"nombre": "viejo"}, nil) // its history is still its own
	if y := n.job(kb, 1); y.ID != 1 || y.Exit == nil || *y.Exit != 3 {
		t.Errorf("tras cambiarle el nombre: %+v", y)
	}
}

// CA-21: a huge output opens right away and is downloaded whole.
func TestPanelSalidaEnorme(t *testing.T) {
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
		TextLine string `json:"texto"`
		Lines    int    `json:"lineas"`
	}
	n.fine("GET", "/jobs/"+ka+"/1/log", nil, &s)
	if d := time.Since(t0); d > 2*time.Second || !strings.HasSuffix(s.TextLine, "final") || s.Lines != mb*(1<<20/100+1)+1 {
		t.Errorf("tarda %s, %d líneas", d, s.Lines)
	}
	var d struct {
		Path string `json:"ruta"`
	}
	n.fine("POST", "/jobs/"+ka+"/1/download", nil, &d)
	r, err := http.Get(n.root + d.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if k, err := io.Copy(io.Discard, r.Body); err != nil || k != st.Size() {
		t.Errorf("bajan %d de %d: %v", k, st.Size(), err)
	}
}

// The live output arrives whole, line by line, at two tabs at once.
func TestPanelEnDirecto(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	b, n := c.eq["b"], a.panel()
	kb := n.key("b")
	step := filepath.Join(t.TempDir(), "sigue")
	x := b.en("cosas", "--local", "sh", "-c", "echo uno; while [ ! -f "+step+" ]; do sleep 0.1; done; echo dos; printf tres")
	x.Start()
	defer x.Process.Signal(syscall.SIGTERM)
	var w sync.WaitGroup
	a.until("corre", 10*time.Second, func() bool { return len(n.snapshot().Jobs) == 1 && n.snapshot().Jobs[0].State == "ejecutando" })
	for range 2 {
		ch := n.sseEvents()
		var hello struct {
			Connection string `json:"conexion"`
		}
		json.Unmarshal([]byte(n.arrives(ch, "hola", 5*time.Second, func(s sseEvent) bool { return s.kind == "hola" }).datum), &hello)
		n.fine("POST", "/events/"+hello.Connection+"/follow", map[string]any{"n": "x", "equipo": kb, "id": 1, "desde": 0}, nil)
		firstOne := make(chan struct{})
		w.Go(func() {
			everything, ready := "", false
			for s := range ch {
				var t1 struct {
					TextLine string `json:"texto"`
					Rest     string `json:"resto"`
					Lines    int    `json:"lineas"`
					Ends     bool   `json:"termina"`
				}
				if s.kind != "job.output" || json.Unmarshal([]byte(s.datum), &t1) != nil {
					continue
				}
				if t1.Lines > 0 {
					everything += t1.TextLine + "\n"
				}
				if everything == "uno\n" && !ready {
					ready = true
					close(firstOne)
				}
				if t1.Ends {
					if everything += t1.Rest; everything != "uno\ndos\ntres" {
						t.Errorf("llega %q", everything)
					}
					return
				}
			}
		})
		select {
		case <-firstOne:
		case <-time.After(10 * time.Second):
			t.Fatal("no llega la primera línea mientras corre")
		}
	}
	a.write(step, "")
	w.Wait()
	x.Wait()
}

// CA-11: a config.toml written with "admision.cpu_high = …" is changed without spoiling it, and
// one trun cannot change stays as it is. And the notice that it was missing goes away on its
// own.
func TestPanelConfigDeOtraForma(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a", "b")
	c.linkTo("a", "b")
	a, b := c.eq["a"], c.eq["b"]
	n, f := a.panel(), filepath.Join(a.home, "config.toml")
	_, panel, _ := strings.Cut(reads(f), "[panel]")
	a.write(f, "admision.cpu_high = 90 # tope\nadmision.cpu_low = 80\nadmision.presupuesto = 3\n[panel]"+panel)
	a.until("se lee", 8*time.Second, func() bool { return n.snapshot().Settings["cpu"] == "[90,80]" })
	n.fine("PATCH", "/config", map[string]any{"ajustes": map[string]string{"pausa_s": "3", "cpu": "[91, 80]"}}, nil)
	a.until("se cambia", 5*time.Second, func() bool {
		x := reads(f)
		return strings.Contains(x, "admision.cpu_high = 91") && strings.Contains(x, "# tope") && strings.Contains(x, "admision.admit_spacing_s = 3")
	})
	time.Sleep(3 * time.Second)
	if x := n.snapshot(); x.Config != "" || x.Settings["pausa_s"] != "3" {
		t.Errorf("queda %q %v\n%s", x.Config, x.Settings, reads(f))
	}
	odd := "admision = { cpu_high = 92, cpu_low = 80, presupuesto = 3, admit_spacing_s = 3 }\n[panel]" + panel
	a.write(f, odd)
	a.until("se lee", 8*time.Second, func() bool { return n.snapshot().Settings["cpu"] == "[92,80]" })
	n.fine("PATCH", "/config", map[string]any{"ajustes": map[string]string{"pausa_s": "4"}}, nil)
	b.until("vale igual", 5*time.Second, func() bool { return b.panel().snapshot().Settings["pausa_s"] == "4" })
	if v := strings.TrimSpace(a.trun("config", "get", "admision.admit_spacing_s").out); v != "4" || reads(f) != odd {
		t.Errorf("en uso %s\n%s", v, reads(f))
	}
	// What is changed on the other one holds here all the same, and on restarting what the file
	// said does not come back.
	m := b.panel()
	m.fine("PATCH", "/config", map[string]any{"ajustes": map[string]string{"pausa_s": "5", "cpu": "[60,40]"}}, nil)
	a.until("vale en los dos", 8*time.Second, func() bool { return n.snapshot().Settings["cpu"] == "[60,40]" })
	a.shutDown()
	a.trun("status")
	a.until("vuelven a verse", 20*time.Second, func() bool { return n.responds() && a.relaunched("b").State != "caida" })
	time.Sleep(3 * time.Second)
	for _, x := range []panelSnapshot{n.snapshot(), m.snapshot()} {
		if x.Settings["cpu"] != "[60,40]" || x.Settings["pausa_s"] != "5" || reads(f) != odd {
			t.Errorf("al reiniciar: %v\n%s", x.Settings, reads(f))
		}
	}
	n.fine("PATCH", "/config", map[string]any{"ajustes": map[string]string{"cpu": "[92,80]"}}, nil) // what the file already says
	b.until("también se puede volver a eso", 5*time.Second, func() bool { return m.snapshot().Settings["cpu"] == "[92,80]" })
	a.write(f, strings.Replace(odd, "= 92", "= 93", 1))
	b.until("y lo que alguien cambia ahí, sí llega", 8*time.Second, func() bool { x := m.snapshot().Settings; return x["cpu"] == "[93,80]" && x["pausa_s"] == "5" })
	os.Remove(f)
	a.until("se avisa", 8*time.Second, func() bool { return n.snapshot().Config != "" })
	b.trun("config", "set", "admision.admit_spacing_s", "2").es(t, "un cambio en b", 0)
	a.until("se quita", 8*time.Second, func() bool { return n.snapshot().Config == "" && n.snapshot().Settings["pausa_s"] == "2" })
}

// CA-11: with a typo in config.toml, what is changed on another machine is not lost on
// correcting it, even if trun does not know what the file said before nor its grupo.json is
// left.
func TestPanelErrataYSinMemoria(t *testing.T) {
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
		a.write(f, reads(f)+"\n[esto no\n")
		a.trun("status")
		a.until("avisa", 15*time.Second, func() bool { return n.responds() && n.snapshot().Config != "" })
	}
	corrects := func() {
		t.Helper()
		a.write(f, strings.Replace(reads(f), "\n[esto no\n", "", 1))
		a.until("se arregla", 8*time.Second, func() bool { return n.snapshot().Config == "" })
		time.Sleep(2 * time.Second)
	}
	are := func(what string, xs ...panelSnapshot) {
		t.Helper()
		for _, x := range xs {
			if x.Settings["cpu"] != "[60,40]" || x.Settings["pausa_s"] != "7" {
				t.Errorf("%s: %v", what, x.Settings)
			}
		}
	}
	a.until("se apunta lo leído", 5*time.Second, func() bool { _, err := os.Stat(filepath.Join(a.home, "config.leida.json")); return err == nil })
	withTypo("config.leida.json")
	b.until("se ven", 20*time.Second, func() bool { return b.relaunched("a").State != "caida" })
	m.fine("PATCH", "/config", map[string]any{"ajustes": map[string]string{"cpu": "[60,40]", "pausa_s": "7"}}, nil)
	a.until("vale en a", 8*time.Second, func() bool { return n.snapshot().Settings["pausa_s"] == "7" })
	corrects()
	are("vuelve lo del fichero", n.snapshot(), m.snapshot())

	withTypo("grupo.json")
	corrects()
	are("al perder el grupo", n.snapshot())
	b.shutDown()
	c.linkTo("a", "z") // one that has never changed anything: a's lead
	a.until("llegan", 8*time.Second, func() bool { return c.eq["z"].panel().snapshot().Settings["pausa_s"] == "7" })
	are("al vincularse", n.snapshot(), c.eq["z"].panel().snapshot())
}

// Two machines change settings at once: none is lost, and even less if "already applied" was
// said.
func TestPanelAjustesALaVez(t *testing.T) {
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
			a.trun("config", "set", "admision.admit_spacing_s", pause)
		}()
		time.Sleep(time.Duration(i*3) * time.Millisecond)
		m.fine("PATCH", "/config", map[string]any{"ajustes": map[string]string{"cpu": cpu}}, nil)
		<-doneCh
		a.until("valen los dos", 5*time.Second, func() bool {
			x, y := n.snapshot().Settings, m.snapshot().Settings
			return x["cpu"] == cpu && y["cpu"] == cpu && x["pausa_s"] == pause && y["pausa_s"] == pause
		})
	}
}

// R-3: a script that was running on another machine when trund stopped is recorded as the person
// was told, cut off, and not as cancelled.
func TestPanelCortadoAlParar(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	n, m := a.panel(), c.eq["b"].panel()
	ya := filepath.Join(t.TempDir(), "ya")
	a.write(filepath.Join(a.dir, "lento", "x.sh"), "touch "+ya+"; sleep 60\n") // not in the command: a path from outside does not leave
	x := a.en("lento", "--host", "b", "--cores", "1", "sh", "x.sh")
	if err := x.Start(); err != nil {
		t.Fatal(err)
	}
	a.until("corre", 10*time.Second, func() bool { ts := n.snapshot().Jobs; return len(ts) == 1 && ts[0].State == "ejecutando" })
	a.until("ha empezado allí", 10*time.Second, func() bool { _, err := os.Stat(ya); return err == nil }) // not started, it would be relaunched
	id, ka := n.snapshot().Jobs[0].ID, n.key("a")
	a.shutDown()
	_ = x.Wait()
	if code := x.ProcessState.ExitCode(); code != 76 {
		t.Errorf("sale %d", code)
	}
	a.trun("status")
	a.until("vuelve", 15*time.Second, n.responds)
	a.until("b lo ve", 15*time.Second, func() bool { return c.eq["b"].relaunched("a").State == "en_linea" })
	for _, q := range []*browser{n, m} {
		a.until("consta cortado", 15*time.Second, func() bool { return q.job(ka, id).State == "cortado" })
	}
	time.Sleep(6 * time.Second) // the ones left halfway have been closed by now
	if e := n.job(ka, id).State; e != "cortado" {
		t.Errorf("acaba en %s", e)
	}
}

// R-3 and R-9: what is running when trund restarts goes on, also what was relaunched from the
// panel, and the other machines find out how it ended and nothing else.
func TestPanelReinicio(t *testing.T) {
	t.Parallel()
	c, a := sharing(t, "a", "b")
	b, q := c.eq["b"], t.TempDir()
	n, kb := a.panel(), ""
	kb = n.key("b")
	present := func(f string) string { return filepath.Join(q, f) }
	script := "[ -f " + present("lento") + " ] && while [ ! -f " + present("fin") + " ]; do echo pasa; echo pasa >&2; echo x >> " + present("va") + "; sleep 0.1; done; exit 3"
	b.launches("cosas", "--local", "sh", "-c", script).es(t, "uno", 3)
	a.write(present("lento"), "")
	m := b.panel()
	var r struct{ ID int }
	m.fine("POST", "/jobs/"+kb+"/1/rerun", nil, &r)
	b.until("corre", 10*time.Second, func() bool { return reads(present("va")) != "" })
	b.shutDown()
	b.trun("status")
	b.until("readoptado", 15*time.Second, func() bool { return len(b.state().Running) == 1 })
	time.Sleep(7 * time.Second) // longer than trund waits for the ones that do not come back
	before := len(reads(present("va")))
	b.until("sigue", 5*time.Second, func() bool { return len(reads(present("va"))) > before })
	if ts := n.finishedJobs(""); len(ts) != 1 {
		t.Errorf("a da por acabado lo que sigue: %+v", ts)
	}
	a.write(present("fin"), "")
	a.until("a sabe cómo acabó", 10*time.Second, func() bool {
		return slices.ContainsFunc(n.finishedJobs(""), func(x panelJob) bool { return x.ID == r.ID && x.State == "fallido" })
	})
	runs := func() bool { ts := m.snapshot().Jobs; return len(ts) == 1 && ts[0].State == "ejecutando" }
	// And the one that does not come back, because a power cut took it, is closed.
	os.Remove(present("fin"))
	x := b.en("cosas", "--local", "sh", "-c", script)
	if err := x.Start(); err != nil {
		t.Fatal(err)
	}
	b.until("corre otra vez", 10*time.Second, runs)
	b.shutDown()
	x.Process.Kill()
	a.write(present("fin"), "")
	_ = x.Wait()
	b.trun("status")
	a.until("se da por cancelado", 20*time.Second, func() bool {
		return slices.ContainsFunc(n.finishedJobs(""), func(x panelJob) bool { return x.ID == r.ID+1 && x.State == "cancelado" })
	})
	// And the one that ends just while trund is not there is recorded as it ended.
	os.Remove(present("fin"))
	x = b.en("cosas", "--local", "sh", "-c", script)
	if err := x.Start(); err != nil {
		t.Fatal(err)
	}
	b.until("corre otra vez", 10*time.Second, runs)
	b.shutDown()
	a.write(present("fin"), "")
	_ = x.Wait()
	b.trun("status")
	a.until("consta su código", 20*time.Second, func() bool {
		return slices.ContainsFunc(n.finishedJobs(""), func(x panelJob) bool { return x.ID == r.ID+2 && x.State == "fallido" })
	})
}

// R-22: whoever asks for a job's output just as trund comes back, before the job has registered
// again, goes on receiving it.
func TestPanelSigueTrasReinicio(t *testing.T) {
	t.Parallel()
	a := freshHome(t, "a").eq["a"]
	n, end := a.panel(), filepath.Join(t.TempDir(), "fin")
	a.until("tiene nombre", 5*time.Second, func() bool { return n.snapshot().Peers[0].Name == "a" })
	k := n.key("a")
	x := a.en("cosas", "--local", "sh", "-c", "while [ ! -f "+end+" ]; do echo linea; sleep 0.1; done; echo ULTIMA")
	if err := x.Start(); err != nil {
		t.Fatal(err)
	}
	a.until("corre", 10*time.Second, func() bool { return len(n.snapshot().Jobs) == 1 })
	a.shutDown()
	go a.trun("status")
	a.until("responde", 15*time.Second, n.responds)
	ch := n.sseEvents()
	var hello struct {
		Connection string `json:"conexion"`
	}
	_ = json.Unmarshal([]byte(n.arrives(ch, "hola", 5*time.Second, func(s sseEvent) bool { return s.kind == "hola" }).datum), &hello)
	n.fine("POST", "/events/"+hello.Connection+"/follow", map[string]any{"n": "x", "equipo": k, "id": 1, "desde": 0}, nil)
	limit, ends := time.After(8*time.Second), false
	for !ends {
		select {
		case s := <-ch:
			if s.kind == "job.output" && strings.Contains(s.datum, `"termina":true`) {
				t.Fatal("dice que ha terminado, y sigue")
			}
		case <-limit:
			ends = true
		}
	}
	a.write(end, "")
	_ = x.Wait()
	n.arrives(ch, "el final", 10*time.Second, func(s sseEvent) bool { return s.kind == "job.output" && strings.Contains(s.datum, `"termina":true`) })
}
