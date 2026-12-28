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

// CA-2: a code is good once and for half a minute; the token is not on disk; the session
// survives a restart, and the twenty-first one throws out the oldest.
func TestSessions(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	l, err := openKeys()
	if err != nil {
		t.Fatal(err)
	}
	c := l.code()
	l.codes[fingerprint(c)] = time.Now().Add(-time.Second)
	if _, _, ok := l.enter(c); ok {
		t.Error("an expired code is valid")
	}
	if c = l.code(); l.codes[fingerprint(c)].After(time.Now().Add(30 * time.Second)) {
		t.Error("a code lasts more than 30 s")
	}
	token, expires, ok := l.enter(c)
	if !ok || expires.Before(time.Now().Add(29*24*time.Hour)) {
		t.Fatal("it does not get in", expires)
	}
	if _, _, ok := l.enter(c); ok {
		t.Error("a code is valid twice")
	}
	b, _ := os.ReadFile(sessionsPath())
	if len(b) == 0 || strings.Contains(string(b), token) {
		t.Errorf("the key is on the disk: %s", b)
	}
	for _, f := range []string{sessionsPath(), tokenPath()} {
		if st, err := os.Stat(f); err != nil || st.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", f, st.Mode(), err)
		}
	}
	m, err := openKeys()
	if err != nil || m.token != l.token || m.sessions[fingerprint(token)] == 0 {
		t.Fatal("on restart the session is lost or the token changes", err)
	}
	m.sessions[fingerprint(token)] -= 1000
	for range maxSession {
		m.enter(m.code())
	}
	if m.sessions[fingerprint(token)] != 0 || len(m.sessions) != maxSession {
		t.Errorf("there are %d sessions", len(m.sessions))
	}
}

// CA-3 and CA-17: the screens ask for nothing outside, do not turn text into HTML and fit in
// less than 1 MB.
func TestScreensWithNothingFromOutside(t *testing.T) {
	away := regexp.MustCompile(`(?:https?:)?//[a-z0-9-]+\.[a-z0-9.-]+[^\s'"` + "`" + `)]*`)
	links := map[string]bool{"http://www.w3.org/2000/svg": true, "https://tailscale.com/download": true, "https://login.tailscale.com/admin/machines": true}
	html := regexp.MustCompile(`innerHTML|outerHTML|insertAdjacentHTML|document\.write|\beval\(|new Function|srcdoc|DOMParser`)
	total := 0
	err := fs.WalkDir(web, "web", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := web.ReadFile(path)
		total += len(b)
		switch filepath.Ext(path) {
		case ".js", ".css", ".html", ".svg":
			for _, u := range away.FindAllString(string(b), -1) {
				if !links[u] {
					t.Errorf("%s leads outside: %s", path, u)
				}
			}
			if m := html.FindString(string(b)); m != "" {
				t.Errorf("%s uses %s", path, m)
			}
		}
		return err
	})
	if err != nil || total == 0 || total > 1<<20 {
		t.Errorf("%d bytes, %v", total, err)
	}
}

// Every class of the style sheet is used by some screen: one that is not is a leftover, or a
// screen that has lost its look because the name changed on one side only.
func TestStylesInUse(t *testing.T) {
	sheet, err := web.ReadFile("web/style.css")
	if err != nil {
		t.Fatal(err)
	}
	var screens strings.Builder
	files, _ := fs.Glob(web, "web/*")
	for _, f := range files {
		if e := filepath.Ext(f); e == ".js" || e == ".html" {
			b, _ := web.ReadFile(f)
			screens.Write(b)
		}
	}
	words := map[string]bool{}
	for _, w := range regexp.MustCompile(`[\w-]+`).FindAllString(screens.String(), -1) {
		words[w] = true
	}
	selectors := regexp.MustCompile(`(?s)/\*.*?\*/|\{[^{}]*\}`).ReplaceAllString(string(sheet), "\n")
	classes := regexp.MustCompile(`\.([a-z][\w-]*)`).FindAllStringSubmatch(selectors, -1)
	if len(classes) < 50 {
		t.Fatalf("only %d classes found", len(classes))
	}
	for _, c := range classes {
		if !words[c[1]] {
			t.Errorf(".%s is in the style sheet and in no screen", c[1])
		}
	}
}

// The token is made again if the file gets damaged.
func TestBrokenToken(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	if err := config.WriteAtomic(tokenPath(), []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if l, err := openKeys(); err != nil || len(l.token) < 40 {
		t.Errorf("%v %v", l, err)
	}
}

// CA-9: if what comes from another machine is cut off, the page knows and asks for it again; it
// does not take it as the end.
func TestLive(t *testing.T) {
	for name, x := range map[string]struct {
		reads io.Reader
		iWant chunk
	}{
		"it ends":        {strings.NewReader("hello\nby"), chunk{TextLine: "hello", Rest: "by", Lines: 1, Ends: true}},
		"it was cut off": {io.MultiReader(strings.NewReader("hello\n"), iotest.ErrReader(io.ErrUnexpectedEOF)), chunk{Fails: true}},
	} {
		var lastIdx chunk
		tail(t.Context(), x.reads, func(y chunk) { lastIdx = y })
		if lastIdx != x.iWant {
			t.Errorf("%s: %+v", name, lastIdx)
		}
	}
}
