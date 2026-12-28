package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"

	"trun/internal/cliente"
	"trun/internal/config"
	"trun/internal/daemon"
	"trun/internal/red"
	"trun/internal/texto"
	"trun/internal/vincular"
)

func soloPersona(what string) int {
	fmt.Fprintf(os.Stderr, "trun: %s solo puede hacerlo una persona: ejecuta `trun %s` tú en un terminal, o hazlo en el panel.\n", what, what)
	return cliente.SalidaUso
}

func situacion(v vincular.Vecino) string {
	s := map[string]string{
		vincular.EnWifi: "en tu misma wifi", vincular.EnTailscale: "por Tailscale", vincular.SinTrun: "todavía no tiene trun",
		vincular.Apagado: "apagado", vincular.Vinculado: "ya vinculado", vincular.NoReply: "no contesta: mira su cortafuegos",
		vincular.MuyVieja: "su trun es demasiado viejo: instálalo otra vez", vincular.Closed: "no acepta: hay que vincularlo desde él",
	}[v.Estado]
	if len(v.Con) > 0 && v.SePuede() {
		s += ", con " + enumerar(v.Con)
	}
	return s
}

func enumerar(s []string) string {
	if len(s) < 2 {
		return strings.Join(s, "")
	}
	return strings.Join(s[:len(s)-1], ", ") + " y " + s[len(s)-1]
}

// vincularEquipos es `trun link` (0002, R-4 a R-12).
func vincularEquipos(a []string, _ bool) int {
	if len(a) > 0 {
		return uso("`trun link` no lleva argumentos: los equipos se eligen en la lista")
	}
	if !cliente.Persona() {
		return soloPersona("link")
	}
	fmt.Print(color(tenue, "Buscando tus equipos…"))
	var vs daemon.Vecinos
	err := cliente.Accion("vecinos", nil, &vs)
	fmt.Print("\r\x1b[K")
	if err != nil {
		return fallo(err)
	}
	if vs.Missing != "" {
		fmt.Println(vs.Missing + " Después repite `trun link`.")
		return 1
	}
	if n := actualizarViejos(); n >= 0 {
		return n
	}
	if len(vs.Equipos) == 0 {
		fmt.Println("En tu cuenta de Tailscale solo está este equipo. Entra con la misma cuenta en el otro y repite `trun link`.")
		return 1
	}
	ids, ok := elegirEquipos(vs.Equipos)
	if !ok {
		fmt.Println("No se ha cambiado nada.")
		return 0
	}
	if ids == nil {
		return 1
	}
	var p daemon.Previo
	if err := cliente.Accion("previo", daemon.Eleccion{IDs: ids}, &p); err != nil {
		return fallo(err)
	}
	fmt.Printf("\nQuedarán juntos %s.\n", enumerar(p.Equipos))
	if len(p.Cambios) > 0 {
		fmt.Println("Hay dos nombres iguales: " + cambiosDeNombre(p.Cambios) + ".")
	}
	if len(p.Fuera) > 0 {
		fmt.Printf("%s no entra%s: se desvinculó desde otro de tus equipos. Para que vuelva, vincúlalo después.\n", enumerar(p.Fuera), map[bool]string{true: "n"}[len(p.Fuera) > 1])
	}
	fmt.Printf("El orden y los ajustes serán los de «%s».\n", p.AjustesDe)
	fmt.Println(color(tenue, permisos))
	if r, ok := preguntar("¿Los vinculo?", "s", "n"); !ok || r != "s" {
		fmt.Println("No se ha cambiado nada.")
		return 0
	}
	fmt.Println()
	ctx, end := signal.NotifyContext(context.Background(), os.Interrupt)
	defer end()
	pasos := map[string]vincular.Paso{}
	var orden []string
	nombres := map[string]string{}
	for _, v := range vs.Equipos {
		nombres[v.ID] = v.Name
	}
	for _, id := range ids {
		pasos[id] = vincular.Paso{ID: id, Name: nombres[id], Fase: vincular.FaseConectando}
		orden = append(orden, id)
	}
	var l lienzo
	pintar := func() {
		var b strings.Builder
		for _, id := range orden {
			b.WriteString(lineaPaso(pasos[id]) + "\n")
		}
		l.pintar(b.String())
	}
	pintar()
	rs, err := cliente.Vincular(ctx, ids, func(p vincular.Paso) { pasos[p.ID] = p; pintar() })
	if errors.Is(err, context.Canceled) {
		fmt.Println("Cancelado. Los que ya habían terminado se quedan vinculados.")
		return 130
	}
	if err != nil {
		return fallo(err)
	}
	mal, distintas := 0, false
	for _, r := range rs {
		pasos[r.ID] = r
		if r.Fase == vincular.FaseFallo {
			mal++
		}
		distintas = distintas || r.Distinta
	}
	pintar()
	for _, r := range rs {
		if r.Detalle != "" {
			fmt.Println(color(rojo, "× ") + mayuscula(r.Detalle) + ".")
		}
		if r.Notice != "" {
			fmt.Println(color(ambar, "! ") + r.Name + ": " + r.Notice)
		}
	}
	if distintas {
		fmt.Println(color(ambar, "! ") + "No llevan la misma versión de trun: repite `trun link` para actualizar el más viejo.")
	}
	if mal == len(rs) {
		return 1
	}
	if e, err := foto(); err == nil {
		n := 0
		for _, m := range e.Machines {
			if m.Estado != daemon.Caida {
				n += m.Budget
			}
		}
		fmt.Printf("\n%s%s\n", color(negrita, "Ya trabajan juntos. "), color(tenue, fmt.Sprintf("%d núcleos entre tus %d equipos.", n, len(e.Machines))))
	}
	var sin []string
	for _, v := range vs.Equipos {
		if v.Estado == vincular.SinTrun {
			sin = append(sin, v.Name)
		}
	}
	if len(sin) > 0 {
		fmt.Printf("\n%s todavía no tiene%s trun. ", enumerar(sin), map[bool]string{true: "n"}[len(sin) > 1])
		comoInstalar()
	}
	if mal > 0 {
		return 1
	}
	return 0
}

