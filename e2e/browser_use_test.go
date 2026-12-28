package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// focused says where the focus is: the tag, the id and what it reads.
func (p *tab) focused(iWant string) {
	p.t.Helper()
	p.until("the focus on "+iWant, "(e => e.tagName + '#' + e.id + ' ' + (e.ariaLabel || e.innerText))(document.activeElement).includes("+quote(iWant)+")")
}

// R-5, R-19 and CA-14: the whole row opens the job; the focus is not lost either when changing
// screen or when what was pressed disappears; what takes long is said; and "Back" leaves the
// history as it was.
func TestBrowserUse(t *testing.T) {
	t.Parallel()
	ch := openChrome(t)
	c := freshHome(t, "a")
	a := c.eq["a"]
	for range 45 {
		a.trun("--local", "true")
	}
	n := a.panel()
	ka := n.key("a")
	x := a.cmd("--local", "sh", "-c", "trap '' TERM; echo hello; i=0; while [ $i -lt 100 ]; do sleep 0.1; i=$((i+1)); done")
	if err := x.Start(); err != nil {
		t.Fatal(err)
	}
	a.until("it runs", 10*time.Second, func() bool { f := n.snapshot(); return len(f.Jobs) == 1 && f.Jobs[0].State == "running" })
	id := n.snapshot().Jobs[0].ID
	p := ch.opens(n, "/", 1280, false)
	p.says("1 job running.")
	for _, s := range []string{".where", ".time", ".what .faint"} {
		var r []float64
		p.js("(e => { const b = e.getBoundingClientRect(); return [b.x + b.width / 2, b.y + b.height / 2]; })(document.querySelector('.row "+s+"'))", &r)
		for _, kind := range []string{"mousePressed", "mouseReleased"} {
			p.cdpConn("Input.dispatchMouseEvent", mm{"type": kind, "x": r[0], "y": r[1], "button": "left", "clickCount": 1}, nil)
		}
		p.until("pressing "+s+" opens the job", fmt.Sprintf("location.pathname === '/jobs/%s/%d'", ka, id))
		p.focused("H1# Running")
		p.js("(history.back(), 0)", nil)
		p.until("it comes back", "location.pathname === '/' && document.querySelector('.row')")
	}
	// Asking and changing one's mind leaves the focus where it was.
	name := ""
	p.js("document.querySelector('.row .remove button').ariaLabel", &name)
	p.presses(name)
	p.focused("yes")
	p.keyCode("Tab")
	p.focused("No")
	p.keyCode("Enter")
	p.focused(name)
	p.ir(fmt.Sprintf("/jobs/%s/%d", ka, id))
	p.presses("Cancel")
	p.focused("Cancel the job")
	p.presses("No")
	p.focused("BUTTON#cancel Cancel")
	// One that takes long to stop: it is said, it cannot be asked for twice, and the focus is
	// not lost.
	p.presses("Cancel")
	p.presses("Cancel the job")
	p.focused("BUTTON#cancel Cancelling…")
	p.capture("job-cancelling-1280")
	p.reviews("cancelling")
	p.presses("Now")
	p.until("in Now", "location.pathname === '/'")
	p.says("Cancelling…")
	p.reviews("the row being cancelled")
	_ = x.Wait()
	p.says("All free.")

	// "Back" returns to what had been loaded and to the same height.
	p.ir("/history")
	p.presses("See more")
	p.until("there are more", "document.querySelectorAll('[aria-labelledby=finished] .row').length > 40")
	p.js("(scrollTo(0, 1500), 0)", nil)
	p.js("(document.querySelectorAll('[aria-labelledby=finished] .row a')[30].click(), 0)", nil)
	p.says("It ended well")
	p.until("at the very top", "scrollY === 0")
	p.js("(history.back(), 0)", nil)
	p.until("just as it was", "scrollY === 1500 && document.querySelectorAll('[aria-labelledby=finished] .row').length > 40")
	p.focused("H1#")

	// Each setting says in its row that it has been saved.
	p.ir("/settings")
	p.js("(e => (e.value = 'discreet', e.dispatchEvent(new Event('change')), 0))(document.getElementById('cede'))", nil)
	p.until("in its row", "document.getElementById('cede').closest('.setting').innerText.includes('Saved')")
	p.capture("settings-saved-1280")
	// Lowering the days says how much is deleted and, with "Delete", it is deleted.
	oldOne := filepath.Join(a.home, "logs", "1.log")
	fiveDaysAgo := time.Now().AddDate(0, 0, -5)
	if err := os.Chtimes(oldOne, fiveDaysAgo, fiveDaysAgo); err != nil {
		t.Fatal(err)
	}
	p.js("(e => (e.focus(), e.select(), 0))(document.getElementById('logs'))", nil)
	p.keyCode("3")
	p.keyCode("Enter")
	p.says("1 output will be deleted.")
	p.focused("No")
	p.presses("Delete")
	p.focused("INPUT#logs")
	p.until("in its row", "document.getElementById('logs').closest('.setting').innerText.includes('Saved')")
	a.until("it is deleted", 5*time.Second, func() bool { _, err := os.Stat(oldOne); return os.IsNotExist(err) })

	// Raising the days of one does not confirm the lowering of the other that an agent has asked
	// for.
	a.agent(".", "config", "set", "cleanup.log_ttl_days", "2").es(t, "agent", 0)
	p.says("Somebody has asked to keep less time: outputs, 2 days.")
	writes := func(id, v string) {
		p.js("(e => (e.focus(), e.select(), 0))(document.getElementById('"+id+"'))", nil)
		for _, l := range v {
			p.keyCode(string(l))
		}
		p.keyCode("Enter")
	}
	writes("copies", "60")
	p.until("it is saved without asking", "document.getElementById('copies').closest('.setting').innerText.includes('Saved') && document.querySelectorAll('[role=alertdialog]').length === 1")
	if l := n.snapshot().Peers[0].Cleanup; l.Uses != [2]int{3, 60} || l.Asks == nil {
		t.Errorf("it confirms the other one too: %+v", l)
	}
	// And on lowering it, each question is about its own.
	writes("copies", "20")
	p.until("two questions", "document.querySelectorAll('[role=alertdialog]').length === 2")
	p.says("Requested: 2 days, not confirmed.")
	p.capture("settings-two-questions-1280")
	p.reviews("two questions")
	p.js("(document.getElementById('copies').closest('.setting').querySelector('[role=alertdialog] button').click(), 0)", nil)
	p.until("the other one is left", "document.querySelectorAll('[role=alertdialog]').length === 1")
	a.until("only the copies", 5*time.Second, func() bool { l := n.snapshot().Peers[0].Cleanup; return l.Uses == [2]int{3, 20} && l.Asks != nil })
	p.says("outputs, 2 days.")
	p.reviews("the pending clean-up")

	var yes bool
	// A question that arrives does not take the focus from the one being answered.
	p.presses("No")
	p.until("none", "!document.querySelector('[role=alertdialog]')")
	writes("copies", "10")
	p.focused("No")
	a.agent(".", "config", "set", "cleanup.log_ttl_days", "2").es(t, "agent", 0)
	p.until("two questions", "document.querySelectorAll('[role=alertdialog]').length === 2")
	time.Sleep(200 * time.Millisecond)
	if p.js("!!document.activeElement.closest('.setting')?.querySelector('#copies')", &yes); !yes {
		t.Error("the focus goes to the other question")
	}
	// Nor does a field keep some days that have not been saved, on moving to another without
	// answering.
	writes("logs", "1")
	p.until("the one about the outputs", "document.getElementById('logs').closest('.setting').querySelector('[role=alertdialog]')")
	p.until("copies, as it was", "document.getElementById('copies').value === '20'")
	p.js("(document.getElementById('logs').closest('.setting').querySelector('[role=alertdialog] button:last-child').click(), 0)", nil)
	p.until("the other one is left", "document.querySelectorAll('[role=alertdialog]').length === 1")

	// What is opened with trun stopped is seen as soon as it comes back, without reloading.
	a.project("web", map[string]string{"x": "1"})
	a.launches("web", "--local", "true").es(t, "one with a project", 0)
	for _, x := range []struct{ path, before, later string }{
		{"/jobs/" + ka + "/2", "It cannot be seen now.", "Journey"},
		{"/history", "trun does not answer", "What reserves the most cores"},
		{"/machines/" + ka, "CPU, last hour", "Ready"},
		{"/settings", "Other agents", "Copy the text"},
		{"/link?install", "trun does not answer", "curl"},
	} {
		p.ir("/")
		p.says("All free.")
		a.shutDown()
		p.says("There is no connection with trun")
		p.js("(history.pushState(null, '', '"+x.path+"'), dispatchEvent(new PopStateEvent('popstate')), 0)", nil)
		p.says(x.before)
		p.capture("without-trun" + strings.ReplaceAll(strings.Split(x.path, "?")[0], "/", "-") + "-1280")
		p.reviews("without trun at " + x.path)
		var ya bool
		if p.js("document.body.innerText.includes('"+x.later+"')", &ya); ya {
			t.Errorf("%s: it already says %s", x.path, x.later)
		}
		a.trun("status")
		p.says(x.later)
		p.until("without the notice", "!document.body.innerText.includes('trun does not answer')")
	}

	// Changing the name and changing one's mind.
	p.ir("/machines/" + ka)
	p.presses("Rename")
	p.focused("INPUT")
	p.keyCode("Escape")
	p.focused("BUTTON#rename")
}

