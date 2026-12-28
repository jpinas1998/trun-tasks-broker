package network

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

	muOwn         sync.Mutex
	ownIPs        []string // las que Tailscale dio a este equipo
	uninteresting = []string{"lo", "docker", "br-", "veth", "virbr", "utun", "tailscale", "tun", "bridge", "vmnet", "vboxnet", "awdl", "llw", "anpi", "ap", "nan"}
	envTests      = "TRUN_RED_PRUEBA"
	hostMask      = 32
)

func ownOnes(ips []string) {
	muOwn.Lock()
	ownIPs = ips
	muOwn.Unlock()
}

// DeTailscale dice si una dirección es de Tailscale; las demás son la red local.
func OfTailscale(host string) bool {
	h, _ := portOf(host)
	a, err := netip.ParseAddr(strings.Trim(h, "[]"))
	if err != nil {
		return false
	}
	a = a.Unmap().WithZone("")
	if cgnat.Contains(a) || tsIPv6.Contains(a) {
		return true
	}
	muOwn.Lock()
	defer muOwn.Unlock()
	return slices.Contains(ownIPs, a.String())
}

func Name(address string) string {
	if OfTailscale(address) {
		return Tailscale
	}
	return Wifi
}

// Local es la red en la que está este equipo ahora.
type Local struct {
	Addresses []string `json:"direcciones,omitempty"` // con su puerto, sin las de Tailscale
	Ranges    []string `json:"rangos,omitempty"`
	Router    string   `json:"router,omitempty"` // su dirección física
}

// AquiLocal mira las interfaces. Las de Docker, máquinas virtuales y túneles no
// sirven para llegar desde otro equipo.
func HereLocal(port int) Local {
	if f := os.Getenv(envTests); f != "" {
		var l Local
		b, _ := os.ReadFile(f)
		_ = json.Unmarshal(b, &l)
		return l
	}
	var l Local
	is, _ := net.Interfaces()
	for _, i := range is {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 || ofOtherUse(i.Name) {
			continue
		}
		as, _ := i.Addrs()
		for _, a := range as {
			p, err := netip.ParsePrefix(a.String())
			if err != nil || !p.Addr().Is4() || p.Addr().IsLinkLocalUnicast() || p.Bits() >= hostMask || OfTailscale(p.Addr().String()) {
				continue
			}
			l.Addresses = append(l.Addresses, net.JoinHostPort(p.Addr().String(), strconv.Itoa(port)))
			l.Ranges = append(l.Ranges, p.Masked().String())
		}
	}
	if len(l.Addresses) > 0 {
		l.Router = router()
		if n := localName(); n != "" {
			l.Addresses = append(l.Addresses, net.JoinHostPort(n, strconv.Itoa(port)))
		}
	}
	return l
}

func ofOtherUse(n string) bool {
	return slices.ContainsFunc(uninteresting, func(p string) bool {
		rest, ok := strings.CutPrefix(n, p)
		return ok && (strings.HasSuffix(p, "-") || p == "veth" || strings.Trim(rest, "0123456789") == "")
	})
}

func localName() string {
	h, _ := os.Hostname()
	h, _, _ = strings.Cut(h, ".")
	if h == "" {
		return ""
	}
	return h + ".local"
}

// MismaRed exige el mismo rango y el mismo router. Si no se sabe, no se afirma (R-12).
func (l Local) SameNetwork(o Local) bool {
	return l.Router != "" && l.Router == o.Router && slices.ContainsFunc(l.Ranges, func(r string) bool { return slices.Contains(o.Ranges, r) })
}

// EnRangoLocal dice si una dirección cae en una de las redes de este equipo.
func (l Local) InLocalRange(address string) bool {
	h, _ := portOf(address)
	a, err := netip.ParseAddr(h)
	return err == nil && slices.ContainsFunc(l.Ranges, func(r string) bool {
		p, err := netip.ParsePrefix(r)
		return err == nil && p.Contains(a.Unmap())
	})
}

// normalizarMAC iguala 0:1a:2 (macOS) y 00:1a:02 (Linux).
func normalizeMAC(s string) string {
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
