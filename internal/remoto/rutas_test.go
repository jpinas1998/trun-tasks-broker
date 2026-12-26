package remoto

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
	const alli, aqui = "/home/yo/.trun/work/mac-1a/api@principal-9f", "/Users/yo/Documents/mi api"
	entra := "FAILED " + alli + "/tests/a.py:3\n/home/yo/otra cosa\nfile://" + alli + "/x.ts:1:2 y " + alli + "\n/home/yo/.trun/work/mac-1a/ap"
	quiere := strings.ReplaceAll(entra, alli, aqui)
	for semilla := range 300 {
		r := rand.New(rand.NewSource(int64(semilla)))
		var b bytes.Buffer
		w := NuevasRutas(&b, aqui, alli, "/otra/forma")
		for x := []byte(entra); len(x) > 0; {
			n := 1 + r.Intn(min(len(x), 40))
			if k, err := w.Write(x[:n]); k != n || err != nil {
				t.Fatal(k, err)
			}
			x = x[n:]
		}
		w.Vaciar()
		if b.String() != quiere {
			t.Fatalf("semilla %d:\n%s\nse esperaba\n%s", semilla, b.String(), quiere)
		}
	}
	// Lo retenido no espera al siguiente trozo: un «¿seguir? /» se ve enseguida.
	var b bytes.Buffer
	w := NuevasRutas(&b, aqui, alli)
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
	quiere := []string{"/c/x/a.ts", "--root=/c/x", "/p/web2/a", "X=/c/x:/c/x/b", "src/a"}
	if r := traducir(de, "/p/web", "/c/x"); !slices.Equal(r, quiere) {
		t.Errorf("%q", r)
	}
}
