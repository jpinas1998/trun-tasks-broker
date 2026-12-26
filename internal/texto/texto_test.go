package texto

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestDuracion(t *testing.T) {
	for d, e := range map[time.Duration]string{
		850 * time.Millisecond: "850 ms", 3200 * time.Millisecond: "3,2 s", 42 * time.Second: "42 s",
		102 * time.Second: "1 m 42 s", 125 * time.Minute: "2 h 05 m", 185 * time.Second: "3 m 05 s"} {
		if r := Duracion(d); r != e {
			t.Errorf("%v → %q", d, r)
		}
	}
}

func TestCensor(t *testing.T) { // RNF-14
	v := strings.Repeat("ab", 6) // un valor inventado que gitleaks no confunda con uno real
	c := NuevoCensor([]string{"MI_TOKEN=" + v, "HOME=/Users/x", "CORTO_KEY=1"})
	var b bytes.Buffer
	r := &Registro{W: &b, C: c}
	for _, s := range []string{"usa " + v[:6], v[6:] + " y\nAWS_SECRET_ACCESS_KEY=xyz fin\nHOME=/Users/x", "\nDB_PASSWORD='a b' ok"} {
		r.Write([]byte(s))
	}
	r.Cerrar()
	if e := "usa *** y\nAWS_SECRET_ACCESS_KEY=*** fin\nHOME=/Users/x\nDB_PASSWORD=*** ok"; b.String() != e {
		t.Errorf("%q", b.String())
	}
}
