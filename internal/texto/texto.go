// Package texto da formato a lo que lee una persona (8.1) y oculta secretos
// antes de guardar nada en disco (RNF-14).
package texto

import (
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Duracion escribe 850 ms, 3,2 s, 1 m 42 s o 2 h 05 m.
func Duracion(d time.Duration) string {
	switch {
	case d < time.Second:
		return fmt.Sprintf("%d ms", d.Milliseconds())
	case d < 10*time.Second:
		return Decimal(d.Seconds()) + " s"
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d m %02d s", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%d h %02d m", int(d.Hours()), int(d.Minutes())%60)
}

func Decimal(f float64) string { return strings.Replace(fmt.Sprintf("%.1f", f), ".", ",", 1) }

func Plural(n int, uno, varios string) string {
	if n == 1 {
		return "1 " + uno
	}
	return fmt.Sprintf("%d %s", n, varios)
}

const oculto = "***"

var (
	nombreSecreto = regexp.MustCompile(`TOKEN|SECRET|KEY|PASSWORD`)
	asignacion    = regexp.MustCompile(`([A-Za-z0-9_]*(?:TOKEN|SECRET|KEY|PASSWORD)[A-Za-z0-9_]*)=("[^"]*"|'[^']*'|\S+)`)
)

// Censor sustituye los secretos del entorno por ***, por nombre y por valor.
type Censor struct {
	mu      sync.RWMutex
	pares   []string
	valores *strings.Replacer
}

func NuevoCensor(entorno []string) *Censor {
	c := &Censor{}
	c.Sumar(Secretos(entorno))
	return c
}

// Secretos son los valores de un entorno que no se pueden guardar.
func Secretos(entorno []string) (r []string) {
	for _, e := range entorno {
		n, v, _ := strings.Cut(e, "=")
		if len(v) >= 8 && nombreSecreto.MatchString(n) && !slices.Contains(r, v) {
			r = append(r, v)
		}
	}
	return r
}

// Sumar añade secretos que no están en este entorno: los del equipo que ejecuta.
func (c *Censor) Sumar(valores []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, v := range valores {
		c.pares = append(c.pares, v, oculto)
	}
	c.valores = strings.NewReplacer(c.pares...)
}

func (c *Censor) Limpiar(s string) string {
	c.mu.RLock()
	s = c.valores.Replace(s)
	c.mu.RUnlock()
	if nombreSecreto.MatchString(s) {
		s = asignacion.ReplaceAllString(s, "$1="+oculto)
	}
	return s
}

// Registro escribe línea a línea para que un secreto no se cuele partido entre
// dos lecturas.
type Registro struct {
	W       io.Writer
	C       *Censor
	resto   []byte
	escrito int64
}

const (
	maxLinea    = 64 << 10
	maxRegistro = 200 << 20 // un comando desbocado no debe llenar el disco
)

func (r *Registro) Write(b []byte) (int, error) {
	r.resto = append(r.resto, b...)
	i := strings.LastIndexByte(string(r.resto), '\n') + 1
	if i == 0 && len(r.resto) > maxLinea {
		i = len(r.resto)
	}
	if i > 0 {
		r.volcar(r.resto[:i])
		r.resto = append(r.resto[:0], r.resto[i:]...)
	}
	return len(b), nil
}

func (r *Registro) volcar(b []byte) {
	if r.escrito > maxRegistro {
		return
	}
	n, _ := io.WriteString(r.W, r.C.Limpiar(string(b)))
	if r.escrito += int64(n); r.escrito > maxRegistro {
		io.WriteString(r.W, "\n[trun] registro cortado: demasiada salida\n")
	}
}

func (r *Registro) Cerrar() {
	r.volcar(r.resto)
	r.resto = nil
}
