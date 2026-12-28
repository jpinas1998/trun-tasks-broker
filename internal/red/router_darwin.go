package red

import (
	"context"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

var (
	servicioIPv4 = regexp.MustCompile(`State:/Network/Service/\S+/IPv4`)
	fisicaRouter = regexp.MustCompile(`ARPResolvedHardwareAddress : (\S+)`)
	interfazDe   = regexp.MustCompile(`(?m)^  InterfaceName : (\S+)`)
)

// router se lo pregunta a la configuración de red del sistema. `arp -n` no sirve:
// macOS oculta esa tabla a los programas sin el permiso «Red local».
func router() string {
	ctx, end := context.WithTimeout(context.Background(), 2*time.Second)
	defer end()
	scutil := func(orden string) string {
		c := exec.CommandContext(ctx, "/usr/sbin/scutil")
		c.Stdin = strings.NewReader(orden + "\n")
		b, _ := c.Output()
		return string(b)
	}
	for _, s := range servicioIPv4.FindAllString(scutil("list State:/Network/Service/.*/IPv4"), -1) {
		x := scutil("show " + s)
		i, m := interfazDe.FindStringSubmatch(x), fisicaRouter.FindStringSubmatch(x)
		if i != nil && m != nil && !deOtroUso(i[1]) {
			return normalizarMAC(m[1])
		}
	}
	return ""
}
