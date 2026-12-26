package grupo

import (
	"maps"
	"slices"
	"strings"
)

// Colores que hay para los proyectos (0004, R-11).
const Colores = 8

const (
	SinColor  = -1
	refrescar = int64(3600_000) // el último uso se reparte como mucho una vez por hora
)

// Colorear da el color de un proyecto que se está usando. Si no quedan libres, toma
// el del que lleve más tiempo sin usarse. Dice si el documento cambió.
func (d *Doc) Colorear(yo, proyecto string, ahora int64) (int, bool) {
	x, ok := d.Colores[proyecto]
	if ok && x.V.C != SinColor {
		if ahora-x.V.Uso < refrescar {
			return x.V.C, false
		}
		x.poner(Color{x.V.C, ahora}, yo)
		d.Colores[proyecto] = x
		return x.V.C, true
	}
	c := d.colorLibre()
	if c == SinColor {
		viejo := ""
		for _, p := range slices.Sorted(maps.Keys(d.Colores)) {
			if v := d.Colores[p].V; v.C != SinColor && (viejo == "" || v.Uso < d.Colores[viejo].V.Uso) {
				viejo = p
			}
		}
		v := d.Colores[viejo]
		c = v.V.C
		v.poner(Color{SinColor, v.V.Uso}, yo)
		d.Colores[viejo] = v
	}
	x.poner(Color{c, ahora}, yo)
	d.Colores[proyecto] = x
	return c, true
}

func (d *Doc) colorLibre() int {
	usados := map[int]bool{}
	for _, v := range d.Colores {
		usados[v.V.C] = true
	}
	for c := range Colores {
		if !usados[c] {
			return c
		}
	}
	return SinColor
}

// SepararColores deshace los repetidos que salen de repartirlos en dos equipos sin
// conexión entre ellos. Todos los equipos llegan al mismo resultado.
func (d *Doc) SepararColores(yo string) (cambio bool) {
	return d.separar(yo, nil)
}

// separar deja cada color a un proyecto: a uno de primero, si lo hay, y si no al
// primero por nombre. Los demás toman uno libre.
func (d *Doc) separar(yo string, primero map[string]bool) (cambio bool) {
	ps := slices.Collect(maps.Keys(d.Colores))
	slices.SortFunc(ps, func(a, b string) int {
		if primero[a] != primero[b] {
			if primero[a] {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	usados := map[int]bool{}
	for _, p := range ps {
		v := d.Colores[p]
		if v.V.C == SinColor {
			continue
		}
		if usados[v.V.C] {
			v.poner(Color{d.colorLibre(), v.V.Uso}, yo)
			d.Colores[p] = v
			cambio = true
		}
		if v.V.C != SinColor {
			usados[v.V.C] = true
		}
	}
	return cambio
}

func unirColores(d, manda, entra *Doc, de string) {
	suyos := map[string]bool{}
	for p, v := range manda.Colores {
		if v.V.C == SinColor {
			continue
		}
		suyos[p] = true
		x := d.Colores[p]
		quedar(&x, v, entra.Colores[p], de)
		d.Colores[p] = x
	}
	d.separar(de, suyos)
}
