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

// enfocado dice dónde está el foco: la etiqueta, el id y lo que se lee.
func (p *pestaña) enfocado(quiero string) {
	p.t.Helper()
	p.hasta("el foco en «"+quiero+"»", "(e => e.tagName + '#' + e.id + ' ' + (e.ariaLabel || e.innerText))(document.activeElement).includes("+cita(quiero)+")")
}

// R-5, R-19 y CA-14: la fila entera abre el trabajo; el foco no se pierde ni al cambiar de
// pantalla ni al desaparecer lo que se ha pulsado; lo que tarda se dice; y «Atrás» deja el
// historial como estaba.
func TestNavegadorUso(t *testing.T) {
	t.Parallel()
	ch := abrirChrome(t)
	c := nuevaCasa(t, "a")
	a := c.eq["a"]
	for range 45 {
		a.trun("--local", "true")
	}
	n := a.panel()
	ka := n.clave("a")
	x := a.cmd("--local", "sh", "-c", "trap '' TERM; echo hola; i=0; while [ $i -lt 100 ]; do sleep 0.1; i=$((i+1)); done")
	if err := x.Start(); err != nil {
		t.Fatal(err)
	}
	a.hasta("corre", 10*time.Second, func() bool { f := n.foto(); return len(f.Trabajos) == 1 && f.Trabajos[0].Estado == "ejecutando" })
	id := n.foto().Trabajos[0].ID
	p := ch.abre(n, "/", 1280, false)
	p.dice("1 trabajo en marcha.")
	for _, s := range []string{".donde", ".tiempo", ".que .seg"} {
		var r []float64
		p.js("(e => { const b = e.getBoundingClientRect(); return [b.x + b.width / 2, b.y + b.height / 2]; })(document.querySelector('.fila "+s+"'))", &r)
		for _, tipo := range []string{"mousePressed", "mouseReleased"} {
			p.cdp("Input.dispatchMouseEvent", mm{"type": tipo, "x": r[0], "y": r[1], "button": "left", "clickCount": 1}, nil)
		}
		p.hasta("pulsar "+s+" abre el trabajo", fmt.Sprintf("location.pathname === '/trabajos/%s/%d'", ka, id))
		p.enfocado("H1# Lleva")
		p.js("(history.back(), 0)", nil)
		p.hasta("vuelve", "location.pathname === '/' && document.querySelector('.fila')")
	}
	// Preguntar y arrepentirse deja el foco donde estaba.
	nombre := ""
	p.js("document.querySelector('.fila .quitar button').ariaLabel", &nombre)
	p.pulsa(nombre)
	p.enfocado("sí")
	p.tecla("Tab")
	p.enfocado("No")
	p.tecla("Enter")
	p.enfocado(nombre)
	p.ir(fmt.Sprintf("/trabajos/%s/%d", ka, id))
	p.pulsa("Cancelar")
	p.enfocado("Cancelar el trabajo")
	p.pulsa("No")
	p.enfocado("BUTTON#cancela Cancelar")
	// Uno que tarda en parar: se dice, no se puede pedir dos veces, y el foco no se pierde.
	p.pulsa("Cancelar")
	p.pulsa("Cancelar el trabajo")
	p.enfocado("BUTTON#cancela Cancelando…")
	p.captura("trabajo-cancelando-1280")
	p.revisa("cancelando")
	p.pulsa("Ahora")
	p.hasta("en Ahora", "location.pathname === '/'")
	p.dice("Cancelando…")
	p.revisa("la fila que se cancela")
	_ = x.Wait()
	p.dice("Todo libre.")

	// «Atrás» vuelve a lo que se había cargado y a la misma altura.
	p.ir("/historial")
	p.pulsa("Ver más")
	p.hasta("hay más", "document.querySelectorAll('[aria-labelledby=te] .fila').length > 40")
	p.js("(scrollTo(0, 1500), 0)", nil)
	p.js("(document.querySelectorAll('[aria-labelledby=te] .fila a')[30].click(), 0)", nil)
	p.dice("Terminó bien")
	p.hasta("arriba del todo", "scrollY === 0")
	p.js("(history.back(), 0)", nil)
	p.hasta("igual que estaba", "scrollY === 1500 && document.querySelectorAll('[aria-labelledby=te] .fila').length > 40")
	p.enfocado("H1#")

	// Cada ajuste dice en su fila que se ha guardado.
	p.ir("/ajustes")
	p.js("(e => (e.value = 'discreto', e.dispatchEvent(new Event('change')), 0))(document.getElementById('pri'))", nil)
	p.hasta("en su fila", "document.getElementById('pri').closest('.ajuste').innerText.includes('Guardado')")
	p.captura("ajustes-guardado-1280")
	// Bajar los días dice cuánto se borra y, con «Borrar», se borra.
	vieja := filepath.Join(a.home, "logs", "1.log")
	hace5 := time.Now().AddDate(0, 0, -5)
	if err := os.Chtimes(vieja, hace5, hace5); err != nil {
		t.Fatal(err)
	}
	p.js("(e => (e.focus(), e.select(), 0))(document.getElementById('log'))", nil)
	p.tecla("3")
	p.tecla("Enter")
	p.dice("Se borrará 1 salida.")
	p.enfocado("No")
	p.pulsa("Borrar")
	p.enfocado("INPUT#log")
	p.hasta("en su fila", "document.getElementById('log').closest('.ajuste').innerText.includes('Guardado')")
	a.hasta("se borra", 5*time.Second, func() bool { _, err := os.Stat(vieja); return os.IsNotExist(err) })

	// Subir los días de uno no confirma la bajada del otro que ha pedido un agente.
	a.agente(".", "config", "set", "limpieza.log_ttl_days", "2").es(t, "agente", 0)
	p.dice("Se ha pedido guardar menos tiempo: las salidas 2 días.")
	escribe := func(id, v string) {
		p.js("(e => (e.focus(), e.select(), 0))(document.getElementById('"+id+"'))", nil)
		for _, l := range v {
			p.tecla(string(l))
		}
		p.tecla("Enter")
	}
	escribe("cop", "60")
	p.hasta("se guarda sin preguntar", "document.getElementById('cop').closest('.ajuste').innerText.includes('Guardado') && document.querySelectorAll('[role=alertdialog]').length === 1")
	if l := n.foto().Equipos[0].Limpieza; l.Usa != [2]int{3, 60} || l.Pide == nil {
		t.Errorf("confirma de paso: %+v", l)
	}
	// Y al bajarlo, cada pregunta es de lo suyo.
	escribe("cop", "20")
	p.hasta("dos preguntas", "document.querySelectorAll('[role=alertdialog]').length === 2")
	p.dice("Pedido: 2 días, sin confirmar.")
	p.captura("ajustes-dos-preguntas-1280")
	p.revisa("dos preguntas")
	p.js("(document.getElementById('cop').closest('.ajuste').querySelector('[role=alertdialog] button').click(), 0)", nil)
	p.hasta("queda la otra", "document.querySelectorAll('[role=alertdialog]').length === 1")
	a.hasta("solo las copias", 5*time.Second, func() bool { l := n.foto().Equipos[0].Limpieza; return l.Usa == [2]int{3, 20} && l.Pide != nil })
	p.dice("las salidas 2 días.")
	p.revisa("la limpieza pendiente")

	var si bool
	// Una pregunta que llega no se lleva el foco de la que se está contestando.
	p.pulsa("No")
	p.hasta("ninguna", "!document.querySelector('[role=alertdialog]')")
	escribe("cop", "10")
	p.enfocado("No")
	a.agente(".", "config", "set", "limpieza.log_ttl_days", "2").es(t, "agente", 0)
	p.hasta("dos preguntas", "document.querySelectorAll('[role=alertdialog]').length === 2")
	time.Sleep(200 * time.Millisecond)
	if p.js("!!document.activeElement.closest('.ajuste')?.querySelector('#cop')", &si); !si {
		t.Error("el foco se va a la otra pregunta")
	}
	// Ni un campo se queda con unos días que no se han guardado, al pasar a otro sin contestar.
	escribe("log", "1")
	p.hasta("la de las salidas", "document.getElementById('log').closest('.ajuste').querySelector('[role=alertdialog]')")
	p.hasta("copias, como estaba", "document.getElementById('cop').value === '20'")
	p.js("(document.getElementById('log').closest('.ajuste').querySelector('[role=alertdialog] button:last-child').click(), 0)", nil)
	p.hasta("queda la otra", "document.querySelectorAll('[role=alertdialog]').length === 1")

	// Lo que se abre con trun parado se ve en cuanto vuelve, sin recargar.
	a.proyecto("web", map[string]string{"x": "1"})
	a.lanza("web", "--local", "true").es(t, "uno con proyecto", 0)
	for _, x := range []struct{ ruta, antes, luego string }{
		{"/trabajos/" + ka + "/2", "Ahora no se puede ver.", "Recorrido"},
		{"/historial", "trun no responde", "Lo que más CPU gasta"},
		{"/equipos/" + ka, "CPU, última hora", "Listo"},
		{"/ajustes", "Otros agentes", "Copiar el texto"},
		{"/vincular?instalar", "trun no responde", "curl"},
	} {
		p.ir("/")
		p.dice("Todo libre.")
		a.apagar()
		p.dice("No hay conexión con trun")
		p.js("(history.pushState(null, '', '"+x.ruta+"'), dispatchEvent(new PopStateEvent('popstate')), 0)", nil)
		p.dice(x.antes)
		p.captura("sin-trun" + strings.ReplaceAll(strings.Split(x.ruta, "?")[0], "/", "-") + "-1280")
		p.revisa("sin trun en " + x.ruta)
		var ya bool
		if p.js("document.body.innerText.includes('"+x.luego+"')", &ya); ya {
			t.Errorf("%s: ya dice %s", x.ruta, x.luego)
		}
		a.trun("status")
		p.dice(x.luego)
		p.hasta("sin el aviso", "!document.body.innerText.includes('trun no responde')")
	}

	// Cambiar el nombre y arrepentirse.
	p.ir("/equipos/" + ka)
	p.pulsa("Cambiar el nombre")
	p.enfocado("INPUT")
	p.tecla("Escape")
	p.enfocado("BUTTON#nombrar")
}

