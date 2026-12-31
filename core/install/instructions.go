package install

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/tidwall/gjson"
	"golang.org/x/sys/unix"

	"trun/core/config"
	"trun/core/legacy"
	"trun/core/process"
	"trun/core/version"
)

// Instructions is the text agents read in every session (RF-61): short, because the rest is in
// `trun help agents`.
const Instructions = `## Heavy jobs: use trun

On this machine heavy tests, builds and scripts are launched with ` + "`trun`" + ` in front, as in
` + "`trun pytest -n auto`, `trun npm test` or `trun next build`" + `. It waits its turn, chooses the
machine and returns the same output and exit code.

- It may have to queue: give it the longest timeout you can, or launch it in the background.
- Do not add ` + "`--local` or `--host`. `--local`" + ` is only for what needs something already on this
  machine, such as a running server, and it has to say what:
  ` + "`trun --local --reason \"uses the server running on localhost:3000\" …`" + `.
  A server, a port, a browser or a temporary folder that the command itself opens or creates is no
  reason. The git history does not travel with the code. The commands that trun does not know
  stay here anyway, but a test that reads the history needs ` + "`--local`" + `.
- In your scripts, put ` + "`trun`" + ` before each heavy command, not before the whole script.
- Exit 75: it never ran; read why before retrying. Exit 76: it was cut off halfway; check whether
  it finished before repeating it.
- The ` + "`[trun] ■`" + ` line at the end sums up the result and the failures with their file and line.
- Not for development servers or watch modes.
- ` + "`trun status --here` shows the jobs of this project; `trun help agents`" + ` explains the rest.
`

// The two marks the text goes between in the person's file. Claude Code does not give comments to the
// model, so they cost nothing.
const (
	startMark = "<!-- trun:start"
	endMark   = "<!-- trun:end"
	closed    = "-->"
)

var markLine = regexp.MustCompile(`^<!-- trun:start (\S+) ([0-9a-f]{6,64}) `)

func block() string {
	return fmt.Sprintf("%s %s %s · written by `trun setup`, which keeps it up to date. To remove it, delete from here to trun:end, both lines included -->\n%s%s -->",
		startMark, version.Full(), fingerprint(Instructions, 6), Instructions, endMark)
}

// fingerprint does not see the spaces at the end of a line, which an editor removes or adds.
func fingerprint(s string, n int) string {
	ls := strings.Split(strings.TrimRight(s, "\r\n"), "\n")
	for i := range ls {
		ls[i] = strings.TrimRight(ls[i], " \t\r")
	}
	h := sha256.Sum256([]byte(strings.Join(ls, "\n")))
	return hex.EncodeToString(h[:])[:n]
}

// kind is how a file is, by its text alone (0013, R-3).
type kind int

const (
	silent  kind = iota // it does not talk about trun
	copied              // it has a text trun gave to copy, word for word
	current             // it has the block, with this text or that of a later version
	earlier             // the block, with the text of an earlier version
	changed             // the block, changed by hand
	broken              // one of the marks is missing or repeated
	own                 // no block, but it talks about trun: it is the person's own text
)

type reading struct {
	kind     kind
	line     int // where that is, from 1
	from, to int // what the block takes the place of
}

var aboutTrun = regexp.MustCompile(`(?i)(^|[^\pL\pN_])trun([^\pL\pN_]|$)`)

