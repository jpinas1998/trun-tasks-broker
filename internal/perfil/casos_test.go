package perfil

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
	_, tabla, _ := strings.Cut(string(b), "## 1. ")
	tabla, _, _ = strings.Cut(tabla, "\n## ")
	d := casa1(t, map[string]string{"package.json": `{"scripts":{"test":"vitest run","dev":"vite"}}`, "tsconfig.json": "{}"})
	n := 0
	for l := range strings.Lines(tabla) {
		if !strings.HasPrefix(l, "| `") {
			continue
		}
		n++
		c := strings.Split(strings.Trim(strings.TrimSpace(l), "|"), "|")
		for i := range c {
			c[i] = strings.ReplaceAll(strings.TrimSpace(c[i]), "`", "")
		}
		tipo, donde, vuelve := decide(shell.Segmentos(c[0])[0].Palabras, d)
		reason, aqui := strings.CutPrefix(c[2], "aquí: ")
		switch {
		case tipo != c[1]:
			t.Errorf("%s es %s, y el mapa dice %s", c[0], tipo, c[1])
		case tipo == Interactivo && !aqui, tipo != Interactivo && aqui != (donde != ""), tipo != Interactivo && aqui && !strings.HasPrefix(donde, reason):
			t.Errorf("%s: %q, y el mapa dice %q", c[0], donde, c[2])
		case vuelve != c[3]:
			t.Errorf("de %s vuelve %s, y el mapa dice %s", c[0], vuelve, c[3])
		}
	}
	if n < 20 {
		t.Errorf("solo se han leído %d casos del mapa", n)
	}
}

// decide junta lo que mira el cliente antes de mandar un trabajo (internal/cliente/salir.go).
func decide(argv []string, dir string) (tipo, reason, vuelve string) {
	tipo = Clasificar(Reglas(config.PorDefecto(), nil), argv, dir).Name
	reason = NoSale(argv, nil, dir, dir)
	var fs []string
	if reason == "" && tipo != Test {
		sabe := false
		if fs, sabe, _ = Deja(argv, dir, dir); !sabe {
			reason = "trun no sabe qué ficheros deja"
		}
	}
	if fs = slices.Concat(fs, Informes(argv, dir, dir)); reason != "" || len(fs) == 0 {
		return tipo, reason, "ninguno"
	}
	return tipo, reason, strings.Join(fs, ", ")
}