// CA-2 con el navegador de verdad: el código entra, y no queda ni en la dirección ni en el
// historial.
func TestNavegadorEntrar(t *testing.T) {
	t.Parallel()
	ch := abrirChrome(t)
	raiz, codigo, _ := strings.Cut(nuevaCasa(t, "a").eq["a"].direccion(), "/#c=")
	p := ch.nueva(raiz, 1280, false)
	entra := func() {
		p.cdp("Page.navigate", mm{"url": raiz + "/#c=" + codigo}, nil)
		p.hasta("carga", "document.querySelector('main h1')?.textContent.trim()")
	}
	entra()
	p.dice("Vincula tus equipos.")
	var h struct{ Entries []struct{ URL string } }
	p.cdp("Page.getNavigationHistory", mm{}, &h)
	var d string
	p.js("location.href", &d)
	if strings.Contains(d+fmt.Sprint(h), codigo) {
		t.Errorf("el código sigue en %s %v", d, h)
	}
	// El mismo enlace otra vez, en un navegador sin sesión.
	p.js("(localStorage.clear(), 0)", nil)
	p.cdp("Page.navigate", mm{"url": "about:blank"}, nil)
	entra()
	p.dice("Ese enlace ya se usó o ha caducado.")
}

// R-3 y R-9: un trabajo que ya está abierto se entera de que su equipo se va, y de que vuelve.
func TestNavegadorSinSuEquipo(t *testing.T) {
	t.Parallel()
	ch := abrirChrome(t)
	c, a := reparto(t, "a", "b")
	b, n := c.eq["b"], a.panel()
	kb := n.clave("b")
	b.lanza("cosas", "--local", "sh", "-c", "echo hola").es(t, "uno", 0)
	a.hasta("llega su resumen", 5*time.Second, func() bool { return len(n.terminados("")) == 1 })
	x := b.en("cosas", "--local", "sh", "-c", "echo hola; sleep 60")
	if err := x.Start(); err != nil {
		t.Fatal(err)
	}
	defer x.Process.Kill()
	a.hasta("corre", 10*time.Second, func() bool { return len(n.foto().Trabajos) == 1 })
	p, q := ch.abre(n, "/trabajos/"+kb+"/2", 1280, false), ch.abre(n, "/trabajos/"+kb+"/1", 1280, false)
	p.dice("en directo")
	q.dice("Terminó bien")
	b.apagar()
	a.hasta("se ve sin conexión", 20*time.Second, func() bool {
		return slices.ContainsFunc(n.foto().Equipos, func(m equipoPanel) bool { return m.Clave == kb && m.Estado == "caida" })
	})
	p.dice("No hay conexión con b.")
	p.hasta("sin nada que pulsar", "!document.querySelector('.titular button') && !document.body.innerText.includes('en directo')")
	p.mu.Lock() // lo que se pidió a b sin que esté da un error a propósito
	p.quejas = nil
	p.mu.Unlock()
	p.captura("trabajo-sin-su-equipo-1280")
	p.revisa("en marcha, sin su equipo")
	q.dice("No se puede relanzar. No hay conexión con b.")
	q.revisa("terminado, sin su equipo")
	b.trun("status")
	q.hasta("vuelve", "document.getElementById('relanza')?.getAttribute('aria-disabled') === null")
	q.dice("hola")
}

