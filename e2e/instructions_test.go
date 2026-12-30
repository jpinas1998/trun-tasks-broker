package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The instructions for agents (docs/specs/0013-setup-and-agents-cli.md, CA-1 to CA-13 and CA-21).
// Each test has its own home folder, with trun's usual one inside: with another TRUN_HOME, trun does
// not touch any of this.

const (
	question = "Add it? [Y/n]"
	mine     = "# Mine\n\nBe nice.\n"
)

// person is a machine somebody uses, with these files in their home folder.
func person(t *testing.T, files map[string]string) (*pc, string) {
	t.Helper()
	e := &pc{name: "here", bench: newOne(t, "")}
	h := filepath.Join(e.home, "home")
	if err := os.Symlink(e.home, filepath.Join(h, ".trun")); err != nil {
		t.Fatal(err)
	}
	for f, s := range files {
		e.write(filepath.Join(h, f), s)
	}
	e.env = append(e.env, "TRUN_NO_SERVICE=1")
	return e, h
}

func text(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Errorf("%v", err)
	}
	return string(b)
}

// olderBlock is what another version of trun would have written.
func olderBlock(version, s string) string {
	h := sha256.Sum256([]byte(strings.TrimRight(s, "\n")))
	return "<!-- trun:start " + version + " " + hex.EncodeToString(h[:])[:6] + " · written by `trun setup` -->\n" + s + "<!-- trun:end -->"
}

func hasBlock(s string) bool {
	return strings.Count(s, "<!-- trun:start") == 1 && strings.Count(s, "## Heavy jobs: use trun\n") == 1 && strings.Count(s, "<!-- trun:end -->") == 1
}

func (e *pc) asAgent(args ...string) output {
	c := e.cmd(args...)
	c.Env = append(c.Env, "CLAUDECODE=1")
	return runCmd(c)
}

func ended(t *testing.T, what string, x *terminal, code int, parts ...string) string {
	t.Helper()
	c, s := x.end()
	output{out: s, code: c}.es(t, what, code, parts...)
	return s
}

