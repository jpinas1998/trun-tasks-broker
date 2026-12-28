package group

import (
	"maps"
	"slices"
	"strings"
)

// Colores que hay para los proyectos (0004, R-11).
const Colours = 8

const (
	NoColour  = -1
	refrescar = int64(3600_000) // el último uso se reparte como mucho una vez por hora
)

// Colorear da el color de un proyecto que se está usando. Si no quedan libres, toma
// el del que lleve más tiempo sin usarse. Dice si el documento cambió.
func (d *Doc) Colour(yo, project string, now int64) (int, bool) {
	x, ok := d.Colours[project]
	if ok && x.V.C != NoColour {
		if now-x.V.Usage < refrescar {
			return x.V.C, false
		}
		x.poner(Color{x.V.C, now}, yo)
		d.Colours[project] = x
		return x.V.C, true
	}
	c := d.colorLibre()
	if c == NoColour {
		viejo := ""
		for _, p := range slices.Sorted(maps.Keys(d.Colours)) {
			if v := d.Colours[p].V; v.C != NoColour && (viejo == "" || v.Usage < d.Colours[viejo].V.Usage) {
				viejo = p
			}
		}
		v := d.Colours[viejo]
		c = v.V.C
		v.poner(Color{NoColour, v.V.Usage}, yo)
		d.Colours[viejo] = v
	}
	x.poner(Color{c, now}, yo)
	d.Colours[project] = x
	return c, true
}

func (d *Doc) colorLibre() int {
	used := map[int]bool{}
	for _, v := range d.Colours {
		used[v.V.C] = true
	}
	for c := range Colours {
		if !used[c] {
			return c
		}
	}
	return NoColour
}

// SepararColores deshace los repetidos que salen de repartirlos en dos equipos sin
// conexión entre ellos. Todos los equipos llegan al mismo resultado.
func (d *Doc) SplitColours(yo string) (cambio bool) {
	return d.separar(yo, nil)
}

// separar deja cada color a un proyecto: a uno de primero, si lo hay, y si no al
// primero por nombre. Los demás toman uno libre.
func (d *Doc) separar(yo string, first map[string]bool) (cambio bool) {
	ps := slices.Collect(maps.Keys(d.Colours))
	slices.SortFunc(ps, func(a, b string) int {
		if first[a] != first[b] {
			if first[a] {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	used := map[int]bool{}
	for _, p := range ps {
		v := d.Colours[p]
		if v.V.C == NoColour {
			continue
		}
		if used[v.V.C] {
			v.poner(Color{d.colorLibre(), v.V.Usage}, yo)
			d.Colours[p] = v
			cambio = true
		}
		if v.V.C != NoColour {
			used[v.V.C] = true
		}
	}
	return cambio
}

func unirColores(d, manda, entra *Doc, de string) {
	suyos := map[string]bool{}
	for p, v := range manda.Colours {
		if v.V.C == NoColour {
			continue
		}
		suyos[p] = true
		x := d.Colours[p]
		quedar(&x, v, entra.Colours[p], de)
		d.Colours[p] = x
	}
	d.separar(de, suyos)
}
