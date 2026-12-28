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
type PeerNode struct {
	ID          string   `json:"id"`
	Name        string   `json:"nombre"`
	System      string   `json:"sistema"` // macos, linux, windows…
	IPs         []string `json:"ips"`
	OnlineState bool     `json:"en_linea"`
	Direct      string   `json:"directo,omitempty"` // dirección por la que Tailscale va directo
	Repeated    string   `json:"repetidor,omitempty"`
	Port        int      `json:"-"` // solo en las pruebas: varios equipos en uno
}

// Cuenta es lo que Tailscale dice de este equipo y de los demás tuyos.
type Account struct {
	Missing  string // el paso que falta, o vacío si está listo
	Yo       PeerNode
	Account1 int64
	Peers    []PeerNode // de la misma cuenta, sin teléfonos ni equipos etiquetados
}

const (
	NeedsInstall  = "Falta Tailscale en este equipo: instálalo desde https://tailscale.com/download y entra con tu cuenta."
	NeedsLogin    = "Falta entrar en Tailscale con tu cuenta: ábrelo e inicia sesión, o ejecuta `tailscale up`."
	NeedsApproval = "Tailscale está puesto, pero falta aprobar este equipo en tu cuenta: hazlo en https://login.tailscale.com/admin/machines."
	NeedsStart    = "Tailscale está parado: ábrelo, o ejecuta `tailscale up`."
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

func (n nodoTS) nodo() PeerNode {
	nombre, _, _ := strings.Cut(n.DNSName, ".")
	if nombre == "" {
		nombre = strings.ToLower(n.HostName)
	}
	so := strings.ToLower(n.OS)
	return PeerNode{ID: n.ID, Name: nombre, System: so, IPs: n.TailscaleIPs, OnlineState: n.Online, Direct: n.CurAddr, Repeated: n.Relay, Port: n.TrunPuerto}
}

// MiCuenta pregunta a Tailscale qué equipos tienes.
func MyAccount(ctx context.Context) Account {
	b, err := pedir(ctx, "status", "--json")
	var s struct {
		BackendState string
		Self         *nodoTS
		Peer         map[string]nodoTS
	}
	if json.Unmarshal(b, &s) != nil || s.BackendState == "" {
		if errors.Is(err, exec.ErrNotFound) {
			return Account{Missing: NeedsInstall}
		}
		return Account{Missing: NeedsStart}
	}
	switch s.BackendState {
	case "Running":
	case "NeedsMachineAuth":
		return Account{Missing: NeedsApproval}
	case "NeedsLogin", "NoState":
		return Account{Missing: NeedsLogin}
	default:
		return Account{Missing: NeedsStart}
	}
	if s.Self == nil || len(s.Self.TailscaleIPs) == 0 {
		return Account{Missing: NeedsStart}
	}
	c := Account{Yo: s.Self.nodo(), Account1: s.Self.UserID}
	propias(s.Self.TailscaleIPs)
	for _, p := range s.Peer {
		if p.UserID != s.Self.UserID || len(p.Tags) > 0 || !slices.Contains([]string{"macos", "linux", "windows"}, strings.ToLower(p.OS)) {
			continue
		}
		c.Peers = append(c.Peers, p.nodo())
	}
	slices.SortFunc(c.Peers, func(a, b PeerNode) int { return strings.Compare(a.Name, b.Name) })
	return c
}

// Quien pregunta al Tailscale de este equipo de quién es una conexión que llega. Solo
// contesta por los de su misma cuenta, sin etiquetas (R-7).
func Who(ctx context.Context, remota string) (PeerNode, error) {
	b, err := pedir(ctx, "whois", "--json", remota)
	if err != nil {
		return PeerNode{}, errors.New("no se sabe de quién es la conexión: Tailscale no contesta por ella")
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
		return PeerNode{}, err
	}
	c := MyAccount(ctx)
	switch {
	case c.Missing != "":
		return PeerNode{}, errors.New(c.Missing)
	case len(w.Node.Tags) > 0:
		return PeerNode{}, errors.New("es un equipo etiquetado, sin dueño")
	case w.UserProfile.ID == 0 || w.UserProfile.ID != c.Account1:
		return PeerNode{}, errors.New("es de otra cuenta de Tailscale")
	}
	n, _, _ := strings.Cut(w.Node.Name, ".")
	if n == "" {
		n = w.Node.ComputedName
	}
	return PeerNode{ID: w.Node.StableID, Name: n}, nil
}

// Sistema de este equipo, con el nombre que usan las capacidades.
func System() string {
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
func InstallLine(ctx context.Context, puerto int) string {
	for _, ip := range MyAccount(ctx).Yo.IPs {
		if strings.Contains(ip, ".") {
			u := fmt.Sprintf("http://%s:%d/instalar", ip, puerto)
			return "(curl -fsSL " + u + " || wget -qO- " + u + ") | sh"
		}
	}
	return ""
}

// PorQueFalta resume lo que falta, para que el panel sepa qué enseñar.
func WhyMissing(missing string) string {
	return map[string]string{NeedsInstall: "instalar", NeedsLogin: "sesion", NeedsApproval: "aprobar", NeedsStart: "arrancar"}[missing]
}
