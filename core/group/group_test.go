package group

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

var factory = Factory{"admission.cpu": {"[85, 70]"}, "cleanup.log_ttl_days": {"7"}, "at_once": {"resource", "repo"}}

func only(k string) *Doc {
	d := New(k, k, Card{System: "linux", PeerNode: "node-" + k})
	for a, v := range factory {
		d.Settings[a] = Datum[string]{V: v[0]}
	}
	return d
}

type network struct {
	t *testing.T
	d map[string]*Doc
	n int
}

func newer(t *testing.T, ks ...string) *network {
	r := &network{t: t, d: map[string]*Doc{}}
	for _, k := range ks {
		r.d[k] = only(k)
	}
	return r
}

// linkTo joins a and b, and only they find out.
func (r *network) linkTo(a, b string) (string, Previous) {
	r.n++
	id := fmt.Sprintf("u%d", r.n)
	d, p := Join(r.d[a], r.d[b], a, b, id, int64(r.n), Leads([]Candidate{{a, r.d[a]}, {b, r.d[b]}}, factory))
	r.d[a], r.d[b] = d, d.Clone()
	return id, p
}

// speaks makes each pair that recognises each other tell what it knows, until nothing changes.
// The ones that are off do not take part.
func (r *network) speaks(offOnes ...string) {
	for range 6 {
		for a := range r.d {
			for b := range r.d {
				if a == b || slices.Contains(offOnes, a) || slices.Contains(offOnes, b) {
					continue
				}
				r.calls(a, b)
			}
		}
	}
}

// calls does what a would do on connecting to b.
func (r *network) calls(a, b string) {
	da, db := r.d[a], r.d[b]
	if da.Member(a, b) == nil {
		return
	}
	if db.Member(b, a) == nil {
		if q, ok := db.Why(b, a); ok {
			switch q.Reason {
			case Undone:
				for _, u := range q.Unions {
					da.Undo(u)
				}
			case Left:
				da.Remove(b, Left, false)
			default:
				if q.Removal >= da.Peers[a].Joined {
					da.Peers[a].Removal = q.Removal
					r.d[a] = da.Drain(a)
				}
			}
		}
		return
	}
	db.Merge(da)
	da.Merge(db)
}

func (r *network) members(k string) string {
	var ks []string
	for _, e := range r.d[k].Members(k) {
		ks = append(ks, e.Key)
	}
	return strings.Join(ks, " ")
}

func (r *network) waits(who, waited string) {
	r.t.Helper()
	if m := r.members(who); m != waited {
		r.t.Errorf("%s sees [%s], expected [%s]", who, m, waited)
	}
}

func TestTheyAllKnowEachOther(t *testing.T) {
	r := newer(t, "a", "b", "c")
	r.linkTo("a", "b")
	r.linkTo("a", "c")
	r.speaks()
	for _, k := range []string{"a", "b", "c"} {
		r.waits(k, "a b c")
	}
	if !r.d["b"].Same(r.d["c"]) {
		t.Error("the copies do not converge")
	}
}

// CA-7: two groups of two with different settings and a repeated name.
func TestJoinTwoGroups(t *testing.T) {
	r := newer(t, "a", "b", "c", "d")
	r.linkTo("a", "b")
	r.linkTo("c", "d")
	r.d["c"].Sort("c", []string{"d", "c"})
	for i := range 5 { // the other group has changed more times: its counter is higher
		r.d["c"].Adjust("c", "admission.cpu", fmt.Sprintf("[%d, 60]", 70+i))
	}
	r.d["a"].Adjust("a", "admission.cpu", "[90, 80]")
	r.d["c"].Rename("c", "c", "B")
	r.speaks()
	_, p := r.linkTo("a", "c")
	if fmt.Sprint(p.Peers) != "[a b d B 2]" || fmt.Sprint(p.Joining) != "[d B 2]" || p.SettingsOf != "a" || p.Changes["B"] != "B 2" {
		t.Errorf("%+v", p)
	}
	r.speaks()
	for _, k := range []string{"a", "b", "c", "d"} {
		r.waits(k, "a b d c")
		if v := r.d[k].Settings["admission.cpu"].V; v != "[90, 80]" {
			t.Errorf("%s has %s", k, v)
		}
	}
}

