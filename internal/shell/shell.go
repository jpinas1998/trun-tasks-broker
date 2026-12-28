// Package shell parte una línea de shell en los comandos simples que contiene.
// No ejecuta ni expande nada: solo necesita saber qué comandos se lanzarían y
// dónde empiezan, para el hook de agentes (RF-59) y las tareas (RF-33).
package shell

import "strings"

// Segmento es un comando simple dentro de una línea.
type Segment struct {
	StartedAt int      // posición en bytes de la primera palabra en la línea original
	Words     []string // palabras sin comillas; las redirecciones no se incluyen
}

type heredoc struct {
	end  string
	tabs bool
}

type lexer struct {
	src  string
	i    int
	segs []Segment
}

// Segmentos devuelve los comandos simples de la línea, incluidos los de
// subshells y sustituciones de comandos.
func Segments(src string) []Segment {
	a := &lexer{src: src}
	for a.i < len(a.src) {
		a.list(0)
	}
	return a.segs
}

// Dividir separa una línea sencilla en palabras. Devuelve false si contiene
// algo que necesite un shell de verdad (operadores, variables, globs…).
func Split(src string) ([]string, bool) {
	if strings.ContainsAny(src, "\n|&;<>()$`*?[]{}~#!") {
		return nil, false
	}
	s := Segments(src)
	if len(s) != 1 {
		return nil, false
	}
	return s[0].Words, true
}

// Citar escribe una palabra de forma segura para sh.
func Quote(p string) string {
	if p != "" && strings.IndexFunc(p, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_-./=:,@%+", r))
	}) < 0 {
		return p
	}
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}

// Unir escribe una lista de palabras como línea de shell.
func Join(args []string) string {
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = Quote(a)
	}
	return strings.Join(q, " ")
}

var reserved = map[string]bool{
	"if": true, "then": true, "else": true, "elif": true, "do": true,
	"while": true, "until": true, "!": true, "{": true,
}

