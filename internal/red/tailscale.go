// Package red sabe qué equipos son de la misma cuenta, en qué direcciones está
// cada uno y por qué red conviene hablar con ellos: la wifi si responde y Tailscale
// solo si no (0002, R-18 a R-24).
package red

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Nodo es un equipo de la cuenta de Tailscale.
type Nodo struct {
	ID       string   `json:"id"`
	Name     string   `json:"nombre"`
	Sistema  string   `json:"sistema"` // macos, linux, windows…
	IPs      []string `json:"ips"`
	EnLinea  bool     `json:"en_linea"`
	Directo  string   `json:"directo,omitempty"` // dirección por la que Tailscale va directo
	Repetida string   `json:"repetidor,omitempty"`
	Puerto   int      `json:"-"` // solo en las pruebas: varios equipos en uno
}

// Cuenta es lo que Tailscale dice de este equipo y de los demás tuyos.
type Cuenta struct {
	Missing string // el paso que falta, o vacío si está listo
	Yo      Nodo
	Usuario int64
	Equipos []Nodo // de la misma cuenta, sin teléfonos ni equipos etiquetados
}

const (
	FaltaInstalar = "Falta Tailscale en este equipo: instálalo desde https://tailscale.com/download y entra con tu cuenta."
	FaltaSesion   = "Falta entrar en Tailscale con tu cuenta: ábrelo e inicia sesión, o ejecuta `tailscale up`."
	FaltaAprobar  = "Tailscale está puesto, pero falta aprobar este equipo en tu cuenta: hazlo en https://login.tailscale.com/admin/machines."
	FaltaArrancar = "Tailscale está parado: ábrelo, o ejecuta `tailscale up`."
)

// envTailscale permite usar otro programa en las pruebas.
const envTailscale = "TRUN_TAILSCALE"