// CA-8: undoing the link separates the two sides, with their settings from before.
func TestItWasNotMe(t *testing.T) {
	r := newer(t, "a", "b", "c", "d", "x")
	r.linkTo("a", "b")
	r.linkTo("c", "d")
	r.speaks()
	before := r.d["c"].Snapshot()
	u, _ := r.linkTo("a", "c")
	r.speaks()
	r.d["a"].Remove("d", Unlinked, false) // unlinked in the meantime: it does not come back
	r.linkTo("c", "x")                    // linked later from that side: it stays
	r.speaks("b", "d")                    // b and d, switched off
	r.d["c"].Undo(u)
	r.d["c"].Recover("c", before)
	r.speaks("b", "d")
	r.waits("c", "c x")
	r.waits("x", "c x")
	r.waits("a", "a b")
	r.speaks()
	r.waits("b", "a b")
	r.waits("d", "d")
	r.waits("c", "c x")
	if q, ok := r.d["c"].Why("c", "a"); !ok || q.Reason != Undone || len(q.Unions) != 1 {
		t.Errorf("%+v %v", q, ok)
	}
}

// With another link before: A–B, B–D; on undoing A–B, B and D stay together and A keeps the ones
// it already had.
func TestUndoKeepsTheSides(t *testing.T) {
	r := newer(t, "a", "b", "d", "z")
	r.linkTo("a", "z")
	u, _ := r.linkTo("a", "b")
	r.linkTo("b", "d")
	r.speaks()
	r.waits("z", "a z b d")
	r.d["b"].Undo(u)
	r.speaks()
	r.waits("b", "b d")
	r.waits("d", "b d")
	r.waits("a", "a z")
	r.waits("z", "a z")
}

// Linking again one that was expelled, and undoing it, leaves it out: its old union does not
// hold it.
func TestUndoAfterComingBack(t *testing.T) {
	r := newer(t, "a", "b", "c")
	r.linkTo("a", "b")
	r.linkTo("b", "c")
	r.speaks()
	r.d["a"].Remove("b", Unlinked, false)
	r.speaks()
	r.waits("a", "a c") // the ones it joined stay joined
	r.waits("c", "a c")
	r.waits("b", "b")
	u, _ := r.linkTo("a", "b")
	r.speaks()
	r.waits("c", "a c b")
	r.d["b"].Undo(u)
	r.speaks()
	r.waits("b", "b")
	r.waits("c", "a c")
}

// CA-17: reinstalled, with another key and the same Tailscale node.
func TestReinstalled(t *testing.T) {
	r := newer(t, "a", "b", "c")
	r.linkTo("a", "b")
	r.linkTo("a", "c")
	r.speaks()
	r.d["a"].Rename("a", "b", "Mesa")
	r.d["a"].Sort("a", []string{"b", "a", "c"})
	r.d["b2"] = New("b2", "b", Card{PeerNode: "node-b"})
	delete(r.d, "b")
	r.linkTo("a", "b2")
	r.speaks()
	r.waits("c", "b2 a c")
	if n := r.d["c"].Names("c")["b2"]; n != "Mesa" {
		t.Errorf("name %q", n)
	}
	// And without having ordered anything by hand, it keeps its place all the same.
	r = newer(t, "a", "b", "c")
	r.linkTo("a", "b")
	r.linkTo("a", "c")
	r.speaks()
	r.d["b2"] = New("b2", "b", Card{PeerNode: "node-b"})
	r.linkTo("b2", "a") // and also if it is linked from the reinstalled one
	r.waits("a", "a b2 c")
}

// CA-21: two changes with no connection between them are kept, without looking at the clock.
func TestChangesOffline(t *testing.T) {
	r := newer(t, "a", "b", "c")
	r.linkTo("a", "b")
	r.speaks()
	r.d["a"].Sort("a", []string{"b", "a"})
	r.linkTo("b", "c")
	r.speaks()
	for _, k := range []string{"a", "b", "c"} {
		r.waits(k, "b a c")
	}
}

