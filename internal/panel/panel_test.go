package panel

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"trun/internal/config"
)

// CA-2: un código vale una vez y medio minuto; la llave no está en el disco; la sesión
// sobrevive a un reinicio, y la que hace veintiuna echa a la más vieja.
func TestLlaves(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	l, err := openKeys()
	if err != nil {
		t.Fatal(err)
	}
	c := l.code()
	l.codes[fingerprint(c)] = time.Now().Add(-time.Second)
	if _, _, ok := l.enter(c); ok {
		t.Error("vale un código caducado")
	}
	if c = l.code(); l.codes[fingerprint(c)].After(time.Now().Add(30 * time.Second)) {
		t.Error("un código dura más de 30 s")
	}
	token, expires, ok := l.enter(c)
	if !ok || expires.Before(time.Now().Add(29*24*time.Hour)) {
		t.Fatal("no entra", expires)
	}
	if _, _, ok := l.enter(c); ok {
		t.Error("un código vale dos veces")
	}
	b, _ := os.ReadFile(sessionsPath())
	if len(b) == 0 || strings.Contains(string(b), token) {
		t.Errorf("la llave está en el disco: %s", b)
	}
	for _, f := range []string{sessionsPath(), tokenPath()} {
		if st, err := os.Stat(f); err != nil || st.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", f, st.Mode(), err)
		}
	}
	m, err := openKeys()
	if err != nil || m.token != l.token || m.sessions[fingerprint(token)] == 0 {
		t.Fatal("al reiniciar se pierde la sesión o cambia el token", err)
	}
	m.sessions[fingerprint(token)] -= 1000
	for range maxSession {
		m.enter(m.code())
	}
	if m.sessions[fingerprint(token)] != 0 || len(m.sessions) != maxSession {
		t.Errorf("hay %d sesiones", len(m.sessions))
	}
}

// CA-3 y CA-17: las pantallas no piden nada fuera, no convierten texto en HTML y caben en
// menos de 1 MB.
func TestPantallasSinNadaDeFuera(t *testing.T) {
	away := regexp.MustCompile(`(?:https?:)?//[a-z0-9-]+\.[a-z0-9.-]+[^\s'"` + "`" + `)]*`)
	links := map[string]bool{"http://www.w3.org/2000/svg": true, "https://tailscale.com/download": true, "https://login.tailscale.com/admin/machines": true}
	html := regexp.MustCompile(`innerHTML|outerHTML|insertAdjacentHTML|document\.write|\beval\(|new Function|srcdoc|DOMParser`)
	total := 0
	err := fs.WalkDir(web, "web", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := web.ReadFile(path)
		total += len(b)
		switch filepath.Ext(path) {
		case ".js", ".css", ".html", ".svg":
			for _, u := range away.FindAllString(string(b), -1) {
				if !links[u] {
					t.Errorf("%s lleva fuera: %s", path, u)
				}
			}
			if m := html.FindString(string(b)); m != "" {
				t.Errorf("%s usa %s", path, m)
			}
		}
		return err
	})
	if err != nil || total == 0 || total > 1<<20 {
		t.Errorf("%d bytes, %v", total, err)
	}
}

// El token se vuelve a hacer si el fichero se estropea.
func TestTokenRoto(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	if err := config.WriteAtomic(tokenPath(), []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if l, err := openKeys(); err != nil || len(l.token) < 40 {
		t.Errorf("%v %v", l, err)
	}
}

// CA-9: si se corta lo que llega de otro equipo, la página lo sabe y la vuelve a pedir; no lo
// toma por el final.
func TestEnDirecto(t *testing.T) {
	for name, x := range map[string]struct {
		reads io.Reader
		iWant chunk
	}{
		"acaba":    {strings.NewReader("hola\nadi"), chunk{TextLine: "hola", Rest: "adi", Lines: 1, Ends: true}},
		"se cortó": {io.MultiReader(strings.NewReader("hola\n"), iotest.ErrReader(io.ErrUnexpectedEOF)), chunk{Fails: true}},
	} {
		var lastIdx chunk
		tail(t.Context(), x.reads, func(y chunk) { lastIdx = y })
		if lastIdx != x.iWant {
			t.Errorf("%s: %+v", name, lastIdx)
		}
	}
}
