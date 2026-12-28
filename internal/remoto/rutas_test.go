package remote

import (
	"bytes"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"
)

// CA-6: da igual por dónde se parta la salida.
func TestRutas(t *testing.T) {
	const there, here = "/home/yo/.trun/work/mac-1a/api@principal-9f", "/Users/yo/Documents/mi api"
	enters := "FAILED " + there + "/tests/a.py:3\n/home/yo/otra cosa\nfile://" + there + "/x.ts:1:2 y " + there + "\n/home/yo/.trun/work/mac-1a/ap"
	want := strings.ReplaceAll(enters, there, here)
	for seed := range 300 {
		r := rand.New(rand.NewSource(int64(seed)))
		var b bytes.Buffer
		w := NewPaths(&b, here, there, "/otra/forma")
		for x := []byte(enters); len(x) > 0; {
			n := 1 + r.Intn(min(len(x), 40))
			if k, err := w.Write(x[:n]); k != n || err != nil {
				t.Fatal(k, err)
			}
			x = x[n:]
		}
		w.Drain()
		if b.String() != want {
			t.Fatalf("semilla %d:\n%s\nse esperaba\n%s", seed, b.String(), want)
		}
	}
	// Lo retenido no espera al siguiente trozo: un «¿seguir? /» se ve enseguida.
	var b bytes.Buffer
	w := NewPaths(&b, here, there)
	_, _ = w.Write([]byte("¿seguir? /"))
	for i := 0; i < 100; i++ {
		time.Sleep(5 * time.Millisecond)
		w.mu.Lock()
		s := b.String()
		w.mu.Unlock()
		if s == "¿seguir? /" {
			return
		}
	}
	t.Error("se ha quedado retenido")
}

func TestTraducir(t *testing.T) {
	de := []string{"/p/web/a.ts", "--root=/p/web", "/p/web2/a", "X=/p/web:/p/web/b", "src/a"}
	want := []string{"/c/x/a.ts", "--root=/c/x", "/p/web2/a", "X=/c/x:/c/x/b", "src/a"}
	if r := translate(de, "/p/web", "/c/x"); !slices.Equal(r, want) {
		t.Errorf("%q", r)
	}
}
