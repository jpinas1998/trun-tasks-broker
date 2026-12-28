package e2e

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Las pantallas de la 0004 en un Chrome de verdad, que se conduce por su protocolo de
// depuración a través de dos tuberías. Sin ninguno instalado, se saltan. TRUN_CHROME dice
// cuál usar, y TRUN_CAPTURAS, una carpeta donde dejar una imagen de cada pantalla.

func buscarChrome() string {
	if c := os.Getenv("TRUN_CHROME"); c != "" {
		return c
	}
	h, _ := os.UserHomeDir()
	for _, p := range []string{h + "/Library/Caches/ms-playwright/chromium_headless_shell-*/*/*headless*shell", h + "/.cache/ms-playwright/chromium_headless_shell-*/*/*headless*shell",
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "/Applications/Chromium.app/Contents/MacOS/Chromium"} {
		if fs, _ := filepath.Glob(p); len(fs) > 0 {
			return fs[len(fs)-1]
		}
	}
	for _, n := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"} {
		if p, err := exec.LookPath(n); err == nil {
			return p
		}
	}
	return ""
}

type chrome struct {
	t  *testing.T
	w  *os.File
	mu sync.Mutex
	n  int
	r  map[int]chan mensajeCDP
	ps map[string]*pestaña
}

type mensajeCDP struct {
	ID        int             `json:"id"`
	Method    string          `json:"method"`
	SessionID string          `json:"sessionId"`
	Params    json.RawMessage `json:"params"`
	Result    json.RawMessage `json:"result"`
	Error     *struct{ Message string }
}

