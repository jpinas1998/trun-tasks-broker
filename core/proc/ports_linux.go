package proc

import (
	"os"
	"slices"
	"strconv"
	"strings"
)

// Listening are the TCP ports that each of those processes listens on (0016, R-6). ok is false if it
// could not look.
func Listening(pids []int) (r map[int][]int, ok bool) {
	ports := map[string]int{} // by socket
	for _, f := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		b, err := os.ReadFile(f)
		ok = ok || err == nil // without IPv6 there is only one
		for l := range strings.Lines(string(b)) {
			w := strings.Fields(l)
			if len(w) < 10 || w[3] != "0A" { // LISTEN
				continue
			}
			if n, err := strconv.ParseInt(w[1][strings.LastIndexByte(w[1], ':')+1:], 16, 32); err == nil {
				ports["socket:["+w[9]+"]"] = int(n)
			}
		}
	}
	r = map[int][]int{}
	if len(ports) == 0 {
		return r, ok
	}
	for _, pid := range pids {
		d := "/proc/" + strconv.Itoa(pid) + "/fd/"
		fs, _ := os.ReadDir(d)
		for _, f := range fs {
			s, _ := os.Readlink(d + f.Name())
			if n := ports[s]; n > 0 && !slices.Contains(r[pid], n) {
				r[pid] = append(r[pid], n)
			}
		}
	}
	return r, ok
}
