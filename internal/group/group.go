// Package group keeps which machines are linked and what they share: names, order, pause and
// settings. Each machine has its copy and they are merged datum by datum, with one counter per
// datum and without looking at the clock (0002, D-12). It has no I/O.
package group

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// Mark orders the changes of a datum: the highest counter wins and, when equal, the key of the
// machine that changed it.
type Mark struct {
	N    int64  `json:"n"`
	From string `json:"from,omitempty"`
}

// Automatic: no person has given it that value (0006, R-16).
func (a Mark) Automatic() bool { return a.From == "" }

func (a Mark) wins(b Mark) bool { return a.N > b.N || a.N == b.N && a.From > b.From }

// text compares two values with the same mark: it happens with what each machine had set before
// being linked. Without a tie-break, two machines would swap them for ever.
func text(v any) string { b, _ := json.Marshal(v); return string(b) }

type Datum[T any] struct {
	V T    `json:"v"`
	M Mark `json:"m"`
}

func (d *Datum[T]) merge(o Datum[T]) {
	if o.M.wins(d.M) || o.M == d.M && text(o.V) > text(d.V) {
		*d = o
	}
}

func (d *Datum[T]) putInto(v T, from string) { *d = Datum[T]{v, Mark{d.M.N + 1, from}} }

// Card is what each machine says of itself; only it changes it.
type Card struct {
	System    string   `json:"system"` // macos, linux or windows
	Arch      string   `json:"arch"`
	Cores     int      `json:"cores"`
	PeerNode  string   `json:"node,omitempty"` // its identity in Tailscale: it survives reinstalling trun
	Addresses []string `json:"addresses,omitempty"`
}

// Peer is in the group while Joined > Removal. The removal equals the joining, so it beats any
// other change and only a new joining goes above it (R-17).
type Peer struct {
	Key     string        `json:"key"`
	Joined  int64         `json:"joined"`
	Born    int64         `json:"born,omitempty"` // its group.json: if it loses it, the joining starts again
	Removal int64         `json:"removal,omitempty"`
	Reason  string        `json:"reason,omitempty"` // of the last removal
	Delete  bool          `json:"delete,omitempty"` // the removal asked to delete the copies of the code
	TurnOf  int64         `json:"place"`            // place in the order of whoever has not been ordered by hand
	Name    Datum[string] `json:"name"`
	Use     Datum[bool]   `json:"use"`
	Card    Datum[Card]   `json:"card"`
}

const (
	Unlinked    = "unlinked"
	Left        = "left"
	Undone      = "undone"
	Reinstalled = "reinstalled"
)

func (e *Peer) Is() bool { return e.Joined > e.Removal }

func (e *Peer) merge(o *Peer) {
	switch {
	case o.Removal > e.Removal:
		e.Removal, e.Reason, e.Delete = o.Removal, o.Reason, o.Delete
	case o.Removal == e.Removal:
		if o.Reason < e.Reason && o.Reason != "" || e.Reason == "" {
			e.Reason = o.Reason // "unlinked" takes precedence over "output"
		}
		e.Delete = e.Delete || o.Delete
	}
	if o.Joined > e.Joined {
		e.Joined, e.TurnOf = o.Joined, o.TurnOf
	} else if o.Joined == e.Joined {
		e.TurnOf = max(e.TurnOf, o.TurnOf)
	}
	e.Born = max(e.Born, o.Born)
	e.Name.merge(o.Name)
	e.Use.merge(o.Use)
	e.Card.merge(o.Card)
}

// Union remembers a link as the tie between two machines. The group is what stays joined by
// them: undoing one separates its two sides (R-10).
type Union struct {
	ID       string   `json:"id"`
	Copy     int      `json:"copy,omitempty"` // the same union, made again for a new joining
	From     string   `json:"from"`           // the one it was linked from
	A        string   `json:"to"`
	JoinFrom int64    `json:"joined_from"`
	JoinTo   int64    `json:"joined_to"`
	Joining  []string `json:"joining,omitempty"` // the ones that changed their order and their settings
	Side     []string `json:"side,omitempty"`    // the ones that did not start it: they are notified
	When     int64    `json:"when"`
	Undone   bool     `json:"undone,omitempty"`
}

