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
	dim   = "38;5;245"
	offC  = "38;5;240"
	bold  = "1"
	red   = "38;5;203"
	green = "38;5;78"
	amber = "38;5;214"
)

func color(c, s string) string {
	if os.Getenv("NO_COLOR") != "" || !process.IsTTY(os.Stdout) {
		return s
	}
	return "\x1b[" + c + "m" + s + "\x1b[0m"
}

// tecla que entiende la consola.
type keyCode int

const (
	relaunched keyCode = iota
	upKey
	downKey
	leftKey
	rightKey
	space
	intro
	leave
)

// teclado lee teclas sueltas. Se cierra al devolver el terminal a como estaba.
type keyboard struct {
	fd     int
	before *term.State
	ch     chan byte
}

func openKeyboard() (*keyboard, error) {
	t := &keyboard{fd: int(os.Stdin.Fd()), ch: reader()}
	var err error
	t.before, err = term.MakeRaw(t.fd)
	fmt.Print("\x1b[?25l")
	return t, err
}

func (t *keyboard) shut() {
	fmt.Print("\x1b[?25h")
	_ = term.Restore(t.fd, t.before)
}

var input chan byte

// lector: uno solo para todo el proceso, o el que quedara a medias se comería la
// siguiente tecla.
func reader() chan byte {
	if input == nil {
		input = make(chan byte, 64)
		go func() {
			b := make([]byte, 64)
			for {
				n, err := os.Stdin.Read(b)
				for _, c := range b[:n] {
					input <- c
				}
				if err != nil {
					close(input)
					return
				}
			}
		}()
	}
	return input
}

// leer espera una tecla, como mucho max (0 = sin límite; entonces devuelve otra).
func (t *keyboard) read(max time.Duration) (k keyCode, letter byte) {
	var deadline <-chan time.Time
	if max > 0 {
		deadline = time.After(max)
	}
	var c byte
	var ok bool
	select {
	case c, ok = <-t.ch:
	case <-deadline:
		return relaunched, 0
	}
	if !ok {
		return leave, 0
	}
	switch c {
	case 3, 4, 'q':
		return leave, c
	case '\r', '\n':
		return intro, 0
	case ' ':
		return space, 0
	case 'k':
		return upKey, c
	case 'j':
		return downKey, c
	case 27:
		var s []byte
		for len(s) < 2 {
			select {
			case x := <-t.ch:
				s = append(s, x)
			case <-time.After(50 * time.Millisecond):
				return leave, 0 // Esc suelto
			}
		}
		switch s[1] {
		case 'A':
			return upKey, 0
		case 'B':
			return downKey, 0
		case 'C':
			return rightKey, 0
		case 'D':
			return leftKey, 0
		}
		return relaunched, 0
	}
	return relaunched, c
}

// lienzo repinta un bloque de líneas en el mismo sitio.
type canvas struct{ n int }

func (l *canvas) paint(s string) {
	s = strings.TrimSuffix(s, "\n")
	if l.n > 0 {
		fmt.Printf("\x1b[%dA", l.n)
	}
	w := width()
	ls := strings.Split(s, "\n")
	for _, x := range ls {
		fmt.Print("\r\x1b[K" + cutVisible(x, w-1) + "\r\n")
	}
	fmt.Print("\x1b[J")
	l.n = len(ls)
}

func (l *canvas) erase() {
	if l.n > 0 {
		fmt.Printf("\x1b[%dA\r\x1b[J", l.n)
	}
	l.n = 0
}

