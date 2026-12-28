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

// The screens of 0004 in a real Chrome, driven by its debugging protocol through two pipes.
// Without one installed, they are skipped. TRUN_CHROME says which one to use, and TRUN_SCREENSHOTS,
// a folder to leave a picture of each screen in.

func findChrome() string {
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

type chromePath struct {
	t  *testing.T
	w  *os.File
	mu sync.Mutex
	n  int
	r  map[int]chan cdpMessage
	ps map[string]*tab
}

type cdpMessage struct {
	ID        int             `json:"id"`
	Method    string          `json:"method"`
	SessionID string          `json:"sessionId"`
	Params    json.RawMessage `json:"params"`
	Result    json.RawMessage `json:"result"`
	Error     *struct{ Message string }
}

func openChrome(t *testing.T) *chromePath {
	t.Helper()
	bin := findChrome()
	if bin == "" {
		t.Skip("no hay ningún Chrome: se puede decir cuál con TRUN_CHROME")
	}
	profile, err := os.MkdirTemp("", "trun-chrome")
	if err != nil {
		t.Fatal(err)
	}
	readEnd, w, _ := os.Pipe()
	r, writeEnd, _ := os.Pipe()
	x := exec.Command(bin, "--headless", "--remote-debugging-pipe", "--user-data-dir="+profile, "--no-first-run", "--no-default-browser-check", "--disable-background-networking",
		"--disable-component-update", "--disable-sync", "--use-mock-keychain", "--password-store=basic", "--hide-scrollbars", "--no-sandbox", "about:blank")
	x.ExtraFiles = []*os.File{readEnd, writeEnd}
	if err := x.Start(); err != nil {
		t.Skipf("Chrome no arranca: %v", err)
	}
	readEnd.Close()
	writeEnd.Close()
	c := &chromePath{t: t, w: w, r: map[int]chan cdpMessage{}, ps: map[string]*tab{}}
	end := make(chan struct{})
	go func() {
		defer close(end)
		b := bufio.NewReaderSize(r, 1<<20)
		for {
			s, err := b.ReadBytes(0)
			if err != nil {
				return
			}
			var m cdpMessage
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
				p.passes(m)
			}
		}
	}()
	t.Cleanup(func() {
		w.Close()
		x.Process.Kill()
		x.Wait()
		<-end
		for range 20 { // its processes may still be writing
			if os.RemoveAll(profile) == nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	})
	return c
}

func (c *chromePath) asks(session, method string, params any, v any) error {
	ch := make(chan cdpMessage, 1)
	c.mu.Lock()
	c.n++
	c.r[c.n] = ch
	b, _ := json.Marshal(map[string]any{"id": c.n, "method": method, "params": params, "sessionId": session})
	if session == "" {
		b, _ = json.Marshal(map[string]any{"id": c.n, "method": method, "params": params})
	}
	_, err := c.w.Write(append(b, 0))
	c.mu.Unlock()
	if err != nil {
		return err
	}
	select {
	case m := <-ch:
		if m.Error != nil {
			return fmt.Errorf("%s: %s", method, m.Error.Message)
		}
		if v != nil {
			return json.Unmarshal(m.Result, v)
		}
		return nil
	case <-time.After(20 * time.Second):
		return fmt.Errorf("%s no contesta", method)
	}
}

type tab struct {
	t          *testing.T
	c          *chromePath
	s, id      string
	root       string
	mu         sync.Mutex
	complaints []string // console errors
	asks       []string // addresses it has asked for
}

func (p *tab) passes(m cdpMessage) {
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
		p.asks = append(p.asks, x.Request.URL)
	case "Runtime.exceptionThrown":
		p.complaints = append(p.complaints, x.ExceptionDetails.Text+" "+x.ExceptionDetails.Exception.Description)
	case "Log.entryAdded":
		if x.Entry.Level == "error" {
			p.complaints = append(p.complaints, x.Entry.Text+" "+x.Entry.URL)
		}
	}
}

