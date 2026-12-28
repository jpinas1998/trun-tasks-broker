// Package shell parte una línea de shell en los comandos simples que contiene.
// No ejecuta ni expande nada: solo necesita saber qué comandos se lanzarían y
// dónde empiezan, para el hook de agentes (RF-59) y las tareas (RF-33).
package shell

import "strings"

// Segmento es un comando simple dentro de una línea.
type Segmento struct {
	Inicio   int      // posición en bytes de la primera palabra en la línea original
	Palabras []string // palabras sin comillas; las redirecciones no se incluyen
}

type heredoc struct {
	end  string
	tabs bool
}

type analizador struct {
	src  string
	i    int
	segs []Segmento
}

// Segmentos devuelve los comandos simples de la línea, incluidos los de
// subshells y sustituciones de comandos.
func Segmentos(src string) []Segmento {
	a := &analizador{src: src}
	for a.i < len(a.src) {
		a.lista(0)
	}
	return a.segs
}

// Dividir separa una línea sencilla en palabras. Devuelve false si contiene
// algo que necesite un shell de verdad (operadores, variables, globs…).
func Dividir(src string) ([]string, bool) {
	if strings.ContainsAny(src, "\n|&;<>()$`*?[]{}~#!") {
		return nil, false
	}
	s := Segmentos(src)
	if len(s) != 1 {
		return nil, false
	}
	return s[0].Palabras, true
}

// Citar escribe una palabra de forma segura para sh.
func Citar(p string) string {
	if p != "" && strings.IndexFunc(p, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_-./=:,@%+", r))
	}) < 0 {
		return p
	}
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}

// Unir escribe una lista de palabras como línea de shell.
func Unir(args []string) string {
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = Citar(a)
	}
	return strings.Join(q, " ")
}

var reservadas = map[string]bool{
	"if": true, "then": true, "else": true, "elif": true, "do": true,
	"while": true, "until": true, "!": true, "{": true,
}

// lista analiza hasta el terminador (')' o '`'; 0 = fin de texto).
func (a *analizador) lista(end byte) {
	var (
		palabra   strings.Builder
		present   bool // hay una palabra en curso
		citada    bool // la palabra en curso lleva comillas
		iniPal    int
		seg       Segmento
		saltar    bool // la siguiente palabra es el destino de una redirección
		esperaDoc *heredoc
		docs      []heredoc
	)
	seg.Inicio = -1
	abrir := func() {
		if !present {
			present, iniPal = true, a.i
		}
	}
	cerrar := func() {
		if !present {
			return
		}
		p := palabra.String()
		palabra.Reset()
		eraCitada := citada
		present, citada = false, false
		if esperaDoc != nil {
			esperaDoc.end = p
			docs = append(docs, *esperaDoc)
			esperaDoc = nil
			return
		}
		if saltar {
			saltar = false
			return
		}
		if len(seg.Palabras) == 0 && !eraCitada && reservadas[p] {
			return
		}
		if len(seg.Palabras) == 0 {
			seg.Inicio = iniPal
		}
		seg.Palabras = append(seg.Palabras, p)
	}
	cortar := func() {
		cerrar()
		saltar = false
		if len(seg.Palabras) > 0 {
			a.segs = append(a.segs, seg)
		}
		seg = Segmento{Inicio: -1}
	}

	for a.i < len(a.src) {
		c := a.src[a.i]
		if end != 0 && c == end {
			cortar()
			a.i++
			return
		}
		switch {
		case c == '\\':
			if a.i+1 < len(a.src) && a.src[a.i+1] == '\n' {
				a.i += 2
				continue
			}
			abrir()
			if a.i+1 < len(a.src) {
				palabra.WriteByte(a.src[a.i+1])
			}
			a.i += 2
		case c == '\'':
			abrir()
			citada = true
			f := strings.IndexByte(a.src[a.i+1:], '\'')
			if f < 0 {
				palabra.WriteString(a.src[a.i+1:])
				a.i = len(a.src)
				continue
			}
			palabra.WriteString(a.src[a.i+1 : a.i+1+f])
			a.i += f + 2
		case c == '"':
			abrir()
			citada = true
			a.i++
			a.dobles(&palabra)
		case c == '$' || c == '`':
			abrir()
			a.expansion(&palabra)
		case c == '#' && !present:
			for a.i < len(a.src) && a.src[a.i] != '\n' {
				a.i++
			}
		case c == ' ' || c == '\t' || c == '\r':
			cerrar()
			a.i++
		case c == '\n':
			cortar()
			a.i++
			for _, d := range docs {
				a.saltarDoc(d)
			}
			docs = nil
		case c == ';':
			cortar()
			a.i++
		case c == '|':
			cortar()
			a.i++
			if a.i < len(a.src) && (a.src[a.i] == '|' || a.src[a.i] == '&') {
				a.i++
			}
		case c == '&':
			if a.i+1 < len(a.src) && a.src[a.i+1] == '>' { // &> y &>>
				cerrar()
				a.i += 2
				if a.i < len(a.src) && a.src[a.i] == '>' {
					a.i++
				}
				saltar = true
				continue
			}
			cortar()
			a.i++
			if a.i < len(a.src) && a.src[a.i] == '&' {
				a.i++
			}
		case c == '<' || c == '>':
			if present && !citada && soloDigitos(palabra.String()) { // 2>…
				palabra.Reset()
				present = false
			}
			cerrar()
			if a.i+1 < len(a.src) && a.src[a.i+1] == '(' { // <(…) y >(…)
				a.i += 2
				a.lista(')')
				continue
			}
			resto := a.src[a.i:]
			switch {
			case strings.HasPrefix(resto, "<<<"):
				a.i += 3
				saltar = true
			case strings.HasPrefix(resto, "<<-"):
				a.i += 3
				esperaDoc = &heredoc{tabs: true}
			case strings.HasPrefix(resto, "<<"):
				a.i += 2
				esperaDoc = &heredoc{}
			default:
				a.i++
				if a.i < len(a.src) && strings.IndexByte("><&|", a.src[a.i]) >= 0 {
					a.i++
				}
				saltar = true
			}
		case c == '(':
			if present && strings.HasSuffix(palabra.String(), "=") { // a=(…)
				n := len(a.segs)
				a.i++
				a.lista(')')
				a.segs = a.segs[:n]
				continue
			}
			cortar()
			a.i++
			a.lista(')')
		case c == ')': // suelto: rama de un case
			cortar()
			a.i++
		default:
			abrir()
			palabra.WriteByte(c)
			a.i++
		}
	}
	cortar()
}

