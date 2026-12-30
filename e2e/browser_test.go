package e2e

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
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
		t.Skip("there is no Chrome: TRUN_CHROME can say which one")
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
		t.Skipf("Chrome does not start: %v", err)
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
		return fmt.Errorf("%s does not answer", method)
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
	p.cdpConn("Page.addScriptToEvaluateOnNewDocument", mm{"source": "localStorage.setItem('trun.key', '" + n.token + "')"}, nil)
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
	p.until("loads "+path, "location.pathname + location.search === "+quote(path)+" && document.querySelector('main h1')?.textContent.trim() && document.fonts.status === 'loaded'")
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
			p.t.Fatalf("%s: %v in %s", what, err, r.Result.Value)
		}
	}
}

func (p *tab) until(what, cond string) time.Duration {
	p.t.Helper()
	t0 := time.Now()
	for {
		var yes bool
		p.js("!!("+cond+")", &yes)
		if yes {
			return time.Since(t0)
		}
		if time.Since(t0) > 15*time.Second {
			var s string
			p.js("document.body.innerText", &s)
			p.mu.Lock()
			defer p.mu.Unlock()
			p.t.Fatalf("%s: it does not happen\n%s\n%v", what, s, p.complaints)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (p *tab) says(what string) {
	p.t.Helper()
	p.until("says "+what, "document.body.innerText.includes("+quote(what)+")")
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
	p.until("it shows "+name, what)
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
		const m = [], W = innerWidth, covers = e => { for (let q = e.parentElement; q; q = q.parentElement) if (getComputedStyle(q).overflowX !== 'visible') return true; return false; };
		const num = c => { const x = c.match(/[\d.]+/g).map(Number); return [x[0], x[1], x[2], x[3] ?? 1]; };
		const light = c => { const [r, g, b] = c.map(v => { v /= 255; return v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4; }); return 0.2126 * r + 0.7152 * g + 0.0722 * b; };
		const back = e => { for (let q = e; q; q = q.parentElement) { const c = num(getComputedStyle(q).backgroundColor); if (c[3] > 0.99) return c; } return [0, 0, 0, 1]; };
		if (document.documentElement.scrollWidth > W) m.push('the page is wider than the window');
		for (const e of document.body.querySelectorAll('*')) {
			const r = e.getBoundingClientRect(), s = getComputedStyle(e);
			if (!r.width || s.visibility === 'hidden' || e.closest('.unseen, .skip, noscript')) continue;
			const says = e.tagName + ' "' + e.textContent.trim().slice(0, 40) + '"';
			if (r.right > W + 1 && !covers(e)) m.push('it overflows ' + says);
			const text = [...e.childNodes].some(n => n.nodeType === 3 && n.textContent.trim());
			if (!text) continue;
			if (e.scrollWidth > e.clientWidth + 1 && e.clientWidth && s.overflowX === 'visible' && s.display !== 'inline') m.push('it is cut ' + says);
			if (e.closest(':disabled')) continue;
			const [a, b] = [light(num(s.color)), light(back(e))].sort((x, y) => y - x), c = (a + 0.05) / (b + 0.05);
			if (c < 4.5) m.push('contrast ' + c.toFixed(2) + ' in ' + says);
		}
		for (const e of document.querySelectorAll('button, a, input, select')) if (!(e.ariaLabel || e.textContent.trim() || e.labels?.length || e.title)) m.push('without a name ' + e.outerHTML.slice(0, 80));
		if (document.querySelectorAll('h1').length !== 1) m.push('there are ' + document.querySelectorAll('h1').length + ' titles');
		return [...new Set(m)];
	})()`, &bad)
	// With the tab key it goes through everything that can be used.
	var n int
	p.js(`(() => { document.activeElement?.blur(); const v = [...document.querySelectorAll('a[href], button, input, select, summary, [tabindex="0"]')].filter(e => e.tabIndex >= 0 && !e.disabled && e.getClientRects().length); window.missing = new Set(v); return v.length; })()`, &n)
	for range n + 3 {
		p.keyCode("Tab")
		p.js("(window.missing.delete(document.activeElement), 0)", nil)
	}
	var stillMissing []string
	p.js("[...window.missing].filter(e => e.isConnected && !(e.type === 'radio')).map(e => 'the keyboard does not reach ' + e.outerHTML.slice(0, 90))", &stillMissing)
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
func TestBrowserScreens(t *testing.T) {
	t.Parallel()
	ch := openChrome(t)
	c, a := sharing(t, "a", "b", "c", "d")
	const xss = `<img src=x onerror="window.bad=1">`
	step := filepath.Join(t.TempDir(), "go")
	fails := "echo '=== FAILURES ==='\necho '___ test_one ___'\necho 'tests/test_a.py:12: in test_one'\necho 'E   assert 402 == 200'\necho '" + xss + "'\necho 'FAILED tests/test_a.py::test_one - " + xss + "'\necho '1 failed, 5 passed in 1.00s'\nexit 1\n"
	a.project("api", map[string]string{"pytest.sh": fails, "waits.sh": "while [ ! -f " + step + " ]; do sleep 0.2; done\n"})
	a.git(a.project(xss[:20], map[string]string{"pytest.sh": passes}), "checkout", "-q", "-b", "<b>branch</b>")
	a.project("slow", map[string]string{"pytest.sh": "echo '" + xss + "'; while [ ! -f " + step + " ]; do sleep 0.2; done; " + passes})
	a.launches("api", "pytest", "-n", "auto", "tests/with/a/very/long/path/that/does/not/fit/in/the/column/test_a.py").es(t, "api", 1)
	a.launches(xss[:20], "pytest").es(t, "odd name", 0)
	a.launches("things", "sh", "-c", "echo hello").es(t, "script", 0)
	x := a.en("slow", "--cores", "1", "pytest")
	x.Start()
	y := a.en("api", "--host", "c", "--cores", "3", "sh", "waits.sh")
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
	a.until("the one on c runs", 10*time.Second, func() bool {
		return slices.ContainsFunc(n.snapshot().Jobs, func(t panelJob) bool { return t.Repo == "api" && t.State == "running" })
	})
	z := a.en("things", "--host", "c", "--cores", "3", "true") // it waits for c to become free
	z.Start()
	c.eq["d"].shutDown()
	a.until("two running, one queued and d offline", 25*time.Second, func() bool {
		f, running := n.snapshot(), 0
		for _, t := range f.Jobs {
			if t.State == "running" {
				running++
			}
		}
		return running == 2 && len(f.Jobs) == 3 && slices.ContainsFunc(f.Peers, func(m panelPeer) bool {
			return m.Name == "d" && m.State == "down"
		})
	})
	var aliveID, queueID int
	for _, t := range n.snapshot().Jobs {
		if t.State == "queued" {
			queueID = t.ID
		} else if t.Repo == "slow" {
			aliveID = t.ID
		}
	}
	screens := []struct{ name, path, says string }{
		{"now", "/", "2 jobs running."}, {"history", "/history", "Finished"}, {"history-waits", "/history/waits?cause=cores", "They waited because there were not enough free cores."}, {"history-room", "/history/waits?room=" + url.QueryEscape("missing <b>x</b>"), "None in the last 7 days."}, {"machines", "/machines", "You choose which one goes first."}, {"settings", "/settings", "Copies of your code"},
		{"machine", "/machines/" + kb, "What it can do"}, {"machine-own", "/machines/" + ka, "Leave the group"}, {"machine-down", "/machines/" + n.key("d"), "Offline since"},
		{"job-failed", "/jobs/" + ka + "/1", "1 test fails."}, {"job-fine", "/jobs/" + ka + "/2", "1 test passes."}, {"job-script", "/jobs/" + ka + "/3", "It ended well"},
		{"job-running", fmt.Sprintf("/jobs/%s/%d", ka, aliveID), "live"}, {"job-queued", fmt.Sprintf("/jobs/%s/%d", ka, queueID), "in the queue"},
		{"link", "/link", "Already linked"}, {"install", "/link?install", "Copy"},
	}
	for _, width := range []int{1280, 390} {
		for _, light := range []bool{false, true} {
			p := ch.opens(n, "/", width, light)
			for _, s := range screens {
				what := fmt.Sprintf("%s-%d%s", s.name, width, map[bool]string{true: "-light"}[light])
				p.ir(s.path)
				p.says(s.says)
				p.capture(what)
				p.reviews(what)
				var badOne bool
				if p.js("window.bad === 1 || !!document.querySelector('main img, main b b')", &badOne); badOne {
					t.Errorf("%s: HTML from outside has been run", what)
				}
			}
			p.mu.Lock()
			for _, u := range p.asks {
				if !strings.HasPrefix(u, n.root+"/") && !strings.HasPrefix(u, "data:") && u != "about:blank" {
					t.Errorf("it asks for something outside: %s", u)
				}
				if strings.Contains(u, n.token) {
					t.Errorf("the token goes in the address: %s", u)
				}
			}
			p.mu.Unlock()
		}
	}
	// CA-4: the little bars add up to the cores, the colour is that of the row, and what is free
	// is the sum of the greys of the ones that are taking jobs.
	p := ch.opens(n, "/", 1280, false)
	p.says("Queued")
	var v struct {
		Title string `json:"title"`
		Peers []struct {
			Name    string `json:"name"`
			Total   int
			Yours   int      `json:"yours"`
			Dashes  int      `json:"dashes"`
			Greys   int      `json:"greys"`
			Colours []string `json:"colours"`
		} `json:"peers"`
		Rows map[string]string `json:"rows"`
	}
	p.js(`(() => {
		const root = getComputedStyle(document.documentElement), color = e => { const c = e.style.getPropertyValue('--c'); return c ? root.getPropertyValue(c.slice(4, -1)).trim() : ''; };
		return { title: document.querySelector('h1').innerText, peers: [...document.querySelectorAll('.machines > li')].map(l => { const is = [...l.querySelectorAll('i')], yo = is.filter(i => i.className === 'yours').length, da = is.filter(i => i.className === 'dash').length, cs = is.map(color).filter(Boolean);
			return { name: l.querySelector('.name').textContent, total: is.length, yours: yo, dashes: da, greys: is.length - yo - da - cs.length, colours: cs }; }),
			rows: Object.fromEntries([...document.querySelectorAll('.row')].filter(f => !f.querySelector('.square.hollow')).map(f => [f.querySelector('a').textContent, color(f.querySelector('.square'))])) };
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
			t.Errorf("%s paints %d cores and has %d", e.Name, e.Total, m.Logical)
		case m.State == "down" && e.Dashes != e.Total:
			t.Errorf("%s is not there and paints %+v", e.Name, e)
		case m.State != "down" && (len(e.Colours) != theyUse || e.Greys != m.Budget-theyUse):
			t.Errorf("%s uses %d of %d and paints %+v", e.Name, theyUse, m.Budget, e)
		}
		var iWant []string // the colour of each little bar is that of the project that uses it
		for _, r := range m.RunningJobs {
			for _, t := range f.Jobs {
				if t.Project == r.Project && t.Peer == m.Key && t.State == "running" {
					iWant = append(iWant, slices.Repeat([]string{v.Rows[t.Repo+"@main"]}, r.Cores)...)
					break
				}
			}
		}
		if slices.Contains(e.Colours, "") || !slices.Equal(slices.Sorted(slices.Values(e.Colours)), slices.Sorted(slices.Values(iWant))) {
			t.Errorf("%s paints %v and it should be %v (rows %v)", e.Name, e.Colours, iWant, v.Rows)
		}
		free += e.Greys
	}
	if len(v.Peers) != 4 || !strings.Contains(v.Title, fmt.Sprintf("%d cores free", free)) {
		t.Errorf("%q with %d greys: %+v", v.Title, free, v.Peers)
	}
	// A machine held back by the CPU says so, and what it has unused does not count as free.
	n.fine("PATCH", "/config", map[string]any{"settings": map[string]string{"cpu": "[1, 1]"}}, nil)
	p.until("held back", "[...document.querySelectorAll('.machines > li')].filter(l => /CPU at \\d+ %/.test(l.innerText)).length === 3")
	p.until("with no free cores", "!/\\d+ cores? free/.test(document.querySelector('h1').innerText)")
	p.capture("now-held-back-1280")
	p.reviews("with the CPU held back")
	a.write(step, "")
	for _, k := range []*exec.Cmd{x, y, z} {
		k.Wait()
	}
}

// CA-1, CA-9 and CA-13: eight tabs at once, cancelling and relaunching with their two clicks,
// and what is seen when trund stops and comes back.
func TestBrowserLive(t *testing.T) {
	t.Parallel()
	ch := openChrome(t)
	c, a := sharing(t, "a", "b")
	n := a.panel()
	ka := n.key("a")
	x := a.en("things", "--local", "sh", "-c", "i=0; while [ $i -lt 600 ]; do echo line $i; i=$((i+1)); sleep 0.1; done")
	x.Start()
	a.until("it runs", 10*time.Second, func() bool { f := n.snapshot(); return len(f.Jobs) == 1 && f.Jobs[0].State == "running" })
	var ps []*tab
	for range 8 {
		ps = append(ps, ch.opens(n, "/jobs/"+ka+"/1", 1280, false))
	}
	for _, p := range ps {
		p.says("live")
	}
	p := ps[7]
	var before int
	p.until("lines arrive", "document.querySelector('pre.output').childNodes.length > 5")
	p.js("document.querySelector('pre.output').childNodes.length", &before)
	p.until("and they keep arriving", fmt.Sprintf("document.querySelector('pre.output').childNodes.length > %d", before+3))
	p.presses("Cancel")
	p.presses("Cancel the job")
	if err := x.Wait(); x.ProcessState.ExitCode() != 143 {
		t.Errorf("it exits %v", err)
	}
	for i, q := range ps {
		if d := q.until("it is seen cancelled", "document.querySelector('h1').innerText.includes('Cancelled from a.')"); d > 2*time.Second {
			t.Errorf("tab %d takes %s", i, d)
		}
	}
	p.presses("Relaunch") // it is a script: it asks for another click
	p.says("It is a script: relaunching it repeats whatever it does.")
	if len(n.snapshot().Jobs) != 0 {
		t.Error("it is relaunched with a single click")
	}
	p.presses("Relaunch it")
	p.until("it leads to the new one", "location.pathname.endsWith('/2')")
	p.says("live")
	// Now what is launched on the other one is seen in less than a second.
	p.ir("/")
	p.says("1 job running.")
	y := c.eq["b"].en("others", "--local", "sleep", "60")
	y.Start()
	c.eq["b"].until("it runs on b", 10*time.Second, func() bool { return len(c.eq["b"].state().Running) > 0 })
	if d := p.until("it is seen here", "document.querySelector('h1').innerText.includes('2 jobs')"); d > time.Second {
		t.Errorf("it takes %s", d)
	}
	// It is cancelled from the row, with two clicks and without leaving it.
	n.fine("POST", "/jobs/"+ka+"/2/cancel", nil, nil)
	p.says("1 job running.")
	p.presses("Cancel others sleep, no project")
	p.reviews("the row that asks")
	p.presses("Cancel others, yes")
	y.Wait()
	p.says("All free.")
	a.shutDown()
	p.says("There is no connection with trun")
	p.until("the piece, in red", "document.querySelector('header rect').style.fill.includes('--red')")
	a.trun("status")
	p.until("it comes back by itself", "!document.body.innerText.includes('There is no connection with trun')")
	p.mu.Lock()
	p.complaints = slices.DeleteFunc(p.complaints, func(s string) bool {
		return strings.Contains(s, "ERR_CONNECTION_REFUSED") || strings.Contains(s, "ERR_INCOMPLETE")
	}) // while it was stopped
	p.mu.Unlock()
	p.reviews("after coming back")
}

// CA-15, CA-20 and CA-23: with nothing there, each screen says what to do; a failure is found
// with the keyboard; and typing 14 going through 1 asks nothing.
func TestBrowserKeyboard(t *testing.T) {
	t.Parallel()
	ch := openChrome(t)
	c := freshHome(t, "a")
	a := c.eq["a"]
	n := a.panel()
	p := ch.opens(n, "/", 1280, false)
	for _, x := range [][3]string{{"empty-now", "/", "Link your machines."}, {"empty-history", "/history", "There are no jobs yet."}, {"empty-machines", "/machines", "For now, only this one."}, {"empty-settings", "/settings", "They will hold for all your machines."}} {
		for _, width := range []int{1280, 390} {
			p.sizeOf(width, 900)
			p.ir(x[1])
			p.says(x[2])
			p.capture(fmt.Sprintf("%s-%d", x[0], width))
			p.reviews(x[0])
		}
	}
	p.sizeOf(1280, 900)
	a.trun("sh", "-c", "echo Copying build/; echo cp: build/: No such file; exit 4")
	for range 30 { // the others go fine
		a.trun("true")
	}
	p.ir("/history?show=failed")
	p.says("Code 4")
	p.ir("/history")
	p.says("Finished")
	steps := func(until string) {
		t.Helper()
		p.js("(document.querySelector('[aria-labelledby=finished]').scrollIntoView(), 0)", nil)
		for range 60 {
			var yes bool
			if p.js("!!document.activeElement.matches("+quote(until)+")", &yes); yes {
				return
			}
			p.keyCode("Tab")
		}
		t.Fatalf("%s cannot be reached", until)
	}
	steps("[aria-labelledby=finished] .selector button:not([aria-pressed=true])") // 1: the selector
	p.keyCode(" ")                                                                // 2: "Only the ones that fail"
	p.until("only the ones that fail", "document.querySelectorAll('[aria-labelledby=finished] .row').length === 1")
	steps("[aria-labelledby=finished] .row a") // 3: the job
	p.keyCode("Enter")                         // 4: it opens
	p.says("It failed with code 4.")
	p.says("No such file") // whole by now: the buttons arrive with the output
	two := func(name string) {
		t.Helper()
		for _, width := range []int{1280, 390} {
			p.sizeOf(width, 900)
			p.reviews(fmt.Sprintf("%s at %d", name, width))
			p.capture(fmt.Sprintf("%s-%d", name, width))
		}
		p.sizeOf(1280, 900)
	}
	two("job-not-parsed")

	p.ir("/settings")
	p.says("Copies of your code")
	writes := func(ks ...string) {
		t.Helper()
		p.js("(e => (e.focus(), e.select(), 0))(document.getElementById('logs'))", nil)
		for _, k := range ks {
			p.keyCode(k)
		}
	}
	placed := func() string { return strings.TrimSpace(a.trun("config", "get", "cleanup.log_ttl_days").out) }
	writes("1", "4")
	time.Sleep(300 * time.Millisecond)
	if v := placed(); v != "7" {
		t.Errorf("it saves while half typed: %s", v)
	}
	p.keyCode("Enter")
	a.until("14 days", 5*time.Second, func() bool { return placed() == "14" })
	var yes bool
	if p.js("!!document.querySelector('[role=alertdialog]')", &yes); yes {
		t.Error("raising the days deletes nothing: it must not ask")
	}
	writes("3", "Enter")
	p.until("it asks", "document.querySelector('[role=alertdialog]')")
	if p.js("document.querySelector('.setting:has([role=alertdialog]) .t').textContent.includes('Saved')", &yes); yes {
		t.Error("it says Saved while it asks")
	}
	p.until("with what is being asked", "document.getElementById('logs').value === '3'")
	two("settings-confirm")
	if placed() != "14" {
		t.Error("it went down without confirming")
	}
	p.presses("No")
	p.until("back to 14", "document.getElementById('logs').value === '14' && !document.querySelector('[role=alertdialog]')")
	writes("9", "9", "9", "Enter")
	p.says("Type from 1 to 365 days. It has not been saved.")
	p.reviews("an impossible value")
	// Without a session.
	p.presses("Close the session")
	p.says("Open the panel from trun.")
	two("without-token")
	if b := reads(filepath.Join(a.home, "sessions.json")); strings.Contains(b, ":") {
		t.Errorf("the session is still open: %s", b)
	}
}

// CA-14: the states that do not come up every day, each with what can be done.
func TestBrowserStates(t *testing.T) {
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
	a.program("checker", "echo checked")
	a.project("lint", map[string]string{".trun.toml": "[profile.script]\noutputs = []\n"})
	a.launches("lint", "checker").es(t, "missing on b", 0, "checked")
	looks(p, "machine-marked", "/machines/"+kb, "checker", "Try again")
	p.presses("Try lint again")
	p.until("it is ready", "!document.body.innerText.includes('Try again')")
	// The output is no longer there.
	if err := os.Remove(filepath.Join(a.home, "logs", "1.log")); err != nil {
		t.Fatal(err)
	}
	looks(p, "job-without-output", "/jobs/"+ka+"/1", "The output was deleted by the clean-up.", "On b: it does not have checker.")
	// An agent keeps fewer days: confirmation is asked for.
	a.launches("things", "true").es(t, "another", 0)
	fiveDaysAgo := time.Now().AddDate(0, 0, -5)
	if err := os.Chtimes(filepath.Join(a.home, "logs", "2.log"), fiveDaysAgo, fiveDaysAgo); err != nil {
		t.Fatal(err)
	}
	a.agent(".", "config", "set", "cleanup.log_ttl_days", "3").es(t, "an agent lowers it", 0)
	a.until("it is left pending", 8*time.Second, func() bool {
		return slices.ContainsFunc(n.snapshot().Peers, func(m panelPeer) bool { return m.Key == ka && m.Cleanup != nil && m.Cleanup.Asks != nil })
	})
	looks(p, "settings-pending-cleanup", "/settings", "1 output")
	p.presses("No")
	p.until("back to 7", "document.getElementById('logs').value === '7' && !document.querySelector('[role=alertdialog]')")
	// b goes down with a test and a script running.
	q := t.TempDir()
	for _, d := range []string{"one", "script"} {
		os.Mkdir(filepath.Join(q, d), 0o755)
	}
	a.project("api", map[string]string{"pytest.sh": slow(filepath.Join(q, "one"), "a")})
	a.project("script", map[string]string{".trun.toml": "[profile.script]\noutputs = []\n", "x.sh": slow(filepath.Join(q, "script"), "a")})
	x, y := a.en("api", "--cores", "1", "pytest"), a.en("script", "--cores", "1", "sh", "x.sh")
	x.Start()
	notedOnes(a.bench, filepath.Join(q, "one", "b"))
	y.Start()
	notedOnes(a.bench, filepath.Join(q, "script", "b"))
	p.ir("/")
	p.says("2 jobs running.")
	b.shutDown()
	y.Wait()
	x.Wait()
	looks(p, "notice-down", "/", "b disconnected halfway through 2 jobs", "See the history")
	looks(p, "job-relaunched", "/jobs/"+ka+"/3", "The connection with b was cut off and trun relaunched it on a.")
	looks(p, "job-cut-off", "/jobs/"+ka+"/4", "The connection with b was cut off")

	// Without Tailscale on this machine.
	only := freshHome(t, "alone").eq["alone"]
	only.env = append(only.env, "TRUN_TAILSCALE=/not/there")
	looks(ch.opens(only.panel(), "/", 1280, true), "link-without-tailscale", "/link", "Tailscale")

	// With another version of trun, it offers to update them.
	d := freshHome(t, "newer", "older")
	d.eq["newer"].version("200")
	d.eq["older"].version("100")
	d.linkTo("newer", "older")
	m := d.eq["newer"].panel()
	r := ch.opens(m, "/", 1280, false)
	looks(r, "notice-other-version", "/", "another version")
	looks(r, "machine-other-version", "/machines/"+m.key("older"), "Update it")
	r.presses("Close the notice")
	r.until("it closes", "!document.body.innerText.includes('older has another version')")
}
