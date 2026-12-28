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
		return "echo $$ > " + present(f) + "; echo x >> " + present(f+".veces") + "; while [ ! -f " + present(f+".fin") + " ]; do echo linea; [ -f " + present(f+".ya") + " ] && { rm " + present(f+".ya") + "; seq 1 60000; }; sleep 0.1; done; echo ULTIMA"
	}
	peerNodes := "document.querySelector('pre.salida')?.childNodes.length"
	grows := func(p *tab, what string) {
		t.Helper()
		var k int
		p.until("hay líneas "+what, peerNodes+" > 2")
		p.js(peerNodes, &k)
		p.until("y siguen llegando "+what, peerNodes+" > "+fmt.Sprint(k+8))
	}

	x := a.en("cosas", "--local", "--cores", "1", "sh", "-c", script("uno"))
	x.Start()
	pidOfPath(a.bench, present("uno"))
	p := ch.opens(n, "/trabajos/"+ka+"/1", 1280, false)
	grows(p, "al abrir")
	p.cdpConn("Page.reload", mm{}, nil)
	time.Sleep(300 * time.Millisecond)
	grows(p, "al recargar")
	a.write(present("uno.ya"), "")
	p.until("la ráfaga cabe", peerNodes+" >= 5000 && "+peerNodes+" <= 5001 && document.querySelector('pre.salida').textContent.includes('\\n60000\\n')")
	p.presses("Cancelar")
	p.focused("Cancelar el trabajo")
	a.write(present("uno.fin"), "")
	x.Wait()
	p.says("Terminó bien")
	p.until("el final", "document.querySelector('pre.salida').textContent.endsWith('ULTIMA\\n')")
	p.focused("H1#")
	p.keyCode("Enter")
	p.reviews("acabó mientras se preguntaba")
	time.Sleep(time.Second)
	if v := strings.Count(reads(present("uno.veces")), "x"); v != 1 {
		t.Errorf("el script ha corrido %d veces", v)
	}

	y := b.en("cosas", "--local", "--cores", "1", "sh", "-c", script("dos"))
	y.Start()
	pidOfPath(b.bench, present("dos"))
	a.until("se ve", 10*time.Second, func() bool { return len(n.snapshot().Jobs) == 1 })
	p = ch.opens(n, "/trabajos/"+kb+"/1", 1280, false)
	grows(p, "desde el otro equipo")
	for _, e := range c.eq {
		e.wifi.cut()
	}
	time.Sleep(500 * time.Millisecond)
	for _, e := range c.eq {
		e.wifi.open(t)
	}
	a.until("vuelve", 30*time.Second, func() bool { return a.relaunched("b").State != "caida" && len(n.snapshot().Jobs) == 1 })
	time.Sleep(3 * time.Second)
	grows(p, "tras el corte")
	// And if trund restarts, watching it from the other machine or reloading at that moment.
	q2 := ch.opens(b.panel(), "/trabajos/"+kb+"/1", 1280, false)
	grows(q2, "en su equipo")
	b.shutDown()
	a.until("caída", 20*time.Second, func() bool { return a.relaunched("b").State == "caida" })
	b.trun("status")
	q2.cdpConn("Page.reload", mm{}, nil)
	p.until("se sabe que sigue", "document.querySelector('h1').innerText.includes('Lleva')")
	time.Sleep(3 * time.Second)
	grows(p, "tras reiniciarse el otro")
	grows(q2, "recargando al reiniciarse")
	b.write(present("dos.fin"), "")
	y.Wait()
	for _, p := range []*tab{p, q2} {
		p.until("el final, también", "document.querySelector('pre.salida').textContent.endsWith('ULTIMA\\n')")
	}
}

// R-1: with trun stopped, any program that has its port does not receive the token.
func TestNavegadorPuertoAjeno(t *testing.T) {
	t.Parallel()
	ch := openChrome(t)
	a := freshHome(t, "a").eq["a"]
	n := a.panel()
	p := ch.opens(n, "/", 1280, false)
	p.says("Vincula tus equipos.")
	a.shutDown()
	l, err := net.Listen("tcp", strings.TrimPrefix(n.root, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	var asking, tokens atomic.Int32
	other := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asking.Add(1)
		if r.Header.Get("X-Trun-Sesion") != "" {
			tokens.Add(1)
		}
	})}
	go other.Serve(l)
	a.until("la página lo intenta", 15*time.Second, func() bool { return asking.Load() > 2 })
	other.Close()
	if tokens.Load() > 0 {
		t.Error("le da la llave")
	}
	a.trun("status")
	p.until("vuelve sola", "document.body.innerText.includes('Vincula tus equipos.') && !document.body.innerText.includes('No hay conexión con trun')")
}
