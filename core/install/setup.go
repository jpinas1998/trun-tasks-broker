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

	"trun/core/client"
	"trun/core/commands"
	"trun/core/config"
	"trun/core/daemon"
	"trun/core/process"
	"trun/core/shell"
	"trun/core/version"
)

func Setup(c commands.Call) int {
	permit := asksFirst
	switch {
	case c.Has("--instructions") && c.Has("--no-instructions"):
		fmt.Fprintf(os.Stderr, "trun: --instructions and --no-instructions cannot be used together\nUsage: %s\n", c.Usage())
		return commands.ExitUsage
	case c.Has("--instructions"):
		permit = given
	case c.Has("--no-instructions"):
		permit = refused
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
	if timeouts := c.Has("--timeouts"); !c.Has("--no-hook") || timeouts {
		for _, d := range claudeFolders(os.Environ(), true) {
			// A "no" to the notice, given on installing, holds until the person changes it (0013, R-8).
			without := c.Has("--no-hook") || saidNoTo(d) && hookInPlace(d) == ""
			if without && !c.Has("--no-hook") && !(permit == given && client.Person()) {
				say("·", "Claude Code hook: %s", refusedHook(d))
			}
			if !without || timeouts {
				step(map[bool]string{false: "Claude Code hook", true: "Claude Code limits"}[without], func() (string, error) {
					return adjust(filepath.Join(d, settings), exe+" hook", !without, timeouts)
				})
			}
		}
	}
	step("Text for other agents", copyForOthers)
	warnPATH(exe)
	code := 0
	if failures > 0 {
		code = 1
		fmt.Println("\nNot finished: fix what is marked ✖ and run `trun setup` again.")
	} else {
		fmt.Println("\nDone. `trun doctor` checks the installation and `trun top` shows what is running.")
	}
	if n := tellAgents(exe, permit, false, !c.Has("--no-hook")); code == 0 {
		code = n
	}
	return code
}

// copyForOthers leaves the text at hand for the agents trun does not know.
func copyForOthers() (string, error) {
	r := config.Path("AGENTS.md")
	return short(r) + ", to paste in their instructions", os.WriteFile(r, []byte(Instructions), 0o644)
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
	hisOne, h := process.ValueOf(env, "CLAUDE_CONFIG_DIR"), home(env)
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
		var bad []error              // one folder failing must not leave the others without it
		noted := map[string]string{} // what the person says here holds for the next `trun setup` (0013, R-8)
		for _, d := range claudeFolders(env, false) {
			r := filepath.Join(d, settings)
			if yes {
				_, err = PutHook(r, exe+" hook", false)
			} else {
				err = RemoveHook(r)
			}
			if err == nil {
				noted[hookKey(d)] = map[bool]string{true: placed, false: saidNo}[yes]
			}
			bad = append(bad, err)
		}
		return errors.Join(append(bad, remember(noted))...)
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

// writeSettings first stores a copy of what was there. before is what s was made from.
func writeSettings(path, before, s string) (remark string, err error) {
	if err := untouchable(path); err != nil {
		return "", fmt.Errorf("%s cannot be changed: %w", path, err)
	}
	var stdout strings.Builder
	if err := indent(&stdout, s); err != nil {
		return "", err
	}
	mirror, err := replace(path, []byte(stdout.String()), 0o600, func(now string) bool { return now == before || before == "{}" && strings.TrimSpace(now) == "" })
	if mirror != "" {
		remark = "; backup in " + mirror
	}
	return remark, err
}

// ofTrun recognises trun's notice among the others.
func ofTrun(order string) bool {
	bin, ok := strings.CutSuffix(order, " hook")
	return ok && filepath.Base(strings.Trim(bin, `'"`)) == "trun"
}

// RemoveHook leaves settings.json as if trun had never been there.
func RemoveHook(path string) error {
	before, had, err := readSettings(path)
	if err != nil || !had {
		return err
	}
	s, err := withoutHook(before)
	if err != nil || s == before {
		return err
	}
	_, err = writeSettings(path, before, s)
	return err
}

func withoutHook(s string) (string, error) {
	const where = "hooks.PreToolUse"
	before, err := s, error(nil)
	gs := gjson.Get(s, where).Array()
	for i := len(gs) - 1; i >= 0; i-- { // from the end to the start: that way the ones left do not move
		hs, removedAll := gs[i].Get("hooks").Array(), 0
		for j := len(hs) - 1; j >= 0; j-- {
			if ofTrun(hs[j].Get("command").String()) {
				if s, err = sjson.Delete(s, fmt.Sprintf("%s.%d.hooks.%d", where, i, j)); err != nil {
					return s, err
				}
				removedAll++
			}
		}
		if removedAll > 0 && removedAll == len(hs) {
			if s, err = sjson.Delete(s, fmt.Sprintf("%s.%d", where, i)); err != nil {
				return s, err
			}
		}
	}
	if s == before {
		return s, nil
	}
	for _, k := range []string{where, "hooks"} {
		if v := gjson.Get(s, k); v.Exists() && len(v.Array()) == 0 || v.IsObject() && len(v.Map()) == 0 {
			if s, err = sjson.Delete(s, k); err != nil {
				return s, err
			}
		}
	}
	return s, nil
}

// PutHook adds the hook to settings.json keeping the order and the other hooks, and leaves a
// backup if it changes anything (RF-60).
func PutHook(path, order string, timeouts bool) (string, error) {
	return adjust(path, order, true, timeouts)
}

// The limits of Claude Code's commands.
const (
	defaultLimit = "BASH_DEFAULT_TIMEOUT_MS"
	maxLimit     = "BASH_MAX_TIMEOUT_MS"
)

// adjust puts the hook in settings.json, the time limits of Claude Code's commands, or both.
func adjust(path, order string, hook, timeouts bool) (string, error) {
	parts := strings.TrimSuffix(order, " hook")
	order = shell.Quote(parts) + " hook"
	before, _, err := readSettings(path)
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
	if !placed && hook {
		s, err = sjson.Set(s, "hooks.PreToolUse.-1", map[string]any{"matcher": "Bash",
			"hooks": []any{map[string]any{"type": "command", "command": order}}})
		if err != nil {
			return "", err
		}
	}
	if timeouts {
		s = raise(raise(s, "env."+defaultLimit, 15*time.Minute), "env."+maxLimit, time.Hour)
	}
	done, already := "installed in ", "it was already in "
	if !hook {
		done, already = "raised in ", "they were already that high in "
	}
	if s == before {
		return already + path, nil
	}
	remark, err := writeSettings(path, before, s)
	return done + path + remark, err
}

// raise sets a limit, unless the person already has a higher one (0013, R-25).
func raise(s, key string, to time.Duration) string {
	if n, err := strconv.ParseInt(gjson.Get(s, key).String(), 10, 64); err == nil && n >= to.Milliseconds() {
		return s
	}
	s, _ = sjson.Set(s, key, strconv.FormatInt(to.Milliseconds(), 10))
	return s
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
