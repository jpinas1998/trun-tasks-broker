package red

import (
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
)

const (
	Wifi      = "wifi local"
	Tailscale = "Tailscale"
)

var (
	cgnat  = netip.MustParsePrefix("100.64.0.0/10")
	tsIPv6 = netip.MustParsePrefix("fd7a:115c:a1e0::/48")

	muPropias   sync.Mutex
	ipsPropias  []string // las que Tailscale dio a este equipo
	sinInteres  = []string{"lo", "docker", "br-", "veth", "virbr", "utun", "tailscale", "tun", "bridge", "vmnet", "vboxnet", "awdl", "llw", "anpi", "ap", "nan"}
	envPruebas  = "TRUN_RED_PRUEBA"
	mascaraHost = 32
)

func propias(ips []string) {
	muPropias.Lock()
	ipsPropias = ips
	muPropias.Unlock()
}

// DeTailscale dice si una dirección es de Tailscale; las demás son la red local.
func DeTailscale(host string) bool {
	h, _ := puertoDe(host)
	a, err := netip.ParseAddr(strings.Trim(h, "[]"))
	if err != nil {
		return false
	}
	a = a.Unmap().WithZone("")
	if cgnat.Contains(a) || tsIPv6.Contains(a) {
		return true
	}
	muPropias.Lock()
	defer muPropias.Unlock()
	return slices.Contains(ipsPropias, a.String())
}

func Nombre(direccion string) string {
	if DeTailscale(direccion) {
		return Tailscale
	}
	return Wifi
}

// Local es la red en la que está este equipo ahora.
type Local struct {
	Direcciones []string `json:"direcciones,omitempty"` // con su puerto, sin las de Tailscale
	Rangos      []string `json:"rangos,omitempty"`
	Router      string   `json:"router,omitempty"` // su dirección física
}

// AquiLocal mira las interfaces. Las de Docker, máquinas virtuales y túneles no
// sirven para llegar desde otro equipo.
func AquiLocal(puerto int) Local {
	if f := os.Getenv(envPruebas); f != "" {
		var l Local
		b, _ := os.ReadFile(f)
		_ = json.Unmarshal(b, &l)
		return l
	}
	var l Local
	is, _ := net.Interfaces()
	for _, i := range is {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 || deOtroUso(i.Name) {
			continue
		}
		as, _ := i.Addrs()
		for _, a := range as {
			p, err := netip.ParsePrefix(a.String())
			if err != nil || !p.Addr().Is4() || p.Addr().IsLinkLocalUnicast() || p.Bits() >= mascaraHost || DeTailscale(p.Addr().String()) {
				continue
			}
			l.Direcciones = append(l.Direcciones, net.JoinHostPort(p.Addr().String(), strconv.Itoa(puerto)))
			l.Rangos = append(l.Rangos, p.Masked().String())
		}
	}
	if len(l.Direcciones) > 0 {
		l.Router = router()
		if n := nombreLocal(); n != "" {
			l.Direcciones = append(l.Direcciones, net.JoinHostPort(n, strconv.Itoa(puerto)))
		}
	}
	return l
}

func deOtroUso(n string) bool {
	return slices.ContainsFunc(sinInteres, func(p string) bool {
		resto, ok := strings.CutPrefix(n, p)
		return ok && (strings.HasSuffix(p, "-") || p == "veth" || strings.Trim(resto, "0123456789") == "")
	})
}

func nombreLocal() string {
	h, _ := os.Hostname()
	h, _, _ = strings.Cut(h, ".")
	if h == "" {
		return ""
	}
	return h + ".local"
}

// MismaRed exige el mismo rango y el mismo router. Si no se sabe, no se afirma (R-12).
func (l Local) MismaRed(o Local) bool {
	return l.Router != "" && l.Router == o.Router && slices.ContainsFunc(l.Rangos, func(r string) bool { return slices.Contains(o.Rangos, r) })
}

// EnRangoLocal dice si una dirección cae en una de las redes de este equipo.
func (l Local) EnRangoLocal(direccion string) bool {
	h, _ := puertoDe(direccion)
	a, err := netip.ParseAddr(h)
	return err == nil && slices.ContainsFunc(l.Rangos, func(r string) bool {
		p, err := netip.ParsePrefix(r)
		return err == nil && p.Contains(a.Unmap())
	})
}

// normalizarMAC iguala 0:1a:2 (macOS) y 00:1a:02 (Linux).
func normalizarMAC(s string) string {
	ps := strings.Split(strings.ToLower(s), ":")
	if len(ps) != 6 {
		return ""
	}
	for i, p := range ps {
		if len(p) == 1 {
			ps[i] = "0" + p
		}
		if len(ps[i]) != 2 {
			return ""
		}
	}
	r := strings.Join(ps, ":")
	if r == "00:00:00:00:00:00" {
		return ""
	}
	return r
}
