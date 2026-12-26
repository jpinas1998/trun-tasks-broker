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

// orden es `trun order [equipo…] [--free]` (0003, R-1).
func orden(a []string, js bool) int {
	libre := slices.Contains(a, "--free")
	ns := slices.DeleteFunc(slices.Clone(a), func(s string) bool { return s == "--free" })
	for _, n := range ns {
		if strings.HasPrefix(n, "-") {
			return uso("se usa `trun order [equipo…] [--free]`")
		}
	}
	if len(a) > 0 {
		modo := grupo.EnOrden
		if libre {
			modo = grupo.AlLibre
		}
		var equipos []string // nil: solo cambia el modo
		if len(ns) > 0 {
			equipos = ns
		}
		if err := cliente.Accion("orden", map[string]any{"equipos": equipos, "modo": modo}, nil); err != nil {
			return fallo(err)
		}
	}
	e, err := foto()
	if err != nil {
		return fallo(err)
	}
	if js {
		var r []string
		for _, m := range e.Maquinas {
			r = append(r, m.Nombre)
		}
		return enJSON(map[string]any{"modo": e.Modo, "equipos": r})
	}
	fmt.Println(textoOrden(e))
	return 0
}

func textoOrden(e *daemon.Estado) string {
	if len(e.Maquinas) < 2 {
		return "Solo está este equipo. Vincula otro con `trun link` y aquí eliges el orden."
	}
	var b strings.Builder
	if e.Modo == grupo.AlLibre {
		b.WriteString("Cada trabajo va al equipo más libre. Si empatan, en este orden:\n")
	} else {
		b.WriteString("Cada trabajo va al primero que tenga sitio:\n")
	}
	for i, m := range e.Maquinas {
		b.WriteString(fmt.Sprintf("  %d. %s", i+1, m.Nombre))
		if t := textoEstado(m); t != "" {
			b.WriteString("  " + color(tenue, t))
		}
		b.WriteString("\n")
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// usar es `trun drain` y `trun undrain` (R-5).
func usar(si bool) func([]string, bool) int {
	return func(a []string, _ bool) int {
		if len(a) != 1 {
			return uso("se usa `trun " + map[bool]string{true: "undrain", false: "drain"}[si] + " <equipo>`")
		}
		if err := cliente.Accion("usar", map[string]any{"equipo": a[0], "si": si}, nil); err != nil {
			return fallo(err)
		}
		if si {
			fmt.Printf("«%s» vuelve a recibir trabajos.\n", a[0])
		} else {
			fmt.Printf("«%s» deja de recibir trabajos. Lo que tiene en marcha termina, y puede seguir mandando los suyos.\n", a[0])
		}
		return 0
	}
}

// desatascar es `trun unlock <equipo>` (RF-56).
func desatascar(a []string, _ bool) int {
	if len(a) != 1 {
		return uso("se usa `trun unlock <equipo>`")
	}
	var n int
	if err := cliente.Accion("soltar", map[string]any{"equipo": a[0]}, &n); err != nil {
		return fallo(err)
	}
	if n == 0 {
		fmt.Printf("No había nada atascado con «%s» en este equipo. Se le ha pedido que suelte lo que no reconozca.\n", a[0])
	} else {
		fmt.Printf("%s con «%s».\n", texto.Plural(n, "reserva liberada", "reservas liberadas"), a[0])
	}
	return 0
}

// limpiar es `trun prune` (R-15). Borra, así que lo pide una persona.
func limpiar([]string, bool) int {
	if !cliente.Persona() {
		return soloPersona("prune")
	}
	var r daemon.Limpiado
	if err := cliente.Accion("limpiar", nil, &r); err != nil {
		return fallo(err)
	}
	fmt.Printf("%s en este equipo.", texto.Plural(r.Aqui, "copia borrada", "copias borradas"))
	if len(r.Otros) > 0 {
		fmt.Printf(" Se ha pedido lo mismo a %s.", enumerar(r.Otros))
	}
	fmt.Println()
	return 0
}

// cancelar acepta un trabajo de este equipo (12) o de otro (NucBox/12).
func cancelar(a []string, _ bool) int {
	if len(a) == 0 {
		return uso("falta el número del trabajo")
	}
	host, num, ok := strings.Cut(a[0], "/")
	if !ok {
		host, num = "", a[0]
	}
	id, err := strconv.Atoi(strings.TrimPrefix(num, "#"))
	if err != nil {
		return uso(fmt.Sprintf("%q no es un número de trabajo", a[0]))
	}
	if _, err := cliente.Consultar(daemon.Mensaje{T: "cancel", ID: id, Host: host}); err != nil {
		return fallo(err)
	}
	fmt.Printf("#%d: cancelación enviada.\n", id)
	return 0
}

// ejecutor es la orden interna con la que trund corre un trabajo de otro equipo.
func ejecutor([]string, bool) int {
	if err := remoto.Ejecutar(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func leerEntorno(a []string, _ bool) int {
	if len(a) != 1 {
		return cliente.SalidaUso
	}
	if err := entorno.Escribir(a[0]); err != nil {
		return 1
	}
	return 0
}
