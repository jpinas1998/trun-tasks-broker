package proc

import (
	"net"
	"os"
	"slices"
	"strconv"
	"testing"
)

// 0016, CA-7: the ports a process listens on, in either family, and nothing of another one.
func TestListening(t *testing.T) {
	var want []int
	for _, a := range []string{"127.0.0.1:0", "[::1]:0", ":0"} {
		l, err := net.Listen("tcp", a)
		if err != nil {
			t.Logf("%s: %v", a, err) // without IPv6
			continue
		}
		defer l.Close()
		want = append(want, l.Addr().(*net.TCPAddr).Port)
	}
	c, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(want[0]))) // a connection is not a port that is open
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	me := os.Getpid()
	r, ok := Listening([]int{me, os.Getppid()})
	got := r[me]
	slices.Sort(got)
	slices.Sort(want)
	if !ok || !slices.Equal(got, want) {
		t.Errorf("%v (%v), and not %v", got, ok, want)
	}
	if other := r[os.Getppid()]; slices.ContainsFunc(want, func(n int) bool { return slices.Contains(other, n) }) {
		t.Errorf("of the parent: %v", other)
	}
	if r, ok := Listening(nil); !ok || len(r) != 0 {
		t.Errorf("of nobody: %v (%v)", r, ok)
	}
}
