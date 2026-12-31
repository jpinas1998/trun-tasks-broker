package install

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/BurntSushi/toml"

	"trun/core/commands"
	"trun/core/daemon"
	"trun/core/profile"
	"trun/core/version"
)

// older is a block as another version of trun would have written it.
func older(v, text string) string {
	return fmt.Sprintf("%s %s %s · written by `trun setup` -->\n%s%s -->", startMark, v, fingerprint(text, 6), text, endMark)
}

// CA-4, CA-6, CA-7 and CA-12 of 0013: how a file is, by its text.
func TestHowAFileIs(t *testing.T) {
	b, err := os.ReadFile("testdata/earlier.md") // the one trun gave to copy before 0013
	if err != nil {
		t.Fatal(err)
	}
	given := string(b)
	const mine = "# Mine\n\n- Use trun with care.\n"
	for what, x := range map[string]struct {
		text string
		kind kind
		line int
	}{
		"empty":                                      {"", silent, 0},
		"without trun":                               {"# Mine\n\nBe nice.\n", silent, 0},
		"trunk, truncate and strun":                  {"Work on trunk, truncate and strun.\nx_trun trun2\n", silent, 0},
		"his own":                                    {"# Mine\n\nUse **Trun**.\n", own, 3},
		"the block":                                  {"a\n" + block() + "\n", current, 2},
		"the block, and his own":                     {mine + block() + "\n" + mine, current, 4},
		"the block with CRLF":                        {strings.ReplaceAll("a\n"+block()+"\n", "\n", "\r\n"), current, 2},
		"the block without spaces":                   {strings.Replace(block(), "watch modes.\n", "watch modes. \t \n", 1) + "   \n", current, 1},
		"this text from another version":             {older("0.0.1", Instructions), current, 1},
		"an earlier text":                            {mine + older("0.0.1", "## Old\n") + "\n" + mine, earlier, 4},
		"a later text":                               {older("99.0.0+1", "## New\n"), current, 1},
		"an earlier one, changed":                    {strings.Replace(older("0.0.1", "## Old\n"), "Old", "Odd", 1), changed, 1},
		"changed":                                    {strings.Replace(block(), "Exit 75", "Exit 57", 1), changed, 1},
		"a mark with too long a number":              {startMark + " 0.0.1 " + strings.Repeat("a", 70) + " x -->\nx\n" + endMark + " -->\n", changed, 1},
		"a mark nobody understands":                  {startMark + " -->\nx\n" + endMark + " -->\n", changed, 1},
		"something after the last mark":              {older("0.0.1", "## Old\n") + "- never push to main\n", earlier, 1},
		"something after the first mark":             {strings.Replace(older("0.0.1", "## Old\n"), "-->\n", "--> never push\n", 1), changed, 1},
		"between the first mark and another comment": {strings.Replace(older("0.0.1", "## Old\n"), "-->\n", "--> never push <!-- mine -->\n", 1), changed, 1},
		"something inside the last mark":             {strings.Replace(older("0.0.1", "## Old\n"), endMark, endMark+" never push", 1), changed, 1},
		"the last mark, half written":                {strings.TrimSuffix(block(), " -->"), broken, strings.Count(block(), "\n") + 1},
		"without the end":                            {"a\n" + strings.Replace(block(), endMark, "<!-- ", 1), broken, 2},
		"without the start":                          {strings.Replace(block(), startMark, "<!-- ", 1), broken, strings.Count(block(), "\n") + 1},
		"twice":                                      {block() + "\n" + block(), broken, 1},
		"the other way round":                        {endMark + " -->\nx\n" + startMark + " 1 a -->\n", broken, 1},
		"a mark in the middle of a line":             {"Delete `" + startMark + "` if you want.\n", own, 1},
		"the copied text":                            {"a\n\n" + Instructions + "\n- Use trun with care.\n", copied, 3},
		"the copied one of before":                   {given, copied, 1},
		"the copied one, and his own":                {mine + "\n" + given + "\n" + mine, copied, 5},
		"the copied one with CRLF":                   {strings.ReplaceAll(given, "\n", "\r\n"), copied, 1},
		"the copied one without line break":          {strings.TrimSuffix(given, "\n"), copied, 1},
		"the copied one, changed":                    {strings.Replace(given, "trun", "TRUN", 3), own, 1},
	} {
		if r := read(x.text); r.kind != x.kind || r.line != x.line {
			t.Errorf("%s: %d in line %d, and not %d in %d", what, r.kind, r.line, x.kind, x.line)
		}
	}
	if version.Compare("99.0.0+1", version.Full()) <= 0 {
		t.Error("this test needs a later version")
	}
}

