package group

import (
	"maps"
	"slices"
	"strings"
)

// Factory says whether a setting is still as it comes from the factory: which values it comes, or
// came in earlier versions, with.
type Factory map[string][]string

// Previous is what is shown before the "yes" (R-9).
type Previous struct {
	Peers      []string          `json:"peers"`          // all of them, in the order they will be in
	Joining    []string          `json:"joining"`        // the ones whose settings change
	Away       []string          `json:"away,omitempty"` // the ones one side unlinked and the other still had: they do not join
	SettingsOf string            `json:"settings_from"`  // whose the ones that stay are
	keys       []string          // those of Peers
	Changes    map[string]string `json:"changes,omitempty"` // repeated name → the one it will have
}

// changed: someone touched the order, the mode or a setting.
func (d *Doc) changed(f Factory) bool {
	if d.Order.M.N > 0 && len(d.Order.V) > 0 || d.Mode.V != InOrder {
		return true
	}
	for k, v := range d.Settings {
		xs, ok := f[k]
		if !ok || v.V == xs[0] || v.M.Automatic() && slices.Contains(xs, v.V) {
			continue
		}
		return true
	}
	return false
}

// Candidate is a group about to be joined, seen from one of its machines.
type Candidate struct {
	Key string
	Doc *Doc
}

// Leads decides whose order and settings stay: those of the group that already exists; if there
// is none, those of the machine that has changed something; in doubt, those of the one that
// links, which goes first (D-13). It is decided for all the chosen ones at once: it does not
// depend on who accepts first.
func Leads(cs []Candidate, f Factory) string {
	for _, c := range cs {
		if len(c.Doc.Members(c.Key)) > 1 {
			return c.Key
		}
	}
	for _, c := range cs {
		if c.Doc.changed(f) {
			return c.Key
		}
	}
	return cs[0].Key
}

// Expected gives the order in which the machines were shown before the "yes".
func (p Previous) Expected() []string { return p.keys }

// Place puts in this order the machines nobody has ordered by hand: depending on who accepts
// first, they come in in another. The turn only goes up, so it is not lost when copies are
// merged.
func (d *Doc) Place(self string, order []string) {
	now := slices.DeleteFunc(keys(d.Members(self)), func(k string) bool { return !slices.Contains(order, k) })
	iWant := slices.DeleteFunc(slices.Clone(order), func(k string) bool { return !slices.Contains(now, k) })
	if slices.Equal(now, iWant) {
		return
	}
	turn := int64(0)
	for _, k := range iWant {
		turn = max(turn, d.Peers[k].TurnOf) + 1
		d.Peers[k].TurnOf = turn
	}
}

// Join merges the group it is linked from (ini) and the one that receives (rec) into one. who is
// the one Leads gives; if it is not from rec, ini's settings hold. It is a pure function: one
// side runs it and the other stores the result.
func Join(first, collected *Doc, startKey, receiveKey, id string, when int64, who string) (*Doc, Previous) {
	first, collected = first.Clone(), collected.Clone()
	// If one left and the other does not know yet, it comes in again as new.
	collected.Remove(whoStays(collected, receiveKey, startKey), Left, false)
	first.Remove(whoStays(first, startKey, receiveKey), Left, false)
	mStart, mReceive := first.Members(startKey), collected.Members(receiveKey)
	return join(first, collected, mStart, mReceive, startKey, receiveKey, id, when, collected.Member(receiveKey, who) != nil && first.Member(startKey, who) == nil)
}

