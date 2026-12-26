// Package version dice qué trun es este y cuál de dos es más nuevo (0002, R-13).
package version

import (
	"strconv"
	"strings"
)

// Los pone la compilación (Makefile).
var (
	Numero = "0.2.0"
	Fecha  = "0" // segundos desde 1970 del commit, o de la compilación si hay cambios sin commitear
)

// Completa es lo que se dicen los equipos: si no coincide, no se mandan trabajos.
func Completa() string { return Numero + "+" + Fecha }

// Corta es la que se enseña.
func Corta(v string) string { n, _, _ := strings.Cut(v, "+"); return n }

func partes(v string) (r [4]int64) {
	n, f, _ := strings.Cut(v, "+")
	for i, p := range strings.SplitN(n, ".", 3) {
		r[i], _ = strconv.ParseInt(p, 10, 64)
	}
	r[3], _ = strconv.ParseInt(f, 10, 64)
	return r
}

// Comparar da -1 si a es más vieja que b, 1 si es más nueva y 0 si son la misma.
func Comparar(a, b string) int {
	x, y := partes(a), partes(b)
	for i := range x {
		if x[i] < y[i] {
			return -1
		}
		if x[i] > y[i] {
			return 1
		}
	}
	return 0
}
