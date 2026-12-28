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

// CA-9: la salida en directo no se queda parada ni en blanco: al abrir su dirección o
// recargar, con una ráfaga, y si se corta un momento la conexión entre los dos equipos. Y lo
// que se iba a cancelar no se relanza si acaba antes del segundo clic.
func TestNavegadorSalida(t *testing.T) {
	t.Parallel()
	ch := abrirChrome(t)
	c, a := reparto(t, "a", "b")
	b, n, q := c.eq["b"], a.panel(), t.TempDir()
	ka, kb := n.key("a"), n.key("b")
	present := func(f string) string { return filepath.Join(q, f) }
	guion := func(f string) string {
		return "echo $$ > " + present(f) + "; echo x >> " + present(f+".veces") + "; while [ ! -f " + present(f+".fin") + " ]; do echo linea; [ -f " + present(f+".ya") + " ] && { rm " + present(f+".ya") + "; seq 1 60000; }; sleep 0.1; done; echo ULTIMA"
	}
	nodos := "document.querySelector('pre.salida')?.childNodes.length"
	crece := func(p *pestaña, what string) {
		t.Helper()
		var k int
		p.until("hay líneas "+what, nodos+" > 2")
		p.js(nodos, &k)
		p.until("y siguen llegando "+what, nodos+" > "+fmt.Sprint(k+8))
	}

	x := a.en("cosas", "--local", "--cores", "1", "sh", "-c", guion("uno"))
	x.Start()
	pidDeRuta(a.banco, present("uno"))
	p := ch.abre(n, "/trabajos/"+ka+"/1", 1280, false)
	crece(p, "al abrir")
	p.cdp("Page.reload", mm{}, nil)
	time.Sleep(300 * time.Millisecond)
	crece(p, "al recargar")
	a.escribir(present("uno.ya"), "")
	p.until("la ráfaga cabe", nodos+" >= 5000 && "+nodos+" <= 5001 && document.querySelector('pre.salida').textContent.includes('\\n60000\\n')")
	p.pulsa("Cancelar")
	p.enfocado("Cancelar el trabajo")
	a.escribir(present("uno.fin"), "")
	x.Wait()
	p.dice("Terminó bien")
	p.until("el final", "document.querySelector('pre.salida').textContent.endsWith('ULTIMA\\n')")
	p.enfocado("H1#")
	p.tecla("Enter")
	p.revisa("acabó mientras se preguntaba")
	time.Sleep(time.Second)
	if v := strings.Count(lee(present("uno.veces")), "x"); v != 1 {
		t.Errorf("el script ha corrido %d veces", v)
	}

	y := b.en("cosas", "--local", "--cores", "1", "sh", "-c", guion("dos"))
	y.Start()
	pidDeRuta(b.banco, present("dos"))
	a.until("se ve", 10*time.Second, func() bool { return len(n.foto().Trabajos) == 1 })
	p = ch.abre(n, "/trabajos/"+kb+"/1", 1280, false)
	crece(p, "desde el otro equipo")
	for _, e := range c.eq {
		e.wifi.cortar()
	}
	time.Sleep(500 * time.Millisecond)
	for _, e := range c.eq {
		e.wifi.abrir(t)
	}
	a.until("vuelve", 30*time.Second, func() bool { return a.otra("b").Estado != "caida" && len(n.foto().Trabajos) == 1 })
	time.Sleep(3 * time.Second)
	crece(p, "tras el corte")
	// Y si trund se reinicia, mirándolo desde el otro equipo o recargando en ese momento.
	q2 := ch.abre(b.panel(), "/trabajos/"+kb+"/1", 1280, false)
	crece(q2, "en su equipo")
	b.apagar()
	a.until("caída", 20*time.Second, func() bool { return a.otra("b").Estado == "caida" })
	b.trun("status")
	q2.cdp("Page.reload", mm{}, nil)
	p.until("se sabe que sigue", "document.querySelector('h1').innerText.includes('Lleva')")
	time.Sleep(3 * time.Second)
	crece(p, "tras reiniciarse el otro")
	crece(q2, "recargando al reiniciarse")
	b.escribir(present("dos.fin"), "")
	y.Wait()
	for _, p := range []*pestaña{p, q2} {
		p.until("el final, también", "document.querySelector('pre.salida').textContent.endsWith('ULTIMA\\n')")
	}
}

// R-1: con trun parado, un programa cualquiera que tenga su puerto no recibe la llave.
func TestNavegadorPuertoAjeno(t *testing.T) {
	t.Parallel()
	ch := abrirChrome(t)
	a := nuevaCasa(t, "a").eq["a"]
	n := a.panel()
	p := ch.abre(n, "/", 1280, false)
	p.dice("Vincula tus equipos.")
	a.apagar()
	l, err := net.Listen("tcp", strings.TrimPrefix(n.raiz, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	var piden, llaves atomic.Int32
	otro := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		piden.Add(1)
		if r.Header.Get("X-Trun-Sesion") != "" {
			llaves.Add(1)
		}
	})}
	go otro.Serve(l)
	a.until("la página lo intenta", 15*time.Second, func() bool { return piden.Load() > 2 })
	otro.Close()
	if llaves.Load() > 0 {
		t.Error("le da la llave")
	}
	a.trun("status")
	p.until("vuelve sola", "document.body.innerText.includes('Vincula tus equipos.') && !document.body.innerText.includes('No hay conexión con trun')")
}
