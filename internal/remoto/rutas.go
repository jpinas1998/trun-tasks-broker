package remoto

import (
	"bytes"
	"io"
	"slices"
	"strings"
	"sync"
	"time"
)

// Rutas cambia al vuelo las rutas de la copia por las de quien lanza (R-16, CA-6). Lo que
// podría ser el principio de una ruta se retiene un momento, por si llega partida.
type Rutas struct {
	mu    sync.Mutex
	w     io.Writer
	de    [][]byte
	a     []byte
	resto []byte
	reloj *time.Timer
	err   error
}

const espera = 40 * time.Millisecond

// NuevasRutas traduce cada una de las rutas de a la ruta a.
func NuevasRutas(w io.Writer, a string, de ...string) *Rutas {
	r := &Rutas{w: w, a: []byte(a)}
	for _, d := range de {
		if d != "" && !slices.ContainsFunc(r.de, func(x []byte) bool { return string(x) == d }) {
			r.de = append(r.de, []byte(d))
		}
	}
	return r
}

func (r *Rutas) Write(b []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return 0, r.err
	}
	if r.reloj != nil {
		r.reloj.Stop()
	}
	x := append(r.resto, b...)
	for _, d := range r.de {
		x = bytes.ReplaceAll(x, d, r.a)
	}
	n := 0
	for _, d := range r.de {
		n = max(n, solapa(x, d))
	}
	r.escribir(x[:len(x)-n])
	r.resto = bytes.Clone(x[len(x)-n:])
	if n > 0 {
		r.reloj = time.AfterFunc(espera, r.Vaciar)
	}
	return len(b), r.err
}

func (r *Rutas) escribir(b []byte) {
	if len(b) > 0 && r.err == nil {
		_, r.err = r.w.Write(b)
	}
}

// Vaciar suelta lo retenido.
func (r *Rutas) Vaciar() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.escribir(r.resto)
	r.resto = nil
}

// solapa dice cuántos bytes del final de x son el principio de d.
func solapa(x, d []byte) int {
	for n := min(len(d)-1, len(x)); n > 0; n-- {
		if bytes.HasSuffix(x, d[:n]) {
			return n
		}
	}
	return 0
}

// Traducir cambia en un comando las rutas de una carpeta por las de otra.
func Traducir(ps []string, de, a string) []string { return traducir(ps, de, a) }

// traducir cambia en el comando las rutas del proyecto por las de la copia.
func traducir(ps []string, de, a string) []string {
	r := slices.Clone(ps)
	for i, p := range r {
		for j := 0; ; {
			k := strings.Index(p[j:], de)
			if k < 0 {
				break
			}
			k += j
			fin := k + len(de)
			// /proyecto2 no es /proyecto
			if fin == len(p) || !esDeNombre(p[fin]) {
				p = p[:k] + a + p[fin:]
				j = k + len(a)
			} else {
				j = fin
			}
		}
		r[i] = p
	}
	return r
}

func esDeNombre(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c >= 0x80
}
