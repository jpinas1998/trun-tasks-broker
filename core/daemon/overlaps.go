package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"time"

	"trun/core/config"
	"trun/core/plan"
)

// This file keeps, on the machine where they run, which jobs of a project ran at the same time,
// and what is learnt from it (0006, R-7 to R-10).

const (
	provenAfter  = 3                   // times in a row without clashing
	pairTTL      = 30 * 24 * time.Hour // what is known of a pair, and a sign that does not count
	firstApart   = 24 * time.Hour      // the first time a pair clashes; the second one, pairTTL
	keepOverlaps = 24 * time.Hour      // how long an overlap waits to know how the other one went
)

// Met is another job of the project that ran at the same time.
type Met struct {
	Origin string `json:"origin,omitempty"`
	ID     int    `json:"id"`
	Name   string `json:"name"` // to say which one it was
	Kind   string `json:"kind"`
	Types  bool   `json:"types,omitempty"` // it only checks types: it clashes with nobody
	Toml   string `json:"toml,omitempty"`
	Proven bool   `json:"proven,omitempty"`
	Fine   bool   `json:"fine,omitempty"` // the other one has already said that it went well

	Says    bool `json:"says,omitempty"`    // its project declares what it shares: what is learnt does not hold over it
	Unknown bool `json:"unknown,omitempty"` // trun does not know what it does
	Here    bool `json:"here,omitempty"`    // nor, therefore, what it changes in the folder they share (0016, R-5)
}

// Overlap is what a job had around it while it ran.
type Overlap struct {
	Project string    `json:"project"`
	Toml    string    `json:"toml,omitempty"`
	Kind    string    `json:"kind"`
	Command string    `json:"command"`         // its fingerprint
	Words   string    `json:"words,omitempty"` // the same, whatever its variables: what is learnt of its ports goes with it
	Unknown bool      `json:"unknown,omitempty"`
	With    []Met     `json:"with,omitempty"`
	Others  bool      `json:"others,omitempty"` // there was something of another project too
	Muted   []string  `json:"muted,omitempty"`  // signs that do not count for this command
	When    time.Time `json:"when"`

	Earlier *Overlap `json:"earlier,omitempty"` // of its run before this one, if it is being repeated alone
}

// Together is how a job that overlapped with others of its project ended.
type Together struct {
	Origin string   `json:"origin,omitempty"`
	ID     int      `json:"id"`
	How    string   `json:"how"`
	Sign   string   `json:"sign,omitempty"`
	Mute   []string `json:"mute,omitempty"`   // signs that also came out when alone
	Before bool     `json:"before,omitempty"` // it is about the run before the last one
}

// How it ended.
const (
	WentWell = "well"  // it passed
	Same     = "same"  // it fails, and it fails the same when alone
	Flaky    = "flaky" // it goes better alone, with no sign of a clash
	Clashed  = "clash" // it goes better alone, and there was a sign
)

// pair is what is known of two runners of a project that overlap on this machine.
type pair struct {
	plan.Pair
	Streak int       `json:"streak,omitempty"` // times in a row without clashing
	Last   time.Time `json:"last,omitzero"`
	Clash  time.Time `json:"clash,omitzero"` // the last one, with a sign
	Until  time.Time `json:"until,omitzero"` // they do not overlap until then
	Sign   string    `json:"sign,omitempty"`
}

func (p *pair) proven(now time.Time) bool {
	return p.Streak >= provenAfter && now.Sub(p.Last) < pairTTL
}

func (s *knowledge) pair(k plan.Pair) *pair {
	for _, p := range s.Pairs {
		if p.Pair == k {
			return p
		}
	}
	return nil
}

// ApartPair is a pair that does not overlap, as the machine tells it.
type ApartPair struct {
	plan.Pair
	Until time.Time `json:"until"`
	Sign  string    `json:"sign,omitempty"`
}

func (s *knowledge) keptApart(now time.Time) (r []ApartPair) {
	for _, p := range s.Pairs {
		if now.Before(p.Until) {
			r = append(r, ApartPair{p.Pair, p.Until, p.Sign})
		}
	}
	return r
}

func apartOnes(ps []ApartPair) (r []plan.Pair) {
	for _, p := range ps {
		r = append(r, p.Pair)
	}
	return r
}

