package group

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// adopt does what Manager.adopt does.
func adopt(myOne, own *Doc) *Doc { d := own.Clone(); d.Merge(myOne); return d }

type eq struct {
	d        *Doc
	before   map[string]Before
	farewell map[string]bool
	last     *Doc
	off      bool
}

type world struct {
	cleans cleans
	e      map[string]*eq
	n      int
	log    []string
}

func (m *world) recover(k string) {
	e := m.e[k]
	for _, u := range e.d.Unions {
		if a, ok := e.before[u.ID]; ok && u.Undone {
			e.d.Recover(k, a)
			delete(e.before, u.ID)
		}
	}
}

func (m *world) adopts(k string, own *Doc) {
	e := m.e[k]
	for id, u := range own.Unions {
		if e.d.Unions[id] == nil && !u.Undone && slices.Contains(u.Joining, k) {
			e.before[u.ID] = e.d.Snapshot()
		}
	}
	e.d = adopt(e.d, own)
	for _, x := range e.d.Members(k) {
		delete(e.farewell, x.Key)
	}
}

func (m *world) only(k string, removal int64) {
	e := m.e[k]
	e.d = e.d.Drain(k)
	x := e.d.Peers[k]
	x.Removal = max(x.Joined, removal)
	e.before = map[string]Before{}
}

func (m *world) removed(k, by string, r Rejection) {
	e := m.e[k]
	if e.d.Member(k, by) == nil || r.Removal < e.d.Peers[k].Joined {
		return
	}
	m.only(k, r.Removal)
}

// bye: b tells k that it has left the group, and what it knew about it.
func (m *world) bye(k, b string) {
	e := m.e[k]
	if e.d.Member(k, b) == nil {
		return
	}
	if u := m.e[b].last; u != nil && u.Member(k, b) != nil {
		m.adopts(k, u.Clone())
	}
	e.d.Remove(b, Left, false)
	m.recover(k)
}

func (m *world) receives(k, by string, own *Doc) {
	if myOne := own.Peers[k]; myOne != nil && !myOne.Is() && myOne.Removal >= m.e[k].d.Peers[k].Joined {
		m.removed(k, by, Rejection{Removal: myOne.Removal})
		return
	}
	if m.e[k].d.Same(own) {
		return
	}
	m.adopts(k, own)
	m.e[k].d.SplitColours(k)
	m.recover(k)
}

func (m *world) rejects(a, b string) bool { // a calls b, which no longer has it
	eb := m.e[b]
	var r Rejection
	ok := false
	if eb.farewell[a] {
		r, ok = Rejection{Reason: Left}, true
		delete(eb.farewell, a)
	} else {
		r, ok = eb.d.Why(b, a)
	}
	if !ok {
		return false
	}
	ea := m.e[a]
	switch r.Reason {
	case Left:
		m.bye(a, b)
	case Undone:
		for _, u := range r.Unions {
			ea.d.Undo(u)
		}
	default:
		m.removed(a, b, r)
	}
	m.recover(a)
	return true
}

func (m *world) calls(a, b string) {
	ea, eb := m.e[a], m.e[b]
	if ea.off || eb.off || ea.d.Member(a, b) == nil && !ea.farewell[b] {
		return
	}
	if ea.farewell[b] && ea.d.Member(a, b) == nil {
		m.bye(b, a)
		delete(ea.farewell, b)
		return
	}
	if eb.d.Member(b, a) == nil {
		m.rejects(a, b)
		return
	}
	// Both send their document on connecting, at once.
	da, db := ea.d.Clone(), eb.d.Clone()
	m.receives(a, b, db)
	m.receives(b, a, da)
}

func (m *world) snapshot() string {
	var b strings.Builder
	for _, k := range m.keys() {
		fmt.Fprintf(&b, "%s: %v off=%v cpu=%v order=%v\n", k, keys(m.e[k].d.Members(k)), m.e[k].off, m.e[k].d.Settings["admission.cpu"], m.e[k].d.Order)
	}
	return b.String()
}

