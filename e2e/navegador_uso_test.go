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
	p.until("el foco en «"+iWant+"»", "(e => e.tagName + '#' + e.id + ' ' + (e.ariaLabel || e.innerText))(document.activeElement).includes("+quote(iWant)+")")
}

// R-5, R-19 and CA-14: the whole row opens the job; the focus is not lost either when changing
// screen or when what was pressed disappears; what takes long is said; and "Back" leaves the
// history as it was.
func TestNavegadorUso(t *testing.T) {
	t.Parallel()
	ch := openChrome(t)
	c := freshHome(t, "a")
	a := c.eq["a"]
	for range 45 {
		a.trun("--local", "true")
	}
	n := a.panel()
	ka := n.key("a")
	x := a.cmd("--local", "sh", "-c", "trap '' TERM; echo hola; i=0; while [ $i -lt 100 ]; do sleep 0.1; i=$((i+1)); done")
	if err := x.Start(); err != nil {
		t.Fatal(err)
	}
	a.until("corre", 10*time.Second, func() bool { f := n.snapshot(); return len(f.Jobs) == 1 && f.Jobs[0].State == "ejecutando" })
	id := n.snapshot().Jobs[0].ID
	p := ch.opens(n, "/", 1280, false)
	p.says("1 trabajo en marcha.")
	for _, s := range []string{".donde", ".tiempo", ".que .seg"} {
		var r []float64
		p.js("(e => { const b = e.getBoundingClientRect(); return [b.x + b.width / 2, b.y + b.height / 2]; })(document.querySelector('.fila "+s+"'))", &r)
		for _, kind := range []string{"mousePressed", "mouseReleased"} {
			p.cdpConn("Input.dispatchMouseEvent", mm{"type": kind, "x": r[0], "y": r[1], "button": "left", "clickCount": 1}, nil)
		}
		p.until("pulsar "+s+" abre el trabajo", fmt.Sprintf("location.pathname === '/trabajos/%s/%d'", ka, id))
		p.focused("H1# Lleva")
		p.js("(history.back(), 0)", nil)
		p.until("vuelve", "location.pathname === '/' && document.querySelector('.fila')")
	}
	// Asking and changing one's mind leaves the focus where it was.
	name := ""
	p.js("document.querySelector('.fila .quitar button').ariaLabel", &name)
	p.presses(name)
	p.focused("sí")
	p.keyCode("Tab")
	p.focused("No")
	p.keyCode("Enter")
	p.focused(name)
	p.ir(fmt.Sprintf("/trabajos/%s/%d", ka, id))
	p.presses("Cancelar")
	p.focused("Cancelar el trabajo")
	p.presses("No")
	p.focused("BUTTON#cancela Cancelar")
	// One that takes long to stop: it is said, it cannot be asked for twice, and the focus is
	// not lost.
	p.presses("Cancelar")
	p.presses("Cancelar el trabajo")
	p.focused("BUTTON#cancela Cancelando…")
	p.capture("trabajo-cancelando-1280")
	p.reviews("cancelando")
	p.presses("Ahora")
	p.until("en Ahora", "location.pathname === '/'")
	p.says("Cancelando…")
	p.reviews("la fila que se cancela")
	_ = x.Wait()
	p.says("Todo libre.")

	// "Back" returns to what had been loaded and to the same height.
	p.ir("/historial")
	p.presses("Ver más")
	p.until("hay más", "document.querySelectorAll('[aria-labelledby=te] .fila').length > 40")
	p.js("(scrollTo(0, 1500), 0)", nil)
	p.js("(document.querySelectorAll('[aria-labelledby=te] .fila a')[30].click(), 0)", nil)
	p.says("Terminó bien")
	p.until("arriba del todo", "scrollY === 0")
	p.js("(history.back(), 0)", nil)
	p.until("igual que estaba", "scrollY === 1500 && document.querySelectorAll('[aria-labelledby=te] .fila').length > 40")
	p.focused("H1#")

	// Each setting says in its row that it has been saved.
	p.ir("/ajustes")
	p.js("(e => (e.value = 'discreto', e.dispatchEvent(new Event('change')), 0))(document.getElementById('pri'))", nil)
	p.until("en su fila", "document.getElementById('pri').closest('.ajuste').innerText.includes('Guardado')")
	p.capture("ajustes-guardado-1280")
	// Lowering the days says how much is deleted and, with "Delete", it is deleted.
	oldOne := filepath.Join(a.home, "logs", "1.log")
	fiveDaysAgo := time.Now().AddDate(0, 0, -5)
	if err := os.Chtimes(oldOne, fiveDaysAgo, fiveDaysAgo); err != nil {
		t.Fatal(err)
	}
	p.js("(e => (e.focus(), e.select(), 0))(document.getElementById('log'))", nil)
	p.keyCode("3")
	p.keyCode("Enter")
	p.says("Se borrará 1 salida.")
	p.focused("No")
	p.presses("Borrar")
	p.focused("INPUT#log")
	p.until("en su fila", "document.getElementById('log').closest('.ajuste').innerText.includes('Guardado')")
	a.until("se borra", 5*time.Second, func() bool { _, err := os.Stat(oldOne); return os.IsNotExist(err) })

	// Raising the days of one does not confirm the lowering of the other that an agent has asked
	// for.
	a.agent(".", "config", "set", "limpieza.log_ttl_days", "2").es(t, "agente", 0)
	p.says("Se ha pedido guardar menos tiempo: las salidas 2 días.")
	writes := func(id, v string) {
		p.js("(e => (e.focus(), e.select(), 0))(document.getElementById('"+id+"'))", nil)
		for _, l := range v {
			p.keyCode(string(l))
		}
		p.keyCode("Enter")
	}
	writes("cop", "60")
	p.until("se guarda sin preguntar", "document.getElementById('cop').closest('.ajuste').innerText.includes('Guardado') && document.querySelectorAll('[role=alertdialog]').length === 1")
	if l := n.snapshot().Peers[0].Cleanup; l.Uses != [2]int{3, 60} || l.Asks == nil {
		t.Errorf("confirma de paso: %+v", l)
	}
	// And on lowering it, each question is about its own.
	writes("cop", "20")
	p.until("dos preguntas", "document.querySelectorAll('[role=alertdialog]').length === 2")
	p.says("Pedido: 2 días, sin confirmar.")
	p.capture("ajustes-dos-preguntas-1280")
	p.reviews("dos preguntas")
	p.js("(document.getElementById('cop').closest('.ajuste').querySelector('[role=alertdialog] button').click(), 0)", nil)
	p.until("queda la otra", "document.querySelectorAll('[role=alertdialog]').length === 1")
	a.until("solo las copias", 5*time.Second, func() bool { l := n.snapshot().Peers[0].Cleanup; return l.Uses == [2]int{3, 20} && l.Asks != nil })
	p.says("las salidas 2 días.")
	p.reviews("la limpieza pendiente")

	var si bool
	// A question that arrives does not take the focus from the one being answered.
	p.presses("No")
	p.until("ninguna", "!document.querySelector('[role=alertdialog]')")
	writes("cop", "10")
	p.focused("No")
	a.agent(".", "config", "set", "limpieza.log_ttl_days", "2").es(t, "agente", 0)
	p.until("dos preguntas", "document.querySelectorAll('[role=alertdialog]').length === 2")
	time.Sleep(200 * time.Millisecond)
	if p.js("!!document.activeElement.closest('.ajuste')?.querySelector('#cop')", &si); !si {
		t.Error("el foco se va a la otra pregunta")
	}
	// Nor does a field keep some days that have not been saved, on moving to another without
	// answering.
	writes("log", "1")
	p.until("la de las salidas", "document.getElementById('log').closest('.ajuste').querySelector('[role=alertdialog]')")
	p.until("copias, como estaba", "document.getElementById('cop').value === '20'")
	p.js("(document.getElementById('log').closest('.ajuste').querySelector('[role=alertdialog] button:last-child').click(), 0)", nil)
	p.until("queda la otra", "document.querySelectorAll('[role=alertdialog]').length === 1")

	// What is opened with trun stopped is seen as soon as it comes back, without reloading.
	a.project("web", map[string]string{"x": "1"})
	a.launches("web", "--local", "true").es(t, "uno con proyecto", 0)
	for _, x := range []struct{ path, before, later string }{
		{"/trabajos/" + ka + "/2", "Ahora no se puede ver.", "Recorrido"},
		{"/historial", "trun no responde", "Lo que más CPU gasta"},
		{"/equipos/" + ka, "CPU, última hora", "Listo"},
		{"/ajustes", "Otros agentes", "Copiar el texto"},
		{"/vincular?instalar", "trun no responde", "curl"},
	} {
		p.ir("/")
		p.says("Todo libre.")
		a.shutDown()
		p.says("No hay conexión con trun")
		p.js("(history.pushState(null, '', '"+x.path+"'), dispatchEvent(new PopStateEvent('popstate')), 0)", nil)
		p.says(x.before)
		p.capture("sin-trun" + strings.ReplaceAll(strings.Split(x.path, "?")[0], "/", "-") + "-1280")
		p.reviews("sin trun en " + x.path)
		var ya bool
		if p.js("document.body.innerText.includes('"+x.later+"')", &ya); ya {
			t.Errorf("%s: ya dice %s", x.path, x.later)
		}
		a.trun("status")
		p.says(x.later)
		p.until("sin el aviso", "!document.body.innerText.includes('trun no responde')")
	}

	// Changing the name and changing one's mind.
	p.ir("/equipos/" + ka)
	p.presses("Cambiar el nombre")
	p.focused("INPUT")
	p.keyCode("Escape")
	p.focused("BUTTON#nombrar")
}