// lista analiza hasta el terminador (')' o '`'; 0 = fin de texto).
func (a *lexer) list(end byte) {
	var (
		word      strings.Builder
		present   bool // hay una palabra en curso
		quoted    bool // la palabra en curso lleva comillas
		wordStart int
		seg       Segment
		skip      bool // la siguiente palabra es el destino de una redirección
		waitDoc   *heredoc
		docs      []heredoc
	)
	seg.StartedAt = -1
	open := func() {
		if !present {
			present, wordStart = true, a.i
		}
	}
	shut := func() {
		if !present {
			return
		}
		p := word.String()
		word.Reset()
		wasQuoted := quoted
		present, quoted = false, false
		if waitDoc != nil {
			waitDoc.end = p
			docs = append(docs, *waitDoc)
			waitDoc = nil
			return
		}
		if skip {
			skip = false
			return
		}
		if len(seg.Words) == 0 && !wasQuoted && reserved[p] {
			return
		}
		if len(seg.Words) == 0 {
			seg.StartedAt = wordStart
		}
		seg.Words = append(seg.Words, p)
	}
	cut := func() {
		shut()
		skip = false
		if len(seg.Words) > 0 {
			a.segs = append(a.segs, seg)
		}
		seg = Segment{StartedAt: -1}
	}

	for a.i < len(a.src) {
		c := a.src[a.i]
		if end != 0 && c == end {
			cut()
			a.i++
			return
		}
		switch {
		case c == '\\':
			if a.i+1 < len(a.src) && a.src[a.i+1] == '\n' {
				a.i += 2
				continue
			}
			open()
			if a.i+1 < len(a.src) {
				word.WriteByte(a.src[a.i+1])
			}
			a.i += 2
		case c == '\'':
			open()
			quoted = true
			f := strings.IndexByte(a.src[a.i+1:], '\'')
			if f < 0 {
				word.WriteString(a.src[a.i+1:])
				a.i = len(a.src)
				continue
			}
			word.WriteString(a.src[a.i+1 : a.i+1+f])
			a.i += f + 2
		case c == '"':
			open()
			quoted = true
			a.i++
			a.doubles(&word)
		case c == '$' || c == '`':
			open()
			a.expansion(&word)
		case c == '#' && !present:
			for a.i < len(a.src) && a.src[a.i] != '\n' {
				a.i++
			}
		case c == ' ' || c == '\t' || c == '\r':
			shut()
			a.i++
		case c == '\n':
			cut()
			a.i++
			for _, d := range docs {
				a.skipDoc(d)
			}
			docs = nil
		case c == ';':
			cut()
			a.i++
		case c == '|':
			cut()
			a.i++
			if a.i < len(a.src) && (a.src[a.i] == '|' || a.src[a.i] == '&') {
				a.i++
			}
		case c == '&':
			if a.i+1 < len(a.src) && a.src[a.i+1] == '>' { // &> y &>>
				shut()
				a.i += 2
				if a.i < len(a.src) && a.src[a.i] == '>' {
					a.i++
				}
				skip = true
				continue
			}
			cut()
			a.i++
			if a.i < len(a.src) && a.src[a.i] == '&' {
				a.i++
			}
		case c == '<' || c == '>':
			if present && !quoted && onlyDigits(word.String()) { // 2>…
				word.Reset()
				present = false
			}
			shut()
			if a.i+1 < len(a.src) && a.src[a.i+1] == '(' { // <(…) y >(…)
				a.i += 2
				a.list(')')
				continue
			}
			rest := a.src[a.i:]
			switch {
			case strings.HasPrefix(rest, "<<<"):
				a.i += 3
				skip = true
			case strings.HasPrefix(rest, "<<-"):
				a.i += 3
				waitDoc = &heredoc{tabs: true}
			case strings.HasPrefix(rest, "<<"):
				a.i += 2
				waitDoc = &heredoc{}
			default:
				a.i++
				if a.i < len(a.src) && strings.IndexByte("><&|", a.src[a.i]) >= 0 {
					a.i++
				}
				skip = true
			}
		case c == '(':
			if present && strings.HasSuffix(word.String(), "=") { // a=(…)
				n := len(a.segs)
				a.i++
				a.list(')')
				a.segs = a.segs[:n]
				continue
			}
			cut()
			a.i++
			a.list(')')
		case c == ')': // suelto: rama de un case
			cut()
			a.i++
		default:
			open()
			word.WriteByte(c)
			a.i++
		}
	}
	cut()
}

// dobles consume hasta la comilla doble de cierre.
func (a *lexer) doubles(w *strings.Builder) {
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
func (a *lexer) expansion(w *strings.Builder) {
	if a.src[a.i] == '`' {
		w.WriteString("$()")
		a.i++
		a.list('`')
		return
	}
	rest := a.src[a.i:]
	switch {
	case strings.HasPrefix(rest, "$(("):
		if f := strings.Index(rest, "))"); f >= 0 {
			w.WriteString(rest[:f+2])
			a.i += f + 2
			return
		}
		a.i = len(a.src)
	case strings.HasPrefix(rest, "$("):
		w.WriteString("$()")
		a.i += 2
		a.list(')')
	case strings.HasPrefix(rest, "${"):
		f := strings.IndexByte(rest, '}')
		if f < 0 {
			f = len(rest) - 1
		}
		w.WriteString(rest[:f+1])
		a.i += f + 1
	default:
		w.WriteByte('$')
		a.i++
	}
}

func (a *lexer) skipDoc(d heredoc) {
	for a.i < len(a.src) {
		line := a.src[a.i:]
		f := strings.IndexByte(line, '\n')
		if f >= 0 {
			line = line[:f]
			a.i += f + 1
		} else {
			a.i = len(a.src)
		}
		if d.tabs {
			line = strings.TrimLeft(line, "\t")
		}
		if line == d.end {
			return
		}
	}
}

func onlyDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}