func mayuscula(s string) string {
	r := []rune(s)
	if len(r) > 0 {
		r[0] = []rune(strings.ToUpper(string(r[0])))[0]
	}
	return string(r)
}

func cambiosDeNombre(c map[string]string) string {
	var r []string
	for de, a := range c {
		r = append(r, fmt.Sprintf("«%s» pasa a llamarse «%s»", de, a))
	}
	slices.Sort(r)
	return enumerar(r)
}

func lineaPaso(p vincular.Paso) string {
	switch p.Fase {
	case vincular.FaseHecho:
		what := "vinculado"
		if p.Red != "" {
			what = fmt.Sprintf("%s, %d ms", p.Red, p.MS)
		}
		return color(verde, "✓ ") + fmt.Sprintf("%-20s ", p.Name) + color(tenue, what)
	case vincular.FaseFallo:
		return color(rojo, "× ") + fmt.Sprintf("%-20s ", p.Name) + color(tenue, "no se ha vinculado")
	case vincular.FaseEspera:
		return "· " + fmt.Sprintf("%-20s ", p.Name) + color(ambar, "Acéptalo en ese equipo: escribe allí `trun` o abre su panel")
	case vincular.FaseProbando:
		return "· " + fmt.Sprintf("%-20s ", p.Name) + color(tenue, "probando la conexión…")
	case vincular.FaseVinculando:
		return "· " + fmt.Sprintf("%-20s ", p.Name) + color(tenue, "vinculando…")
	}
	return "· " + fmt.Sprintf("%-20s ", p.Name) + color(tenue, "conectando…")
}