func (p *tab) cdpConn(method string, params, v any) {
	p.t.Helper()
	if err := p.c.asks(p.s, method, params, v); err != nil {
		p.t.Fatal(err)
	}
}

type mm = map[string]any

// opens a tab of the panel, already with n's session.
func (c *chromePath) opens(n *browser, path string, width int, light bool) *tab {
	c.t.Helper()
	p := c.newer(n.root, width, light)
	p.cdpConn("Page.addScriptToEvaluateOnNewDocument", mm{"source": "localStorage.setItem('trun.llave', '" + n.token + "')"}, nil)
	p.ir(path)
	return p
}

// newer opens a blank tab.
func (c *chromePath) newer(root string, width int, light bool) *tab {
	c.t.Helper()
	var x struct{ TargetID, SessionID string }
	if err := c.asks("", "Target.createTarget", mm{"url": "about:blank"}, &x); err != nil {
		c.t.Fatal(err)
	}
	p := &tab{t: c.t, c: c, id: x.TargetID, root: root}
	if err := c.asks("", "Target.attachToTarget", mm{"targetId": p.id, "flatten": true}, &x); err != nil {
		c.t.Fatal(err)
	}
	p.s = x.SessionID
	c.mu.Lock()
	c.ps[p.s] = p
	c.mu.Unlock()
	for _, d := range []string{"Page", "Runtime", "Log", "Network"} {
		p.cdpConn(d+".enable", mm{}, nil)
	}
	p.sizeOf(width, 900)
	topic := "dark"
	if light {
		topic = "light"
	}
	p.cdpConn("Emulation.setEmulatedMedia", mm{"features": []mm{{"name": "prefers-color-scheme", "value": topic}}}, nil)
	return p
}

func (p *tab) sizeOf(width, high int) {
	p.t.Helper()
	p.cdpConn("Emulation.setDeviceMetricsOverride", mm{"width": width, "height": high, "deviceScaleFactor": 1, "mobile": false}, nil)
}

func (p *tab) ir(path string) {
	p.t.Helper()
	p.cdpConn("Page.navigate", mm{"url": p.root + path}, nil)
	p.until("carga "+path, "location.pathname + location.search === "+quote(path)+" && document.querySelector('main h1')?.textContent.trim() && document.fonts.status === 'loaded'")
}

func quote(s string) string { b, _ := json.Marshal(s); return string(b) }

// js gives the value of an expression.
func (p *tab) js(what string, v any) {
	p.t.Helper()
	var r struct {
		Result           struct{ Value json.RawMessage }
		ExceptionDetails *struct{ Exception struct{ Description string } }
	}
	p.cdpConn("Runtime.evaluate", mm{"expression": "(async () => (" + what + "))()", "awaitPromise": true, "returnByValue": true}, &r)
	if r.ExceptionDetails != nil {
		p.t.Fatalf("%s\n%s", what, r.ExceptionDetails.Exception.Description)
	}
	if v != nil && len(r.Result.Value) > 0 {
		if err := json.Unmarshal(r.Result.Value, v); err != nil {
			p.t.Fatalf("%s: %v en %s", what, err, r.Result.Value)
		}
	}
}

