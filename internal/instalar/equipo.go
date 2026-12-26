package instalar

import (
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"trun/internal/cliente"
	"trun/internal/config"
	"trun/internal/daemon"
	"trun/internal/programas"
	"trun/internal/shell"
	"trun/internal/sistema"
	"trun/internal/version"
)

//go:embed guion.sh
var guion string

func init() { daemon.Instalador = Servir }

const cabeceraVersion = "X-Trun-Version"

var claveValida = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// Servir atiende la línea de instalación (0002, R-1). Quien llega aquí ya es de la
// misma cuenta y viene por Tailscale.
func Servir(yo string, puerto func() int) http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /instalar", func(w http.ResponseWriter, r *http.Request) {
		// La dirección es la que ha usado para llegar hasta aquí.
		if !regexp.MustCompile(`^[A-Za-z0-9.:\[\]-]+$`).MatchString(r.Host) {
			http.Error(w, "petición no válida", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
		nombre := regexp.MustCompile(`[^\p{L}\p{N} ._-]`).ReplaceAllString(sistema.Nombre(), "")
		_, _ = strings.NewReplacer("@BASE@", "http://"+r.Host, "@CLAVE@", yo, "@EQUIPO@", nombre).WriteString(w, guion)
	})
	for _, p := range programas.Plataformas {
		m.HandleFunc("GET /"+programas.Fichero(p), func(w http.ResponseWriter, _ *http.Request) {
			b, err := programas.Leer(p)
			if err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Length", fmt.Sprint(len(b)))
			w.Header().Set(cabeceraVersion, version.Completa())
			_, _ = w.Write(b)
		})
		m.HandleFunc("GET /"+programas.Fichero(p)+".sha256", func(w http.ResponseWriter, _ *http.Request) {
			b, err := programas.Leer(p)
			if err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
			fmt.Fprintln(w, programas.Suma(b))
		})
	}
	return m
}

// Destino es dónde queda el programa: sin administrador.
func Destino() string {
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".local", "bin", "trun")
}

// Instalar pone este mismo programa en ~/.local/bin con su servicio. Lo llama el guion
// de otro equipo (--desde http://…) o `make instalar` (--desde carpeta).
func Instalar(args []string, _ bool) int {
	desde, clave := "", ""
	for i := 0; i+1 < len(args); i += 2 {
		switch args[i] {
		case "--desde":
			desde = args[i+1]
		case "--clave":
			clave = args[i+1]
		}
	}
	remoto := strings.HasPrefix(desde, "http://")
	if desde == "" || len(args)%2 != 0 || remoto != claveValida.MatchString(clave) {
		fmt.Fprintln(os.Stderr, "trun: para instalar en otro equipo usa la línea que da `trun link`; en este, `make instalar`")
		return cliente.SalidaUso
	}
	if os.Geteuid() == 0 {
		fmt.Fprintln(os.Stderr, "trun: no se instala como root: repite con tu usuario, sin sudo")
		return 1
	}
	if err := instalar(desde, clave, remoto); err != nil {
		fmt.Fprintln(os.Stderr, "trun:", err)
		return 1
	}
	return 0
}

