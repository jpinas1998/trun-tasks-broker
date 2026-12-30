package install

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"trun/core/client"
	"trun/core/commands"
	"trun/core/process"
)

// This file is the last step of an installation: tell the agents to use trun, if the person wants
// (0013, R-1 to R-8).

// permission is what was said on launching it.
type permission int

const (
	asksFirst permission = iota
	given                // --instructions
	refused              // --no-instructions
)

// offer is what the question is about.
type offer struct {
	files []*target
	hooks []string // Claude Code folders without the notice: only the installation line asks about them
}

func (o offer) empty() bool { return len(o.files)+len(o.hooks) == 0 }

func say(mark, f string, a ...any) { fmt.Printf(mark+" "+f+"\n", a...) }

const (
	title   = "Instructions for agents"
	notHere = "with a TRUN_HOME other than ~/.trun, they are neither asked about nor added"
)

// tellAgents puts the instructions, updates them or asks. line says that it is the installation line,
// which had not touched the agents and whose input is the script. It returns the exit code this step
// asks for. Without hooks, the notice is not added in any case.
func tellAgents(exe string, p permission, line, hooks bool) (code int) {
	env := os.Environ()
	switch {
	case apart(env):
		say("·", "%s: %s", title, notHere)
		return 0
	case p == refused:
		return 0
	}
	ts := targets(env)
	if p == given {
		return putAll(exe, ts, client.Person(), hooks)
	}
	var o offer
	for _, t := range ts {
		if t.missing() && t.err == nil {
			o.files = append(o.files, t)
			continue
		}
		t.keep()
	}
	if line {
		for _, d := range claudeUsed(env) {
			if hookInPlace(d) == "" && !saidNoTo(d) {
				o.hooks = append(o.hooks, d)
			}
		}
	}
	if o.empty() {
		return 0
	}
	keys := client.Keyboard(line)
	if keys == nil {
		o.unasked()
		return 0
	}
	if keys != os.Stdin {
		defer keys.Close()
	}
	o.show()
	nothingAdded := "Nothing has been added"
	if len(o.hooks) == 0 {
		nothingAdded = "The instructions have not been added"
	}
	switch ask(keys, patience()) {
	case yes:
		for _, t := range o.files {
			t.add(false)
		}
		for _, d := range o.hooks {
			addHook(d, exe)
		}
	case no:
		m := map[string]string{}
		for _, t := range o.files {
			m[t.real] = saidNo
		}
		for _, d := range o.hooks {
			m[hookKey(d)] = saidNo
		}
		if err := remember(m); err != nil {
			say("✖", "%s: it could not be noted down, so it will be asked again: %v", title, err)
			return 0
		}
		fmt.Println(nothingAdded + ", and it will not be asked again.\nIf you change your mind: `trun setup --instructions`.")
		if len(o.hooks) == 0 && slices.ContainsFunc(claudeUsed(env), func(d string) bool { return hookInPlace(d) != "" }) {
			fmt.Println("Claude Code's hook stays: it stops the heavy commands launched without trun. \nThe panel takes it off, in Settings (\"Notice in Claude Code\").")
		}
	default:
		fmt.Println(nothingAdded + ". `trun setup` will ask again.")
	}
	return 0
}

func (t *target) name() string { return "Instructions for " + t.agent }

func (t *target) at() string { return fmt.Sprintf("%s:%d", short(t.path), t.line) }

// keep is what `trun setup` does on its own with a file that is not in the question.
func (t *target) keep() {
	switch {
	case t.kind == earlier || t.kind == current:
		t.renew()
	case t.missing():
		say("!", "%s: %s cannot be changed: %v", t.name(), short(t.path), t.err)
	default:
		say("·", "%s", t.why())
	}
}

// renew leaves trun's block with the text of now. It is not written if it already has it (R-10).
func (t *target) renew() (code int) {
	if t.kind == current {
		say("✔", "%s: they are in %s", t.name(), short(t.path))
		t.warn()
		if t.answered != placed { // somebody pasted it, or the memory was lost: if it is deleted, it will be known
			_ = remember(map[string]string{t.real: placed})
		}
		return 0
	}
	remark, err := t.put()
	if err != nil {
		say("✖", "%s: those in %s are of an earlier version and cannot be updated: %v", t.name(), short(t.path), err)
		return 1
	}
	say("✔", "%s: updated in %s%s", t.name(), short(t.path), remark)
	return 0
}