// Estados que no tienen lámina: se enseñan a la persona antes de cerrar.
func TestNavegadorMasEstados(t *testing.T) {
	t.Parallel()
	ch := abrirChrome(t)
	_, a := reparto(t, "a", "b")
	n := a.panel()
	ka, kb := n.clave("a"), n.clave("b")
	p := ch.abre(n, "/", 1280, false)
	mira := func(nombre, ruta string, dice ...string) {
		t.Helper()
		for _, x := range []struct {
			ancho int
			claro bool
		}{{390, false}, {1280, true}, {1280, false}} {
			p.talla(x.ancho, 900)
			p.cdp("Emulation.setEmulatedMedia", mm{"features": []mm{{"name": "prefers-color-scheme", "value": map[bool]string{true: "light", false: "dark"}[x.claro]}}}, nil)
			if ruta != "" {
				p.ir(ruta)
			}
			for _, d := range dice {
				p.dice(d)
			}
			que := fmt.Sprintf("%s-%d%s", nombre, x.ancho, map[bool]string{true: "-claro"}[x.claro])
			p.captura(que)
			p.revisa(que)
		}
	}
	mira("ahora-libre", "/", "Todo libre.")
	a.lanza("cosas", "--local", "--timeout", "1", "sh", "-c", "sleep 9")
	mira("trabajo-agotado", "/trabajos/"+ka+"/1", "Se paró al segundo.", "Corría en a y se paró a las")
	a.proyecto("nada", map[string]string{"pytest.sh": "echo 'collected 0 items'; echo 'no tests ran in 0.01s'; exit 5\n"})
	a.lanza("nada", "--local", "pytest")
	mira("trabajo-sin-tests", "/trabajos/"+ka+"/2", "No se ejecutó ningún test.")

	// En pausa, con uno en marcha y otro que no llega a empezar.
	x := a.en("lento", "--host", "b", "--cores", "1", "sh", "-c", "sleep 60")
	if err := x.Start(); err != nil {
		t.Fatal(err)
	}
	a.hasta("corre", 10*time.Second, func() bool { return len(n.foto().Trabajos) == 1 && n.foto().Trabajos[0].Estado == "ejecutando" })
	n.bien("POST", "/queue/pause", nil, nil)
	y := a.en("otro", "true")
	if err := y.Start(); err != nil {
		t.Fatal(err)
	}
	a.hasta("espera", 10*time.Second, func() bool { return len(n.foto().Trabajos) == 2 })
	mira("ahora-pausa", "/", "La cola está en pausa. Espera 1 trabajo.", "Reanudar")
	n.bien("POST", "/jobs/"+ka+"/4/cancel", nil, nil)
	_ = y.Wait()
	mira("trabajo-no-empezo", "/trabajos/"+ka+"/4", "No llegó a empezar.")
	n.bien("POST", "/queue/resume", nil, nil)

	// Mientras se instalan las dependencias, la fila lo dice en lugar del equipo.
	listo := filepath.Join(t.TempDir(), "listo")
	a.proyecto("web", map[string]string{"x.lock": "1", "pytest.sh": "echo '3 passed in 0.10s'\n", ".trun.toml": "[dependencias]\ninstalar = \"sh ./i.sh\"\nlockfiles = [\"x.lock\"]\n",
		"i.sh": "while [ ! -f " + listo + " ]; do sleep 0.1; done\n"})
	z := a.en("web", "--host", "b", "--cores", "1", "pytest")
	if err := z.Start(); err != nil {
		t.Fatal(err)
	}
	mira("ahora-instalando", "/", "Instalando dependencias en b")
	mira("trabajo-instalando", "/trabajos/"+ka+"/5", "Instalando dependencias en b.")
	a.escribir(listo, "")
	_ = z.Wait()

	// Desvincular con un trabajo en marcha avisa de que se corta.
	p.ir("/equipos/" + kb)
	p.pulsa("Desvincular")
	mira("equipo-desvincular", "", "¿Desvincular b?", "Tiene 1 trabajo en marcha y se cortará: sh de lento.")
	p.pulsa("No")
	p.enfocado("BUTTON#quitar")
	n.bien("POST", "/jobs/"+ka+"/3/cancel", nil, nil)
	_ = x.Wait()
	mira("trabajo-cancelado", "/trabajos/"+ka+"/3", "Cancelado desde a.", "Corría en b y se paró a las")

	// config.toml con una errata.
	cfg := filepath.Join(a.home, "config.toml")
	bueno := lee(cfg)
	a.escribir(cfg, strings.Replace(bueno, "cpu_high = ", "cpu_high = = ", 1))
	a.hasta("se avisa", 8*time.Second, func() bool { return n.foto().Config != "" })
	mira("ajustes-config-rota", "/ajustes", "config.toml tiene un error", "línea")
	mira("aviso-config-rota", "/", "config.toml tiene un error", "Ver Ajustes")
	a.escribir(cfg, bueno)

	// A b le falta lo que pide el proyecto: se puede volver a mirar.
	a.programa("flutter", "echo '00:01 +1: All tests passed!'")
	a.trun("config", "set", "admision.admit_spacing_s", "0") // relee también el entorno
	a.proyecto("app", map[string]string{".trun.toml": "[proyecto]\nrequiere = [\"flutter\"]\n", "pubspec.yaml": "name: app\n"})
	a.hasta("a lo tiene", 15*time.Second, func() bool { return a.lanza("app", "flutter", "test").cod == 0 })
	mira("equipo-falta", "/equipos/"+kb, "Le falta flutter", "Volver a probar")

	// trun parado.
	p.ir("/")
	a.apagar()
	p.dice("No hay conexión con trun")
	p.captura("sin-trun-1280")
	p.talla(390, 900)
	p.captura("sin-trun-390")
}

