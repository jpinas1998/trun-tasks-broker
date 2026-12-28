// Package texto da formato a lo que lee una persona (8.1) y oculta secretos
// antes de guardar nada en disco (RNF-14).
package text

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
func Duration(d time.Duration) string {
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

func Plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

const hidden = "***"

var (
	secretName = regexp.MustCompile(`TOKEN|SECRET|KEY|PASSWORD`)
	assignment = regexp.MustCompile(`([A-Za-z0-9_]*(?:TOKEN|SECRET|KEY|PASSWORD)[A-Za-z0-9_]*)=("[^"]*"|'[^']*'|\S+)`)
)

// Censor sustituye los secretos del entorno por ***, por nombre y por valor.
type Censor struct {
	mu     sync.RWMutex
	pairs  []string
	values *strings.Replacer
}

func NewCensor(environ []string) *Censor {
	c := &Censor{}
	c.AddSecrets(Secrets(environ))
	return c
}

// Secretos son los valores de un entorno que no se pueden guardar.
func Secrets(environ []string) (r []string) {
	for _, e := range environ {
		n, v, _ := strings.Cut(e, "=")
		if len(v) >= 8 && secretName.MatchString(n) && !slices.Contains(r, v) {
			r = append(r, v)
		}
	}
	return r
}

// Sumar añade secretos que no están en este entorno: los del equipo que ejecuta.
func (c *Censor) AddSecrets(values []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, v := range values {
		c.pairs = append(c.pairs, v, hidden)
	}
	c.values = strings.NewReplacer(c.pairs...)
}

func (c *Censor) Redact(s string) string {
	c.mu.RLock()
	s = c.values.Replace(s)
	c.mu.RUnlock()
	if secretName.MatchString(s) {
		s = assignment.ReplaceAllString(s, "$1="+hidden)
	}
	return s
}

// Registro escribe línea a línea para que un secreto no se cuele partido entre
// dos lecturas.
type LogFile struct {
	W       io.Writer
	C       *Censor
	rest    []byte
	written int64
}

const (
	maxLine     = 64 << 10
	maxRegistry = 200 << 20 // un comando desbocado no debe llenar el disco
)

func (r *LogFile) Write(b []byte) (int, error) {
	r.rest = append(r.rest, b...)
	i := strings.LastIndexByte(string(r.rest), '\n') + 1
	if i == 0 && len(r.rest) > maxLine {
		i = len(r.rest)
	}
	if i > 0 {
		r.dump(r.rest[:i])
		r.rest = append(r.rest[:0], r.rest[i:]...)
	}
	return len(b), nil
}

func (r *LogFile) dump(b []byte) {
	if r.written > maxRegistry {
		return
	}
	n, _ := io.WriteString(r.W, r.C.Redact(string(b)))
	if r.written += int64(n); r.written > maxRegistry {
		io.WriteString(r.W, "\n[trun] registro cortado: demasiada salida\n")
	}
}

func (r *LogFile) Shut() {
	r.dump(r.rest)
	r.rest = nil
}
