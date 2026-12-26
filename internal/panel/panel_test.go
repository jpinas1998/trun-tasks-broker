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
	l, err := abrirLlaves()
	if err != nil {
		t.Fatal(err)
	}
	c := l.codigo()
	l.codigos[huella(c)] = time.Now().Add(-time.Second)
	if _, _, ok := l.entrar(c); ok {
		t.Error("vale un código caducado")
	}
	if c = l.codigo(); l.codigos[huella(c)].After(time.Now().Add(30 * time.Second)) {
		t.Error("un código dura más de 30 s")
	}
	llave, vence, ok := l.entrar(c)
	if !ok || vence.Before(time.Now().Add(29*24*time.Hour)) {
		t.Fatal("no entra", vence)
	}
	if _, _, ok := l.entrar(c); ok {
		t.Error("un código vale dos veces")
	}
	b, _ := os.ReadFile(rutaSesiones())
	if len(b) == 0 || strings.Contains(string(b), llave) {
		t.Errorf("la llave está en el disco: %s", b)
	}
	for _, f := range []string{rutaSesiones(), rutaToken()} {
		if st, err := os.Stat(f); err != nil || st.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", f, st.Mode(), err)
		}
	}
	m, err := abrirLlaves()
	if err != nil || m.token != l.token || m.sesiones[huella(llave)] == 0 {
		t.Fatal("al reiniciar se pierde la sesión o cambia el token", err)
	}
	m.sesiones[huella(llave)] -= 1000
	for range maxSesion {
		m.entrar(m.codigo())
	}
	if m.sesiones[huella(llave)] != 0 || len(m.sesiones) != maxSesion {
		t.Errorf("hay %d sesiones", len(m.sesiones))
	}
}

// CA-3 y CA-17: las pantallas no piden nada fuera, no convierten texto en HTML y caben en
// menos de 1 MB.
func TestPantallasSinNadaDeFuera(t *testing.T) {
	fuera := regexp.MustCompile(`(?:https?:)?//[a-z0-9-]+\.[a-z0-9.-]+[^\s'"` + "`" + `)]*`)
	enlaces := map[string]bool{"http://www.w3.org/2000/svg": true, "https://tailscale.com/download": true, "https://login.tailscale.com/admin/machines": true}
	html := regexp.MustCompile(`innerHTML|outerHTML|insertAdjacentHTML|document\.write|\beval\(|new Function|srcdoc|DOMParser`)
	total := 0
	err := fs.WalkDir(web, "web", func(ruta string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := web.ReadFile(ruta)
		total += len(b)
		switch filepath.Ext(ruta) {
		case ".js", ".css", ".html", ".svg":
			for _, u := range fuera.FindAllString(string(b), -1) {
				if !enlaces[u] {
					t.Errorf("%s lleva fuera: %s", ruta, u)
				}
			}
			if m := html.FindString(string(b)); m != "" {
				t.Errorf("%s usa %s", ruta, m)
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
	if err := config.EscribirAtomico(rutaToken(), []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if l, err := abrirLlaves(); err != nil || len(l.token) < 40 {
		t.Errorf("%v %v", l, err)
	}
}

// CA-9: si se corta lo que llega de otro equipo, la página lo sabe y la vuelve a pedir; no lo
// toma por el final.
func TestEnDirecto(t *testing.T) {
	for nombre, x := range map[string]struct {
		lee    io.Reader
		quiero trozo
	}{
		"acaba":    {strings.NewReader("hola\nadi"), trozo{Texto: "hola", Resto: "adi", Lineas: 1, Termina: true}},
		"se cortó": {io.MultiReader(strings.NewReader("hola\n"), iotest.ErrReader(io.ErrUnexpectedEOF)), trozo{Falla: true}},
	} {
		var ult trozo
		enDirecto(t.Context(), x.lee, func(y trozo) { ult = y })
		if ult != x.quiero {
			t.Errorf("%s: %+v", nombre, ult)
		}
	}
}
