package network

import (
	"encoding/hex"
	"net/netip"
	"os"
	"slices"
	"strings"
)

// router reads the routing table and the neighbours', without launching anything.
func router() string {
	b, _ := os.ReadFile("/proc/net/route")
	for _, l := range strings.Split(string(b), "\n") {
		c := strings.Fields(l)
		if len(c) < 3 || c[1] != "00000000" || ofOtherUse(c[0]) {
			continue
		}
		h, err := hex.DecodeString(c[2])
		if err != nil || len(h) != 4 {
			continue
		}
		slices.Reverse(h) // it comes in the machine's byte order
		gw, _ := netip.AddrFromSlice(h)
		a, _ := os.ReadFile("/proc/net/arp")
		for _, v := range strings.Split(string(a), "\n") {
			if f := strings.Fields(v); len(f) >= 4 && f[0] == gw.String() {
				return normalizeMAC(f[3])
			}
		}
	}
	return ""
}
