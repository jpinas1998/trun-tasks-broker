package install

import (
	"context"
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

	"trun/core/commands"
	"trun/core/config"
	"trun/core/daemon"
	"trun/core/environ"
	"trun/core/process"
	"trun/core/programs"
	"trun/core/shell"
	"trun/core/system"
	"trun/core/version"
)

//go:embed script.sh
var script string

func init() { daemon.Installer = ServeAll }

const versionHeader = "X-Trun-Version"

var validKey = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// ServeAll serves the installation line (0002, R-1). Whoever gets here is already from the same
// account and comes over Tailscale.
func ServeAll(self string, port func() int) http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /install", func(w http.ResponseWriter, r *http.Request) {
		// The address is the one it used to get here.
		if !regexp.MustCompile(`^[A-Za-z0-9.:\[\]-]+$`).MatchString(r.Host) {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
		name := regexp.MustCompile(`[^\p{L}\p{N} ._-]`).ReplaceAllString(system.Name(), "")
		_, _ = strings.NewReplacer("@BASE@", "http://"+r.Host, "@KEY@", self, "@MACHINE@", name).WriteString(w, script)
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
// machine's script (--from http://…) or `make install` (--from folder).
func Install(c commands.Call) int {
	since, key := c.Value("--from"), c.Value("--key")
	remote := strings.HasPrefix(since, "http://")
	if since == "" || remote != validKey.MatchString(key) {
		fmt.Fprintf(os.Stderr, "trun: to install on another machine use the line `trun link` gives; on this one, `make install`\nUsage: %s\n", c.Usage())
		return commands.ExitUsage
	}
	if os.Geteuid() == 0 {
		fmt.Fprintln(os.Stderr, "trun: it is not installed as root: repeat with your user, without sudo")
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
		fmt.Printf("✔ This machine already has a newer trun (%s): it is not touched.\n", version.Short(v))
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	if err := config.WriteAtomic(dest, ps[programs.Is()], 0o755); err != nil {
		return err
	}
	fmt.Printf("✔ Program: %s\n", dest)
	if err := os.MkdirAll(config.Dir(), 0o700); err != nil {
		return err
	}
	if err := programs.Save(ps, version.Full()); err != nil {
		return err
	}
	if remote {
		if err := config.WriteAtomic(config.Path("installer"), []byte(key+"\n"), 0o600); err != nil {
			return err
		}
	} else {
		// On the first machine, `trun setup` does the rest, with the agents' notice.
		c := exec.Command(dest, "setup")
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := c.Run(); err != nil {
			return errors.New("`trun setup` did not finish well")
		}
		return nil
	}
	steps := []struct {
		what string
		f    func() (string, error)
	}{{"Configuration", createConfig}, {"Service", func() (string, error) { return service(dest) }}}
	if runtime.GOOS == "linux" {
		steps = append(steps, struct {
			what string
			f    func() (string, error)
		}{"Without an open session", followNoSession})
	}
	steps = append(steps, struct {
		what string
		f    func() (string, error)
	}{"Text for other agents", copyForOthers})
	for _, p := range steps {
		d, err := p.f()
		if err != nil {
			return fmt.Errorf("%s: %w", strings.ToLower(p.what), err)
		}
		fine := "✔"
		if p.what == "Without an open session" && LingerCommand() != "" {
			fine = "!"
		}
		fmt.Printf("%s %s: %s\n", fine, p.what, d)
	}
	warnPATH(dest)
	fmt.Println("\nDone: trun is installed.")
	tellAgents(dest, asksFirst, true, true)
	fmt.Println("\nNow go back to the other machine and link this one with `trun link` or from its panel.")
	return nil
}

func downloadFrom(base string) (map[string][]byte, error) {
	h := &http.Client{Timeout: 10 * time.Minute}
	r := map[string][]byte{}
	for _, p := range programs.Platforms {
		x, err := h.Get(base + "/" + programs.File(p))
		if err != nil {
			return nil, errors.New("the download was cut off: repeat the line")
		}
		b, err := io.ReadAll(io.LimitReader(x.Body, programs.Maximum))
		x.Body.Close()
		switch {
		case x.StatusCode == http.StatusNotFound && p != programs.Is():
			continue // the other one does not have it: this one will not be able to install that system
		case err != nil || x.StatusCode != http.StatusOK || x.ContentLength >= 0 && int64(len(b)) != x.ContentLength:
			return nil, errors.New("the download was cut off: repeat the line")
		case x.Header.Get(versionHeader) != version.Full():
			return nil, errors.New("the other machine is being updated: repeat the line in a minute")
		}
		r[p] = b
	}
	return r, nil
}

func versionOf(exe string) string {
	b, err := exec.Command(exe, "--version", "--completa").Output() // it may be an earlier version
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(string(b)), "trun ")
}

// warnPATH says it only if a new terminal would not find trun: the one that installs, over SSH, may not
// have read the start-up of the person's shell (0013, R-24).
func warnPATH(dest string) {
	dir := filepath.Dir(dest)
	if resolved(dest) != resolved(Target()) || inPATH(os.Environ(), dir) {
		return
	}
	finds := func(flags string) bool {
		env, err := environ.Read(context.Background(), dest, flags)
		return err == nil && inPATH(env, dir)
	}
	login := finds("-ilc")
	switch {
	case login && runtime.GOOS == "darwin": // there every new terminal is one of login
		return
	case runtime.GOOS != "darwin" && finds("-ic"):
		return
	case login:
		fmt.Print("\nYour terminal will find `trun` when you log in again.\n")
		return
	}
	file := "~/.profile"
	switch filepath.Base(environ.Shell()) {
	case "zsh":
		file = "~/.zshrc"
	case "bash":
		if file = "~/.bashrc"; runtime.GOOS == "darwin" {
			file = bashFile(home(os.Environ()))
		}
	}
	fmt.Printf("\nYour terminal cannot find `trun` yet. Paste this line and open another terminal:\n\n  echo 'export PATH=\"$HOME/.local/bin:$PATH\"' >> %s\n", file)
}

// bashFile is the one bash reads in a new terminal of a Mac: only the first of these there is.
func bashFile(home string) string {
	for _, f := range []string{".bash_profile", ".bash_login", ".profile"} {
		if _, err := os.Stat(filepath.Join(home, f)); err == nil {
			return "~/" + f
		}
	}
	return "~/.bash_profile"
}

func inPATH(env []string, dir string) bool {
	return slices.ContainsFunc(filepath.SplitList(process.ValueOf(env, "PATH")), func(d string) bool { return filepath.Clean(d) == dir })
}

// followNoSession makes the Linux service stay alive without an open session (R-3).
func followNoSession() (string, error) {
	if WithoutService() {
		return "skipped", nil
	}
	if LingerCommand() == "" {
		return "trun goes on running even if you close the session", nil
	}
	_ = exec.Command("loginctl", "--no-ask-password", "enable-linger").Run()
	if o := LingerCommand(); o != "" {
		return "an administrator is needed for it to go on after the session closes: " + o, nil
	}
	return "enabled: trun goes on running even if you close the session", nil
}

// LingerCommand is the command still needed for trun to go on without a session; empty if it is
// already done or if this system does not need it.
func LingerCommand() string {
	if runtime.GOOS != "linux" || WithoutService() || !system.HasSystemd() {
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