// cortarVisible recorta sin contar los colores: una línea que da la vuelta estropearía
// el repintado.
func cutVisible(s string, max int) string {
	var b strings.Builder
	n, inside := 0, false
	for _, r := range s {
		switch {
		case inside:
			inside = r != 'm'
		case r == 27:
			inside = true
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
func shortMenu() int {
	if !client.Person() {
		fmt.Print(helpText)
		return client.ExitUsage
	}
	answerNotices()
	sel := 0
	for {
		options := []string{"Ver en vivo", "Vincular equipos", "Cambiar el orden", "Pausar", "Abrir el panel", "Salir"}
		t, err := openKeyboard()
		if err != nil {
			return failure(err)
		}
		var l canvas
		chosen := -1
		for chosen < 0 {
			e, err := snapshot()
			if err != nil {
				l.erase()
				t.shut()
				return failure(err)
			}
			if options[3] = "Pausar"; e.Paused {
				options[3] = "Reanudar"
			}
			var b strings.Builder
			b.WriteString("\n" + peersDigest(e) + "\n")
			for i, o := range options {
				if i == sel {
					b.WriteString(color(bold, "› "+o) + "\n")
				} else {
					b.WriteString(color(dim, "  "+o) + "\n")
				}
			}
			l.paint(b.String())
			switch k, _ := t.read(time.Second); k {
			case upKey:
				sel = (sel + len(options) - 1) % len(options)
			case downKey:
				sel = (sel + 1) % len(options)
			case intro, rightKey:
				chosen = sel
			case leave:
				chosen = 5
			}
		}
		if chosen != 3 {
			l.erase()
		}
		t.shut()
		switch chosen {
		case 0:
			top(nil, false)
		case 1:
			if n := linkPeers(nil, false); n == client.ExitUsage {
				return n
			}
			keyPause()
		case 2:
			sortBy()
		case 3:
			e, err := snapshot()
			if err == nil {
				t := "pause"
				if e.Paused {
					t = "resume"
				}
				_, err = client.Ask(daemon.Msg{T: t})
			}
			if err != nil {
				return failure(err)
			}
			l.erase()
		case 4:
			return openPanel(nil, false)
		default:
			return 0
		}
	}
}

func keyPause() {
	fmt.Print(color(dim, "\nPulsa Intro para volver"))
	t, err := openKeyboard()
	if err != nil {
		return
	}
	defer t.shut()
	for {
		if k, _ := t.read(0); k == intro || k == leave || k == space {
			fmt.Print("\r\n")
			return
		}
	}
}

// resumenEquipos pinta un cuadrado por núcleo, como el panel.
func peersDigest(e *daemon.State) string {
	var b strings.Builder
	n, free, width := len(e.Running), 0, 0
	for _, m := range e.Machines {
		if m.State == daemon.OnlineState {
			free += m.Budget - m.InUse
		}
		width = max(width, len([]rune(m.Name)))
	}
	what := "Nada en marcha. "
	if n > 0 {
		what = text.Plural(n, "trabajo", "trabajos") + " en marcha. "
	}
	remain := "Quedan "
	if free == 1 {
		remain = "Queda "
	}
	b.WriteString(color(bold, what) + color(dim, remain+text.Plural(free, "núcleo libre", "núcleos libres")+".") + "\n")
	if e.Paused {
		b.WriteString(color(amber, "La cola está en pausa: no arranca nada nuevo.") + "\n")
	}
	if e.Config != "" {
		b.WriteString(color(amber, "config.toml tiene un error y siguen los ajustes de antes: "+e.Config) + "\n")
	}
	b.WriteString("\n")
	for i, m := range e.Machines {
		name := fmt.Sprintf("%-*s  ", width, m.Name)
		if m.State == daemon.Down || m.State == daemon.OtherVersion {
			b.WriteString(color(offC, fmt.Sprintf("%-3d%s%s", i+1, name, stateText(m))) + "\n")
			continue
		}
		used := min(m.InUse, m.Budget)
		b.WriteString(color(dim, fmt.Sprintf("%-3d", i+1)) + name + strings.Repeat("■ ", used) +
			color(offC, strings.Repeat("□ ", max(0, m.Budget-used))))
		if t := stateText(m); t != "" {
			b.WriteString(color(dim, t))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// textoEstado es lo que hay que saber de un equipo, si hay algo.
func stateText(m daemon.MachineState) string {
	switch m.State {
	case daemon.Down:
		if m.Since == 0 {
			return "sin conexión"
		}
		t := time.UnixMilli(m.Since)
		if t.YearDay() != time.Now().YearDay() || time.Since(t) > 24*time.Hour {
			return "sin conexión desde el " + t.Format("2/1 a las 15:04")
		}
		return "sin conexión desde las " + t.Format("15:04")
	case daemon.OtherVersion:
		return "lleva otra versión de trun: repite `trun link` para actualizar el más viejo"
	case daemon.HeldBack:
		return "CPU ocupada: espera"
	case daemon.SwitchedOff:
		return "no recibe trabajos"
	}
	return ""
}

// ordenar cambia de sitio los equipos con las flechas.
func sortBy() {
	e, err := snapshot()
	if err != nil {
		failure(err)
		return
	}
	ms := e.Machines
	if len(ms) < 2 {
		fmt.Println("Solo está este equipo. Vincula otro y aquí eliges el orden.")
		return
	}
	t, err := openKeyboard()
	if err != nil {
		return
	}
	defer t.shut()
	modes := []string{group.InOrder, group.ToFreest}
	mode := 0
	if e.Mode == group.ToFreest {
		mode = 1
	}
	var l canvas
	sel, caught := 0, false
	for {
		var b strings.Builder
		b.WriteString("\n" + color(bold, "¿Qué equipo se usa primero?") + "\n")
		for i, m := range ms {
			mark := "  "
			switch {
			case i == sel && caught:
				mark = "↕ "
			case i == sel:
				mark = "› "
			}
			x := fmt.Sprintf("%s%d  %s", mark, i+1, m.Name)
			if i == sel {
				x = color(bold, x)
			}
			b.WriteString(x + "\n")
		}
		b.WriteString("\n" + map[int]string{0: "En este orden: el primero que tenga sitio.", 1: "Al que esté más libre; el orden solo desempata."}[mode] + "\n")
		b.WriteString(color(dim, "Espacio coge o suelta un equipo, m cambia el reparto, Intro guarda, Esc lo deja como estaba") + "\n")
		l.paint(b.String())
		k, letter := t.read(0)
		switch {
		case letter == 'm':
			mode = 1 - mode
		case k == space:
			caught = !caught
		case k == upKey && sel > 0, k == downKey && sel < len(ms)-1:
			d := 1
			if k == upKey {
				d = -1
			}
			if caught {
				ms[sel], ms[sel+d] = ms[sel+d], ms[sel]
			}
			sel += d
		case k == leave:
			l.erase()
			return
		case k == intro:
			var ks []string
			for _, m := range ms {
				ks = append(ks, m.Key)
			}
			l.erase()
			if err := client.Action("orden", map[string]any{"equipos": ks, "modo": modes[mode]}, nil); err != nil {
				failure(err)
			}
			return
		}
	}
}

// contestarAvisos enseña lo que espera a una persona y deja contestarlo (R-10, R-26).
func answerNotices() {
	e, err := snapshot()
	if err != nil {
		return
	}
	for _, a := range e.Notices {
		fmt.Println(client.NoticeText(a))
		shut := func() error { return client.Action("cerrar_aviso", map[string]any{"id": a.ID}, nil) }
		var err error
		switch a.Kind {
		case link.NoticeRequest:
			fmt.Println(color(dim, permissions))
			si, ok := query("¿Lo aceptas?", "s", "n")
			if !ok {
				return
			}
			err = client.Action("responder", map[string]any{"id": a.ID, "si": si == "s"}, nil)
			if err == nil && si == "s" {
				fmt.Println(color(green, "✓ ") + "Aceptado. Se vincula en un momento.")
			}
		case link.NoticeLinked:
			r, ok := query("Intro si has sido tú. Si no, escribe «no» y se deshace.", "", "no")
			if !ok {
				return
			}
			if r == "no" {
				if err = client.Action("deshacer", map[string]any{"id": a.Union}, nil); err == nil {
					fmt.Println("Deshecho. Nadie podrá vincularse con este equipo hasta que lo hagas tú desde él.")
				}
			} else {
				err = shut()
			}
		default:
			if _, ok := query("Intro para continuar.", ""); !ok {
				return
			}
			err = shut()
		}
		if err != nil {
			failure(err)
		}
		fmt.Println()
	}
}

const permissions = "Los equipos vinculados pueden ejecutar trabajos y copiarse el código unos de otros."

// preguntar repite hasta tener una de las respuestas. ok es falso si se cancela.
func query(what string, validOnes ...string) (string, bool) {
	for {
		fmt.Print(what)
		if len(validOnes) > 1 && validOnes[0] != "" {
			fmt.Print(" [" + strings.Join(validOnes, "/") + "]")
		}
		fmt.Print(" ")
		r, err := line()
		if err != nil {
			fmt.Println()
			return "", false
		}
		r = strings.ToLower(strings.TrimSpace(r))
		if r == "sí" || r == "si" {
			r = "s"
		}
		for _, v := range validOnes {
			if r == v {
				return r, true
			}
		}
	}
}

// linea lee una línea del mismo lector que las teclas.
func line() (string, error) {
	var b []byte
	for c := range reader() {
		if c == '\n' {
			return string(b), nil
		}
		b = append(b, c)
	}
	return "", errors.Join(io.EOF)
}
