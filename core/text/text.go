// Package text formats what a person reads (8.1) and hides secrets before anything is stored on
// disk (RNF-14).
package text

import (
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Duration writes 850 ms, 3.2 s, 1 m 42 s or 2 h 05 m.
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

func Decimal(f float64) string { return fmt.Sprintf("%.1f", f) }

// State says in words how a job is or how it ended. What is stored and what travels between
// machines keeps its own names.
func State(s string) string { return strings.ReplaceAll(s, "_", " ") }

func Plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// Thousands separates them: "15,569".
func Thousands(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// Bytes in the unit that suits a person: "340 MB", "9.2 GB".
func Bytes(n int64) string {
	switch gb := float64(n) / (1 << 30); {
	case gb >= 100:
		return fmt.Sprintf("%.0f GB", gb)
	case gb >= 1:
		return fmt.Sprintf("%.1f GB", gb)
	case n >= 1<<20:
		return fmt.Sprintf("%d MB", n>>20)
	}
	return fmt.Sprintf("%d KB", (n+1023)>>10)
}

const hidden = "***"

var (
	secretName = regexp.MustCompile(`TOKEN|SECRET|KEY|PASSWORD`)
	assignment = regexp.MustCompile(`([A-Za-z0-9_]*(?:TOKEN|SECRET|KEY|PASSWORD)[A-Za-z0-9_]*)=("[^"]*"|'[^']*'|\S+)`)
)

// Censor replaces the secrets of the environment with ***, by name and by value.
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

// The password of an address: https://me:secret@host/simple.
var inAddress = regexp.MustCompile(`://[^/\s:@]*:[^/\s@]+@`)

// Secrets are the values of an environment that cannot be stored.
func Secrets(environ []string) (r []string) {
	for _, e := range environ {
		n, v, _ := strings.Cut(e, "=")
		found := inAddress.FindAllString(v, -1)
		if len(v) >= 8 && secretName.MatchString(n) {
			found = append([]string{v}, found...)
		}
		for _, x := range found {
			if !slices.Contains(r, x) {
				r = append(r, x)
			}
		}
	}
	return r
}

// AddSecrets adds secrets that are not in this environment: those of the machine that runs the
// job.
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

// LogFile writes line by line so that a secret does not slip through split between two reads.
type LogFile struct {
	W       io.Writer
	C       *Censor
	rest    []byte
	written int64
}

const (
	maxLine     = 64 << 10
	maxRegistry = 200 << 20 // a runaway command must not fill the disk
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
		io.WriteString(r.W, "\n[trun] log cut off: too much output\n")
	}
}

func (r *LogFile) Shut() {
	r.dump(r.rest)
	r.rest = nil
}