func (m *world) keys() []string {
	var ks []string
	for k := range m.e {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}

// cleans checks that nobody deletes because of a lowering that was not confirmed for them: it
// keeps count, on the card, of each time a machine starts over, and of what whoever confirms
// sees.
type cleans struct {
	n        int64
	seenList []seenOne
}

type seenOne struct {
	datum Datum[string]
	lives map[string]string
}

func (l *cleans) begins(d *Doc, k string) {
	l.n++
	e := d.Peers[k]
	e.Card.V.System, e.Card.M = fmt.Sprint(l.n), Mark{l.n, k}
}

func (l *cleans) confirms(d *Doc, self string) {
	v := seenOne{d.Settings["days"], map[string]string{}}
	for _, x := range d.Members(self) {
		v.lives[x.Key] = x.Card.V.System
	}
	l.seenList = append(l.seenList, v)
	d.Confirm(self, map[string]string{"days": v.datum.V})
}

func (l *cleans) bad(d *Doc, k string) bool {
	return d.Confirmed(k, "days") != "" && !slices.ContainsFunc(l.seenList, func(v seenOne) bool {
		return v.datum == d.Settings["days"] && v.lives[k] == d.Peers[k].Card.V.System
	})
}

// loses: k's group.json gets damaged and it starts again, with other days.
func (m *world) loses(k, days string) {
	d := only(k)
	m.cleans.begins(d, k)
	d.Peers[k].Born = m.cleans.n
	d.Settings["days"] = Datum[string]{V: days}
	m.e[k] = &eq{d: d, before: map[string]Before{}, farewell: map[string]bool{}, off: m.e[k].off}
}

// Random histories in which days are lowered and confirmed, and some leave, come back or lose
// their group.json: nobody deletes without it having been confirmed for them, just as it was
// (0004, R-25).
func TestRandomCleanup(t *testing.T) {
	n := int64(6000)
	if s := os.Getenv("TRUN_RANDOM"); s != "" {
		n, _ = strconv.ParseInt(s, 10, 64)
	}
	valids := 0
	for s := range n {
		r := rand.New(rand.NewSource(s))
		m, ks, days := &world{e: map[string]*eq{}}, []string{"a", "b", "c", "d"}, []string{"3", "7", "90"}
		for _, k := range ks {
			m.e[k] = &eq{}
			m.loses(k, "7")
		}
		for range 30 {
			a, b := ks[r.Intn(4)], ks[r.Intn(4)]
			ea, eb := m.e[a], m.e[b]
			what := ""
			switch r.Intn(12) {
			case 0, 1, 2:
				if a == b || ea.off || eb.off || ea.d.Member(a, b) != nil {
					continue
				}
				m.n++
				what = "links " + a + "→" + b
				id := fmt.Sprintf("u%d", m.n)
				u, _ := Join(ea.d, eb.d, a, b, id, int64(m.n), Leads([]Candidate{{a, ea.d}, {b, eb.d}}, factory))
				if es := u.Unions[id+"/0"].Joining; len(es) == 1 { // it joins now, even if it was there before
					m.cleans.begins(u, es[0])
				}
				m.adopts(a, u)
				m.adopts(b, u)
			case 3:
				ea.off = !ea.off
				what = fmt.Sprintf("%s off=%v", a, ea.off)
			case 4:
				v := days[r.Intn(3)]
				what = a + " pone " + v
				ea.d.Adjust(a, "days", v)
			case 5, 6:
				what = a + " confirms " + ea.d.Settings["days"].V
				m.cleans.confirms(ea.d, a)
			case 7:
				v := days[r.Intn(3)]
				what = a + " loses its group and saves " + v
				m.loses(a, v)
			case 8:
				if a == b || ea.d.Member(a, b) == nil {
					continue
				}
				what = a + " removes " + b
				ea.d.Remove(b, Unlinked, false)
			case 9:
				for id, u := range ea.d.Unions {
					if m.n > 0 && !u.Undone && slices.Contains(u.Side, a) && u.When == int64(m.n) {
						what = a + " undoes " + id
						ea.d.Undo(id)
						m.recover(a)
						break
					}
				}
			default:
				if a != b {
					what = a + " talks to " + b
					m.calls(a, b)
				}
			}
			m.log = append(m.log, what)
			for _, k := range ks {
				if d := m.e[k].d; m.cleans.bad(d, k) {
					t.Fatalf("seed %d: %s would delete with %s days without it being confirmed for it\n%s", s, k, d.Settings["days"].V, strings.Join(m.log, "\n"))
				} else if d.Confirmed(k, "days") != "" {
					valids++
				}
			}
		}
	}
	if valids == 0 {
		t.Error("no confirmation was ever valid: nothing has been tested")
	}
}

func runCmd(seed int64, differentOnes bool) (string, []string) {
	r := rand.New(rand.NewSource(seed))
	m := &world{e: map[string]*eq{}}
	ks := []string{"a", "b", "c", "d", "e"}
	for i, k := range ks {
		d := only(k)
		if differentOnes && i%2 == 0 {
			d.Settings["admission.cpu"] = Datum[string]{V: "[" + fmt.Sprint(50+i) + ",40]"}
		}
		m.e[k] = &eq{d: d, before: map[string]Before{}, farewell: map[string]bool{}}
	}
	away := map[string]bool{} // expelled and not linked again since then
	for range 4 + r.Intn(14) {
		a, b := ks[r.Intn(5)], ks[r.Intn(5)]
		ea, eb := m.e[a], m.e[b]
		switch r.Intn(9) {
		case 0, 1:
			if a == b || ea.off || eb.off || ea.d.Member(a, b) != nil {
				continue
			}
			m.n++
			id := fmt.Sprintf("u%d", m.n)
			m.log = append(m.log, "links "+a+"→"+b+" "+id)
			for _, x := range append(keys(ea.d.Members(a)), keys(eb.d.Members(b))...) {
				delete(away, x)
			}
			u, _ := Join(ea.d, eb.d, a, b, id, int64(m.n), Leads([]Candidate{{a, ea.d}, {b, eb.d}}, factory))
			m.adopts(a, u)
			m.adopts(b, u)
		case 2:
			if a == b || ea.d.Member(a, b) == nil || ea.off {
				continue
			}
			m.log = append(m.log, a+" removes "+b)
			ea.d.Remove(b, Unlinked, false)
			away[b] = true
		case 3:
			ea.off = !ea.off
			m.log = append(m.log, fmt.Sprintf("%s off=%v", a, ea.off))
		case 4:
			if ms := keys(ea.d.Members(a)); len(ms) > 1 {
				r.Shuffle(len(ms), func(i, j int) { ms[i], ms[j] = ms[j], ms[i] })
				m.log = append(m.log, a+" sorts")
				ea.d.Sort(a, ms)
			}
		case 5:
			if len(ea.d.Members(a)) > 1 {
				m.log = append(m.log, a+" leaves")
				for _, x := range ea.d.Members(a) {
					if x.Key != a {
						ea.farewell[x.Key] = true
					}
				}
				ea.last = ea.d.Clone()
				m.only(a, 0)
			}
		case 6:
			for _, id := range slices.Sorted(func(y func(string) bool) {
				for _, u := range ea.d.Unions {
					if !u.Undone && slices.Contains(u.Side, a) && !y(u.ID) {
						return
					}
				}
			}) {
				m.log = append(m.log, a+" undoes "+id)
				ea.d.Undo(id)
				m.recover(a)
				break
			}
		default:
			for range 1 + r.Intn(3) {
				x, y := ks[r.Intn(5)], ks[r.Intn(5)]
				if x != y {
					m.calls(x, y)
				}
			}
			m.log = append(m.log, "some talk")
		}
	}
	for _, e := range m.e {
		e.off = false
	}
	m.log = append(m.log, "-- all on\n"+m.snapshot())
	for range 40 {
		for _, a := range ks {
			for _, b := range ks {
				if a != b {
					m.calls(a, b)
				}
			}
		}
	}
	for _, a := range ks {
		for _, x := range m.e[a].d.Members(a) {
			b := x.Key
			if a == b {
				continue
			}
			if m.e[b].d.Member(b, a) == nil {
				q, ok := m.e[b].d.Why(b, a)
				kind := "unknown"
				if ok {
					kind = fmt.Sprintf("rejected-%s", q.Reason)
				}
				return fmt.Sprintf("asym-%s: %s sees %s and not the other way round %+v entry of %s in itself %d\n%s", kind, a, b, q, a, m.e[a].d.Peers[a].Joined, m.snapshot()), m.log
			}
			if !m.e[a].d.Same(m.e[b].d) {
				ja, _ := json.Marshal(m.e[a].d)
				jb, _ := json.Marshal(m.e[b].d)
				i := 0
				for i < min(len(ja), len(jb)) && ja[i] == jb[i] {
					i++
				}
				from := max(0, i-200)
				what := "other"
				if q := m.e[b].d.Clone(); true {
					q.Settings = m.e[a].d.Settings
					if q.Same(m.e[a].d) {
						what = "settings"
					}
					q = m.e[b].d.Clone()
					q.Order = m.e[a].d.Order
					if q.Same(m.e[a].d) {
						what = "order"
					}
				}
				return fmt.Sprintf("noconv-%s: %s and %s\n%s\n%s\n%s", what, a, b, ja[from:min(len(ja), i+200)], jb[from:min(len(jb), i+200)], m.snapshot()), m.log
			}
			if away[b] && away[a] == false {
				return fmt.Sprintf("%s, thrown out, is still with %s\n%s", b, a, m.snapshot()), m.log
			}
		}
	}
	return "", nil
}

// Random histories with five machines: once they have all talked to each other, the ones that
// can see each other have to end up knowing the same. The only thing allowed is for one not to
// know another, because whoever introduced them left the group first: then it is said (R-28).
func TestRandom(t *testing.T) {
	n := int64(600)
	if s := os.Getenv("TRUN_RANDOM"); s != "" {
		n, _ = strconv.ParseInt(s, 10, 64)
	}
	for _, differentOnes := range []bool{false, true} {
		t.Run(fmt.Sprint("different settings ", differentOnes), func(t *testing.T) {
			t.Parallel()
			for s := range n {
				f, log := runCmd(s, differentOnes)
				if strings.HasPrefix(f, "noconv") || strings.HasPrefix(f, "asym") && !strings.HasPrefix(f, "asym-unknown") && !strings.HasPrefix(f, "asym-rejected-undone") {
					t.Fatalf("seed %d: %s\n%s", s, f, strings.Join(log, "\n"))
				}
			}
		})
	}
}