// elegirEquipos enseña la lista y deja marcar. ok es falso si se cancela; nil, si no hay
// ninguno que se pueda vincular.
func elegirEquipos(vs []vincular.Vecino) (ids []string, ok bool) {
	ancho := 0
	var free []int
	for i, v := range vs {
		ancho = max(ancho, len([]rune(v.Name)))
		if v.SePuede() {
			free = append(free, i)
		}
	}
	fila := func(mark string, v vincular.Vecino) string {
		return fmt.Sprintf("%s%-*s  ", mark, ancho, v.Name) + color(tenue, situacion(v))
	}
	sinTrun := slices.ContainsFunc(vs, func(v vincular.Vecino) bool { return v.Estado == vincular.SinTrun })
	if len(free) == 0 {
		for _, v := range vs {
			fmt.Println(fila("  ", v))
		}
		fmt.Println()
		if sinTrun {
			comoInstalar()
		} else {
			fmt.Println("Ahora no hay ninguno que se pueda vincular.")
		}
		return nil, true
	}
	t, err := abrirTeclado()
	if err != nil {
		fallo(err)
		return nil, true
	}
	defer t.cerrar()
	marcados := map[int]bool{}
	for _, i := range free {
		marcados[i] = true
	}
	var l lienzo
	sel := 0
	notice := ""
	for {
		var b strings.Builder
		b.WriteString(color(negrita, "¿Qué equipos vinculamos?") + "\n")
		for i, v := range vs {
			if !v.SePuede() {
				b.WriteString(color(apagadoC, fmt.Sprintf("    %-*s  %s", ancho, v.Name, situacion(v))) + "\n")
				continue
			}
			m := "  "
			if free[sel] == i {
				m = "› "
			}
			if marcados[i] {
				m += "■ "
			} else {
				m += "□ "
			}
			b.WriteString(fila(m, v) + "\n")
		}
		b.WriteString(color(tenue, "  Espacio para marcar, Intro para seguir, Esc para salir") + "\n")
		if notice != "" {
			b.WriteString(color(ambar, "  "+notice) + "\n")
		}
		l.pintar(b.String())
		k, _ := t.leer(0)
		notice = ""
		switch k {
		case arriba:
			sel = (sel + len(free) - 1) % len(free)
		case abajo:
			sel = (sel + 1) % len(free)
		case espacio:
			marcados[free[sel]] = !marcados[free[sel]]
		case salir:
			return nil, false
		case intro:
			for _, i := range free {
				if marcados[i] {
					ids = append(ids, vs[i].ID)
				}
			}
			if len(ids) > 0 {
				return ids, true
			}
			notice = "Marca al menos uno."
		}
	}
}

// comoInstalar da la línea que se pega en el otro equipo (R-1).
func comoInstalar() {
	l := lineaInstalar()
	if l == "" {
		return
	}
	fmt.Printf("Para poner trun en otro equipo Mac o Linux, pega esto en su terminal y repite `trun link`:\n\n  %s\n\n", l)
}

func lineaInstalar() string {
	g, _ := config.Cargar()
	return red.LineaInstalar(context.Background(), g.Red.Puerto)
}

