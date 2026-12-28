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

// newHomeDir is a machine without trun: an empty home folder.
func newHomeDir(t *testing.T, fakes map[string]string) (home string, runScript func(url string) output) {
	home = t.TempDir()
	bin := t.TempDir()
	for n, s := range fakes {
		os.WriteFile(filepath.Join(bin, n), []byte("#!/bin/sh\n"+s+"\n"), 0o755)
	}
	return home, func(url string) output {
		c := exec.Command("sh", "-c", "curl -fsSL "+url+"/instalar | sh")
		c.Env = []string{"HOME=" + home, "PATH=" + bin + ":/usr/bin:/bin:/usr/sbin:/sbin", "SHELL=/bin/bash", "TRUN_SIN_SERVICIO=1", "TRUN_TAILSCALE=/no/existe"}
		return runCmd(c)
	}
}

func files(d string) (r []string) {
	filepath.WalkDir(d, func(p string, e os.DirEntry, _ error) error {
		if p != d {
			r = append(r, strings.TrimPrefix(p, d+"/"))
		}
		return nil
	})
	return r
}

// CA-1 (the part about the line) and CA-16.
func TestInstalarConUnaLinea(t *testing.T) {
	t.Parallel()
	c := freshHome(t, "a")
	a := c.eq["a"]
	a.trun("status")
	url := fmt.Sprintf("http://127.0.0.1:%d", a.port)
	a.until("sirve la línea", 10*time.Second, func() bool {
		r, err := http.Get(url + "/instalar")
		if err != nil {
			return false
		}
		r.Body.Close()
		_, err = os.Stat(filepath.Join(a.home, "bin", "versiones.json"))
		return r.StatusCode == 200 && err == nil
	})

	home, install := newHomeDir(t, nil)
	r := install(url)
	if r.code != 0 {
		t.Fatalf("%+v", r)
	}
	contains(t, r.out, ".local/bin/trun", "Listo", "export PATH=")
	if v := runCmd(exec.Command(filepath.Join(home, ".local/bin/trun"), "--version")); !strings.HasPrefix(v.out, "trun ") {
		t.Errorf("%+v", v)
	}
	key, _ := os.ReadFile(filepath.Join(home, ".trun", "instalador"))
	if len(strings.TrimSpace(string(key))) != 43 {
		t.Errorf("clave del instalador: %q", key)
	}
	if _, err := os.Stat(filepath.Join(home, ".trun", "bin", "versiones.json")); err != nil {
		t.Error("no puede instalar a su vez en otros")
	}
	if _, err := os.Stat(filepath.Join(home, ".claude")); err == nil {
		t.Error("tocó los ajustes del agente")
	}
	// Again, with a configuration of its own and a newer trun: nothing is touched.
	os.WriteFile(filepath.Join(home, ".trun", "config.toml"), []byte("# mía\n"), 0o600)
	os.WriteFile(filepath.Join(home, ".local/bin/trun"), []byte("#!/bin/sh\necho trun 9.0.0+1\n"), 0o755)
	if r = install(url); r.code != 0 || !strings.Contains(r.out, "más nuevo") {
		t.Errorf("%+v", r)
	}
	b, _ := os.ReadFile(filepath.Join(home, ".trun", "config.toml"))
	if p, _ := os.ReadFile(filepath.Join(home, ".local/bin/trun")); string(b) != "# mía\n" || !strings.Contains(string(p), "9.0.0") {
		t.Errorf("cambió lo que ya había: %q", b)
	}

	// What cannot be is said, and nothing is left behind.
	for what, x := range map[string]struct {
		fakes map[string]string
		text  string
	}{
		"root":      {map[string]string{"id": "echo 0"}, "como root"},
		"windows":   {map[string]string{"uname": "case $1 in -s) echo MINGW64_NT;; *) echo x86_64;; esac"}, "todavía no funciona en MINGW64_NT"},
		"linux arm": {map[string]string{"uname": "case $1 in -s) echo Linux;; *) echo aarch64;; esac"}, "no tiene el programa para este sistema"},
	} {
		home, install := newHomeDir(t, x.fakes)
		if r := install(url); r.code == 0 || !strings.Contains(r.err, x.text) || len(files(home)) != 0 {
			t.Errorf("%s: %+v\n%v", what, r, files(home))
		}
	}

	// Cut halfway: the script, and the program.
	for _, cuts := range []string{"/instalar", "/trun-"} {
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
			if strings.HasPrefix(q.URL.Path, cuts) && !strings.HasSuffix(q.URL.Path, "sha256") {
				b = b[:len(b)/2]
			}
			w.Write(b)
		}))
		home, install := newHomeDir(t, nil)
		if r := install(s.URL); r.code == 0 && cuts != "/instalar" || len(files(home)) != 0 {
			t.Errorf("cortada en %s: %+v\n%v", cuts, r, files(home))
		}
		s.Close()
	}

	// From another account, it is not served.
	a.write(filepath.Join(a.ts, "quien"), `{"Node":{"StableID":"z","Name":"ajeno.y.","User":2},"UserProfile":{"ID":2}}`)
	if r, err := http.Get(url + "/instalar"); err == nil {
		t.Errorf("servida a otra cuenta: %d", r.StatusCode)
	}
	// Nor over the Wi-Fi, even if the port is open on every network.
	d := freshHome(t, "x", "y")
	d.linkTo("x", "y")
	x, err := net.Dial("tcp", fmt.Sprintf("[::1]:%d", d.eq["x"].port))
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
