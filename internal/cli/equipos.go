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

func onlyPerson(what string) int {
	fmt.Fprintf(os.Stderr, "trun: %s solo puede hacerlo una persona: ejecuta `trun %s` tú en un terminal, o hazlo en el panel.\n", what, what)
	return client.ExitUsage
}

func situation(v link.Neighbour) string {
	s := map[string]string{
		link.InWifi: "en tu misma wifi", link.InTailscale: "por Tailscale", link.NoTrun: "todavía no tiene trun",
		link.Off: "apagado", link.Linked: "ya vinculado", link.NoReply: "no contesta: mira su cortafuegos",
		link.TooOld: "su trun es demasiado viejo: instálalo otra vez", link.Closed: "no acepta: hay que vincularlo desde él",
	}[v.State]
	if len(v.WithNotice) > 0 && v.CanBe() {
		s += ", con " + enumerate(v.WithNotice)
	}
	return s
}

func enumerate(s []string) string {
	if len(s) < 2 {
		return strings.Join(s, "")
	}
	return strings.Join(s[:len(s)-1], ", ") + " y " + s[len(s)-1]
}

// linkPeers is `trun link` (0002, R-4 to R-12).
func linkPeers(a []string, _ bool) int {
	if len(a) > 0 {
		return usage("`trun link` no lleva argumentos: los equipos se eligen en la lista")
	}
	if !client.Person() {
		return onlyPerson("link")
	}
	fmt.Print(color(dim, "Buscando tus equipos…"))
	var vs daemon.Neighbours
	err := client.Action("vecinos", nil, &vs)
	fmt.Print("\r\x1b[K")
	if err != nil {
		return failure(err)
	}
	if vs.Missing != "" {
		fmt.Println(vs.Missing + " Después repite `trun link`.")
		return 1
	}
	if n := updateOld(); n >= 0 {
		return n
	}
	if len(vs.Peers) == 0 {
		fmt.Println("En tu cuenta de Tailscale solo está este equipo. Entra con la misma cuenta en el otro y repite `trun link`.")
		return 1
	}
	ids, ok := choosePeers(vs.Peers)
	if !ok {
		fmt.Println("No se ha cambiado nada.")
		return 0
	}
	if ids == nil {
		return 1
	}
	var p daemon.Previous
	if err := client.Action("previo", daemon.Choice{IDs: ids}, &p); err != nil {
		return failure(err)
	}
	fmt.Printf("\nQuedarán juntos %s.\n", enumerate(p.Peers))
	if len(p.Changes) > 0 {
		fmt.Println("Hay dos nombres iguales: " + renames(p.Changes) + ".")
	}
	if len(p.Away) > 0 {
		fmt.Printf("%s no entra%s: se desvinculó desde otro de tus equipos. Para que vuelva, vincúlalo después.\n", enumerate(p.Away), map[bool]string{true: "n"}[len(p.Away) > 1])
	}
	fmt.Printf("El orden y los ajustes serán los de «%s».\n", p.SettingsOf)
	fmt.Println(color(dim, permissions))
	if r, ok := query("¿Los vinculo?", "s", "n"); !ok || r != "s" {
		fmt.Println("No se ha cambiado nada.")
		return 0
	}
	fmt.Println()
	ctx, end := signal.NotifyContext(context.Background(), os.Interrupt)
	defer end()
	steps := map[string]link.Step{}
	var order []string
	names := map[string]string{}
	for _, v := range vs.Peers {
		names[v.ID] = v.Name
	}
	for _, id := range ids {
		steps[id] = link.Step{ID: id, Name: names[id], Phase: link.PhaseConnecting}
		order = append(order, id)
	}
	var l canvas
	paint := func() {
		var b strings.Builder
		for _, id := range order {
			b.WriteString(stepLine(steps[id]) + "\n")
		}
		l.paint(b.String())
	}
	paint()
	rs, err := client.Link(ctx, ids, func(p link.Step) { steps[p.ID] = p; paint() })
	if errors.Is(err, context.Canceled) {
		fmt.Println("Cancelado. Los que ya habían terminado se quedan vinculados.")
		return 130
	}
	if err != nil {
		return failure(err)
	}
	bad, different := 0, false
	for _, r := range rs {
		steps[r.ID] = r
		if r.Phase == link.PhaseFailed {
			bad++
		}
		different = different || r.Different
	}
	paint()
	for _, r := range rs {
		if r.Detail != "" {
			fmt.Println(color(red, "× ") + upperFirst(r.Detail) + ".")
		}
		if r.Notice != "" {
			fmt.Println(color(amber, "! ") + r.Name + ": " + r.Notice)
		}
	}
	if different {
		fmt.Println(color(amber, "! ") + "No llevan la misma versión de trun: repite `trun link` para actualizar el más viejo.")
	}
	if bad == len(rs) {
		return 1
	}
	if e, err := snapshot(); err == nil {
		n := 0
		for _, m := range e.Machines {
			if m.State != daemon.Down {
				n += m.Budget
			}
		}
		fmt.Printf("\n%s%s\n", color(bold, "Ya trabajan juntos. "), color(dim, fmt.Sprintf("%d núcleos entre tus %d equipos.", n, len(e.Machines))))
	}
	var without []string
	for _, v := range vs.Peers {
		if v.State == link.NoTrun {
			without = append(without, v.Name)
		}
	}
	if len(without) > 0 {
		fmt.Printf("\n%s todavía no tiene%s trun. ", enumerate(without), map[bool]string{true: "n"}[len(without) > 1])
		howToInstall()
	}
	if bad > 0 {
		return 1
	}
	return 0
}