func (u *Union) key() string { return u.ID + "/" + strconv.Itoa(u.Copy) }

const (
	InOrder  = "order"
	ToFreest = "freest"
)

// Color of a project in the panel, with its last use to know which one to give up.
type Color struct {
	C     int   `json:"c"`
	Usage int64 `json:"usage"`
}

type Doc struct {
	Peers  map[string]*Peer  `json:"peers"`
	Unions map[string]*Union `json:"unions,omitempty"`
	Order  Datum[[]string]   `json:"order"`
	Mode   Datum[string]     `json:"mode"`
	Pause  Datum[bool]       `json:"pause"`
	// SeenAt are the clean-up settings a person confirmed when lowering them.
	ConfirmedAt Datum[map[string]SeenAt] `json:"confirmed"`
	Settings    map[string]Datum[string] `json:"settings,omitempty"`
	Colours     map[string]Datum[Color]  `json:"colours,omitempty"`
}

// apart are the settings that came after 0004. They travel under another name because an earlier
// version applies none at all if it receives one it does not know (0007, R-22).
var apart = []string{"every_days"}

type plainDoc Doc

type sentDoc struct {
	*plainDoc
	Later map[string]Datum[string] `json:"later_settings,omitempty"`
}

func (d *Doc) MarshalJSON() ([]byte, error) {
	c := plainDoc(*d)
	x := sentDoc{plainDoc: &c, Later: map[string]Datum[string]{}}
	for _, k := range apart {
		if v, ok := d.Settings[k]; ok {
			x.Later[k] = v
		}
	}
	if len(x.Later) > 0 {
		c.Settings = maps.Clone(d.Settings)
		maps.DeleteFunc(c.Settings, func(k string, _ Datum[string]) bool { return slices.Contains(apart, k) })
	}
	return json.Marshal(x)
}

func (d *Doc) UnmarshalJSON(b []byte) error {
	x := sentDoc{plainDoc: (*plainDoc)(d)}
	if err := json.Unmarshal(b, &x); err != nil {
		return err
	}
	if len(x.Later) > 0 && d.Settings == nil {
		d.Settings = map[string]Datum[string]{}
	}
	maps.Copy(d.Settings, x.Later)
	return nil
}

// New is the group of a machine on its own.
func New(key, name string, f Card) *Doc {
	return &Doc{Peers: map[string]*Peer{key: {Key: key, Joined: 1, TurnOf: 1, Name: Datum[string]{name, Mark{0, key}},
		Use: Datum[bool]{true, Mark{0, key}}, Card: Datum[Card]{f, Mark{1, key}}}},
		Unions: map[string]*Union{}, Mode: Datum[string]{V: InOrder}, Settings: map[string]Datum[string]{}, Colours: map[string]Datum[Color]{}}
}

func (d *Doc) Clone() *Doc {
	b, _ := json.Marshal(d)
	c := &Doc{}
	_ = json.Unmarshal(b, c)
	return c.complete()
}

// complete avoids nil maps and machines in what comes from outside.
func (d *Doc) complete() *Doc {
	if d.Peers == nil {
		d.Peers = map[string]*Peer{}
	}
	if d.Unions == nil {
		d.Unions = map[string]*Union{}
	}
	if d.Settings == nil {
		d.Settings = map[string]Datum[string]{}
	}
	if d.Colours == nil {
		d.Colours = map[string]Datum[Color]{}
	}
	maps.DeleteFunc(d.Peers, func(k string, e *Peer) bool { return e == nil || e.Key != k })
	maps.DeleteFunc(d.Unions, func(k string, u *Union) bool { return u == nil || u.key() != k })
	if d.Mode.V == "" {
		d.Mode.V = InOrder
	}
	return d
}

