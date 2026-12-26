package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/term"

	"trun/internal/cliente"
	"trun/internal/daemon"
	"trun/internal/grupo"
	"trun/internal/proceso"
	"trun/internal/texto"
	"trun/internal/vincular"
)

// Colores del diseño, en los 256 del terminal. Sin color si se pide (NO_COLOR).
const (
	tenue    = "38;5;245"
	apagadoC = "38;5;240"
	negrita  = "1"
	rojo     = "38;5;203"
	verde    = "38;5;78"
	ambar    = "38;5;214"
)

func color(c, s string) string {
	if os.Getenv("NO_COLOR") != "" || !proceso.EsTTY(os.Stdout) {
		return s
	}
	return "\x1b[" + c + "m" + s + "\x1b[0m"
}

// tecla que entiende la consola.
type tecla int

const (
	otra tecla = iota
	arriba
	abajo
	izquierda
	derecha
	espacio
	intro
	salir
)

// teclado lee teclas sueltas. Se cierra al devolver el terminal a como estaba.
type teclado struct {
	fd    int
	antes *term.State
	ch    chan byte
}

func abrirTeclado() (*teclado, error) {
	t := &teclado{fd: int(os.Stdin.Fd()), ch: lector()}
	var err error
	t.antes, err = term.MakeRaw(t.fd)
	fmt.Print("\x1b[?25l")
	return t, err
}

func (t *teclado) cerrar() {
	fmt.Print("\x1b[?25h")
	_ = term.Restore(t.fd, t.antes)
}

var entrada chan byte

// lector: uno solo para todo el proceso, o el que quedara a medias se comería la
// siguiente tecla.
func lector() chan byte {
	if entrada == nil {
		entrada = make(chan byte, 64)
		go func() {
			b := make([]byte, 64)
			for {
				n, err := os.Stdin.Read(b)
				for _, c := range b[:n] {
					entrada <- c
				}
				if err != nil {
					close(entrada)
					return
				}
			}
		}()
	}
	return entrada
}

// leer espera una tecla, como mucho max (0 = sin límite; entonces devuelve otra).
func (t *teclado) leer(max time.Duration) (k tecla, letra byte) {
	var plazo <-chan time.Time
	if max > 0 {
		plazo = time.After(max)
	}
	var c byte
	var ok bool
	select {
	case c, ok = <-t.ch:
	case <-plazo:
		return otra, 0
	}
	if !ok {
		return salir, 0
	}
	switch c {
	case 3, 4, 'q':
		return salir, c
	case '\r', '\n':
		return intro, 0
	case ' ':
		return espacio, 0
	case 'k':
		return arriba, c
	case 'j':
		return abajo, c
	case 27:
		var s []byte
		for len(s) < 2 {
			select {
			case x := <-t.ch:
				s = append(s, x)
			case <-time.After(50 * time.Millisecond):
				return salir, 0 // Esc suelto
			}
		}
		switch s[1] {
		case 'A':
			return arriba, 0
		case 'B':
			return abajo, 0
		case 'C':
			return derecha, 0
		case 'D':
			return izquierda, 0
		}
		return otra, 0
	}
	return otra, c
}

// lienzo repinta un bloque de líneas en el mismo sitio.
type lienzo struct{ n int }

func (l *lienzo) pintar(s string) {
	s = strings.TrimSuffix(s, "\n")
	if l.n > 0 {
		fmt.Printf("\x1b[%dA", l.n)
	}
	w := ancho()
	ls := strings.Split(s, "\n")
	for _, x := range ls {
		fmt.Print("\r\x1b[K" + cortarVisible(x, w-1) + "\r\n")
	}
	fmt.Print("\x1b[J")
	l.n = len(ls)
}

func (l *lienzo) borrar() {
	if l.n > 0 {
		fmt.Printf("\x1b[%dA\r\x1b[J", l.n)
	}
	l.n = 0
}

// cortarVisible recorta sin contar los colores: una línea que da la vuelta estropearía
// el repintado.
func cortarVisible(s string, max int) string {
	var b strings.Builder
	n, dentro := 0, false
	for _, r := range s {
		switch {
		case dentro:
			dentro = r != 'm'
		case r == 27:
			dentro = true
		case n >= max:
			continue
		default:
			n++
		}
		b.WriteRune(r)
	}
	return b.String()
}

