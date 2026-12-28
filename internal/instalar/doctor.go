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
	fine("Plataforma", "%s %s · %s", runtime.GOOS, runtime.GOARCH, cores())
	if err != nil {
		notice("Configuración", "%v (siguen los ajustes que había)", err)
	} else {
		fine("Configuración", "%d de %d núcleos para trun · frena al %.0f %% y sigue por debajo del %.0f %%",
			g.CoresBudget(config.Logical()), config.Logical(), g.Admission.CPUHigh, g.Admission.CPULow)
	}
	lim := system.Limiting(g.SO, 100, 2, 0)
	if runtime.GOOS == "linux" && g.SO.LinuxPolicy == "auto" && !system.HasSystemd() {
		notice("Límite del SO", "no hay systemd de usuario: se usa %s", lim.TextLine)
	} else if len(lim.Prefix) > 0 {
		if _, err := exec.LookPath(lim.Prefix[0]); err != nil {
			bad("Límite del SO", "falta %s", lim.Prefix[0])
		} else {
			fine("Límite del SO", "%s con la CPU alta", lim.TextLine)
		}
	} else {
		notice("Límite del SO", "desactivado")
	}
	var state *daemon.State
	if r, err := client.Ask(daemon.Msg{T: "status"}); err != nil {
		notice("Servicio", "trund no responde (%v): los trabajos se ejecutan sin cola", err)
	} else {
		fine("Servicio", "trund %s, PID %d", version.Cuts(r.All.Version), r.All.PID)
		if r.All.Version != version.Full() {
			notice("Servicio", "es de otra versión que este programa: ejecuta `trun setup`")
		}
		state = r.All
	}
	if p, err := exec.LookPath("git"); err != nil {
		notice("git", "no está: hace falta para ejecutar en otros equipos")
	} else {
		fine("git", "%s", p)
	}
	fine("Capacidades", "%s", strings.Join(system.Capabilities(os.Getenv("PATH")), ", "))
	exe, _ := os.Executable()
	if env, err := environ.Load(context.Background(), exe); err != nil {
		notice("Entorno", "%v. Los trabajos de otros equipos no encontrarán aquí tus herramientas", err)
	} else {
		var stillMissing []string // what you see in this terminal and a job from another machine would not
		present := system.PresentOnes(process.ValueOf(env, "PATH"))
		for _, c := range system.PresentOnes(os.Getenv("PATH")) {
			if !slices.Contains(present, c) {
				stillMissing = append(stillMissing, c)
			}
		}
		if len(stillMissing) > 0 {
			notice("Entorno", "un trabajo de otro equipo no encontraría %s: ponlo en el arranque de tu shell", strings.Join(stillMissing, ", "))
		} else {
			fine("Entorno", "los trabajos de otros equipos encuentran lo mismo que tu terminal")
		}
	}
	for _, c := range claudeFolders(os.Environ(), true) {
		if h := hookInPlace(c); h != "" {
			fine("Hook", "%s, en %s", h, c)
		} else {
			notice("Hook", "no está en %s: ejecuta `trun setup`", filepath.Join(c, settings))
		}
	}
	c := network.MyAccount(context.Background())
	switch c.Missing {
	case "":
		fine("Tailscale", "este equipo es %s; ves %s más de tu cuenta", c.Yo.Name, text.Plural(len(c.Peers), "equipo", "equipos"))
	case network.NeedsInstall:
		notice("Tailscale", "no está: hace falta para vincular otros equipos")
	case network.NeedsLogin:
		notice("Tailscale", "no tiene la sesión iniciada: hace falta para vincular otros equipos")
	case network.NeedsApproval:
		notice("Tailscale", "%s", c.Missing)
	default:
		notice("Tailscale", "no está en marcha: hace falta para vincular otros equipos")
	}
	if state != nil {
		peers(state, g.Network.Port, c.Missing == "", fine, notice)
	}
	if _, err := os.Stat(config.Path("grupo.roto.json")); err == nil {
		notice("Equipos", "la lista de tus equipos se estropeó y este empezó solo: vuelve a vincularlo con `trun link` y borra %s", config.Path("grupo.roto.json"))
	}
	if o := LingerCommand(); o != "" {
		notice("Sin sesión", "trun se para al cerrar la sesión. Para que siga: %s", o)
	}
	if serious {
		return 1
	}
	return 0
}

func cores() string {
	p, e := system.CoresPE()
	if p == 0 {
		return fmt.Sprintf("%d núcleos", config.Logical())
	}
	return fmt.Sprintf("%d núcleos (%d P y %d E)", config.Logical(), p, e)
}

// peers says how the port and the connection with each one are.
func peers(e *daemon.State, port int, hasNetwork bool, fine, notice func(string, string, ...any)) {
	linked := len(e.Machines) > 1
	switch {
	case e.Port != "":
		notice("Puerto", "%s: los demás equipos no pueden conectar con este, aunque aquí todo sigue funcionando. Ciérralo, o pon otro en [red] puerto en todos tus equipos", e.Port)
	case linked:
		fine("Puerto", "%d, abierto en todas las redes, solo para tus equipos", port)
	case hasNetwork:
		fine("Puerto", "%d, abierto solo en Tailscale hasta que vincules un equipo", port)
	}
	for _, m := range e.Machines {
		if m.Yo {
			continue
		}
		switch m.State {
		case daemon.Down:
			notice(m.Name, "PEER_UNREACHABLE: no contesta por la wifi ni por Tailscale. Mira si está encendido y si su cortafuegos deja pasar el puerto %d", port)
			continue
		case daemon.OtherVersion:
			notice(m.Name, "VERSION_MISMATCH: lleva un trun más %s que este; repite `trun link` para actualizar el más viejo", map[bool]string{true: "viejo", false: "nuevo"}[version.Compare(m.Version, e.Version) < 0])
			continue
		}
		detail := fmt.Sprintf("%s, %d ms", m.Network, max(1, int(m.MS+0.5)))
		if m.Network == network.Tailscale {
			if m.Direct {
				detail += ", directo"
			} else if m.Repeater != "" {
				detail += ", por internet (" + m.Repeater + ")"
			}
		}
		if m.Notice != "" {
			notice(m.Name, "%s. %s", detail, m.Notice)
		} else {
			fine(m.Name, "%s", detail)
		}
	}
}