// actualizarViejos: repetir `trun link` pone al día al equipo que lleve otra versión
// (R-13). Devuelve -1 si no había nada que hacer.
func actualizarViejos() int {
	e, err := foto()
	if err != nil {
		return fallo(err)
	}
	var ns []string
	var ks []string
	for _, m := range e.Machines {
		if m.Estado == daemon.OtraVersion {
			ns, ks = append(ns, m.Name), append(ks, m.Key)
		}
	}
	if len(ks) == 0 {
		return -1
	}
	fmt.Printf("%s no lleva%s la misma versión de trun que este equipo.\n", enumerar(ns), map[bool]string{true: "n"}[len(ns) > 1])
	fmt.Println(color(tenue, "Se pone al día el más viejo de cada pareja, cuando acabe lo que tenga en marcha."))
	r, ok := preguntar("¿Sigo?", "s", "n")
	if !ok {
		return 0
	}
	if r != "s" {
		return -1
	}
	for _, k := range ks {
		if err := cliente.Accion("actualizar", map[string]any{"equipo": k}, nil); err != nil {
			return fallo(err)
		}
	}
	fmt.Print("Actualizando…")
	for t0 := time.Now(); time.Since(t0) < 3*time.Minute; time.Sleep(time.Second) {
		if e, err = foto(); err != nil {
			continue
		}
		for _, m := range e.Machines {
			if slices.Contains(ks, m.Key) && m.Estado == daemon.OtraVersion && strings.HasPrefix(m.Notice, "no se pudo") {
				fmt.Printf("\r\x1b[K%s%s: %s.\n", color(rojo, "× "), m.Name, m.Notice)
				return 1
			}
		}
		if !slices.ContainsFunc(e.Machines, func(m daemon.EstadoMaquina) bool {
			return slices.Contains(ks, m.Key) && m.Estado != daemon.EnLinea && m.Estado != daemon.HeldBack && m.Estado != daemon.SwitchedOff
		}) {
			fmt.Println("\r\x1b[K" + color(verde, "✓ ") + "Todos llevan la misma versión.")
			return 0
		}
	}
	fmt.Println("\r\x1b[KSigue pendiente: se actualizará solo cuando acabe lo que tiene en marcha.")
	return 0
}

// desvincular es `trun unlink <equipo>` (R-16).
func desvincular(a []string, _ bool) int {
	if len(a) != 1 || a[0] == "" {
		return uso("se usa `trun unlink <equipo>`")
	}
	if !cliente.Persona() {
		return soloPersona("unlink")
	}
	e, err := foto()
	if err != nil {
		return fallo(err)
	}
	i := slices.IndexFunc(e.Machines, func(m daemon.EstadoMaquina) bool { return strings.EqualFold(m.Name, a[0]) })
	if i < 0 {
		var ns []string
		for _, m := range e.Machines {
			ns = append(ns, m.Name)
		}
		return fallo(fmt.Errorf("no hay ningún equipo que se llame %q; están: %s", a[0], strings.Join(ns, ", ")))
	}
	if len(e.Machines) < 2 {
		fmt.Println("Este equipo no está vinculado con ningún otro.")
		return 0
	}
	m := e.Machines[i]
	if m.Yo {
		fmt.Printf("«%s» es este equipo: saldrá del grupo y se quedará solo, con sus ajustes. Los demás siguen juntos.\n", m.Name)
	} else {
		fmt.Printf("«%s» se quita de todos tus equipos y no podrá volver a conectarse hasta que lo vincules otra vez.\n", m.Name)
	}
	// Se corta lo que corre en él para otros y lo suyo que corre en otros.
	var en []string
	for _, x := range e.Machines {
		for _, c := range x.Corren {
			if x.Estado != daemon.Caida && (x.Key == m.Key) != (c.Origin == m.Key) {
				en = append(en, fmt.Sprintf("%s de %s", c.Runner, c.Repo))
			}
		}
	}
	if len(en) > 0 {
		fmt.Printf("Tiene %s en marcha y se cortará%s: %s.\n", texto.Plural(len(en), "trabajo", "trabajos"), map[bool]string{true: "n"}[len(en) > 1], enumerar(en))
	}
	borrar := false
	if !m.Yo {
		r, ok := preguntar("¿Borro también las copias de tu código que tiene?", "s", "n")
		if !ok {
			return 130
		}
		borrar = r == "s"
	}
	if r, ok := preguntar("¿Sigo?", "s", "n"); !ok || r != "s" {
		fmt.Println("No se ha cambiado nada.")
		return 0
	}
	if err := cliente.Accion("desvincular", map[string]any{"equipo": m.Key, "borrar": borrar}, nil); err != nil {
		return fallo(err)
	}
	if m.Yo {
		fmt.Println("Este equipo ya no está en el grupo.")
	} else if m.Estado == daemon.Caida {
		fmt.Printf("Desvinculado. «%s» está sin conexión: se enterará cuando vuelva.\n", m.Name)
	} else {
		fmt.Println("Desvinculado.")
	}
	return 0
}
