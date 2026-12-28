package cli

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"trun/internal/cliente"
	"trun/internal/daemon"
	"trun/internal/entorno"
	"trun/internal/grupo"
	"trun/internal/remoto"
	"trun/internal/texto"
)

// order is `trun order [machine…] [--free]` (0003, R-1).
func order(a []string, js bool) int {
	freePort := slices.Contains(a, "--free")
	ns := slices.DeleteFunc(slices.Clone(a), func(s string) bool { return s == "--free" })
	for _, n := range ns {
		if strings.HasPrefix(n, "-") {
			return usage("se usa `trun order [equipo…] [--free]`")
		}
	}
	if len(a) > 0 {
		mode := group.InOrder
		if freePort {
			mode = group.ToFreest
		}
		var peers []string // nil: it only changes the mode
		if len(ns) > 0 {
			peers = ns
		}
		if err := client.Action("orden", map[string]any{"equipos": peers, "modo": mode}, nil); err != nil {
			return failure(err)
		}
	}
	e, err := snapshot()
	if err != nil {
		return failure(err)
	}
	if js {
		var r []string
		for _, m := range e.Machines {
			r = append(r, m.Name)
		}
		return toJSON(map[string]any{"modo": e.Mode, "equipos": r})
	}
	fmt.Println(orderText(e))
	return 0
}

func orderText(e *daemon.State) string {
	if len(e.Machines) < 2 {
		return "Solo está este equipo. Vincula otro con `trun link` y aquí eliges el orden."
	}
	var b strings.Builder
	if e.Mode == group.ToFreest {
		b.WriteString("Cada trabajo va al equipo más libre. Si empatan, en este orden:\n")
	} else {
		b.WriteString("Cada trabajo va al primero que tenga sitio:\n")
	}
	for i, m := range e.Machines {
		b.WriteString(fmt.Sprintf("  %d. %s", i+1, m.Name))
		if t := stateText(m); t != "" {
			b.WriteString("  " + color(dim, t))
		}
		b.WriteString("\n")
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// use is `trun drain` and `trun undrain` (R-5).
func use(si bool) func([]string, bool) int {
	return func(a []string, _ bool) int {
		if len(a) != 1 {
			return usage("se usa `trun " + map[bool]string{true: "undrain", false: "drain"}[si] + " <equipo>`")
		}
		if err := client.Action("usar", map[string]any{"equipo": a[0], "si": si}, nil); err != nil {
			return failure(err)
		}
		if si {
			fmt.Printf("«%s» vuelve a recibir trabajos.\n", a[0])
		} else {
			fmt.Printf("«%s» deja de recibir trabajos. Lo que tiene en marcha termina, y puede seguir mandando los suyos.\n", a[0])
		}
		return 0
	}
}

// unstick is `trun unlock <machine>` (RF-56).
func unstick(a []string, _ bool) int {
	if len(a) != 1 {
		return usage("se usa `trun unlock <equipo>`")
	}
	var n int
	if err := client.Action("soltar", map[string]any{"equipo": a[0]}, &n); err != nil {
		return failure(err)
	}
	if n == 0 {
		fmt.Printf("No había nada atascado con «%s» en este equipo. Se le ha pedido que suelte lo que no reconozca.\n", a[0])
	} else {
		fmt.Printf("%s con «%s».\n", text.Plural(n, "reserva liberada", "reservas liberadas"), a[0])
	}
	return 0
}

// clean is `trun prune` (R-15). It deletes, so a person asks for it.
func clean([]string, bool) int {
	if !client.Person() {
		return onlyPerson("prune")
	}
	var r daemon.Cleaned
	if err := client.Action("limpiar", nil, &r); err != nil {
		return failure(err)
	}
	fmt.Printf("%s en este equipo.", text.Plural(r.Here, "copia borrada", "copias borradas"))
	if len(r.Others) > 0 {
		fmt.Printf(" Se ha pedido lo mismo a %s.", enumerate(r.Others))
	}
	fmt.Println()
	return 0
}

// cancelJob accepts a job of this machine (12) or of another (NucBox/12).
func cancelJob(a []string, _ bool) int {
	if len(a) == 0 {
		return usage("falta el número del trabajo")
	}
	host, num, ok := strings.Cut(a[0], "/")
	if !ok {
		host, num = "", a[0]
	}
	id, err := strconv.Atoi(strings.TrimPrefix(num, "#"))
	if err != nil {
		return usage(fmt.Sprintf("%q no es un número de trabajo", a[0]))
	}
	if _, err := client.Ask(daemon.Msg{T: "cancel", ID: id, Host: host}); err != nil {
		return failure(err)
	}
	fmt.Printf("#%d: cancelación enviada.\n", id)
	return 0
}

// executor is the internal command trund runs a job from another machine with.
func executor([]string, bool) int {
	if err := remote.Execute(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func readEnviron(a []string, _ bool) int {
	if len(a) != 1 {
		return client.ExitUsage
	}
	if err := environ.WriteFile(a[0]); err != nil {
		return 1
	}
	return 0
}
