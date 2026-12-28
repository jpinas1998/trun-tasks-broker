package install

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"trun/internal/cliente"
	"trun/internal/config"
	"trun/internal/daemon"
	"trun/internal/entorno"
	"trun/internal/proceso"
	"trun/internal/red"
	"trun/internal/sistema"
	"trun/internal/texto"
	"trun/internal/version"
)

// Doctor checks the installation. It returns 1 only if something prevents running.
func Doctor([]string, bool) int {
	serious := false
	fine := func(what, f string, a ...any) { fmt.Printf("✔ %-14s %s\n", what, fmt.Sprintf(f, a...)) }
	notice := func(what, f string, a ...any) { fmt.Printf("⚠ %-14s %s\n", what, fmt.Sprintf(f, a...)) }
	bad := func(what, f string, a ...any) {
		serious = true
		fmt.Printf("✖ %-14s %s\n", what, fmt.Sprintf(f, a...))
	}

	g, err := config.Load()
	fine("Platform", "%s %s · %s", runtime.GOOS, runtime.GOARCH, cores())
	if err != nil {
		notice("Configuration", "%v (the previous settings still apply)", err)
	} else {
		fine("Configuration", "%d of %d cores for trun · holds back at %.0f %% and goes on below %.0f %%",
			g.CoresBudget(config.Logical()), config.Logical(), g.Admission.CPUHigh, g.Admission.CPULow)
	}
	lim := system.Limiting(g.SO, 100, 2, 0)
	if runtime.GOOS == "linux" && g.SO.LinuxPolicy == "auto" && !system.HasSystemd() {
		notice("OS limit", "there is no user systemd: %s is used", lim.TextLine)
	} else if len(lim.Prefix) > 0 {
		if _, err := exec.LookPath(lim.Prefix[0]); err != nil {
			bad("OS limit", "%s is missing", lim.Prefix[0])
		} else {
			fine("OS limit", "%s with high CPU", lim.TextLine)
		}
	} else {
		notice("OS limit", "disabled")
	}
	var state *daemon.State
	if r, err := client.Ask(daemon.Msg{T: "status"}); err != nil {
		notice("Service", "trund does not answer (%v): jobs run without a queue", err)
	} else {
		fine("Service", "trund %s, PID %d", version.Cuts(r.All.Version), r.All.PID)
		if r.All.Version != version.Full() {
			notice("Service", "it is from another version than this program: run `trun setup`")
		}
		state = r.All
	}
	if p, err := exec.LookPath("git"); err != nil {
		notice("git", "it is not there: it is needed to run on other machines")
	} else {
		fine("git", "%s", p)
	}
	fine("Capabilities", "%s", strings.Join(system.Capabilities(os.Getenv("PATH")), ", "))
	exe, _ := os.Executable()
	if env, err := environ.Load(context.Background(), exe); err != nil {
		notice("Environment", "%v. Jobs from other machines will not find your tools here", err)
	} else {
		var stillMissing []string // what you see in this terminal and a job from another machine would not
		present := system.PresentOnes(process.ValueOf(env, "PATH"))
		for _, c := range system.PresentOnes(os.Getenv("PATH")) {
			if !slices.Contains(present, c) {
				stillMissing = append(stillMissing, c)
			}
		}
		if len(stillMissing) > 0 {
			notice("Environment", "a job from another machine would not find %s: put it in your shell's start-up", strings.Join(stillMissing, ", "))
		} else {
			fine("Environment", "jobs from other machines find the same as your terminal")
		}
	}
	for _, c := range claudeFolders(os.Environ(), true) {
		if h := hookInPlace(c); h != "" {
			fine("Hook", "%s, in %s", h, c)
		} else {
			notice("Hook", "it is not in %s: run `trun setup`", filepath.Join(c, settings))
		}
	}
	c := network.MyAccount(context.Background())
	switch c.Missing {
	case "":
		fine("Tailscale", "this machine is %s; you see %s more from your account", c.Yo.Name, text.Plural(len(c.Peers), "machine", "machines"))
	case network.NeedsInstall:
		notice("Tailscale", "it is not there: it is needed to link other machines")
	case network.NeedsLogin:
		notice("Tailscale", "it is not signed in: it is needed to link other machines")
	case network.NeedsApproval:
		notice("Tailscale", "%s", c.Missing)
	default:
		notice("Tailscale", "it is not running: it is needed to link other machines")
	}
	if state != nil {
		peers(state, g.Network.Port, c.Missing == "", fine, notice)
	}
	if _, err := os.Stat(config.Path("grupo.roto.json")); err == nil {
		notice("Machines", "the list of your machines got damaged and this one started on its own: link it again with `trun link` and delete %s", config.Path("grupo.roto.json"))
	}
	if o := LingerCommand(); o != "" {
		notice("No session", "trun stops when the session closes. To keep it going: %s", o)
	}
	if serious {
		return 1
	}
	return 0
}

func cores() string {
	p, e := system.CoresPE()
	if p == 0 {
		return fmt.Sprintf("%d cores", config.Logical())
	}
	return fmt.Sprintf("%d cores (%d P and %d E)", config.Logical(), p, e)
}

// peers says how the port and the connection with each one are.
func peers(e *daemon.State, port int, hasNetwork bool, fine, notice func(string, string, ...any)) {
	linked := len(e.Machines) > 1
	switch {
	case e.Port != "":
		notice("Port", "%s: the other machines cannot connect to this one, although everything goes on working here. Close it, or set another one in [network] port on all your machines", e.Port)
	case linked:
		fine("Port", "%d, open on every network, only for your machines", port)
	case hasNetwork:
		fine("Port", "%d, open only on Tailscale until you link a machine", port)
	}
	for _, m := range e.Machines {
		if m.Yo {
			continue
		}
		switch m.State {
		case daemon.Down:
			notice(m.Name, "PEER_UNREACHABLE: it answers neither over the Wi-Fi nor over Tailscale. Check whether it is on and whether its firewall lets port %d through", port)
			continue
		case daemon.OtherVersion:
			notice(m.Name, "VERSION_MISMATCH: it has %s trun than this one; run `trun link` again to update the older one", map[bool]string{true: "an older", false: "a newer"}[version.Compare(m.Version, e.Version) < 0])
			continue
		}
		detail := fmt.Sprintf("%s, %d ms", network.Label(m.Network), max(1, int(m.MS+0.5)))
		if m.Network == network.Tailscale {
			if m.Direct {
				detail += ", direct"
			} else if m.Repeater != "" {
				detail += ", over the internet (" + m.Repeater + ")"
			}
		}
		if m.Notice != "" {
			notice(m.Name, "%s. %s", detail, m.Notice)
		} else {
			fine(m.Name, "%s", detail)
		}
	}
}
