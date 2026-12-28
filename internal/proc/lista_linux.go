package proc

import (
	"os"
	"strconv"
	"strings"
)

func List() []Proc {
	ds, _ := os.ReadDir("/proc")
	var r []Proc
	for _, d := range ds {
		pid, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + d.Name() + "/stat")
		if err != nil {
			continue
		}
		s := string(b)
		f := strings.Fields(s[strings.LastIndexByte(s, ')')+1:]) // el nombre puede llevar espacios
		if len(f) < 20 {
			continue
		}
		pp, _ := strconv.Atoi(f[1])
		pg, _ := strconv.Atoi(f[2])
		in, _ := strconv.ParseInt(f[19], 10, 64)
		r = append(r, Proc{PID: pid, PPID: pp, PGID: pg, StartedAt: in, Zombie: f[0] == "Z"})
	}
	return r
}