// CA-2 with the real browser: the code gets in, and stays neither in the address nor in the
// history.
func TestBrowserEnter(t *testing.T) {
	t.Parallel()
	ch := openChrome(t)
	root, code, _ := strings.Cut(freshHome(t, "a").eq["a"].address(), "/#c=")
	p := ch.newer(root, 1280, false)
	enters := func() {
		p.cdpConn("Page.navigate", mm{"url": root + "/#c=" + code}, nil)
		p.until("it loads", "document.querySelector('main h1')?.textContent.trim()")
	}
	enters()
	p.says("Link your machines.")
	var h struct{ Entries []struct{ URL string } }
	p.cdpConn("Page.getNavigationHistory", mm{}, &h)
	var d string
	p.js("location.href", &d)
	if strings.Contains(d+fmt.Sprint(h), code) {
		t.Errorf("the code is still in %s %v", d, h)
	}
	// The same link again, in a browser without a session.
	p.js("(localStorage.clear(), 0)", nil)
	p.cdpConn("Page.navigate", mm{"url": "about:blank"}, nil)
	enters()
	p.says("That link has already been used or has expired.")
}

// R-3 and R-9: a job that is already open finds out that its machine goes away, and that it
// comes back.
func TestBrowserWithoutItsMachine(t *testing.T) {
	t.Parallel()
	ch := openChrome(t)
	c, a := sharing(t, "a", "b")
	b, n := c.eq["b"], a.panel()
	kb := n.key("b")
	b.launches("things", "--local", "sh", "-c", "echo hello").es(t, "one", 0)
	a.until("its digest arrives", 5*time.Second, func() bool { return len(n.finishedJobs("")) == 1 })
	x := b.en("things", "--local", "sh", "-c", "echo hello; sleep 60")
	if err := x.Start(); err != nil {
		t.Fatal(err)
	}
	defer x.Process.Kill()
	a.until("it runs", 10*time.Second, func() bool { return len(n.snapshot().Jobs) == 1 })
	p, q := ch.opens(n, "/jobs/"+kb+"/2", 1280, false), ch.opens(n, "/jobs/"+kb+"/1", 1280, false)
	p.says("live")
	q.says("It ended well")
	b.shutDown()
	a.until("it is seen offline", 20*time.Second, func() bool {
		return slices.ContainsFunc(n.snapshot().Peers, func(m panelPeer) bool { return m.Key == kb && m.State == "down" })
	})
	p.says("There is no connection with b.")
	p.until("with nothing to press", "!document.querySelector('.headline button') && !document.body.innerText.includes('Output live')")
	p.mu.Lock() // what was asked of b while it is not there gives an error on purpose
	p.complaints = nil
	p.mu.Unlock()
	p.capture("job-without-its-machine-1280")
	p.reviews("running, without its machine")
	q.says("It cannot be relaunched. There is no connection with b.")
	q.reviews("finished, without its machine")
	b.trun("status")
	q.until("it comes back", "document.getElementById('rerun')?.getAttribute('aria-disabled') === null")
	q.says("hello")
}

