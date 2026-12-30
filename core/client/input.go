package client

import (
	"io"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// input says what there is on standard input: whether it already brings data, or whether it is a
// pipe that has not sent anything yet and has not been closed (R-8).
func input() (data, quiet bool) {
	// What is to the left of the pipe may take an instant to write.
	return inputWithin(50 * time.Millisecond)
}

func inputWithin(waits time.Duration) (data, quiet bool) {
	st, err := os.Stdin.Stat()
	switch {
	case err != nil, st.Mode()&os.ModeCharDevice != 0:
		return false, false
	case st.Mode().IsRegular():
		n, err := os.Stdin.Seek(0, io.SeekCurrent)
		return err == nil && st.Size() > n, false
	}
	return hasData(waits)
}

func hasData(waits time.Duration) (data, quiet bool) {
	fd := int(os.Stdin.Fd())
	ps := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	n, err := unix.Poll(ps, int(waits.Milliseconds()))
	if err == unix.EINTR || err == nil && n == 0 {
		return false, true
	}
	if err != nil {
		return false, false
	}
	k, err := unix.IoctlGetInt(fd, fionread)
	return err == nil && k > 0, false // no data and a notice: it was closed
}

// watchInput says when a silent pipe brings data, or when it is closed without having brought
// any.
func watchInput() <-chan bool {
	ch := make(chan bool, 1)
	go func() {
		for {
			if data, quiet := hasData(time.Second); !quiet {
				ch <- data
				return
			}
		}
	}()
	return ch
}
