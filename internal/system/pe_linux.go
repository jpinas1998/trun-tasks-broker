package system

import (
	"fmt"
	"os"
	"strings"
)

// CoresPE only tells the two kinds apart on macOS (RF-31).
func CoresPE() (p, e int) { return 0, 0 }

// Memory total and in use, in bytes; 0 if unknown.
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
