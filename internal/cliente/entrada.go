package cliente

import (
	"io"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// entrada dice qué hay en la entrada estándar: si ya trae datos, o si es una tubería que
// todavía no ha mandado nada ni se ha cerrado (R-8).
func entrada() (datos, callada bool) {
	st, err := os.Stdin.Stat()
	switch {
	case err != nil, st.Mode()&os.ModeCharDevice != 0:
		return false, false
	case st.Mode().IsRegular():
		n, err := os.Stdin.Seek(0, io.SeekCurrent)
		return err == nil && st.Size() > n, false
	}
	// Lo que hay a la izquierda de la tubería puede tardar un instante en escribir.
	return hayDatos(50 * time.Millisecond)
}

func hayDatos(espera time.Duration) (datos, callada bool) {
	fd := int(os.Stdin.Fd())
	ps := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	n, err := unix.Poll(ps, int(espera.Milliseconds()))
	if err == unix.EINTR || err == nil && n == 0 {
		return false, true
	}
	if err != nil {
		return false, false
	}
	k, err := unix.IoctlGetInt(fd, fionread)
	return err == nil && k > 0, false // sin datos y con aviso: se ha cerrado
}

// vigilarEntrada avisa cuando una tubería callada trae datos, o cuando se cierra sin
// haberlos traído.
func vigilarEntrada() <-chan bool {
	ch := make(chan bool, 1)
	go func() {
		for {
			if datos, callada := hayDatos(time.Second); !callada {
				ch <- datos
				return
			}
		}
	}()
	return ch
}
