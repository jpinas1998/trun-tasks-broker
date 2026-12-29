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

	"trun/internal/client"
	"trun/internal/config"
	"trun/internal/daemon"
	"trun/internal/process"
	"trun/internal/shell"
	"trun/internal/version"
)

// Instructions is the block for CLAUDE.md and AGENTS.md (RF-61).
const Instructions = `## Heavy jobs: use trun

On this machine heavy tests, builds and scripts are launched with ` + "`trun`" + ` in front:
` + "`trun pytest -n auto`, `trun npm test`, `trun next build`" + `. It waits its turn, adjusts the workers and
returns the same output and the same exit code.

- It may take a while to start if there is a queue: use a generous timeout (15 minutes or more).
- Do not add ` + "`--local` or `--host`" + `: trun chooses the machine with room. ` + "`--local`" + ` is only for what needs something on
  this machine, such as a running server, and it has to be said: ` + "`trun --local --reason \"uses localhost:3000\" …`" + `.
- In your scripts, put ` + "`trun`" + ` before each heavy command, not before the whole script.
- Exit 75: it never ran (queue timed out or no machine available); read the reason before retrying.
- Exit 76: it was cut off halfway on another machine and it is not known whether it finished; check before repeating it.
- The ` + "`[trun] ■`" + ` line at the end sums up the result and the failures with their file and line.
- Do not use it for development servers or watch modes.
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
			fmt.Fprintf(os.Stderr, "trun: unknown setup option: %s\n", a)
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
	step("Configuration", createConfig)
	step("Service", func() (string, error) { return service(exe) })
	if runtime.GOOS == "linux" {
		step("Without an open session", followNoSession)
	}
	if withHook {
		for _, c := range claudeFolders(os.Environ(), true) {
			step("Claude Code hook", func() (string, error) { return PutHook(filepath.Join(c, settings), exe+" hook", timeouts) })
		}
	}
	step("Instructions for agents", func() (string, error) {
		r := config.Path("AGENTS.md")
		return "copy them from " + r + " to your CLAUDE.md and your AGENTS.md", os.WriteFile(r, []byte(Instructions), 0o644)
	})
	if failures > 0 {
		return 1
	}
	fmt.Println("\nDone. `trun doctor` checks the installation and `trun top` shows what is running.")
	return 0
}

func createConfig() (string, error) {
	if err := os.MkdirAll(config.Dir(), 0o700); err != nil {
		return "", err
	}
	r := config.Path("config.toml")
	if _, err := os.Stat(r); err == nil {
		_, err := config.Load()
		return r + " (it already existed, it is not touched)", err
	}
	return r, config.WriteAtomic(r, config.Baseline(), 0o600)
}

// NoService allows trying setup without registering anything in the system.
const (
	NoService    = "TRUN_NO_SERVICE"
	oldNoService = "TRUN_SIN_SERVICIO" // its name before RNF-18
)

// WithoutService says whether nothing has to be registered.
func WithoutService() bool { return os.Getenv(NoService) != "" || os.Getenv(oldNoService) != "" }

func service(exe string) (string, error) {
	if WithoutService() {
		return "skipped", nil
	}
	path := client.ServicePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	// The one there was is stopped so that the newly installed version starts.
	_, _ = client.Ask(daemon.Msg{T: "stop"})
	content, orders := systemdUnit(exe), [][]string{{"systemctl", "--user", "daemon-reload"}, {"systemctl", "--user", "enable", "trund"}, {"systemctl", "--user", "restart", "trund"}}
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
	for range 50 { // the one there was may take a moment to leave
		if r, err := client.Ask(daemon.Msg{T: "status"}); err == nil && r.All != nil && r.All.Version == version.Full() {
			return fmt.Sprintf("trund %s running (PID %d); it starts on its own", version.Short(r.All.Version), r.All.PID), nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return "", errors.New("it was registered, but the new trund does not answer")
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
Description=trund: shares out heavy jobs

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
func claudeFolders(env []string, atLeastOne bool) (r []string) {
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
	if r == nil && atLeastOne {
		return []string{cmp.Or(hisOne, filepath.Join(h, ".claude"))}
	}
	return r
}

func init() {
	daemon.Installation = func(env []string) (startup, noSession string, c daemon.Claude) {
		if _, err := os.Stat(client.ServicePath()); err == nil && !WithoutService() {
			startup = "auto"
		}
		for _, d := range claudeFolders(env, false) {
			c.Folders++
			if hookInPlace(d) != "" {
				c.WithNotice++
			}
		}
		return startup, LingerCommand(), c
	}
	daemon.PutNotice = func(env []string, yes bool) error {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		var bad []error // one folder failing must not leave the others without it
		for _, d := range claudeFolders(env, false) {
			r := filepath.Join(d, settings)
			if yes {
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
		return "", had, fmt.Errorf("%s is not valid JSON; it is not touched", path)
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
		remark = "; backup in " + mirror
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
		return "it was already in " + path, nil
	}
	remark, err := writeSettings(path, s, had)
	return "installed in " + path + remark, err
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
