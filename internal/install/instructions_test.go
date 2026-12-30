package install

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"trun/internal/version"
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
		"empty":                             {"", silent, 0},
		"without trun":                      {"# Mine\n\nBe nice.\n", silent, 0},
		"trunk, truncate and strun":         {"Work on trunk, truncate and strun.\nx_trun trun2\n", silent, 0},
		"his own":                           {"# Mine\n\nUse **Trun**.\n", own, 3},
		"the block":                         {"a\n" + block() + "\n", current, 2},
		"the block, and his own":            {mine + block() + "\n" + mine, current, 4},
		"the block with CRLF":               {strings.ReplaceAll("a\n"+block()+"\n", "\n", "\r\n"), current, 2},
		"the block without spaces":          {strings.Replace(block(), "trun:start", "trun:start", 1) + "   \n", current, 1},
		"this text from another version":    {older("0.0.1", Instructions), current, 1},
		"an earlier text":                   {mine + older("0.0.1", "## Old\n") + "\n" + mine, earlier, 4},
		"a later text":                      {older("99.0.0+1", "## New\n"), current, 1},
		"an earlier one, changed":           {strings.Replace(older("0.0.1", "## Old\n"), "Old", "Odd", 1), changed, 1},
		"changed":                           {strings.Replace(block(), "Exit 75", "Exit 57", 1), changed, 1},
		"a mark nobody understands":         {startMark + " -->\nx\n" + endMark + " -->\n", changed, 1},
		"without the end":                   {"a\n" + strings.Replace(block(), endMark, "<!-- ", 1), broken, 2},
		"without the start":                 {strings.Replace(block(), startMark, "<!-- ", 1), broken, strings.Count(block(), "\n") + 1},
		"twice":                             {block() + "\n" + block(), broken, 1},
		"the other way round":               {endMark + " -->\nx\n" + startMark + " 1 a -->\n", broken, 1},
		"a mark in the middle of a line":    {"Delete `" + startMark + "` if you want.\n", own, 1},
		"the copied text":                   {"a\n\n" + Instructions + "\n- Use trun with care.\n", copied, 3},
		"the copied one of before":          {given, copied, 1},
		"the copied one, and his own":       {mine + "\n" + given + "\n" + mine, copied, 5},
		"the copied one with CRLF":          {strings.ReplaceAll(given, "\n", "\r\n"), copied, 1},
		"the copied one without line break": {strings.TrimSuffix(given, "\n"), copied, 1},
		"the copied one, changed":           {strings.Replace(given, "trun", "TRUN", 3), own, 1},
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
	mirror, err := replace(link, []byte("after"), 0o644)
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
	if m, err := replace(filepath.Join(d, "new", "x.md"), []byte("x"), 0o644); m != "" || err != nil {
		t.Errorf("a new one: %q %v", m, err)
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