func TestInstructionsAsked(t *testing.T) { // CA-1, CA-2, CA-3 and CA-9
	t.Parallel()
	e, h := person(t, map[string]string{".claude/CLAUDE.md": "# Mine\n\nBe nice"})
	file := filepath.Join(h, ".claude", "CLAUDE.md")

	// With nobody to ask, it is only said.
	e.trun("setup").es(t, "without a terminal", 0, "missing in ~/.claude/CLAUDE.md", "trun setup --instructions", "!Ask the person")
	x := e.cmd("setup")
	x.Env = append(x.Env, "CLAUDECODE=1")
	ended(t, "an agent on a terminal", e.onTerminal(x), 0, "missing in ~/.claude/CLAUDE.md", "Ask the person first", "!"+question)
	e.trun("setup", "--no-instructions").es(t, "without them", 0, "!CLAUDE.md")
	if s := text(t, file); s != "# Mine\n\nBe nice" {
		t.Fatalf("it touched the file: %q", s)
	}

	s := ended(t, "Enter", e.terminal("setup").waits(question, "\r"), 0, "~/.claude/CLAUDE.md", "at the end, between two marks", "## Heavy jobs: use trun", "added to ~/.claude/CLAUDE.md", "!Codex")
	if strings.Index(s, "Done.") > strings.Index(s, "Tell your agents") {
		t.Errorf("the question is not the last thing:\n%s", s)
	}
	b := text(t, file)
	if !strings.HasPrefix(b, "# Mine\n\nBe nice\n<!-- trun:start ") || !strings.HasSuffix(b, "\n<!-- trun:end -->\n") || !hasBlock(b) {
		t.Errorf("%s", b)
	}
	if c, _ := filepath.Glob(file + ".bak-trun-*"); len(c) != 1 || text(t, c[0]) != "# Mine\n\nBe nice" {
		t.Errorf("copies: %v", c)
	}
	if strings.Contains(text(t, filepath.Join(h, ".trun", "AGENTS.md")), "trun:start") {
		t.Error("the text for other agents has marks")
	}
	ended(t, "again", e.terminal("setup"), 0, "they are in ~/.claude/CLAUDE.md", "!"+question)

	// Deleted by hand: it does not come back on its own.
	e.write(file, mine)
	ended(t, "deleted", e.terminal("setup"), 0, "you deleted them from ~/.claude/CLAUDE.md", "!"+question)
	e.asAgent("setup", "--instructions").es(t, "deleted, an agent", 2, "you deleted them")
	e.trun("setup", "--instructions").es(t, "deleted, without a terminal", 2, "you deleted them")
	if text(t, file) != mine {
		t.Error("it came back")
	}
	ended(t, "deleted, a person", e.terminal("setup", "--instructions"), 0, "added to")
	if !hasBlock(text(t, file)) {
		t.Error("a person asked for it and it is not there")
	}

	// "No" is remembered, and what is new is still asked about.
	e, h = person(t, map[string]string{".claude/CLAUDE.md": mine})
	file = filepath.Join(h, ".claude", "CLAUDE.md")
	ended(t, "no", e.terminal("setup").waits(question, "n"), 0, "it will not be asked again")
	ended(t, "after the no", e.terminal("setup"), 0, "you said no to them in ~/.claude/CLAUDE.md", "!"+question)
	e.asAgent("setup", "--instructions").es(t, "no, an agent", 2, "you said no")
	e.write(filepath.Join(h, ".codex", "config.toml"), "x = 1\n")
	ended(t, "a new Codex", e.terminal("setup").waits("Tell your agents", "").waits("~/.codex/AGENTS.md", "").waits(question, "Y"), 0, "new file", "added to ~/.codex/AGENTS.md")
	if text(t, file) != mine || !hasBlock(text(t, filepath.Join(h, ".codex", "AGENTS.md"))) {
		t.Error("the no was not respected, or Codex has nothing")
	}
	ended(t, "no, a person", e.terminal("setup", "--instructions"), 0, "added to ~/.claude/CLAUDE.md")

	// With an agent, with their permission.
	e, h = person(t, map[string]string{".claude/history.jsonl": ""})
	e.asAgent("setup", "--instructions").es(t, "the permission", 0, "added to ~/.claude/CLAUDE.md")
	if !hasBlock(text(t, filepath.Join(h, ".claude", "CLAUDE.md"))) {
		t.Error("it is not there")
	}
	e.asAgent("setup", "--instructions", "--no-instructions").es(t, "both", 2, "cannot be used together", "Usage:", "!Configuration")

	// Without agents there is nobody to tell, not even the second time, when trun has left its hook.
	e, h = person(t, nil)
	for _, n := range []string{"first", "second"} {
		ended(t, n+" time without agents", e.terminal("setup"), 0, "Done.", "!"+question, "!CLAUDE.md")
	}
	if fs := files(filepath.Join(h, ".claude")); slices.Contains(fs, "CLAUDE.md") || !slices.Contains(fs, "settings.json") {
		t.Errorf("%v", fs)
	}
	if _, err := os.Stat(filepath.Join(h, ".codex")); err == nil {
		t.Error("it created Codex's folder")
	}
}