// noteTogether adds to what is known of the pairs that a job made. If it went well,
// only the ones where the other one has already ended well count: the other one adds the rest. One
// run counts once for each pair, however many of the same runner it had around.
func (s *knowledge) noteTogether(o *Overlap, x Together, now time.Time) {
	seen := map[plan.Pair]bool{}
	for _, m := range o.With {
		k := o.pairWith(m)
		if m.Types || x.How == WentWell && !m.Fine || seen[k] {
			continue
		}
		seen[k] = true
		p := s.pair(k)
		if p == nil {
			p = &pair{Pair: k}
			s.Pairs = append(s.Pairs, p)
		}
		switch x.How {
		case WentWell, Same:
			if now.Sub(p.Last) >= pairTTL {
				p.Streak = 0
			}
			p.Streak++
		case Flaky:
			p.Streak = 0
		case Clashed:
			if p.Streak, p.Sign = 0, x.Sign; !o.KeptApart(m) {
				break
			}
			until := now.Add(firstApart)
			// If it was already running when the last one was noted, it is the same clash, told by
			// the other one.
			if !p.Clash.IsZero() && now.Sub(p.Clash) < pairTTL && o.When.After(p.Clash) {
				until = now.Add(pairTTL)
			}
			if p.Clash = now; until.After(p.Until) {
				p.Until = until
			}
		}
		p.Last = now
	}
	for _, g := range x.Mute {
		s.Muted[ofCommand(o.Project, o.Command)+"\n"+g] = now
	}
}

func (s *knowledge) muted(project, command string, now time.Time) (r []string) {
	head := ofCommand(project, command) + "\n"
	for k, when := range s.Muted {
		if len(k) > len(head) && k[:len(head)] == head && now.Sub(when) < pairTTL {
			r = append(r, k[len(head):])
		}
	}
	slices.Sort(r)
	return r
}

// forgetPairs drops what no longer holds.
func (s *knowledge) forgetPairs(now time.Time) {
	s.Pairs = slices.DeleteFunc(s.Pairs, func(p *pair) bool { return now.Sub(p.Last) >= pairTTL && now.After(p.Until) })
	for k, when := range s.Muted {
		if now.Sub(when) >= pairTTL {
			delete(s.Muted, k)
		}
	}
}

// KeptApart says whether a clash with another one keeps the two apart. With something trun does not
// know it does not: the pair would be of all the scripts of that program (0016, R-4).
func (o *Overlap) KeptApart(m Met) bool { return !m.Types && !o.Unknown && !m.Unknown }

func keyText(k plan.Key) string { return fmt.Sprintf("%s/%d", k.Origin, k.ID) }

func overlapsPath() string { return config.Path("overlaps.json") }

func readOverlaps() map[string]*Overlap {
	r := map[string]*Overlap{}
	if b, err := os.ReadFile(overlapsPath()); err == nil {
		_ = json.Unmarshal(b, &r)
	}
	return r
}

// getsIn notes with whom a job that gets in here is going to overlap. One that is taken back
// after a restart keeps what it had. With d.mu held.
func (d *Daemon) getsIn(t *plan.Job, takenBack bool) {
	now := time.Now()
	d.startsRun(t, takenBack)
	d.forgetOverlaps(now)
	k := keyText(plan.Key{Origin: t.Origin, ID: t.ID})
	o := d.overlaps[k]
	changed := false
	if o == nil || !takenBack {
		n := &Overlap{}
		if o != nil && len(o.With) > 0 {
			o.Earlier, n.Earlier, changed = nil, o, true
		}
		o, d.overlaps[k] = n, n
	}
	o.Project, o.Toml, o.Kind, o.Command, o.Words, o.Unknown = t.Project, t.Toml, t.Kind, t.Fingerprint, t.Command, t.Unknown
	if !takenBack || o.When.IsZero() { // the one taken back is still the same run, and what clashed in it, the same clash
		o.When = now
	}
	for _, x := range d.local.Running() {
		if x.ID == t.ID && x.Origin == t.Origin {
			continue
		}
		other := d.overlaps[keyText(plan.Key{Origin: x.Origin, ID: x.ID})]
		if other == nil {
			continue
		}
		if x.Project != t.Project {
			changed = changed || !o.Others || !other.Others
			o.Others, other.Others = true, true
			continue
		}
		changed = o.meets(x, t.Folder) || changed
		changed = other.meets(t, x.Folder) || changed
	}
	if changed {
		d.saveOverlaps()
	}
}

func (o *Overlap) pairWith(m Met) plan.Pair {
	return plan.PairOf(o.Project, o.Kind, o.Toml, m.Kind, m.Toml)
}

