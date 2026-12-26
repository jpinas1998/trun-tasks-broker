package proc

import "golang.org/x/sys/unix"

func Lista() []Proc {
	ks, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil
	}
	r := make([]Proc, 0, len(ks))
	for i := range ks {
		k := &ks[i]
		r = append(r, Proc{
			PID: int(k.Proc.P_pid), PPID: int(k.Eproc.Ppid), PGID: int(k.Eproc.Pgid),
			Inicio: k.Proc.P_starttime.Sec*1e6 + int64(k.Proc.P_starttime.Usec),
			Zombi:  k.Proc.P_stat == 5, // SZOMB
		})
	}
	return r
}