// R-9: what is around the block does not change, wherever it goes.
func TestTheRestStaysTheSame(t *testing.T) {
	for _, x := range []struct{ before, from, after string }{
		{"", "", ""},
		{"# Mine\n\nBe nice.\n", "", ""},
		{"# Mine\r\n\r\n- Use trun with care.\r\n", older("0.0.1", "## Old\n"), "\r\n- And trun here too.  \r\n\r\n"},
		{"one\n", older("0.0.1", "## Old\n"), ""},
		{"one\n", older("0.0.1", "## Old\n"), "- never push to main\nlast"},
		{"one\n\n", Instructions[:len(Instructions)-1], "\n\n## Mine\n\ntrun\n"},
		{"", strings.Replace(block(), "Exit 75", "Exit 57", 1), "\nlast, without line break"},
	} {
		s := x.before + x.from + x.after
		r := with(s, read(s))
		want := x.before + block() + x.after
		if x.from == "" {
			want += "\n"
		}
		if r != want {
			t.Errorf("%q\n→ %q\nand not %q", s, r, want)
		}
		if again := read(r); again.kind != current {
			t.Errorf("%q: afterwards it is %d", s, again.kind)
		}
	}
	if r := with("without line break", reading{}); r != "without line break\n"+block()+"\n" {
		t.Errorf("%q", r)
	}
}

