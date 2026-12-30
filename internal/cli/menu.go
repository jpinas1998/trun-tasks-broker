package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/term"

	"trun/internal/client"
	"trun/internal/commands"
	"trun/internal/daemon"
	"trun/internal/group"
	"trun/internal/link"
	"trun/internal/plan"
	"trun/internal/process"
	"trun/internal/text"
)

// Colours of the design, in the terminal's 256. No colour if asked for (NO_COLOR).
const (
	dim   = "38;5;245"
	offC  = "38;5;240"
	bold  = "1"
	red   = "38;5;203"
	green = "38;5;78"
	amber = "38;5;214"
)

func color(c, s string) string {
	if os.Getenv("NO_COLOR") != "" || !process.IsTTY(os.Stdout) {
		return s
	}
	return "\x1b[" + c + "m" + s + "\x1b[0m"
}

// keyCode the console understands.
type keyCode int

const (
	relaunched keyCode = iota
	upKey
	downKey
	leftKey
	rightKey
	space
	intro
	leave
)

// keyboard reads single keys. It is closed when the terminal is put back as it was.
type keyboard struct {
	fd     int
	before *term.State
	ch     chan byte
}

func openKeyboard() (*keyboard, error) {
	t := &keyboard{fd: int(os.Stdin.Fd()), ch: reader()}
	var err error
	t.before, err = term.MakeRaw(t.fd)
	fmt.Print("\x1b[?25l")
	return t, err
}

func (t *keyboard) shut() {
	fmt.Print("\x1b[?25h")
	_ = term.Restore(t.fd, t.before)
}

var input chan byte

// reader: a single one for the whole process, or the one left halfway would eat the next key.
func reader() chan byte {
	if input == nil {
		input = make(chan byte, 64)
		go func() {
			b := make([]byte, 64)
			for {
				n, err := os.Stdin.Read(b)
				for _, c := range b[:n] {
					input <- c
				}
				if err != nil {
					close(input)
					return
				}
			}
		}()
	}
	return input
}

// read waits for a key, at most max (0 = no limit; then it returns another).
func (t *keyboard) read(max time.Duration) (k keyCode, letter byte) {
	var deadline <-chan time.Time
	if max > 0 {
		deadline = time.After(max)
	}
	var c byte
	var ok bool
	select {
	case c, ok = <-t.ch:
	case <-deadline:
		return relaunched, 0
	}
	if !ok {
		return leave, 0
	}
	switch c {
	case 3, 4, 'q':
		return leave, c
	case '\r', '\n':
		return intro, 0
	case ' ':
		return space, 0
	case 'k':
		return upKey, c
	case 'j':
		return downKey, c
	case 27:
		var s []byte
		for len(s) < 2 {
			select {
			case x := <-t.ch:
				s = append(s, x)
			case <-time.After(50 * time.Millisecond):
				return leave, 0 // a lone Esc
			}
		}
		switch s[1] {
		case 'A':
			return upKey, 0
		case 'B':
			return downKey, 0
		case 'C':
			return rightKey, 0
		case 'D':
			return leftKey, 0
		}
		return relaunched, 0
	}
	return relaunched, c
}

// canvas repaints a block of lines in the same place.
type canvas struct{ n int }

func (l *canvas) paint(s string) {
	s = strings.TrimSuffix(s, "\n")
	if l.n > 0 {
		fmt.Printf("\x1b[%dA", l.n)
	}
	w := width()
	ls := strings.Split(s, "\n")
	for _, x := range ls {
		fmt.Print("\r\x1b[K" + cutVisible(x, w-1) + "\r\n")
	}
	fmt.Print("\x1b[J")
	l.n = len(ls)
}

func (l *canvas) erase() {
	if l.n > 0 {
		fmt.Printf("\x1b[%dA\r\x1b[J", l.n)
	}
	l.n = 0
}

// cutVisible trims without counting the colours: a line that wraps would spoil the repainting.
func cutVisible(s string, max int) string {
	var b strings.Builder
	n, inside := 0, false
	for _, r := range s {
		switch {
		case inside:
			inside = r != 'm'
		case r == 27:
			inside = true
		case n >= max:
			continue
		default:
			n++
		}
		b.WriteRune(r)
	}
	return b.String()
}

