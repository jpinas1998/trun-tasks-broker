// Package sistema agrupa lo que depende de la máquina: medición de CPU, límites
// del sistema operativo (RF-24, RF-25) y capacidades.
package system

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
func Name() string {
	h, _ := os.Hostname()
	h, _, _ = strings.Cut(strings.ToLower(h), ".")
	if h == "" {
		return "local"
	}
	return h
}

// CPU mide el uso total como media de la última ventana.
type CPU struct {
	samples []sample
	Window  time.Duration
}

type sample struct {
	t               time.Time
	total, freePort float64
}

// Medir devuelve el % de CPU total de la ventana; -1 si aún no hay datos.
func (c *CPU) Measure() float64 {
	// Núcleo a núcleo: el contador total de macOS a veces se repite durante un
	// segundo entero (medido), y parecería que no hay carga.
	ts, err := cpu.Times(true)
	if err != nil || len(ts) == 0 {
		return -1
	}
	total, freePort := 0.0, 0.0
	for _, x := range ts {
		total += x.User + x.System + x.Idle + x.Nice + x.Iowait + x.Irq + x.Softirq + x.Steal
		freePort += x.Idle + x.Iowait
	}
	c.samples = append(c.samples, sample{time.Now(), total, freePort})
	for len(c.samples) > 2 && time.Since(c.samples[1].t) >= c.Window {
		c.samples = c.samples[1:]
	}
	a, b := c.samples[0], c.samples[len(c.samples)-1]
	if b.total <= a.total {
		return -1
	}
	return max(0, min(100, 100*(1-(b.freePort-a.freePort)/(b.total-a.total))))
}

// Limite describe cómo se lanza un trabajo: el texto que ve el usuario y el
// prefijo que lo aplica.
type Limit struct {
	TextLine string   `json:"texto"`
	Prefix   []string `json:"prefijo,omitempty"`
}

func Limiting(so config.SO, cpuNow float64, cores, id int) Limit {
	low := Limit{fmt.Sprintf("nice %d", so.Nice), []string{"nice", "-n", fmt.Sprint(so.Nice)}}
	if runtime.GOOS == "darwin" {
		background := Limit{"taskpolicy -b", []string{"/usr/sbin/taskpolicy", "-b"}}
		switch so.MacPolicy {
		case "none":
			return Limit{TextLine: "sin límite"}
		case "nice":
			return low
		case "background":
			return background
		}
		if cpuNow > so.MacBackgroundAbove && runtime.GOARCH == "arm64" {
			return background
		}
		return low
	}
	switch so.LinuxPolicy {
	case "none":
		return Limit{TextLine: "sin límite"}
	case "nice":
		return low
	}
	if !HasSystemd() {
		return low
	}
	q := fmt.Sprintf("CPUQuota=%d%%", cores*100)
	// Quien lo ejecuta puede no tener esta variable: una sesión por Tailscale SSH no la trae.
	p := []string{"env", "XDG_RUNTIME_DIR=" + sessionDir(), "systemd-run", "--user", "--scope", "--quiet", "--collect", fmt.Sprintf("--unit=trun-%d-%d", os.Getpid(), id)}
	if expands() {
		p = append(p, "--expand-environment=no")
	}
	return Limit{q, append(p, "-p", q, "-p", "CPUWeight=20", "--")}
}

// expande: los systemd recientes sustituyen por su cuenta los $ del comando, y trun no
// puede cambiar lo que se ejecuta. Los antiguos no lo hacen ni conocen la opción.
var expands = sync.OnceValue(func() bool {
	b, _ := exec.Command("systemd-run", "--help").Output()
	return strings.Contains(string(b), "--expand-environment")
})

// HaySystemd comprueba que hay un systemd de usuario al que pedir un cgroup.
func HasSystemd() bool {
	if _, err := exec.LookPath("systemd-run"); err != nil {
		return false
	}
	_, err := os.Stat(sessionDir() + "/systemd/private")
	return err == nil
}

func sessionDir() string {
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return d
	}
	return fmt.Sprintf("/run/user/%d", os.Getuid())
}

