package cli

import (
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"trun/internal/cliente"
	"trun/internal/daemon"
	_ "trun/internal/panel" // las pantallas que sirve trund
	"trun/internal/texto"
)

// abrirPanel es `trun panel` (0004, R-1): solo para una persona, con un código que vale una
// vez y durante medio minuto.
func abrirPanel(a []string, _ bool) int {
	if len(a) > 0 {
		return uso("`trun panel` no lleva argumentos")
	}
	if !cliente.Person() {
		return soloPersona("panel")
	}
	var dir string
	if err := cliente.Action("panel", nil, &dir); err != nil {
		return fallo(err)
	}
	abre := "xdg-open"
	if runtime.GOOS == "darwin" {
		abre = "open"
	}
	c := exec.Command(abre, dir)
	if err := c.Start(); err == nil {
		end := make(chan error, 1)
		go func() { end <- c.Wait() }()
		select {
		case err = <-end:
		case <-time.After(2 * time.Second): // sigue abriéndolo
		}
		if err == nil {
			fmt.Println("Panel abierto en el navegador.")
			fmt.Println(color(tenue, "Si no lo ves, abre esta dirección en este equipo en menos de medio minuto: "+dir))
			return 0
		}
	}
	fmt.Println("Abre esta dirección en el navegador de este equipo, en menos de medio minuto:")
	fmt.Println(dir)
	return 0
}

// trasLimpieza: guardar menos días borra, así que lo confirma una persona (0004, R-25).
// Hasta entonces se sigue limpiando como antes.
func trasLimpieza() int {
	var s daemon.SurplusOnes
	if err := cliente.Action("sobran", nil, &s); err != nil || !s.Removal {
		return 0
	}
	if !cliente.Person() {
		fmt.Println("No se borrará nada de más hasta que una persona lo confirme en Ajustes, en el panel.")
		return 0
	}
	var what []string
	if s.Outputs > 0 {
		what = append(what, texto.Plural(s.Outputs, "salida", "salidas"))
	}
	if s.Copies > 0 {
		what = append(what, texto.Plural(s.Copies, "copia de tu código", "copias de tu código"))
	}
	if len(what) == 0 {
		fmt.Println("Ahora no se borra nada, pero desde hoy se guardará menos tiempo.")
	} else {
		fmt.Printf("Se borrarán %s%s.\n", strings.Join(what, " y "), map[bool]string{true: fmt.Sprintf(" en %d equipos", s.Peers)}[s.Peers > 1])
	}
	if len(s.Without) > 0 {
		fmt.Printf("Sin conexión ahora, lo harán al volver: %s.\n", enumerar(s.Without))
	}
	r, ok := preguntar("¿Sigo?", "s", "n")
	if !ok {
		fmt.Println("Queda pendiente: se confirma en Ajustes, en el panel.")
		return 0
	}
	if err := cliente.Action("limpieza", map[string]any{"si": r == "s", "dias": s.Days}, nil); err != nil {
		return fallo(err)
	}
	if r != "s" {
		fmt.Println("Se queda como estaba.")
	}
	return 0
}