// dobles consume hasta la comilla doble de cierre.
func (a *analizador) dobles(w *strings.Builder) {
	for a.i < len(a.src) {
		switch c := a.src[a.i]; c {
		case '"':
			a.i++
			return
		case '\\':
			if a.i+1 < len(a.src) {
				if strings.IndexByte("\"\\$`\n", a.src[a.i+1]) < 0 {
					w.WriteByte('\\')
				}
				w.WriteByte(a.src[a.i+1])
			}
			a.i += 2
		case '$', '`':
			a.expansion(w)
		default:
			w.WriteByte(c)
			a.i++
		}
	}
}

// expansion consume $x, ${x}, $((x)), $(cmd) o `cmd`. Los comandos de dentro se
// añaden como segmentos propios.
func (a *analizador) expansion(w *strings.Builder) {
	if a.src[a.i] == '`' {
		w.WriteString("$()")
		a.i++
		a.lista('`')
		return
	}
	resto := a.src[a.i:]
	switch {
	case strings.HasPrefix(resto, "$(("):
		if f := strings.Index(resto, "))"); f >= 0 {
			w.WriteString(resto[:f+2])
			a.i += f + 2
			return
		}
		a.i = len(a.src)
	case strings.HasPrefix(resto, "$("):
		w.WriteString("$()")
		a.i += 2
		a.lista(')')
	case strings.HasPrefix(resto, "${"):
		f := strings.IndexByte(resto, '}')
		if f < 0 {
			f = len(resto) - 1
		}
		w.WriteString(resto[:f+1])
		a.i += f + 1
	default:
		w.WriteByte('$')
		a.i++
	}
}

func (a *analizador) saltarDoc(d heredoc) {
	for a.i < len(a.src) {
		linea := a.src[a.i:]
		f := strings.IndexByte(linea, '\n')
		if f >= 0 {
			linea = linea[:f]
			a.i += f + 1
		} else {
			a.i = len(a.src)
		}
		if d.tabs {
			linea = strings.TrimLeft(linea, "\t")
		}
		if linea == d.end {
			return
		}
	}
}

func soloDigitos(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}