// CA-2 with the real browser: the code gets in, and stays neither in the address nor in the
// history.
func TestNavegadorEntrar(t *testing.T) {
	t.Parallel()
	ch := openChrome(t)
	root, code, _ := strings.Cut(freshHome(t, "a").eq["a"].address(), "/#c=")
	p := ch.newer(root, 1280, false)
	enters := func() {
		p.cdpConn("Page.navigate", mm{"url": root + "/#c=" + code}, nil)
		p.until("carga", "document.querySelector('main h1')?.textContent.trim()")
	}
	enters()
	p.says("Vincula tus equipos.")
	var h struct{ Entries []struct{ URL string } }
	p.cdpConn("Page.getNavigationHistory", mm{}, &h)
	var d string
	p.js("location.href", &d)
	if strings.Contains(d+fmt.Sprint(h), code) {
		t.Errorf("el código sigue en %s %v", d, h)
	}
	// The same link again, in a browser without a session.
	p.js("(localStorage.clear(), 0)", nil)
	p.cdpConn("Page.navigate", mm{"url": "about:blank"}, nil)
	enters()
	p.says("Ese enlace ya se usó o ha caducado.")
}

// R-3 and R-9: a job that is already open finds out that its machine goes away, and that it
// comes back.
func TestNavegadorSinSuEquipo(t *testing.T) {
	t.Parallel()
	ch := openChrome(t)
	c, a := sharing(t, "a", "b")
	b, n := c.eq["b"], a.panel()
	kb := n.key("b")
	b.launches("cosas", "--local", "sh", "-c", "echo hola").es(t, "uno", 0)
	a.until("llega su resumen", 5*time.Second, func() bool { return len(n.finishedJobs("")) == 1 })
	x := b.en("cosas", "--local", "sh", "-c", "echo hola; sleep 60")
	if err := x.Start(); err != nil {
		t.Fatal(err)
	}
	defer x.Process.Kill()
	a.until("corre", 10*time.Second, func() bool { return len(n.snapshot().Jobs) == 1 })
	p, q := ch.opens(n, "/trabajos/"+kb+"/2", 1280, false), ch.opens(n, "/trabajos/"+kb+"/1", 1280, false)
	p.says("en directo")
	q.says("Terminó bien")
	b.shutDown()
	a.until("se ve sin conexión", 20*time.Second, func() bool {
		return slices.ContainsFunc(n.snapshot().Peers, func(m panelPeer) bool { return m.Key == kb && m.State == "caida" })
	})
	p.says("No hay conexión con b.")
	p.until("sin nada que pulsar", "!document.querySelector('.titular button') && !document.body.innerText.includes('en directo')")
	p.mu.Lock() // what was asked of b while it is not there gives an error on purpose
	p.complaints = nil
	p.mu.Unlock()
	p.capture("trabajo-sin-su-equipo-1280")
	p.reviews("en marcha, sin su equipo")
	q.says("No se puede relanzar. No hay conexión con b.")
	q.reviews("terminado, sin su equipo")
	b.trun("status")
	q.until("vuelve", "document.getElementById('relanza')?.getAttribute('aria-disabled') === null")
	q.says("hola")
}

