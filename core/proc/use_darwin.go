package proc

import (
	"math/bits"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// usageInfo is the rusage_info_v0 of <sys/resource.h>.
type usageInfo struct {
	uuid             [16]byte
	user, system     uint64 // in units of the clock of the processor
	idle, interrupts uint64
	pageIns, wired   uint64
	resident         uint64
	footprint        uint64 // also what the system has compressed or taken to disk, as in Activity Monitor
	started, ended   uint64
}

const callPIDUsage = 9 // PROC_INFO_CALL_PIDRUSAGE

// ticksPerSecond of that clock: 24 million on Apple Silicon and a thousand million on Intel.
var ticksPerSecond = sync.OnceValue(func() uint64 {
	if n, err := unix.SysctlUint64("hw.tbfrequency"); err == nil && n > 0 {
		return n
	}
	return uint64(time.Second)
})

// UseOf a process, as told by the system; false if it is no longer there or belongs to somebody
// else. The wrapper of libSystem, proc_pid_rusage, cannot be called without cgo; if this number
// ever stopped being valid, the job would come out as not measured.
func UseOf(pid int) (u Use, ok bool) {
	var t usageInfo
	if _, _, e := syscall.Syscall6(syscall.SYS_PROC_INFO, callPIDUsage, uintptr(pid), 0, 0, uintptr(unsafe.Pointer(&t)), 0); e != 0 {
		return u, false
	}
	high, low := bits.Mul64(t.user+t.system, uint64(time.Second))
	ns, _ := bits.Div64(high, low, ticksPerSecond())
	return Use{CPU: time.Duration(ns), RAM: int64(t.footprint)}, true
}
