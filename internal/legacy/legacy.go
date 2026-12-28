// Package legacy understands the Spanish names earlier versions of trun used (RNF-18): in the
// messages between machines, in what is stored in ~/.trun and in the settings files. Everything
// is written with the new ones; the old ones are only read, or spoken to a machine that has not
// been updated yet.
package legacy

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
)

type dictionary struct {
	keys     map[string]string
	values   map[string]map[string]string
	prefixes map[string][2]string
	modern   bool // it translates towards the new names
}

func flip(m map[string]string) map[string]string {
	r := make(map[string]string, len(m))
	for a, b := range m {
		r[b] = a
	}
	return r
}

var (
	toModern = &dictionary{keys, values, prefixes, true}
	toOld    = func() *dictionary {
		d := &dictionary{keys: flip(keys), values: map[string]map[string]string{}, prefixes: map[string][2]string{}}
		for k, m := range values {
			d.values[k] = flip(m)
		}
		for k, p := range prefixes {
			d.prefixes[k] = [2]string{p[1], p[0]}
		}
		return d
	}()
)

// Modern says a JSON document with the new names. What cannot be understood comes back as it was.
func Modern(b []byte) []byte { return toModern.translate(b) }

// Old says a JSON document with the names of the earlier versions.
func Old(b []byte) []byte { return toOld.translate(b) }

func (x *dictionary) translate(b []byte) []byte {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var w bytes.Buffer
	w.Grow(len(b))
	if x.value(d, &w, "") != nil {
		return b
	}
	if _, err := d.Token(); err != io.EOF {
		return b
	}
	return w.Bytes()
}

func write(w *bytes.Buffer, s string) {
	b, _ := json.Marshal(s)
	w.Write(b)
}

// value copies a value. in is the new name of the key it is in.
func (x *dictionary) value(d *json.Decoder, w *bytes.Buffer, in string) error {
	t, err := d.Token()
	if err != nil {
		return err
	}
	switch t := t.(type) {
	case json.Delim:
		w.WriteByte(byte(t))
		for first := true; d.More(); first = false {
			if !first {
				w.WriteByte(',')
			}
			inside := in
			if t == '{' {
				k, err := d.Token()
				if err != nil {
					return err
				}
				inside = x.key(k.(string), in, w)
			}
			if err := x.value(d, w, inside); err != nil {
				return err
			}
		}
		end, err := d.Token()
		if err != nil {
			return err
		}
		w.WriteByte(byte(end.(json.Delim)))
	case string:
		write(w, x.word(t, in))
	case json.Number:
		w.WriteString(t.String())
	case bool:
		if t {
			w.WriteString("true")
		} else {
			w.WriteString("false")
		}
	case nil:
		w.WriteString("null")
	}
	return nil
}

// key writes the name of a key and says what its value is in. The data of the group are kept as
// {"v": value, "m": mark}: what is inside "v" belongs to the key of the datum.
func (x *dictionary) key(k, in string, w *bytes.Buffer) string {
	newer := k
	if n, ok := x.keys[k]; ok && !anyKeys[in] {
		newer = n
	}
	write(w, newer)
	w.WriteByte(':')
	if anyKeys[in] {
		return ""
	}
	if !x.modern {
		newer = k
	}
	if newer == "v" || newer == "datum" {
		return in
	}
	return newer
}

func (x *dictionary) word(s, in string) string {
	if n, ok := x.values[in][s]; ok {
		return n
	}
	if p, ok := x.prefixes[in]; ok {
		if rest, ok := strings.CutPrefix(s, p[0]); ok {
			return p[1] + rest
		}
	}
	return s
}

// Word is the new name of a value that is in key: for what is not stored as JSON.
func Word(key, s string) string { return toModern.word(s, key) }

// Words are the values that changed in a key, from old to new.
func Words(key string) map[string]string { return values[key] }