func TestInstructionsHisOwn(t *testing.T) { // CA-4, CA-5, CA-10 and CA-12
	t.Parallel()
	const own = "# Mine\n\nHeavy things go through trun.\n"
	e, h := person(t, map[string]string{".claude/CLAUDE.md": own, ".codex/config.toml": "x = 1\n"})
	file := filepath.Join(h, ".claude", "CLAUDE.md")
	s := ended(t, "his own", e.terminal("setup").waits(question, "\r"), 0, "~/.claude/CLAUDE.md:3 already has your own", "added to ~/.codex/AGENTS.md")
	if _, q, _ := strings.Cut(s, "Tell your agents"); strings.Contains(q, ".claude/CLAUDE.md") {
		t.Errorf("it is in the question:\n%s", q)
	}
	e.write(filepath.Join(e.home, "instructions.json"), `{"`+file+`": "no"}`)
	ended(t, "his own, by --instructions", e.terminal("setup", "--instructions"), 2, "~/.claude/CLAUDE.md:3 already has your own", "they are in ~/.codex/AGENTS.md")
	if text(t, file) != own {
		t.Error("it was touched")
	}
	e.write(file, "Work on trunk.\n")
	os.Remove(filepath.Join(e.home, "instructions.json"))
	ended(t, "trunk", e.terminal("setup").waits(question, "\r"), 0, "added to ~/.claude/CLAUDE.md")

	// Two folders and a single file.
	e, h = person(t, map[string]string{".claude/x": "", "work/CLAUDE.md": mine})
	link := filepath.Join(h, ".claude", "CLAUDE.md")
	os.Symlink(filepath.Join(h, "work", "CLAUDE.md"), link)
	e.env = append(e.env, "CLAUDE_CONFIG_DIR="+filepath.Join(h, "work"))
	s = ended(t, "a link", e.terminal("setup").waits(question, "\r"), 0)
	if st, err := os.Lstat(link); err != nil || st.Mode()&os.ModeSymlink == 0 || !hasBlock(text(t, link)) || strings.Count(s, "added to") != 1 {
		t.Errorf("%v\n%s", err, s)
	}

	// The text copied by hand gives way to the block, in its place.
	given := text(t, "../internal/install/testdata/earlier.md")
	e, h = person(t, map[string]string{".claude/CLAUDE.md": mine + "\n" + given + "\n- And trun, with care.\n"})
	ended(t, "copied", e.terminal("setup").waits("in the place of the text you copied", "").waits(question, "\r"), 0, "added to")
	s = text(t, filepath.Join(h, ".claude", "CLAUDE.md"))
	if !strings.HasPrefix(s, mine+"\n<!-- trun:start ") || !strings.HasSuffix(s, "<!-- trun:end -->\n\n- And trun, with care.\n") || !hasBlock(s) {
		t.Errorf("%s", s)
	}

	// Each one that cannot be is said, and it goes on with the others.
	e, h = person(t, map[string]string{".claude/CLAUDE.md": mine, ".codex/config.toml": ""})
	file, link = filepath.Join(h, ".claude", "CLAUDE.md"), filepath.Join(h, ".codex", "AGENTS.md")
	os.Chmod(file, 0o444)
	ended(t, "read-only", e.terminal("setup", "--instructions"), 1, "~/.claude/CLAUDE.md cannot be changed: it is read-only", "added to ~/.codex/AGENTS.md")
	if text(t, file) != mine || !hasBlock(text(t, link)) {
		t.Error("the wrong one was changed")
	}
	os.Remove(link)
	os.Symlink(filepath.Join(h, "nowhere", "x.md"), link)
	os.Remove(filepath.Join(e.home, "instructions.json"))
	os.Chmod(file, 0o644)
	e.write(file, own)
	ended(t, "a link that leads nowhere and his own", e.terminal("setup", "--instructions"), 1, "a link that leads nowhere", "CLAUDE.md:3 already has your own")
	if _, err := os.Stat(filepath.Join(h, "nowhere")); err == nil || text(t, file) != own {
		t.Error("it followed the link, or touched his own")
	}
	ended(t, "without --instructions it is not a failure", e.terminal("setup"), 0, "a link that leads nowhere")
}