// Same compares two documents by their content.
func (d *Doc) Same(o *Doc) bool {
	a, _ := json.Marshal(d)
	b, _ := json.Marshal(o)
	return string(a) == string(b)
}

// Merge takes in what another machine of the same group knows. It does not matter in which order
// they are merged or how many times.
func (d *Doc) Merge(o *Doc) {
	o = o.Clone()
	for k, e := range o.Peers {
		if myOne := d.Peers[k]; myOne != nil {
			myOne.merge(e)
		} else {
			d.Peers[k] = e
		}
	}
	for k, u := range o.Unions {
		if mine := d.Unions[k]; mine != nil {
			mine.Undone = mine.Undone || u.Undone
			mine.JoinFrom, mine.JoinTo = max(mine.JoinFrom, u.JoinFrom), max(mine.JoinTo, u.JoinTo)
		} else {
			d.Unions[k] = u
		}
	}
	d.Order.merge(o.Order)
	d.Mode.merge(o.Mode)
	d.Pause.merge(o.Pause)
	d.ConfirmedAt.merge(o.ConfirmedAt)
	mergeMap(d.Settings, o.Settings)
	mergeMap(d.Colours, o.Colours)
}

func mergeMap[T any](a, b map[string]Datum[T]) {
	for k, v := range b {
		x, ok := a[k]
		if !ok {
			a[k] = v
			continue
		}
		x.merge(v)
		a[k] = x
	}
}

type peerNode struct {
	key    string
	joined int64
}

// reaches walks the live unions from a machine. It goes through the removed ones: those they
// joined stay joined to each other.
func (d *Doc) reaches(self string, without func(*Union) bool) map[peerNode]bool {
	e := d.Peers[self]
	if e == nil {
		return nil
	}
	neighbours := map[peerNode][]peerNode{}
	for _, u := range d.Unions {
		if u.Undone || without != nil && without(u) {
			continue
		}
		a, b := peerNode{u.From, u.JoinFrom}, peerNode{u.A, u.JoinTo}
		neighbours[a] = append(neighbours[a], b)
		neighbours[b] = append(neighbours[b], a)
	}
	began := peerNode{self, e.Joined}
	seenList, queue := map[peerNode]bool{began: true}, []peerNode{began}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		for _, v := range neighbours[n] {
			if !seenList[v] {
				seenList[v] = true
				queue = append(queue, v)
			}
		}
	}
	return seenList
}

// Members are the machines of yo's group, itself included, in its order.
func (d *Doc) Members(self string) []*Peer {
	return d.sortBy(self, d.reaches(self, nil))
}

func (d *Doc) sortBy(self string, seenList map[peerNode]bool) []*Peer {
	var r []*Peer
	for n := range seenList {
		if e := d.Peers[n.key]; e != nil && (n.key == self || e.Is() && e.Joined == n.joined) && !slices.Contains(r, e) {
			r = append(r, e)
		}
	}
	roomFor := map[string]int{}
	for i, k := range d.Order.V {
		roomFor[k] = i + 1
	}
	slices.SortFunc(r, func(a, b *Peer) int {
		x, y := roomFor[a.Key], roomFor[b.Key]
		switch {
		case x > 0 && y > 0:
			return x - y
		case x > 0:
			return -1
		case y > 0:
			return 1
		case a.TurnOf != b.TurnOf:
			return int(a.TurnOf - b.TurnOf)
		}
		return strings.Compare(a.Key, b.Key)
	})
	return r
}

func (d *Doc) Member(self, key string) *Peer {
	for _, e := range d.Members(self) {
		if e.Key == key {
			return e
		}
	}
	return nil
}

