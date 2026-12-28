package cli

import (
	"cmp"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"trun/internal/cliente"
	"trun/internal/daemon"
	"trun/internal/historial"
	"trun/internal/texto"
)

func foto() (*daemon.Estado, error) {
	r, err := cliente.Consultar(daemon.Mensaje{T: "status"})
	if err != nil {
		return nil, err
	}
	return r.Todo, nil
}

func status(a []string, js bool) int {
	e, err := foto()
	if err != nil {
		return fallo(err)
	}
	if js || slices.Contains(a, "--json") {
		return enJSON(e)
	}
	fmt.Print(pintar(e, ancho()))
	return 0
}

// top es la vista en vivo (RF-75).
func top([]string, bool) int {
	if !term.IsTerminal(int(os.Stdout.Fd())) {
		return uso("`trun top` necesita un terminal; usa `trun status`")
	}
	end := make(chan os.Signal, 1)
	signal.Notify(end, os.Interrupt, syscall.SIGTERM)
	fmt.Print("\x1b[?1049h\x1b[?25l")
	defer fmt.Print("\x1b[?25h\x1b[?1049l")
	for {
		e, err := foto()
		t := ""
		if err != nil {
			t = "No hay conexión con trund: " + err.Error() + "\n"
		} else {
			t = pintar(e, ancho())
		}
		t += "\nCtrl-C para salir"
		fmt.Print("\x1b[H" + strings.ReplaceAll(t, "\n", "\x1b[K\r\n") + "\x1b[J")
		select {
		case <-end:
			return 0
		case <-time.After(time.Second):
		}
	}
}

func ancho() int {
	if w, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil && w > 0 {
		return w
	}
	return 160
}

func recortar(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:max(1, n-1)]) + "…"
}

func barra(pct float64) string {
	n := int(pct/10 + 0.5)
	return strings.Repeat("█", n) + strings.Repeat("░", 10-n)
}

func pintar(e *daemon.Estado, w int) string {
	var b strings.Builder
	linea := func(f string, a ...any) { b.WriteString(recortar(fmt.Sprintf(f, a...), w) + "\n") }
	for _, m := range e.Machines {
		if m.Estado == daemon.Caida || m.Estado == daemon.OtraVersion {
			linea("%s  %s", m.Name, textoEstado(m))
			continue
		}
		estado := textoEstado(m)
		if estado == "" {
			estado = "en línea"
		}
		linea("%s  %s CPU %3.0f %%  ·  núcleos %d de %d  ·  %s%s", m.Name, barra(m.CPU), m.CPU, m.InUse, m.Budget, estado, porRed(m))
		if m.Notice != "" {
			linea("  ⚠ %s", m.Notice)
		}
		if m.NotTaking != "" {
			linea("  ⚠ no recibe trabajos de otros: %s", m.NotTaking)
		}
		for _, x := range m.Marks {
			if x.Only { // de un comando se dice en su trabajo
				continue
			}
			linea("  ⚠ no recibe %s de %s: %s", cmp.Or(x.Runner, "trabajos"), x.Project, x.Reason)
		}
	}
	for _, a := range e.Avisos {
		linea("⚠ %s %s", cliente.TextoAviso(a), cliente.QueHacer(a))
	}
	if e.Puerto != "" {
		linea("⚠ Los demás equipos no pueden conectar con este: %s", e.Puerto)
	}
	if e.Config != "" {
		linea("⚠ config.toml tiene un error y siguen los ajustes de antes: %s", e.Config)
	}
	if e.Paused {
		linea("⏸ La cola está en pausa: `trun resume` la reanuda")
	}
	linea("\nEN EJECUCIÓN")
	donde := func(string) string { return "" }
	if len(e.Machines) > 1 {
		donde = func(m string) string { return " · " + m }
	}
	for _, t := range e.Running {
		linea("  #%-5d %-8s %s%s · %s · %s · %s · %s", t.ID, texto.Duracion(time.Since(t.Inicio)), quien(t), donde(t.Machine),
			texto.Plural(t.NucleosConcedidos, "núcleo", "núcleos"), t.LimiteSO, t.Origin, t.CmdOriginal)
	}
	ajenos := deOtros(e)
	for _, c := range ajenos {
		linea("  %s %-8s %s · %s@%s · %s · %s · %s", c.id, texto.Duracion(time.Since(c.Inicio)), c.Runner, c.Repo, c.Worktree, c.en,
			texto.Plural(c.Nucleos, "núcleo", "núcleos"), c.Comando)
	}
	if len(e.Running)+len(ajenos) == 0 {
		linea("  Nada en ejecución")
	}
	linea("\nEN COLA")
	for _, t := range e.Queue {
		linea("  %d. #%-4d %-8s %s · %s", t.Posicion, t.ID, texto.Duracion(time.Since(t.QueuedAt)), quien(t.Job), t.Reason)
	}
	if len(e.Queue) == 0 {
		linea("  Nada en cola")
	}
	if len(e.Recientes) > 0 {
		linea("\nRECIENTES")
		for _, t := range e.Recientes {
			cod := "—"
			if t.ExitCode != nil {
				cod = strconv.Itoa(*t.ExitCode)
			}
			d := "—"
			if !t.Inicio.IsZero() {
				d = texto.Duracion(t.End.Sub(t.Inicio))
			}
			linea("  #%-5d %-8s %s%s · %s, exit %s%s", t.ID, d, quien(t), donde(t.Machine), t.Estado, cod, recuento(t))
		}
	}
	return b.String()
}