// shortMenu is plain `trun` (0002, R-25).
func shortMenu() int {
	if !client.Person() {
		fmt.Print(commands.General())
		return commands.ExitUsage
	}
	answerNotices()
	sel := 0
	for {
		options := []string{"Watch live", "Link machines", "Change the order", "Pause", "Open the panel", "Leave"}
		t, err := openKeyboard()
		if err != nil {
			return failure(err)
		}
		var l canvas
		chosen := -1
		for chosen < 0 {
			e, err := snapshot()
			if err != nil {
				l.erase()
				t.shut()
				return failure(err)
			}
			if options[3] = "Pause"; e.Paused {
				options[3] = "Resume"
			}
			var b strings.Builder
			b.WriteString("\n" + peersDigest(e) + "\n")
			for i, o := range options {
				if i == sel {
					b.WriteString(color(bold, "› "+o) + "\n")
				} else {
					b.WriteString(color(dim, "  "+o) + "\n")
				}
			}
			l.paint(b.String())
			switch k, _ := t.read(time.Second); k {
			case upKey:
				sel = (sel + len(options) - 1) % len(options)
			case downKey:
				sel = (sel + 1) % len(options)
			case intro, rightKey:
				chosen = sel
			case leave:
				chosen = 5
			}
		}
		if chosen != 3 {
			l.erase()
		}
		t.shut()
		switch chosen {
		case 0:
			top(menuCall("top"))
		case 1:
			if n := linkPeers(menuCall("link")); n == commands.ExitUsage {
				return n
			}
			keyPause()
		case 2:
			sortBy()
		case 3:
			e, err := snapshot()
			if err == nil {
				t := "pause"
				if e.Paused {
					t = "resume"
				}
				_, err = client.Ask(daemon.Msg{T: t})
			}
			if err != nil {
				return failure(err)
			}
			l.erase()
		case 4:
			return openPanel(menuCall("panel"))
		default:
			return 0
		}
	}
}

func menuCall(name string) commands.Call { return commands.Call{Command: commands.Find(name)} }

func keyPause() {
	fmt.Print(color(dim, "\nPress Enter to go back"))
	t, err := openKeyboard()
	if err != nil {
		return
	}
	defer t.shut()
	for {
		if k, _ := t.read(0); k == intro || k == leave || k == space {
			fmt.Print("\r\n")
			return
		}
	}
}

