package group

import (
	"maps"
	"slices"
	"strings"
)

// Colours there are for the projects (0004, R-11).
const Colours = 8

const (
	NoColour = -1
	refresh  = int64(3600_000) // the last use is shared at most once an hour
)

// Colour gives the colour of a project that is being used. If none is free, it takes that of the
// one that has gone unused the longest. It says whether the document changed.
func (d *Doc) Colour(self, project string, now int64) (int, bool) {
	x, ok := d.Colours[project]
	if ok && x.V.C != NoColour {
		if now-x.V.Usage < refresh {
			return x.V.C, false
		}
		x.putInto(Color{x.V.C, now}, self)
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
		v.putInto(Color{NoColour, v.V.Usage}, self)
		d.Colours[old] = v
	}
	x.putInto(Color{c, now}, self)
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

// SplitColours undoes the repeated ones that come from handing them out on two machines with no
// connection between them. Every machine reaches the same result.
func (d *Doc) SplitColours(self string) (changedCh bool) {
	return d.split(self, nil)
}

// split leaves each colour to one project: to one of firstOnes, if there is any, and if not to
// the first by name. The rest take a free one.
func (d *Doc) split(self string, first map[string]bool) (changedCh bool) {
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
			v.putInto(Color{d.freeColour(), v.V.Usage}, self)
			d.Colours[p] = v
			changedCh = true
		}
		if v.V.C != NoColour {
			used[v.V.C] = true
		}
	}
	return changedCh
}

func joinColours(d, leads, enters *Doc, from string) {
	hisOnes := map[string]bool{}
	for p, v := range leads.Colours {
		if v.V.C == NoColour {
			continue
		}
		hisOnes[p] = true
		x := d.Colours[p]
		remainAs(&x, v, enters.Colours[p], from)
		d.Colours[p] = x
	}
	d.split(from, hisOnes)
}
