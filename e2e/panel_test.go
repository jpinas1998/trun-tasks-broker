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

// Criterios de la 0004 por la API que usa el navegador, con la llave que le da `trun panel`.

// navegador es una sesión abierta en el panel de un equipo.
type navegador struct {
	t     *testing.T
	raiz  string // http://127.0.0.1:puerto
	llave string
}

// direccion ejecuta `trun panel` como una persona, y da lo que se abriría.
func (e *pc) direccion() string {
	e.t.Helper()
	bin, f := filepath.Join(e.ts, "bin"), filepath.Join(e.ts, "abierto")
	for _, n := range []string{"open", "xdg-open"} {
		e.escribir(filepath.Join(bin, n), "#!/bin/sh\nprintf %s \"$1\" > "+f+"\n")
	}
	e.env = append(e.env, "PATH="+bin+":/usr/bin:/bin:/usr/sbin:/sbin")
	if cod, s := e.terminal("panel").end(); cod != 0 {
		e.t.Fatalf("trun panel: %d\n%s", cod, s)
	}
	return lee(f)
}

func (e *pc) panel() *navegador {
	e.t.Helper()
	raiz, codigo, ok := strings.Cut(e.direccion(), "/#c=")
	n := &navegador{t: e.t, raiz: raiz}
	var r struct {
		Lockkey string `json:"llave"`
	}
	if !ok || n.pide("POST", "/session", map[string]string{"codigo": codigo}, &r) != 200 || r.Lockkey == "" {
		e.t.Fatalf("no se puede entrar en %s", raiz)
	}
	n.llave = r.Lockkey
	return n
}

// pide hace una petición a la API y deja la respuesta en v.
func (n *navegador) pide(metodo, ruta string, cuerpo, v any) int {
	n.t.Helper()
	r := n.peticion(metodo, "/api"+ruta, cuerpo)
	r.Header.Set("X-Trun-Sesion", n.llave)
	return n.envia(r, v)
}

func (n *navegador) peticion(metodo, ruta string, cuerpo any) *http.Request {
	n.t.Helper()
	var b io.Reader
	if cuerpo != nil {
		j, _ := json.Marshal(cuerpo)
		b = bytes.NewReader(j)
	}
	r, err := http.NewRequest(metodo, n.raiz+ruta, b)
	if err != nil {
		n.t.Fatal(err)
	}
	return r
}