// peersDigest paints one square per core, like the panel: one that is only partly taken is full.
func peersDigest(e *daemon.State) string {
	var b strings.Builder
	n, free, width := len(e.Running), plan.Tenths(0), 0
	for _, m := range e.Machines {
		if m.State == daemon.OnlineState {
			free += max(0, plan.Cores(m.Budget)-m.Taken)
		}
		width = max(width, len([]rune(m.Name)))
	}
	what := "Nothing running. "
	if n > 0 {
		what = text.Plural(n, "job", "jobs") + " running. "
	}
	cores := " free cores."
	if free == plan.Cores(1) {
		cores = " free core."
	}
	b.WriteString(color(bold, what) + color(dim, free.String()+cores) + "\n")
	if e.Paused {
		b.WriteString(color(amber, "The queue is paused: nothing new starts.") + "\n")
	}
	if e.Config != "" {
		b.WriteString(color(amber, "config.toml has an error and the previous settings still apply: "+e.Config) + "\n")
	}
	b.WriteString("\n")
	for i, m := range e.Machines {
		name := fmt.Sprintf("%-*s  ", width, m.Name)
		if m.State == daemon.Down || m.State == daemon.OtherVersion {
			b.WriteString(color(offC, fmt.Sprintf("%-3d%s%s", i+1, name, stateText(m))) + "\n")
			continue
		}
		used := min(m.Taken.Up(), m.Budget)
		b.WriteString(color(dim, fmt.Sprintf("%-3d", i+1)) + name + strings.Repeat("■ ", used) +
			color(offC, strings.Repeat("□ ", max(0, m.Budget-used))))
		if t := stateText(m); t != "" {
			b.WriteString(color(dim, t))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// stateText is what needs to be known about a machine, if anything.
func stateText(m daemon.MachineState) string {
	switch m.State {
	case daemon.Down:
		if m.Since == 0 {
			return "offline"
		}
		t := time.UnixMilli(m.Since)
		if t.YearDay() != time.Now().YearDay() || time.Since(t) > 24*time.Hour {
			return "offline since " + t.Format("Jan 2 at 15:04")
		}
		return "offline since " + t.Format("15:04")
	case daemon.OtherVersion:
		return "has another version of trun: a person has to run `trun link` again to update the older one"
	case daemon.HeldBack:
		return "CPU busy: waiting"
	case daemon.SwitchedOff:
		return "takes no jobs"
	}
	return ""
}

// sortBy moves the machines around with the arrows.
func sortBy() {
	e, err := snapshot()
	if err != nil {
		failure(err)
		return
	}
	ms := e.Machines
	if len(ms) < 2 {
		fmt.Println("This is the only machine. Link another one and choose the order here.")
		return
	}
	t, err := openKeyboard()
	if err != nil {
		return
	}
	defer t.shut()
	modes := []string{group.InOrder, group.ToFreest}
	mode := 0
	if e.Mode == group.ToFreest {
		mode = 1
	}
	var l canvas
	sel, caught := 0, false
	for {
		var b strings.Builder
		b.WriteString("\n" + color(bold, "Which machine is used first?") + "\n")
		for i, m := range ms {
			mark := "  "
			switch {
			case i == sel && caught:
				mark = "↕ "
			case i == sel:
				mark = "› "
			}
			x := fmt.Sprintf("%s%d  %s", mark, i+1, m.Name)
			if i == sel {
				x = color(bold, x)
			}
			b.WriteString(x + "\n")
		}
		b.WriteString("\n" + map[int]string{0: "In this order: the first one with room.", 1: "To the most idle one; the order only breaks ties."}[mode] + "\n")
		b.WriteString(color(dim, "Space picks up or drops a machine, m changes the mode, Enter saves, Esc leaves it as it was") + "\n")
		l.paint(b.String())
		k, letter := t.read(0)
		switch {
		case letter == 'm':
			mode = 1 - mode
		case k == space:
			caught = !caught
		case k == upKey && sel > 0, k == downKey && sel < len(ms)-1:
			d := 1
			if k == upKey {
				d = -1
			}
			if caught {
				ms[sel], ms[sel+d] = ms[sel+d], ms[sel]
			}
			sel += d
		case k == leave:
			l.erase()
			return
		case k == intro:
			var ks []string
			for _, m := range ms {
				ks = append(ks, m.Key)
			}
			l.erase()
			if err := client.Action("order", map[string]any{"peers": ks, "mode": modes[mode]}, nil); err != nil {
				failure(err)
			}
			return
		}
	}
}

// answerNotices shows what is waiting for a person and lets them answer it (R-10, R-26).
func answerNotices() {
	e, err := snapshot()
	if err != nil {
		return
	}
	for _, a := range e.Notices {
		fmt.Println(client.NoticeText(a))
		shut := func() error { return client.Action("close_notice", map[string]any{"id": a.ID}, nil) }
		var err error
		switch a.Kind {
		case link.NoticeRequest:
			fmt.Println(color(dim, permissions))
			yes, ok := query("Do you accept it?", "y", "n")
			if !ok {
				return
			}
			err = client.Action("answer", map[string]any{"id": a.ID, "yes": yes == "y"}, nil)
			if err == nil && yes == "y" {
				fmt.Println(color(green, "✓ ") + "Accepted. It will be linked in a moment.")
			}
		case link.NoticeLinked:
			r, ok := query("Enter if it was you. If not, type \"no\" and it is undone.", "", "no")
			if !ok {
				return
			}
			if r == "no" {
				if err = client.Action("undo", map[string]any{"id": a.Union}, nil); err == nil {
					fmt.Println("Undone. Nobody will be able to link with this machine until you do it from it.")
				}
			} else {
				err = shut()
			}
		default:
			if _, ok := query("Enter to continue.", ""); !ok {
				return
			}
			err = shut()
		}
		if err != nil {
			failure(err)
		}
		fmt.Println()
	}
}

const permissions = "Linked machines can run jobs and copy code from each other."

// query repeats until it has one of the answers. ok is false if it is cancelled.
func query(what string, validOnes ...string) (string, bool) {
	for {
		fmt.Print(what)
		if len(validOnes) > 1 && validOnes[0] != "" {
			fmt.Print(" [" + strings.Join(validOnes, "/") + "]")
		}
		fmt.Print(" ")
		r, err := line()
		if err != nil {
			fmt.Println()
			return "", false
		}
		r = strings.ToLower(strings.TrimSpace(r))
		if r == "yes" {
			r = "y"
		}
		for _, v := range validOnes {
			if r == v {
				return r, true
			}
		}
	}
}

// line reads a line from the same reader as the keys.
func line() (string, error) {
	var b []byte
	for c := range reader() {
		if c == '\n' {
			return string(b), nil
		}
		b = append(b, c)
	}
	return "", errors.Join(io.EOF)
}