func (p *tab) until(what, cond string) time.Duration {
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
			p.t.Fatalf("%s: no ocurre\n%s\n%v", what, s, p.complaints)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (p *tab) says(what string) {
	p.t.Helper()
	p.until("dice "+what, "document.body.innerText.includes("+quote(what)+")")
}

func (p *tab) keyCode(k string) {
	p.t.Helper()
	x := map[string]mm{"Tab": {"windowsVirtualKeyCode": 9}, "Enter": {"windowsVirtualKeyCode": 13, "text": "\r"}, " ": {"windowsVirtualKeyCode": 32, "text": " "},
		"ArrowRight": {"windowsVirtualKeyCode": 39}, "Escape": {"windowsVirtualKeyCode": 27}}[k]
	if x == nil {
		x = mm{"text": k}
	}
	x["key"], x["type"] = k, "keyDown"
	p.cdpConn("Input.dispatchKeyEvent", x, nil)
	delete(x, "text")
	x["type"] = "keyUp"
	p.cdpConn("Input.dispatchKeyEvent", x, nil)
}

// presses with the mouse whatever has that name.
func (p *tab) presses(name string) {
	p.t.Helper()
	what := "[...document.querySelectorAll('button, a, label')].find(b => (b.ariaLabel || b.textContent).trim() === " + quote(name) + ")"
	p.until("sale «"+name+"»", what)
	var r []float64
	p.js("(e => { e.scrollIntoView({block: 'center'}); const b = e.getBoundingClientRect(); return [b.x + b.width / 2, b.y + b.height / 2]; })("+what+")", &r)
	for _, kind := range []string{"mousePressed", "mouseReleased"} {
		p.cdpConn("Input.dispatchMouseEvent", mm{"type": kind, "x": r[0], "y": r[1], "button": "left", "clickCount": 1}, nil)
	}
}

// reviews what no screen may have: something that overflows, a text that can hardly be read,
// something that cannot be reached with the keyboard or an error (CA-14).
func (p *tab) reviews(what string) {
	p.t.Helper()
	var bad []string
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
	})()`, &bad)
	// With the tab key it goes through everything that can be used.
	var n int
	p.js(`(() => { document.activeElement?.blur(); window.pasa = new Set(); const v = [...document.querySelectorAll('a[href], button, input, select, summary, [tabindex="0"]')].filter(e => e.tabIndex >= 0 && !e.disabled && e.getClientRects().length); window.faltan = new Set(v); return v.length; })()`, &n)
	for range n + 3 {
		p.keyCode("Tab")
		p.js("(window.faltan.delete(document.activeElement), 0)", nil)
	}
	var stillMissing []string
	p.js("[...window.faltan].filter(e => e.isConnected && !(e.type === 'radio')).map(e => 'no se llega con el teclado a ' + e.outerHTML.slice(0, 90))", &stillMissing)
	p.mu.Lock()
	bad = append(append(bad, stillMissing...), p.complaints...)
	p.complaints = nil
	p.mu.Unlock()
	if len(bad) > 0 {
		p.t.Errorf("%s:\n  %s", what, strings.Join(bad, "\n  "))
	}
}

func (p *tab) capture(name string) {
	p.t.Helper()
	d := os.Getenv("TRUN_SCREENSHOTS")
	if d == "" {
		return
	}
	var m []int
	p.js("(document.activeElement?.blur(), scrollTo(0, 0), [innerWidth, document.documentElement.scrollHeight])", &m)
	p.sizeOf(m[0], max(300, m[1]))
	time.Sleep(100 * time.Millisecond)
	var r struct{ Data string }
	p.cdpConn("Page.captureScreenshot", mm{"format": "png"}, &r)
	p.sizeOf(m[0], 900)
	b, _ := base64.StdEncoding.DecodeString(r.Data)
	if err := os.WriteFile(filepath.Join(d, name+".png"), b, 0o644); err != nil {
		p.t.Error(err)
	}
}

// CA-3, CA-4, CA-14 and CA-17: each screen, wide and narrow, light and dark.
func TestNavegadorPantallas(t *testing.T) {
	t.Parallel()
	ch := openChrome(t)
	c, a := sharing(t, "a", "b", "c", "d")
	const xss = `<img src=x onerror="window.malo=1">`
	step := filepath.Join(t.TempDir(), "sigue")
	fails := "echo '=== FAILURES ==='\necho '___ test_uno ___'\necho 'tests/test_a.py:12: in test_uno'\necho 'E   assert 402 == 200'\necho '" + xss + "'\necho 'FAILED tests/test_a.py::test_uno - " + xss + "'\necho '1 failed, 5 passed in 1.00s'\nexit 1\n"
	a.project("api", map[string]string{"pytest.sh": fails, "espera.sh": "while [ ! -f " + step + " ]; do sleep 0.2; done\n"})
	a.git(a.project(xss[:20], map[string]string{"pytest.sh": passes}), "checkout", "-q", "-b", "<b>rama</b>")
	a.project("lento", map[string]string{"pytest.sh": "echo '" + xss + "'; while [ ! -f " + step + " ]; do sleep 0.2; done; " + passes})
	a.launches("api", "pytest", "-n", "auto", "tests/con/una/ruta/muy/larga/que/no/cabe/en/la/columna/test_a.py").es(t, "api", 1)
	a.launches(xss[:20], "pytest").es(t, "nombre raro", 0)
	a.launches("cosas", "sh", "-c", "echo hola").es(t, "script", 0)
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
			t.Logf("%s %+v", dy.String(), n.snapshot().Jobs)
		}
	}()
	a.until("el de c corre", 10*time.Second, func() bool {
		return slices.ContainsFunc(n.snapshot().Jobs, func(t panelJob) bool { return t.Repo == "api" && t.State == "ejecutando" })
	})
	z := a.en("cosas", "--host", "c", "--cores", "3", "true") // it waits for c to become free
	z.Start()
	c.eq["d"].shutDown()
	a.until("dos en marcha, uno en cola y d sin conexión", 25*time.Second, func() bool {
		f, running := n.snapshot(), 0
		for _, t := range f.Jobs {
			if t.State == "ejecutando" {
				running++
			}
		}
		return running == 2 && len(f.Jobs) == 3 && slices.ContainsFunc(f.Peers, func(m panelPeer) bool {
			return m.Name == "d" && m.State == "caida"
		})
	})
	var aliveID, queueID int
	for _, t := range n.snapshot().Jobs {
		if t.State == "en_cola" {
			queueID = t.ID
		} else if t.Repo == "lento" {
			aliveID = t.ID
		}
	}
	screens := []struct{ name, path, says string }{
		{"ahora", "/", "2 trabajos en marcha."}, {"historial", "/historial", "Terminados"}, {"equipos", "/equipos", "Tú eliges quién va primero."}, {"ajustes", "/ajustes", "Copias de tu código"},
		{"equipo", "/equipos/" + kb, "Qué puede hacer"}, {"equipo-propio", "/equipos/" + ka, "Salir del grupo"}, {"equipo-caido", "/equipos/" + n.key("d"), "Sin conexión desde"},
		{"trabajo-fallido", "/trabajos/" + ka + "/1", "Falla 1 test."}, {"trabajo-bien", "/trabajos/" + ka + "/2", "Pasa 1 test."}, {"trabajo-script", "/trabajos/" + ka + "/3", "Terminó bien"},
		{"trabajo-en-marcha", fmt.Sprintf("/trabajos/%s/%d", ka, aliveID), "en directo"}, {"trabajo-en-cola", fmt.Sprintf("/trabajos/%s/%d", ka, queueID), "de la cola"},
		{"vincular", "/vincular", "Ya vinculado"}, {"instalar", "/vincular?instalar", "Copiar"},
	}
	for _, width := range []int{1280, 390} {
		for _, light := range []bool{false, true} {
			p := ch.opens(n, "/", width, light)
			for _, s := range screens {
				what := fmt.Sprintf("%s-%d%s", s.name, width, map[bool]string{true: "-claro"}[light])
				p.ir(s.path)
				p.says(s.says)
				p.capture(what)
				p.reviews(what)
				var badOne bool
				if p.js("window.malo === 1 || !!document.querySelector('main img, main b b')", &badOne); badOne {
					t.Errorf("%s: se ha ejecutado HTML de fuera", what)
				}
			}
			p.mu.Lock()
			for _, u := range p.asks {
				if !strings.HasPrefix(u, n.root+"/") && !strings.HasPrefix(u, "data:") && u != "about:blank" {
					t.Errorf("pide algo fuera: %s", u)
				}
				if strings.Contains(u, n.token) {
					t.Errorf("la llave va en la dirección: %s", u)
				}
			}
			p.mu.Unlock()
		}
	}
	// CA-4: the little bars add up to the cores, the colour is that of the row, and what is free
	// is the sum of the greys of the ones that are taking jobs.
	p := ch.opens(n, "/", 1280, false)
	p.says("En cola")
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
	f, free := n.snapshot(), 0
	for _, e := range v.Peers {
		i := slices.IndexFunc(f.Peers, func(m panelPeer) bool {
			return m.Name == e.Name
		})
		m, theyUse := f.Peers[i], 0
		for _, r := range m.RunningJobs {
			theyUse += r.Cores
		}
		switch {
		case e.Total != max(m.Logical, m.Budget):
			t.Errorf("%s pinta %d núcleos y tiene %d", e.Name, e.Total, m.Logical)
		case m.State == "caida" && e.Dashes != e.Total:
			t.Errorf("%s no está y pinta %+v", e.Name, e)
		case m.State != "caida" && (len(e.Colours) != theyUse || e.Greys != m.Budget-theyUse):
			t.Errorf("%s usa %d de %d y pinta %+v", e.Name, theyUse, m.Budget, e)
		}
		var iWant []string // the colour of each little bar is that of the project that uses it
		for _, r := range m.RunningJobs {
			for _, t := range f.Jobs {
				if t.Project == r.Project && t.Peer == m.Key && t.State == "ejecutando" {
					iWant = append(iWant, slices.Repeat([]string{v.Rows[t.Repo+"@principal"]}, r.Cores)...)
					break
				}
			}
		}
		if slices.Contains(e.Colours, "") || !slices.Equal(slices.Sorted(slices.Values(e.Colours)), slices.Sorted(slices.Values(iWant))) {
			t.Errorf("%s pinta %v y tocaba %v (filas %v)", e.Name, e.Colours, iWant, v.Rows)
		}
		free += e.Greys
	}
	if len(v.Peers) != 4 || !strings.Contains(v.Title, fmt.Sprintf("Quedan %d núcleos libres", free)) {
		t.Errorf("%q con %d grises: %+v", v.Title, free, v.Peers)
	}
	// A machine held back by the CPU says so, and what it has unused does not count as free.
	n.fine("PATCH", "/config", map[string]any{"ajustes": map[string]string{"cpu": "[1, 1]"}}, nil)
	p.until("frenados", "[...document.querySelectorAll('.equipos > li')].filter(l => /CPU al \\d+ %/.test(l.innerText)).length === 3")
	p.until("sin núcleos libres", "!/Quedan? \\d+ núcleo/.test(document.querySelector('h1').innerText)")
	p.capture("ahora-frenados-1280")
	p.reviews("con la CPU frenada")
	a.write(step, "")
	for _, k := range []*exec.Cmd{x, y, z} {
		k.Wait()
	}
}

// CA-1, CA-9 and CA-13: eight tabs at once, cancelling and relaunching with their two clicks,
// and what is seen when trund stops and comes back.
func TestNavegadorEnVivo(t *testing.T) {
	t.Parallel()
	ch := openChrome(t)
	c, a := sharing(t, "a", "b")
	n := a.panel()
	ka := n.key("a")
	x := a.en("cosas", "--local", "sh", "-c", "i=0; while [ $i -lt 600 ]; do echo linea $i; i=$((i+1)); sleep 0.1; done")
	x.Start()
	a.until("corre", 10*time.Second, func() bool { f := n.snapshot(); return len(f.Jobs) == 1 && f.Jobs[0].State == "ejecutando" })
	var ps []*tab
	for range 8 {
		ps = append(ps, ch.opens(n, "/trabajos/"+ka+"/1", 1280, false))
	}
	for _, p := range ps {
		p.says("en directo")
	}
	p := ps[7]
	var before int
	p.until("llegan líneas", "document.querySelector('pre.salida').childNodes.length > 5")
	p.js("document.querySelector('pre.salida').childNodes.length", &before)
	p.until("y siguen llegando", fmt.Sprintf("document.querySelector('pre.salida').childNodes.length > %d", before+3))
	p.presses("Cancelar")
	p.presses("Cancelar el trabajo")
	if err := x.Wait(); x.ProcessState.ExitCode() != 143 {
		t.Errorf("sale %v", err)
	}
	for i, q := range ps {
		if d := q.until("se ve cancelado", "document.querySelector('h1').innerText.includes('Cancelado desde a.')"); d > 2*time.Second {
			t.Errorf("la pestaña %d tarda %s", i, d)
		}
	}
	p.presses("Relanzar") // it is a script: it asks for another click
	p.says("Es un script: relanzarlo repite lo que haga.")
	if len(n.snapshot().Jobs) != 0 {
		t.Error("se relanza con un solo clic")
	}
	p.presses("Relanzarlo")
	p.until("lleva al nuevo", "location.pathname.endsWith('/2')")
	p.says("en directo")
	// Now what is launched on the other one is seen in less than a second.
	p.ir("/")
	p.says("1 trabajo en marcha.")
	y := c.eq["b"].en("otras", "--local", "sleep", "60")
	y.Start()
	c.eq["b"].until("corre en b", 10*time.Second, func() bool { return len(c.eq["b"].state().Running) > 0 })
	if d := p.until("se ve aquí", "document.querySelector('h1').innerText.includes('2 trabajos')"); d > time.Second {
		t.Errorf("tarda %s", d)
	}
	// It is cancelled from the row, with two clicks and without leaving it.
	n.fine("POST", "/jobs/"+ka+"/2/cancel", nil, nil)
	p.says("1 trabajo en marcha.")
	p.presses("Cancelar otras sleep, sin proyecto")
	p.reviews("la fila que pregunta")
	p.presses("Cancelar otras, sí")
	y.Wait()
	p.says("Todo libre.")
	a.shutDown()
	p.says("No hay conexión con trun")
	p.until("la pieza, en rojo", "document.querySelector('header rect').style.fill.includes('--rojo')")
	a.trun("status")
	p.until("vuelve solo", "!document.body.innerText.includes('No hay conexión con trun')")
	p.mu.Lock()
	p.complaints = slices.DeleteFunc(p.complaints, func(s string) bool {
		return strings.Contains(s, "ERR_CONNECTION_REFUSED") || strings.Contains(s, "ERR_INCOMPLETE")
	}) // mientras estaba parado
	p.mu.Unlock()
	p.reviews("tras volver")
}

// CA-15, CA-20 and CA-23: with nothing there, each screen says what to do; a failure is found
// with the keyboard; and typing 14 going through 1 asks nothing.
func TestNavegadorTeclado(t *testing.T) {
	t.Parallel()
	ch := openChrome(t)
	c := freshHome(t, "a")
	a := c.eq["a"]
	n := a.panel()
	p := ch.opens(n, "/", 1280, false)
	for _, x := range [][3]string{{"vacio-ahora", "/", "Vincula tus equipos."}, {"vacio-historial", "/historial", "Todavía no hay trabajos."}, {"vacio-equipos", "/equipos", "De momento, solo este."}, {"vacio-ajustes", "/ajustes", "Valdrán para todos tus equipos."}} {
		for _, width := range []int{1280, 390} {
			p.sizeOf(width, 900)
			p.ir(x[1])
			p.says(x[2])
			p.capture(fmt.Sprintf("%s-%d", x[0], width))
			p.reviews(x[0])
		}
	}
	p.sizeOf(1280, 900)
	a.trun("sh", "-c", "echo Copiando build/; echo cp: build/: No existe el fichero; exit 4")
	for range 30 { // the others go fine
		a.trun("true")
	}
	p.ir("/historial?ver=mal")
	p.says("Código 4")
	p.ir("/historial")
	p.says("Terminados")
	steps := func(until string) {
		t.Helper()
		p.js("(document.querySelector('[aria-labelledby=te]').scrollIntoView(), 0)", nil)
		for range 60 {
			var si bool
			if p.js("!!document.activeElement.matches("+quote(until)+")", &si); si {
				return
			}
			p.keyCode("Tab")
		}
		t.Fatalf("no se llega a %s", until)
	}
	steps("[aria-labelledby=te] .selector button:not([aria-pressed=true])") // 1: the selector
	p.keyCode(" ")                                                          // 2: "Only the ones that fail"
	p.until("solo los que fallan", "document.querySelectorAll('[aria-labelledby=te] .fila').length === 1")
	steps("[aria-labelledby=te] .fila a") // 3: the job
	p.keyCode("Enter")                    // 4: it opens
	p.says("Falló con el código 4.")
	p.says("No existe el fichero") // whole by now: the buttons arrive with the output
	two := func(name string) {
		t.Helper()
		for _, width := range []int{1280, 390} {
			p.sizeOf(width, 900)
			p.reviews(fmt.Sprintf("%s a %d", name, width))
			p.capture(fmt.Sprintf("%s-%d", name, width))
		}
		p.sizeOf(1280, 900)
	}
	two("trabajo-sin-leer")

	p.ir("/ajustes")
	p.says("Copias de tu código")
	writes := func(ks ...string) {
		t.Helper()
		p.js("(e => (e.focus(), e.select(), 0))(document.getElementById('log'))", nil)
		for _, k := range ks {
			p.keyCode(k)
		}
	}
	placed := func() string { return strings.TrimSpace(a.trun("config", "get", "cleanup.log_ttl_days").out) }
	writes("1", "4")
	time.Sleep(300 * time.Millisecond)
	if v := placed(); v != "7" {
		t.Errorf("guarda a medio escribir: %s", v)
	}
	p.keyCode("Enter")
	a.until("14 días", 5*time.Second, func() bool { return placed() == "14" })
	var si bool
	if p.js("!!document.querySelector('[role=alertdialog]')", &si); si {
		t.Error("subir los días no borra nada: no se pregunta")
	}
	writes("3", "Enter")
	p.until("pregunta", "document.querySelector('[role=alertdialog]')")
	if p.js("document.querySelector('.ajuste:has([role=alertdialog]) .t').textContent.includes('Guardado')", &si); si {
		t.Error("dice «Guardado» mientras pregunta")
	}
	p.until("con lo que se pregunta", "document.getElementById('log').value === '3'")
	two("ajustes-confirma")
	if placed() != "14" {
		t.Error("ha bajado sin confirmar")
	}
	p.presses("No")
	p.until("vuelve al 14", "document.getElementById('log').value === '14' && !document.querySelector('[role=alertdialog]')")
	writes("9", "9", "9", "Enter")
	p.says("Escribe de 1 a 365 días. No se ha guardado.")
	p.reviews("un valor imposible")
	// Without a session.
	p.presses("Cerrar la sesión")
	p.says("Abre el panel desde trun.")
	two("sin-llave")
	if b := reads(filepath.Join(a.home, "sesiones.json")); strings.Contains(b, ":") {
		t.Errorf("la sesión sigue abierta: %s", b)
	}
}

// CA-14: the states that do not come up every day, each with what can be done.
func TestNavegadorEstados(t *testing.T) {
	t.Parallel()
	ch := openChrome(t)
	c, a := sharing(t, "a", "b")
	b := c.eq["b"]
	n := a.panel()
	ka, kb := n.key("a"), n.key("b")
	p := ch.opens(n, "/", 1280, false)
	looks := func(q *tab, name, path string, says ...string) {
		t.Helper()
		for _, width := range []int{390, 1280} {
			q.sizeOf(width, 900)
			if path != "" {
				q.ir(path)
			}
			for _, d := range says {
				q.says(d)
			}
			q.capture(fmt.Sprintf("%s-%d", name, width))
			q.reviews(fmt.Sprintf("%s-%d", name, width))
		}
	}
	// b is missing the program: it is marked, and can be tried again.
	a.program("revisa", "echo revisado")
	a.project("lint", map[string]string{".trun.toml": "[profile.script]\noutputs = []\n"})
	a.launches("lint", "revisa").es(t, "falta en b", 0, "revisado")
	looks(p, "equipo-marcado", "/equipos/"+kb, "revisa", "Volver a probar")
	p.presses("Volver a probar lint")
	p.until("queda listo", "!document.body.innerText.includes('Volver a probar')")
	// The output is no longer there.
	if err := os.Remove(filepath.Join(a.home, "logs", "1.log")); err != nil {
		t.Fatal(err)
	}
	looks(p, "trabajo-sin-salida", "/trabajos/"+ka+"/1", "La salida se borró por la limpieza.", "En b: no tiene revisa.")
	// An agent keeps fewer days: confirmation is asked for.
	a.launches("cosas", "true").es(t, "otro", 0)
	fiveDaysAgo := time.Now().AddDate(0, 0, -5)
	if err := os.Chtimes(filepath.Join(a.home, "logs", "2.log"), fiveDaysAgo, fiveDaysAgo); err != nil {
		t.Fatal(err)
	}
	a.agent(".", "config", "set", "cleanup.log_ttl_days", "3").es(t, "un agente lo baja", 0)
	a.until("queda pendiente", 8*time.Second, func() bool {
		return slices.ContainsFunc(n.snapshot().Peers, func(m panelPeer) bool { return m.Key == ka && m.Cleanup != nil && m.Cleanup.Asks != nil })
	})
	looks(p, "ajustes-limpieza-pendiente", "/ajustes", "1 salida")
	p.presses("No")
	p.until("vuelve a 7", "document.getElementById('log').value === '7' && !document.querySelector('[role=alertdialog]')")
	// b goes down with a test and a script running.
	q := t.TempDir()
	for _, d := range []string{"uno", "guion"} {
		os.Mkdir(filepath.Join(q, d), 0o755)
	}
	a.project("api", map[string]string{"pytest.sh": slow(filepath.Join(q, "uno"), "a")})
	a.project("guion", map[string]string{".trun.toml": "[profile.script]\noutputs = []\n", "x.sh": slow(filepath.Join(q, "guion"), "a")})
	x, y := a.en("api", "--cores", "1", "pytest"), a.en("guion", "--cores", "1", "sh", "x.sh")
	x.Start()
	notedOnes(a.bench, filepath.Join(q, "uno", "b"))
	y.Start()
	notedOnes(a.bench, filepath.Join(q, "guion", "b"))
	p.ir("/")
	p.says("2 trabajos en marcha.")
	b.shutDown()
	y.Wait()
	x.Wait()
	looks(p, "aviso-caida", "/", "b se desconectó a mitad de 2 trabajos", "Ver el historial")
	looks(p, "trabajo-relanzado", "/trabajos/"+ka+"/3", "Se cortó la conexión con b y trun lo relanzó en a.")
	looks(p, "trabajo-cortado", "/trabajos/"+ka+"/4", "Se cortó la conexión con b")

	// Without Tailscale on this machine.
	only := freshHome(t, "solo").eq["solo"]
	only.env = append(only.env, "TRUN_TAILSCALE=/no/existe")
	looks(ch.opens(only.panel(), "/", 1280, true), "vincular-sin-tailscale", "/vincular", "Tailscale")

	// With another version of trun, it offers to update them.
	d := freshHome(t, "nuevo", "viejo")
	d.eq["nuevo"].version("200")
	d.eq["viejo"].version("100")
	d.linkTo("nuevo", "viejo")
	m := d.eq["nuevo"].panel()
	r := ch.opens(m, "/", 1280, false)
	looks(r, "aviso-otra-version", "/", "otra versión")
	looks(r, "equipo-otra-version", "/equipos/"+m.key("viejo"), "Actualizar")
	r.presses("Cerrar el aviso")
	r.until("se cierra", "!document.body.innerText.includes('viejo tiene otra versión')")
}