func instalar(desde, clave string, remoto bool) error {
	// Primero todo lo que puede fallar por la red; después, los cambios.
	var ps map[string][]byte
	var err error
	if remoto {
		ps, err = descargar(desde)
	} else {
		ps, err = programas.DeCarpeta(desde)
	}
	if err != nil {
		return err
	}
	dest := Destino()
	if v := versionDe(dest); version.Comparar(v, version.Completa()) > 0 {
		fmt.Printf("✔ Este equipo ya tiene un trun más nuevo (%s): no se toca.\n", version.Corta(v))
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	if err := config.EscribirAtomico(dest, ps[programas.Esta()], 0o755); err != nil {
		return err
	}
	fmt.Printf("✔ Programa: %s\n", dest)
	if err := os.MkdirAll(config.Dir(), 0o700); err != nil {
		return err
	}
	if err := programas.Guardar(ps, version.Completa()); err != nil {
		return err
	}
	if remoto {
		if err := config.EscribirAtomico(config.Ruta("instalador"), []byte(clave+"\n"), 0o600); err != nil {
			return err
		}
	} else {
		// En el primer equipo, `trun setup` hace el resto, con el aviso para agentes.
		c := exec.Command(dest, "setup")
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		if err := c.Run(); err != nil {
			return errors.New("`trun setup` no terminó bien")
		}
		avisarPATH(dest)
		return nil
	}
	pasos := []struct {
		que string
		f   func() (string, error)
	}{{"Configuración", crearConfig}, {"Servicio", func() (string, error) { return servicio(dest) }}}
	if runtime.GOOS == "linux" {
		pasos = append(pasos, struct {
			que string
			f   func() (string, error)
		}{"Sin sesión abierta", seguirSinSesion})
	}
	for _, p := range pasos {
		d, err := p.f()
		if err != nil {
			return fmt.Errorf("%s: %w", strings.ToLower(p.que), err)
		}
		bien := "✔"
		if p.que == "Sin sesión abierta" && OrdenLinger() != "" {
			bien = "!"
		}
		fmt.Printf("%s %s: %s\n", bien, p.que, d)
	}
	avisarPATH(dest)
	fmt.Println("\nListo. Vuelve al otro equipo y vincúlalo con `trun link` o desde su panel.")
	return nil
}

func descargar(base string) (map[string][]byte, error) {
	h := &http.Client{Timeout: 10 * time.Minute}
	r := map[string][]byte{}
	for _, p := range programas.Plataformas {
		x, err := h.Get(base + "/" + programas.Fichero(p))
		if err != nil {
			return nil, errors.New("la descarga se cortó: repite la línea")
		}
		b, err := io.ReadAll(io.LimitReader(x.Body, programas.Maximo))
		x.Body.Close()
		switch {
		case x.StatusCode == http.StatusNotFound && p != programas.Esta():
			continue // el otro no lo tiene: este no podrá instalar ese sistema
		case err != nil || x.StatusCode != http.StatusOK || x.ContentLength >= 0 && int64(len(b)) != x.ContentLength:
			return nil, errors.New("la descarga se cortó: repite la línea")
		case x.Header.Get(cabeceraVersion) != version.Completa():
			return nil, errors.New("el otro equipo se está actualizando: repite la línea en un minuto")
		}
		r[p] = b
	}
	return r, nil
}

func versionDe(exe string) string {
	b, err := exec.Command(exe, "--version", "--completa").Output()
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(string(b)), "trun ")
}

func avisarPATH(dest string) {
	dir := filepath.Dir(dest)
	if slices.Contains(filepath.SplitList(os.Getenv("PATH")), dir) {
		return
	}
	fichero := "~/.profile"
	switch filepath.Base(os.Getenv("SHELL")) {
	case "zsh":
		fichero = "~/.zshrc"
	case "bash":
		fichero = "~/.bashrc"
	}
	fmt.Printf("\nTu terminal todavía no encuentra `trun`. Pega esta línea y abre otro terminal:\n\n  echo 'export PATH=\"$HOME/.local/bin:$PATH\"' >> %s\n", fichero)
}

// seguirSinSesion hace que el servicio de Linux siga vivo sin sesión abierta (R-3).
func seguirSinSesion() (string, error) {
	if os.Getenv(SinServicio) != "" {
		return "omitido", nil
	}
	if OrdenLinger() == "" {
		return "trun sigue en marcha aunque cierres la sesión", nil
	}
	_ = exec.Command("loginctl", "--no-ask-password", "enable-linger").Run()
	if o := OrdenLinger(); o != "" {
		return "hace falta administrador para que siga al cerrar la sesión: " + o, nil
	}
	return "activado: trun sigue en marcha aunque cierres la sesión", nil
}

// OrdenLinger es la orden que falta para que trun siga sin sesión; vacía si ya está o si
// este sistema no la necesita.
func OrdenLinger() string {
	if runtime.GOOS != "linux" || os.Getenv(SinServicio) != "" || !sistema.HaySystemd() {
		return ""
	}
	u := os.Getenv("USER")
	if u == "" {
		if b, err := exec.Command("id", "-un").Output(); err == nil {
			u = strings.TrimSpace(string(b))
		}
	}
	if _, err := os.Stat("/var/lib/systemd/linger/" + u); err == nil {
		return ""
	}
	return "sudo loginctl enable-linger " + shell.Citar(u)
}
