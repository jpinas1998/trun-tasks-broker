package proc

import "golang.org/x/sys/unix"

// From <sys/resource.h>, which x/sys does not bring.
const (
	prioDarwinProcess = 4
	prioDarwinBG      = 0x1000
)

// ECores keeps processes on the efficiency cores, or gives them all the cores back. It has to be
// put from outside: what `taskpolicy -b` puts on launching a program is a request of the program
// itself, and nobody else can take it away (`taskpolicy -B -p` says it has, and it has not). The
// children are born as their parents are.
func ECores(ps []Proc, only bool) {
	v := 0
	if only {
		v = prioDarwinBG
	}
	for _, p := range ps {
		_ = unix.Setpriority(prioDarwinProcess, p.PID, v)
	}
}