func TestInstructionsKept(t *testing.T) { // CA-6, CA-7, CA-13 and CA-21
	t.Parallel()
	const below = "\n\n## Mine\n\n- With trun, slowly.  \n"
	e, h := person(t, map[string]string{".claude/CLAUDE.md": mine + olderBlock("0.0.1+5", "## Old\n") + below})
	file := filepath.Join(h, ".claude", "CLAUDE.md")
	untouched := func(what string, before string, code int, args []string, parts ...string) {
		t.Helper()
		e.write(file, before)
		old := time.Now().Add(-time.Hour)
		os.Chtimes(file, old, old)
		e.trun(args...).es(t, what, code, parts...)
		if st, err := os.Stat(file); err != nil || !st.ModTime().Equal(old) && st.ModTime().Sub(old).Abs() > time.Second || text(t, file) != before {
			t.Errorf("%s: it was written", what)
		}
	}
	setup := []string{"setup"}

	// The service, on starting with another version, touches nothing.
	before := text(t, file)
	for _, v := range []string{"100", "200"} {
		e.version(v)
		e.trun("status").es(t, "status", 0)
	}
	if text(t, file) != before {
		t.Error("the service touched it")
	}
	e.bin = binary

	contains(t, e.trun("doctor").out, "an earlier version: run `trun setup`")
	e.trun("setup").es(t, "an earlier one", 0, "updated in ~/.claude/CLAUDE.md")
	s := text(t, file)
	if !strings.HasPrefix(s, mine+"<!-- trun:start ") || !strings.HasSuffix(s, "<!-- trun:end -->"+below) || !hasBlock(s) || strings.Contains(s, "## Old") {
		t.Errorf("%s", s)
	}
	doctor := e.trun("doctor")
	contains(t, doctor.out, "for Claude Code, in ~/.claude/CLAUDE.md")

	untouched("the same text", s, 0, setup, "they are in")
	_, i, _ := strings.Cut(s, "<!-- trun:start ")
	i, _, _ = strings.Cut(i, " ")
	untouched("the same text of another version", strings.Replace(s, i, "0.0.1+1", 1), 0, setup, "they are in")
	untouched("a later one", mine+olderBlock("99.0.0+1", "## New\n"), 0, setup, "they are in")
	untouched("without them", mine+olderBlock("0.0.1", "## Old\n"), 0, []string{"setup", "--no-instructions"}, "!CLAUDE.md")

	hisOwn := strings.Replace(s, "Exit 75", "Exit 57", 1)
	untouched("changed", hisOwn, 0, setup, "you changed trun's block in ~/.claude/CLAUDE.md:4")
	untouched("changed, an agent", hisOwn, 2, []string{"setup", "--instructions"}, "you changed trun's block")
	e.trun("doctor").es(t, "doctor, changed", doctor.code, "you changed them in ~/.claude/CLAUDE.md:4")
	ended(t, "changed, a person", e.terminal("setup", "--instructions"), 0, "added to")
	if text(t, file) != s {
		t.Error("trun's text did not come back")
	}
	half := strings.Replace(s, "<!-- trun:end -->", "", 1)
	untouched("a mark is missing", half, 0, setup, "~/.claude/CLAUDE.md:4 one of trun's two marks is missing")
	ended(t, "a mark is missing, a person", e.terminal("setup", "--instructions"), 2, "one of trun's two marks is missing")
	if text(t, file) != half {
		t.Error("it was touched")
	}
	e.trun("doctor").es(t, "doctor, a mark is missing", doctor.code, "one of trun's two marks is missing")
	e.write(file, "Use trun.\n")
	e.trun("doctor").es(t, "doctor, his own", doctor.code, "your own, in ~/.claude/CLAUDE.md:1")
	e.write(file, mine)
	e.trun("doctor").es(t, "doctor, deleted", doctor.code, "you deleted them from ~/.claude/CLAUDE.md")
	os.Remove(filepath.Join(e.home, "instructions.json"))
	e.write(filepath.Join(h, ".codex", "AGENTS.md"), s)
	e.write(filepath.Join(h, ".codex", "AGENTS.override.md"), "Other.\n")
	e.trun("doctor").es(t, "doctor, missing", doctor.code, "missing in ~/.claude/CLAUDE.md", "Codex does not read ~/.codex/AGENTS.md")

	// With a TRUN_HOME of its own, trun is being tested: nothing is touched.
	other := newOne(t, "")
	c := other.cmd("setup", "--instructions")
	c.Env = append(c.Env, "HOME="+h, "TRUN_NO_SERVICE=1")
	runCmd(c).es(t, "another TRUN_HOME", 0, "with a TRUN_HOME of its own")
	if text(t, file) != mine {
		t.Error("it was touched")
	}
}

func TestInstructionsUnanswered(t *testing.T) { // CA-8
	t.Parallel()
	e, h := person(t, map[string]string{".claude/CLAUDE.md": mine})
	file := filepath.Join(h, ".claude", "CLAUDE.md")
	for what, keys := range map[string]string{"Ctrl-C": "\x03", "Ctrl-D": "\x04", "Esc": "\x1b"} {
		ended(t, what, e.terminal("setup").waits(question, keys), 0, "Done.", "Nothing has been added", "will ask again")
	}
	x := e.terminal("setup").waits(question, "\x1b[A") // an arrow is not Esc
	time.Sleep(200 * time.Millisecond)
	x.p.Write([]byte("n"))
	ended(t, "an arrow and n", x, 0, "it will not be asked again")
	os.Remove(filepath.Join(e.home, "instructions.json"))
	c := e.cmd("setup")
	c.Env = append(c.Env, "TRUN_TEST_PATIENCE=200ms")
	ended(t, "nobody answers", e.onTerminal(c).waits(question, ""), 0, "Nothing has been added")
	if text(t, file) != mine {
		t.Fatal("it was added")
	}
	if _, err := os.Stat(filepath.Join(e.home, "instructions.json")); err == nil {
		t.Error("it was remembered")
	}

	// What was typed before the question does not answer it.
	x = e.terminal("setup")
	x.p.Write([]byte("\r\r"))
	x.waits(question, "")
	time.Sleep(300 * time.Millisecond)
	if text(t, file) != mine {
		t.Error("an Enter from before answered")
	}
	// What another program writes meanwhile is still there.
	e.write(file, mine+"Something new.\n")
	x.p.Write([]byte("y"))
	ended(t, "written meanwhile", x, 0, "added to")
	if s := text(t, file); !strings.HasPrefix(s, mine+"Something new.\n<!-- trun:start") {
		t.Errorf("%s", s)
	}
}