// CA-10: vincular desde el panel, con lo que se ve en cada paso.
func TestNavegadorVincular(t *testing.T) {
	t.Parallel()
	ch := abrirChrome(t)
	c := nuevaCasa(t, "a", "b", "c")
	a := c.eq["a"]
	c.eq["b"].trun("status")
	c.eq["c"].trun("status")
	n := a.panel()
	p := ch.abre(n, "/vincular", 1280, false)
	p.dice("Vincular 2 equipos")
	for _, ancho := range []int{390, 1280} {
		p.talla(ancho, 900)
		p.captura(fmt.Sprintf("vincular-elegir-%d", ancho))
		p.revisa("elegir")
	}
	p.pulsa("Vincular 2 equipos")
	p.dice("Vinculando 2 equipos.")
	p.dice("Acéptalo en ese equipo")
	for _, ancho := range []int{390, 1280} {
		p.talla(ancho, 900)
		p.captura(fmt.Sprintf("vincular-espera-%d", ancho))
		p.revisa("esperando a que se acepte")
	}
	m := ch.abre(c.eq["b"].panel(), "/", 1280, false)
	m.dice("quiere vincularse")
	m.captura("aviso-solicitud-1280")
	m.pulsa("Aceptar")
	l := c.eq["c"].panel()
	contesta := func(si bool) {
		a.hasta("la petición llega a c", 15*time.Second, func() bool {
			for _, y := range l.foto().Avisos {
				if y.Tipo == "solicitud" {
					l.bien("POST", "/link/answer", map[string]any{"id": y.ID, "si": si}, nil)
					return true
				}
			}
			return false
		})
	}
	contesta(false)
	p.dice("Uno vinculado y uno no.")
	p.enfocado("H1#")
	for _, ancho := range []int{390, 1280} {
		p.talla(ancho, 900)
		p.captura(fmt.Sprintf("vincular-fallo-%d", ancho))
		p.revisa("uno no ha querido")
	}
	p.pulsa("Volver a intentarlo")
	p.dice("Vinculando c.")
	contesta(true)
	p.dice("Ya trabajan juntos.")
	p.enfocado("H1# Ya trabajan juntos.")
	for _, ancho := range []int{390, 1280} {
		p.talla(ancho, 900)
		p.captura(fmt.Sprintf("vincular-listo-%d", ancho))
		p.revisa("listo")
	}
	if f := n.foto(); len(f.Equipos) != 3 {
		t.Errorf("quedan %+v", f.Equipos)
	}
	p.ir("/vincular")
	p.dice("Ahora no hay ninguno que vincular.")
	p.pulsa("Instalar trun en otro equipo")
	p.dice("Pega una línea en su terminal.")
}
