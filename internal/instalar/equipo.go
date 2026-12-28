package install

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
var script string

func init() { daemon.Installer = ServeAll }

const versionHeader = "X-Trun-Version"

var validKey = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// ServeAll serves the installation line (0002, R-1). Whoever gets here is already from the same
// account and comes over Tailscale.
func ServeAll(yo string, port func() int) http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /instalar", func(w http.ResponseWriter, r *http.Request) {
		// The address is the one it used to get here.
		if !regexp.MustCompile(`^[A-Za-z0-9.:\[\]-]+$`).MatchString(r.Host) {
			http.Error(w, "petición no válida", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
		name := regexp.MustCompile(`[^\p{L}\p{N} ._-]`).ReplaceAllString(system.Name(), "")
		_, _ = strings.NewReplacer("@BASE@", "http://"+r.Host, "@CLAVE@", yo, "@EQUIPO@", name).WriteString(w, script)
	})
	for _, p := range programs.Platforms {
		m.HandleFunc("GET /"+programs.File(p), func(w http.ResponseWriter, _ *http.Request) {
			b, err := programs.Load(p)
			if err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Length", fmt.Sprint(len(b)))
			w.Header().Set(versionHeader, version.Full())
			_, _ = w.Write(b)
		})
		m.HandleFunc("GET /"+programs.File(p)+".sha256", func(w http.ResponseWriter, _ *http.Request) {
			b, err := programs.Load(p)
			if err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
			fmt.Fprintln(w, programs.Sum(b))
		})
	}
	return m
}

// Target is where the program ends up: without an administrator.
func Target() string {
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".local", "bin", "trun")
}

// Install puts this same program in ~/.local/bin with its service. It is called by another
// machine's script (--desde http://…) or `make instalar` (--desde folder).
func Install(args []string, _ bool) int {
	since, key := "", ""
	for i := 0; i+1 < len(args); i += 2 {
		switch args[i] {
		case "--desde":
			since = args[i+1]
		case "--clave":
			key = args[i+1]
		}
	}
	remote := strings.HasPrefix(since, "http://")
	if since == "" || len(args)%2 != 0 || remote != validKey.MatchString(key) {
		fmt.Fprintln(os.Stderr, "trun: para instalar en otro equipo usa la línea que da `trun link`; en este, `make instalar`")
		return client.ExitUsage
	}
	if os.Geteuid() == 0 {
		fmt.Fprintln(os.Stderr, "trun: no se instala como root: repite con tu usuario, sin sudo")
		return 1
	}
	if err := install(since, key, remote); err != nil {
		fmt.Fprintln(os.Stderr, "trun:", err)
		return 1
	}
	return 0
}

func install(since, key string, remote bool) error {
	// First everything that can fail because of the network; then, the changes.
	var ps map[string][]byte
	var err error
	if remote {
		ps, err = downloadFrom(since)
	} else {
		ps, err = programs.OfFolder(since)
	}
	if err != nil {
		return err
	}
	dest := Target()
	if v := versionOf(dest); version.Compare(v, version.Full()) > 0 {
		fmt.Printf("✔ Este equipo ya tiene un trun más nuevo (%s): no se toca.\n", version.Cuts(v))
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	if err := config.WriteAtomic(dest, ps[programs.Is()], 0o755); err != nil {
		return err
	}
	fmt.Printf("✔ Programa: %s\n", dest)
	if err := os.MkdirAll(config.Dir(), 0o700); err != nil {
		return err
	}
	if err := programs.Save(ps, version.Full()); err != nil {
		return err
	}
	if remote {
		if err := config.WriteAtomic(config.Path("instalador"), []byte(key+"\n"), 0o600); err != nil {
			return err
		}
	} else {
		// On the first machine, `trun setup` does the rest, with the agents' notice.
		c := exec.Command(dest, "setup")
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		if err := c.Run(); err != nil {
			return errors.New("`trun setup` no terminó bien")
		}
		warnPATH(dest)
		return nil
	}
	steps := []struct {
		what string
		f    func() (string, error)
	}{{"Configuración", createConfig}, {"Servicio", func() (string, error) { return service(dest) }}}
	if runtime.GOOS == "linux" {
		steps = append(steps, struct {
			what string
			f    func() (string, error)
		}{"Sin sesión abierta", followNoSession})
	}
	for _, p := range steps {
		d, err := p.f()
		if err != nil {
			return fmt.Errorf("%s: %w", strings.ToLower(p.what), err)
		}
		fine := "✔"
		if p.what == "Sin sesión abierta" && LingerCommand() != "" {
			fine = "!"
		}
		fmt.Printf("%s %s: %s\n", fine, p.what, d)
	}
	warnPATH(dest)
	fmt.Println("\nListo. Vuelve al otro equipo y vincúlalo con `trun link` o desde su panel.")
	return nil
}

func downloadFrom(base string) (map[string][]byte, error) {
	h := &http.Client{Timeout: 10 * time.Minute}
	r := map[string][]byte{}
	for _, p := range programs.Platforms {
		x, err := h.Get(base + "/" + programs.File(p))
		if err != nil {
			return nil, errors.New("la descarga se cortó: repite la línea")
		}
		b, err := io.ReadAll(io.LimitReader(x.Body, programs.Maximum))
		x.Body.Close()
		switch {
		case x.StatusCode == http.StatusNotFound && p != programs.Is():
			continue // the other one does not have it: this one will not be able to install that system
		case err != nil || x.StatusCode != http.StatusOK || x.ContentLength >= 0 && int64(len(b)) != x.ContentLength:
			return nil, errors.New("la descarga se cortó: repite la línea")
		case x.Header.Get(versionHeader) != version.Full():
			return nil, errors.New("el otro equipo se está actualizando: repite la línea en un minuto")
		}
		r[p] = b
	}
	return r, nil
}

func versionOf(exe string) string {
	b, err := exec.Command(exe, "--version", "--completa").Output()
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(string(b)), "trun ")
}

func warnPATH(dest string) {
	dir := filepath.Dir(dest)
	if slices.Contains(filepath.SplitList(os.Getenv("PATH")), dir) {
		return
	}
	file := "~/.profile"
	switch filepath.Base(os.Getenv("SHELL")) {
	case "zsh":
		file = "~/.zshrc"
	case "bash":
		file = "~/.bashrc"
	}
	fmt.Printf("\nTu terminal todavía no encuentra `trun`. Pega esta línea y abre otro terminal:\n\n  echo 'export PATH=\"$HOME/.local/bin:$PATH\"' >> %s\n", file)
}

// followNoSession makes the Linux service stay alive without an open session (R-3).
func followNoSession() (string, error) {
	if os.Getenv(NoService) != "" {
		return "omitido", nil
	}
	if LingerCommand() == "" {
		return "trun sigue en marcha aunque cierres la sesión", nil
	}
	_ = exec.Command("loginctl", "--no-ask-password", "enable-linger").Run()
	if o := LingerCommand(); o != "" {
		return "hace falta administrador para que siga al cerrar la sesión: " + o, nil
	}
	return "activado: trun sigue en marcha aunque cierres la sesión", nil
}

// LingerCommand is the command still needed for trun to go on without a session; empty if it is
// already done or if this system does not need it.
func LingerCommand() string {
	if runtime.GOOS != "linux" || os.Getenv(NoService) != "" || !system.HasSystemd() {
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
	return "sudo loginctl enable-linger " + shell.Quote(u)
}