func programa() string {
	if p := os.Getenv(envTailscale); p != "" {
		return p
	}
	if p, err := exec.LookPath("tailscale"); err == nil {
		return p
	}
	for _, p := range []string{"/usr/local/bin/tailscale", "/opt/homebrew/bin/tailscale", "/usr/bin/tailscale", "/usr/sbin/tailscale",
		"/Applications/Tailscale.app/Contents/MacOS/Tailscale"} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

func pedir(ctx context.Context, args ...string) ([]byte, error) {
	p := programa()
	if p == "" {
		return nil, exec.ErrNotFound
	}
	ctx, end := context.WithTimeout(ctx, 5*time.Second)
	defer end()
	c := exec.CommandContext(ctx, p, args...)
	if strings.HasSuffix(p, "/Contents/MacOS/Tailscale") {
		c.Env = append(os.Environ(), "TAILSCALE_BE_CLI=1") // sin esto abre la aplicación
	}
	return c.Output()
}

type nodoTS struct {
	ID, HostName, DNSName, OS, CurAddr, Relay string
	UserID                                    int64
	TailscaleIPs, Tags                        []string
	Online                                    bool
	TrunPuerto                                int
}

func (n nodoTS) nodo() Nodo {
	nombre, _, _ := strings.Cut(n.DNSName, ".")
	if nombre == "" {
		nombre = strings.ToLower(n.HostName)
	}
	so := strings.ToLower(n.OS)
	return Nodo{ID: n.ID, Name: nombre, Sistema: so, IPs: n.TailscaleIPs, EnLinea: n.Online, Directo: n.CurAddr, Repetida: n.Relay, Puerto: n.TrunPuerto}
}

// MiCuenta pregunta a Tailscale qué equipos tienes.
func MiCuenta(ctx context.Context) Cuenta {
	b, err := pedir(ctx, "status", "--json")
	var s struct {
		BackendState string
		Self         *nodoTS
		Peer         map[string]nodoTS
	}
	if json.Unmarshal(b, &s) != nil || s.BackendState == "" {
		if errors.Is(err, exec.ErrNotFound) {
			return Cuenta{Missing: FaltaInstalar}
		}
		return Cuenta{Missing: FaltaArrancar}
	}
	switch s.BackendState {
	case "Running":
	case "NeedsMachineAuth":
		return Cuenta{Missing: FaltaAprobar}
	case "NeedsLogin", "NoState":
		return Cuenta{Missing: FaltaSesion}
	default:
		return Cuenta{Missing: FaltaArrancar}
	}
	if s.Self == nil || len(s.Self.TailscaleIPs) == 0 {
		return Cuenta{Missing: FaltaArrancar}
	}
	c := Cuenta{Yo: s.Self.nodo(), Usuario: s.Self.UserID}
	propias(s.Self.TailscaleIPs)
	for _, p := range s.Peer {
		if p.UserID != s.Self.UserID || len(p.Tags) > 0 || !slices.Contains([]string{"macos", "linux", "windows"}, strings.ToLower(p.OS)) {
			continue
		}
		c.Equipos = append(c.Equipos, p.nodo())
	}
	slices.SortFunc(c.Equipos, func(a, b Nodo) int { return strings.Compare(a.Name, b.Name) })
	return c
}

// Quien pregunta al Tailscale de este equipo de quién es una conexión que llega. Solo
// contesta por los de su misma cuenta, sin etiquetas (R-7).
func Quien(ctx context.Context, remota string) (Nodo, error) {
	b, err := pedir(ctx, "whois", "--json", remota)
	if err != nil {
		return Nodo{}, errors.New("no se sabe de quién es la conexión: Tailscale no contesta por ella")
	}
	var w struct {
		Node struct {
			StableID, Name, ComputedName string
			User                         int64
			Tags                         []string
		}
		UserProfile struct{ ID int64 }
	}
	if err := json.Unmarshal(b, &w); err != nil {
		return Nodo{}, err
	}
	c := MiCuenta(ctx)
	switch {
	case c.Missing != "":
		return Nodo{}, errors.New(c.Missing)
	case len(w.Node.Tags) > 0:
		return Nodo{}, errors.New("es un equipo etiquetado, sin dueño")
	case w.UserProfile.ID == 0 || w.UserProfile.ID != c.Usuario:
		return Nodo{}, errors.New("es de otra cuenta de Tailscale")
	}
	n, _, _ := strings.Cut(w.Node.Name, ".")
	if n == "" {
		n = w.Node.ComputedName
	}
	return Nodo{ID: w.Node.StableID, Name: n}, nil
}

// Sistema de este equipo, con el nombre que usan las capacidades.
func Sistema() string {
	if runtime.GOOS == "darwin" {
		return "macos"
	}
	return runtime.GOOS
}

func puertoDe(dir string) (host string, puerto int) {
	a, err := netip.ParseAddrPort(dir)
	if err == nil {
		return a.Addr().String(), int(a.Port())
	}
	i := strings.LastIndexByte(dir, ':')
	if i < 0 {
		return dir, 0
	}
	p, _ := strconv.Atoi(dir[i+1:])
	return dir[:i], p
}

// LineaInstalar es lo que se pega en el terminal de otro equipo para ponerle trun (0002,
// R-1). Vacía si Tailscale no está.
func LineaInstalar(ctx context.Context, puerto int) string {
	for _, ip := range MiCuenta(ctx).Yo.IPs {
		if strings.Contains(ip, ".") {
			u := fmt.Sprintf("http://%s:%d/instalar", ip, puerto)
			return "(curl -fsSL " + u + " || wget -qO- " + u + ") | sh"
		}
	}
	return ""
}

// PorQueFalta resume lo que falta, para que el panel sepa qué enseñar.
func PorQueFalta(missing string) string {
	return map[string]string{FaltaInstalar: "instalar", FaltaSesion: "sesion", FaltaAprobar: "aprobar", FaltaArrancar: "arrancar"}[missing]
}
