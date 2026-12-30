package remote

import (
	"bytes"
	"io"
	"slices"
	"strings"
	"sync"
	"time"
)

// Paths changes on the fly the paths of the copy for those of whoever launches (R-16, CA-6).
// What could be the beginning of a path is held back for a moment, in case it arrives split.
type Paths struct {
	mu    sync.Mutex
	w     io.Writer
	from  [][]byte
	a     []byte
	rest  []byte
	clock *time.Timer
	waits time.Duration // how long it is held back
	err   error
}

const waits = 40 * time.Millisecond

// NewPaths translates each of the paths to the path a.
func NewPaths(w io.Writer, a string, from ...string) *Paths {
	r := &Paths{w: w, a: []byte(a), waits: waits}
	for _, d := range from {
		if d != "" && !slices.ContainsFunc(r.from, func(x []byte) bool { return string(x) == d }) {
			r.from = append(r.from, []byte(d))
		}
	}
	return r
}

func (r *Paths) Write(b []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return 0, r.err
	}
	if r.clock != nil {
		r.clock.Stop()
	}
	x := append(r.rest, b...)
	for _, d := range r.from {
		x = bytes.ReplaceAll(x, d, r.a)
	}
	n := 0
	for _, d := range r.from {
		n = max(n, overlaps(x, d))
	}
	r.write(x[:len(x)-n])
	r.rest = bytes.Clone(x[len(x)-n:])
	if n > 0 {
		r.clock = time.AfterFunc(r.waits, r.Drain)
	}
	return len(b), r.err
}

func (r *Paths) write(b []byte) {
	if len(b) > 0 && r.err == nil {
		_, r.err = r.w.Write(b)
	}
}

// Drain lets go of what is held back.
func (r *Paths) Drain() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.write(r.rest)
	r.rest = nil
}

// overlaps says how many bytes at the end of x are the beginning of d.
func overlaps(x, d []byte) int {
	for n := min(len(d)-1, len(x)); n > 0; n-- {
		if bytes.HasSuffix(x, d[:n]) {
			return n
		}
	}
	return 0
}

// Translate changes in a command the paths of one folder for those of another.
func Translate(ps []string, from, a string) []string { return translate(ps, from, a) }

// translate changes in the command the paths of the project for those of the copy.
func translate(ps []string, from, a string) []string {
	r := slices.Clone(ps)
	for i, p := range r {
		for j := 0; ; {
			k := strings.Index(p[j:], from)
			if k < 0 {
				break
			}
			k += j
			end := k + len(from)
			// /project2 is not /project
			if end == len(p) || !isNameChar(p[end]) {
				p = p[:k] + a + p[end:]
				j = k + len(a)
			} else {
				j = end
			}
		}
		r[i] = p
	}
	return r
}

func isNameChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c >= 0x80
}