// Herramientas que se anuncian, con el nombre que se usa en `requiere`.
var tools = []struct{ program, name string }{{"python3", "python"}, {"uv", "uv"}, {"poetry", "poetry"}, {"pipenv", "pipenv"},
	{"node", "node"}, {"npm", "npm"}, {"pnpm", "pnpm"}, {"yarn", "yarn"}, {"bun", "bun"}, {"deno", "deno"}, {"flutter", "flutter"}, {"dart", "dart"},
	{"go", "go"}, {"cargo", "cargo"}, {"docker", "docker"}, {"xcrun", "ios"}, {"make", "make"}, {"java", "java"}, {"gradle", "gradle"}, {"mvn", "mvn"},
	{"php", "php"}, {"composer", "composer"}, {"ruby", "ruby"}, {"bundle", "bundle"}, {"dotnet", "dotnet"}, {"ffmpeg", "ffmpeg"}, {"git", "git"}}

// Anuncia dice si los equipos cuentan que tienen esa herramienta: cuando la instalan, los
// demás se enteran.
func Announces(name string) bool {
	return slices.ContainsFunc(tools, func(h struct{ program, name string }) bool { return h.name == name })
}

// Las que dicen su versión enseguida, y cómo se les pregunta.
var withVersion = map[string]string{"python": "--version", "node": "--version", "go": "version", "uv": "--version"}

var reVersion = regexp.MustCompile(`\d+(?:\.\d+)+`)

// Capacidades que anuncia este equipo con un PATH dado: el sistema y las herramientas,
// con su versión detrás si se sabe («python 3.12.4»).
func Capabilities(path string) []string { return capabilities(path, true) }

// Presentes es lo mismo sin preguntar las versiones: es inmediato.
func PresentOnes(path string) []string { return capabilities(path, false) }

func capabilities(path string, versions bool) []string {
	so := runtime.GOOS
	if so == "darwin" {
		so = "macos"
	}
	r := []string{so, runtime.GOARCH}
	for _, h := range tools {
		f := ""
		for _, d := range filepath.SplitList(path) {
			if st, err := os.Stat(filepath.Join(d, h.program)); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
				f = filepath.Join(d, h.program)
				break
			}
		}
		if f == "" {
			continue
		}
		n := h.name
		// En un Mac sin las herramientas de Apple, estos programas son un aviso para instalarlas.
		if o := withVersion[n]; versions && o != "" && !(runtime.GOOS == "darwin" && strings.HasPrefix(f, "/usr/bin/")) {
			ctx, end := context.WithTimeout(context.Background(), 2*time.Second)
			c := exec.CommandContext(ctx, f, o)
			c.Env = append(os.Environ(), "PATH="+path)
			b, _ := c.Output()
			end()
			if v := reVersion.Find(b); v != nil {
				n += " " + string(v)
			}
		}
		r = append(r, n)
	}
	return r
}

// DiscoLibre de donde está una ruta, en bytes; -1 si no se sabe.
func FreeDisk(path string) int64 {
	var s syscall.Statfs_t
	if syscall.Statfs(path, &s) != nil {
		return -1
	}
	return int64(s.Bavail) * int64(s.Bsize)
}

// QuienEscucha dice qué programa tiene abierto un puerto TCP. Vacío si no se sabe: el
// de otro usuario no siempre se puede ver.
func WhoListens(port int) string {
	order, datum := []string{"lsof", "-nP", fmt.Sprintf("-iTCP:%d", port), "-sTCP:LISTEN", "-Fpc"}, reLsof
	if runtime.GOOS == "linux" {
		order, datum = []string{"ss", "-Hltnp", fmt.Sprintf("sport = :%d", port)}, reSs
	}
	b, _ := exec.Command(order[0], order[1:]...).Output()
	m := datum.FindStringSubmatch(string(b))
	if m == nil {
		return ""
	}
	name, pid := m[datum.SubexpIndex("nombre")], m[datum.SubexpIndex("pid")]
	return fmt.Sprintf("%s (PID %s)", name, pid)
}

var (
	reLsof = regexp.MustCompile(`(?m)^p(?P<pid>\d+)\nc(?P<nombre>.+)$`)
	reSs   = regexp.MustCompile(`\(\("(?P<nombre>[^"]+)",pid=(?P<pid>\d+)`)
)