// States that have no mock-up: they are shown to the person before closing.
func TestNavegadorMasEstados(t *testing.T) {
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
			what := fmt.Sprintf("%s-%d%s", name, x.width, map[bool]string{true: "-claro"}[x.light])
			p.capture(what)
			p.reviews(what)
		}
	}
	looks("ahora-libre", "/", "Todo libre.")
	a.launches("cosas", "--local", "--timeout", "1", "sh", "-c", "sleep 9")
	looks("trabajo-agotado", "/trabajos/"+ka+"/1", "Se paró al segundo.", "Corría en a y se paró a las")
	a.project("nada", map[string]string{"pytest.sh": "echo 'collected 0 items'; echo 'no tests ran in 0.01s'; exit 5\n"})
	a.launches("nada", "--local", "pytest")
	looks("trabajo-sin-tests", "/trabajos/"+ka+"/2", "No se ejecutó ningún test.")

	// Paused, with one running and another that never gets to start.
	x := a.en("lento", "--host", "b", "--cores", "1", "sh", "-c", "sleep 60")
	if err := x.Start(); err != nil {
		t.Fatal(err)
	}
	a.until("corre", 10*time.Second, func() bool { return len(n.snapshot().Jobs) == 1 && n.snapshot().Jobs[0].State == "ejecutando" })
	n.fine("POST", "/queue/pause", nil, nil)
	y := a.en("otro", "true")
	if err := y.Start(); err != nil {
		t.Fatal(err)
	}
	a.until("espera", 10*time.Second, func() bool { return len(n.snapshot().Jobs) == 2 })
	looks("ahora-pausa", "/", "La cola está en pausa. Espera 1 trabajo.", "Reanudar")
	n.fine("POST", "/jobs/"+ka+"/4/cancel", nil, nil)
	_ = y.Wait()
	looks("trabajo-no-empezo", "/trabajos/"+ka+"/4", "No llegó a empezar.")
	n.fine("POST", "/queue/resume", nil, nil)

	// While the dependencies are being installed, the row says so instead of the machine.
	ready := filepath.Join(t.TempDir(), "listo")
	a.project("web", map[string]string{"x.lock": "1", "pytest.sh": "echo '3 passed in 0.10s'\n", ".trun.toml": "[dependencias]\ninstalar = \"sh ./i.sh\"\nlockfiles = [\"x.lock\"]\n",
		"i.sh": "while [ ! -f " + ready + " ]; do sleep 0.1; done\n"})
	z := a.en("web", "--host", "b", "--cores", "1", "pytest")
	if err := z.Start(); err != nil {
		t.Fatal(err)
	}
	looks("ahora-instalando", "/", "Instalando dependencias en b")
	looks("trabajo-instalando", "/trabajos/"+ka+"/5", "Instalando dependencias en b.")
	a.write(ready, "")
	_ = z.Wait()

	// Unlinking with a job running warns that it is cut off.
	p.ir("/equipos/" + kb)
	p.presses("Desvincular")
	looks("equipo-desvincular", "", "¿Desvincular b?", "Tiene 1 trabajo en marcha y se cortará: sh de lento.")
	p.presses("No")
	p.focused("BUTTON#quitar")
	n.fine("POST", "/jobs/"+ka+"/3/cancel", nil, nil)
	_ = x.Wait()
	looks("trabajo-cancelado", "/trabajos/"+ka+"/3", "Cancelado desde a.", "Corría en b y se paró a las")

	// config.toml with a typo.
	cfg := filepath.Join(a.home, "config.toml")
	good := reads(cfg)
	a.write(cfg, strings.Replace(good, "cpu_high = ", "cpu_high = = ", 1))
	a.until("se avisa", 8*time.Second, func() bool { return n.snapshot().Config != "" })
	looks("ajustes-config-rota", "/ajustes", "config.toml tiene un error", "línea")
	looks("aviso-config-rota", "/", "config.toml tiene un error", "Ver Ajustes")
	a.write(cfg, good)

	// b is missing what the project asks for: it can be looked at again.
	a.program("flutter", "echo '00:01 +1: All tests passed!'")
	a.trun("config", "set", "admision.admit_spacing_s", "0") // it also rereads the environment
	a.project("app", map[string]string{".trun.toml": "[proyecto]\nrequiere = [\"flutter\"]\n", "pubspec.yaml": "name: app\n"})
	a.until("a lo tiene", 15*time.Second, func() bool { return a.launches("app", "flutter", "test").code == 0 })
	looks("equipo-falta", "/equipos/"+kb, "Le falta flutter", "Volver a probar")

	// trun parado.
	p.ir("/")
	a.shutDown()
	p.says("No hay conexión con trun")
	p.capture("sin-trun-1280")
	p.sizeOf(390, 900)
	p.capture("sin-trun-390")
}