// States that have no mock-up: they are shown to the person before closing.
func TestBrowserMoreStates(t *testing.T) {
	t.Parallel()
	ch := openChrome(t)
	_, a := sharing(t, "a", "b")
	n := a.panel()
	ka, kb := n.key("a"), n.key("b")
	p := ch.opens(n, "/", 1280, false)
	looks := func(name, path string, says ...string) {
		t.Helper()
		for _, x := range []struct {
			width int
			light bool
		}{{390, false}, {1280, true}, {1280, false}} {
			p.sizeOf(x.width, 900)
			p.cdpConn("Emulation.setEmulatedMedia", mm{"features": []mm{{"name": "prefers-color-scheme", "value": map[bool]string{true: "light", false: "dark"}[x.light]}}}, nil)
			if path != "" {
				p.ir(path)
			}
			for _, d := range says {
				p.says(d)
			}
			what := fmt.Sprintf("%s-%d%s", name, x.width, map[bool]string{true: "-light"}[x.light])
			p.capture(what)
			p.reviews(what)
		}
	}
	looks("now-free", "/", "All free.")
	a.launches("things", "--local", "--timeout", "1", "sh", "-c", "sleep 9")
	looks("job-timeout", "/jobs/"+ka+"/1", "It was stopped after 1 second.", "It was running on a and was stopped at")
	a.project("nothing", map[string]string{"pytest.sh": "echo 'collected 0 items'; echo 'no tests ran in 0.01s'; exit 5\n"})
	a.launches("nothing", "--local", "pytest")
	looks("job-no-tests", "/jobs/"+ka+"/2", "No test was run.")

	// Paused, with one running and another that never gets to start.
	x := a.en("slow", "--host", "b", "--cores", "1", "sh", "-c", "sleep 60")
	if err := x.Start(); err != nil {
		t.Fatal(err)
	}
	a.until("it runs", 10*time.Second, func() bool { return len(n.snapshot().Jobs) == 1 && n.snapshot().Jobs[0].State == "running" })
	n.fine("POST", "/queue/pause", nil, nil)
	y := a.en("another", "true")
	if err := y.Start(); err != nil {
		t.Fatal(err)
	}
	a.until("wait", 10*time.Second, func() bool { return len(n.snapshot().Jobs) == 2 })
	looks("now-paused", "/", "The queue is paused. 1 job waiting.", "Resume")
	n.fine("POST", "/jobs/"+ka+"/4/cancel", nil, nil)
	_ = y.Wait()
	looks("job-never-started", "/jobs/"+ka+"/4", "It never started.")
	n.fine("POST", "/queue/resume", nil, nil)

	// While the dependencies are being installed, the row says so instead of the machine.
	ready := filepath.Join(t.TempDir(), "ready")
	a.project("web", map[string]string{"x.lock": "1", "pytest.sh": "echo '3 passed in 0.10s'\n", ".trun.toml": "[dependencies]\ninstall = \"sh ./i.sh\"\nlockfiles = [\"x.lock\"]\n",
		"i.sh": "while [ ! -f " + ready + " ]; do sleep 0.1; done\n"})
	z := a.en("web", "--host", "b", "--cores", "1", "pytest")
	if err := z.Start(); err != nil {
		t.Fatal(err)
	}
	looks("now-installing", "/", "Installing dependencies on b")
	looks("job-installing", "/jobs/"+ka+"/5", "Installing dependencies on b.")
	a.write(ready, "")
	_ = z.Wait()

	// Unlinking with a job running warns that it is cut off.
	p.ir("/machines/" + kb)
	p.presses("Unlink")
	looks("machine-unlink", "", "Unlink b?", "It has 1 job running that will be cut off: sh of slow.")
	p.presses("No")
	p.focused("BUTTON#unlink")
	n.fine("POST", "/jobs/"+ka+"/3/cancel", nil, nil)
	_ = x.Wait()
	looks("job-cancelled", "/jobs/"+ka+"/3", "Cancelled from a.", "It was running on b and was stopped at")

	// config.toml with a typo.
	cfg := filepath.Join(a.home, "config.toml")
	good := reads(cfg)
	a.write(cfg, strings.Replace(good, "cpu_high = ", "cpu_high = = ", 1))
	a.until("it warns", 8*time.Second, func() bool { return n.snapshot().Config != "" })
	looks("settings-broken-config", "/settings", "config.toml has an error", "line")
	looks("notice-broken-config", "/", "config.toml has an error", "See Settings")
	a.write(cfg, good)

	// b is missing what the project asks for: it can be looked at again.
	a.program("flutter", "echo '00:01 +1: All tests passed!'")
	a.trun("config", "set", "admission.admit_spacing_s", "0") // it also rereads the environment
	a.project("app", map[string]string{".trun.toml": "[project]\nrequires = [\"flutter\"]\n", "pubspec.yaml": "name: app\n"})
	a.until("a has it", 15*time.Second, func() bool { return a.launches("app", "flutter", "test").code == 0 })
	looks("machine-lacks", "/machines/"+kb, "It lacks flutter", "Try again")

	// Two that clashed on this machine, and that can be tried again (0006, R-9).
	q := t.TempDir()
	port := map[string]string{"pytest.sh": "mkdir " + q + "/p || { echo EADDRINUSE; echo '1 failed in 0.01s'; exit 1; }\ntouch " + q + "/on; sleep 2; rmdir " + q + "/p\n" + passes}
	clash := func(one, two string) {
		os.Remove(q + "/on")
		first := a.starts(a.en(one, "--local", "--cores", "1", "pytest"))
		a.runs("the first one", q+"/on")
		a.launches(two, "--local", "--cores", "1", "pytest").es(t, "they clash", 0, "it clashed with")
		first.ends(t)
	}
	a.git(a.project("shop", port), "worktree", "add", "-q", "../shop-2")
	clash("shop", "shop-2")
	looks("machine-clashed", "/machines/"+ka, "What clashed", "shop: two pytest", "One at a time until", "(a port in use)")
	p.presses("Try shop again")
	p.until("it is let go", "!document.body.innerText.includes('What clashed')")
	a.write(filepath.Join(a.dir, "plain", "pytest.sh"), port["pytest.sh"]) // a folder without git: only what clashed in it is told
	clash("plain", "plain")
	looks("machine-clashed-folder", "/machines/"+ka, "What clashed", "plain: two pytest")
	var listed bool
	if p.js(`[...document.querySelectorAll('li')].some(l => l.innerText.includes('plain') && l.innerText.includes('Ready'))`, &listed); listed {
		t.Error("a folder without git is listed as a project")
	}
	p.presses("Try plain again")
	p.until("it is let go too", "!document.body.innerText.includes('What clashed')")

	// The setting that changed by itself, and back (0006, R-16).
	n.fine("POST", "/machines/"+kb+"/unlink", map[string]any{"delete": false}, nil)
	a.asBefore(`"repo"`)
	a.trun("status")
	looks("notice-at-once", "/", "Jobs of the same project can now run at once", "Back to one")
	p.presses("Back to one")
	p.until("the notice goes", "!document.body.innerText.includes('can now run at once')")
	if s := a.atOnce(); s != "repo" {
		t.Errorf("back to one: %s", s)
	}

	// trun parado.
	p.ir("/")
	a.shutDown()
	p.says("There is no connection with trun")
	p.capture("without-trun-1280")
	p.sizeOf(390, 900)
	p.capture("without-trun-390")
}

