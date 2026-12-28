package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"

	"trun/internal/cliente"
	"trun/internal/config"
	"trun/internal/daemon"
	"trun/internal/red"
	"trun/internal/texto"
	"trun/internal/vincular"
)

func onlyPerson(what string) int {
	fmt.Fprintf(os.Stderr, "trun: only a person can do %s: run `trun %s` yourself in a terminal, or do it in the panel.\n", what, what)
	return client.ExitUsage
}

func situation(v link.Neighbour) string {
	s := map[string]string{
		link.InWifi: "on your same Wi-Fi", link.InTailscale: "over Tailscale", link.NoTrun: "has no trun yet",
		link.Off: "off", link.Linked: "already linked", link.NoReply: "does not answer: check its firewall",
		link.TooOld: "its trun is too old: install it again", link.Closed: "does not accept: it has to be linked from there",
	}[v.State]
	if len(v.WithNotice) > 0 && v.CanBe() {
		s += ", with " + enumerate(v.WithNotice)
	}
	return s
}

func enumerate(s []string) string {
	if len(s) < 2 {
		return strings.Join(s, "")
	}
	return strings.Join(s[:len(s)-1], ", ") + " and " + s[len(s)-1]
}

// linkPeers is `trun link` (0002, R-4 to R-12).
func linkPeers(a []string, _ bool) int {
	if len(a) > 0 {
		return usage("`trun link` takes no arguments: machines are chosen from the list")
	}
	if !client.Person() {
		return onlyPerson("link")
	}
	fmt.Print(color(dim, "Looking for your machines…"))
	var vs daemon.Neighbours
	err := client.Action("vecinos", nil, &vs)
	fmt.Print("\r\x1b[K")
	if err != nil {
		return failure(err)
	}
	if vs.Missing != "" {
		fmt.Println(vs.Missing + " Then run `trun link` again.")
		return 1
	}
	if n := updateOld(); n >= 0 {
		return n
	}
	if len(vs.Peers) == 0 {
		fmt.Println("This machine is the only one in your Tailscale account. Sign in with the same account on the other one and run `trun link` again.")
		return 1
	}
	ids, ok := choosePeers(vs.Peers)
	if !ok {
		fmt.Println("Nothing has been changed.")
		return 0
	}
	if ids == nil {
		return 1
	}
	var p daemon.Previous
	if err := client.Action("previo", daemon.Choice{IDs: ids}, &p); err != nil {
		return failure(err)
	}
	fmt.Printf("\nThese will be together: %s.\n", enumerate(p.Peers))
	if len(p.Changes) > 0 {
		fmt.Println("There are two equal names: " + renames(p.Changes) + ".")
	}
	if len(p.Away) > 0 {
		fmt.Printf("%s will not join: it was unlinked from another of your machines. To bring it back, link it afterwards.\n", enumerate(p.Away))
	}
	fmt.Printf("The order and the settings will be those of \"%s\".\n", p.SettingsOf)
	fmt.Println(color(dim, permissions))
	if r, ok := query("Link them?", "y", "n"); !ok || r != "y" {
		fmt.Println("Nothing has been changed.")
		return 0
	}
	fmt.Println()
	ctx, end := signal.NotifyContext(context.Background(), os.Interrupt)
	defer end()
	steps := map[string]link.Step{}
	var order []string
	names := map[string]string{}
	for _, v := range vs.Peers {
		names[v.ID] = v.Name
	}
	for _, id := range ids {
		steps[id] = link.Step{ID: id, Name: names[id], Phase: link.PhaseConnecting}
		order = append(order, id)
	}
	var l canvas
	paint := func() {
		var b strings.Builder
		for _, id := range order {
			b.WriteString(stepLine(steps[id]) + "\n")
		}
		l.paint(b.String())
	}
	paint()
	rs, err := client.Link(ctx, ids, func(p link.Step) { steps[p.ID] = p; paint() })
	if errors.Is(err, context.Canceled) {
		fmt.Println("Cancelled. The ones that had already finished stay linked.")
		return 130
	}
	if err != nil {
		return failure(err)
	}
	bad, different := 0, false
	for _, r := range rs {
		steps[r.ID] = r
		if r.Phase == link.PhaseFailed {
			bad++
		}
		different = different || r.Different
	}
	paint()
	for _, r := range rs {
		if r.Detail != "" {
			fmt.Println(color(red, "× ") + upperFirst(r.Detail) + ".")
		}
		if r.Notice != "" {
			fmt.Println(color(amber, "! ") + r.Name + ": " + r.Notice)
		}
	}
	if different {
		fmt.Println(color(amber, "! ") + "They do not have the same version of trun: run `trun link` again to update the older one.")
	}
	if bad == len(rs) {
		return 1
	}
	if e, err := snapshot(); err == nil {
		n := 0
		for _, m := range e.Machines {
			if m.State != daemon.Down {
				n += m.Budget
			}
		}
		fmt.Printf("\n%s%s\n", color(bold, "They now work together. "), color(dim, fmt.Sprintf("%d cores across your %d machines.", n, len(e.Machines))))
	}
	var without []string
	for _, v := range vs.Peers {
		if v.State == link.NoTrun {
			without = append(without, v.Name)
		}
	}
	if len(without) > 0 {
		fmt.Printf("\n%s still %s no trun. ", enumerate(without), map[bool]string{true: "have", false: "has"}[len(without) > 1])
		howToInstall()
	}
	if bad > 0 {
		return 1
	}
	return 0
}

