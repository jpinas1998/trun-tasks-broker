package proc

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Listening are the TCP ports that each of those processes listens on (0016, R-6). It is asked once
// for all of them: lsof takes nearly as long for one. ok is false if it could not look.
func Listening(pids []int) (r map[int][]int, ok bool) {
	r = map[int][]int{}
	if len(pids) == 0 {
		return r, true
	}
	var ps []string
	for _, p := range pids {
		ps = append(ps, strconv.Itoa(p))
	}
	ctx, end := context.WithTimeout(context.Background(), 5*time.Second) // with a network disk that does not answer, it hangs
	defer end()
	b, err := exec.CommandContext(ctx, "lsof", "-nP", "-a", "-iTCP", "-sTCP:LISTEN", "-Fn", "-p", strings.Join(ps, ",")).Output() // it exits 1 if one of them listens on nothing
	var code *exec.ExitError
	if ctx.Err() != nil || err != nil && !errors.As(err, &code) {
		return r, false
	}
	pid := 0
	for l := range strings.Lines(string(b)) {
		switch l = strings.TrimSpace(l); {
		case strings.HasPrefix(l, "p"):
			pid, _ = strconv.Atoi(l[1:])
		case strings.HasPrefix(l, "n"): // n*:3000, n127.0.0.1:3000 or n[::1]:3000
			if n, err := strconv.Atoi(l[strings.LastIndexByte(l, ':')+1:]); err == nil && !slices.Contains(r[pid], n) {
				r[pid] = append(r[pid], n)
			}
		}
	}
	return r, true
}