// menuCorto es `trun` a secas (0002, R-25).
func menuCorto() int {
	if !cliente.Persona() {
		fmt.Print(ayuda)
		return cliente.SalidaUso
	}
	contestarAvisos()
	sel := 0
	for {
		opciones := []string{"Ver en vivo", "Vincular equipos", "Cambiar el orden", "Pausar", "Abrir el panel", "Salir"}
		t, err := abrirTeclado()
		if err != nil {
			return fallo(err)
		}
		var l lienzo
		elegida := -1
		for elegida < 0 {
			e, err := foto()
			if err != nil {
				l.borrar()
				t.cerrar()
				return fallo(err)
			}
			if opciones[3] = "Pausar"; e.Pausada {
				opciones[3] = "Reanudar"
			}
			var b strings.Builder
			b.WriteString("\n" + resumenEquipos(e) + "\n")
			for i, o := range opciones {
				if i == sel {
					b.WriteString(color(negrita, "› "+o) + "\n")
				} else {
					b.WriteString(color(tenue, "  "+o) + "\n")
				}
			}
			l.pintar(b.String())
			switch k, _ := t.leer(time.Second); k {
			case arriba:
				sel = (sel + len(opciones) - 1) % len(opciones)
			case abajo:
				sel = (sel + 1) % len(opciones)
			case intro, derecha:
				elegida = sel
			case salir:
				elegida = 5
			}
		}
		if elegida != 3 {
			l.borrar()
		}
		t.cerrar()
		switch elegida {
		case 0:
			top(nil, false)
		case 1:
			if n := vincularEquipos(nil, false); n == cliente.SalidaUso {
				return n
			}
			pausaTecla()
		case 2:
			ordenar()
		case 3:
			e, err := foto()
			if err == nil {
				t := "pause"
				if e.Pausada {
					t = "resume"
				}
				_, err = cliente.Consultar(daemon.Mensaje{T: t})
			}
			if err != nil {
				return fallo(err)
			}
			l.borrar()
		case 4:
			return abrirPanel(nil, false)
		default:
			return 0
		}
	}
}

func pausaTecla() {
	fmt.Print(color(tenue, "\nPulsa Intro para volver"))
	t, err := abrirTeclado()
	if err != nil {
		return
	}
	defer t.cerrar()
	for {
		if k, _ := t.leer(0); k == intro || k == salir || k == espacio {
			fmt.Print("\r\n")
			return
		}
	}
}

