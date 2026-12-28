// Package install gets trun ready on a machine: `trun setup` (RF-60, RF-61, RF-77) and `trun
// doctor` (RF-79).
package install

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"trun/internal/cliente"
	"trun/internal/config"
	"trun/internal/daemon"
	"trun/internal/proceso"
	"trun/internal/shell"
	"trun/internal/version"
)

// Instructions is the block for CLAUDE.md and AGENTS.md (RF-61).
const Instructions = `## Trabajos pesados: usa trun

En esta máquina los tests, builds y scripts pesados se lanzan con ` + "`trun`" + ` delante:
` + "`trun pytest -n auto`, `trun npm test`, `trun next build`" + `. Espera turno, ajusta los workers y
devuelve la misma salida y el mismo exit code.

- Puede tardar en empezar si hay cola: usa un timeout amplio (15 minutos o más).
- No añadas ` + "`--local` ni `--host`" + `: trun elige el equipo que tiene sitio. ` + "`--local`" + ` es solo para lo que necesita algo de
  este equipo, como un servidor en marcha, y hay que decirlo: ` + "`trun --local --reason \"usa localhost:3000\" …`" + `.
- En tus scripts, pon ` + "`trun`" + ` delante de cada comando pesado, no del script entero.
- Exit 75: no llegó a ejecutarse (cola agotada o ningún equipo disponible); lee el motivo antes de reintentar.
- Exit 76: se cortó a mitad en otro equipo y no se sabe si terminó; compruébalo antes de repetirlo.
- La línea ` + "`[trun] ■`" + ` del final resume el resultado y los fallos con su fichero y línea.
- No lo uses para servidores de desarrollo ni modos watch.
`

func Setup(args []string, _ bool) int {
	withHook, timeouts := true, false
	for _, a := range args {
		switch a {
		case "--no-hook":
			withHook = false
		case "--timeouts":
			timeouts = true
		default:
			fmt.Fprintf(os.Stderr, "trun: opción desconocida de setup: %s\n", a)
			return client.ExitUsage
		}
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.Abs(exe)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "trun:", err)
		return 1
	}
	failures := 0
	step := func(what string, f func() (string, error)) {
		if d, err := f(); err != nil {
			failures++
			fmt.Printf("✖ %s: %v\n", what, err)
		} else {
			fmt.Printf("✔ %s: %s\n", what, d)
		}
	}
	step("Configuración", createConfig)
	step("Servicio", func() (string, error) { return service(exe) })
	if runtime.GOOS == "linux" {
		step("Sin sesión abierta", followNoSession)
	}
	if withHook {
		for _, c := range claudeFolders(os.Environ(), true) {
			step("Hook de Claude Code", func() (string, error) { return PutHook(filepath.Join(c, settings), exe+" hook", timeouts) })
		}
	}
	step("Instrucciones para agentes", func() (string, error) {
		r := config.Path("AGENTS.md")
		return "cópialas de " + r + " a tu CLAUDE.md y a tu AGENTS.md", os.WriteFile(r, []byte(Instructions), 0o644)
	})
	if failures > 0 {
		return 1
	}
	fmt.Println("\nListo. `trun doctor` revisa la instalación y `trun top` enseña lo que se ejecuta.")
	return 0
}

func createConfig() (string, error) {
	if err := os.MkdirAll(config.Dir(), 0o700); err != nil {
		return "", err
	}
	r := config.Path("config.toml")
	if _, err := os.Stat(r); err == nil {
		_, err := config.Load()
		return r + " (ya existía, no se toca)", err
	}
	return r, config.WriteAtomic(r, config.Baseline(), 0o600)
}

// NoService allows trying setup without registering anything in the system.
const NoService = "TRUN_SIN_SERVICIO"

