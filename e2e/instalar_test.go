package e2e

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// casaNueva es un equipo sin trun: una carpeta personal vacía.
func casaNueva(t *testing.T, falsos map[string]string) (home string, correrGuion func(url string) salida) {
	home = t.TempDir()
	bin := t.TempDir()
	for n, s := range falsos {
		os.WriteFile(filepath.Join(bin, n), []byte("#!/bin/sh\n"+s+"\n"), 0o755)
	}
	return home, func(url string) salida {
		c := exec.Command("sh", "-c", "curl -fsSL "+url+"/instalar | sh")
		c.Env = []string{"HOME=" + home, "PATH=" + bin + ":/usr/bin:/bin:/usr/sbin:/sbin", "SHELL=/bin/bash", "TRUN_SIN_SERVICIO=1", "TRUN_TAILSCALE=/no/existe"}
		return correr(c)
	}
}

func ficheros(d string) (r []string) {
	filepath.WalkDir(d, func(p string, e os.DirEntry, _ error) error {
		if p != d {
			r = append(r, strings.TrimPrefix(p, d+"/"))
		}
		return nil
	})
	return r
}

// CA-1 (la parte de la línea) y CA-16.
func TestInstalarConUnaLinea(t *testing.T) {
	t.Parallel()
	c := nuevaCasa(t, "a")
	a := c.eq["a"]
	a.trun("status")
	url := fmt.Sprintf("http://127.0.0.1:%d", a.puerto)
	a.hasta("sirve la línea", 10*time.Second, func() bool {
		r, err := http.Get(url + "/instalar")
		if err != nil {
			return false
		}
		r.Body.Close()
		_, err = os.Stat(filepath.Join(a.home, "bin", "versiones.json"))
		return r.StatusCode == 200 && err == nil
	})

	home, instalar := casaNueva(t, nil)
	r := instalar(url)
	if r.cod != 0 {
		t.Fatalf("%+v", r)
	}
	contiene(t, r.out, ".local/bin/trun", "Listo", "export PATH=")
	if v := correr(exec.Command(filepath.Join(home, ".local/bin/trun"), "--version")); !strings.HasPrefix(v.out, "trun ") {
		t.Errorf("%+v", v)
	}
	clave, _ := os.ReadFile(filepath.Join(home, ".trun", "instalador"))
	if len(strings.TrimSpace(string(clave))) != 43 {
		t.Errorf("clave del instalador: %q", clave)
	}
	if _, err := os.Stat(filepath.Join(home, ".trun", "bin", "versiones.json")); err != nil {
		t.Error("no puede instalar a su vez en otros")
	}
	if _, err := os.Stat(filepath.Join(home, ".claude")); err == nil {
		t.Error("tocó los ajustes del agente")
	}
	// Otra vez, con configuración propia y un trun más nuevo: no se toca nada.
	os.WriteFile(filepath.Join(home, ".trun", "config.toml"), []byte("# mía\n"), 0o600)
	os.WriteFile(filepath.Join(home, ".local/bin/trun"), []byte("#!/bin/sh\necho trun 9.0.0+1\n"), 0o755)
	if r = instalar(url); r.cod != 0 || !strings.Contains(r.out, "más nuevo") {
		t.Errorf("%+v", r)
	}
	b, _ := os.ReadFile(filepath.Join(home, ".trun", "config.toml"))
	if p, _ := os.ReadFile(filepath.Join(home, ".local/bin/trun")); string(b) != "# mía\n" || !strings.Contains(string(p), "9.0.0") {
		t.Errorf("cambió lo que ya había: %q", b)
	}

	// Lo que no puede ser, lo dice y no deja nada.
	for que, x := range map[string]struct {
		falsos map[string]string
		texto  string
	}{
		"root":      {map[string]string{"id": "echo 0"}, "como root"},
		"windows":   {map[string]string{"uname": "case $1 in -s) echo MINGW64_NT;; *) echo x86_64;; esac"}, "todavía no funciona en MINGW64_NT"},
		"linux arm": {map[string]string{"uname": "case $1 in -s) echo Linux;; *) echo aarch64;; esac"}, "no tiene el programa para este sistema"},
	} {
		home, instalar := casaNueva(t, x.falsos)
		if r := instalar(url); r.cod == 0 || !strings.Contains(r.err, x.texto) || len(ficheros(home)) != 0 {
			t.Errorf("%s: %+v\n%v", que, r, ficheros(home))
		}
	}

	// Cortada a la mitad: el guion, y el programa.
	for _, corta := range []string{"/instalar", "/trun-"} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
			o, err := http.Get(url + q.URL.Path)
			if err != nil {
				return
			}
			defer o.Body.Close()
			b, _ := io.ReadAll(o.Body)
			if q.URL.Path == "/instalar" {
				b = []byte(strings.ReplaceAll(string(b), url, "http://"+q.Host))
			}
			w.WriteHeader(o.StatusCode)
			if strings.HasPrefix(q.URL.Path, corta) && !strings.HasSuffix(q.URL.Path, "sha256") {
				b = b[:len(b)/2]
			}
			w.Write(b)
		}))
		home, instalar := casaNueva(t, nil)
		if r := instalar(s.URL); r.cod == 0 && corta != "/instalar" || len(ficheros(home)) != 0 {
			t.Errorf("cortada en %s: %+v\n%v", corta, r, ficheros(home))
		}
		s.Close()
	}

	// De otra cuenta, no se sirve.
	a.escribir(filepath.Join(a.ts, "quien"), `{"Node":{"StableID":"z","Name":"ajeno.y.","User":2},"UserProfile":{"ID":2}}`)
	if r, err := http.Get(url + "/instalar"); err == nil {
		t.Errorf("servida a otra cuenta: %d", r.StatusCode)
	}
	// Ni por la wifi, aunque el puerto esté abierto en todas las redes.
	d := nuevaCasa(t, "x", "y")
	d.vincula("x", "y")
	x, err := net.Dial("tcp", fmt.Sprintf("[::1]:%d", d.eq["x"].puerto))
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	fmt.Fprintf(x, "GET /instalar HTTP/1.0\r\n\r\n")
	x.SetReadDeadline(time.Now().Add(3 * time.Second))
	if b, _ := io.ReadAll(x); len(b) != 0 {
		t.Errorf("servida por la wifi: %q", b)
	}
}