func join(first, collected *Doc, mStart, mReceive []*Peer, startKey, receiveKey, id string, when int64, sendReceive bool) (*Doc, Previous) {
	leads, enters, mLeads, mJoins, kLeads := first, collected, mStart, mReceive, startKey
	if sendReceive {
		leads, enters, mLeads, mJoins, kLeads = collected, first, mReceive, mStart, receiveKey
	}
	orderLeading, orderJoining := keys(mLeads), keys(mJoins)
	side := keys(mReceive)
	namesLeading, namesJoining := leads.Names(orderLeading[0]), enters.Names(orderJoining[0])

	// A reinstalled machine has another key, but it is the same one in Tailscale: it replaces
	// the previous one with its name and its place (R-15). The one that speaks now is the good
	// one.
	replaces := map[string]string{} // old → new
	oldOnes := func(alive string, d *Doc, ownFiles []string, others *Doc) {
		n := d.Peers[alive].Card.V.PeerNode
		for _, k := range ownFiles {
			if e := others.Peers[k]; n != "" && k != alive && k != startKey && k != receiveKey && e.Card.V.PeerNode == n {
				replaces[k] = alive
			}
		}
	}
	oldOnes(startKey, first, keys(mReceive), collected)
	oldOnes(receiveKey, collected, keys(mStart), first)
	oldOnes(startKey, first, keys(mStart), first)
	oldOnes(receiveKey, collected, keys(mReceive), collected)

	d := leads.Clone()
	d.Merge(enters)

	// What is confirmed counts as a new change where the other side's would have won.
	remainAs(&d.Order, leads.Order, enters.Order, kLeads)
	remainAs(&d.Mode, leads.Mode, enters.Mode, kLeads)
	remainAs(&d.Pause, leads.Pause, enters.Pause, kLeads)
	remainAs(&d.ConfirmedAt, leads.ConfirmedAt, enters.ConfirmedAt, kLeads)
	d.unconfirmed(orderJoining, kLeads)
	for k, v := range leads.Settings {
		x := d.Settings[k]
		remainAs(&x, v, enters.Settings[k], kLeads)
		d.Settings[k] = x
	}
	joinColours(d, leads, enters, kLeads)
	// One that was here before may have left its place in the order: if it comes back, it goes
	// last.
	if o := slices.DeleteFunc(slices.Clone(d.Order.V), func(k string) bool {
		return slices.Contains(orderJoining, k) && !slices.Contains(orderLeading, k)
	}); len(o) != len(d.Order.V) {
		d.Order.putInto(o, kLeads)
	}

	// The two that are being linked are in, even if they were expelled before. The rest, no: if
	// one of the sides unlinked someone from the other, the removal wins (R-17).
	revives := map[string]bool{}
	for _, k := range []string{startKey, receiveKey} {
		if e := d.Peers[k]; !e.Is() {
			e.Joined, e.Reason, e.Delete = e.Removal+1, "", false
			revives[k] = true
		}
	}
	for _, u := range slices.Collect(maps.Values(d.Unions)) {
		if u.Undone || !revives[u.From] && !revives[u.A] {
			continue
		}
		// Only the unions of the side where the machine was still alive: those of where it was
		// expelled stay behind.
		ownOne := func(l *Doc, ks []string) bool {
			v := l.Unions[u.key()]
			return v != nil && !v.Undone && slices.Contains(ks, u.From) && slices.Contains(ks, u.A) &&
				l.Peers[u.From].Joined == u.JoinFrom && l.Peers[u.A].Joined == u.JoinTo
		}
		if !ownOne(leads, orderLeading) && !ownOne(enters, orderJoining) {
			continue
		}
		c := *u
		for c.Copy++; d.Unions[c.key()] != nil; c.Copy++ {
		}
		c.JoinFrom, c.JoinTo = d.Peers[u.From].Joined, d.Peers[u.A].Joined
		d.Unions[c.key()] = &c
	}

	turn := int64(0)
	for _, k := range orderLeading {
		turn = max(turn, d.Peers[k].TurnOf)
	}
	for _, k := range orderJoining {
		if !slices.Contains(orderLeading, k) {
			turn = max(turn, d.Peers[k].TurnOf) + 1 // it always goes up: when copies are merged the highest wins
			d.Peers[k].TurnOf = turn
		}
	}

	u := &Union{ID: id, From: startKey, A: receiveKey, JoinFrom: d.Peers[startKey].Joined, JoinTo: d.Peers[receiveKey].Joined,
		Joining: orderJoining, Side: side, When: when}
	d.Unions[u.key()] = u

	// The one that comes in with a name already in use gets a number.
	p := Previous{SettingsOf: namesLeading[kLeads], Changes: map[string]string{}}
	used := map[string]bool{}
	for _, k := range orderLeading {
		if replaces[k] == "" {
			used[strings.ToLower(namesLeading[k])] = true
		}
	}
	for oldOne, newer := range replaces {
		v := d.Peers[oldOne]
		name := namesLeading[oldOne]
		if name == "" {
			name = namesJoining[oldOne]
		}
		d.Peers[newer].Name.putInto(name, kLeads)
		d.Peers[newer].TurnOf = v.TurnOf
		used[strings.ToLower(name)] = true
		if i := slices.Index(d.Order.V, oldOne); i >= 0 {
			o := slices.DeleteFunc(slices.Clone(d.Order.V), func(k string) bool { return k == newer })
			o[slices.Index(o, oldOne)] = newer
			d.Order.putInto(o, kLeads)
		}
		d.Remove(oldOne, Reinstalled, false)
	}
	for _, k := range orderJoining {
		if slices.Contains(orderLeading, k) || replaces[k] != "" || isValue(replaces, k) {
			continue
		}
		n := freePort(namesJoining[k], used)
		if n != d.Peers[k].Name.V {
			if n != namesJoining[k] {
				p.Changes[namesJoining[k]] = n
			}
			d.Peers[k].Name.putInto(n, kLeads)
		}
		used[strings.ToLower(n)] = true
	}

	names := d.Names(startKey)
	for _, e := range d.Members(startKey) {
		p.Peers, p.keys = append(p.Peers, names[e.Key]), append(p.keys, e.Key)
		if slices.Contains(orderJoining, e.Key) {
			p.Joining = append(p.Joining, names[e.Key])
		}
	}
	for i, ks := range [][]string{orderLeading, orderJoining} {
		for _, k := range ks {
			if n := []map[string]string{namesLeading, namesJoining}[i][k]; names[k] == "" && replaces[k] == "" && !slices.Contains(p.Away, n) {
				p.Away = append(p.Away, n)
			}
		}
	}
	return d, p
}

func whoStays(d *Doc, self, key string) string {
	if d.Member(self, key) != nil {
		return key
	}
	return ""
}

func isValue(m map[string]string, v string) bool {
	for _, x := range m {
		if x == v {
			return true
		}
	}
	return false
}

func keys(es []*Peer) []string {
	r := make([]string, len(es))
	for i, e := range es {
		r[i] = e.Key
	}
	return r
}

// remainAs leaves the value of the one that leads. It only raises its counter if the other
// side's would have beaten it: that way it does not overwrite a change made at the same time in
// its own group.
func remainAs[T any](d *Datum[T], leads, enters Datum[T], from string) {
	*d = leads
	if leads.M.Automatic() {
		from = "" // nobody had chosen it, and linking is not choosing it
	}
	if enters.M.wins(leads.M) || enters.M == leads.M && text(enters.V) != text(leads.V) {
		d.M = Mark{enters.M.N + 1, from}
	}
}
