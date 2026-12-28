package system

import "golang.org/x/sys/unix"

// NucleosPE devuelve los núcleos de rendimiento y de eficiencia; 0, 0 si la
// máquina no los distingue.
func CoresPE() (p, e int) {
	a, err1 := unix.SysctlUint32("hw.perflevel0.logicalcpu")
	b, err2 := unix.SysctlUint32("hw.perflevel1.logicalcpu")
	if err1 != nil || err2 != nil {
		return 0, 0
	}
	return int(a), int(b)
}

// Memoria total y en uso, en bytes; 0 si no se sabe.
func Memory() (total, usedOne int64) {
	t, err1 := unix.SysctlUint64("hw.memsize")
	freePort, err2 := unix.SysctlUint32("kern.memorystatus_level") // % disponible
	if err1 != nil || err2 != nil {
		return 0, 0
	}
	return int64(t), int64(t) / 100 * int64(100-min(100, freePort))
}
