package e2e

import (
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// CA-9: the live output neither stalls nor goes blank: on opening its address or reloading, with
// a burst, and if the connection between the two machines is cut for a moment. And what was
// about to be cancelled is not relaunched if it ends before the second click.
func TestNavegadorSalida(t *testing.T) {
	t.Parallel()
	ch := openChrome(t)
	c, a := sharing(t, "a", "b")
	b, n, q := c.eq["b"], a.panel(), t.TempDir()
	ka, kb := n.key("a"), n.key("b")
	present := func(f string) string { return filepath.Join(q, f) }
	script := func(f string) string {
		return "echo $$ > " + present(f) + "; echo x >> " + present(f+".times") + "; while [ ! -f " + present(f+".end") + " ]; do echo line; [ -f " + present(f+".now") + " ] && { rm " + present(f+".now") + "; seq 1 60000; }; sleep 0.1; done; echo LAST"
	}
	peerNodes := "document.querySelector('pre.output')?.childNodes.length"
	grows := func(p *tab, what string) {
		t.Helper()
		var k int
		p.until("there are lines "+what, peerNodes+" > 2")
		p.js(peerNodes, &k)
		p.until("and they keep arriving "+what, peerNodes+" > "+fmt.Sprint(k+8))
	}

	x := a.en("things", "--local", "--cores", "1", "sh", "-c", script("one"))
	x.Start()
	pidOfPath(a.bench, present("one"))
	p := ch.opens(n, "/jobs/"+ka+"/1", 1280, false)
	grows(p, "on opening")
	p.cdpConn("Page.reload", mm{}, nil)
	time.Sleep(300 * time.Millisecond)
	grows(p, "on reloading")
	a.write(present("one.now"), "")
	p.until("the burst fits", peerNodes+" >= 5000 && "+peerNodes+" <= 5001 && document.querySelector('pre.output').textContent.includes('\\n60000\\n')")
	p.presses("Cancel")
	p.focused("Cancel the job")
	a.write(present("one.end"), "")
	x.Wait()
	p.says("It ended well")
	p.until("the end", "document.querySelector('pre.output').textContent.endsWith('LAST\\n')")
	p.focused("H1#")
	p.keyCode("Enter")
	p.reviews("it ended while it was asking")
	time.Sleep(time.Second)
	if v := strings.Count(reads(present("one.times")), "x"); v != 1 {
		t.Errorf("the script has run %d times", v)
	}

	y := b.en("things", "--local", "--cores", "1", "sh", "-c", script("two"))
	y.Start()
	pidOfPath(b.bench, present("two"))
	a.until("it is seen", 10*time.Second, func() bool { return len(n.snapshot().Jobs) == 1 })
	p = ch.opens(n, "/jobs/"+kb+"/1", 1280, false)
	grows(p, "from the other machine")
	for _, e := range c.eq {
		e.wifi.cut()
	}
	time.Sleep(500 * time.Millisecond)
	for _, e := range c.eq {
		e.wifi.open(t)
	}
	a.until("it comes back", 30*time.Second, func() bool { return a.relaunched("b").State != "down" && len(n.snapshot().Jobs) == 1 })
	time.Sleep(3 * time.Second)
	grows(p, "after the cut")
	// And if trund restarts, watching it from the other machine or reloading at that moment.
	q2 := ch.opens(b.panel(), "/jobs/"+kb+"/1", 1280, false)
	grows(q2, "on its machine")
	b.shutDown()
	a.until("down", 20*time.Second, func() bool { return a.relaunched("b").State == "down" })
	b.trun("status")
	q2.cdpConn("Page.reload", mm{}, nil)
	p.until("it is known that it goes on", "document.querySelector('h1').innerText.includes('Running')")
	time.Sleep(3 * time.Second)
	grows(p, "after the other one restarts")
	grows(q2, "reloading while it restarts")
	b.write(present("two.end"), "")
	y.Wait()
	for _, p := range []*tab{p, q2} {
		p.until("the end, too", "document.querySelector('pre.output').textContent.endsWith('LAST\\n')")
	}
}

// R-1: with trun stopped, any program that has its port does not receive the token.
func TestNavegadorPuertoAjeno(t *testing.T) {
	t.Parallel()
	ch := openChrome(t)
	a := freshHome(t, "a").eq["a"]
	n := a.panel()
	p := ch.opens(n, "/", 1280, false)
	p.says("Link your machines.")
	a.shutDown()
	l, err := net.Listen("tcp", strings.TrimPrefix(n.root, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	var asking, tokens atomic.Int32
	other := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asking.Add(1)
		if r.Header.Get("X-Trun-Session") != "" {
			tokens.Add(1)
		}
	})}
	go other.Serve(l)
	a.until("the page tries", 15*time.Second, func() bool { return asking.Load() > 2 })
	other.Close()
	if tokens.Load() > 0 {
		t.Error("it gives it the token")
	}
	a.trun("status")
	p.until("it comes back by itself", "document.body.innerText.includes('Link your machines.') && !document.body.innerText.includes('There is no connection with trun')")
}
