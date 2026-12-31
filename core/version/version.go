// Package version says which trun this is and which of two is newer (0002, R-13).
package version

import (
	"strconv"
	"strings"
)

// Set by the build (Makefile).
var (
	Number = "0.3.1"
	Date   = "0" // seconds since 1970 of the commit, or of the build if there are uncommitted changes
)

// Full is what machines tell each other: if it does not match, no jobs are sent.
func Full() string { return Number + "+" + Date }

// Short is the one that is shown.
func Short(v string) string { n, _, _ := strings.Cut(v, "+"); return n }

func parts(v string) (r [4]int64) {
	n, f, _ := strings.Cut(v, "+")
	for i, p := range strings.SplitN(n, ".", 3) {
		r[i], _ = strconv.ParseInt(p, 10, 64)
	}
	r[3], _ = strconv.ParseInt(f, 10, 64)
	return r
}

// Compare gives -1 if a is older than b, 1 if it is newer and 0 if they are the same.
func Compare(a, b string) int {
	x, y := parts(a), parts(b)
	for i := range x {
		if x[i] < y[i] {
			return -1
		}
		if x[i] > y[i] {
			return 1
		}
	}
	return 0
}
