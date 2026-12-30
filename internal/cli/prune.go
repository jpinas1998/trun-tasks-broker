package cli

import (
	"fmt"
	"os"
	"strings"
	"time"

	"trun/internal/client"
	"trun/internal/daemon"
	"trun/internal/text"
)

// clean is `trun prune` (0003, R-15; 0007, R-23). It deletes, so a person asks for it; what it would
// delete, anybody.
func clean(a []string, js bool) int {
	dry := false
	for _, x := range a {
		switch x {
		case "--dry-run":
			dry = true
		case "--json":
			js = true
		default:
			return usage("usage: `trun prune [--dry-run [--json]]`")
		}
	}
	if !dry && !client.Person() {
		return onlyPerson("prune")
	}
	gs, err := rubbish()
	if err != nil {
		return failure(err)
	}
	if dry && js {
		return toJSON(gs)
	}
	for _, g := range gs {
		fmt.Print(garbage(g))
	}
	if dry {
		return 0
	}
	body := struct {
		Peers []string           `json:"peers"`
		GB    map[string]float64 `json:"gb"`
	}{GB: map[string]float64{}}
	for _, g := range gs {
		if !g.Asks {
			continue
		}
		fmt.Printf("\n%s: what is installed for other machines takes up %s, and its maximum is %g GB.\n", g.Peer, text.Bytes(g.Bytes), g.MaxGB)
		if rs := asked(g); len(rs) > 0 {
			fmt.Printf("It would delete %s: %s. They are installed again when they are needed.\n", daemon.InWords(rs), daemon.Frees(rs))
		}
		r, ok := query("Keep to that maximum from now on?", "y", "n")
		if !ok {
			return 1
		}
		if r == "y" {
			body.Peers, body.GB[g.Key] = append(body.Peers, g.Key), g.MaxGB
		}
	}
	var r daemon.Cleaned
	if err := client.Action("prune", body, &r); err != nil {
		return failure(err)
	}
	fmt.Print("\nOn this machine, ")
	if len(r.Gone) > 0 {
		fmt.Printf("deleted: %s.", daemon.Summary(r.Gone))
	} else {
		fmt.Print("nothing to delete.")
	}
	if len(r.Others) > 0 {
		fmt.Printf(" %s has been asked for the same.", enumerate(r.Others))
	}
	fmt.Println()
	return 0
}

// rubbish asks each machine what it would delete. The first time it looks at every file.
func rubbish() (gs []daemon.Garbage, err error) {
	slow := time.AfterFunc(2*time.Second, func() { fmt.Fprintln(os.Stderr, "Measuring what is installed on each machine…") })
	defer slow.Stop()
	return gs, client.Action("rubbish", nil, &gs)
}

// asked is what waits for a person on a machine.
func asked(g daemon.Garbage) (rs []daemon.Rubbish) {
	for _, x := range g.Items {
		if x.Asks {
			rs = append(rs, x)
		}
	}
	return rs
}

func garbage(g daemon.Garbage) string {
	var b strings.Builder
	switch {
	case g.Error != "":
		fmt.Fprintf(&b, "%s: %s\n", g.Peer, g.Error)
		return b.String()
	case len(g.Items) == 0:
		fmt.Fprintf(&b, "%s: nothing to delete\n", g.Peer)
		return b.String()
	}
	fmt.Fprintf(&b, "%s: %s\n", g.Peer, daemon.Summary(g.Items))
	wide := 0
	for _, x := range g.Items {
		wide = max(wide, len([]rune(x.Name)))
	}
	for _, x := range g.Items {
		says := ""
		if n := len(x.In); n > 1 || x.Shared && n > 0 {
			says = "  in " + text.Plural(n, "copy", "copies")
		} else if x.Shared {
			says = "  in no copy"
		}
		if x.UpTo {
			says += "  up to that much: uv keeps part of it"
		}
		if x.Asks {
			says += "  waits for a person"
		}
		fmt.Fprintf(&b, "  %-12s  %-*s  %8s  unused for %s%s\n", x.Kind, wide, x.Name, text.Bytes(x.Bytes), unused(time.Since(x.Used)), says)
	}
	return b.String()
}

func unused(d time.Duration) string {
	switch {
	case d < time.Hour:
		return "less than an hour"
	case d < 48*time.Hour:
		return text.Plural(int(d.Hours()), "hour", "hours")
	}
	return fmt.Sprintf("%d days", int(d.Hours())/24)
}

// afterDeps: a lower maximum deletes, so a person confirms it (0007, R-22).
func afterDeps() int {
	gs, err := rubbish()
	if err != nil {
		fmt.Println("It is not known yet what that would delete: nothing extra, until a person confirms it with `trun prune`.")
		return 0
	}
	for _, g := range gs {
		if !g.Self || !g.Asks {
			continue
		}
		if !client.Person() {
			fmt.Println("Nothing extra will be deleted until a person confirms it with `trun prune`.")
			return 0
		}
		rs := asked(g)
		if len(rs) == 0 {
			fmt.Println("Nothing is deleted now, but from today less will be kept.")
		} else {
			fmt.Printf("It will delete %s: %s.\n", daemon.InWords(rs), daemon.Frees(rs))
		}
		r, ok := query("Continue?", "y", "n")
		if !ok {
			fmt.Println("It stays pending: it is confirmed with `trun prune`.")
			return 0
		}
		if err := client.Action("deps", map[string]any{"peer": g.Key, "yes": r == "y", "gb": map[string]float64{g.Key: g.MaxGB}}, nil); err != nil {
			return failure(err)
		}
		if r != "y" {
			fmt.Println("It stays as it was.")
		}
	}
	return 0
}