func service(exe string) (string, error) {
	if os.Getenv(NoService) != "" {
		return "omitido", nil
	}
	path := client.ServicePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	// The one there was is stopped so that the newly installed version starts.
	_, _ = client.Ask(daemon.Msg{T: "stop"})
	content, orders := systemdUnit(exe), [][]string{{"systemctl", "--user", "daemon-reload"}, {"systemctl", "--user", "enable", "--now", "trund"}}
	if runtime.GOOS == "darwin" {
		domain := "gui/" + strconv.Itoa(os.Getuid())
		content = plist(exe)
		_ = exec.Command("launchctl", "bootout", domain+"/"+client.Service).Run()
		time.Sleep(300 * time.Millisecond)
		orders = [][]string{{"launchctl", "bootstrap", domain, path}}
	}
	if err := config.WriteAtomic(path, []byte(content), 0o644); err != nil {
		return "", err
	}
	for _, o := range orders {
		if s, err := exec.Command(o[0], o[1:]...).CombinedOutput(); err != nil {
			return "", fmt.Errorf("%s: %s", strings.Join(o, " "), strings.TrimSpace(string(s)))
		}
	}
	for range 50 {
		if r, err := client.Ask(daemon.Msg{T: "status"}); err == nil {
			return fmt.Sprintf("trund %s en marcha (PID %d); arranca solo", version.Cuts(r.All.Version), r.All.PID), nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return "", errors.New("se registró, pero trund no responde")
}

func escapeXML(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func plist(exe string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key><string>%s</string>
	<key>ProgramArguments</key><array><string>%s</string><string>daemon</string></array>
	<key>RunAtLoad</key><true/>
	<key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
	<key>ProcessType</key><string>Interactive</string>
	<key>EnvironmentVariables</key><dict><key>PATH</key><string>%s</string></dict>
	<key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, client.Service, escapeXML(exe), escapeXML(os.Getenv("PATH")), escapeXML(config.Path("daemon.err")))
}

func systemdUnit(exe string) string {
	return fmt.Sprintf(`[Unit]
Description=trund: reparto de trabajos pesados

[Service]
ExecStart="%s" daemon
Environment="PATH=%s"
Restart=on-failure

[Install]
WantedBy=default.target
`, exe, os.Getenv("PATH"))
}

const settings = "settings.json"

// claudeFolders are the Claude Code folders this machine uses: the usual one and the one the
// person's terminal says (0004, R-16). Only those that exist; with someOne, if there is none,
// the one that should be created.
func claudeFolders(env []string, someOne bool) (r []string) {
	hisOne := process.ValueOf(env, "CLAUDE_CONFIG_DIR")
	h := process.ValueOf(env, "HOME")
	if h == "" {
		h, _ = os.UserHomeDir()
	}
	for _, c := range []string{hisOne, filepath.Join(h, ".claude")} {
		if st, err := os.Stat(c); c != "" && err == nil && st.IsDir() && !slices.ContainsFunc(r, func(o string) bool {
			x, err := os.Stat(o)
			return err == nil && os.SameFile(st, x)
		}) {
			r = append(r, c)
		}
	}
	if r == nil && someOne {
		return []string{cmp.Or(hisOne, filepath.Join(h, ".claude"))}
	}
	return r
}

func init() {
	daemon.Installation = func(env []string) (startup, noSession string, c daemon.Claude) {
		if _, err := os.Stat(client.ServicePath()); err == nil && os.Getenv(NoService) == "" {
			startup = "solo"
		}
		for _, d := range claudeFolders(env, false) {
			c.Folders++
			if hookInPlace(d) != "" {
				c.WithNotice++
			}
		}
		return startup, LingerCommand(), c
	}
	daemon.PutNotice = func(env []string, si bool) error {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		var bad []error // one folder failing must not leave the others without it
		for _, d := range claudeFolders(env, false) {
			r := filepath.Join(d, settings)
			if si {
				_, err = PutHook(r, exe+" hook", false)
			} else {
				err = RemoveHook(r)
			}
			bad = append(bad, err)
		}
		return errors.Join(bad...)
	}
}

// readSettings gives Claude Code's settings.json; one that is missing or empty is "{}".
func readSettings(path string) (s string, had bool, err error) {
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return "", false, err
	}
	had = err == nil
	if len(strings.TrimSpace(string(b))) == 0 {
		return "{}", had, nil
	}
	if !json.Valid(b) || !gjson.ParseBytes(b).IsObject() {
		return "", had, fmt.Errorf("%s no es un JSON válido; no se toca", path)
	}
	return string(b), had, nil
}

// writeSettings first stores a copy of what was there.
func writeSettings(path, s string, had bool) (remark string, err error) {
	var stdout strings.Builder
	if err := indent(&stdout, s); err != nil {
		return "", err
	}
	mode := os.FileMode(0o600)
	if had {
		if st, err := os.Stat(path); err == nil {
			mode = st.Mode().Perm()
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		mirror := path + ".bak-trun-" + time.Now().Format("20060102-150405.000")
		if err := os.WriteFile(mirror, b, mode); err != nil {
			return "", err
		}
		remark = "; copia de seguridad en " + mirror
	} else if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	return remark, config.WriteAtomic(path, []byte(stdout.String()), mode)
}

// ofTrun recognises trun's notice among the others.
func ofTrun(order string) bool {
	bin, ok := strings.CutSuffix(order, " hook")
	return ok && filepath.Base(strings.Trim(bin, `'"`)) == "trun"
}

// RemoveHook leaves settings.json as if trun had never been there.
func RemoveHook(path string) error {
	s, had, err := readSettings(path)
	if err != nil || !had {
		return err
	}
	const where = "hooks.PreToolUse"
	before := s
	gs := gjson.Get(s, where).Array()
	for i := len(gs) - 1; i >= 0; i-- { // from the end to the start: that way the ones left do not move
		hs, removedAll := gs[i].Get("hooks").Array(), 0
		for j := len(hs) - 1; j >= 0; j-- {
			if ofTrun(hs[j].Get("command").String()) {
				if s, err = sjson.Delete(s, fmt.Sprintf("%s.%d.hooks.%d", where, i, j)); err != nil {
					return err
				}
				removedAll++
			}
		}
		if removedAll > 0 && removedAll == len(hs) {
			if s, err = sjson.Delete(s, fmt.Sprintf("%s.%d", where, i)); err != nil {
				return err
			}
		}
	}
	if s == before {
		return nil
	}
	for _, k := range []string{where, "hooks"} {
		if v := gjson.Get(s, k); v.Exists() && len(v.Array()) == 0 || v.IsObject() && len(v.Map()) == 0 {
			if s, err = sjson.Delete(s, k); err != nil {
				return err
			}
		}
	}
	_, err = writeSettings(path, s, true)
	return err
}

// PutHook adds the hook to settings.json keeping the order and the other hooks, and leaves a
// backup if it changes anything (RF-60).
func PutHook(path, order string, timeouts bool) (string, error) {
	parts := strings.TrimSuffix(order, " hook")
	order = shell.Quote(parts) + " hook"
	before, had, err := readSettings(path)
	if err != nil {
		return "", err
	}
	s := before
	placed := false
	gjson.Get(s, "hooks.PreToolUse").ForEach(func(i, group gjson.Result) bool {
		group.Get("hooks").ForEach(func(j, h gjson.Result) bool {
			if c := h.Get("command").String(); ofTrun(c) {
				placed = true
				if c != order {
					s, _ = sjson.Set(s, fmt.Sprintf("hooks.PreToolUse.%d.hooks.%d.command", i.Int(), j.Int()), order)
				}
			}
			return true
		})
		return true
	})
	if !placed {
		s, err = sjson.Set(s, "hooks.PreToolUse.-1", map[string]any{"matcher": "Bash",
			"hooks": []any{map[string]any{"type": "command", "command": order}}})
		if err != nil {
			return "", err
		}
	}
	if timeouts {
		s, _ = sjson.Set(s, "env.BASH_DEFAULT_TIMEOUT_MS", "900000")
		s, _ = sjson.Set(s, "env.BASH_MAX_TIMEOUT_MS", "3600000")
	}
	if s == before {
		return "ya estaba en " + path, nil
	}
	remark, err := writeSettings(path, s, had)
	return "instalado en " + path + remark, err
}

func indent(w *strings.Builder, s string) error {
	var raw json.RawMessage
	if err := json.Unmarshal([]byte(s), &raw); err != nil {
		return err
	}
	e := json.NewEncoder(w)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	return e.Encode(raw)
}

// hookInPlace says which trun command there is in a Claude Code folder.
func hookInPlace(folder string) string {
	b, _ := os.ReadFile(filepath.Join(folder, settings))
	for _, h := range gjson.GetBytes(b, "hooks.PreToolUse.#.hooks.#.command").Array() {
		for _, c := range h.Array() {
			if ofTrun(c.String()) {
				return c.String()
			}
		}
	}
	return ""
}
