package e2e

import (
	"fmt"
	"os"
	"testing"
	"time"
)

// 0015, R-18 and CA-22: a suite that two machines run says so in Now, on its page and in History, while it
// runs and once it ends, on the panel of either of them.
func TestBrowserSuite(t *testing.T) {
	t.Parallel()
	ch := openChrome(t)
	s := shares(t, "a", func(q string) map[string]string {
		return from(8, q, `both = ran

def ran(n): # it goes on once it has been looked at
    while os.path.exists(q + '/first') and not os.path.exists(q + '/go'):
        time.sleep(0.05)
    both(n)

def test_there():
    ran('there')
    if os.path.exists(q + '/change'): # the code, with something of b left to run again
        if where == 'a' and 'b test' in open(q + '/ran').read():
            open('new.txt', 'w').close()
        assert where == 'a'
`)
	})
	n := s.a.panel()
	ka, kb := n.key("a"), n.key("b")
	p := ch.opens(n, "/", 1280, false)
	looks := func(name, path string, says ...string) {
		t.Helper()
		for _, x := range []struct {
			width int
			light bool
		}{{390, false}, {390, true}, {1280, true}, {1280, false}} {
			p.sizeOf(x.width, 900)
			p.cdpConn("Emulation.setEmulatedMedia", mm{"features": []mm{{"name": "prefers-color-scheme", "value": map[bool]string{true: "light", false: "dark"}[x.light]}}}, nil)
			p.ir(path)
			for _, d := range says {
				p.says(d)
			}
			what := fmt.Sprintf("%s-%d%s", name, x.width, map[bool]string{true: "-light"}[x.light])
			p.capture(what)
			p.reviews(what)
		}
	}
	// bar is a thin one on the machine that helps, and it leads to the page of the job.
	bar := func(p *tab, page, says string) {
		t.Helper()
		p.until("a bar "+says, "[...document.querySelectorAll('.bar.helps')].some(e => e.pathname === "+quote(page)+" && e.ariaLabel.startsWith("+quote(says)+") && e.parentElement.getAttribute('aria-labelledby') === "+quote("c-"+kb)+")")
	}
	begins := func() (*launched, string) {
		t.Helper()
		x := s.a.en(s.d, "pytest", "-n", "2")
		x.Env = append(x.Env, "CLAUDECODE=1")
		l := s.a.starts(x)
		s.a.until("both are on it", time.Minute, func() bool { return exists(s.q + "/joined") })
		return l, fmt.Sprintf("/jobs/%s/%d", ka, n.snapshot().Jobs[0].ID)
	}

	p.says("All free.")
	o := ch.opens(s.b.panel(), "/", 1280, false) // on the panel of the other one, the same
	o.says("All free.")
	l, page := begins()
	o.says("a, with 2 cores, and b, with 2")
	o.ir(page)
	o.says("They share out its files.")
	o.says("b joined")
	o.ir("/history")
	bar(o, page, "pytest in p@main, helping a, ")
	p.says("a, with 2 cores, and b, with 2") // without loading it again
	looks("suite-now", "/", "a, with 2 cores, and b, with 2")
	looks("suite-running", page, "on a and b.", "They share out its files.", "b joined", "With 2 cores, because it had room that nobody wanted", "It is what a writes. What b writes is added at the end.")
	p.ir("/history")
	bar(p, page, "pytest in p@main, helping a, ")
	p.ir(page)
	p.says("They share out its files.")
	s.a.write(s.q+"/go", "")
	r := l.ends(t)
	r.es(t, "shared", 0, "64 passed on 2 machines")
	p.says("64 tests pass.")
	looks("suite-ended", page, "which did it with b in", "Who ran the tests", "b helped", "Each pytest only counts its own part. The total is the one at the top.")
	var each []int
	p.js("[...document.querySelectorAll('[aria-labelledby=who] li')].map(e => +e.querySelector('div').lastElementChild.innerText)", &each)
	if ran := s.ran(); len(each) != 2 || each[0] != len(ran["a"]) || each[1] != len(ran["b"]) {
		t.Errorf("it says %v, and a ran %d and b %d", each, len(ran["a"]), len(ran["b"]))
	}
	looks("suite-history", "/history", "a and b", "64 pass", "helping another machine")
	bar(p, page, "pytest in p@main, helping a, ")

	o.says("a and b") // without loading it again
	o.ir(page)
	o.says("Who ran the tests")
	o.says("b helped")

	// If the code changes in the middle it is repeated whole: what each one ran is not the result.
	if err := os.Remove(s.q + "/go"); err != nil {
		t.Fatal(err)
	}
	s.waits("a")
	s.a.write(s.q+"/change", "")
	p.ir("/history")
	p.says("64 pass")
	l, page = begins()
	bar(p, page, "pytest in p@main, helping a, ") // without loading it again
	s.a.write(s.q+"/go", "")
	r = l.ends(t)
	r.es(t, "repeated", 0)
	p.ir(page)
	p.says("it has been repeated whole")
	p.says("b helped")
	p.until("no share of each one", "!document.body.innerText.includes('Who ran the tests') && !document.body.innerText.includes('only counts its own part')")
	s.failed(t, r)

	// Stopped halfway, it is still said that it was on both.
	if err := os.Remove(s.q + "/go"); err != nil {
		t.Fatal(err)
	}
	s.waits("a")
	l, page = begins()
	p.ir(page)
	p.says("They share out its files.")
	p.presses("Cancel")
	p.presses("Cancel the job")
	l.ends(t).es(t, "cancelled", 143)
	p.says("It was running on a and b and was stopped")
	p.says("b helped")
	p.ir("/history")
	bar(p, page, "pytest in p@main, helping a, ")
}
