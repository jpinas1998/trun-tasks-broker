// Package sistema agrupa lo que depende de la máquina: medición de CPU, límites
// del sistema operativo (RF-24, RF-25) y capacidades.
package sistema

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"

	"trun/internal/config"
)

// Nombre de esta máquina, corto y en minúsculas.
func Nombre() string {
	h, _ := os.Hostname()
	h, _, _ = strings.Cut(strings.ToLower(h), ".")
	if h == "" {
		return "local"
	}
	return h
}

// CPU mide el uso total como media de la última ventana.
type CPU struct {
	muestras []muestra
	Ventana  time.Duration
}

type muestra struct {
	t            time.Time
	total, libre float64
}

// Medir devuelve el % de CPU total de la ventana; -1 si aún no hay datos.
func (c *CPU) Medir() float64 {
	// Núcleo a núcleo: el contador total de macOS a veces se repite durante un
	// segundo entero (medido), y parecería que no hay carga.
	ts, err := cpu.Times(true)
	if err != nil || len(ts) == 0 {
		return -1
	}
	total, libre := 0.0, 0.0
	for _, x := range ts {
		total += x.User + x.System + x.Idle + x.Nice + x.Iowait + x.Irq + x.Softirq + x.Steal
		libre += x.Idle + x.Iowait
	}
	c.muestras = append(c.muestras, muestra{time.Now(), total, libre})
	for len(c.muestras) > 2 && time.Since(c.muestras[1].t) >= c.Ventana {
		c.muestras = c.muestras[1:]
	}
	a, b := c.muestras[0], c.muestras[len(c.muestras)-1]
	if b.total <= a.total {
		return -1
	}
	return max(0, min(100, 100*(1-(b.libre-a.libre)/(b.total-a.total))))
}

// Limite describe cómo se lanza un trabajo: el texto que ve el usuario y el
// prefijo que lo aplica.
type Limite struct {
	Texto   string   `json:"texto"`
	Prefijo []string `json:"prefijo,omitempty"`
}

func Limitar(so config.SO, cpuAhora float64, nucleos, id int) Limite {
	bajo := Limite{fmt.Sprintf("nice %d", so.Nice), []string{"nice", "-n", fmt.Sprint(so.Nice)}}
	if runtime.GOOS == "darwin" {
		fondo := Limite{"taskpolicy -b", []string{"/usr/sbin/taskpolicy", "-b"}}
		switch so.MacPolitica {
		case "none":
			return Limite{Texto: "sin límite"}
		case "nice":
			return bajo
		case "background":
			return fondo
		}
		if cpuAhora > so.MacBackgroundAbove && runtime.GOARCH == "arm64" {
			return fondo
		}
		return bajo
	}
	switch so.LinuxPolitica {
	case "none":
		return Limite{Texto: "sin límite"}
	case "nice":
		return bajo
	}
	if !HaySystemd() {
		return bajo
	}
	q := fmt.Sprintf("CPUQuota=%d%%", nucleos*100)
	// Quien lo ejecuta puede no tener esta variable: una sesión por Tailscale SSH no la trae.
	p := []string{"env", "XDG_RUNTIME_DIR=" + dirSesion(), "systemd-run", "--user", "--scope", "--quiet", "--collect", fmt.Sprintf("--unit=trun-%d-%d", os.Getpid(), id)}
	if expande() {
		p = append(p, "--expand-environment=no")
	}
	return Limite{q, append(p, "-p", q, "-p", "CPUWeight=20", "--")}
}

// expande: los systemd recientes sustituyen por su cuenta los $ del comando, y trun no
// puede cambiar lo que se ejecuta. Los antiguos no lo hacen ni conocen la opción.
var expande = sync.OnceValue(func() bool {
	b, _ := exec.Command("systemd-run", "--help").Output()
	return strings.Contains(string(b), "--expand-environment")
})

// HaySystemd comprueba que hay un systemd de usuario al que pedir un cgroup.
func HaySystemd() bool {
	if _, err := exec.LookPath("systemd-run"); err != nil {
		return false
	}
	_, err := os.Stat(dirSesion() + "/systemd/private")
	return err == nil
}

func dirSesion() string {
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return d
	}
	return fmt.Sprintf("/run/user/%d", os.Getuid())
}

