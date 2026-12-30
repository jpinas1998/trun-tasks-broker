package text

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestDuration(t *testing.T) {
	for d, e := range map[time.Duration]string{
		850 * time.Millisecond: "850 ms", 3200 * time.Millisecond: "3.2 s", 42 * time.Second: "42 s",
		102 * time.Second: "1 m 42 s", 125 * time.Minute: "2 h 05 m", 185 * time.Second: "3 m 05 s"} {
		if r := Duration(d); r != e {
			t.Errorf("%v → %q", d, r)
		}
	}
}

func TestCensor(t *testing.T) { // RNF-14
	v := strings.Repeat("ab", 6) // a made-up value that gitleaks does not mistake for a real one
	c := NewCensor([]string{"MI_TOKEN=" + v, "HOME=/Users/x", "SHORT_KEY=1"})
	var b bytes.Buffer
	r := &LogFile{W: &b, C: c}
	for _, s := range []string{"uses " + v[:6], v[6:] + " and\nAWS_SECRET_ACCESS_KEY=xyz end\nHOME=/Users/x", "\nDB_PASSWORD='a b' ok"} {
		r.Write([]byte(s))
	}
	r.Shut()
	if e := "uses *** and\nAWS_SECRET_ACCESS_KEY=*** end\nHOME=/Users/x\nDB_PASSWORD=*** ok"; b.String() != e {
		t.Errorf("%q", b.String())
	}

	c = NewCensor([]string{"PIP_INDEX_URL=https://me:" + v + "@host/simple", "PAGE=http://localhost:3000/@me"})
	if s := c.Redact("cannot reach https://me:" + v + "@host/simple/x, nor http://localhost:3000/@me"); s != "cannot reach https***host/simple/x, nor http://localhost:3000/@me" {
		t.Error(s)
	}
	c = NewCensor([]string{"PIP_EXTRA_INDEX_URL=https://me:first-one@a/x https://me:second-one@b/x", "KEYCLOAK_URL=postgres://kc:third-one@db/kc?sslmode=disable"})
	if s := c.Redact("https://me:second-one@b/y and postgres://kc:third-one@db/kc"); s != "https***b/y and postgres***db/kc" {
		t.Error(s)
	}
}