// CA-10: linking from the panel, with what is seen at each step.
func TestNavegadorVincular(t *testing.T) {
	t.Parallel()
	ch := openChrome(t)
	c := freshHome(t, "a", "b", "c")
	a := c.eq["a"]
	c.eq["b"].trun("status")
	c.eq["c"].trun("status")
	n := a.panel()
	p := ch.opens(n, "/vincular", 1280, false)
	p.says("Vincular 2 equipos")
	for _, width := range []int{390, 1280} {
		p.sizeOf(width, 900)
		p.capture(fmt.Sprintf("vincular-elegir-%d", width))
		p.reviews("elegir")
	}
	p.presses("Vincular 2 equipos")
	p.says("Vinculando 2 equipos.")
	p.says("Acéptalo en ese equipo")
	for _, width := range []int{390, 1280} {
		p.sizeOf(width, 900)
		p.capture(fmt.Sprintf("vincular-espera-%d", width))
		p.reviews("esperando a que se acepte")
	}
	m := ch.opens(c.eq["b"].panel(), "/", 1280, false)
	m.says("quiere vincularse")
	m.capture("aviso-solicitud-1280")
	m.presses("Aceptar")
	l := c.eq["c"].panel()
	answers := func(si bool) {
		a.until("la petición llega a c", 15*time.Second, func() bool {
			for _, y := range l.snapshot().Notices {
				if y.Kind == "solicitud" {
					l.fine("POST", "/link/answer", map[string]any{"id": y.ID, "si": si}, nil)
					return true
				}
			}
			return false
		})
	}
	answers(false)
	p.says("Uno vinculado y uno no.")
	p.focused("H1#")
	for _, width := range []int{390, 1280} {
		p.sizeOf(width, 900)
		p.capture(fmt.Sprintf("vincular-fallo-%d", width))
		p.reviews("uno no ha querido")
	}
	p.presses("Volver a intentarlo")
	p.says("Vinculando c.")
	answers(true)
	p.says("Ya trabajan juntos.")
	p.focused("H1# Ya trabajan juntos.")
	for _, width := range []int{390, 1280} {
		p.sizeOf(width, 900)
		p.capture(fmt.Sprintf("vincular-listo-%d", width))
		p.reviews("listo")
	}
	if f := n.snapshot(); len(f.Peers) != 3 {
		t.Errorf("quedan %+v", f.Peers)
	}
	p.ir("/vincular")
	p.says("Ahora no hay ninguno que vincular.")
	p.presses("Instalar trun en otro equipo")
	p.says("Pega una línea en su terminal.")
}
