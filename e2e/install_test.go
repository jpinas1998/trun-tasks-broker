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
	"runtime"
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
		c := exec.Command("sh", "-c", "curl -fsSL "+url+"/install | sh")
		c.Env = []string{"HOME=" + home, "PATH=" + bin + ":/usr/bin:/bin:/usr/sbin:/sbin", "SHELL=/bin/bash", "TRUN_NO_SERVICE=1", "TRUN_TAILSCALE=/not/there"}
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

// installer is a machine that serves the installation line, and its address.
func installer(t *testing.T) (*pc, string) {
	t.Helper()
	a := freshHome(t, "a").eq["a"]
	a.trun("status")
	url := fmt.Sprintf("http://127.0.0.1:%d", a.port)
	a.until("it serves the line", 10*time.Second, func() bool {
		r, err := http.Get(url + "/install")
		if err != nil {
			return false
		}
		r.Body.Close()
		_, err = os.Stat(filepath.Join(a.home, "bin", "versions.json"))
		return r.StatusCode == 200 && err == nil
	})
	return a, url
}

// CA-1 (the part about the line) and CA-16.
func TestInstallWithOneLine(t *testing.T) {
	t.Parallel()
	a, url := installer(t)

	home, install := newHomeDir(t, nil)
	r := install(url)
	if r.code != 0 {
		t.Fatalf("%+v", r)
	}
	contains(t, r.out, ".local/bin/trun", "Done", "export PATH=")
	if v := runCmd(exec.Command(filepath.Join(home, ".local/bin/trun"), "--version")); !strings.HasPrefix(v.out, "trun ") {
		t.Errorf("%+v", v)
	}
	key, _ := os.ReadFile(filepath.Join(home, ".trun", "installer"))
	if len(strings.TrimSpace(string(key))) != 43 {
		t.Errorf("key of the installer: %q", key)
	}
	if _, err := os.Stat(filepath.Join(home, ".trun", "bin", "versions.json")); err != nil {
		t.Error("it cannot install on others in turn")
	}
	if _, err := os.Stat(filepath.Join(home, ".claude")); err == nil {
		t.Error("it touched the agent's settings")
	}
	// Again, with a configuration of its own and a newer trun: nothing is touched.
	os.WriteFile(filepath.Join(home, ".trun", "config.toml"), []byte("# mine\n"), 0o600)
	newer := filepath.Join(t.TempDir(), "newer")
	os.WriteFile(newer, []byte("#!/bin/sh\necho trun 9.0.0+1\n"), 0o644)
	putProgram(t, newer, filepath.Join(home, ".local/bin/trun"))
	if r = install(url); r.code != 0 || !strings.Contains(r.out, "newer") {
		t.Errorf("%+v", r)
	}
	b, _ := os.ReadFile(filepath.Join(home, ".trun", "config.toml"))
	if p, _ := os.ReadFile(filepath.Join(home, ".local/bin/trun")); string(b) != "# mine\n" || !strings.Contains(string(p), "9.0.0") {
		t.Errorf("it changed what was already there: %q", b)
	}

	// What cannot be is said, and nothing is left behind.
	for what, x := range map[string]struct {
		fakes map[string]string
		text  string
	}{
		"root":      {map[string]string{"id": "echo 0"}, "as root"},
		"windows":   {map[string]string{"uname": "case $1 in -s) echo MINGW64_NT;; *) echo x86_64;; esac"}, "does not work on MINGW64_NT x86_64 yet"},
		"linux arm": {map[string]string{"uname": "case $1 in -s) echo Linux;; *) echo aarch64;; esac"}, "does not have the program for this system"},
	} {
		home, install := newHomeDir(t, x.fakes)
		if r := install(url); r.code == 0 || !strings.Contains(r.err, x.text) || len(files(home)) != 0 {
			t.Errorf("%s: %+v\n%v", what, r, files(home))
		}
	}

	// Cut halfway: the script, and the program.
	for _, cuts := range []string{"/install", "/trun-"} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
			o, err := http.Get(url + q.URL.Path)
			if err != nil {
				return
			}
			defer o.Body.Close()
			b, _ := io.ReadAll(o.Body)
			if q.URL.Path == "/install" {
				b = []byte(strings.ReplaceAll(string(b), url, "http://"+q.Host))
			}
			w.WriteHeader(o.StatusCode)
			if strings.HasPrefix(q.URL.Path, cuts) && !strings.HasSuffix(q.URL.Path, "sha256") {
				b = b[:len(b)/2]
			}
			w.Write(b)
		}))
		home, install := newHomeDir(t, nil)
		if r := install(s.URL); r.code == 0 && cuts != "/install" || len(files(home)) != 0 {
			t.Errorf("cut off at %s: %+v\n%v", cuts, r, files(home))
		}
		s.Close()
	}

	// From another account, it is not served.
	a.write(filepath.Join(a.ts, "who"), `{"Node":{"StableID":"z","Name":"stranger.y.","User":2},"UserProfile":{"ID":2}}`)
	if r, err := http.Get(url + "/install"); err == nil {
		t.Errorf("served to another account: %d", r.StatusCode)
	}
	// Nor over the Wi-Fi, even if the port is open on every network.
	d := freshHome(t, "x", "y")
	d.linkTo("x", "y")
	x, err := net.Dial("tcp", fmt.Sprintf("[::1]:%d", d.eq["x"].port))
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	fmt.Fprintf(x, "GET /install HTTP/1.0\r\n\r\n")
	x.SetReadDeadline(time.Now().Add(3 * time.Second))
	if b, _ := io.ReadAll(x); len(b) != 0 {
		t.Errorf("served over the Wi-Fi: %q", b)
	}
}