func (n *navegador) envia(r *http.Request, v any) int {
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

// bien es pide para lo que tiene que salir bien.
func (n *navegador) bien(metodo, ruta string, cuerpo, v any) {
	n.t.Helper()
	var s string
	if c := n.pide(metodo, ruta, cuerpo, &s); c >= 300 {
		n.t.Fatalf("%s %s: %d %s", metodo, ruta, c, s)
	}
	if v != nil {
		if err := json.Unmarshal([]byte(s), v); err != nil {
			n.t.Fatalf("%s %s: %v\n%s", metodo, ruta, err, s)
		}
	}
}

type fotoPanel struct {
	Yo, Config string
	Mode       string         `json:"modo"`
	Paused     bool           `json:"pausada"`
	Peers      []equipoPanel  `json:"equipos"`
	Jobs       []trabajoPanel `json:"trabajos"`
	Colours    map[string]int `json:"colores"`
	Notices    []struct {
		ID       string
		Kind     string `json:"tipo"`
		TextLine string `json:"texto"`
	} `json:"avisos"`
	Settings map[string]string `json:"ajustes"`
}

type equipoPanel struct {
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

type trabajoPanel struct {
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

func (n *navegador) foto() (f fotoPanel) {
	n.t.Helper()
	n.bien("GET", "/status", nil, &f)
	return f
}

// clave de un equipo por su nombre.
func (n *navegador) key(nombre string) string {
	n.t.Helper()
	for _, m := range n.foto().Peers {
		if m.Name == nombre {
			return m.Key
		}
	}
	n.t.Fatalf("no está %s", nombre)
	return ""
}

// sucesos abre los cambios en vivo, y manda cada uno con el momento en que llega.
type suceso struct {
	tipo, dato string
	t          time.Time
}

func (n *navegador) sucesos() <-chan suceso {
	n.t.Helper()
	r := n.peticion("GET", "/api/events", nil)
	r.Header.Set("X-Trun-Sesion", n.llave)
	x, err := http.DefaultClient.Do(r)
	if err != nil || x.StatusCode != 200 {
		n.t.Fatalf("eventos: %v %v", x, err)
	}
	n.t.Cleanup(func() { x.Body.Close() })
	ch := make(chan suceso, 4096)
	go func() {
		defer close(ch)
		l := bufio.NewScanner(x.Body)
		l.Buffer(nil, 32<<20)
		tipo := ""
		for l.Scan() {
			if t, ok := strings.CutPrefix(l.Text(), "event: "); ok {
				tipo = t
			} else if d, ok := strings.CutPrefix(l.Text(), "data: "); ok {
				ch <- suceso{tipo, d, time.Now()}
			}
		}
	}()
	return ch
}

// llega espera un suceso que cumpla algo.
func (n *navegador) llega(ch <-chan suceso, what string, max time.Duration, f func(suceso) bool) suceso {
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

// trabajo lee uno, con todo lo que se sabe de él.
func (n *navegador) trabajo(de string, id int) (t trabajoPanel) {
	n.t.Helper()
	n.bien("GET", fmt.Sprintf("/jobs/%s/%d", de, id), nil, &t)
	return t
}

func (n *navegador) terminados(q string) (ts []trabajoPanel) {
	n.t.Helper()
	var r struct {
		Jobs []trabajoPanel `json:"trabajos"`
	}
	n.bien("GET", "/jobs?state=finished"+q, nil, &r)
	return r.Jobs
}

// CA-2: sin sesión no hay nada; con el token, lo que es de una persona da 403; el código
// vale una vez; y otra página, otro nombre u otro equipo no entran.
func TestPanelEntrar(t *testing.T) {
	t.Parallel()
	c := nuevaCasa(t, "a")
	a := c.eq["a"]
	if r := a.trun("panel"); r.cod != 2 || strings.Contains(r.out+r.err, "#c=") {
		t.Errorf("sin un terminal: %+v", r)
	}
	dir := a.direccion()
	raiz, codigo, _ := strings.Cut(dir, "/#c=")
	n := &navegador{t: t, raiz: raiz}
	token := strings.TrimSpace(lee(filepath.Join(a.home, "token")))
	pide := func(metodo, ruta string, cab map[string]string, cuerpo any) (int, string) {
		t.Helper()
		r := n.peticion(metodo, ruta, cuerpo)
		for k, v := range cab {
			if k == "Host" {
				r.Host = v
			} else {
				r.Header.Set(k, v)
			}
		}
		var s string
		return n.envia(r, &s), s
	}
	con := map[string]string{"X-Trun-Token": token}
	key := func() string {
		_, s := pide("GET", "/api/status", con, nil)
		var f fotoPanel
		json.Unmarshal([]byte(s), &f)
		return f.Yo
	}()
	if key == "" {
		t.Fatal("con el token se puede mirar")
	}
	for _, r := range [][2]string{{"GET", "/api/status"}, {"GET", "/api/machines"}, {"GET", "/api/jobs"}, {"GET", "/api/jobs/" + key + "/1"}, {"GET", "/api/jobs/" + key + "/1/log"},
		{"GET", "/api/events"}, {"GET", "/api/stats"}, {"GET", "/api/timeline"}, {"GET", "/api/link"}, {"GET", "/api/install"}, {"GET", "/api/session"}, {"GET", "/api/agents"},
		{"POST", "/api/queue/pause"}, {"PATCH", "/api/config"}, {"PUT", "/api/order"}, {"POST", "/api/link/start"}, {"GET", "/api/no/existe"}} {
		for _, cab := range []map[string]string{nil, {"X-Trun-Token": "no"}, {"X-Trun-Sesion": token}, {"X-Trun-Token": ""}} {
			if cod, s := pide(r[0], r[1], cab, nil); cod != 401 || strings.Contains(s, key) {
				t.Errorf("%v con %v: %d %s", r, cab, cod, s)
			}
		}
	}
	// R-21: con el token, nada de lo que es de una persona.
	for _, r := range []struct {
		metodo, ruta string
		cuerpo       any
	}{{"POST", "/api/link/start", map[string]any{"ids": []string{"x"}}}, {"POST", "/api/link/answer", map[string]any{"id": "x", "si": true}}, {"POST", "/api/link/undo", map[string]any{"id": "x"}},
		{"POST", "/api/link/cancel", nil}, {"POST", "/api/machines/" + key + "/unlink", nil}, {"POST", "/api/machines/" + key + "/update", nil}, {"POST", "/api/hook", map[string]any{"si": true}},
		{"POST", "/api/machines/" + key + "/hook", map[string]any{"si": true}}, {"POST", "/api/cleanup", map[string]any{"si": true}}, {"POST", "/api/notices/x/close", nil},
		{"PATCH", "/api/config", map[string]any{"ajustes": map[string]string{"dias_salidas": "1"}, "dias": []int{1, 30}}}} {
		if cod, s := pide(r.metodo, r.ruta, con, r.cuerpo); cod != 403 || !strings.Contains(s, "persona") {
			t.Errorf("%s con el token: %d %s", r.ruta, cod, s)
		}
	}
	// El código: una vez, y nada con uno inventado.
	entra := func(c string) (int, string) { return pide("POST", "/api/session", nil, map[string]string{"codigo": c}) }
	if cod, _ := entra("NOVALE"); cod != 401 {
		t.Errorf("con un código inventado: %d", cod)
	}
	cod, s := entra(codigo)
	var x struct {
		Lockkey string `json:"llave"`
	}
	json.Unmarshal([]byte(s), &x)
	if cod != 200 || x.Lockkey == "" {
		t.Fatalf("no entra: %d %s", cod, s)
	}
	if cod, _ := entra(codigo); cod != 401 {
		t.Errorf("el código vale dos veces: %d", cod)
	}
	mia := map[string]string{"X-Trun-Sesion": x.Lockkey}
	if cod, _ := pide("GET", "/api/status", mia, nil); cod != 200 {
		t.Errorf("con la sesión: %d", cod)
	}
	if b := lee(filepath.Join(a.home, "sesiones.json")); strings.Contains(b, x.Lockkey) || b == "" {
		t.Error("la llave está en el disco")
	}
	// Otra página del mismo navegador, y otro nombre que lleve a este equipo.
	for _, cab := range []map[string]string{{"Origin": "http://127.0.0.1:9"}, {"Origin": "https://malo.example"}, {"Origin": "null"}, {"Host": "malo.example"}, {"Host": "malo.example:" + raiz[strings.LastIndex(raiz, ":")+1:]}} {
		cab["X-Trun-Sesion"] = x.Lockkey
		if cod, _ := pide("GET", "/api/status", cab, nil); cod != 403 {
			t.Errorf("con %v: %d", cab, cod)
		}
	}
	r := n.peticion("GET", "/", nil)
	p, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	p.Body.Close()
	if q := p.Header.Get("Content-Security-Policy"); !strings.Contains(q, "default-src 'none'") || strings.Contains(q, "unsafe") || p.Header.Get("Access-Control-Allow-Origin") != "" || p.Header.Get("Set-Cookie") != "" {
		t.Errorf("cabeceras: %v", p.Header)
	}
	// Desde otro equipo de la red no hay conexión.
	puerto := raiz[strings.LastIndex(raiz, ":")+1:]
	ds, _ := net.InterfaceAddrs()
	for _, d := range ds {
		if ip, ok := d.(*net.IPNet); ok && !ip.IP.IsLoopback() && !ip.IP.IsLinkLocalUnicast() {
			if c, err := net.DialTimeout("tcp", net.JoinHostPort(ip.IP.String(), puerto), time.Second); err == nil {
				c.Close()
				t.Errorf("se llega al panel por %s", ip.IP)
			}
		}
	}
	if cod, _ := pide("DELETE", "/api/session", mia, nil); cod != 204 {
		t.Errorf("cerrar la sesión: %d", cod)
	}
	if cod, _ := pide("GET", "/api/status", mia, nil); cod != 401 {
		t.Errorf("la sesión cerrada vale: %d", cod)
	}
}

// CA-1, CA-5 y CA-18: lo que pasa en otro equipo se ve en menos de un segundo, y cancelar
// uno no toca al que tiene su mismo número en otro equipo.
func TestPanelEnVivo(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b")
	b, q := c.eq["b"], t.TempDir()
	n := a.panel()
	var chs []<-chan suceso
	for range 8 { // ocho pestañas
		chs = append(chs, n.sucesos())
	}
	x := b.en("cosas", "--local", "--cores", "1", "sh", "-c", "echo $$ > "+q+"/uno; sleep 60")
	x.Start()
	defer x.Process.Kill()
	estado := func(what func(fotoPanel) bool) func(suceso) bool {
		return func(s suceso) bool {
			var f fotoPanel
			return s.tipo == "estado" && json.Unmarshal([]byte(s.dato), &f) == nil && what(f)
		}
	}
	corre := func(de string) func(fotoPanel) bool {
		return func(f fotoPanel) bool {
			return slices.ContainsFunc(f.Jobs, func(t trabajoPanel) bool { return t.De == de && t.State == "ejecutando" })
		}
	}
	kb, ka := n.key("b"), n.key("a")
	pid := pidDeRuta(b.banco, filepath.Join(q, "uno"))
	t0 := time.Now() // ya corre: lo que tarda en verse desde aquí
	for i, ch := range chs {
		if s := n.llega(ch, fmt.Sprintf("la pestaña %d lo ve", i), 5*time.Second, estado(corre(kb))); s.t.Sub(t0) > time.Second {
			t.Errorf("tarda %s en verse", s.t.Sub(t0))
		}
	}
	y := a.en("cosas", "--local", "--cores", "1", "sh", "-c", "echo $$ > "+q+"/dos; sleep 60")
	y.Start()
	defer y.Process.Kill()
	otro := pidDeRuta(a.banco, filepath.Join(q, "dos"))
	n.llega(chs[0], "el de aquí", 3*time.Second, estado(corre(ka)))
	f := n.foto()
	if len(f.Jobs) != 2 || f.Jobs[0].ID != 1 || f.Jobs[1].ID != 1 {
		t.Fatalf("los dos son el 1: %+v", f.Jobs)
	}
	t0 = time.Now()
	n.bien("POST", "/jobs/"+kb+"/1/cancel", nil, nil)
	x.Wait()
	if d := time.Since(t0); x.ProcessState.ExitCode() != 143 || d > 12*time.Second {
		t.Errorf("quien lo lanzó recibe %d a los %s", x.ProcessState.ExitCode(), d)
	}
	end := time.Now()
	s := n.llega(chs[7], "acaba en la última", 5*time.Second, estado(func(f fotoPanel) bool { return len(f.Jobs) == 1 && f.Jobs[0].De == ka }))
	if s.t.Sub(end) > time.Second {
		t.Errorf("tarda %s en verse que acabó", s.t.Sub(end))
	}
	if vivo(pid) || !vivo(otro) {
		t.Errorf("el cancelado sigue: %v; el otro, vivo: %v", vivo(pid), vivo(otro))
	}
	if z := n.trabajo(kb, 1); z.State != "cancelado" || z.Cancelled != "a" {
		t.Errorf("%+v", z)
	}
	n.bien("POST", "/jobs/"+ka+"/1/cancel", nil, nil)
	y.Wait()
	// Lanzado en uno y hecho en otro, cuenta una vez.
	a.project("p", map[string]string{"pytest.sh": pasa})
	a.lanza("p", "--host", "b", "pytest").es(t, "en b", 0)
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
		e.until("las cuentas de "+e.nombre, 5*time.Second, func() bool { p.bien("GET", "/stats", nil, &cs); return cs.Today.Jobs >= 3 })
		if cs.Today.Jobs != 3 || cs.Today.Peers[0].Key != kb || cs.Today.Peers[0].N != 2 {
			t.Errorf("en %s: %+v", e.nombre, cs)
		}
	}
}

func pidDeRuta(b *banco, f string) (pid int) {
	b.until("arranque de "+f, 10*time.Second, func() bool { pid, _ = strconv.Atoi(strings.TrimSpace(lee(f))); return pid > 0 })
	return pid
}

// CA-6 y CA-7: la pausa y el orden valen en todos, y siguen tras reiniciar uno.
func TestPanelPausaYOrden(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b", "c")
	b := c.eq["b"]
	n := a.panel()
	q := t.TempDir()
	x := b.en("cosas", "--local", "--cores", "1", "sh", "-c", "echo $$ > "+q+"/uno; sleep 3; echo fin")
	var sale strings.Builder
	x.Stdout = &sale
	x.Start()
	pidDeRuta(b.banco, filepath.Join(q, "uno"))
	n.bien("POST", "/queue/pause", nil, nil)
	for _, e := range c.eq {
		e.until("pausa en "+e.nombre, 3*time.Second, func() bool { return strings.Contains(strings.ToLower(e.trun("status").out), "pausa") })
	}
	b.apagarYEsperar(x)
	if !strings.Contains(sale.String(), "fin") {
		t.Errorf("el que estaba no terminó: %s", sale.String())
	}
	if s := b.trun("status").out; !strings.Contains(strings.ToLower(s), "pausa") {
		t.Errorf("tras reiniciar b:\n%s", s)
	}
	for _, e := range c.eq {
		e.lanza("cosas", "--max-wait", "1", "sh", "-c", "echo $EQUIPO > "+q+"/entra").es(t, "en pausa, en "+e.nombre, 75)
	}
	if lee(filepath.Join(q, "entra")) != "" {
		t.Error("ha entrado uno en pausa")
	}
	n.bien("POST", "/queue/resume", nil, nil)
	// El orden: c el primero, lo lance quien lo lance.
	ks := []string{n.key("c"), n.key("a"), n.key("b")}
	n.bien("PUT", "/order", map[string]any{"equipos": ks, "modo": "orden"}, nil)
	for _, e := range c.eq {
		e.until("el orden en "+e.nombre, 5*time.Second, func() bool { return e.ve() == "c a b" })
		e.until("todos conectados con "+e.nombre, 15*time.Second, func() bool { return !strings.Contains(e.trun("status").out, "no recibe") })
	}
	for _, e := range []*pc{a, b} {
		e.until("nada en marcha, visto desde "+e.nombre, 5*time.Second, func() bool {
			return !slices.ContainsFunc(e.estado().Machines, func(m struct {
				InUse int `json:"nucleos_en_uso"`
			}) bool {
				return m.InUse > 0
			})
		})
		e.project("p", map[string]string{"pytest.sh": "echo corre en $EQUIPO; " + pasa})
		e.lanza("p", "pytest").es(t, "desde "+e.nombre, 0, "corre en c")
	}
}

// apagarYEsperar espera a que acabe lo que corre, y reinicia trund.
func (b *banco) apagarYEsperar(x interface{ Wait() error }) {
	_ = x.Wait()
	b.apagar()
	b.trun("status")
}

// CA-8 y CA-24: qué falla, con su fichero y línea; si no se sabe leer, el código. La salida
// se busca y se descarga entera.
func TestPanelResultado(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b")
	for _, e := range c.eq {
		e.programa("flutter", `exec sh ./flutter.sh`)
	}
	n := a.panel()
	ka := n.key("a")
	falla := "echo '=== FAILURES ==='\necho '___ test_uno ___'\necho 'tests/test_a.py:12: in test_uno'\necho 'E   assert 402 == 200'\necho '___ test_dos ___'\necho 'tests/test_b.py:7: in test_dos'\necho \"E   KeyError: 'x'\"\n" +
		"echo '=== short test summary info ==='\necho 'FAILED tests/test_a.py::test_uno - assert 402 == 200'\necho \"FAILED tests/test_b.py::test_dos - KeyError: 'x'\"\necho '2 failed, 5 passed, 1 skipped in 1.00s'\nexit 1\n"
	a.project("p", map[string]string{"pytest.sh": "i=0; while [ $i -lt 6000 ]; do echo linea $i; i=$((i+1)); done\n" + falla, "flutter.sh": "echo compilando; echo se rompe aquí >&2; exit 65\n"})
	r := a.lanza("p", "pytest")
	r.es(t, "falla", 1)
	x := n.trabajo(ka, 1)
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
	n.bien("GET", "/jobs/"+ka+"/1/log", nil, &s)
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
	n.bien("GET", "/jobs/"+ka+"/1/log?q="+url.QueryEscape("LINEA 17"), nil, &h) // está antes de lo que se enseña
	if h.Total != 111 || h.Lines[0].TextLine != "linea 17" || h.Lines[0].Line != 18 {
		t.Errorf("busca: %+v", h.Total)
	}
	var d struct {
		Path string `json:"ruta"`
	}
	n.bien("POST", "/jobs/"+ka+"/1/download", nil, &d)
	var todo string
	if cod := n.envia(n.peticion("GET", d.Path, nil), &todo); cod != 200 || todo != r.out {
		t.Errorf("la descarga: %d, %d de %d bytes", cod, len(todo), len(r.out))
	}
	if cod := n.envia(n.peticion("GET", d.Path, nil), &todo); cod != 410 {
		t.Errorf("la dirección de la descarga vale dos veces: %d", cod)
	}
	a.lanza("p", "flutter", "test").es(t, "flutter", 65)
	x = n.trabajo(ka, 2)
	n.bien("GET", "/jobs/"+ka+"/2/log", nil, &s)
	if x.Exit == nil || *x.Exit != 65 || x.State != "fallido" || !strings.Contains(s.TextLine, "se rompe aquí") {
		t.Errorf("%+v %q", x, s.TextLine)
	}
	if ts := n.terminados(""); len(ts) != 2 || !ts[0].Bad || ts[0].ID != 2 {
		t.Errorf("%+v", ts)
	}
}

// CA-9: relanzar, y cuándo no se puede.
func TestPanelRelanzar(t *testing.T) {
	t.Parallel()
	_, a := reparto(t, "a", "b")
	n := a.panel()
	ka := n.key("a")
	a.project("p", map[string]string{"pytest.sh": pasa})
	a.lanza("p", "--cores", "1", "pytest", "-q").es(t, "p", 0)
	var r struct {
		Peer string `json:"equipo"`
		ID   int
	}
	n.bien("POST", "/jobs/"+ka+"/1/rerun", nil, &r)
	a.until("termina el relanzado", 15*time.Second, func() bool { return n.trabajo(ka, r.ID).State == "ok" })
	if x := n.trabajo(ka, 1); !x.Repeatable || x.NoRelaunch != "" {
		t.Errorf("un test se repite sin preguntar: %+v", x)
	}
	a.lanza("cosas", "sh", "-c", "exit 0").es(t, "script", 0)
	if x := n.trabajo(ka, 3); x.Repeatable || x.NoRelaunch != "" {
		t.Errorf("un script pide otro clic: %+v", x)
	}
	no := func(id int, parte string) {
		t.Helper()
		x := n.trabajo(ka, id)
		var s string
		if cod := n.pide("POST", fmt.Sprintf("/jobs/%s/%d/rerun", ka, id), nil, &s); cod < 400 || !strings.Contains(strings.ToLower(x.NoRelaunch), parte) {
			t.Errorf("se puede relanzar el %d (%d): %q %s", id, cod, x.NoRelaunch, s)
		}
	}
	a.lanza("cosas", "sh", "-c", "true", "MI_TOKEN=hunter2secreto").es(t, "secreto", 0)
	no(4, "secreto")
	a.lanza("fuera", "--local", "true").es(t, "carpeta", 0)
	os.RemoveAll(filepath.Join(a.dir, "fuera"))
	no(5, "carpeta")
}

// CA-10 y CA-19: vincular desde el panel deja lo mismo que `trun link`; el aviso de quien
// lo recibe se cierra y no vuelve.
func TestPanelVincular(t *testing.T) {
	t.Parallel()
	c := nuevaCasa(t, "a", "b", "c")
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
		n.bien("GET", "/link", nil, &v)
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
	n.bien("POST", "/link/preview", map[string]any{"ids": ids}, &p)
	ch := n.sucesos()
	n.bien("POST", "/link/start", map[string]any{"ids": ids}, nil)
	if cod := n.pide("POST", "/link/start", map[string]any{"ids": ids}, nil); cod < 400 {
		t.Errorf("dos a la vez: %d", cod)
	}
	for _, x := range []*navegador{m, c.eq["c"].panel()} {
		a.until("la petición", 15*time.Second, func() bool {
			for _, y := range x.foto().Notices {
				if y.Kind == "solicitud" {
					x.bien("POST", "/link/answer", map[string]any{"id": y.ID, "si": true}, nil)
					return true
				}
			}
			return false
		})
	}
	n.llega(ch, "termina", 30*time.Second, func(s suceso) bool {
		var x struct {
			Va    bool
			Steps []struct {
				Phase string `json:"fase"`
			} `json:"pasos"`
		}
		json.Unmarshal([]byte(s.dato), &x)
		return s.tipo == "link.update" && !x.Va && len(x.Steps) == 2 && x.Steps[0].Phase == "hecho" && x.Steps[1].Phase == "hecho"
	})
	for _, e := range c.eq {
		e.until("se ven todos desde "+e.nombre, 10*time.Second, func() bool { return len(e.maquinas()) == 3 && !strings.Contains(e.trun("status").out, "sin conexión") })
	}
	// Dos avisos: el de vinculado y uno más. Cerrado el primero, sale el segundo.
	os.WriteFile(filepath.Join(b.home, "config.toml"), []byte("[admision\n"), 0o600)
	var before []struct {
		ID       string
		Kind     string `json:"tipo"`
		TextLine string `json:"texto"`
	}
	b.until("dos avisos", 8*time.Second, func() bool { before = m.foto().Notices; return len(before) >= 2 })
	if before[0].Kind != "vinculado" {
		t.Errorf("%+v", before)
	}
	m.bien("POST", "/notices/"+url.PathEscape(before[0].ID)+"/close", nil, nil)
	for range 2 {
		// Sin contarlos: detrás puede haber uno pasajero, como el de ir por Tailscale.
		if y := m.foto().Notices; len(y) == 0 || y[0].ID != before[1].ID {
			t.Errorf("tras cerrarlo: %+v; antes: %+v", y, before)
		}
		b.apagar() // tampoco vuelve al reiniciar
		b.trun("status")
		b.until("vuelve el panel", 10*time.Second, func() bool { return m.responde() })
	}
}

func (n *navegador) responde() bool {
	r := n.peticion("GET", "/api/status", nil)
	r.Header.Set("X-Trun-Sesion", n.llave)
	x, err := http.DefaultClient.Do(r)
	if err != nil {
		return false
	}
	x.Body.Close()
	return x.StatusCode == 200
}

// CA-13: la sesión sigue valiendo cuando trund vuelve.
func TestPanelVuelve(t *testing.T) {
	t.Parallel()
	c := nuevaCasa(t, "a")
	a := c.eq["a"]
	n := a.panel()
	ch := n.sucesos()
	n.llega(ch, "conecta", 5*time.Second, func(s suceso) bool { return s.tipo == "estado" })
	a.apagar()
	for cierra := time.After(5 * time.Second); ; {
		select {
		case _, ok := <-ch:
			if ok {
				continue
			}
		case <-cierra:
			t.Fatal("la conexión no se corta")
		}
		break
	}
	a.trun("status")
	a.until("la sesión vale", 10*time.Second, n.responde)
}

// CA-11 y CA-23: los ajustes valen en todos al momento; uno imposible no se guarda; y nada
// se borra por guardar menos días hasta que lo confirma una persona.
func TestPanelAjustes(t *testing.T) {
	t.Parallel()
	c := nuevaCasa(t, "a", "b")
	a, b := c.eq["a"], c.eq["b"]
	for i, e := range []*pc{a, b, b} { // salidas de hace 90 días, y de hace 5
		e.trun("sh", "-c", "echo hola").es(t, "un trabajo", 0)
		_ = i
	}
	vieja := func(e *pc, id, dias int) string {
		f := filepath.Join(e.home, "logs", fmt.Sprintf("%d.log", id))
		x := time.Now().AddDate(0, 0, -dias)
		if err := os.Chtimes(f, x, x); err != nil {
			t.Fatal(err)
		}
		return f
	}
	esta := func(f string) bool { _, err := os.Stat(f); return err == nil }
	b.trun("config", "set", "limpieza.log_ttl_days", "120").es(t, "b guarda más", 0)
	a5, b5, b90 := vieja(a, 1, 5), vieja(b, 1, 5), vieja(b, 2, 90)
	c.vincula("a", "b")
	n, m := a.panel(), b.panel()
	kb := n.key("b")
	limpieza := func(p *navegador, k string) *struct {
		Uses    [2]int  `json:"usa"`
		Asks    *[2]int `json:"pide"`
		Outputs int     `json:"salidas"`
	} {
		for _, e := range p.foto().Peers {
			if e.Key == k {
				return e.Cleanup
			}
		}
		return nil
	}
	b.until("b espera a que se confirme", 8*time.Second, func() bool {
		l := limpieza(m, kb)
		return l != nil && l.Asks != nil && l.Asks[0] == 7 && l.Uses[0] == 120 && l.Outputs == 1
	})
	reinicia := func() {
		b.apagar()
		b.trun("status")
		b.until("vuelve", 10*time.Second, m.responde)
		time.Sleep(300 * time.Millisecond)
	}
	reinicia()
	if !esta(b90) {
		t.Fatal("al vincularse se borró lo de 90 días")
	}
	ajusta := func(p *navegador, kv ...string) (int, string) {
		x := map[string]string{}
		for i := 0; i < len(kv); i += 2 {
			x[kv[i]] = kv[i+1]
		}
		var s string
		return p.pide("PATCH", "/config", map[string]any{"ajustes": x}, &s), s
	}
	// Escribir 14 no pasa por 1: el panel solo manda el valor entero, y subir no pregunta.
	if cod, s := ajusta(n, "dias_salidas", "14"); cod != 204 {
		t.Errorf("14: %d %s", cod, s)
	}
	// Bajar a 3 sin confirmar queda pendiente; con el segundo clic, se borra.
	var x struct {
		Outputs int  `json:"salidas"`
		Peers   int  `json:"equipos"`
		Removal bool `json:"baja"`
	}
	n.bien("GET", "/cleanup?salidas=3&copias=30", nil, &x)
	if x.Outputs != 3 || x.Peers != 2 || !x.Removal {
		t.Errorf("se borrarían %+v", x)
	}
	r := a.agente(".", "config", "set", "limpieza.log_ttl_days", "3")
	r.es(t, "un agente lo baja", 0)
	time.Sleep(time.Second)
	reinicia()
	if !esta(a5) || !esta(b5) || !esta(b90) {
		t.Fatalf("se borró sin confirmar: %v %v %v", esta(a5), esta(b5), esta(b90))
	}
	var s string
	if cod := n.pide("POST", "/cleanup", map[string]any{"si": true, "dias": []int{5, 30}}, &s); cod == 204 || !strings.Contains(s, "han cambiado") {
		t.Errorf("confirma otros días de los que se piden: %d %s", cod, s)
	}
	n.bien("POST", "/cleanup", map[string]any{"si": true, "dias": []int{3, 30}}, nil)
	a.until("ahora sí", 10*time.Second, func() bool { return !esta(a5) && !esta(b5) && !esta(b90) })

	// Imposibles.
	for _, kv := range [][]string{{"cpu", "[20, 50]"}, {"cpu", "[150, 70]"}, {"pausa_s", "-1"}, {"dias_salidas", "0"}, {"dias_salidas", "400"}, {"noexiste", "1"}} {
		if cod, s := ajusta(n, kv...); cod != 400 || s == "" {
			t.Errorf("%v: %d %s", kv, cod, s)
		}
	}
	valor := func(e *pc, k string) string { return strings.TrimSpace(e.trun("config", "get", k).out) }
	en := func(what, k, v string) {
		t.Helper()
		for _, e := range c.eq {
			e.until(what+" en "+e.nombre, 8*time.Second, func() bool { return valor(e, k) == v })
		}
	}
	// Los dos límites a la vez, desde el panel; desde `config set`; y a mano.
	if cod, s := ajusta(n, "cpu", "[60, 40]"); cod != 204 {
		t.Fatalf("cpu: %d %s", cod, s)
	}
	en("cpu desde el panel", "admision.cpu_high", "60")
	en("cpu desde el panel", "admision.cpu_low", "40")
	b.trun("config", "set", "admision.cpu_high", "90").es(t, "config set", 0)
	en("config set", "admision.cpu_high", "90")
	ruta := filepath.Join(a.home, "config.toml")
	bueno := lee(ruta)
	os.WriteFile(ruta, []byte(strings.Replace(bueno, "cpu_high = 90", "cpu_high = 95", 1)), 0o600)
	en("a mano", "admision.cpu_high", "95")
	bueno = lee(ruta)
	// Vacío, roto o borrado: nadie cambia nada, y se avisa.
	for _, mal := range []string{"", "[admision]\ncpu_high = = 3\n", "-"} {
		if mal == "-" {
			os.Remove(ruta)
		} else {
			os.WriteFile(ruta, []byte(mal), 0o600)
		}
		a.until("se avisa", 8*time.Second, func() bool { return n.foto().Config != "" })
		if s := n.foto().Config; strings.Contains(mal, "=") && !strings.Contains(s, "línea 2") {
			t.Errorf("no dice dónde: %q", s)
		}
		a.apagar()
		a.trun("status")
		a.until("vuelve", 10*time.Second, n.responde)
		if v := valor(b, "admision.cpu_high"); v != "95" || n.foto().Settings["cpu"] != "[95,40]" && n.foto().Settings["cpu"] != "[95, 40]" {
			t.Errorf("con %q: b tiene %s y a %s", mal, v, n.foto().Settings["cpu"])
		}
		os.WriteFile(ruta, []byte(bueno), 0o600)
		a.until("se arregla", 8*time.Second, func() bool { return n.foto().Config == "" })
	}
}

// CA-23: lo que confirmó una persona vale para esa bajada, y no para otra que venga después.
func TestPanelConfirmacionVieja(t *testing.T) {
	ajusta := func(n *navegador, confirma bool, dias string) {
		n.t.Helper()
		x := map[string]any{"ajustes": map[string]string{"dias_salidas": dias}}
		if v, _ := strconv.Atoi(dias); confirma {
			x["dias"] = []int{v, 0}
		}
		n.bien("PATCH", "/config", x, nil)
	}
	vieja := func(t *testing.T, e *pc) (esta func() bool) {
		f := filepath.Join(e.home, "logs", "1.log")
		x := time.Now().AddDate(0, 0, -20)
		if err := os.Chtimes(f, x, x); err != nil {
			t.Fatal(err)
		}
		return func() bool { _, err := os.Stat(f); return err == nil }
	}
	guarda := func(e *pc, dias string) {
		e.t.Helper()
		e.until(dias+" en "+e.nombre, 8*time.Second, func() bool { return strings.TrimSpace(e.trun("config", "get", "limpieza.log_ttl_days").out) == dias })
	}
	waits := func(n *navegador, k string, dias int) func() bool {
		return func() bool {
			return slices.ContainsFunc(n.foto().Peers, func(m equipoPanel) bool {
				return m.Key == k && m.Cleanup != nil && m.Cleanup.Asks != nil && m.Cleanup.Asks[0] == dias
			})
		}
	}
	t.Run("al vincular", func(t *testing.T) {
		t.Parallel()
		c := nuevaCasa(t, "a", "b", "c")
		c.vincula("a", "b")
		a, b := c.eq["a"], c.eq["b"]
		a.trun("true")
		b.trun("true")
		n := a.panel()
		ajusta(n, true, "3")
		ajusta(c.eq["c"].panel(), true, "3")
		guarda(b, "3")
		ajusta(n, false, "90")
		guarda(b, "90")
		time.Sleep(time.Second)
		ea, eb, kb := vieja(t, a), vieja(t, b), n.key("b")
		a.agente(".", "config", "set", "limpieza.log_ttl_days", "7").es(t, "agente", 0)
		a.until("queda pendiente", 8*time.Second, waits(n, kb, 7))
		c.vincula("a", "c")
		time.Sleep(3 * time.Second)
		if !ea() || !eb() {
			t.Errorf("borradas sin confirmar: a %v, b %v", !ea(), !eb())
		}
	})
	t.Run("los mismos días", func(t *testing.T) {
		t.Parallel()
		a := nuevaCasa(t, "a").eq["a"]
		a.trun("true")
		n := a.panel()
		ajusta(n, true, "3")
		ajusta(n, false, "90")
		guarda(a, "90")
		time.Sleep(time.Second)
		ea := vieja(t, a)
		a.agente(".", "config", "set", "limpieza.log_ttl_days", "3").es(t, "agente", 0)
		a.until("queda pendiente", 8*time.Second, waits(n, n.key("a"), 3))
		// Quien confirma otro ajuste no confirma este, que no ha visto.
		var s string
		if cod := n.pide("PATCH", "/config", map[string]any{"ajustes": map[string]string{"dias_copias": "20"}, "dias": []int{90, 20}}, &s); cod == 204 || !strings.Contains(s, "han cambiado") {
			t.Errorf("confirma lo que no se ha visto: %d %s", cod, s)
		}
		if x := n.foto().Settings["dias_copias"]; x != "30" {
			t.Errorf("dice que no, y guarda %s", x)
		}
		n.bien("PATCH", "/config", map[string]any{"ajustes": map[string]string{"dias_copias": "20"}, "dias": []int{0, 20}}, nil)
		a.until("solo el que ha visto", 5*time.Second, func() bool { return n.foto().Peers[0].Cleanup.Uses == [2]int{90, 20} })
		time.Sleep(2 * time.Second)
		if !ea() {
			t.Error("borrada sin confirmar")
		}
		ajusta(n, true, "3")
		a.until("confirmado", 5*time.Second, func() bool { l := n.foto().Peers[0].Cleanup; return l.Uses[0] == 3 && l.Asks == nil })
	})
	// Se confirma en b, sin conexión, mientras a mete en el grupo a c, que guarda más.
	t.Run("entra otro", func(t *testing.T) {
		t.Parallel()
		c := nuevaCasa(t, "a", "b", "c")
		c.vincula("a", "b")
		a, b, z := c.eq["a"], c.eq["b"], c.eq["c"]
		z.trun("config", "set", "limpieza.log_ttl_days", "90").es(t, "c", 0)
		z.trun("true")
		time.Sleep(time.Second)
		ez, m := vieja(t, z), b.panel()
		a.agente(".", "config", "set", "limpieza.log_ttl_days", "30").es(t, "30", 0)
		a.agente(".", "config", "set", "limpieza.log_ttl_days", "7").es(t, "7", 0)
		b.until("llega", 8*time.Second, func() bool { return m.foto().Settings["dias_salidas"] == "7" })
		a.apagar()
		ajusta(m, true, "7")
		ajusta(m, true, "7")
		b.apagar()
		a.trun("status")
		c.vincula("a", "c")
		b.trun("status")
		n := a.panel()
		a.until("vuelve b, y c espera a una persona", 20*time.Second, func() bool { return a.otra("b").State != "caida" && waits(n, n.key("c"), 7)() })
		time.Sleep(3 * time.Second)
		if !ez() {
			t.Error("borrada sin que nadie viera lo de c")
		}
	})
	t.Run("apagado", func(t *testing.T) {
		t.Parallel()
		c := nuevaCasa(t, "a", "b")
		c.vincula("a", "b")
		a, b := c.eq["a"], c.eq["b"]
		b.trun("true")
		n := a.panel()
		ajusta(n, false, "90")
		guarda(b, "90")
		time.Sleep(time.Second)
		eb, kb := vieja(t, b), n.key("b")
		b.apagar()
		a.until("caída", 20*time.Second, func() bool { return a.otra("b").State == "caida" })
		ajusta(n, true, "3")
		a.until("ya no espera a nadie", 5*time.Second, func() bool {
			return !slices.ContainsFunc(n.foto().Peers, func(m equipoPanel) bool { return m.Cleanup.Asks != nil || m.Cleanup.Uses[0] != 3 })
		})
		ajusta(n, false, "90")
		a.agente(".", "config", "set", "limpieza.log_ttl_days", "7").es(t, "agente", 0)
		b.trun("status")
		a.until("vuelve y espera", 20*time.Second, waits(n, kb, 7))
		time.Sleep(2 * time.Second)
		if !eb() {
			t.Error("borrada sin confirmar")
		}
	})
}

// CA-11: con config.toml borrado, cambiar un ajuste no devuelve los demás a los de fábrica.
func TestPanelConfigBorrado(t *testing.T) {
	for nombre, cambia := range map[string]func(a, b *pc, n *navegador){
		"config set": func(a, _ *pc, _ *navegador) { a.trun("config", "set", "admision.admit_spacing_s", "2") },
		"panel": func(_, _ *pc, n *navegador) {
			n.bien("PATCH", "/config", map[string]any{"ajustes": map[string]string{"pausa_s": "2"}}, nil)
		},
		"otro equipo y reinicio": func(a, b *pc, _ *navegador) {
			b.trun("config", "set", "admision.admit_spacing_s", "2")
			a.until("rehecho", 8*time.Second, func() bool { _, err := os.Stat(filepath.Join(a.home, "config.toml")); return err == nil })
			a.apagar()
			a.trun("status")
		},
	} {
		t.Run(nombre, func(t *testing.T) {
			t.Parallel()
			c := nuevaCasa(t, "a", "b")
			c.vincula("a", "b")
			a, b := c.eq["a"], c.eq["b"]
			valor := func(e *pc, k string) string { return strings.TrimSpace(e.trun("config", "get", k).out) }
			for _, kv := range [][2]string{{"admision.cpu_low", "40"}, {"admision.cpu_high", "60"}, {"limpieza.log_ttl_days", "90"}} {
				a.trun("config", "set", kv[0], kv[1]).es(t, kv[0], 0)
			}
			b.until("llegan", 8*time.Second, func() bool { return valor(b, "admision.cpu_high") == "60" && valor(b, "limpieza.log_ttl_days") == "90" })
			n, puerto := a.panel(), valor(a, "panel.puerto")
			os.Remove(filepath.Join(a.home, "config.toml"))
			a.until("se avisa", 8*time.Second, func() bool { return n.foto().Config != "" })
			cambia(a, b, n)
			for _, e := range []*pc{a, b} {
				e.until("la pausa llega", 10*time.Second, func() bool { return valor(e, "admision.admit_spacing_s") == "2" })
			}
			a.until("sigue el panel", 10*time.Second, func() bool { return n.responde() && n.foto().Config == "" })
			for _, e := range []*pc{a, b} {
				if x := []string{valor(e, "admision.cpu_high"), valor(e, "admision.cpu_low"), valor(e, "limpieza.log_ttl_days")}; !slices.Equal(x, []string{"60", "40", "90"}) {
					t.Errorf("en %s han cambiado: %v", e.nombre, x)
				}
			}
			if p := valor(a, "panel.puerto"); p != puerto {
				t.Errorf("el puerto era %s y es %s", puerto, p)
			}
		})
	}
}

// CA-22: un corte sigue en su equipo aunque cambie de nombre y otro tome el que tenía.
func TestPanelCorteYNombres(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b", "c")
	n := a.panel()
	kb, kc := n.key("b"), n.key("c")
	q := t.TempDir()
	a.project("api", map[string]string{"pytest.sh": lento(q, "c")})
	x := a.en("api", "--cores", "1", "pytest")
	if err := x.Start(); err != nil {
		t.Fatal(err)
	}
	apuntados(a.banco, filepath.Join(q, "b"))
	c.eq["b"].apagar()
	x.Wait()
	barras := func(what string) {
		t.Helper()
		var r struct {
			Peers map[string][]struct {
				State string `json:"estado"`
				After string `json:"despues"`
			} `json:"equipos"`
		}
		n.bien("GET", "/timeline?minutes=60", nil, &r)
		if b, c := r.Peers[kb], r.Peers[kc]; len(b) != 1 || b[0].State != "cortado" || len(c) != 1 || c[0].State != "ok" {
			t.Errorf("%s: b %+v, c %+v", what, b, c)
		}
	}
	barras("antes")
	n.bien("POST", "/machines/"+kb+"/rename", map[string]string{"nombre": "viejo"}, nil)
	n.bien("POST", "/machines/"+kc+"/rename", map[string]string{"nombre": "b"}, nil)
	barras("con los nombres cambiados")
}

// CA-12: el aviso de Claude Code se pone en cada carpeta, una vez, sin tocar otros; donde no
// hay Claude Code no se crea nada; y quitarlo lo deja como estaba.
func TestPanelAvisoClaude(t *testing.T) {
	t.Parallel()
	c := nuevaCasa(t, "a", "b", "c")
	a, b := c.eq["a"], c.eq["b"]
	casa := func(e *pc) string { return filepath.Join(e.home, "casa") }
	otra := filepath.Join(casa(a), ".claude-work")
	mio := `{"model":"x","hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"mi-aviso"}]}]}}` + "\n"
	fs := []string{filepath.Join(casa(a), ".claude", "settings.json"), filepath.Join(otra, "settings.json"), filepath.Join(casa(b), ".claude", "settings.json")}
	for _, f := range fs {
		a.escribir(f, mio)
	}
	for _, f := range []string{".profile", ".zshrc", ".zshenv", ".bash_profile"} { // el terminal de a usa otra carpeta
		a.escribir(filepath.Join(casa(a), f), "export CLAUDE_CONFIG_DIR="+otra+"\n")
	}
	c.vincula("a", "b", "c")
	n := a.panel()
	carpetas := func(k string) (int, int) {
		for _, e := range n.foto().Peers {
			if e.Name == k {
				return e.Claude.WithNotice, e.Claude.Folders
			}
		}
		return -1, -1
	}
	son := func(k string, con, de int) func() bool {
		return func() bool { x, y := carpetas(k); return x == con && y == de }
	}
	a.until("se ven las carpetas", 40*time.Second, func() bool { return son("a", 0, 2)() && son("b", 0, 1)() && son("c", 0, 0)() })
	for range 2 {
		n.bien("POST", "/hook", map[string]any{"si": true}, nil)
	}
	for _, f := range fs {
		if s := lee(f); strings.Count(s, "trun hook")+strings.Count(s, "trun\\\" hook") != 1 && strings.Count(s, " hook") != 1 || !strings.Contains(s, "mi-aviso") || !strings.Contains(s, `"model"`) {
			t.Errorf("%s: %s", f, s)
		}
		if g, _ := filepath.Glob(f + "*"); len(g) < 2 {
			t.Errorf("sin copia de seguridad de %s", f)
		}
	}
	if _, err := os.Stat(filepath.Join(casa(c.eq["c"]), ".claude")); err == nil {
		t.Error("se ha creado Claude Code donde no estaba")
	}
	a.until("se cuentan", 10*time.Second, func() bool { return son("a", 2, 2)() && son("b", 1, 1)() })
	n.bien("POST", "/hook", map[string]any{"si": false}, nil)
	for _, f := range fs {
		var x, y any
		json.Unmarshal([]byte(lee(f)), &x)
		json.Unmarshal([]byte(mio), &y)
		if p, _ := json.Marshal(x); string(p) != func() string { q, _ := json.Marshal(y); return string(q) }() {
			t.Errorf("no queda como estaba: %s", lee(f))
		}
	}
}

// CA-16: de un equipo que se va queda su resumen, y las cifras no cambian.
func TestPanelSinConexion(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b")
	b := c.eq["b"]
	n := a.panel()
	kb := n.key("b")
	b.lanza("cosas", "--local", "sh", "-c", "echo hola; exit 3").es(t, "en b", 3)
	a.lanza("cosas", "--local", "true").es(t, "en a", 0)
	a.until("llega el resumen", 5*time.Second, func() bool { return len(n.terminados("")) == 2 })
	var before, luego string
	n.bien("GET", "/stats", nil, nil)
	n.pide("GET", "/stats", nil, &before)
	b.apagar()
	a.until("se ve que no está", 15*time.Second, func() bool {
		for _, e := range n.foto().Peers {
			if e.Key == kb {
				return e.State == "caida"
			}
		}
		return false
	})
	if n.pide("GET", "/stats", nil, &luego); luego != before {
		t.Errorf("las cifras cambian:\n%s\n%s", before, luego)
	}
	x := n.trabajo(kb, 1)
	if x.NoOutput != "sin_conexion" || x.Exit == nil || *x.Exit != 3 || !x.Bad || !strings.Contains(x.NoRelaunch, "b") {
		t.Errorf("%+v", x)
	}
	var s string
	if cod := n.pide("GET", "/jobs/"+kb+"/1/log", nil, &s); cod != 503 {
		t.Errorf("la salida: %d %s", cod, s)
	}
	n.bien("POST", "/machines/"+kb+"/rename", map[string]string{"nombre": "viejo"}, nil) // su historial sigue siendo suyo
	if y := n.trabajo(kb, 1); y.ID != 1 || y.Exit == nil || *y.Exit != 3 {
		t.Errorf("tras cambiarle el nombre: %+v", y)
	}
}

// CA-21: una salida enorme se abre enseguida y se descarga entera.
func TestPanelSalidaEnorme(t *testing.T) {
	t.Parallel()
	c := nuevaCasa(t, "a")
	a := c.eq["a"]
	const mb = 199 // más de 200, trun corta el registro
	linea := strings.Repeat("x", 99) + "\n"
	a.escribir(filepath.Join(a.dir, "m.txt"), strings.Repeat(linea, 1<<20/100+1))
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
	n.trabajo(ka, 1)
	var s struct {
		TextLine string `json:"texto"`
		Lines    int    `json:"lineas"`
	}
	n.bien("GET", "/jobs/"+ka+"/1/log", nil, &s)
	if d := time.Since(t0); d > 2*time.Second || !strings.HasSuffix(s.TextLine, "final") || s.Lines != mb*(1<<20/100+1)+1 {
		t.Errorf("tarda %s, %d líneas", d, s.Lines)
	}
	var d struct {
		Path string `json:"ruta"`
	}
	n.bien("POST", "/jobs/"+ka+"/1/download", nil, &d)
	r, err := http.Get(n.raiz + d.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if k, err := io.Copy(io.Discard, r.Body); err != nil || k != st.Size() {
		t.Errorf("bajan %d de %d: %v", k, st.Size(), err)
	}
}

// La salida en directo llega entera, línea a línea, a dos pestañas a la vez.
func TestPanelEnDirecto(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b")
	b, n := c.eq["b"], a.panel()
	kb := n.key("b")
	paso := filepath.Join(t.TempDir(), "sigue")
	x := b.en("cosas", "--local", "sh", "-c", "echo uno; while [ ! -f "+paso+" ]; do sleep 0.1; done; echo dos; printf tres")
	x.Start()
	defer x.Process.Signal(syscall.SIGTERM)
	var w sync.WaitGroup
	a.until("corre", 10*time.Second, func() bool { return len(n.foto().Jobs) == 1 && n.foto().Jobs[0].State == "ejecutando" })
	for range 2 {
		ch := n.sucesos()
		var hola struct {
			Connection string `json:"conexion"`
		}
		json.Unmarshal([]byte(n.llega(ch, "hola", 5*time.Second, func(s suceso) bool { return s.tipo == "hola" }).dato), &hola)
		n.bien("POST", "/events/"+hola.Connection+"/follow", map[string]any{"n": "x", "equipo": kb, "id": 1, "desde": 0}, nil)
		primera := make(chan struct{})
		w.Go(func() {
			todo, listo := "", false
			for s := range ch {
				var t1 struct {
					TextLine string `json:"texto"`
					Rest     string `json:"resto"`
					Lines    int    `json:"lineas"`
					Ends     bool   `json:"termina"`
				}
				if s.tipo != "job.output" || json.Unmarshal([]byte(s.dato), &t1) != nil {
					continue
				}
				if t1.Lines > 0 {
					todo += t1.TextLine + "\n"
				}
				if todo == "uno\n" && !listo {
					listo = true
					close(primera)
				}
				if t1.Ends {
					if todo += t1.Rest; todo != "uno\ndos\ntres" {
						t.Errorf("llega %q", todo)
					}
					return
				}
			}
		})
		select {
		case <-primera:
		case <-time.After(10 * time.Second):
			t.Fatal("no llega la primera línea mientras corre")
		}
	}
	a.escribir(paso, "")
	w.Wait()
	x.Wait()
}

// CA-11: un config.toml escrito con «admision.cpu_high = …» se cambia sin estropearlo, y uno
// que trun no sabe cambiar se queda como está. Y el aviso de que faltaba se quita solo.
func TestPanelConfigDeOtraForma(t *testing.T) {
	t.Parallel()
	c := nuevaCasa(t, "a", "b")
	c.vincula("a", "b")
	a, b := c.eq["a"], c.eq["b"]
	n, f := a.panel(), filepath.Join(a.home, "config.toml")
	_, panel, _ := strings.Cut(lee(f), "[panel]")
	a.escribir(f, "admision.cpu_high = 90 # tope\nadmision.cpu_low = 80\nadmision.presupuesto = 3\n[panel]"+panel)
	a.until("se lee", 8*time.Second, func() bool { return n.foto().Settings["cpu"] == "[90,80]" })
	n.bien("PATCH", "/config", map[string]any{"ajustes": map[string]string{"pausa_s": "3", "cpu": "[91, 80]"}}, nil)
	a.until("se cambia", 5*time.Second, func() bool {
		x := lee(f)
		return strings.Contains(x, "admision.cpu_high = 91") && strings.Contains(x, "# tope") && strings.Contains(x, "admision.admit_spacing_s = 3")
	})
	time.Sleep(3 * time.Second)
	if x := n.foto(); x.Config != "" || x.Settings["pausa_s"] != "3" {
		t.Errorf("queda %q %v\n%s", x.Config, x.Settings, lee(f))
	}
	raro := "admision = { cpu_high = 92, cpu_low = 80, presupuesto = 3, admit_spacing_s = 3 }\n[panel]" + panel
	a.escribir(f, raro)
	a.until("se lee", 8*time.Second, func() bool { return n.foto().Settings["cpu"] == "[92,80]" })
	n.bien("PATCH", "/config", map[string]any{"ajustes": map[string]string{"pausa_s": "4"}}, nil)
	b.until("vale igual", 5*time.Second, func() bool { return b.panel().foto().Settings["pausa_s"] == "4" })
	if v := strings.TrimSpace(a.trun("config", "get", "admision.admit_spacing_s").out); v != "4" || lee(f) != raro {
		t.Errorf("en uso %s\n%s", v, lee(f))
	}
	// Lo que se cambia en el otro vale aquí igual, y al reiniciarse no vuelve lo del fichero.
	m := b.panel()
	m.bien("PATCH", "/config", map[string]any{"ajustes": map[string]string{"pausa_s": "5", "cpu": "[60,40]"}}, nil)
	a.until("vale en los dos", 8*time.Second, func() bool { return n.foto().Settings["cpu"] == "[60,40]" })
	a.apagar()
	a.trun("status")
	a.until("vuelven a verse", 20*time.Second, func() bool { return n.responde() && a.otra("b").State != "caida" })
	time.Sleep(3 * time.Second)
	for _, x := range []fotoPanel{n.foto(), m.foto()} {
		if x.Settings["cpu"] != "[60,40]" || x.Settings["pausa_s"] != "5" || lee(f) != raro {
			t.Errorf("al reiniciar: %v\n%s", x.Settings, lee(f))
		}
	}
	n.bien("PATCH", "/config", map[string]any{"ajustes": map[string]string{"cpu": "[92,80]"}}, nil) // lo que ya dice el fichero
	b.until("también se puede volver a eso", 5*time.Second, func() bool { return m.foto().Settings["cpu"] == "[92,80]" })
	a.escribir(f, strings.Replace(raro, "= 92", "= 93", 1))
	b.until("y lo que alguien cambia ahí, sí llega", 8*time.Second, func() bool { x := m.foto().Settings; return x["cpu"] == "[93,80]" && x["pausa_s"] == "5" })
	os.Remove(f)
	a.until("se avisa", 8*time.Second, func() bool { return n.foto().Config != "" })
	b.trun("config", "set", "admision.admit_spacing_s", "2").es(t, "un cambio en b", 0)
	a.until("se quita", 8*time.Second, func() bool { return n.foto().Config == "" && n.foto().Settings["pausa_s"] == "2" })
}

// CA-11: con una errata en config.toml, lo que se cambia en otro equipo no se pierde al
// corregirla, aunque trun no sepa qué decía antes el fichero ni quede su grupo.json.
func TestPanelErrataYSinMemoria(t *testing.T) {
	t.Parallel()
	c := nuevaCasa(t, "a", "b", "z")
	c.vincula("a", "b")
	a, b := c.eq["a"], c.eq["b"]
	n, m, f := a.panel(), b.panel(), filepath.Join(a.home, "config.toml")
	conErrata := func(missing string) {
		t.Helper()
		a.apagar()
		if err := os.Remove(filepath.Join(a.home, missing)); err != nil {
			t.Fatal(err)
		}
		a.escribir(f, lee(f)+"\n[esto no\n")
		a.trun("status")
		a.until("avisa", 15*time.Second, func() bool { return n.responde() && n.foto().Config != "" })
	}
	corrige := func() {
		t.Helper()
		a.escribir(f, strings.Replace(lee(f), "\n[esto no\n", "", 1))
		a.until("se arregla", 8*time.Second, func() bool { return n.foto().Config == "" })
		time.Sleep(2 * time.Second)
	}
	estan := func(what string, xs ...fotoPanel) {
		t.Helper()
		for _, x := range xs {
			if x.Settings["cpu"] != "[60,40]" || x.Settings["pausa_s"] != "7" {
				t.Errorf("%s: %v", what, x.Settings)
			}
		}
	}
	a.until("se apunta lo leído", 5*time.Second, func() bool { _, err := os.Stat(filepath.Join(a.home, "config.leida.json")); return err == nil })
	conErrata("config.leida.json")
	b.until("se ven", 20*time.Second, func() bool { return b.otra("a").State != "caida" })
	m.bien("PATCH", "/config", map[string]any{"ajustes": map[string]string{"cpu": "[60,40]", "pausa_s": "7"}}, nil)
	a.until("vale en a", 8*time.Second, func() bool { return n.foto().Settings["pausa_s"] == "7" })
	corrige()
	estan("vuelve lo del fichero", n.foto(), m.foto())

	conErrata("grupo.json")
	corrige()
	estan("al perder el grupo", n.foto())
	b.apagar()
	c.vincula("a", "z") // que nunca ha cambiado nada: mandan los de a
	a.until("llegan", 8*time.Second, func() bool { return c.eq["z"].panel().foto().Settings["pausa_s"] == "7" })
	estan("al vincularse", n.foto(), c.eq["z"].panel().foto())
}

// Dos equipos cambian ajustes a la vez: ninguno se pierde, y menos si se ha dicho «ya aplicado».
func TestPanelAjustesALaVez(t *testing.T) {
	t.Parallel()
	c := nuevaCasa(t, "a", "b")
	c.vincula("a", "b")
	a, b := c.eq["a"], c.eq["b"]
	n, m := a.panel(), b.panel()
	for i := 1; i <= 15; i++ {
		cpu, pausa := fmt.Sprintf("[%d,40]", 50+i), fmt.Sprint(i)
		hecho := make(chan struct{})
		go func() {
			defer close(hecho)
			a.trun("config", "set", "admision.admit_spacing_s", pausa)
		}()
		time.Sleep(time.Duration(i*3) * time.Millisecond)
		m.bien("PATCH", "/config", map[string]any{"ajustes": map[string]string{"cpu": cpu}}, nil)
		<-hecho
		a.until("valen los dos", 5*time.Second, func() bool {
			x, y := n.foto().Settings, m.foto().Settings
			return x["cpu"] == cpu && y["cpu"] == cpu && x["pausa_s"] == pausa && y["pausa_s"] == pausa
		})
	}
}

// R-3: un script que corría en otro equipo cuando se paró trund consta como se le dijo a la
// persona, cortado, y no como cancelado.
func TestPanelCortadoAlParar(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b")
	n, m := a.panel(), c.eq["b"].panel()
	ya := filepath.Join(t.TempDir(), "ya")
	a.escribir(filepath.Join(a.dir, "lento", "x.sh"), "touch "+ya+"; sleep 60\n") // en el comando no: una ruta de fuera no sale
	x := a.en("lento", "--host", "b", "--cores", "1", "sh", "x.sh")
	if err := x.Start(); err != nil {
		t.Fatal(err)
	}
	a.until("corre", 10*time.Second, func() bool { ts := n.foto().Jobs; return len(ts) == 1 && ts[0].State == "ejecutando" })
	a.until("ha empezado allí", 10*time.Second, func() bool { _, err := os.Stat(ya); return err == nil }) // sin empezar, se relanzaría
	id, ka := n.foto().Jobs[0].ID, n.key("a")
	a.apagar()
	_ = x.Wait()
	if cod := x.ProcessState.ExitCode(); cod != 76 {
		t.Errorf("sale %d", cod)
	}
	a.trun("status")
	a.until("vuelve", 15*time.Second, n.responde)
	a.until("b lo ve", 15*time.Second, func() bool { return c.eq["b"].otra("a").State == "en_linea" })
	for _, q := range []*navegador{n, m} {
		a.until("consta cortado", 15*time.Second, func() bool { return q.trabajo(ka, id).State == "cortado" })
	}
	time.Sleep(6 * time.Second) // ya se han cerrado los que quedaron a medias
	if e := n.trabajo(ka, id).State; e != "cortado" {
		t.Errorf("acaba en %s", e)
	}
}

// R-3 y R-9: lo que está en marcha cuando trund se reinicia sigue, también lo relanzado
// desde el panel, y los demás equipos se enteran de cómo acabó y no de otra cosa.
func TestPanelReinicio(t *testing.T) {
	t.Parallel()
	c, a := reparto(t, "a", "b")
	b, q := c.eq["b"], t.TempDir()
	n, kb := a.panel(), ""
	kb = n.key("b")
	present := func(f string) string { return filepath.Join(q, f) }
	guion := "[ -f " + present("lento") + " ] && while [ ! -f " + present("fin") + " ]; do echo pasa; echo pasa >&2; echo x >> " + present("va") + "; sleep 0.1; done; exit 3"
	b.lanza("cosas", "--local", "sh", "-c", guion).es(t, "uno", 3)
	a.escribir(present("lento"), "")
	m := b.panel()
	var r struct{ ID int }
	m.bien("POST", "/jobs/"+kb+"/1/rerun", nil, &r)
	b.until("corre", 10*time.Second, func() bool { return lee(present("va")) != "" })
	b.apagar()
	b.trun("status")
	b.until("readoptado", 15*time.Second, func() bool { return len(b.estado().Running) == 1 })
	time.Sleep(7 * time.Second) // más de lo que trund espera a los que no vuelven
	before := len(lee(present("va")))
	b.until("sigue", 5*time.Second, func() bool { return len(lee(present("va"))) > before })
	if ts := n.terminados(""); len(ts) != 1 {
		t.Errorf("a da por acabado lo que sigue: %+v", ts)
	}
	a.escribir(present("fin"), "")
	a.until("a sabe cómo acabó", 10*time.Second, func() bool {
		return slices.ContainsFunc(n.terminados(""), func(x trabajoPanel) bool { return x.ID == r.ID && x.State == "fallido" })
	})
	corre := func() bool { ts := m.foto().Jobs; return len(ts) == 1 && ts[0].State == "ejecutando" }
	// Y el que no vuelve, porque se lo llevó un apagón, se cierra.
	os.Remove(present("fin"))
	x := b.en("cosas", "--local", "sh", "-c", guion)
	if err := x.Start(); err != nil {
		t.Fatal(err)
	}
	b.until("corre otra vez", 10*time.Second, corre)
	b.apagar()
	x.Process.Kill()
	a.escribir(present("fin"), "")
	_ = x.Wait()
	b.trun("status")
	a.until("se da por cancelado", 20*time.Second, func() bool {
		return slices.ContainsFunc(n.terminados(""), func(x trabajoPanel) bool { return x.ID == r.ID+1 && x.State == "cancelado" })
	})
	// Y el que acaba justo mientras trund no está, consta como acabó.
	os.Remove(present("fin"))
	x = b.en("cosas", "--local", "sh", "-c", guion)
	if err := x.Start(); err != nil {
		t.Fatal(err)
	}
	b.until("corre otra vez", 10*time.Second, corre)
	b.apagar()
	a.escribir(present("fin"), "")
	_ = x.Wait()
	b.trun("status")
	a.until("consta su código", 20*time.Second, func() bool {
		return slices.ContainsFunc(n.terminados(""), func(x trabajoPanel) bool { return x.ID == r.ID+2 && x.State == "fallido" })
	})
}

// R-22: quien pide la salida de un trabajo justo al volver trund, antes de que el trabajo se
// haya dado de alta otra vez, la sigue recibiendo.
func TestPanelSigueTrasReinicio(t *testing.T) {
	t.Parallel()
	a := nuevaCasa(t, "a").eq["a"]
	n, end := a.panel(), filepath.Join(t.TempDir(), "fin")
	a.until("tiene nombre", 5*time.Second, func() bool { return n.foto().Peers[0].Name == "a" })
	k := n.key("a")
	x := a.en("cosas", "--local", "sh", "-c", "while [ ! -f "+end+" ]; do echo linea; sleep 0.1; done; echo ULTIMA")
	if err := x.Start(); err != nil {
		t.Fatal(err)
	}
	a.until("corre", 10*time.Second, func() bool { return len(n.foto().Jobs) == 1 })
	a.apagar()
	go a.trun("status")
	a.until("responde", 15*time.Second, n.responde)
	ch := n.sucesos()
	var hola struct {
		Connection string `json:"conexion"`
	}
	_ = json.Unmarshal([]byte(n.llega(ch, "hola", 5*time.Second, func(s suceso) bool { return s.tipo == "hola" }).dato), &hola)
	n.bien("POST", "/events/"+hola.Connection+"/follow", map[string]any{"n": "x", "equipo": k, "id": 1, "desde": 0}, nil)
	limite, acaba := time.After(8*time.Second), false
	for !acaba {
		select {
		case s := <-ch:
			if s.tipo == "job.output" && strings.Contains(s.dato, `"termina":true`) {
				t.Fatal("dice que ha terminado, y sigue")
			}
		case <-limite:
			acaba = true
		}
	}
	a.escribir(end, "")
	_ = x.Wait()
	n.llega(ch, "el final", 10*time.Second, func(s suceso) bool { return s.tipo == "job.output" && strings.Contains(s.dato, `"termina":true`) })
}