func upperFirst(s string) string {
	r := []rune(s)
	if len(r) > 0 {
		r[0] = []rune(strings.ToUpper(string(r[0])))[0]
	}
	return string(r)
}

func renames(c map[string]string) string {
	var r []string
	for de, a := range c {
		r = append(r, fmt.Sprintf("«%s» pasa a llamarse «%s»", de, a))
	}
	slices.Sort(r)
	return enumerate(r)
}

func stepLine(p link.Step) string {
	switch p.Phase {
	case link.PhaseDone:
		what := "vinculado"
		if p.Network != "" {
			what = fmt.Sprintf("%s, %d ms", p.Network, p.MS)
		}
		return color(green, "✓ ") + fmt.Sprintf("%-20s ", p.Name) + color(dim, what)
	case link.PhaseFailed:
		return color(red, "× ") + fmt.Sprintf("%-20s ", p.Name) + color(dim, "no se ha vinculado")
	case link.PhaseWaiting:
		return "· " + fmt.Sprintf("%-20s ", p.Name) + color(amber, "Acéptalo en ese equipo: escribe allí `trun` o abre su panel")
	case link.PhaseTrying:
		return "· " + fmt.Sprintf("%-20s ", p.Name) + color(dim, "probando la conexión…")
	case link.PhaseLinking:
		return "· " + fmt.Sprintf("%-20s ", p.Name) + color(dim, "vinculando…")
	}
	return "· " + fmt.Sprintf("%-20s ", p.Name) + color(dim, "conectando…")
}