// CA-10: linking from the panel, with what is seen at each step.
func TestBrowserLink(t *testing.T) {
	t.Parallel()
	ch := openChrome(t)
	c := freshHome(t, "a", "b", "c")
	a := c.eq["a"]
	c.eq["b"].trun("status")
	c.eq["c"].trun("status")
	n := a.panel()
	p := ch.opens(n, "/link", 1280, false)
	p.says("Link 2 machines")
	for _, width := range []int{390, 1280} {
		p.sizeOf(width, 900)
		p.capture(fmt.Sprintf("link-choose-%d", width))
		p.reviews("choosing")
	}
	p.presses("Link 2 machines")
	p.says("Linking 2 machines.")
	p.says("Accept it on that machine")
	for _, width := range []int{390, 1280} {
		p.sizeOf(width, 900)
		p.capture(fmt.Sprintf("link-wait-%d", width))
		p.reviews("waiting to be accepted")
	}
	m := ch.opens(c.eq["b"].panel(), "/", 1280, false)
	m.says("wants to link")
	m.capture("notice-request-1280")
	m.presses("Accept")
	l := c.eq["c"].panel()
	answers := func(yes bool) {
		a.until("the request reaches c", 15*time.Second, func() bool {
			for _, y := range l.snapshot().Notices {
				if y.Kind == "request" {
					l.fine("POST", "/link/answer", map[string]any{"id": y.ID, "yes": yes}, nil)
					return true
				}
			}
			return false
		})
	}
	answers(false)
	p.says("One linked and one not.")
	p.focused("H1#")
	for _, width := range []int{390, 1280} {
		p.sizeOf(width, 900)
		p.capture(fmt.Sprintf("link-failure-%d", width))
		p.reviews("one did not want to")
	}
	p.presses("Try again")
	p.says("Linking c.")
	answers(true)
	p.says("They now work together.")
	p.focused("H1# They now work together.")
	for _, width := range []int{390, 1280} {
		p.sizeOf(width, 900)
		p.capture(fmt.Sprintf("link-done-%d", width))
		p.reviews("ready")
	}
	if f := n.snapshot(); len(f.Peers) != 3 {
		t.Errorf("there are %+v", f.Peers)
	}
	p.ir("/link")
	p.says("There is none to link now.")
	p.presses("Install trun on another machine")
	p.says("Paste a line in its terminal.")
}
