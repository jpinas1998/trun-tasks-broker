package profile

import (
	"os"
	"slices"
	"strings"
	"testing"

	"trun/internal/config"
	"trun/internal/shell"
)

// El mapa que lee la gente dice lo mismo que decide trun (docs/casos.md, tabla 1).
func TestMapaDeCasos(t *testing.T) {
	b, err := os.ReadFile("../../docs/casos.md")
	if err != nil {
		t.Fatal(err)
	}
	_, table, _ := strings.Cut(string(b), "## 1. ")
	table, _, _ = strings.Cut(table, "\n## ")
	d := homeWith(t, map[string]string{"package.json": `{"scripts":{"test":"vitest run","dev":"vite"}}`, "tsconfig.json": "{}"})
	n := 0
	for l := range strings.Lines(table) {
		if !strings.HasPrefix(l, "| `") {
			continue
		}
		n++
		c := strings.Split(strings.Trim(strings.TrimSpace(l), "|"), "|")
		for i := range c {
			c[i] = strings.ReplaceAll(strings.TrimSpace(c[i]), "`", "")
		}
		kind, where, comesBack := decide(shell.Segments(c[0])[0].Words, d)
		reason, here := strings.CutPrefix(c[2], "aquí: ")
		switch {
		case kind != c[1]:
			t.Errorf("%s es %s, y el mapa dice %s", c[0], kind, c[1])
		case kind == Interactive && !here, kind != Interactive && here != (where != ""), kind != Interactive && here && !strings.HasPrefix(where, reason):
			t.Errorf("%s: %q, y el mapa dice %q", c[0], where, c[2])
		case comesBack != c[3]:
			t.Errorf("de %s vuelve %s, y el mapa dice %s", c[0], comesBack, c[3])
		}
	}
	if n < 20 {
		t.Errorf("solo se han leído %d casos del mapa", n)
	}
}

// decide junta lo que mira el cliente antes de mandar un trabajo (internal/cliente/salir.go).
func decide(argv []string, dir string) (kind, reason, comesBack string) {
	kind = Classify(Rules(config.Default(), nil), argv, dir).Name
	reason = StaysHere(argv, nil, dir, dir)
	var fs []string
	if reason == "" && kind != Test {
		knowledge := false
		if fs, knowledge, _ = Leaves(argv, dir, dir); !knowledge {
			reason = "trun no sabe qué ficheros deja"
		}
	}
	if fs = slices.Concat(fs, Reports(argv, dir, dir)); reason != "" || len(fs) == 0 {
		return kind, reason, "ninguno"
	}
	return kind, reason, strings.Join(fs, ", ")
}