// resumenEquipos pinta un cuadrado por núcleo, como el panel.
func resumenEquipos(e *daemon.Estado) string {
	var b strings.Builder
	n, libres, ancho := len(e.EnCurso), 0, 0
	for _, m := range e.Maquinas {
		if m.Estado == daemon.EnLinea {
			libres += m.Presupuesto - m.EnUso
		}
		ancho = max(ancho, len([]rune(m.Nombre)))
	}
	que := "Nada en marcha. "
	if n > 0 {
		que = texto.Plural(n, "trabajo", "trabajos") + " en marcha. "
	}
	quedan := "Quedan "
	if libres == 1 {
		quedan = "Queda "
	}
	b.WriteString(color(negrita, que) + color(tenue, quedan+texto.Plural(libres, "núcleo libre", "núcleos libres")+".") + "\n")
	if e.Pausada {
		b.WriteString(color(ambar, "La cola está en pausa: no arranca nada nuevo.") + "\n")
	}
	if e.Config != "" {
		b.WriteString(color(ambar, "config.toml tiene un error y siguen los ajustes de antes: "+e.Config) + "\n")
	}
	b.WriteString("\n")
	for i, m := range e.Maquinas {
		nombre := fmt.Sprintf("%-*s  ", ancho, m.Nombre)
		if m.Estado == daemon.Caida || m.Estado == daemon.OtraVersion {
			b.WriteString(color(apagadoC, fmt.Sprintf("%-3d%s%s", i+1, nombre, textoEstado(m))) + "\n")
			continue
		}
		usados := min(m.EnUso, m.Presupuesto)
		b.WriteString(color(tenue, fmt.Sprintf("%-3d", i+1)) + nombre + strings.Repeat("■ ", usados) +
			color(apagadoC, strings.Repeat("□ ", max(0, m.Presupuesto-usados))))
		if t := textoEstado(m); t != "" {
			b.WriteString(color(tenue, t))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// textoEstado es lo que hay que saber de un equipo, si hay algo.
func textoEstado(m daemon.EstadoMaquina) string {
	switch m.Estado {
	case daemon.Caida:
		if m.Desde == 0 {
			return "sin conexión"
		}
		t := time.UnixMilli(m.Desde)
		if t.YearDay() != time.Now().YearDay() || time.Since(t) > 24*time.Hour {
			return "sin conexión desde el " + t.Format("2/1 a las 15:04")
		}
		return "sin conexión desde las " + t.Format("15:04")
	case daemon.OtraVersion:
		return "lleva otra versión de trun: repite `trun link` para actualizar el más viejo"
	case daemon.Frenada:
		return "CPU ocupada: espera"
	case daemon.SinUsar:
		return "no recibe trabajos"
	}
	return ""
}

// ordenar cambia de sitio los equipos con las flechas.
func ordenar() {
	e, err := foto()
	if err != nil {
		fallo(err)
		return
	}
	ms := e.Maquinas
	if len(ms) < 2 {
		fmt.Println("Solo está este equipo. Vincula otro y aquí eliges el orden.")
		return
	}
	t, err := abrirTeclado()
	if err != nil {
		return
	}
	defer t.cerrar()
	modos := []string{grupo.EnOrden, grupo.AlLibre}
	modo := 0
	if e.Modo == grupo.AlLibre {
		modo = 1
	}
	var l lienzo
	sel, cogido := 0, false
	for {
		var b strings.Builder
		b.WriteString("\n" + color(negrita, "¿Qué equipo se usa primero?") + "\n")
		for i, m := range ms {
			marca := "  "
			switch {
			case i == sel && cogido:
				marca = "↕ "
			case i == sel:
				marca = "› "
			}
			x := fmt.Sprintf("%s%d  %s", marca, i+1, m.Nombre)
			if i == sel {
				x = color(negrita, x)
			}
			b.WriteString(x + "\n")
		}
		b.WriteString("\n" + map[int]string{0: "En este orden: el primero que tenga sitio.", 1: "Al que esté más libre; el orden solo desempata."}[modo] + "\n")
		b.WriteString(color(tenue, "Espacio coge o suelta un equipo, m cambia el reparto, Intro guarda, Esc lo deja como estaba") + "\n")
		l.pintar(b.String())
		k, letra := t.leer(0)
		switch {
		case letra == 'm':
			modo = 1 - modo
		case k == espacio:
			cogido = !cogido
		case k == arriba && sel > 0, k == abajo && sel < len(ms)-1:
			d := 1
			if k == arriba {
				d = -1
			}
			if cogido {
				ms[sel], ms[sel+d] = ms[sel+d], ms[sel]
			}
			sel += d
		case k == salir:
			l.borrar()
			return
		case k == intro:
			var ks []string
			for _, m := range ms {
				ks = append(ks, m.Clave)
			}
			l.borrar()
			if err := cliente.Accion("orden", map[string]any{"equipos": ks, "modo": modos[modo]}, nil); err != nil {
				fallo(err)
			}
			return
		}
	}
}

// contestarAvisos enseña lo que espera a una persona y deja contestarlo (R-10, R-26).
func contestarAvisos() {
	e, err := foto()
	if err != nil {
		return
	}
	for _, a := range e.Avisos {
		fmt.Println(cliente.TextoAviso(a))
		cerrar := func() error { return cliente.Accion("cerrar_aviso", map[string]any{"id": a.ID}, nil) }
		var err error
		switch a.Tipo {
		case vincular.AvisoSolicitud:
			fmt.Println(color(tenue, permisos))
			si, ok := preguntar("¿Lo aceptas?", "s", "n")
			if !ok {
				return
			}
			err = cliente.Accion("responder", map[string]any{"id": a.ID, "si": si == "s"}, nil)
			if err == nil && si == "s" {
				fmt.Println(color(verde, "✓ ") + "Aceptado. Se vincula en un momento.")
			}
		case vincular.AvisoVinculado:
			r, ok := preguntar("Intro si has sido tú. Si no, escribe «no» y se deshace.", "", "no")
			if !ok {
				return
			}
			if r == "no" {
				if err = cliente.Accion("deshacer", map[string]any{"id": a.Union}, nil); err == nil {
					fmt.Println("Deshecho. Nadie podrá vincularse con este equipo hasta que lo hagas tú desde él.")
				}
			} else {
				err = cerrar()
			}
		default:
			if _, ok := preguntar("Intro para continuar.", ""); !ok {
				return
			}
			err = cerrar()
		}
		if err != nil {
			fallo(err)
		}
		fmt.Println()
	}
}

const permisos = "Los equipos vinculados pueden ejecutar trabajos y copiarse el código unos de otros."

// preguntar repite hasta tener una de las respuestas. ok es falso si se cancela.
func preguntar(que string, validas ...string) (string, bool) {
	for {
		fmt.Print(que)
		if len(validas) > 1 && validas[0] != "" {
			fmt.Print(" [" + strings.Join(validas, "/") + "]")
		}
		fmt.Print(" ")
		r, err := linea()
		if err != nil {
			fmt.Println()
			return "", false
		}
		r = strings.ToLower(strings.TrimSpace(r))
		if r == "sí" || r == "si" {
			r = "s"
		}
		for _, v := range validas {
			if r == v {
				return r, true
			}
		}
	}
}

// linea lee una línea del mismo lector que las teclas.
func linea() (string, error) {
	var b []byte
	for c := range lector() {
		if c == '\n' {
			return string(b), nil
		}
		b = append(b, c)
	}
	return "", errors.Join(io.EOF)
}
