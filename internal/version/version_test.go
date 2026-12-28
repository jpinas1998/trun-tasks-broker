package version

import "testing"

func TestComparar(t *testing.T) {
	for _, c := range []struct {
		a, b string
		r    int
	}{{"0.2.0+5", "0.2.0+5", 0}, {"0.2.0+5", "0.2.0+6", -1}, {"0.10.0+1", "0.9.0+9", 1}, {"1.0.0+0", "0.9.9+99", 1}, {"0.1.0", "0.1.0+1", -1}, {"", "0.1.0", -1}} {
		if r := Compare(c.a, c.b); r != c.r {
			t.Errorf("%s and %s: %d", c.a, c.b, r)
		}
		if r := Compare(c.b, c.a); r != -c.r {
			t.Errorf("%s and %s: %d", c.b, c.a, r)
		}
	}
}