func upperFirst(s string) string {
	r := []rune(s)
	if len(r) > 0 {
		r[0] = []rune(strings.ToUpper(string(r[0])))[0]
	}
	return string(r)
}

func renames(c map[string]string) string {
	var r []string
	for de, a := range c {
		r = append(r, fmt.Sprintf("\"%s\" is now called \"%s\"", de, a))
	}
	slices.Sort(r)
	return enumerate(r)
}

func stepLine(p link.Step) string {
	switch p.Phase {
	case link.PhaseDone:
		what := "vinculado"
		if p.Network != "" {
			what = fmt.Sprintf("%s, %d ms", network.Label(p.Network), p.MS)
		}
		return color(green, "✓ ") + fmt.Sprintf("%-20s ", p.Name) + color(dim, what)
	case link.PhaseFailed:
		return color(red, "× ") + fmt.Sprintf("%-20s ", p.Name) + color(dim, "it has not been linked")
	case link.PhaseWaiting:
		return "· " + fmt.Sprintf("%-20s ", p.Name) + color(amber, "Accept it on that machine: type `trun` there or open its panel")
	case link.PhaseTrying:
		return "· " + fmt.Sprintf("%-20s ", p.Name) + color(dim, "testing the connection…")
	case link.PhaseLinking:
		return "· " + fmt.Sprintf("%-20s ", p.Name) + color(dim, "linking…")
	}
	return "· " + fmt.Sprintf("%-20s ", p.Name) + color(dim, "connecting…")
}

// choosePeers shows the list and lets the person tick. ok is false if it is cancelled; nil, if
// there is none that can be linked.
func choosePeers(vs []link.Neighbour) (ids []string, ok bool) {
	width := 0
	var free []int
	for i, v := range vs {
		width = max(width, len([]rune(v.Name)))
		if v.CanBe() {
			free = append(free, i)
		}
	}
	row := func(mark string, v link.Neighbour) string {
		return fmt.Sprintf("%s%-*s  ", mark, width, v.Name) + color(dim, situation(v))
	}
	noTrun := slices.ContainsFunc(vs, func(v link.Neighbour) bool { return v.State == link.NoTrun })
	if len(free) == 0 {
		for _, v := range vs {
			fmt.Println(row("  ", v))
		}
		fmt.Println()
		if noTrun {
			howToInstall()
		} else {
			fmt.Println("There is none that can be linked right now.")
		}
		return nil, true
	}
	t, err := openKeyboard()
	if err != nil {
		failure(err)
		return nil, true
	}
	defer t.shut()
	markedOnes := map[int]bool{}
	for _, i := range free {
		markedOnes[i] = true
	}
	var l canvas
	sel := 0
	notice := ""
	for {
		var b strings.Builder
		b.WriteString(color(bold, "Which machines shall we link?") + "\n")
		for i, v := range vs {
			if !v.CanBe() {
				b.WriteString(color(offC, fmt.Sprintf("    %-*s  %s", width, v.Name, situation(v))) + "\n")
				continue
			}
			m := "  "
			if free[sel] == i {
				m = "› "
			}
			if markedOnes[i] {
				m += "■ "
			} else {
				m += "□ "
			}
			b.WriteString(row(m, v) + "\n")
		}
		b.WriteString(color(dim, "  Space to tick, Enter to continue, Esc to leave") + "\n")
		if notice != "" {
			b.WriteString(color(amber, "  "+notice) + "\n")
		}
		l.paint(b.String())
		k, _ := t.read(0)
		notice = ""
		switch k {
		case upKey:
			sel = (sel + len(free) - 1) % len(free)
		case downKey:
			sel = (sel + 1) % len(free)
		case space:
			markedOnes[free[sel]] = !markedOnes[free[sel]]
		case leave:
			return nil, false
		case intro:
			for _, i := range free {
				if markedOnes[i] {
					ids = append(ids, vs[i].ID)
				}
			}
			if len(ids) > 0 {
				return ids, true
			}
			notice = "Tick at least one."
		}
	}
}

