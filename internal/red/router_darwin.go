package network

import (
	"context"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

var (
	serviceIPv4    = regexp.MustCompile(`State:/Network/Service/\S+/IPv4`)
	physicalRouter = regexp.MustCompile(`ARPResolvedHardwareAddress : (\S+)`)
	interfaceOf    = regexp.MustCompile(`(?m)^  InterfaceName : (\S+)`)
)

// router se lo pregunta a la configuración de red del sistema. `arp -n` no sirve:
// macOS oculta esa tabla a los programas sin el permiso «Red local».
func router() string {
	ctx, end := context.WithTimeout(context.Background(), 2*time.Second)
	defer end()
	scutil := func(order string) string {
		c := exec.CommandContext(ctx, "/usr/sbin/scutil")
		c.Stdin = strings.NewReader(order + "\n")
		b, _ := c.Output()
		return string(b)
	}
	for _, s := range serviceIPv4.FindAllString(scutil("list State:/Network/Service/.*/IPv4"), -1) {
		x := scutil("show " + s)
		i, m := interfaceOf.FindStringSubmatch(x), physicalRouter.FindStringSubmatch(x)
		if i != nil && m != nil && !ofOtherUse(i[1]) {
			return normalizeMAC(m[1])
		}
	}
	return ""
}
