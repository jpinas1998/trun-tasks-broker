package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"trun/internal/config"
	"trun/internal/remote"
	"trun/internal/store"
	"trun/internal/text"
)

// This file counts what is installed for the other machines when several copies share it (0008, R-15
// to R-17 and R-22). What is deleted is an environment with all its clones: deleting the clone of a
// single copy would free almost nothing.

// clone is what a recipe installed in a copy, whether or not it is shared.
type clone struct {
	folder string // the copy
	used   time.Time
	remote.Part
}

// environment is what is deleted at once: an installation with all its clones, or that of a copy that
// does not share.
type environment struct {
	id     string
	kept   *store.Env // the one in the store; nil if it is no longer there, or never was
	clones []clone
	used   time.Time
	bytes  int64 // what it takes up, counting what it has in common with others
	common []store.Package
}

// environments puts together what there is in the copies and in the store.
func environments(all []withDeps, kept []store.Env) (r []*environment) {
	of := map[string]*environment{}
	add := func(id string) *environment {
		if of[id] == nil {
			of[id] = &environment{id: id}
			r = append(r, of[id])
		}
		return of[id]
	}
	for i := range kept {
		e := add(kept[i].ID)
		e.kept, e.used, e.bytes, e.common = &kept[i], kept[i].Used, kept[i].Bytes, kept[i].Packages
	}
	for _, x := range all {
		for _, p := range x.parts {
			id := p.Store
			if id == "" {
				id = x.folder + "\x00" + p.Name
			}
			e := add(id)
			e.clones = append(e.clones, clone{x.folder, x.used, p})
			if x.used.After(e.used) {
				e.used = x.used
			}
			if p.Store == "" {
				e.bytes, e.common = p.Bytes, p.Packages
				continue
			}
			e.bytes += p.Own
			if e.kept == nil && e.common == nil { // it was replaced: its clones still have it (R-13)
				e.bytes, e.common = e.bytes+p.Base, p.Packages
			}
		}
	}
	return r
}

// takenUp is what all that takes up on the disk: what several have in common, once.
type takenUp struct {
	total int64
	times map[string]int // how many of them have each package
}

func takesUp(es []*environment) takenUp {
	t := takenUp{times: map[string]int{}}
	for _, e := range es {
		t.total += e.bytes
		for _, p := range e.common {
			if t.times[p.Same]++; p.Same != "" && t.times[p.Same] > 1 {
				t.total -= p.Bytes
			}
		}
	}
	return t
}

// frees is what deleting one of them would free: what no other has.
func (t takenUp) frees(e *environment) int64 {
	n, mine := e.bytes, map[string]int{}
	for _, p := range e.common {
		mine[p.Same]++
	}
	for _, p := range e.common {
		if p.Same != "" && t.times[p.Same] > mine[p.Same] {
			n -= p.Bytes
		}
	}
	return max(0, n)
}

func (t *takenUp) without(e *environment) {
	t.total -= t.frees(e)
	for _, p := range e.common {
		t.times[p.Same]--
	}
}

// surplusOne is something of what is installed that can be deleted: a whole environment, or a clone
// of one that somebody uses.
type surplusOne struct {
	*environment
	whole bool
	bytes int64 // what it frees
}

// tooMany are the ones unused for longest, until the rest fits in the maximum and the disk has what
// it lacks (R-16). The ones that are not free stay, and count; of those, only what was written in the
// clones that nobody uses can go.
func tooMany(es []*environment, max, short int64, free func(folder string, used time.Time) bool) (r []surplusOne) {
	t := takesUp(es)
	var could []surplusOne
	for _, e := range es {
		idle := slices.DeleteFunc(slices.Clone(e.clones), func(c clone) bool { return !free(c.folder, c.used) })
		if len(idle) == len(e.clones) && (e.kept == nil || free("", e.kept.Used)) {
			could = append(could, surplusOne{environment: e, whole: true})
			continue
		}
		for _, c := range idle {
			if c.Store != "" && c.Own > 0 {
				could = append(could, surplusOne{&environment{id: e.id, clones: []clone{c}, used: c.used}, false, c.Own})
			}
		}
	}
	slices.SortStableFunc(could, func(a, b surplusOne) int { return a.used.Compare(b.used) })
	for _, x := range could {
		if t.total <= max && short <= 0 {
			break
		}
		if x.whole {
			if x.bytes = t.frees(x.environment); x.bytes == 0 {
				continue
			}
			t.without(x.environment)
		} else {
			t.total -= x.bytes
		}
		r, short = append(r, x), short-x.bytes
	}
	return r
}

