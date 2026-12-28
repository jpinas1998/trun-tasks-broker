package cli

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"trun/internal/client"
	"trun/internal/daemon"
	"trun/internal/environ"
	"trun/internal/group"
	"trun/internal/remote"
	"trun/internal/text"
)

// order is `trun order [machine…] [--free]` (0003, R-1).
func order(a []string, js bool) int {
	freePort := slices.Contains(a, "--free")
	ns := slices.DeleteFunc(slices.Clone(a), func(s string) bool { return s == "--free" })
	for _, n := range ns {
		if strings.HasPrefix(n, "-") {
			return usage("usage: `trun order [machine…] [--free]`")
		}
	}
	if len(a) > 0 {
		mode := group.InOrder
		if freePort {
			mode = group.ToFreest
		}
		var peers []string // nil: it only changes the mode
		if len(ns) > 0 {
			peers = ns
		}
		if err := client.Action("order", map[string]any{"peers": peers, "mode": mode}, nil); err != nil {
			return failure(err)
		}
	}
	e, err := snapshot()
	if err != nil {
		return failure(err)
	}
	if js {
		var r []string
		for _, m := range e.Machines {
			r = append(r, m.Name)
		}
		return toJSON(map[string]any{"mode": e.Mode, "peers": r})
	}
	fmt.Println(orderText(e))
	return 0
}

func orderText(e *daemon.State) string {
	if len(e.Machines) < 2 {
		return "This is the only machine. Link another one with `trun link` and choose the order here."
	}
	var b strings.Builder
	if e.Mode == group.ToFreest {
		b.WriteString("Each job goes to the most idle machine. If they tie, in this order:\n")
	} else {
		b.WriteString("Each job goes to the first one with room:\n")
	}
	for i, m := range e.Machines {
		b.WriteString(fmt.Sprintf("  %d. %s", i+1, m.Name))
		if t := stateText(m); t != "" {
			b.WriteString("  " + color(dim, t))
		}
		b.WriteString("\n")
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// use is `trun drain` and `trun undrain` (R-5).
func use(yes bool) func([]string, bool) int {
	return func(a []string, _ bool) int {
		if len(a) != 1 {
			return usage("usage: `trun " + map[bool]string{true: "undrain", false: "drain"}[yes] + " <machine>`")
		}
		if err := client.Action("use", map[string]any{"peer": a[0], "yes": yes}, nil); err != nil {
			return failure(err)
		}
		if yes {
			fmt.Printf("\"%s\" takes jobs again.\n", a[0])
		} else {
			fmt.Printf("\"%s\" stops taking jobs. What it has running finishes, and it can go on sending its own.\n", a[0])
		}
		return 0
	}
}

// unstick is `trun unlock <machine>` (RF-56).
func unstick(a []string, _ bool) int {
	if len(a) != 1 {
		return usage("usage: `trun unlock <machine>`")
	}
	var n int
	if err := client.Action("release", map[string]any{"peer": a[0]}, &n); err != nil {
		return failure(err)
	}
	if n == 0 {
		fmt.Printf("Nothing was stuck with \"%s\" on this machine. It has been asked to release whatever it does not recognise.\n", a[0])
	} else {
		fmt.Printf("%s with \"%s\".\n", text.Plural(n, "reservation released", "reservations released"), a[0])
	}
	return 0
}

// clean is `trun prune` (R-15). It deletes, so a person asks for it.
func clean([]string, bool) int {
	if !client.Person() {
		return onlyPerson("prune")
	}
	var r daemon.Cleaned
	if err := client.Action("prune", nil, &r); err != nil {
		return failure(err)
	}
	fmt.Printf("%s on this machine.", text.Plural(r.Here, "copy deleted", "copies deleted"))
	if len(r.Others) > 0 {
		fmt.Printf(" %s has been asked for the same.", enumerate(r.Others))
	}
	fmt.Println()
	return 0
}

// cancelJob accepts a job of this machine (12) or of another (NucBox/12).
func cancelJob(a []string, _ bool) int {
	if len(a) == 0 {
		return usage("the job number is missing")
	}
	host, num, ok := strings.Cut(a[0], "/")
	if !ok {
		host, num = "", a[0]
	}
	id, err := strconv.Atoi(strings.TrimPrefix(num, "#"))
	if err != nil {
		return usage(fmt.Sprintf("%q is not a job number", a[0]))
	}
	if _, err := client.Ask(daemon.Msg{T: "cancel", ID: id, Host: host}); err != nil {
		return failure(err)
	}
	fmt.Printf("#%d: cancellation sent.\n", id)
	return 0
}

// executor is the internal command trund runs a job from another machine with.
func executor([]string, bool) int {
	if err := remote.Execute(os.Stdin, os.Stdout, client.Around); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func readEnviron(a []string, _ bool) int {
	if len(a) != 1 {
		return client.ExitUsage
	}
	if err := environ.WriteFile(a[0]); err != nil {
		return 1
	}
	return 0
}