// why a file is left as it is, and what to do about it. An agent is not told to do what only the
// person can: neither to insist nor to delete what they wrote (R-23).
func (t *target) why() string { return t.name() + ": " + t.reason() }

func (t *target) reason() string {
	who, whose := "you", "your"
	if client.Agent() {
		who, whose = "the person", "the person's"
	}
	what, then, only := "", "", "Only they can change that"
	switch t.kind {
	case changed:
		what = fmt.Sprintf("%s changed trun's block in %s, so it is not touched", who, t.at())
		then = "`trun setup --instructions`, in a terminal, puts trun's text back"
	case broken:
		what = fmt.Sprintf("in %s one of trun's two marks is missing or repeated, so it is not touched", t.at())
		then, only = "Delete what is left of the block and run `trun setup --instructions`", "Only the person can fix it: tell them"
	case own:
		what = fmt.Sprintf("%s already has %s own instructions about trun, so it is not touched", t.at(), whose)
		then, only = "To use trun's, delete yours and run `trun setup --instructions`", "Follow those, and do not delete them"
	default:
		did := "said no to them in"
		if t.answered == placed {
			did = "deleted them from"
		}
		what, then = fmt.Sprintf("%s %s %s", who, did, short(t.path)), "`trun setup --instructions`, in a terminal, adds them"
	}
	if client.Agent() {
		then = only
	}
	return what + ". " + then
}

// refusedHook says that there is no notice in a Claude Code folder because the person said no.
func refusedHook(folder string) string {
	if client.Agent() {
		return "the person said no to it in " + short(folder) + ". Only they can change that"
	}
	return "you said no to it in " + short(folder) + ". `trun setup --instructions`, in a terminal, adds it"
}

// unread warns that Codex has another file that wins over this one.
func (t *target) unread() string {
	if t.agent != codex {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(filepath.Dir(t.path), "AGENTS.override.md"))
	if err != nil || strings.TrimSpace(string(b)) == "" {
		return ""
	}
	return fmt.Sprintf("Codex does not read %s, because there is an AGENTS.override.md next to it", short(t.path))
}

func (t *target) warn() {
	if s := t.unread(); s != "" {
		say("!", "%s: %s", t.name(), s)
	}
}

// add puts the block in a file, as it is at that moment: somebody may have written in it while the
// question was on the screen (R-9). With anyway, a person asks for it, whatever they had decided.
func (t *target) add(anyway bool) (code int) {
	t.look()
	switch {
	case t.kind == current || t.kind == earlier:
		return t.renew()
	case t.kind == broken || t.kind == own || !anyway && !t.missing():
		say("!", "%s", t.why())
		return commands.ExitUsage
	}
	where := "added to"
	switch t.kind {
	case copied:
		where = "they take the place of the text you copied in"
	case changed:
		where = "trun's text is back in"
	}
	remark, err := t.put()
	if err != nil {
		say("✖", "%s: %s cannot be changed: %v", t.name(), short(t.path), err)
		return 1
	}
	say("✔", "%s: %s %s%s", t.name(), where, short(t.path), remark)
	t.warn()
	return 0
}

// putAll is --instructions: it neither asks nor waits (R-7). What the person had decided, only a
// person changes. One that could not be written counts more than one that was not touched (R-12).
func putAll(exe string, ts []*target, person, hooks bool) (code int) {
	if len(ts) == 0 {
		say("·", "%s: nobody uses Claude Code or Codex on this machine yet. Run `trun setup` when somebody does", title)
	}
	for _, t := range ts {
		if n := t.add(person); n == 1 || code == 0 {
			code = n
		}
	}
	for _, d := range claudeUsed(os.Environ()) {
		if person && hooks && saidNoTo(d) && hookInPlace(d) == "" && !addHook(d, exe) {
			code = 1
		}
	}
	return code
}

// The notice of a Claude Code folder is remembered by its settings.json.
func hookKey(folder string) string { return resolved(filepath.Join(folder, settings)) }

func saidNoTo(folder string) bool { return remembered()[hookKey(folder)] == saidNo }