// read says how a file is. If several things fit, the first of these counts: the marks, the block,
// the copied text and the person's own.
func read(s string) reading {
	type line struct {
		text           string
		from, to, next int // without the line break, and where the next one starts
	}
	var ls []line
	for at := 0; at < len(s); {
		n := strings.IndexByte(s[at:], '\n')
		if n < 0 {
			n = len(s) - at
		}
		l := strings.TrimSuffix(s[at:at+n], "\r")
		ls = append(ls, line{strings.TrimRight(l, " \t"), at, at + len(l), min(at+n+1, len(s))})
		at += n + 1
	}
	var starts, ends []int
	talks := 0
	for i, l := range ls {
		switch {
		case strings.HasPrefix(l.text, startMark):
			starts = append(starts, i)
		case strings.HasPrefix(l.text, endMark):
			ends = append(ends, i)
		case talks == 0 && aboutTrun.MatchString(l.text):
			talks = i + 1
		}
	}
	if len(starts)+len(ends) > 0 {
		if len(starts) != 1 || len(ends) != 1 || starts[0] > ends[0] {
			return reading{kind: broken, line: slices.Min(append(starts, ends...)) + 1}
		}
		a, b := ls[starts[0]], ls[ends[0]]
		n := strings.Index(s[b.from:b.to], closed)
		if n < 0 {
			return reading{kind: broken, line: ends[0] + 1}
		}
		// What somebody wrote after the last mark, in its same line, is outside the block.
		r := reading{kind: changed, line: starts[0] + 1, from: a.from, to: b.from + n + len(closed)}
		// What is after the first one, or in the last one, is not lost without asking.
		if strings.Index(a.text, closed) != len(a.text)-len(closed) || strings.TrimSpace(s[b.from+len(endMark):b.from+n]) != "" {
			return r
		}
		body := s[a.next:b.from]
		m := markLine.FindStringSubmatch(a.text)
		switch {
		case fingerprint(body, 64) == fingerprint(Instructions, 64):
			r.kind = current
		case m == nil || fingerprint(body, len(m[2])) != m[2]:
		case version.Compare(m[1], version.Full()) > 0:
			r.kind = current
		default:
			r.kind = earlier
		}
		return r
	}
	given := append([]legacy.Text{{Lines: strings.Count(Instructions, "\n"), Sum: fingerprint(Instructions, 16)}}, legacy.Instructions...)
	for i, l := range ls {
		for _, g := range given {
			if end := i + g.Lines; strings.HasPrefix(l.text, "## ") && end <= len(ls) && fingerprint(s[l.from:ls[end-1].to], len(g.Sum)) == g.Sum {
				return reading{kind: copied, line: i + 1, from: l.from, to: ls[end-1].to}
			}
		}
	}
	if talks > 0 {
		return reading{kind: own, line: talks}
	}
	return reading{}
}

// with puts the block in its place, or at the end. What is around it does not change (R-9).
func with(s string, r reading) string {
	if r.to > 0 {
		return s[:r.from] + block() + s[r.to:]
	}
	if s != "" && !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	return s + block() + "\n"
}

// target is a file of an agent.
type target struct {
	agent string
	path  string // as the person knows it
	real  string // where it leads to
	text  string
	reading
	err      error // why it cannot be read or written
	answered string
}

// What instructions.json remembers of each file: that the person said no, or that the block was put,
// and if it is no longer there, they deleted it (R-3, R-4).
const (
	saidNo = "no"
	placed = "placed"
)

func memoryPath() string { return config.Path("instructions.json") }

// remembered never fails: without it, it is asked about again.
func remembered() map[string]string {
	r := map[string]string{}
	if b, err := os.ReadFile(memoryPath()); err == nil {
		_ = json.Unmarshal(b, &r)
	}
	if r == nil { // the file says null
		return map[string]string{}
	}
	return r
}

func remember(changes map[string]string) error {
	m := remembered()
	same := true
	for k, v := range changes {
		same, m[k] = same && m[k] == v, v
	}
	if same {
		return nil
	}
	b, _ := json.MarshalIndent(m, "", "  ")
	return config.WriteAtomic(memoryPath(), append(b, '\n'), 0o600)
}

func home(env []string) string {
	if h := process.ValueOf(env, "HOME"); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return h
}

// apart says whether this trun has a TRUN_HOME of its own, as when it is tested: it touches none of
// the agents' files (R-11).
func apart(env []string) bool {
	return resolved(config.Dir()) != resolved(filepath.Join(home(env), ".trun"))
}

// resolved is where a path leads to, whether it exists or not.
func resolved(path string) string {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		return r
	}
	if d, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
		return filepath.Join(d, filepath.Base(path))
	}
	return filepath.Clean(path)
}

// used says whether an agent uses a folder: one that only has what trun left in it does not count
// (R-2).
func used(folder string) bool {
	es, err := os.ReadDir(folder)
	return err == nil && slices.ContainsFunc(es, func(e fs.DirEntry) bool {
		if e.Name() == settings {
			s, _, err := readSettings(filepath.Join(folder, settings))
			return err != nil || !onlyTrun(s)
		}
		return !strings.Contains(e.Name(), backupMark)
	})
}

// onlyTrun says whether a settings.json has nothing but the hook and the limits trun puts.
func onlyTrun(s string) bool {
	s, err := withoutHook(s)
	for k, v := range gjson.Parse(s).Map() {
		if k != "env" {
			return false
		}
		for k := range v.Map() {
			if k != defaultLimit && k != maxLimit {
				return false
			}
		}
	}
	return err == nil
}

// claudeUsed are the Claude Code folders the person uses.
func claudeUsed(env []string) []string {
	return slices.DeleteFunc(claudeFolders(env, false), func(d string) bool { return !used(d) })
}