// meets notes down another one of its project, once. folder is the one of whoever meets it.
func (o *Overlap) meets(x *plan.Job, folder string) bool {
	if slices.ContainsFunc(o.With, func(m Met) bool { return m.Origin == x.Origin && m.ID == x.ID }) {
		return false
	}
	o.With = append(o.With, Met{Origin: x.Origin, ID: x.ID, Kind: x.Kind, Types: x.Types, Toml: x.Toml, Says: x.Says, Unknown: x.Unknown, Here: x.Unknown && x.Folder == folder})
	return true
}

func (d *Daemon) forgetOverlaps(now time.Time) {
	for k, o := range d.overlaps {
		if now.Sub(o.When) > keepOverlaps && !d.running(k) {
			delete(d.overlaps, k)
		}
	}
}

func (d *Daemon) saveOverlaps() {
	saved := map[string]*Overlap{}
	for k, o := range d.overlaps {
		if len(o.With) > 0 || o.Earlier != nil {
			saved[k] = o
		}
	}
	b, _ := json.Marshal(saved)
	if err := config.WriteAtomic(overlapsPath(), b, 0o600); err != nil {
		d.reg.Printf("what overlaps could not be saved: %v", err)
	}
}

func (d *Daemon) running(k string) bool {
	return slices.ContainsFunc(d.local.Running(), func(t *plan.Job) bool {
		return keyText(plan.Key{Origin: t.Origin, ID: t.ID}) == k
	})
}

// overlapOf says with whom a job of origin overlapped here, and what is known of each. origin
// is empty if it was launched here. With d.mu held.
func (d *Daemon) overlapOf(origin string, id int) *Overlap {
	o := d.overlaps[keyText(plan.Key{Origin: origin, ID: id})]
	if o == nil {
		return &Overlap{}
	}
	now := time.Now()
	r := *o
	r.With, r.Earlier = slices.Clone(o.With), nil
	for i := range r.With {
		m := &r.With[i]
		m.Name = fmt.Sprintf("#%d", m.ID)
		if m.ID < 0 {
			m.Name = fmt.Sprintf("the help for #%d", -m.ID)
		}
		if m.Origin != origin { // the numbers are of whoever launched it
			m.Name += " of " + d.whoLaunched(m.Origin)
		}
		m.Name += " (" + m.Kind + ")"
		p := d.knowledge.pair(o.pairWith(*m))
		m.Proven = m.Types || p != nil && p.proven(now)
	}
	r.Muted = d.knowledge.muted(o.Project, o.Command, now)
	if o.Words != "" {
		r.Muted = append(r.Muted, d.knowledge.muted(o.Project, o.Words, now)...)
	}
	return &r
}

func (d *Daemon) whoLaunched(key string) string {
	if key == "" {
		return d.local.Name
	}
	return d.name(key)
}

// together learns from how a job that overlapped here ended. With d.mu held.
func (d *Daemon) together(x Together) {
	me := plan.Key{Origin: x.Origin, ID: x.ID}
	o := d.overlaps[keyText(me)]
	if o != nil && x.Before {
		o = o.Earlier
	}
	if o == nil || len(o.With) == 0 {
		return
	}
	now := time.Now()
	d.knowledge.noteTogether(o, x, now)
	if x.How == WentWell {
		for _, m := range o.With { // the other one will count it when it ends
			if y := d.overlaps[keyText(plan.Key{Origin: m.Origin, ID: m.ID})]; y != nil {
				for i := range y.With {
					if y.With[i].Origin == me.Origin && y.With[i].ID == me.ID {
						y.With[i].Fine = true
					}
				}
			}
		}
	}
	if x.How == Clashed {
		d.reg.Printf("%s of %s clashed here with another job of its project (%s)", o.Kind, o.Project, x.Sign)
	}
	delete(d.overlaps, keyText(me))
	d.saveOverlaps()
	d.saveKnown()
	d.tellOthers()
}

// noGap says why it is not worth waiting to run alone on a machine, or in its folder: one of those
// that have to finish first usually needs too long. With d.mu held.
func (d *Daemon) noGap(t *plan.Job, m *plan.Machine, inFolder bool) string {
	for _, o := range m.Everything() {
		if o.Project != t.Project || inFolder && o.Folder != t.Folder || o.Origin == t.Origin && o.ID == t.ID || o.Usual == 0 {
			continue
		}
		if left := o.Usual - time.Since(o.Started); left > plan.AloneWait {
			return fmt.Sprintf("%s would need some %d min more", o.Name(), int(left.Minutes()+0.5))
		}
	}
	return ""
}