// Herramientas que se anuncian, con el nombre que se usa en `requiere`.
var herramientas = []struct{ programa, nombre string }{{"python3", "python"}, {"uv", "uv"}, {"poetry", "poetry"}, {"pipenv", "pipenv"},
	{"node", "node"}, {"npm", "npm"}, {"pnpm", "pnpm"}, {"yarn", "yarn"}, {"bun", "bun"}, {"deno", "deno"}, {"flutter", "flutter"}, {"dart", "dart"},
	{"go", "go"}, {"cargo", "cargo"}, {"docker", "docker"}, {"xcrun", "ios"}, {"make", "make"}, {"java", "java"}, {"gradle", "gradle"}, {"mvn", "mvn"},
	{"php", "php"}, {"composer", "composer"}, {"ruby", "ruby"}, {"bundle", "bundle"}, {"dotnet", "dotnet"}, {"ffmpeg", "ffmpeg"}, {"git", "git"}}

// Anuncia dice si los equipos cuentan que tienen esa herramienta: cuando la instalan, los
// demás se enteran.
func Anuncia(nombre string) bool {
	return slices.ContainsFunc(herramientas, func(h struct{ programa, nombre string }) bool { return h.nombre == nombre })
}

// Las que dicen su versión enseguida, y cómo se les pregunta.
var conVersion = map[string]string{"python": "--version", "node": "--version", "go": "version", "uv": "--version"}

var reVersion = regexp.MustCompile(`\d+(?:\.\d+)+`)

// Capacidades que anuncia este equipo con un PATH dado: el sistema y las herramientas,
// con su versión detrás si se sabe («python 3.12.4»).
func Capacidades(ruta string) []string { return capacidades(ruta, true) }

// Presentes es lo mismo sin preguntar las versiones: es inmediato.
func Presentes(ruta string) []string { return capacidades(ruta, false) }

func capacidades(ruta string, versiones bool) []string {
	so := runtime.GOOS
	if so == "darwin" {
		so = "macos"
	}
	r := []string{so, runtime.GOARCH}
	for _, h := range herramientas {
		f := ""
		for _, d := range filepath.SplitList(ruta) {
			if st, err := os.Stat(filepath.Join(d, h.programa)); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
				f = filepath.Join(d, h.programa)
				break
			}
		}
		if f == "" {
			continue
		}
		n := h.nombre
		// En un Mac sin las herramientas de Apple, estos programas son un aviso para instalarlas.
		if o := conVersion[n]; versiones && o != "" && !(runtime.GOOS == "darwin" && strings.HasPrefix(f, "/usr/bin/")) {
			ctx, fin := context.WithTimeout(context.Background(), 2*time.Second)
			c := exec.CommandContext(ctx, f, o)
			c.Env = append(os.Environ(), "PATH="+ruta)
			b, _ := c.Output()
			fin()
			if v := reVersion.Find(b); v != nil {
				n += " " + string(v)
			}
		}
		r = append(r, n)
	}
	return r
}

// DiscoLibre de donde está una ruta, en bytes; -1 si no se sabe.
func DiscoLibre(ruta string) int64 {
	var s syscall.Statfs_t
	if syscall.Statfs(ruta, &s) != nil {
		return -1
	}
	return int64(s.Bavail) * int64(s.Bsize)
}

// QuienEscucha dice qué programa tiene abierto un puerto TCP. Vacío si no se sabe: el
// de otro usuario no siempre se puede ver.
func QuienEscucha(puerto int) string {
	orden, dato := []string{"lsof", "-nP", fmt.Sprintf("-iTCP:%d", puerto), "-sTCP:LISTEN", "-Fpc"}, reLsof
	if runtime.GOOS == "linux" {
		orden, dato = []string{"ss", "-Hltnp", fmt.Sprintf("sport = :%d", puerto)}, reSs
	}
	b, _ := exec.Command(orden[0], orden[1:]...).Output()
	m := dato.FindStringSubmatch(string(b))
	if m == nil {
		return ""
	}
	nombre, pid := m[dato.SubexpIndex("nombre")], m[dato.SubexpIndex("pid")]
	return fmt.Sprintf("%s (PID %s)", nombre, pid)
}

var (
	reLsof = regexp.MustCompile(`(?m)^p(?P<pid>\d+)\nc(?P<nombre>.+)$`)
	reSs   = regexp.MustCompile(`\(\("(?P<nombre>[^"]+)",pid=(?P<pid>\d+)`)
)
