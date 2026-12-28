package instalar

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

// Doctor revisa la instalación. Devuelve 1 solo si algo impide ejecutar.
func Doctor([]string, bool) int {
	grave := false
	bien := func(what, f string, a ...any) { fmt.Printf("✔ %-14s %s\n", what, fmt.Sprintf(f, a...)) }
	notice := func(what, f string, a ...any) { fmt.Printf("⚠ %-14s %s\n", what, fmt.Sprintf(f, a...)) }
	mal := func(what, f string, a ...any) { grave = true; fmt.Printf("✖ %-14s %s\n", what, fmt.Sprintf(f, a...)) }

	g, err := config.Cargar()
	bien("Plataforma", "%s %s · %s", runtime.GOOS, runtime.GOARCH, cores())
	if err != nil {
		notice("Configuración", "%v (siguen los ajustes que había)", err)
	} else {
		bien("Configuración", "%d de %d núcleos para trun · frena al %.0f %% y sigue por debajo del %.0f %%",
			g.NucleosPresupuesto(config.Logicos()), config.Logicos(), g.Admision.CPUHigh, g.Admision.CPULow)
	}
	lim := sistema.Limitar(g.SO, 100, 2, 0)
	if runtime.GOOS == "linux" && g.SO.LinuxPolitica == "auto" && !sistema.HaySystemd() {
		notice("Límite del SO", "no hay systemd de usuario: se usa %s", lim.Texto)
	} else if len(lim.Prefijo) > 0 {
		if _, err := exec.LookPath(lim.Prefijo[0]); err != nil {
			mal("Límite del SO", "falta %s", lim.Prefijo[0])
		} else {
			bien("Límite del SO", "%s con la CPU alta", lim.Texto)
		}
	} else {
		notice("Límite del SO", "desactivado")
	}
	var estado *daemon.Estado
	if r, err := cliente.Consultar(daemon.Mensaje{T: "status"}); err != nil {
		notice("Servicio", "trund no responde (%v): los trabajos se ejecutan sin cola", err)
	} else {
		bien("Servicio", "trund %s, PID %d", version.Corta(r.Todo.Version), r.Todo.PID)
		if r.Todo.Version != version.Completa() {
			notice("Servicio", "es de otra versión que este programa: ejecuta `trun setup`")
		}
		estado = r.Todo
	}
	if p, err := exec.LookPath("git"); err != nil {
		notice("git", "no está: hace falta para ejecutar en otros equipos")
	} else {
		bien("git", "%s", p)
	}
	bien("Capacidades", "%s", strings.Join(sistema.Capabilities(os.Getenv("PATH")), ", "))
	exe, _ := os.Executable()
	if env, err := entorno.Leer(context.Background(), exe); err != nil {
		notice("Entorno", "%v. Los trabajos de otros equipos no encontrarán aquí tus herramientas", err)
	} else {
		var faltan []string // lo que tú ves en este terminal y un trabajo de otro equipo no vería
		present := sistema.Presentes(proceso.Valor(env, "PATH"))
		for _, c := range sistema.Presentes(os.Getenv("PATH")) {
			if !slices.Contains(present, c) {
				faltan = append(faltan, c)
			}
		}
		if len(faltan) > 0 {
			notice("Entorno", "un trabajo de otro equipo no encontraría %s: ponlo en el arranque de tu shell", strings.Join(faltan, ", "))
		} else {
			bien("Entorno", "los trabajos de otros equipos encuentran lo mismo que tu terminal")
		}
	}
	for _, c := range carpetasClaude(os.Environ(), true) {
		if h := hookPuesto(c); h != "" {
			bien("Hook", "%s, en %s", h, c)
		} else {
			notice("Hook", "no está en %s: ejecuta `trun setup`", filepath.Join(c, ajustes))
		}
	}
	c := red.MiCuenta(context.Background())
	switch c.Missing {
	case "":
		bien("Tailscale", "este equipo es %s; ves %s más de tu cuenta", c.Yo.Name, texto.Plural(len(c.Equipos), "equipo", "equipos"))
	case red.FaltaInstalar:
		notice("Tailscale", "no está: hace falta para vincular otros equipos")
	case red.FaltaSesion:
		notice("Tailscale", "no tiene la sesión iniciada: hace falta para vincular otros equipos")
	case red.FaltaAprobar:
		notice("Tailscale", "%s", c.Missing)
	default:
		notice("Tailscale", "no está en marcha: hace falta para vincular otros equipos")
	}
	if estado != nil {
		equipos(estado, g.Red.Puerto, c.Missing == "", bien, notice)
	}
	if _, err := os.Stat(config.Ruta("grupo.roto.json")); err == nil {
		notice("Equipos", "la lista de tus equipos se estropeó y este empezó solo: vuelve a vincularlo con `trun link` y borra %s", config.Ruta("grupo.roto.json"))
	}
	if o := OrdenLinger(); o != "" {
		notice("Sin sesión", "trun se para al cerrar la sesión. Para que siga: %s", o)
	}
	if grave {
		return 1
	}
	return 0
}

func cores() string {
	p, e := sistema.NucleosPE()
	if p == 0 {
		return fmt.Sprintf("%d núcleos", config.Logicos())
	}
	return fmt.Sprintf("%d núcleos (%d P y %d E)", config.Logicos(), p, e)
}

// equipos dice cómo está el puerto y la conexión con cada uno.
func equipos(e *daemon.Estado, puerto int, hayRed bool, bien, notice func(string, string, ...any)) {
	vinculados := len(e.Machines) > 1
	switch {
	case e.Puerto != "":
		notice("Puerto", "%s: los demás equipos no pueden conectar con este, aunque aquí todo sigue funcionando. Ciérralo, o pon otro en [red] puerto en todos tus equipos", e.Puerto)
	case vinculados:
		bien("Puerto", "%d, abierto en todas las redes, solo para tus equipos", puerto)
	case hayRed:
		bien("Puerto", "%d, abierto solo en Tailscale hasta que vincules un equipo", puerto)
	}
	for _, m := range e.Machines {
		if m.Yo {
			continue
		}
		switch m.Estado {
		case daemon.Caida:
			notice(m.Name, "PEER_UNREACHABLE: no contesta por la wifi ni por Tailscale. Mira si está encendido y si su cortafuegos deja pasar el puerto %d", puerto)
			continue
		case daemon.OtraVersion:
			notice(m.Name, "VERSION_MISMATCH: lleva un trun más %s que este; repite `trun link` para actualizar el más viejo", map[bool]string{true: "viejo", false: "nuevo"}[version.Comparar(m.Version, e.Version) < 0])
			continue
		}
		detalle := fmt.Sprintf("%s, %d ms", m.Red, max(1, int(m.MS+0.5)))
		if m.Red == red.Tailscale {
			if m.Directo {
				detalle += ", directo"
			} else if m.Repetidor != "" {
				detalle += ", por internet (" + m.Repetidor + ")"
			}
		}
		if m.Notice != "" {
			notice(m.Name, "%s. %s", detalle, m.Notice)
		} else {
			bien(m.Name, "%s", detalle)
		}
	}
}
