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

// Label is how a network is shown to a person; Wifi is the name that travels and is stored.
func Label(n string) string {
	if n == Wifi {
		return "local Wi-Fi"
	}
	return n
}

var (
	cgnat  = netip.MustParsePrefix("100.64.0.0/10")
	tsIPv6 = netip.MustParsePrefix("fd7a:115c:a1e0::/48")

	muOwn         sync.Mutex
	ownIPs        []string // the ones Tailscale gave this machine
	uninteresting = []string{"lo", "docker", "br-", "veth", "virbr", "utun", "tailscale", "tun", "bridge", "vmnet", "vboxnet", "awdl", "llw", "anpi", "ap", "nan"}
	envTests      = "TRUN_RED_PRUEBA"
	hostMask      = 32
)

func ownOnes(ips []string) {
	muOwn.Lock()
	ownIPs = ips
	muOwn.Unlock()
}

// OfTailscale says whether an address is Tailscale's; the rest are the local network.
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

// Local is the network this machine is on now.
type Local struct {
	Addresses []string `json:"direcciones,omitempty"` // with their port, without Tailscale's
	Ranges    []string `json:"rangos,omitempty"`
	Router    string   `json:"router,omitempty"` // its physical address
}

// HereLocal looks at the interfaces. Those of Docker, virtual machines and tunnels are no good
// for arriving from another machine.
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

// SameNetwork requires the same range and the same router. If unknown, it is not claimed (R-12).
func (l Local) SameNetwork(o Local) bool {
	return l.Router != "" && l.Router == o.Router && slices.ContainsFunc(l.Ranges, func(r string) bool { return slices.Contains(o.Ranges, r) })
}

// InLocalRange says whether an address falls in one of this machine's networks.
func (l Local) InLocalRange(address string) bool {
	h, _ := portOf(address)
	a, err := netip.ParseAddr(h)
	return err == nil && slices.ContainsFunc(l.Ranges, func(r string) bool {
		p, err := netip.ParsePrefix(r)
		return err == nil && p.Contains(a.Unmap())
	})
}

// normalizeMAC makes 0:1a:2 (macOS) and 00:1a:02 (Linux) equal.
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
