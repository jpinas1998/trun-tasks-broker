package cli

import (
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"trun/internal/cliente"
	"trun/internal/daemon"
	_ "trun/internal/panel" // the screens trund serves
	"trun/internal/texto"
)

// openPanel is `trun panel` (0004, R-1): only for a person, with a code that is good once and
// for half a minute.
func openPanel(a []string, _ bool) int {
	if len(a) > 0 {
		return usage("`trun panel` takes no arguments")
	}
	if !client.Person() {
		return onlyPerson("panel")
	}
	var dir string
	if err := client.Action("panel", nil, &dir); err != nil {
		return failure(err)
	}
	opens := "xdg-open"
	if runtime.GOOS == "darwin" {
		opens = "open"
	}
	c := exec.Command(opens, dir)
	if err := c.Start(); err == nil {
		end := make(chan error, 1)
		go func() { end <- c.Wait() }()
		select {
		case err = <-end:
		case <-time.After(2 * time.Second): // it keeps opening it
		}
		if err == nil {
			fmt.Println("Panel opened in the browser.")
			fmt.Println(color(dim, "If you cannot see it, open this address on this machine within half a minute: "+dir))
			return 0
		}
	}
	fmt.Println("Open this address in this machine's browser, within half a minute:")
	fmt.Println(dir)
	return 0
}

// afterCleanup: keeping fewer days deletes, so a person confirms it (0004, R-25). Until then it
// goes on cleaning as before.
func afterCleanup() int {
	var s daemon.SurplusOnes
	if err := client.Action("surplus", nil, &s); err != nil || !s.Removal {
		return 0
	}
	if !client.Person() {
		fmt.Println("Nothing extra will be deleted until a person confirms it in Settings, in the panel.")
		return 0
	}
	var what []string
	if s.Outputs > 0 {
		what = append(what, text.Plural(s.Outputs, "output", "outputs"))
	}
	if s.Copies > 0 {
		what = append(what, text.Plural(s.Copies, "copy of your code", "copies of your code"))
	}
	if len(what) == 0 {
		fmt.Println("Nothing is deleted now, but from today less time will be kept.")
	} else {
		fmt.Printf("%s%s will be deleted.\n", strings.Join(what, " and "), map[bool]string{true: fmt.Sprintf(" on %d machines", s.Peers)}[s.Peers > 1])
	}
	if len(s.Without) > 0 {
		fmt.Printf("Offline now, they will do it when they come back: %s.\n", enumerate(s.Without))
	}
	r, ok := query("Continue?", "y", "n")
	if !ok {
		fmt.Println("It stays pending: it is confirmed in Settings, in the panel.")
		return 0
	}
	if err := client.Action("cleanup", map[string]any{"yes": r == "y", "days": s.Days}, nil); err != nil {
		return failure(err)
	}
	if r != "y" {
		fmt.Println("It stays as it was.")
	}
	return 0
}
