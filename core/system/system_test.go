package system

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// With half the cores burning, the measure cannot say that the CPU is free, not even with two
// readers at once.
func TestMeasureCPUUnderLoad(t *testing.T) {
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
			t.Errorf("CPU at %.0f %% with half of the cores busy", v)
		}
	}
}

func TestWhoListens(t *testing.T) {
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

// Deleting a file that has another name outside the folder frees nothing: uv and pnpm do that on Linux.
func TestSizeWithLinks(t *testing.T) {
	d, cache := t.TempDir(), t.TempDir()
	for _, f := range []string{filepath.Join(d, "own"), filepath.Join(cache, "x"), filepath.Join(d, "twice")} {
		if err := os.WriteFile(f, make([]byte, 1<<20), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for from, to := range map[string]string{filepath.Join(cache, "x"): filepath.Join(d, "x"), filepath.Join(d, "twice"): filepath.Join(d, "again")} {
		if err := os.Link(from, to); err != nil {
			t.Fatal(err)
		}
	}
	all, own := Written(d, time.Now().Add(-time.Hour))
	if n := Size(d); n != all || all < 2<<20 || all > 2<<20+64<<10 || own != 2<<20+2*PerFile {
		t.Errorf("%d and %d, of which %d are its own", n, all, own)
	}
	if _, own = Written(d, time.Now().Add(time.Hour)); own != 2*PerFile {
		t.Errorf("%d, and nothing has been written afterwards", own)
	}
}

// 0008, R-3: the versions of Flutter that fvm has whole, where the terminal of the person says.
func TestFlutters(t *testing.T) {
	d := t.TempDir()
	for _, f := range []string{"versions/3.47.9/bin/cache/dart-sdk", "versions/3.48.0/bin", "versions/stable/bin/cache/dart-sdk", "bin"} {
		if err := os.MkdirAll(filepath.Join(d, f), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(d, "bin/fvm"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + d + "/bin", "FVM_CACHE_PATH=" + d}
	if vs := Flutters(env); !slices.Equal(vs, []string{"3.47.9"}) {
		t.Errorf("%q", vs)
	}
	if caps := PresentOnes(env); !slices.Contains(caps, "fvm") || !slices.Contains(caps, "flutter3.47.9") || slices.Contains(caps, "flutter") {
		t.Errorf("%q", caps)
	}
	t.Setenv("HOME", d)
	if vs := Flutters(nil); len(vs) != 0 {
		t.Errorf("without the variable it looks in ~/fvm: %q", vs)
	}
}
