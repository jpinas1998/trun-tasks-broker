package cli

import (
	"fmt"
	"os"
	"strings"

	"trun/core/client"
	"trun/core/commands"
	"trun/core/daemon"
	"trun/core/environ"
	"trun/core/group"
	"trun/core/remote"
	"trun/core/text"
)

// order is `trun order [machine…] [--free]` (0003, R-1).
func order(c commands.Call) int {
	if len(c.Args) > 0 || c.Has("--free") {
		mode := group.InOrder
		if c.Has("--free") {
			mode = group.ToFreest
		}
		if err := client.Action("order", map[string]any{"peers": c.Args, "mode": mode}, nil); err != nil { // without machines, it only changes the mode
			return failure(err)
		}
	}
	e, err := snapshot()
	if err != nil {
		return failure(err)
	}
	if c.JSON {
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
		return "This is the only machine. A person can link another one with `trun link`, and choose the order here."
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
func use(yes bool) func(commands.Call) int {
	return func(c commands.Call) int {
		a := c.Args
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
func unstick(c commands.Call) int {
	a, n := c.Args, 0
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

// cancelJob accepts a job of this machine (12) or of another (NucBox/12).
func cancelJob(c commands.Call) int {
	host, id, err := jobOf(c)
	if err != nil {
		return wrong(err)
	}
	if _, err := client.Ask(daemon.Msg{T: "cancel", ID: id, Host: host}); err != nil {
		return failure(err)
	}
	if host != "" {
		host += "/"
	}
	fmt.Printf("%s#%d: cancellation sent.\n", host, id)
	return 0
}

// executor is the internal command trund runs a job from another machine with.
func executor(commands.Call) int {
	if err := remote.Execute(os.Stdin, os.Stdout, client.Around); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func readEnviron(c commands.Call) int {
	if len(c.Args) != 1 {
		return commands.ExitUsage
	}
	if err := environ.WriteFile(c.Args[0]); err != nil {
		return 1
	}
	return 0
}