func addHook(folder, exe string) bool {
	d, err := PutHook(filepath.Join(folder, settings), exe+" hook", false)
	if err != nil {
		say("✖", "Claude Code hook: %v", err)
		return false
	}
	if saidNoTo(folder) { // if it cannot be noted down it does not matter: the notice is there
		_ = remember(map[string]string{hookKey(folder): placed})
	}
	say("✔", "Claude Code hook: %s", d)
	return true
}

// unasked is what is said when there is nobody to ask (R-6).
func (o offer) unasked() {
	var where []string
	for _, t := range o.files {
		where = append(where, short(t.path))
	}
	first := ""
	if client.Agent() {
		first = "Ask the person first: "
	}
	if len(where) > 0 {
		say("!", "%s: not added to %s. %s`trun setup --instructions` adds them", title, strings.Join(where, " and "), first)
	}
	if len(o.hooks) > 0 {
		say("!", "Claude Code hook: nothing stops yet the heavy commands launched without trun. %s`trun setup` adds it", first)
	}
}

func (o offer) show() {
	fmt.Print("\nTell your agents to use trun?\n\n")
	type row struct{ agent, path, how string }
	var rs []row
	for _, t := range o.files {
		how := "at the end, between two marks of trun's"
		switch {
		case t.kind == copied:
			how = "in the place of the text you copied"
		case t.text == "":
			how = "new file"
		}
		rs = append(rs, row{t.agent, short(t.path), how})
	}
	for _, d := range o.hooks {
		rs = append(rs, row{claudeCode, short(filepath.Join(d, settings)), "a hook that stops the heavy commands launched without trun"})
	}
	wide := 0
	for _, r := range rs {
		wide = max(wide, len([]rune(r.path)))
	}
	for _, r := range rs {
		fmt.Printf("  %-12s  %-*s  %s\n", r.agent, wide, r.path, r.how)
	}
	fmt.Print("\nA copy of each file that already has something is kept next to it.\n")
	if len(o.files) > 0 {
		fmt.Print("\nThey will read this in every project:\n\n")
		for l := range strings.Lines(Instructions) {
			fmt.Print(strings.TrimRight("  "+l, " \n") + "\n")
		}
	}
	fmt.Println()
}

type answer int

const (
	nothing answer = iota
	yes
	no
)

const longest = 5 * time.Minute

// patience is how long an answer is waited for; the tests cannot wait that long.
func patience() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("TRUN_TEST_PATIENCE")); err == nil {
		return d
	}
	return longest
}

// ask reads a single key. Ctrl-C and Esc are one more answer, and do not cut off whoever launched the
// installation; what was typed before the question came out does not count (R-1, R-5).
func ask(keys *os.File, max time.Duration) (r answer) {
	const (
		prompt  = "Add it? [Y/n] "
		inARow  = 50 * time.Millisecond  // what a terminal sends at once
		theRest = 400 * time.Millisecond // whoever writes the whole word: the shell must not get the rest
	)
	restore, err := process.Keys(keys, nil)
	if err != nil {
		return nothing
	}
	defer func() {
		restore()
		fmt.Println(map[answer]string{yes: "yes", no: "no"}[r])
	}()
	typed := make(chan byte)
	go func() {
		defer close(typed)
		b := make([]byte, 1)
		for {
			if n, err := keys.Read(b); err != nil || n == 0 {
				return
			}
			typed <- b[0]
		}
	}()
	// quiet discards what comes until nothing else does.
	quiet := func(max time.Duration) (some bool) {
		for {
			select {
			case _, ok := <-typed:
				if !ok {
					return some
				}
				some = true
			case <-time.After(max):
				return some
			}
		}
	}
	quiet(inARow)
	fmt.Print(prompt)
	late := time.After(max)
	for {
		select {
		case <-late:
			return nothing
		case b, ok := <-typed:
			switch {
			case !ok, b == 3, b == 4: // the terminal was closed, Ctrl-C, Ctrl-D
				return nothing
			case b == '\r', b == '\n':
				return yes
			case b == 'y', b == 'Y':
				quiet(theRest)
				return yes
			case b == 'n', b == 'N':
				quiet(theRest)
				return no
			case b == 27 && !quiet(inARow): // Esc, and not an arrow
				return nothing
			}
		}
	}
}