func codexFolder(env []string) string {
	if d := process.ValueOf(env, "CODEX_HOME"); d != "" {
		return d
	}
	return filepath.Join(home(env), ".codex")
}

const claudeCode, codex = "Claude Code", "Codex"

// targets are the files the instructions go in on this machine (R-2).
func targets(env []string) (ts []*target) {
	m := remembered()
	add := func(agent, folder, name string) {
		t := &target{agent: agent, path: filepath.Join(folder, name)}
		t.real = resolved(t.path)
		if slices.ContainsFunc(ts, func(o *target) bool { return o.real == t.real || sameFile(o.real, t.real) }) {
			return
		}
		t.answered = m[t.real]
		t.look()
		ts = append(ts, t)
	}
	for _, d := range claudeUsed(env) {
		add(claudeCode, d, "CLAUDE.md")
	}
	if d := codexFolder(env); used(d) {
		add(codex, d, "AGENTS.md")
	}
	return ts
}

func sameFile(a, b string) bool {
	x, err := os.Stat(a)
	y, err2 := os.Stat(b)
	return err == nil && err2 == nil && os.SameFile(x, y)
}

// look reads the file as it is now.
func (t *target) look() {
	t.text, t.reading, t.err = "", reading{}, untouchable(t.path)
	if st, err := os.Stat(t.path); err != nil || !st.Mode().IsRegular() {
		return
	}
	b, err := os.ReadFile(t.path)
	if err != nil {
		t.err = err
		return
	}
	t.text = string(b)
	t.reading = read(t.text)
}

// untouchable says why a file of the person's is not going to be replaced (R-12).
func untouchable(path string) error {
	st, err := os.Stat(path)
	switch {
	case err == nil && !st.Mode().IsRegular():
		return errors.New("it is not an ordinary file")
	case err == nil && unix.Access(path, unix.W_OK) != nil:
		return errors.New("it is read-only")
	case err == nil:
		if x, ok := st.Sys().(*syscall.Stat_t); ok && x.Nlink > 1 {
			return errors.New("it has another name (a hard link), and changing it would separate them")
		}
	case !errors.Is(err, fs.ErrNotExist):
		return err
	default:
		if _, err := os.Lstat(path); err == nil {
			return errors.New("it is a link that leads nowhere")
		}
	}
	for _, p := range []string{path, resolved(path)} { // the copy goes next to the first, and the new one replaces the second
		if err := unix.Access(filepath.Dir(p), unix.W_OK); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return errors.New("its folder is read-only")
		}
	}
	return nil
}

// missing says whether it is worth asking about: nobody has said anything of that file yet.
func (t *target) missing() bool {
	return t.kind == silent && t.answered == "" || t.kind == copied && t.answered != saidNo
}

// put leaves the block in the file. If somebody writes in it meanwhile, it starts again with what there
// is, unless it is no longer the same case (R-9).
func (t *target) put() (remark string, err error) {
	was, mirror := t.kind, ""
	for range 5 {
		if t.err != nil {
			return "", t.err
		}
		if mirror, err = replace(t.path, []byte(with(t.text, t.reading)), 0o644, func(now string) bool { return now == t.text }); !errors.Is(err, errChanged) {
			break
		}
		if t.look(); t.kind != was {
			break
		}
	}
	if err != nil {
		return "", err
	}
	if t.answered = placed; mirror != "" {
		remark = "; backup in " + short(mirror)
	}
	if err := remember(map[string]string{t.real: placed}); err != nil {
		remark += fmt.Sprintf(". It could not be noted down, so trun will not know if you delete them: %v", err)
	}
	return remark, nil
}

const backupMark = ".bak-trun-"

var errChanged = errors.New("another program is writing in it: try again")

// replace writes a file of the person's and leaves next to it a copy of what it had. A new one gets
// mode; the one there was keeps its own. same says whether what it has now is what the change was
// made from: if it is not, nothing is written.
func replace(path string, data []byte, mode os.FileMode, same func(string) bool) (mirror string, err error) {
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	} else if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	err = config.WriteAtomicIf(path, data, mode, func() error {
		before, err := os.ReadFile(path)
		switch {
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			return err
		case !same(string(before)):
			return errChanged
		case len(before) == 0:
			return nil
		}
		mirror = path + backupMark + time.Now().Format("20060102-150405.000")
		return os.WriteFile(mirror, before, mode)
	})
	return mirror, err
}

// short writes a path as the person does.
func short(path string) string {
	if h, err := os.UserHomeDir(); err == nil {
		if r, ok := strings.CutPrefix(path, h+string(filepath.Separator)); ok {
			return "~/" + r
		}
	}
	return path
}