// R-2: a folder that only has what trun left in it does not count.
func TestFoldersInUse(t *testing.T) {
	d := t.TempDir()
	write := func(name, s string) {
		if err := os.WriteFile(filepath.Join(d, name), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	is := func(what string, want bool) {
		t.Helper()
		if used(d) != want {
			t.Errorf("%s: %v", what, !want)
		}
	}
	is("empty", false)
	if _, err := PutHook(filepath.Join(d, settings), "/x/trun hook", true); err != nil {
		t.Fatal(err)
	}
	write(settings+backupMark+"20260101-000000.000", "{}")
	is("only trun's hook", false)
	write("history.jsonl", "")
	is("with something else", true)
	os.Remove(filepath.Join(d, "history.jsonl"))
	write(settings, `{"model": "x"}`)
	is("with settings of the person's", true)
	write(settings, "{broken")
	is("with settings that cannot be read", true)
	if used(filepath.Join(d, "missing")) {
		t.Error("one that does not exist")
	}
}

// R-12: the copy next to it, the permissions and the link.
func TestReplace(t *testing.T) {
	d := t.TempDir()
	real, link := filepath.Join(d, "real.md"), filepath.Join(d, "CLAUDE.md")
	os.WriteFile(real, []byte("before"), 0o640)
	os.Symlink(real, link)
	mirror, err := replace(link, []byte("after"), 0o644, func(now string) bool { return now == "before" })
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(real)
	m, _ := os.ReadFile(mirror)
	st, _ := os.Stat(real)
	if string(b) != "after" || string(m) != "before" || st.Mode().Perm() != 0o640 || filepath.Dir(mirror) != d {
		t.Errorf("%q, %q in %s, %v", b, m, mirror, st.Mode())
	}
	if l, err := os.Readlink(link); err != nil || l != real {
		t.Error("the link was replaced")
	}
	if m, err := replace(filepath.Join(d, "new", "x.md"), []byte("x"), 0o644, func(now string) bool { return now == "" }); m != "" || err != nil {
		t.Errorf("a new one: %q %v", m, err)
	}
	// R-9: what somebody else has written meanwhile is not lost.
	if m, err := replace(link, []byte("again"), 0o644, func(now string) bool { return now == "before" }); m != "" || !errors.Is(err, errChanged) {
		t.Errorf("one that has changed: %q %v", m, err)
	}
	if b, _ := os.ReadFile(real); string(b) != "after" {
		t.Errorf("it was written: %q", b)
	}
}

// R-25: a limit is only raised.
func TestRaise(t *testing.T) {
	p := filepath.Join(t.TempDir(), settings)
	os.WriteFile(p, []byte(`{"env": {"BASH_DEFAULT_TIMEOUT_MS": "1000", "BASH_MAX_TIMEOUT_MS": 7200000}}`), 0o600)
	if _, err := adjust(p, "/x/trun hook", false, true); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if s := string(b); !strings.Contains(s, `"BASH_DEFAULT_TIMEOUT_MS": "900000"`) || !strings.Contains(s, `7200000`) || strings.Contains(s, "hook") {
		t.Errorf("%s", s)
	}
}

func TestInstructionsAreShort(t *testing.T) {
	// They are read in every session, of every project.
	if n := strings.Count(Instructions, "\n"); n > 20 || !strings.HasSuffix(Instructions, "\n") {
		t.Errorf("%d lines", n)
	}
	if ls := strings.Split(Instructions, "\n"); slices.ContainsFunc(ls, func(l string) bool { return len(l) > 125 }) {
		t.Error("there is a line that is too long")
	}
}

// 0016, CA-13: what is no reason for --local, there and in `trun help agents`.
func TestInstructionsOnLocal(t *testing.T) {
	for _, s := range []string{Instructions, commands.Guide()} {
		s = strings.Join(strings.Fields(s), " ")
		for _, x := range []string{"A server, a port, a browser or a temporary folder that the command itself opens or creates is no reason", "The git history does not travel with the code. The commands that trun does not know stay", "but a test that reads the history needs"} {
			if !strings.Contains(s, x) {
				t.Errorf("%q is missing in\n%s", x, s)
			}
		}
	}
}

// 0016, R-11: how a project says that what trun does not know shares something, with the name it uses.
func TestGuideOnUses(t *testing.T) {
	var c struct{ Uses map[string][]string }
	g := commands.Guide()
	i := strings.Index(g, "    [uses]\n")
	if i < 0 {
		t.Fatal(g)
	}
	block, _, _ := strings.Cut(g[i:], "\n\n")
	if _, err := toml.Decode(block, &c); err != nil || len(c.Uses["make"]) != 1 {
		t.Fatalf("%v in %q", err, block)
	}
	d := profile.Declares{Runners: c.Uses}
	tests := profile.Uses([]string{"python", "manage.py", "test"}, nil, nil, "/", profile.Declares{})
	if u := profile.Uses([]string{"make", "e2e"}, nil, nil, "/", d); !slices.Equal(u.Resources, tests.Resources) {
		t.Errorf("make uses %v, and the tests of Django %v", u.Resources, tests.Resources)
	}
	if u := profile.Uses([]string{"node", "x.js"}, nil, nil, "/", d); len(u.Resources) != 0 {
		t.Errorf("the other scripts go on as they were: %v", u.Resources)
	}
}

// A file that is written while the block goes in keeps everything, and one that cannot be is said.
func TestPut(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	d := t.TempDir()
	path := filepath.Join(d, "CLAUDE.md")
	at := func() *target {
		x := &target{agent: claudeCode, path: path, real: resolved(path)}
		x.look()
		return x
	}
	os.WriteFile(path, []byte("one\n"), 0o644)
	x := at()
	os.WriteFile(path, []byte("one\ntwo\n"), 0o644) // after having been read
	if _, err := x.put(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); !strings.HasPrefix(string(b), "one\ntwo\n"+startMark) {
		t.Errorf("%s", b)
	}
	os.WriteFile(path, []byte("one\n"), 0o644)
	x = at()
	os.WriteFile(path, []byte("one\ntrun is mine\n"), 0o644) // now it is the person's own
	if _, err := x.put(); err == nil {
		t.Error("it was put on top of the person's own")
	}

	// Without being able to note it down, it is there all the same, and that is what is said.
	os.WriteFile(path, []byte("one\n"), 0o644)
	os.Remove(memoryPath())
	os.MkdirAll(filepath.Join(memoryPath(), "x"), 0o755)
	if s, err := at().put(); err != nil || !strings.Contains(s, "backup in") || !strings.Contains(s, "could not be noted down") {
		t.Errorf("%q %v", s, err)
	}
	os.RemoveAll(memoryPath())
	os.WriteFile(memoryPath(), []byte("null"), 0o600)
	if err := remember(map[string]string{"a": saidNo}); err != nil || remembered()["a"] != saidNo {
		t.Errorf("a memory that says null: %v", err)
	}

	// The ones that cannot be changed.
	os.WriteFile(path, []byte("one\n"), 0o644)
	os.Link(path, filepath.Join(d, "other"))
	if x := at(); x.err == nil || !strings.Contains(x.err.Error(), "hard link") {
		t.Errorf("a hard link: %v", x.err)
	}
	os.Remove(path)
	if err := syscall.Mkfifo(path, 0o600); err == nil {
		if x := at(); x.err == nil {
			t.Error("a pipe")
		}
	}
	os.Remove(path)
	os.WriteFile(path, []byte("one\n"), 0o644)
	os.Chmod(d, 0o555)
	defer os.Chmod(d, 0o755)
	if x := at(); os.Getuid() != 0 && x.err == nil {
		t.Error("a folder that cannot be written")
	}
}

// Taking the notice off in the panel is a "no" too: the next setup does not put it back (R-8).
func TestTheNoticeInThePanel(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	h := t.TempDir()
	d := filepath.Join(h, ".claude")
	os.MkdirAll(d, 0o755)
	os.WriteFile(filepath.Join(d, settings), []byte(`{"model":"x"}`), 0o600)
	if _, err := PutHook(filepath.Join(d, settings), "/bin/trun hook", false); err != nil || hookInPlace(d) == "" {
		t.Fatal(err)
	}
	env := []string{"HOME=" + h}
	if err := daemon.PutNotice(env, false); err != nil || hookInPlace(d) != "" || !saidNoTo(d) {
		t.Errorf("taken off: %v %q %v", err, hookInPlace(d), saidNoTo(d))
	}
	if err := daemon.PutNotice(env, true); err != nil || saidNoTo(d) {
		t.Errorf("put back: %v %v", err, saidNoTo(d))
	}
}

// The question fits in a terminal of 100 columns.
func TestWidth(t *testing.T) {
	for l := range strings.Lines(Instructions) {
		if n := len([]rune(strings.TrimRight(l, "\n"))); n > 98 {
			t.Errorf("%d: %s", n, l)
		}
	}
}

// Claude Code's settings.json has the same protections, also when the panel changes it (R-12).
func TestSettingsThatCannotBeChanged(t *testing.T) {
	d := t.TempDir()
	path := filepath.Join(d, settings)
	fails := func(what, why string) {
		t.Helper()
		before, _ := os.ReadFile(path)
		if _, err := PutHook(path, "/bin/trun hook", false); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %v", what, err)
		}
		if b, _ := os.ReadFile(path); string(b) != string(before) {
			t.Errorf("%s: it was changed: %s", what, b)
		}
	}
	os.Symlink(filepath.Join(d, "nowhere.json"), path)
	fails("a link that leads nowhere", "leads nowhere")
	os.Remove(path)
	os.WriteFile(path, []byte(`{"model":"x"}`), 0o444)
	if os.Getuid() != 0 {
		fails("read-only", "read-only")
	}
	os.Chmod(path, 0o644)
	os.Link(path, filepath.Join(d, "other"))
	fails("a hard link", "hard link")
	os.Remove(filepath.Join(d, "other"))
	if _, err := writeSettings(path, `{"model":"old"}`, `{}`); !errors.Is(err, errChanged) {
		t.Errorf("somebody has changed it meanwhile: %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != `{"model":"x"}` {
		t.Errorf("it was lost: %s", b)
	}
}

// Two agents with the same file, by another name, are one file.
func TestTheSameFileTwice(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	h := t.TempDir()
	for _, d := range []string{".claude", ".codex"} {
		os.MkdirAll(filepath.Join(h, d), 0o755)
		os.WriteFile(filepath.Join(h, d, "history.jsonl"), nil, 0o600)
	}
	file := filepath.Join(h, ".claude", "CLAUDE.md")
	os.WriteFile(file, []byte("x\n"), 0o644)
	if n := len(targets([]string{"HOME=" + h})); n != 2 {
		t.Fatalf("%d files, and not 2", n)
	}
	os.Link(file, filepath.Join(h, ".codex", "AGENTS.md"))
	if n := len(targets([]string{"HOME=" + h})); n != 1 {
		t.Errorf("%d files, and not 1", n)
	}
}

func TestBashFile(t *testing.T) {
	h := t.TempDir()
	for _, f := range []string{"", ".profile", ".bash_login", ".bash_profile"} { // each one wins over those before
		want := "~/" + f
		if f == "" {
			want = "~/.bash_profile"
		} else {
			os.WriteFile(filepath.Join(h, f), nil, 0o600)
		}
		if got := bashFile(h); got != want {
			t.Errorf("with %q: %s", f, got)
		}
	}
}
