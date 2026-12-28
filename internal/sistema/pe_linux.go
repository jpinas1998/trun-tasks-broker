package system

import (
	"fmt"
	"os"
	"strings"
)

// NucleosPE solo distingue los dos tipos en macOS (RF-31).
func CoresPE() (p, e int) { return 0, 0 }

// Memoria total y en uso, en bytes; 0 si no se sabe.
func Memory() (total, usedOne int64) {
	b, _ := os.ReadFile("/proc/meminfo")
	var freePort int64
	for l := range strings.Lines(string(b)) {
		var n int64
		if _, err := fmt.Sscanf(l, "MemTotal: %d kB", &n); err == nil {
			total = n << 10
		} else if _, err := fmt.Sscanf(l, "MemAvailable: %d kB", &n); err == nil {
			freePort = n << 10
		}
	}
	return total, total - freePort
}