// howToInstall gives the line that gets pasted on the other machine (R-1).
func howToInstall() {
	l := installLine()
	if l == "" {
		return
	}
	fmt.Printf("To put trun on another Mac or Linux machine, paste this in its terminal and run `trun link` again:\n\n  %s\n\n", l)
}

func installLine() string {
	g, _ := config.Load()
	return network.InstallLine(context.Background(), g.Network.Port)
}

// updateOld: repeating `trun link` updates the machine that has another version (R-13). It
// returns -1 if there was nothing to do.
func updateOld() int {
	e, err := snapshot()
	if err != nil {
		return failure(err)
	}
	var ns []string
	var ks []string
	for _, m := range e.Machines {
		if m.State == daemon.OtherVersion {
			ns, ks = append(ns, m.Name), append(ks, m.Key)
		}
	}
	if len(ks) == 0 {
		return -1
	}
	fmt.Printf("%s %s not have the same version of trun as this machine.\n", enumerate(ns), map[bool]string{true: "do", false: "does"}[len(ns) > 1])
	fmt.Println(color(dim, "The older one of each pair is updated when it finishes what it has running."))
	r, ok := query("Continue?", "y", "n")
	if !ok {
		return 0
	}
	if r != "y" {
		return -1
	}
	for _, k := range ks {
		if err := client.Action("actualizar", map[string]any{"equipo": k}, nil); err != nil {
			return failure(err)
		}
	}
	fmt.Print("Updating…")
	for t0 := time.Now(); time.Since(t0) < 3*time.Minute; time.Sleep(time.Second) {
		if e, err = snapshot(); err != nil {
			continue
		}
		for _, m := range e.Machines {
			if slices.Contains(ks, m.Key) && m.State == daemon.OtherVersion && strings.HasPrefix(m.Notice, "could not") {
				fmt.Printf("\r\x1b[K%s%s: %s.\n", color(red, "× "), m.Name, m.Notice)
				return 1
			}
		}
		if !slices.ContainsFunc(e.Machines, func(m daemon.MachineState) bool {
			return slices.Contains(ks, m.Key) && m.State != daemon.OnlineState && m.State != daemon.HeldBack && m.State != daemon.SwitchedOff
		}) {
			fmt.Println("\r\x1b[K" + color(green, "✓ ") + "They all have the same version.")
			return 0
		}
	}
	fmt.Println("\r\x1b[KStill pending: it will update on its own when it finishes what it has running.")
	return 0
}

// unlink is `trun unlink <machine>` (R-16).
func unlink(a []string, _ bool) int {
	if len(a) != 1 || a[0] == "" {
		return usage("usage: `trun unlink <machine>`")
	}
	if !client.Person() {
		return onlyPerson("unlink")
	}
	e, err := snapshot()
	if err != nil {
		return failure(err)
	}
	i := slices.IndexFunc(e.Machines, func(m daemon.MachineState) bool { return strings.EqualFold(m.Name, a[0]) })
	if i < 0 {
		var ns []string
		for _, m := range e.Machines {
			ns = append(ns, m.Name)
		}
		return failure(fmt.Errorf("there is no machine called %q; there are: %s", a[0], strings.Join(ns, ", ")))
	}
	if len(e.Machines) < 2 {
		fmt.Println("This machine is not linked to any other.")
		return 0
	}
	m := e.Machines[i]
	if m.Yo {
		fmt.Printf("\"%s\" is this machine: it will leave the group and stay on its own, with its settings. The others stay together.\n", m.Name)
	} else {
		fmt.Printf("\"%s\" is removed from all your machines and will not be able to connect again until you link it again.\n", m.Name)
	}
	// What runs on it for others and what it has running on others is cut off.
	var en []string
	for _, x := range e.Machines {
		for _, c := range x.RunningJobs {
			if x.State != daemon.Down && (x.Key == m.Key) != (c.Origin == m.Key) {
				en = append(en, fmt.Sprintf("%s from %s", c.Runner, c.Repo))
			}
		}
	}
	if len(en) > 0 {
		fmt.Printf("It has %s running that will be cut off: %s.\n", text.Plural(len(en), "job", "jobs"), enumerate(en))
	}
	erase := false
	if !m.Yo {
		r, ok := query("Shall I also delete the copies of your code it has?", "y", "n")
		if !ok {
			return 130
		}
		erase = r == "y"
	}
	if r, ok := query("Continue?", "y", "n"); !ok || r != "y" {
		fmt.Println("Nothing has been changed.")
		return 0
	}
	if err := client.Action("desvincular", map[string]any{"equipo": m.Key, "borrar": erase}, nil); err != nil {
		return failure(err)
	}
	if m.Yo {
		fmt.Println("This machine is no longer in the group.")
	} else if m.State == daemon.Down {
		fmt.Printf("Unlinked. \"%s\" is offline: it will find out when it comes back.\n", m.Name)
	} else {
		fmt.Println("Unlinked.")
	}
	return 0
}