func abrirChrome(t *testing.T) *chrome {
	t.Helper()
	bin := buscarChrome()
	if bin == "" {
		t.Skip("no hay ningún Chrome: se puede decir cuál con TRUN_CHROME")
	}
	perfil, err := os.MkdirTemp("", "trun-chrome")
	if err != nil {
		t.Fatal(err)
	}
	lee3, w, _ := os.Pipe()
	r, escribe4, _ := os.Pipe()
	x := exec.Command(bin, "--headless", "--remote-debugging-pipe", "--user-data-dir="+perfil, "--no-first-run", "--no-default-browser-check", "--disable-background-networking",
		"--disable-component-update", "--disable-sync", "--use-mock-keychain", "--password-store=basic", "--hide-scrollbars", "--no-sandbox", "about:blank")
	x.ExtraFiles = []*os.File{lee3, escribe4}
	if err := x.Start(); err != nil {
		t.Skipf("Chrome no arranca: %v", err)
	}
	lee3.Close()
	escribe4.Close()
	c := &chrome{t: t, w: w, r: map[int]chan mensajeCDP{}, ps: map[string]*pestaña{}}
	end := make(chan struct{})
	go func() {
		defer close(end)
		b := bufio.NewReaderSize(r, 1<<20)
		for {
			s, err := b.ReadBytes(0)
			if err != nil {
				return
			}
			var m mensajeCDP
			if json.Unmarshal(s[:len(s)-1], &m) != nil {
				continue
			}
			c.mu.Lock()
			ch, p := c.r[m.ID], c.ps[m.SessionID]
			delete(c.r, m.ID)
			c.mu.Unlock()
			if m.ID > 0 && ch != nil {
				ch <- m
			} else if p != nil {
				p.pasa(m)
			}
		}
	}()
	t.Cleanup(func() {
		w.Close()
		x.Process.Kill()
		x.Wait()
		<-end
		for range 20 { // sus procesos aún pueden estar escribiendo
			if os.RemoveAll(perfil) == nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	})
	return c
}

func (c *chrome) pide(sesion, metodo string, params any, v any) error {
	ch := make(chan mensajeCDP, 1)
	c.mu.Lock()
	c.n++
	c.r[c.n] = ch
	b, _ := json.Marshal(map[string]any{"id": c.n, "method": metodo, "params": params, "sessionId": sesion})
	if sesion == "" {
		b, _ = json.Marshal(map[string]any{"id": c.n, "method": metodo, "params": params})
	}
	_, err := c.w.Write(append(b, 0))
	c.mu.Unlock()
	if err != nil {
		return err
	}
	select {
	case m := <-ch:
		if m.Error != nil {
			return fmt.Errorf("%s: %s", metodo, m.Error.Message)
		}
		if v != nil {
			return json.Unmarshal(m.Result, v)
		}
		return nil
	case <-time.After(20 * time.Second):
		return fmt.Errorf("%s no contesta", metodo)
	}
}

type pestaña struct {
	t      *testing.T
	c      *chrome
	s, id  string
	raiz   string
	mu     sync.Mutex
	quejas []string // errores de la consola
	pide   []string // direcciones que ha pedido
}

func (p *pestaña) pasa(m mensajeCDP) {
	var x struct {
		Request          struct{ URL string }
		Entry            struct{ Level, Text, URL string }
		ExceptionDetails struct {
			Text      string
			Exception struct{ Description string }
		}
	}
	_ = json.Unmarshal(m.Params, &x)
	p.mu.Lock()
	defer p.mu.Unlock()
	switch m.Method {
	case "Network.requestWillBeSent":
		p.pide = append(p.pide, x.Request.URL)
	case "Runtime.exceptionThrown":
		p.quejas = append(p.quejas, x.ExceptionDetails.Text+" "+x.ExceptionDetails.Exception.Description)
	case "Log.entryAdded":
		if x.Entry.Level == "error" {
			p.quejas = append(p.quejas, x.Entry.Text+" "+x.Entry.URL)
		}
	}
}

func (p *pestaña) cdp(metodo string, params, v any) {
	p.t.Helper()
	if err := p.c.pide(p.s, metodo, params, v); err != nil {
		p.t.Fatal(err)
	}
}

type mm = map[string]any

// abre una pestaña del panel, ya con la sesión de n.
func (c *chrome) abre(n *navegador, ruta string, ancho int, claro bool) *pestaña {
	c.t.Helper()
	p := c.nueva(n.raiz, ancho, claro)
	p.cdp("Page.addScriptToEvaluateOnNewDocument", mm{"source": "localStorage.setItem('trun.llave', '" + n.llave + "')"}, nil)
	p.ir(ruta)
	return p
}

// nueva abre una pestaña en blanco.
func (c *chrome) nueva(raiz string, ancho int, claro bool) *pestaña {
	c.t.Helper()
	var x struct{ TargetID, SessionID string }
	if err := c.pide("", "Target.createTarget", mm{"url": "about:blank"}, &x); err != nil {
		c.t.Fatal(err)
	}
	p := &pestaña{t: c.t, c: c, id: x.TargetID, raiz: raiz}
	if err := c.pide("", "Target.attachToTarget", mm{"targetId": p.id, "flatten": true}, &x); err != nil {
		c.t.Fatal(err)
	}
	p.s = x.SessionID
	c.mu.Lock()
	c.ps[p.s] = p
	c.mu.Unlock()
	for _, d := range []string{"Page", "Runtime", "Log", "Network"} {
		p.cdp(d+".enable", mm{}, nil)
	}
	p.talla(ancho, 900)
	tema := "dark"
	if claro {
		tema = "light"
	}
	p.cdp("Emulation.setEmulatedMedia", mm{"features": []mm{{"name": "prefers-color-scheme", "value": tema}}}, nil)
	return p
}

func (p *pestaña) talla(ancho, alto int) {
	p.t.Helper()
	p.cdp("Emulation.setDeviceMetricsOverride", mm{"width": ancho, "height": alto, "deviceScaleFactor": 1, "mobile": false}, nil)
}

func (p *pestaña) ir(ruta string) {
	p.t.Helper()
	p.cdp("Page.navigate", mm{"url": p.raiz + ruta}, nil)
	p.until("carga "+ruta, "location.pathname + location.search === "+cita(ruta)+" && document.querySelector('main h1')?.textContent.trim() && document.fonts.status === 'loaded'")
}

func cita(s string) string { b, _ := json.Marshal(s); return string(b) }

// js da el valor de una expresión.
func (p *pestaña) js(what string, v any) {
	p.t.Helper()
	var r struct {
		Result           struct{ Value json.RawMessage }
		ExceptionDetails *struct{ Exception struct{ Description string } }
	}
	p.cdp("Runtime.evaluate", mm{"expression": "(async () => (" + what + "))()", "awaitPromise": true, "returnByValue": true}, &r)
	if r.ExceptionDetails != nil {
		p.t.Fatalf("%s\n%s", what, r.ExceptionDetails.Exception.Description)
	}
	if v != nil && len(r.Result.Value) > 0 {
		if err := json.Unmarshal(r.Result.Value, v); err != nil {
			p.t.Fatalf("%s: %v en %s", what, err, r.Result.Value)
		}
	}
}

func (p *pestaña) until(what, cond string) time.Duration {
	p.t.Helper()
	t0 := time.Now()
	for {
		var si bool
		p.js("!!("+cond+")", &si)
		if si {
			return time.Since(t0)
		}
		if time.Since(t0) > 15*time.Second {
			var s string
			p.js("document.body.innerText", &s)
			p.mu.Lock()
			defer p.mu.Unlock()
			p.t.Fatalf("%s: no ocurre\n%s\n%v", what, s, p.quejas)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (p *pestaña) dice(what string) {
	p.t.Helper()
	p.until("dice "+what, "document.body.innerText.includes("+cita(what)+")")
}

func (p *pestaña) tecla(k string) {
	p.t.Helper()
	x := map[string]mm{"Tab": {"windowsVirtualKeyCode": 9}, "Enter": {"windowsVirtualKeyCode": 13, "text": "\r"}, " ": {"windowsVirtualKeyCode": 32, "text": " "},
		"ArrowRight": {"windowsVirtualKeyCode": 39}, "Escape": {"windowsVirtualKeyCode": 27}}[k]
	if x == nil {
		x = mm{"text": k}
	}
	x["key"], x["type"] = k, "keyDown"
	p.cdp("Input.dispatchKeyEvent", x, nil)
	delete(x, "text")
	x["type"] = "keyUp"
	p.cdp("Input.dispatchKeyEvent", x, nil)
}

// pulsa con el ratón lo que se llame así.
func (p *pestaña) pulsa(nombre string) {
	p.t.Helper()
	what := "[...document.querySelectorAll('button, a, label')].find(b => (b.ariaLabel || b.textContent).trim() === " + cita(nombre) + ")"
	p.until("sale «"+nombre+"»", what)
	var r []float64
	p.js("(e => { e.scrollIntoView({block: 'center'}); const b = e.getBoundingClientRect(); return [b.x + b.width / 2, b.y + b.height / 2]; })("+what+")", &r)
	for _, tipo := range []string{"mousePressed", "mouseReleased"} {
		p.cdp("Input.dispatchMouseEvent", mm{"type": tipo, "x": r[0], "y": r[1], "button": "left", "clickCount": 1}, nil)
	}
}

// revisa lo que ninguna pantalla puede tener: algo que se sale, un texto que apenas se lee,
// algo que no se alcanza con el teclado o un error (CA-14).
func (p *pestaña) revisa(what string) {
	p.t.Helper()
	var mal []string
	p.js(`(() => {
		const m = [], W = innerWidth, tapa = e => { for (let q = e.parentElement; q; q = q.parentElement) if (getComputedStyle(q).overflowX !== 'visible') return true; return false; };
		const num = c => { const x = c.match(/[\d.]+/g).map(Number); return [x[0], x[1], x[2], x[3] ?? 1]; };
		const luz = c => { const [r, g, b] = c.map(v => { v /= 255; return v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4; }); return 0.2126 * r + 0.7152 * g + 0.0722 * b; };
		const fondo = e => { for (let q = e; q; q = q.parentElement) { const c = num(getComputedStyle(q).backgroundColor); if (c[3] > 0.99) return c; } return [0, 0, 0, 1]; };
		if (document.documentElement.scrollWidth > W) m.push('la página es más ancha que la ventana');
		for (const e of document.body.querySelectorAll('*')) {
			const r = e.getBoundingClientRect(), s = getComputedStyle(e);
			if (!r.width || s.visibility === 'hidden' || e.closest('.oculto, .saltar, noscript')) continue;
			const dice = e.tagName + ' «' + e.textContent.trim().slice(0, 40) + '»';
			if (r.right > W + 1 && !tapa(e)) m.push('se sale ' + dice);
			const texto = [...e.childNodes].some(n => n.nodeType === 3 && n.textContent.trim());
			if (!texto) continue;
			if (e.scrollWidth > e.clientWidth + 1 && e.clientWidth && s.overflowX === 'visible' && s.display !== 'inline') m.push('se corta ' + dice);
			if (e.closest(':disabled')) continue;
			const [a, b] = [luz(num(s.color)), luz(fondo(e))].sort((x, y) => y - x), c = (a + 0.05) / (b + 0.05);
			if (c < 4.5) m.push('contraste ' + c.toFixed(2) + ' en ' + dice);
		}
		for (const e of document.querySelectorAll('button, a, input, select')) if (!(e.ariaLabel || e.textContent.trim() || e.labels?.length || e.title)) m.push('sin nombre ' + e.outerHTML.slice(0, 80));
		if (document.querySelectorAll('h1').length !== 1) m.push('hay ' + document.querySelectorAll('h1').length + ' títulos');
		return [...new Set(m)];
	})()`, &mal)
	// Con el tabulador se pasa por todo lo que se puede usar.
	var n int
	p.js(`(() => { document.activeElement?.blur(); window.pasa = new Set(); const v = [...document.querySelectorAll('a[href], button, input, select, summary, [tabindex="0"]')].filter(e => e.tabIndex >= 0 && !e.disabled && e.getClientRects().length); window.faltan = new Set(v); return v.length; })()`, &n)
	for range n + 3 {
		p.tecla("Tab")
		p.js("(window.faltan.delete(document.activeElement), 0)", nil)
	}
	var faltan []string
	p.js("[...window.faltan].filter(e => e.isConnected && !(e.type === 'radio')).map(e => 'no se llega con el teclado a ' + e.outerHTML.slice(0, 90))", &faltan)
	p.mu.Lock()
	mal = append(append(mal, faltan...), p.quejas...)
	p.quejas = nil
	p.mu.Unlock()
	if len(mal) > 0 {
		p.t.Errorf("%s:\n  %s", what, strings.Join(mal, "\n  "))
	}
}

func (p *pestaña) captura(nombre string) {
	p.t.Helper()
	d := os.Getenv("TRUN_CAPTURAS")
	if d == "" {
		return
	}
	var m []int
	p.js("(document.activeElement?.blur(), scrollTo(0, 0), [innerWidth, document.documentElement.scrollHeight])", &m)
	p.talla(m[0], max(300, m[1]))
	time.Sleep(100 * time.Millisecond)
	var r struct{ Data string }
	p.cdp("Page.captureScreenshot", mm{"format": "png"}, &r)
	p.talla(m[0], 900)
	b, _ := base64.StdEncoding.DecodeString(r.Data)
	if err := os.WriteFile(filepath.Join(d, nombre+".png"), b, 0o644); err != nil {
		p.t.Error(err)
	}
}

// CA-3, CA-4, CA-14 y CA-17: cada pantalla, ancha y estrecha, en claro y en oscuro.
func TestNavegadorPantallas(t *testing.T) {
	t.Parallel()
	ch := abrirChrome(t)
	c, a := reparto(t, "a", "b", "c", "d")
	const xss = `<img src=x onerror="window.malo=1">`
	paso := filepath.Join(t.TempDir(), "sigue")
	falla := "echo '=== FAILURES ==='\necho '___ test_uno ___'\necho 'tests/test_a.py:12: in test_uno'\necho 'E   assert 402 == 200'\necho '" + xss + "'\necho 'FAILED tests/test_a.py::test_uno - " + xss + "'\necho '1 failed, 5 passed in 1.00s'\nexit 1\n"
	a.project("api", map[string]string{"pytest.sh": falla, "espera.sh": "while [ ! -f " + paso + " ]; do sleep 0.2; done\n"})
	a.git(a.project(xss[:20], map[string]string{"pytest.sh": pasa}), "checkout", "-q", "-b", "<b>rama</b>")
	a.project("lento", map[string]string{"pytest.sh": "echo '" + xss + "'; while [ ! -f " + paso + " ]; do sleep 0.2; done; " + pasa})
	a.lanza("api", "pytest", "-n", "auto", "tests/con/una/ruta/muy/larga/que/no/cabe/en/la/columna/test_a.py").es(t, "api", 1)
	a.lanza(xss[:20], "pytest").es(t, "nombre raro", 0)
	a.lanza("cosas", "sh", "-c", "echo hola").es(t, "script", 0)
	x := a.en("lento", "--cores", "1", "pytest")
	x.Start()
	y := a.en("api", "--host", "c", "--cores", "3", "sh", "espera.sh")
	var dy strings.Builder
	y.Stderr = &dy
	y.Start()
	n := a.panel()
	ka, kb := n.key("a"), n.key("b")
	defer func() {
		if t.Failed() {
			t.Logf("%s %+v", dy.String(), n.foto().Jobs)
		}
	}()
	a.until("el de c corre", 10*time.Second, func() bool {
		return slices.ContainsFunc(n.foto().Jobs, func(t trabajoPanel) bool { return t.Repo == "api" && t.State == "ejecutando" })
	})
	z := a.en("cosas", "--host", "c", "--cores", "3", "true") // espera a que c quede libre
	z.Start()
	c.eq["d"].apagar()
	a.until("dos en marcha, uno en cola y d sin conexión", 25*time.Second, func() bool {
		f, corren := n.foto(), 0
		for _, t := range f.Jobs {
			if t.State == "ejecutando" {
				corren++
			}
		}
		return corren == 2 && len(f.Jobs) == 3 && slices.ContainsFunc(f.Peers, func(m equipoPanel) bool {
			return m.Name == "d" && m.State == "caida"
		})
	})
	var vivoID, colaID int
	for _, t := range n.foto().Jobs {
		if t.State == "en_cola" {
			colaID = t.ID
		} else if t.Repo == "lento" {
			vivoID = t.ID
		}
	}
	pantallas := []struct{ nombre, ruta, dice string }{
		{"ahora", "/", "2 trabajos en marcha."}, {"historial", "/historial", "Terminados"}, {"equipos", "/equipos", "Tú eliges quién va primero."}, {"ajustes", "/ajustes", "Copias de tu código"},
		{"equipo", "/equipos/" + kb, "Qué puede hacer"}, {"equipo-propio", "/equipos/" + ka, "Salir del grupo"}, {"equipo-caido", "/equipos/" + n.key("d"), "Sin conexión desde"},
		{"trabajo-fallido", "/trabajos/" + ka + "/1", "Falla 1 test."}, {"trabajo-bien", "/trabajos/" + ka + "/2", "Pasa 1 test."}, {"trabajo-script", "/trabajos/" + ka + "/3", "Terminó bien"},
		{"trabajo-en-marcha", fmt.Sprintf("/trabajos/%s/%d", ka, vivoID), "en directo"}, {"trabajo-en-cola", fmt.Sprintf("/trabajos/%s/%d", ka, colaID), "de la cola"},
		{"vincular", "/vincular", "Ya vinculado"}, {"instalar", "/vincular?instalar", "Copiar"},
	}
	for _, ancho := range []int{1280, 390} {
		for _, claro := range []bool{false, true} {
			p := ch.abre(n, "/", ancho, claro)
			for _, s := range pantallas {
				what := fmt.Sprintf("%s-%d%s", s.nombre, ancho, map[bool]string{true: "-claro"}[claro])
				p.ir(s.ruta)
				p.dice(s.dice)
				p.captura(what)
				p.revisa(what)
				var malo bool
				if p.js("window.malo === 1 || !!document.querySelector('main img, main b b')", &malo); malo {
					t.Errorf("%s: se ha ejecutado HTML de fuera", what)
				}
			}
			p.mu.Lock()
			for _, u := range p.pide {
				if !strings.HasPrefix(u, n.raiz+"/") && !strings.HasPrefix(u, "data:") && u != "about:blank" {
					t.Errorf("pide algo fuera: %s", u)
				}
				if strings.Contains(u, n.llave) {
					t.Errorf("la llave va en la dirección: %s", u)
				}
			}
			p.mu.Unlock()
		}
	}
	// CA-4: las barritas suman los núcleos, el color es el de la fila, y lo libre es la suma
	// de los grises de los que reciben.
	p := ch.abre(n, "/", 1280, false)
	p.dice("En cola")
	var v struct {
		Title string `json:"titulo"`
		Peers []struct {
			Name    string `json:"nombre"`
			Total   int
			Yours   int      `json:"tuyos"`
			Dashes  int      `json:"rayas"`
			Greys   int      `json:"grises"`
			Colours []string `json:"colores"`
		} `json:"equipos"`
		Rows map[string]string `json:"filas"`
	}
	p.js(`(() => {
		const de = getComputedStyle(document.documentElement), color = e => { const c = e.style.getPropertyValue('--c'); return c ? de.getPropertyValue(c.slice(4, -1)).trim() : ''; };
		return { titulo: document.querySelector('h1').innerText, equipos: [...document.querySelectorAll('.equipos > li')].map(l => { const is = [...l.querySelectorAll('i')], tu = is.filter(i => i.className === 'tuyo').length, ra = is.filter(i => i.className === 'raya').length, cs = is.map(color).filter(Boolean);
			return { nombre: l.querySelector('.nombre').textContent, total: is.length, tuyos: tu, rayas: ra, grises: is.length - tu - ra - cs.length, colores: cs }; }),
			filas: Object.fromEntries([...document.querySelectorAll('.fila')].filter(f => !f.querySelector('.cuadro.hueco')).map(f => [f.querySelector('a').textContent, color(f.querySelector('.cuadro'))])) };
	})()`, &v)
	f, free := n.foto(), 0
	for _, e := range v.Peers {
		i := slices.IndexFunc(f.Peers, func(m equipoPanel) bool {
			return m.Name == e.Name
		})
		m, usan := f.Peers[i], 0
		for _, r := range m.RunningJobs {
			usan += r.Cores
		}
		switch {
		case e.Total != max(m.Logical, m.Budget):
			t.Errorf("%s pinta %d núcleos y tiene %d", e.Name, e.Total, m.Logical)
		case m.State == "caida" && e.Dashes != e.Total:
			t.Errorf("%s no está y pinta %+v", e.Name, e)
		case m.State != "caida" && (len(e.Colours) != usan || e.Greys != m.Budget-usan):
			t.Errorf("%s usa %d de %d y pinta %+v", e.Name, usan, m.Budget, e)
		}
		var quiero []string // el color de cada barrita es el del proyecto que la usa
		for _, r := range m.RunningJobs {
			for _, t := range f.Jobs {
				if t.Project == r.Project && t.Peer == m.Key && t.State == "ejecutando" {
					quiero = append(quiero, slices.Repeat([]string{v.Rows[t.Repo+"@principal"]}, r.Cores)...)
					break
				}
			}
		}
		if slices.Contains(e.Colours, "") || !slices.Equal(slices.Sorted(slices.Values(e.Colours)), slices.Sorted(slices.Values(quiero))) {
			t.Errorf("%s pinta %v y tocaba %v (filas %v)", e.Name, e.Colours, quiero, v.Rows)
		}
		free += e.Greys
	}
	if len(v.Peers) != 4 || !strings.Contains(v.Title, fmt.Sprintf("Quedan %d núcleos libres", free)) {
		t.Errorf("%q con %d grises: %+v", v.Title, free, v.Peers)
	}
	// Un equipo frenado por la CPU lo dice, y lo que tiene sin usar no cuenta como libre.
	n.bien("PATCH", "/config", map[string]any{"ajustes": map[string]string{"cpu": "[1, 1]"}}, nil)
	p.until("frenados", "[...document.querySelectorAll('.equipos > li')].filter(l => /CPU al \\d+ %/.test(l.innerText)).length === 3")
	p.until("sin núcleos libres", "!/Quedan? \\d+ núcleo/.test(document.querySelector('h1').innerText)")
	p.captura("ahora-frenados-1280")
	p.revisa("con la CPU frenada")
	a.escribir(paso, "")
	for _, k := range []*exec.Cmd{x, y, z} {
		k.Wait()
	}
}

// CA-1, CA-9 y CA-13: ocho pestañas a la vez, cancelar y relanzar con sus dos clics, y lo
// que se ve cuando trund se para y vuelve.
func TestNavegadorEnVivo(t *testing.T) {
	t.Parallel()
	ch := abrirChrome(t)
	c, a := reparto(t, "a", "b")
	n := a.panel()
	ka := n.key("a")
	x := a.en("cosas", "--local", "sh", "-c", "i=0; while [ $i -lt 600 ]; do echo linea $i; i=$((i+1)); sleep 0.1; done")
	x.Start()
	a.until("corre", 10*time.Second, func() bool { f := n.foto(); return len(f.Jobs) == 1 && f.Jobs[0].State == "ejecutando" })
	var ps []*pestaña
	for range 8 {
		ps = append(ps, ch.abre(n, "/trabajos/"+ka+"/1", 1280, false))
	}
	for _, p := range ps {
		p.dice("en directo")
	}
	p := ps[7]
	var before int
	p.until("llegan líneas", "document.querySelector('pre.salida').childNodes.length > 5")
	p.js("document.querySelector('pre.salida').childNodes.length", &before)
	p.until("y siguen llegando", fmt.Sprintf("document.querySelector('pre.salida').childNodes.length > %d", before+3))
	p.pulsa("Cancelar")
	p.pulsa("Cancelar el trabajo")
	if err := x.Wait(); x.ProcessState.ExitCode() != 143 {
		t.Errorf("sale %v", err)
	}
	for i, q := range ps {
		if d := q.until("se ve cancelado", "document.querySelector('h1').innerText.includes('Cancelado desde a.')"); d > 2*time.Second {
			t.Errorf("la pestaña %d tarda %s", i, d)
		}
	}
	p.pulsa("Relanzar") // es un script: pide otro clic
	p.dice("Es un script: relanzarlo repite lo que haga.")
	if len(n.foto().Jobs) != 0 {
		t.Error("se relanza con un solo clic")
	}
	p.pulsa("Relanzarlo")
	p.until("lleva al nuevo", "location.pathname.endsWith('/2')")
	p.dice("en directo")
	// Ahora se ve en menos de un segundo lo que se lanza en el otro.
	p.ir("/")
	p.dice("1 trabajo en marcha.")
	y := c.eq["b"].en("otras", "--local", "sleep", "60")
	y.Start()
	c.eq["b"].until("corre en b", 10*time.Second, func() bool { return len(c.eq["b"].estado().Running) > 0 })
	if d := p.until("se ve aquí", "document.querySelector('h1').innerText.includes('2 trabajos')"); d > time.Second {
		t.Errorf("tarda %s", d)
	}
	// Se cancela desde la fila, con dos clics y sin salir de ella.
	n.bien("POST", "/jobs/"+ka+"/2/cancel", nil, nil)
	p.dice("1 trabajo en marcha.")
	p.pulsa("Cancelar otras sleep, sin proyecto")
	p.revisa("la fila que pregunta")
	p.pulsa("Cancelar otras, sí")
	y.Wait()
	p.dice("Todo libre.")
	a.apagar()
	p.dice("No hay conexión con trun")
	p.until("la pieza, en rojo", "document.querySelector('header rect').style.fill.includes('--rojo')")
	a.trun("status")
	p.until("vuelve solo", "!document.body.innerText.includes('No hay conexión con trun')")
	p.mu.Lock()
	p.quejas = slices.DeleteFunc(p.quejas, func(s string) bool {
		return strings.Contains(s, "ERR_CONNECTION_REFUSED") || strings.Contains(s, "ERR_INCOMPLETE")
	}) // mientras estaba parado
	p.mu.Unlock()
	p.revisa("tras volver")
}

// CA-15, CA-20 y CA-23: sin nada, cada pantalla dice qué hacer; un fallo se encuentra con el
// teclado; y escribir 14 pasando por el 1 no pregunta nada.
func TestNavegadorTeclado(t *testing.T) {
	t.Parallel()
	ch := abrirChrome(t)
	c := nuevaCasa(t, "a")
	a := c.eq["a"]
	n := a.panel()
	p := ch.abre(n, "/", 1280, false)
	for _, x := range [][3]string{{"vacio-ahora", "/", "Vincula tus equipos."}, {"vacio-historial", "/historial", "Todavía no hay trabajos."}, {"vacio-equipos", "/equipos", "De momento, solo este."}, {"vacio-ajustes", "/ajustes", "Valdrán para todos tus equipos."}} {
		for _, ancho := range []int{1280, 390} {
			p.talla(ancho, 900)
			p.ir(x[1])
			p.dice(x[2])
			p.captura(fmt.Sprintf("%s-%d", x[0], ancho))
			p.revisa(x[0])
		}
	}
	p.talla(1280, 900)
	a.trun("sh", "-c", "echo Copiando build/; echo cp: build/: No existe el fichero; exit 4")
	for range 30 { // los demás van bien
		a.trun("true")
	}
	p.ir("/historial?ver=mal")
	p.dice("Código 4")
	p.ir("/historial")
	p.dice("Terminados")
	pasos := func(until string) {
		t.Helper()
		p.js("(document.querySelector('[aria-labelledby=te]').scrollIntoView(), 0)", nil)
		for range 60 {
			var si bool
			if p.js("!!document.activeElement.matches("+cita(until)+")", &si); si {
				return
			}
			p.tecla("Tab")
		}
		t.Fatalf("no se llega a %s", until)
	}
	pasos("[aria-labelledby=te] .selector button:not([aria-pressed=true])") // 1: el selector
	p.tecla(" ")                                                            // 2: «Solo los que fallan»
	p.until("solo los que fallan", "document.querySelectorAll('[aria-labelledby=te] .fila').length === 1")
	pasos("[aria-labelledby=te] .fila a") // 3: el trabajo
	p.tecla("Enter")                      // 4: se abre
	p.dice("Falló con el código 4.")
	p.dice("No existe el fichero") // ya entera: los botones llegan con la salida
	dos := func(nombre string) {
		t.Helper()
		for _, ancho := range []int{1280, 390} {
			p.talla(ancho, 900)
			p.revisa(fmt.Sprintf("%s a %d", nombre, ancho))
			p.captura(fmt.Sprintf("%s-%d", nombre, ancho))
		}
		p.talla(1280, 900)
	}
	dos("trabajo-sin-leer")

	p.ir("/ajustes")
	p.dice("Copias de tu código")
	escribe := func(ks ...string) {
		t.Helper()
		p.js("(e => (e.focus(), e.select(), 0))(document.getElementById('log'))", nil)
		for _, k := range ks {
			p.tecla(k)
		}
	}
	puesto := func() string { return strings.TrimSpace(a.trun("config", "get", "limpieza.log_ttl_days").out) }
	escribe("1", "4")
	time.Sleep(300 * time.Millisecond)
	if v := puesto(); v != "7" {
		t.Errorf("guarda a medio escribir: %s", v)
	}
	p.tecla("Enter")
	a.until("14 días", 5*time.Second, func() bool { return puesto() == "14" })
	var si bool
	if p.js("!!document.querySelector('[role=alertdialog]')", &si); si {
		t.Error("subir los días no borra nada: no se pregunta")
	}
	escribe("3", "Enter")
	p.until("pregunta", "document.querySelector('[role=alertdialog]')")
	if p.js("document.querySelector('.ajuste:has([role=alertdialog]) .t').textContent.includes('Guardado')", &si); si {
		t.Error("dice «Guardado» mientras pregunta")
	}
	p.until("con lo que se pregunta", "document.getElementById('log').value === '3'")
	dos("ajustes-confirma")
	if puesto() != "14" {
		t.Error("ha bajado sin confirmar")
	}
	p.pulsa("No")
	p.until("vuelve al 14", "document.getElementById('log').value === '14' && !document.querySelector('[role=alertdialog]')")
	escribe("9", "9", "9", "Enter")
	p.dice("Escribe de 1 a 365 días. No se ha guardado.")
	p.revisa("un valor imposible")
	// Sin sesión.
	p.pulsa("Cerrar la sesión")
	p.dice("Abre el panel desde trun.")
	dos("sin-llave")
	if b := lee(filepath.Join(a.home, "sesiones.json")); strings.Contains(b, ":") {
		t.Errorf("la sesión sigue abierta: %s", b)
	}
}

// CA-14: los estados que no salen todos los días, cada uno con lo que se puede hacer.
func TestNavegadorEstados(t *testing.T) {
	t.Parallel()
	ch := abrirChrome(t)
	c, a := reparto(t, "a", "b")
	b := c.eq["b"]
	n := a.panel()
	ka, kb := n.key("a"), n.key("b")
	p := ch.abre(n, "/", 1280, false)
	mira := func(q *pestaña, nombre, ruta string, dice ...string) {
		t.Helper()
		for _, ancho := range []int{390, 1280} {
			q.talla(ancho, 900)
			if ruta != "" {
				q.ir(ruta)
			}
			for _, d := range dice {
				q.dice(d)
			}
			q.captura(fmt.Sprintf("%s-%d", nombre, ancho))
			q.revisa(fmt.Sprintf("%s-%d", nombre, ancho))
		}
	}
	// A b le falta el programa: queda marcado, y se puede volver a probar.
	a.programa("revisa", "echo revisado")
	a.project("lint", map[string]string{".trun.toml": "[perfil.script]\nsalidas = []\n"})
	a.lanza("lint", "revisa").es(t, "falta en b", 0, "revisado")
	mira(p, "equipo-marcado", "/equipos/"+kb, "revisa", "Volver a probar")
	p.pulsa("Volver a probar lint")
	p.until("queda listo", "!document.body.innerText.includes('Volver a probar')")
	// La salida ya no está.
	if err := os.Remove(filepath.Join(a.home, "logs", "1.log")); err != nil {
		t.Fatal(err)
	}
	mira(p, "trabajo-sin-salida", "/trabajos/"+ka+"/1", "La salida se borró por la limpieza.", "En b: no tiene revisa.")
	// Un agente guarda menos días: se pide confirmarlo.
	a.lanza("cosas", "true").es(t, "otro", 0)
	hace5 := time.Now().AddDate(0, 0, -5)
	if err := os.Chtimes(filepath.Join(a.home, "logs", "2.log"), hace5, hace5); err != nil {
		t.Fatal(err)
	}
	a.agente(".", "config", "set", "limpieza.log_ttl_days", "3").es(t, "un agente lo baja", 0)
	a.until("queda pendiente", 8*time.Second, func() bool {
		return slices.ContainsFunc(n.foto().Peers, func(m equipoPanel) bool { return m.Key == ka && m.Cleanup != nil && m.Cleanup.Asks != nil })
	})
	mira(p, "ajustes-limpieza-pendiente", "/ajustes", "1 salida")
	p.pulsa("No")
	p.until("vuelve a 7", "document.getElementById('log').value === '7' && !document.querySelector('[role=alertdialog]')")
	// b se cae con un test y un script en marcha.
	q := t.TempDir()
	for _, d := range []string{"uno", "guion"} {
		os.Mkdir(filepath.Join(q, d), 0o755)
	}
	a.project("api", map[string]string{"pytest.sh": lento(filepath.Join(q, "uno"), "a")})
	a.project("guion", map[string]string{".trun.toml": "[perfil.script]\nsalidas = []\n", "x.sh": lento(filepath.Join(q, "guion"), "a")})
	x, y := a.en("api", "--cores", "1", "pytest"), a.en("guion", "--cores", "1", "sh", "x.sh")
	x.Start()
	apuntados(a.banco, filepath.Join(q, "uno", "b"))
	y.Start()
	apuntados(a.banco, filepath.Join(q, "guion", "b"))
	p.ir("/")
	p.dice("2 trabajos en marcha.")
	b.apagar()
	y.Wait()
	x.Wait()
	mira(p, "aviso-caida", "/", "b se desconectó a mitad de 2 trabajos", "Ver el historial")
	mira(p, "trabajo-relanzado", "/trabajos/"+ka+"/3", "Se cortó la conexión con b y trun lo relanzó en a.")
	mira(p, "trabajo-cortado", "/trabajos/"+ka+"/4", "Se cortó la conexión con b")

	// Sin Tailscale en este equipo.
	only := nuevaCasa(t, "solo").eq["solo"]
	only.env = append(only.env, "TRUN_TAILSCALE=/no/existe")
	mira(ch.abre(only.panel(), "/", 1280, true), "vincular-sin-tailscale", "/vincular", "Tailscale")

	// Con otra versión de trun, se ofrece ponerlos al día.
	d := nuevaCasa(t, "nuevo", "viejo")
	d.eq["nuevo"].version("200")
	d.eq["viejo"].version("100")
	d.vincula("nuevo", "viejo")
	m := d.eq["nuevo"].panel()
	r := ch.abre(m, "/", 1280, false)
	mira(r, "aviso-otra-version", "/", "otra versión")
	mira(r, "equipo-otra-version", "/equipos/"+m.key("viejo"), "Actualizar")
	r.pulsa("Cerrar el aviso")
	r.until("se cierra", "!document.body.innerText.includes('viejo tiene otra versión')")
}