// Names gives each machine of the group a different name. If two changed to the same one with no
// connection between them, the second one gets a number.
func (d *Doc) Names(self string) map[string]string {
	ms := slices.Clone(d.Members(self))
	slices.SortFunc(ms, func(a, b *Peer) int { return strings.Compare(a.Key, b.Key) })
	r, used := map[string]string{}, map[string]bool{}
	for _, e := range ms {
		r[e.Key] = freePort(e.Name.V, used)
		used[strings.ToLower(r[e.Key])] = true
	}
	return r
}

func freePort(n string, used map[string]bool) string {
	if n == "" {
		n = "machine"
	}
	for i, x := 2, n; ; i++ {
		if !used[strings.ToLower(x)] {
			return x
		}
		x = n + " " + strconv.Itoa(i)
	}
}

// ByName looks for a machine of the group ignoring letter case.
func (d *Doc) ByName(self, name string) *Peer {
	for k, n := range d.Names(self) {
		if strings.EqualFold(n, strings.TrimSpace(name)) {
			return d.Peers[k]
		}
	}
	return nil
}

// Rename changes the name of a machine; false if another one of the group already uses it.
func (d *Doc) Rename(self, key, name string) bool {
	name = strings.TrimSpace(name)
	e := d.Member(self, key)
	if e == nil || name == "" {
		return false
	}
	if o := d.ByName(self, name); o != nil && o.Key != key {
		return false
	}
	e.Name.putInto(name, self)
	return true
}

func (d *Doc) Sort(self string, keys []string) { d.Order.putInto(slices.Clone(keys), self) }
func (d *Doc) SetMode(self, mode string)       { d.Mode.putInto(mode, self) }
func (d *Doc) PauseAll(self string, yes bool)  { d.Pause.putInto(yes, self) }

// SeenAt is a setting a person confirmed. It holds for that change and no later one, and for the
// machines there were then, each with its joining and its group.json: whoever joined later, or
// left and came back, keeps things that person did not see (0004, R-25).
type SeenAt struct {
	Datum Datum[string]       `json:"datum"`
	Were  map[string][2]int64 `json:"were"`
}

func (e *Peer) stay() [2]int64 { return [2]int64{e.Joined, e.Born} }

// Confirm records that a person has seen what gets deleted with those values. If one of them is
// no longer the current one, that one is not confirmed. What was confirmed before still holds.
func (d *Doc) Confirm(self string, seenList map[string]string) {
	c, are := map[string]SeenAt{}, map[string][2]int64{}
	for k, x := range d.ConfirmedAt.V {
		if x.Datum == d.Settings[k] {
			c[k] = x
		}
	}
	for _, e := range d.Members(self) {
		are[e.Key] = e.stay()
	}
	for k, v := range seenList {
		if a := d.Settings[k]; a.V == v {
			c[k] = SeenAt{a, are}
		}
	}
	d.ConfirmedAt.putInto(c, self)
}

// unconfirmed removes from what was confirmed the ones that arrive, even if the group still
// counted on them.
func (d *Doc) unconfirmed(arrive []string, from string) {
	c, changes := map[string]SeenAt{}, false
	for k, x := range d.ConfirmedAt.V {
		c[k] = SeenAt{x.Datum, map[string][2]int64{}}
		for e, firstRun := range x.Were {
			if slices.Contains(arrive, e) {
				changes = true
			} else {
				c[k].Were[e] = firstRun
			}
		}
	}
	if changes {
		d.ConfirmedAt.putInto(c, from)
	}
}

// Confirmed is the value a setting has now, if a person confirmed it for that machine; if not,
// empty.
func (d *Doc) Confirmed(key, k string) string {
	x, e := d.ConfirmedAt.V[k], d.Peers[key]
	if firstRun, wasThere := x.Were[key]; !wasThere || x.Datum != d.Settings[k] || e == nil || e.stay() != firstRun {
		return ""
	}
	return x.Datum.V
}

func (d *Doc) Use(self, key string, yes bool) {
	if e := d.Member(self, key); e != nil {
		e.Use.putInto(yes, self)
	}
}