// name of an environment, for a person: the one that is shared is of its project.
func (e *environment) name() string {
	switch {
	case e.kept != nil:
		return named(e.kept.Project, e.kept.Language, e.kept.Dir)
	case len(e.clones) == 0:
		return ""
	}
	return nameOf(e.clones[0].folder)
}

func named(project, language, dir string) string {
	n := project
	if l := map[string]string{"python": "Python", "node": "Node", "dart": "Dart"}[language]; l != "" {
		n += ", " + l
	}
	if d := path.Clean(dir); d != "." && dir != "" {
		n += " in " + d
	}
	return n
}

func (x surplusOne) rubbish(asks bool) Rubbish {
	r := Rubbish{Kind: Dependencies, Name: x.name(), Bytes: x.bytes, Used: x.used, Asks: asks, Copies: len(x.clones), environment: x.environment}
	if r.Shared = x.kept != nil; r.Shared {
		r.UpTo = x.kept.Cached
	}
	if len(x.clones) > 0 {
		r.folder = x.clones[0].folder
	}
	return r
}

// takeOut takes an environment out of the way, with its clones. It leaves it as it is if somebody has
// used it since it was looked at, or is installing it, storing it or cloning it (R-16). With d.mu
// held, and without it no job begins.
func (d *Daemon) takeOut(e *environment) (to []string, ok bool, err error) {
	for _, c := range e.clones {
		if st, err := os.Stat(c.folder); err != nil || !st.ModTime().Equal(c.used) || d.inUse(c.folder) {
			return nil, false, nil
		}
	}
	if e.kept != nil {
		l := store.Take(e.kept.Key)
		if l == nil {
			return nil, false, nil
		}
		defer l.Release()
		if now, there := store.Get(e.kept.Key); !there || now.ID != e.kept.ID || !now.Used.Equal(e.kept.Used) {
			return nil, false, nil
		}
		x, err := store.TakeOut(e.kept.Key)
		if err != nil {
			return nil, false, err
		}
		to = append(to, x)
		d.kept = slices.DeleteFunc(d.kept, func(k store.Env) bool { return k.ID == e.kept.ID })
	}
	for _, c := range e.clones {
		x, err := remote.TakeOutPart(target(c.folder), c.Part)
		_ = os.Chtimes(c.folder, c.used, c.used) // nobody has used it
		to = append(to, x...)
		if err != nil {
			return to, true, err
		}
		for i, y := range d.withDeps {
			if y.folder == c.folder {
				y.parts = slices.DeleteFunc(slices.Clone(y.parts), func(p remote.Part) bool { return p.Name == c.Name })
				d.withDeps[i] = y
			}
		}
	}
	d.withDeps = slices.DeleteFunc(d.withDeps, func(y withDeps) bool { return len(y.parts) == 0 })
	return to, true, nil
}

// freesWhole is what deleting a whole copy frees, besides its code: what it shares stays with the
// others. Call it with d.mu held.
func (d *Daemon) freesWhole(folder string) (raw, frees int64) {
	es := environments(d.withDeps, d.kept)
	t := takesUp(es)
	for _, e := range es {
		for _, c := range e.clones {
			if c.folder != folder {
				continue
			}
			raw += c.Bytes
			if e.kept == nil && len(e.clones) == 1 {
				frees += t.frees(e)
			} else {
				frees += c.Own
			}
		}
	}
	return raw, frees
}

