package proc

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// UseOf a process, as told by the system; false if it is no longer there.
func UseOf(pid int) (u Use, ok bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return u, false
	}
	s := string(b)
	f := strings.Fields(s[strings.LastIndexByte(s, ')')+1:]) // the name may contain spaces
	if len(f) < 22 {
		return u, false
	}
	user, _ := strconv.ParseInt(f[11], 10, 64)
	system, _ := strconv.ParseInt(f[12], 10, 64)
	pages, _ := strconv.ParseInt(f[21], 10, 64)
	return Use{CPU: time.Duration(user+system) * (time.Second / 100), RAM: pages * int64(os.Getpagesize())}, true // Linux always counts in hundredths here
}
