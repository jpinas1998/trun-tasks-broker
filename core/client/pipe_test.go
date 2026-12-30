package client

import (
	"os"
	"testing"
	"time"
)

// 0006, R-11: what came through a pipe is known even if the command has already read it, and closing
// it is not bringing anything.
func TestWatchPipe(t *testing.T) {
	for _, brings := range []bool{true, false} {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		written := watchPipe(r)
		if written == nil || written() {
			t.Fatal("it says something came through as soon as it starts")
		}
		time.Sleep(20 * time.Millisecond) // on macOS it is known by the date
		if brings {
			w.WriteString("yes\n")
			r.Read(make([]byte, 10))
		}
		w.Close()
		for range 2 {
			if written() != brings {
				t.Errorf("with data %v, it says %v", brings, !brings)
			}
		}
		r.Close()
	}
}
