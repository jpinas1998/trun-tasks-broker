package legacy

import "strings"

// TOML says a settings file with the new names, without touching anything else: comments, spaces
// and lines stay as they were. What cannot be understood comes back as it was.
func TOML(text string) string {
	t := &rewriter{s: text}
	if !t.file() {
		return text
	}
	return t.out.String()
}

// TOMLKey is the new name of a key written with its section: admision.presupuesto.
func TOMLKey(key string) string {
	var path []string
	for _, p := range strings.Split(key, ".") {
		path = append(path, tomlName(path, p))
	}
	return strings.Join(path, ".")
}

// tomlName translates a piece of a key according to what is above it: the names of profiles and
// tasks belong to people.
func tomlName(above []string, k string) string {
	if len(above) == 1 && above[0] == "task" {
		return k
	}
	if len(above) == 1 && above[0] == "profile" {
		if n, ok := runner[k]; ok {
			return n
		}
		return k
	}
	if n, ok := tomlKeys[k]; ok {
		return n
	}
	return k
}

type rewriter struct {
	s   string
	i   int
	out strings.Builder
}

func (t *rewriter) more() bool { return t.i < len(t.s) }

func (t *rewriter) at(p string) bool { return strings.HasPrefix(t.s[t.i:], p) }

func (t *rewriter) copy(n int) {
	t.out.WriteString(t.s[t.i : t.i+n])
	t.i += n
}

func (t *rewriter) while(chars string) {
	n := t.i
	for n < len(t.s) && strings.IndexByte(chars, t.s[n]) >= 0 {
		n++
	}
	t.copy(n - t.i)
}

func (t *rewriter) line() {
	n := strings.IndexByte(t.s[t.i:], '\n')
	if n < 0 {
		n = len(t.s) - t.i
	}
	t.copy(n)
}

// blank skips spaces, lines and comments.
func (t *rewriter) blank() {
	for t.more() {
		t.while(" \t\r\n")
		if !t.more() || t.s[t.i] != '#' {
			return
		}
		t.line()
	}
}

func (t *rewriter) file() bool {
	var table []string
	for t.blank(); t.more(); t.blank() {
		if t.at("[") {
			t.while("[")
			var ok bool
			if table, ok = t.key(nil); !ok || !t.at("]") {
				return false
			}
			t.line()
			continue
		}
		if !t.pair(table) {
			return false
		}
	}
	return true
}

func (t *rewriter) pair(table []string) bool {
	path, ok := t.key(table)
	if !ok || !t.at("=") {
		return false
	}
	t.copy(1)
	t.while(" \t")
	return t.value(path)
}

// key reads a key, with its dots, and writes it translated. It returns the whole path.
func (t *rewriter) key(above []string) ([]string, bool) {
	path := append([]string{}, above...)
	for {
		t.while(" \t")
		if !t.more() {
			return nil, false
		}
		if c := t.s[t.i]; c == '"' || c == '\'' {
			n := strings.IndexByte(t.s[t.i+1:], c)
			if n < 0 {
				return nil, false
			}
			k := t.s[t.i+1 : t.i+1+n]
			t.i += n + 2
			path = append(path, tomlName(path, k))
			t.out.WriteString(string(c) + path[len(path)-1] + string(c))
		} else {
			n := t.i
			for n < len(t.s) && (t.s[n] == '_' || t.s[n] == '-' || t.s[n] >= '0' && t.s[n] <= '9' || t.s[n]|32 >= 'a' && t.s[n]|32 <= 'z') {
				n++
			}
			if n == t.i {
				return nil, false
			}
			path = append(path, tomlName(path, t.s[t.i:n]))
			t.i = n
			t.out.WriteString(path[len(path)-1])
		}
		t.while(" \t")
		if !t.at(".") {
			return path, true
		}
		t.copy(1)
	}
}

func (t *rewriter) value(path []string) bool {
	switch {
	case !t.more():
		return false
	case t.at(`"""`), t.at("'''"):
		n := strings.Index(t.s[t.i+3:], t.s[t.i:t.i+3])
		if n < 0 {
			return false
		}
		t.copy(n + 6)
	case t.at(`"`), t.at("'"):
		c, n := t.s[t.i], t.i+1
		for n < len(t.s) && t.s[n] != c && t.s[n] != '\n' {
			if t.s[n] == '\\' && c == '"' {
				n++
			}
			n++
		}
		if n >= len(t.s) || t.s[n] != c {
			return false
		}
		if w, ok := tomlValues[path[len(path)-1]][t.s[t.i+1:n]]; ok {
			t.out.WriteString(string(c) + w + string(c))
			t.i = n + 1
		} else {
			t.copy(n + 1 - t.i)
		}
	case t.at("["):
		t.copy(1)
		for t.blank(); t.more() && !t.at("]"); t.blank() {
			if !t.value(path) {
				return false
			}
			if t.blank(); t.at(",") {
				t.copy(1)
			}
		}
		if !t.more() {
			return false
		}
		t.copy(1)
	case t.at("{"):
		t.copy(1)
		for t.blank(); t.more() && !t.at("}"); t.blank() {
			if !t.pair(path) {
				return false
			}
			if t.blank(); t.at(",") {
				t.copy(1)
			}
		}
		if !t.more() {
			return false
		}
		t.copy(1)
	default:
		n := strings.IndexAny(t.s[t.i:], ",]}#\n")
		if n < 0 {
			n = len(t.s) - t.i
		}
		if n == 0 {
			return false
		}
		t.copy(n)
	}
	return true
}
