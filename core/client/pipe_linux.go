package client

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// watchPipe gives what says whether something has been put into a pipe since now, whether or not
// anybody has read it; nil if it cannot be known. Its date does not say so: since Linux 6.15 it stays
// still in the ones the shell makes.
func watchPipe(f *os.File) func() bool {
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		return nil
	}
	if _, err := unix.InotifyAddWatch(fd, fmt.Sprintf("/proc/self/fd/%d", f.Fd()), unix.IN_MODIFY); err != nil {
		unix.Close(fd)
		return nil
	}
	written := false
	return func() bool {
		n, _ := unix.Read(fd, make([]byte, 4096))
		written = written || n > 0
		return written
	}
}