// choosePeers shows the list and lets the person tick. ok is false if it is cancelled; nil, if
// there is none that can be linked.
func choosePeers(vs []link.Neighbour) (ids []string, ok bool) {
	width := 0
	var free []int
	for i, v := range vs {
		width = max(width, len([]rune(v.Name)))
		if v.CanBe() {
			free = append(free, i)
		}
	}
	row := func(mark string, v link.Neighbour) string {
		return fmt.Sprintf("%s%-*s  ", mark, width, v.Name) + color(dim, situation(v))
	}
	noTrun := slices.ContainsFunc(vs, func(v link.Neighbour) bool { return v.State == link.NoTrun })
	if len(free) == 0 {
		for _, v := range vs {
			fmt.Println(row("  ", v))
		}
		fmt.Println()
		if noTrun {
			howToInstall()
		} else {
			fmt.Println("Ahora no hay ninguno que se pueda vincular.")
		}
		return nil, true
	}
	t, err := openKeyboard()
	if err != nil {
		failure(err)
		return nil, true
	}
	defer t.shut()
	markedOnes := map[int]bool{}
	for _, i := range free {
		markedOnes[i] = true
	}
	var l canvas
	sel := 0
	notice := ""
	for {
		var b strings.Builder
		b.WriteString(color(bold, "¿Qué equipos vinculamos?") + "\n")
		for i, v := range vs {
			if !v.CanBe() {
				b.WriteString(color(offC, fmt.Sprintf("    %-*s  %s", width, v.Name, situation(v))) + "\n")
				continue
			}
			m := "  "
			if free[sel] == i {
				m = "› "
			}
			if markedOnes[i] {
				m += "■ "
			} else {
				m += "□ "
			}
			b.WriteString(row(m, v) + "\n")
		}
		b.WriteString(color(dim, "  Espacio para marcar, Intro para seguir, Esc para salir") + "\n")
		if notice != "" {
			b.WriteString(color(amber, "  "+notice) + "\n")
		}
		l.paint(b.String())
		k, _ := t.read(0)
		notice = ""
		switch k {
		case upKey:
			sel = (sel + len(free) - 1) % len(free)
		case downKey:
			sel = (sel + 1) % len(free)
		case space:
			markedOnes[free[sel]] = !markedOnes[free[sel]]
		case leave:
			return nil, false
		case intro:
			for _, i := range free {
				if markedOnes[i] {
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

// howToInstall gives the line that gets pasted on the other machine (R-1).
func howToInstall() {
	l := installLine()
	if l == "" {
		return
	}
	fmt.Printf("Para poner trun en otro equipo Mac o Linux, pega esto en su terminal y repite `trun link`:\n\n  %s\n\n", l)
}

func installLine() string {
	g, _ := config.Load()
	return network.InstallLine(context.Background(), g.Network.Port)
}

// updateOld: repeating `trun link` updates the machine that has another version (R-13). It
// returns -1 if there was nothing to do.
func updateOld() int {
	e, err := snapshot()
	if err != nil {
		return failure(err)
	}
	var ns []string
	var ks []string
	for _, m := range e.Machines {
		if m.State == daemon.OtherVersion {
			ns, ks = append(ns, m.Name), append(ks, m.Key)
		}
	}
	if len(ks) == 0 {
		return -1
	}
	fmt.Printf("%s no lleva%s la misma versión de trun que este equipo.\n", enumerate(ns), map[bool]string{true: "n"}[len(ns) > 1])
	fmt.Println(color(dim, "Se pone al día el más viejo de cada pareja, cuando acabe lo que tenga en marcha."))
	r, ok := query("¿Sigo?", "s", "n")
	if !ok {
		return 0
	}
	if r != "s" {
		return -1
	}
	for _, k := range ks {
		if err := client.Action("actualizar", map[string]any{"equipo": k}, nil); err != nil {
			return failure(err)
		}
	}
	fmt.Print("Actualizando…")
	for t0 := time.Now(); time.Since(t0) < 3*time.Minute; time.Sleep(time.Second) {
		if e, err = snapshot(); err != nil {
			continue
		}
		for _, m := range e.Machines {
			if slices.Contains(ks, m.Key) && m.State == daemon.OtherVersion && strings.HasPrefix(m.Notice, "no se pudo") {
				fmt.Printf("\r\x1b[K%s%s: %s.\n", color(red, "× "), m.Name, m.Notice)
				return 1
			}
		}
		if !slices.ContainsFunc(e.Machines, func(m daemon.MachineState) bool {
			return slices.Contains(ks, m.Key) && m.State != daemon.OnlineState && m.State != daemon.HeldBack && m.State != daemon.SwitchedOff
		}) {
			fmt.Println("\r\x1b[K" + color(green, "✓ ") + "Todos llevan la misma versión.")
			return 0
		}
	}
	fmt.Println("\r\x1b[KSigue pendiente: se actualizará solo cuando acabe lo que tiene en marcha.")
	return 0
}

// unlink is `trun unlink <machine>` (R-16).
func unlink(a []string, _ bool) int {
	if len(a) != 1 || a[0] == "" {
		return usage("se usa `trun unlink <equipo>`")
	}
	if !client.Person() {
		return onlyPerson("unlink")
	}
	e, err := snapshot()
	if err != nil {
		return failure(err)
	}
	i := slices.IndexFunc(e.Machines, func(m daemon.MachineState) bool { return strings.EqualFold(m.Name, a[0]) })
	if i < 0 {
		var ns []string
		for _, m := range e.Machines {
			ns = append(ns, m.Name)
		}
		return failure(fmt.Errorf("no hay ningún equipo que se llame %q; están: %s", a[0], strings.Join(ns, ", ")))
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
	// What runs on it for others and what it has running on others is cut off.
	var en []string
	for _, x := range e.Machines {
		for _, c := range x.RunningJobs {
			if x.State != daemon.Down && (x.Key == m.Key) != (c.Origin == m.Key) {
				en = append(en, fmt.Sprintf("%s de %s", c.Runner, c.Repo))
			}
		}
	}
	if len(en) > 0 {
		fmt.Printf("Tiene %s en marcha y se cortará%s: %s.\n", text.Plural(len(en), "trabajo", "trabajos"), map[bool]string{true: "n"}[len(en) > 1], enumerate(en))
	}
	erase := false
	if !m.Yo {
		r, ok := query("¿Borro también las copias de tu código que tiene?", "s", "n")
		if !ok {
			return 130
		}
		erase = r == "s"
	}
	if r, ok := query("¿Sigo?", "s", "n"); !ok || r != "s" {
		fmt.Println("No se ha cambiado nada.")
		return 0
	}
	if err := client.Action("desvincular", map[string]any{"equipo": m.Key, "borrar": erase}, nil); err != nil {
		return failure(err)
	}
	if m.Yo {
		fmt.Println("Este equipo ya no está en el grupo.")
	} else if m.State == daemon.Down {
		fmt.Printf("Desvinculado. «%s» está sin conexión: se enterará cuando vuelva.\n", m.Name)
	} else {
		fmt.Println("Desvinculado.")
	}
	return 0
}