// Shared is what is known on a machine of what a recipe installed in a copy (R-19).
type Shared struct {
	Copies int    `json:"copies,omitempty"` // that share it, that one included
	Why    string `json:"why,omitempty"`    // it is not shared
	Line   string `json:"line,omitempty"`   // what changes it, in [dependencies]
	Cannot bool   `json:"cannot,omitempty"` // it is the machine that cannot
}

// sharedIn says it of the copy that another machine calls that way, by the name of each recipe.
func (d *Daemon) sharedIn(copy string) map[string]Shared {
	r := map[string]Shared{}
	if copy == "" {
		return r
	}
	times := map[string]int{}
	for _, c := range copiesHere() {
		for _, p := range remote.PartsOf(target(c)) {
			if p.Store != "" {
				times[p.Store]++
			}
		}
	}
	d.mu.Lock()
	cannot := d.cannotShare
	d.mu.Unlock()
	for _, p := range remote.PartsOf(target(copy)) {
		r[p.Name] = Shared{Copies: times[p.Store], Why: p.Why, Line: p.Line, Cannot: cannot}
	}
	return r
}

// SharedOn is that on another machine.
type SharedOn struct {
	Key     string            `json:"key"`
	Peer    string            `json:"peer"`
	Recipes map[string]Shared `json:"recipes"`
}

// sharedOn asks the other machines about the copy they have of a folder from here. One with an earlier
// version cannot say it.
func (d *Daemon) sharedOn(ctx context.Context, copy string) []SharedOn {
	d.mu.Lock()
	ms := slices.DeleteFunc(d.machines(), func(m MachineState) bool { return m.Self || m.State == Down })
	d.mu.Unlock()
	r := make([]SharedOn, len(ms))
	var all sync.WaitGroup
	for i, m := range ms {
		r[i].Key, r[i].Peer = m.Key, m.Name
		all.Go(func() {
			if b, _, err := d.query(ctx, m.Key, Query{What: "shared", Names: []string{copy}}); err == nil {
				_ = json.Unmarshal(b, &r[i].Recipes)
			}
		})
	}
	all.Wait()
	return slices.DeleteFunc(r, func(x SharedOn) bool { return len(x.Recipes) == 0 })
}

// EnvironmentUse is an environment as it is shown: once, with how many copies use it (R-19).
type EnvironmentUse struct {
	Name   string `json:"name"`
	Copies int    `json:"copies"`
	Shared bool   `json:"shared,omitempty"`
	Bytes  int64  `json:"bytes"` // what deleting it would free
	UpTo   bool   `json:"up_to,omitempty"`
}

const maxShown = 20

// shown are the ones that take up the most. With d.mu held.
func (d *Daemon) shown() (r []EnvironmentUse) {
	es := environments(d.withDeps, d.kept)
	t := takesUp(es)
	for _, e := range es {
		u := EnvironmentUse{Name: e.name(), Copies: len(e.clones), Shared: e.kept != nil, Bytes: t.frees(e)}
		u.UpTo = e.kept != nil && e.kept.Cached
		r = append(r, u)
	}
	slices.SortStableFunc(r, func(a, b EnvironmentUse) int { return int(min(1, max(-1, b.Bytes-a.Bytes))) })
	return r[:min(len(r), maxShown)]
}

// looksWhetherItShares: with a disk that cannot clone, each copy installs its own (R-14).
func (d *Daemon) looksWhetherItShares() {
	work := config.Path("work")
	cannot := os.MkdirAll(work, 0o700) != nil || !store.Works(work)
	d.mu.Lock()
	d.cannotShare = cannot
	d.mu.Unlock()
}

// inWords says how many copies have what is deleted.
func inWords(rs []Rubbish) string {
	n, none := 0, 0
	for _, x := range rs {
		switch {
		case x.Kind != Dependencies:
		case x.Shared && x.Copies == 0:
			none++
		default:
			n += max(1, x.Copies)
		}
	}
	var what []string
	if n > 0 {
		what = append(what, "the dependencies of "+text.Plural(n, "copy", "copies"))
	}
	if none > 0 {
		what = append(what, text.Plural(none, "environment", "environments")+" that no copy uses")
	}
	return strings.Join(what, ", ")
}
