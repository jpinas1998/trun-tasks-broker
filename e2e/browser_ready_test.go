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

// 0007, CA-20 and CA-25: the page of a machine shows how what each project needs is there, what is
// installed for others and when it is cleaned; the maximum is changed and confirmed there; and "Now"
// tells what is being prepared, which can be cancelled.
func TestBrowserReady(t *testing.T) {
	t.Parallel()
	ch := openChrome(t)
	c, a := sharing(t, "a", "b", "c")
	b, q := c.eq["b"], t.TempDir()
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

	// One works there, another one does not load, and the third is being prepared.
	installs := func(check string) map[string]string {
		f := needy(q, check, passes)
		f[".gitignore"], f["i.sh"] = "node_modules\n", "[ $MACHINE = a ] && exit; mkdir -p node_modules; head -c 3145728 /dev/zero > node_modules/big\n"
		return f
	}
	a.project("api", installs(lists))
	a.launches("api", "--host", "b", "pytest").es(t, "api", 0, "runs on b")
	a.project("shop", installs("[ $MACHINE = a ] || { echo \"KeyError: 'SECRET_KEY'\"; exit 4; }; "+lists))
	a.tries("b", "shop", "unchecked", a.en("shop", "pytest")).es(t, "shop", 0, "runs on a")
	a.recipeIs("b", "shop", "broken") // here, with the same code, it loads
	copies, _ := filepath.Glob(filepath.Join(b.home, "work", "*", "*@*"))
	for _, f := range copies {
		if at := time.Now().Add(-48 * time.Hour); strings.Contains(f, "/api@") {
			if err := os.Chtimes(f, at, at); err != nil {
				t.Fatal(err)
			}
		}
	}
	if code, s := a.terminal("prune").end(); code != 0 { // it also looks at how much there is
		t.Fatalf("prune: %d %s", code, s)
	}
	a.project("web", needy(q, lists, passes))
	hold := filepath.Join(t.TempDir(), "hold")
	x := a.en("web", "pytest")
	x.Env = append(x.Env, "HOLD="+hold)
	job := a.starts(x)
	a.recipeIs("b", "web", "trying")
	looks("now-preparing", "/", "Being prepared", "Preparing its environment on b and c", "1 job running.")
	looks("machine-ready", "/machines/"+kb, "shop: pytest", "Does not work", "KeyError: 'SECRET_KEY'. To see how to fix it: trun recipe, in its folder.", "Being prepared for", "Ready",
		"Installed for other machines", "6 MB", "of 10 GB", "Last clean-up")
	p.ir("/")
	p.presses("Cancel web@main pytest") // the one of the job comes first
	p.presses("No")
	var found bool
	if p.js(`(() => { const b = document.querySelector('#prepared')?.closest('section').querySelector('.remove button'); b?.click(); return !!b; })()`, &found); !found {
		t.Fatal("what is being prepared cannot be cancelled")
	}
	p.presses("Cancel web@main, yes")
	a.recipeIs("b", "web", "cancelled")
	p.until("it goes from Now", "!document.body.innerText.includes('Being prepared')")
	a.write(hold, "")
	job.ends(t).es(t, "the job goes on", 0, "runs on a")
	p.ir("/machines/" + kb)
	p.says("Its preparation was cancelled")
	p.presses("Try shop: pytest again")
	p.until("it is said that it did not work until it is tried", "!document.body.innerText.includes('Try again') && document.body.innerText.includes('It will be tried with the next job.')")
	p.says("Does not work")

	// The maximum: a lower one deletes nothing until a person has seen how much.
	there := func() bool {
		return slices.ContainsFunc(copies, func(f string) bool {
			_, err := os.Stat(filepath.Join(f, "node_modules", "big"))
			return err == nil && strings.Contains(f, "/api@")
		})
	}
	types := func(id, v string) {
		t.Helper()
		p.js(fmt.Sprintf(`(() => { const i = document.getElementById(%q); i.focus(); i.value = %q; i.oninput({ target: i }); i.blur(); })()`, id, v), nil)
	}
	a.project("late", installs(lists))
	a.launches("late", "--host", "b", "pytest").es(t, "late", 0, "runs on b")
	late, _ := filepath.Glob(filepath.Join(b.home, "work", "*", "late@*"))
	for _, f := range late { // nobody has looked at it since
		at := time.Now().Add(-47 * time.Hour)
		_ = os.Chtimes(f, at, at)
	}
	types("most", "a lot")
	p.says("Type a number of GB, such as 10.")
	types("most", "0.004")
	looks("machine-maximum", "", "Keep what is installed under 0.004 GB?", "Now the maximum is 10 GB. The 6 MB unused for longest would be deleted", "Delete 6 MB")
	p.presses("No")
	p.until("back to 10", "document.getElementById('most').value === '10' && !document.querySelector('[role=alertdialog]')")
	b.trun("config", "set", "cleanup.deps_max_gb", "0.004")
	p.says("Somebody has asked for it.")
	if !there() {
		t.Error("it has been deleted without a person")
	}
	p.presses("Delete 6 MB")
	p.until("it is confirmed", "!document.querySelector('[role=alertdialog]') && document.body.innerText.includes('of 0.004 GB')")
	a.until("it is deleted", 10*time.Second, func() bool { return !there() })
	p.says("Today, ") // the last clean-up
	p.says("Tomorrow, ")

	// How often, for all of them.
	p.ir("/settings")
	types("every", "31")
	p.says("Type from 1 to 30 days.")
	types("every", "3")
	p.says("Saved")
	b.until("b cleans every 3 days", 10*time.Second, func() bool { return strings.Contains(b.trun("config").out, "every_days = 3") })
	looks("settings-every", "/settings", "Clean every")
	looks("machine-own-installed", "/machines/"+ka, "What it can do")

	// After updating from a version with no maximum, with the disk short: nobody has said yes yet.
	b.shutDown()
	for _, f := range copies {
		at := time.Now().Add(-48 * time.Hour)
		_ = os.Chtimes(f, at, at)
	}
	if err := os.Remove(filepath.Join(b.home, "cleaned.json")); err != nil {
		t.Fatal(err)
	}
	b.trun("config", "set", "cleanup.min_free_gb", "100000")
	b.trun("config", "set", "cleanup.deps_max_gb", "10")
	b.trun("status")
	a.until("b comes back", 20*time.Second, func() bool { return a.relaunched("b").State != "down" })
	if code, s := a.terminal("prune").waits("Keep to that maximum", "n\n").end(); code != 0 {
		t.Fatalf("prune: %d %s", code, s)
	}
	looks("machine-first-low", "/machines/"+kb, "It is low on disk and takes no jobs", "What was installed here for other machines takes up 3 MB.", "Delete 3 MB", "Your folders are not touched.")
	var noes bool
	if p.js("[...document.querySelectorAll('[role=alertdialog] button')].some(b => b.innerText === 'No')", &noes); noes {
		t.Error("there is nothing to go back to: it can only be left waiting")
	}
	b.trun("config", "set", "cleanup.min_free_gb", "5")
	p.until("with room there is nothing to ask", "!document.querySelector('[role=alertdialog]')")
}

