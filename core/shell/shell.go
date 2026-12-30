// Package shell splits a shell line into the simple commands it contains. It neither runs nor
// expands anything: it only needs to know which commands would be launched and where they start,
// for the agents' hook (RF-59) and the tasks (RF-33).
package shell

import "strings"

// Segment is a simple command inside a line.
type Segment struct {
	StartedAt int      // position in bytes of the first word in the original line
	Words     []string // words without quotes; redirections are not included
	Files     []File   // the ones its redirections name, without those of /dev
}

// File is one that a redirection reads or writes.
type File struct {
	Name   string
	Writes bool
}

type heredoc struct {
	end  string
	tabs bool
}

type lexer struct {
	src   string
	i     int
	segs  []Segment
	loose []File // named before any command, as in `> x; a` or in `a $(<x)`: they go with the next one
}

// Segments returns the simple commands of the line, including those in subshells and command
// substitutions.
func Segments(src string) []Segment {
	a := &lexer{src: src}
	for a.i < len(a.src) {
		a.list(0)
	}
	return a.segs
}

// Split separates a plain line into words. It returns false if it contains something that needs
// a real shell (operators, variables, globs…).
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

// Quote writes a word safely for sh.
func Quote(p string) string {
	if p != "" && strings.IndexFunc(p, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_-./=:,@%+", r))
	}) < 0 {
		return p
	}
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}

// Join writes a list of words as a shell line.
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

// list parses up to the terminator (')' or '`'; 0 = end of text).
func (a *lexer) list(end byte) {
	var (
		word      strings.Builder
		present   bool // there is a word in progress
		quoted    bool // the word in progress has quotes
		wordStart int
		seg       Segment
		skip      bool // the next word is the target of a redirection
		target    *File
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
			if skip = false; target != nil && (!strings.HasPrefix(p, "/dev/") || strings.HasPrefix(p, "/dev/shm/")) {
				target.Name = p
				seg.Files = append(seg.Files, *target)
			}
			target = nil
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
		skip, target = false, nil
		if n := len(a.segs); len(seg.Words) > 0 {
			seg.Files, a.loose = append(a.loose, seg.Files...), nil
			a.segs = append(a.segs, seg)
		} else if n > 0 { // (…) > file
			a.segs[n-1].Files = append(a.segs[n-1].Files, seg.Files...)
		} else {
			a.loose = append(a.loose, seg.Files...)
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
			if a.i+1 < len(a.src) && a.src[a.i+1] == '>' { // &> and &>>
				shut()
				a.i += 2
				if a.i < len(a.src) && a.src[a.i] == '>' {
					a.i++
				}
				skip, target = true, &File{Writes: true}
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
			if a.i+1 < len(a.src) && a.src[a.i+1] == '(' { // <(…) and >(…)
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
				skip, target = true, &File{Writes: c == '>'}
				if a.i < len(a.src) && strings.IndexByte("><&|", a.src[a.i]) >= 0 {
					if a.src[a.i] == '&' && a.i+1 < len(a.src) && strings.IndexByte("0123456789-", a.src[a.i+1]) >= 0 { // 2>&1
						target = nil
					}
					a.i++
				}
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
		case c == ')': // on its own: a branch of a case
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

// doubles consumes up to the closing double quote.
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

// expansion consumes $x, ${x}, $((x)), $(cmd) or `cmd`. The commands inside are added as
// segments of their own.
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