// CA-25: a removal beats any other change, and an old one does not expel the one that comes
// back.
func TestRemovalWins(t *testing.T) {
	r := newer(t, "a", "b", "c")
	r.linkTo("a", "b")
	r.linkTo("a", "c")
	r.speaks()
	r.d["a"].Remove("c", Unlinked, true)
	r.d["b"].Rename("b", "c", "one")
	r.d["b"].Rename("b", "c", "two")
	r.speaks()
	r.waits("a", "a b")
	r.waits("b", "a b")
	r.waits("c", "c")
	oldOne := r.d["a"].Clone()
	r.linkTo("a", "c")
	r.speaks()
	r.d["b"].Merge(oldOne)
	r.waits("b", "a b c")
	r.waits("c", "a b c")
}

// CA-26: the one that leaves says goodbye; the rest stay together.
func TestLeave(t *testing.T) {
	r := newer(t, "a", "b", "c")
	r.linkTo("a", "b")
	r.linkTo("a", "c")
	r.speaks()
	r.d["b"].Remove("a", Left, false)
	r.speaks("a")
	r.waits("b", "b c")
	r.waits("c", "b c")
}

// CA-27: the settings of whoever had changed them lead.
func TestSettingsOfWhoChangedThem(t *testing.T) {
	r := newer(t, "new", "old")
	r.d["old"].Adjust("old", "admission.cpu", "[60, 50]")
	_, p := r.linkTo("new", "old")
	if p.SettingsOf != "old" || r.d["new"].Settings["admission.cpu"].V != "[60, 50]" {
		t.Errorf("%+v %v", p, r.d["new"].Settings)
	}
	if fmt.Sprint(p.Joining) != "[new]" {
		t.Errorf("%v join", p.Joining)
	}
}

func TestRepeatedNamesOffline(t *testing.T) {
	r := newer(t, "a", "b")
	r.linkTo("a", "b")
	r.d["a"].Rename("a", "a", "Home")
	r.d["b"].Rename("b", "b", "home")
	r.speaks()
	n := r.d["a"].Names("a")
	if n["a"] != "Home" || n["b"] != "home 2" {
		t.Errorf("%v", n)
	}
	if r.d["a"].Rename("a", "b", "HOME") {
		t.Error("it allowed a repeated name")
	}
	if e := r.d["a"].ByName("a", "HOME 2"); e == nil || e.Key != "b" {
		t.Error("--host must accept upper case")
	}
}

func TestColours(t *testing.T) {
	r := newer(t, "a", "b", "c")
	for i := range 8 {
		c, _ := r.d["a"].Colour("a", fmt.Sprintf("p%d", i), int64(1000+i))
		if c != i {
			t.Fatalf("p%d → %d", i, c)
		}
	}
	if c, _ := r.d["a"].Colour("a", "ninth", 9000); c != 0 || r.d["a"].Colours["p0"].V.C != NoColour {
		t.Errorf("the ninth takes that of the one unused for longest: %d", c)
	}
	r.d["b"].Colour("b", "x", 1)
	r.d["c"].Colour("c", "a-antes", 1)
	r.d["c"].Colour("c", "x", 1)
	r.d["b"].Adjust("b", "admission.cpu", "[60, 50]")
	r.linkTo("c", "b") // b leads: x keeps its colour and the other one takes a free one
	if x, y := r.d["c"].Colours["x"].V.C, r.d["c"].Colours["a-antes"].V.C; x != 0 || y == 0 || y == NoColour {
		t.Errorf("x=%d a-antes=%d", x, y)
	}
	// Handed out at once on two machines with no connection.
	r.d["b"].Colour("b", "one", 5)
	r.d["c"].Colour("c", "two", 5)
	r.speaks()
	r.d["b"].SplitColours("b")
	r.d["c"].SplitColours("c")
	r.speaks()
	if a, b := r.d["b"].Colours["one"].V.C, r.d["b"].Colours["two"].V.C; a == b || !r.d["b"].Same(r.d["c"]) {
		t.Errorf("one=%d two=%d", a, b)
	}
}