// CA-11 and CA-22 of 0013: on installing, the person is asked too, and the notice about the terminal
// only comes out if a new one would not find trun.
func TestInstallAsks(t *testing.T) {
	t.Parallel()
	_, url := installer(t)
	where := []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "SHELL=/bin/bash"}
	line := func(e *pc) *exec.Cmd {
		c := exec.Command("sh", "-c", "curl -fsSL "+url+"/install | sh")
		c.Env = e.env
		return c
	}
	installed := func(files map[string]string) (*pc, string) {
		e, h := person(t, files)
		e.env = append(e.env, where...)
		return e, h
	}
	hook := func(h string) bool {
		b, _ := os.ReadFile(filepath.Join(h, ".claude", "settings.json"))
		return strings.Contains(string(b), "trun hook")
	}

	e, h := installed(map[string]string{".claude/x": "", ".codex/x": ""})
	runCmd(line(e)).es(t, "the line without a terminal", 0, "not added to ~/.claude/CLAUDE.md and ~/.codex/AGENTS.md", "nothing stops yet the heavy commands", "Your terminal cannot find `trun` yet")
	ended(t, "the line", e.onTerminal(line(e)).waits("~/.claude/settings.json", "").waits("stops the heavy commands", "").waits(question, "\r"), 0, "added to ~/.claude/CLAUDE.md", "added to ~/.codex/AGENTS.md", "Now go back to the other machine")
	if !hook(h) || !hasBlock(text(t, filepath.Join(h, ".claude", "CLAUDE.md"))) || !hasBlock(text(t, filepath.Join(h, ".codex", "AGENTS.md"))) {
		t.Error("something is missing after saying yes")
	}

	// With the person's own text, only the notice is asked about, and "no" holds.
	e, h = installed(map[string]string{".claude/CLAUDE.md": "Use trun.\n", ".bashrc": "export PATH=$HOME/.local/bin:$PATH\n", ".bash_profile": ". ~/.bashrc\n"})
	s := ended(t, "the line, with his own", e.onTerminal(line(e)).waits(question, "n"), 0, "~/.claude/CLAUDE.md:1 already has your own", "!Your terminal")
	if _, q, _ := strings.Cut(s, "Tell your agents"); strings.Contains(q, "CLAUDE.md") || !strings.Contains(q, "settings.json") {
		t.Errorf("%s", q)
	}
	e.bin = filepath.Join(h, ".local", "bin", "trun")
	e.trun("setup").es(t, "setup after the no", 0, "you said no to it")
	e.asAgent("setup", "--no-instructions").es(t, "setup after the no, an agent", 0, "the person said no to it", "Only they can change that")
	e.trun("doctor").es(t, "doctor after the no", e.trun("doctor").code, "you said no to it", "!it is not in")
	if hook(h) {
		t.Error("the no was not respected")
	}
	ended(t, "a person changes it", e.terminal("setup", "--instructions"), 2, "already has your own")
	if !hook(h) {
		t.Error("a person asked for it and it is not there")
	}

	// `make install`, with a start-up that only finds it on logging in.
	dist := t.TempDir()
	putProgram(t, binary, filepath.Join(dist, "trun-"+runtime.GOOS+"-"+runtime.GOARCH))
	e, h = installed(map[string]string{".claude/x": "", ".bash_profile": "export PATH=$HOME/.local/bin:$PATH\n"})
	again := map[string]string{"darwin": "!Your terminal", "linux": "will find `trun` when you log in again"}[runtime.GOOS]
	ended(t, "make install", e.terminal("install", "--from", dist).waits(question, "y"), 0, "added to ~/.claude/CLAUDE.md", again)
	if !hook(h) || !hasBlock(text(t, filepath.Join(h, ".claude", "CLAUDE.md"))) {
		t.Error("something is missing after make install")
	}
}