// deOtros son los trabajos en marcha que no se lanzaron desde aquí, corran donde corran.
func deOtros(e *daemon.Estado) (r []ajeno) {
	yo := ""
	for _, m := range e.Machines {
		if m.Yo {
			yo = m.Key
		}
	}
	for _, m := range e.Machines {
		if m.Estado == daemon.Caida {
			continue
		}
		for _, c := range m.Corren {
			if c.Origin != yo {
				r = append(r, ajeno{c, fmt.Sprintf("%s/%d", c.Desde, c.ID), m.Name})
			}
		}
	}
	return r
}

type ajeno struct {
	daemon.Corre
	id, en string // con el id se puede cancelar desde aquí
}

// porRed dice por dónde se habla con otro equipo (0002, R-24).
func porRed(m daemon.EstadoMaquina) string {
	if m.Red == "" {
		return ""
	}
	return fmt.Sprintf("  ·  %s, %d ms", m.Red, max(1, int(m.MS+0.5)))
}

func quien(t historial.Job) string {
	return fmt.Sprintf("%s · %s@%s", t.Runner, t.Repo, t.Worktree)
}

func recuento(t historial.Job) string {
	if t.Tests == nil {
		return ""
	}
	return fmt.Sprintf(" · %s, %s", texto.Plural(t.Tests.OK, "aprobado", "aprobados"), texto.Plural(t.Tests.Fallidos, "fallido", "fallidos"))
}

func stats(a []string, js bool) int {
	dias := 7
	for i := range a {
		if a[i] == "--days" && i+1 < len(a) {
			n, err := strconv.Atoi(a[i+1])
			if err != nil || n < 1 {
				return uso("valor no válido para --days")
			}
			dias = n
		}
	}
	r, err := cliente.Consultar(daemon.Mensaje{T: "stats", Dias: dias})
	if err != nil {
		return fallo(err)
	}
	if js || slices.Contains(a, "--json") {
		return enJSON(r.Filas)
	}
	if len(r.Filas) == 0 {
		fmt.Printf("Sin trabajos en los últimos %s.\n", texto.Plural(dias, "día", "días"))
		return 0
	}
	fmt.Printf("Últimos %s, de más a menos CPU\n\n", texto.Plural(dias, "día", "días"))
	fmt.Printf("%-24s %-12s %6s %9s %9s %9s %8s %9s\n", "REPO", "RUNNER", "VECES", "MEDIA", "MÁXIMO", "ESPERA", "FALLOS", "HORAS CPU")
	s := func(f float64) string { return texto.Duracion(time.Duration(f * float64(time.Second))) }
	for _, f := range r.Filas {
		fmt.Printf("%-24s %-12s %6d %9s %9s %9s %6.0f %% %9s\n", recortar(f.Repo, 24), recortar(f.Runner, 12), f.Ejecuciones,
			s(f.MediaS), s(f.MaximoS), s(f.EsperaS), f.FallosPct, texto.Decimal(f.HorasCPU))
	}
	return 0
}
