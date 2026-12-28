package group

import (
	"maps"
	"slices"
	"strings"
)

// Colores que hay para los proyectos (0004, R-11).
const Colours = 8

const (
	NoColour = -1
	refresh  = int64(3600_000) // el último uso se reparte como mucho una vez por hora
)

// Colorear da el color de un proyecto que se está usando. Si no quedan libres, toma
// el del que lleve más tiempo sin usarse. Dice si el documento cambió.
func (d *Doc) Colour(yo, project string, now int64) (int, bool) {
	x, ok := d.Colours[project]
	if ok && x.V.C != NoColour {
		if now-x.V.Usage < refresh {
			return x.V.C, false
		}
		x.putInto(Color{x.V.C, now}, yo)
		d.Colours[project] = x
		return x.V.C, true
	}
	c := d.freeColour()
	if c == NoColour {
		old := ""
		for _, p := range slices.Sorted(maps.Keys(d.Colours)) {
			if v := d.Colours[p].V; v.C != NoColour && (old == "" || v.Usage < d.Colours[old].V.Usage) {
				old = p
			}
		}
		v := d.Colours[old]
		c = v.V.C
		v.putInto(Color{NoColour, v.V.Usage}, yo)
		d.Colours[old] = v
	}
	x.putInto(Color{c, now}, yo)
	d.Colours[project] = x
	return c, true
}

func (d *Doc) freeColour() int {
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
func (d *Doc) SplitColours(yo string) (changedCh bool) {
	return d.split(yo, nil)
}

// separar deja cada color a un proyecto: a uno de primero, si lo hay, y si no al
// primero por nombre. Los demás toman uno libre.
func (d *Doc) split(yo string, first map[string]bool) (changedCh bool) {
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
			v.putInto(Color{d.freeColour(), v.V.Usage}, yo)
			d.Colours[p] = v
			changedCh = true
		}
		if v.V.C != NoColour {
			used[v.V.C] = true
		}
	}
	return changedCh
}

func joinColours(d, leads, enters *Doc, de string) {
	hisOnes := map[string]bool{}
	for p, v := range leads.Colours {
		if v.V.C == NoColour {
			continue
		}
		hisOnes[p] = true
		x := d.Colours[p]
		remainAs(&x, v, enters.Colours[p], de)
		d.Colours[p] = x
	}
	d.split(de, hisOnes)
}