// Move changes a setting without a person, if it still has the mark and the value it moves from.
func (d *Doc) Move(key string, from Datum[string], to string) {
	if a := d.Settings[key]; a == from {
		a.putInto(to, "")
		d.Settings[key] = a
	}
}

func (d *Doc) Adjust(self, key, value string) {
	a := d.Settings[key]
	a.putInto(value, self)
	d.Settings[key] = a
}

// Announce brings our own card up to date; it says whether anything changed.
func (d *Doc) Announce(self string, f Card) bool {
	e := d.Peers[self]
	a, _ := json.Marshal(e.Card.V)
	b, _ := json.Marshal(f)
	if string(a) == string(b) {
		return false
	}
	e.Card.putInto(f, self)
	return true
}

// Remove takes a machine out of the group.
func (d *Doc) Remove(key, reason string, erase bool) {
	if e := d.Peers[key]; e != nil && e.Is() {
		e.Removal, e.Reason, e.Delete = e.Joined, reason, erase
	}
}

// Drain leaves only yo, with its settings and its order. It keeps its counter of joinings so
// that a new link goes above the removal.
func (d *Doc) Drain(self string) *Doc {
	c := d.Clone()
	myOne := c.Peers[self]
	c.Peers, c.Unions, c.Order = map[string]*Peer{self: myOne}, map[string]*Union{}, Datum[[]string]{V: nil, M: c.Order.M}
	return c
}

// Rejection is what a machine that no longer belongs is told (R-27).
type Rejection struct {
	Reason  string   `json:"reason"`
	Removal int64    `json:"removal,omitempty"`
	Delete  bool     `json:"delete,omitempty"`
	Unions  []string `json:"unions,omitempty"`
}

// Why says why a key is not in yo's group. ok is false if nothing is known about it: then it
// gets no answer.
func (d *Doc) Why(self, key string) (r Rejection, ok bool) {
	e := d.Peers[key]
	switch {
	case e == nil || d.Member(self, key) != nil:
		return r, false
	case !e.Is():
		return Rejection{Reason: e.Reason, Removal: e.Removal, Delete: e.Delete}, true
	}
	r.Reason = Undone
	for _, u := range d.Unions {
		if u.Undone && !slices.Contains(r.Unions, u.ID) {
			r.Unions = append(r.Unions, u.ID)
		}
	}
	slices.Sort(r.Unions)
	return r, true
}

// Undo removes a whole link.
func (d *Doc) Undo(id string) (had bool) {
	for _, u := range d.Unions {
		if u.ID == id && !u.Undone {
			u.Undone, had = true, true
		}
	}
	return had
}

// Before is what a machine gets back if the link it came in through is undone.
type Before struct {
	Order    []string          `json:"order"`
	Mode     string            `json:"mode"`
	Pause    bool              `json:"pause"`
	Settings map[string]string `json:"settings"`

	Untouched []string `json:"untouched,omitempty"` // settings nobody had changed
}

func (d *Doc) Snapshot() Before {
	// The order, only if someone set it: giving back one that nobody chose would later count as
	// a change of theirs.
	a := Before{Order: slices.Clone(d.Order.V), Mode: d.Mode.V, Pause: d.Pause.V, Settings: map[string]string{}}
	for k, v := range d.Settings {
		if a.Settings[k] = v.V; v.M.Automatic() {
			a.Untouched = append(a.Untouched, k)
		}
	}
	slices.Sort(a.Untouched)
	return a
}

func (d *Doc) Recover(self string, a Before) {
	d.Sort(self, a.Order)
	d.SetMode(self, a.Mode)
	d.PauseAll(self, a.Pause)
	for k, v := range a.Settings {
		if slices.Contains(a.Untouched, k) {
			d.Move(k, d.Settings[k], v) // giving it back is not changing it
		} else {
			d.Adjust(self, k, v)
		}
	}
}