// 0004, CA-23: what was confirmed holds for that lowering on all those in the group, and not for
// a later one or for whoever joins.
func TestConfirm(t *testing.T) {
	r := newer(t, "a", "b", "c")
	r.linkTo("a", "b")
	confirmed := func(k string) bool { return r.d[k].Confirmed(k, "days") == r.d[k].Settings["days"].V }
	r.d["a"].Adjust("a", "days", "3")
	r.d["a"].Confirm("a", map[string]string{"days": "5"})
	if confirmed("a") {
		t.Error("it confirms another value")
	}
	r.d["a"].Confirm("a", map[string]string{"days": "3"})
	r.speaks()
	if !confirmed("a") || !confirmed("b") {
		t.Errorf("a %v, b %v", confirmed("a"), confirmed("b"))
	}
	r.linkTo("c", "a")
	r.speaks()
	if r.d["c"].Settings["days"].V != "3" || !confirmed("a") || !confirmed("b") || confirmed("c") {
		t.Errorf("when another joins: a %v, b %v, c %v, %v", confirmed("a"), confirmed("b"), confirmed("c"), r.d["c"].Settings)
	}
	r.d["a"].Confirm("a", map[string]string{"days": "3"})
	r.d["b"].Adjust("b", "days", "90")
	r.d["b"].Adjust("b", "days", "3")
	r.speaks()
	if confirmed("a") || confirmed("b") {
		t.Error("it is valid for a later decrease")
	}
	r.d["a"].Adjust("a", "copies", "9")
	r.d["a"].Confirm("a", map[string]string{"days": "3"})
	r.d["a"].Confirm("a", map[string]string{"copies": "9"})
	if !confirmed("a") || r.d["a"].Confirmed("a", "copies") != "9" {
		t.Errorf("confirming another setting forgets the previous one: %+v", r.d["a"].ConfirmedAt)
	}
}

// 0004, R-25: whoever loses their group.json starts with the same joining as before, and another
// one brings it back to a group that still counted on it.
func TestConfirmLostGroup(t *testing.T) {
	r := newer(t, "a", "b", "d", "z")
	r.linkTo("a", "b")
	r.linkTo("a", "d")
	r.speaks()
	r.d["a"].Adjust("a", "days", "7")
	r.d["a"].Confirm("a", map[string]string{"days": "7"})
	r.speaks()
	if r.d["d"].Confirmed("d", "days") != "7" {
		t.Fatal("d does not have it confirmed")
	}
	r.d["d"] = only("d")
	r.d["d"].Peers["d"].Born = 2
	r.d["d"].Settings["days"] = Datum[string]{V: "90"}
	r.d["z"].Settings["days"] = Datum[string]{V: "90"}
	r.linkTo("z", "d")
	r.linkTo("a", "z")
	r.speaks()
	r.waits("d", "a b d z")
	if a, b := r.d["a"].Confirmed("a", "days"), r.d["b"].Confirmed("b", "days"); a != "7" || b != "7" {
		t.Errorf("a and b had already confirmed it: %q %q", a, b)
	}
	for _, k := range []string{"d", "z"} {
		if v := r.d[k].Confirmed(k, "days"); v != "" {
			t.Errorf("%s would delete without asking, with %s days", k, v)
		}
	}
}

// 0004, R-25: what is confirmed on a machine without a connection does not hold for whoever has
// joined in the meantime, nor for whoever has left and come back.
func TestConfirmOffline(t *testing.T) {
	for _, attempts := range []int{1, 2} {
		for _, ks := range [][2]string{{"a", "b"}, {"b", "a"}} {
			one, two := ks[0], ks[1]
			r := newer(t, "a", "b", "c", "d")
			r.linkTo(one, two)
			r.linkTo(one, "d")
			r.speaks()
			r.d["c"].Adjust("c", "days", "90")
			r.d[one].Adjust(one, "days", "7")
			r.speaks("c")
			// With two offline, c joins, and d leaves, changes its own and comes back.
			r.d["d"].Remove("d", Left, false)
			r.d[one].Merge(r.d["d"])
			r.d["d"] = r.d["d"].Drain("d")
			r.d["d"].Adjust("d", "days", "90")
			r.linkTo(one, "c")
			r.linkTo(one, "d")
			for range attempts {
				r.d[two].Confirm(two, map[string]string{"days": "7"})
			}
			r.speaks()
			for _, k := range []string{"c", "d"} {
				if v := r.d[k].Confirmed(k, "days"); v != "" || r.d[k].Settings["days"].V != "7" {
					t.Errorf("%s confirms %d times: on %s, %q confirmed and %v", two, attempts, k, v, r.d[k].Settings)
				}
			}
		}
	}
}

