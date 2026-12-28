package system

import (
	"fmt"
	"net"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Con la mitad de los núcleos quemando, la medida no puede decir que la CPU está
// libre, tampoco con dos lectores a la vez.
func TestMedirCPUConCarga(t *testing.T) {
	var end atomic.Bool
	defer end.Store(true)
	for range max(1, runtime.NumCPU()/2) {
		go func() {
			for n := 0; !end.Load(); n++ {
			}
		}()
	}
	other := CPU{Window: time.Second}
	for range 5 {
		c := CPU{Window: time.Second}
		c.Measure()
		other.Measure()
		time.Sleep(200 * time.Millisecond)
		if v := c.Measure(); v < 30 {
			t.Errorf("CPU al %.0f %% con la mitad de los núcleos ocupados", v)
		}
	}
}

func TestQuienEscucha(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	p := l.Addr().(*net.TCPAddr).Port
	if q := WhoListens(p); !strings.Contains(q, fmt.Sprintf("(PID %d)", os.Getpid())) {
		t.Errorf("%q", q)
	}
}