// 0012, CA-13 and CA-19: a machine names once what several copies share, with how many use it, and one
// that cannot share says so.
func TestBrowserShared(t *testing.T) {
	ch := openChrome(t)
	s := sharedOnB(t)
	n := s.panel()
	kb := n.key("b")
	p := ch.opens(n, "/", 1280, false)
	looks := func(name string, says ...string) {
		t.Helper()
		n.fine("POST", "/machines/"+kb+"/deps_max", map[string]any{"gb": 20}, nil) // it measures what there is
		for _, x := range []struct {
			width int
			light bool
		}{{390, false}, {1280, true}, {1280, false}} {
			p.sizeOf(x.width, 900)
			p.cdpConn("Emulation.setEmulatedMedia", mm{"features": []mm{{"name": "prefers-color-scheme", "value": map[bool]string{true: "light", false: "dark"}[x.light]}}}, nil)
			p.ir("/machines/" + kb)
			for _, d := range says {
				p.says(d)
			}
			what := fmt.Sprintf("%s-%d%s", name, x.width, map[bool]string{true: "-light"}[x.light])
			p.capture(what)
			p.reviews(what)
		}
	}
	s.project("web", web(nil))
	s.worktree("web", "web-2", nil)
	s.project("shop", web(map[string]string{".trun.toml": "[dependencies]\nshare = false\n"}))
	for _, d := range []string{"web", "web-2", "shop"} {
		s.launches(d, "--host", "b", "vitest").es(t, d, 0, "vitest on b")
	}
	looks("machine-shared", "web, Node · 2 copies", "shop@main", "Installed for other machines")

	s.b.shutDown()
	s.b.env = append(s.b.env, "TRUN_TEST_CLONE=no")
	s.b.trun("status")
	s.until("b comes back", 20*time.Second, func() bool { return s.relaunched("b").State != "down" })
	looks("machine-cannot-share", "trun cannot share dependencies on this machine: each copy installs its own.")
}