// 0006, R-16: a setting nobody has changed goes on being so after linking and undoing the link, and
// a person's change wins over one trun makes by itself.
func TestAutomatic(t *testing.T) {
	d := New("a", "a", Card{})
	d.Settings["at_once"], d.Settings["cpu"] = Datum[string]{V: "repo"}, Datum[string]{V: "[85,70]"}
	d.Adjust("a", "cpu", "[60,50]")
	was := d.Snapshot()
	d.Adjust("b", "at_once", "2") // what the link brought
	d.Recover("a", was)
	if x := d.Settings["at_once"]; x.V != "repo" || !x.M.Automatic() {
		t.Errorf("nobody had changed it: %+v", x)
	}
	if x := d.Settings["cpu"]; x.V != "[60,50]" || x.M.Automatic() {
		t.Errorf("somebody had: %+v", x)
	}
	was0 := d.Settings["at_once"]
	d.Move("at_once", Datum[string]{V: "worktree"}, "resource")
	chosen := d.Clone()
	chosen.Adjust("a", "at_once", "repo") // a person chose the same it had
	chosen.Move("at_once", was0, "resource")
	for _, x := range []Datum[string]{d.Settings["at_once"], chosen.Settings["at_once"]} {
		if x.V != "repo" {
			t.Errorf("it was no longer the same: %+v", x)
		}
	}
	o := d.Clone()
	d.Move("at_once", was0, "resource")
	o.Adjust("b", "at_once", "3")
	for _, x := range [][2]*Doc{{d.Clone(), o}, {o.Clone(), d}} {
		if x[0].Merge(x[1]); x[0].Settings["at_once"].V != "3" {
			t.Errorf("the person's wins: %+v", x[0].Settings["at_once"])
		}
	}
	x := Datum[string]{}
	remainAs(&x, Datum[string]{V: "repo"}, Datum[string]{V: "resource"}, "a")
	if x.V != "repo" || !x.M.Automatic() {
		t.Errorf("nobody had chosen either: %+v", x)
	}
	byHand := Datum[string]{V: "2", M: Mark{4, "z"}}
	if remainAs(&x, Datum[string]{V: "repo"}, byHand, "a"); x.V != "repo" || !x.M.Automatic() || !x.M.wins(byHand.M) {
		t.Errorf("linking is not choosing what the group had: %+v", x)
	}
	if remainAs(&x, Datum[string]{V: "repo", M: Mark{1, "a"}}, byHand, "a"); x.V != "repo" || x.M.Automatic() {
		t.Errorf("that one was chosen: %+v", x)
	}

	// An untouched one of an earlier version has not changed anything: the other one leads.
	old, touched := only("a"), only("b")
	old.Settings["at_once"] = Datum[string]{V: "repo"}
	touched.Settings["cleanup.log_ttl_days"] = Datum[string]{V: "9"}
	if k := Leads([]Candidate{{"a", old}, {"b", touched}}, factory); k != "b" {
		t.Errorf("%s leads", k)
	}
	old.Adjust("a", "at_once", "repo")
	if k := Leads([]Candidate{{"a", old}, {"b", touched}}, factory); k != "a" {
		t.Errorf("a chose it: %s leads", k)
	}
}

// 0007, R-22: an earlier version applies no setting at all if it receives one it does not know.
func TestLaterSettings(t *testing.T) {
	d := New("a", "Mac", Card{})
	d.Settings["log_days"] = Datum[string]{V: "7"}
	d.Adjust("a", "every_days", "2")
	b, _ := json.Marshal(d)
	var earlier struct {
		Settings map[string]Datum[string] `json:"settings"`
	}
	if err := json.Unmarshal(b, &earlier); err != nil || len(earlier.Settings) != 1 || earlier.Settings["log_days"].V != "7" {
		t.Errorf("an earlier one sees %+v (%v)", earlier.Settings, err)
	}
	if c := d.Clone(); c.Settings["every_days"] != d.Settings["every_days"] || len(c.Settings) != 2 || len(d.Settings) != 2 {
		t.Errorf("this one, %+v", c.Settings)
	}
	// What an earlier one sends back does not take it away.
	b, _ = json.Marshal(map[string]any{"peers": map[string]any{}, "settings": earlier.Settings})
	back := &Doc{}
	if err := json.Unmarshal(b, back); err != nil {
		t.Fatal(err)
	}
	if d.Merge(back); d.Settings["every_days"].V != "2" {
		t.Errorf("after merging, %+v", d.Settings)
	}
}
