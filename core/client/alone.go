package client

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"trun/core/config"
	"trun/core/daemon"
	"trun/core/history"
	"trun/core/outcome"
	"trun/core/plan"
	"trun/core/profile"
	"trun/core/shell"
	"trun/core/text"
)

// Two jobs of a project that run at once may get in each other's way without anybody having said
// so. This file decides when what came out has to be repeated alone, and what is learnt from it
// (0006, R-7 to R-12).

// around is what a run had around it.
type around struct {
	with   []daemon.Met // of its project, without the ones that only check types; for one of those, only what may have changed its folder
	others bool         // of other projects
	signs  []string     // of a clash, in its output
	muted  []string     // the ones that do not count for this command
}

func (a *around) sign() string {
	if a == nil {
		return ""
	}
	for _, s := range a.signs {
		if !slices.Contains(a.muted, s) {
			return s
		}
	}
	return ""
}

func (a *around) unproven() bool {
	return a != nil && slices.ContainsFunc(a.with, func(m daemon.Met) bool { return !m.Proven })
}

// inFolder says whether something trun does not know ran in the same folder (0016, R-5).
func (a *around) inFolder() bool {
	return a != nil && slices.ContainsFunc(a.with, func(m daemon.Met) bool { return m.Here })
}

// names are the ones it overlapped with.
func (a *around) names() string {
	var r []string
	for _, m := range a.with {
		r = append(r, m.Name)
	}
	if len(r) > 1 {
		return strings.Join(r[:len(r)-1], ", ") + " and " + r[len(r)-1]
	}
	return strings.Join(r, "")
}

// mayRepeatAlone says whether this job, as it is, can be run twice where it is (R-11).
func (e *execution) mayRepeatAlone() bool {
	return e.repeatable() && !e.o.Alone
}

func (e *execution) repeatable() bool { return e.usage.Repeatable || e.class.Repeat }

// holdsHere: until it is known which run counts, an agent does not see two outputs (R-12). With
// one job at a time per project there is nothing to overlap with.
func (e *execution) holdsHere() bool {
	return e.mayRepeatAlone() && !e.stdin.data && (e.agent || !e.terminal.Output) && (e.ped.Mode != "repo" || e.ped.Max > 1)
}

// stdin is what is known of the standard input before running.
type stdin struct {
	data, quiet bool
	written     func() bool // whether something has been put into the pipe since; nil if it is not known
}

func lookStdin() stdin {
	var w func() bool
	if st, err := os.Stdin.Stat(); err == nil && st.Mode()&os.ModeNamedPipe != 0 {
		w = watchPipe(os.Stdin) // before looking, so that nothing gets in between
	}
	d, q := inputWithin(0)
	return stdin{d, q, w}
}

// received says whether something has come through the standard input: the second run would no
// longer have it.
func (s stdin) received() bool {
	if s.data || !s.quiet {
		return s.data
	}
	if s.written != nil {
		return s.written()
	}
	d, q := inputWithin(0)
	return d || !q // a socket that was open and is not any more: it may have brought something
}

// unknown: an open socket, which is what Node gives as a pipe, does not say whether it has brought
// anything. The command is repeated with nothing to read, instead of waiting for what it already read.
func (s stdin) unknown() bool { return s.quiet && s.written == nil }

// Around is what the trund of this machine knows of what a job ran next to: one of its own, or that
// of the machine with that key.
func Around(key string, id int) json.RawMessage {
	r, err := Ask(daemon.Msg{T: "overlap", ID: id, Key: key})
	if err != nil || r.Overlap == nil {
		return nil
	}
	b, _ := json.Marshal(r.Overlap)
	return b
}

// look finds out what a run that got to the end had around it.
func (e *execution) look(p *round) {
	if p.state != "ok" && p.state != "failed" || p.met != nil || e.usage.Types && p.away { // there, its copy is only for it
		return
	}
	var signs []string
	if f, err := os.Open(logPath(p.admission.ID)); err == nil {
		signs = outcome.Signs(f)
		f.Close()
	}
	busy := slices.Contains(signs, outcome.PortInUse)
	if p.help == nil && !e.usage.Types { // one that another machine helped with did not run whole
		_, _ = Ask(daemon.Msg{T: "mark", Learned: &daemon.Learned{Peer: p.admission.Key, Project: e.ped.Project, Fingerprint: e.ped.Fingerprint, Runner: e.class.Runner,
			Ran: &daemon.Ran{ID: p.admission.ID, OK: p.state == "ok", Busy: busy}}})
	}
	o := p.ended.Around // the other machine says it with the result
	if !p.away {
		o = Around("", p.admission.ID)
	}
	var ran daemon.Overlap
	if len(o) == 0 || json.Unmarshal(o, &ran) != nil {
		return
	}
	p.met = &around{others: ran.Others, muted: ran.Muted}
	for _, m := range ran.With {
		if !m.Types && (m.Here || !e.usage.Types) {
			p.met.with = append(p.met.with, m)
		}
	}
	if len(p.met.with) > 0 || e.crowded != nil {
		p.met.signs = signs
	} else if busy && ran.Others && !slices.Contains(ran.Muted, outcome.PortInUse) { // a port is of the machine, whatever the project (0016, R-8)
		e.remark("Its output speaks of %s, and jobs of other projects were running: it may have used the server of one of them.%s %s: %s.",
			outcome.PortInUse, e.waitsForPort(), e.toCheck(p), e.again())
	}
}

// suspicion says why what came out may be because of the others (R-7); empty if it is not.
func (e *execution) suspicion(p *round) string {
	if p.met == nil || len(p.met.with) == 0 {
		return ""
	}
	why := ""
	if s := p.met.sign(); s != "" && !e.usage.Types {
		why = "its output speaks of " + s
	} else if p.state == "failed" && p.met.inFolder() && e.mayRepeatAlone() { // with something trun does not know, even if the two are proven (0016, R-5)
		why = "it failed, perhaps for reading a file half written in its folder"
	} else if e.usage.Types {
		return ""
	} else if p.state == "failed" && p.met.unproven() {
		why = "it failed, and it is not known whether they can run at once"
	}
	// What fails the same on the machine it came from and here is its own fault, unless in both
	// places it had around it something it is not known to get on with (R-10).
	if v := e.earlier; why != "" && v != nil && v.state == "failed" && p.state == "failed" && p.met.sign() == "" {
		if better, known, _ := e.betterHere(v, p); known && !better && !(v.met.unproven() && p.met.unproven()) {
			return ""
		}
	}
	return why
}

// repeatAlone prepares the second run of what came out with others around, on the same machine. It is
// false if it cannot be repeated: then it is only said.
func (e *execution) repeatAlone(p *round, why string) bool {
	m := p.admission
	if !e.mayRepeatAlone() || e.stdin.received() || e.typed.Load() || p.output.spilled() {
		e.remark("It overlapped with %s, and %s. %s: %s.", p.met.names(), why, e.toCheck(p), e.again("--alone"))
		e.alone = history.Unchecked
		return false
	}
	e.crowded, e.ped.Alone, e.ped.Again, e.ped.Same, e.aloneUntil = p, !e.usage.Types, true, m.Cores, time.Now().Add(plan.AloneWait)
	if e.usage.Types { // it only reads its folder: the rest of its project goes on
		u := *e.use
		u.Writes, e.ped.Use = true, &u
	}
	if p.away {
		e.hostBefore, e.ped.Host = e.ped.Host, m.Key
	} else if e.hereBefore = e.ped.Here; e.ped.Here == "" {
		e.ped.Here = "it is repeated alone where it overlapped"
	}
	e.s.phase("notice", fields{"id": m.ID, "machine": m.Machine, "detail": why, "with": p.met.names(), "repeats": true, "alone": true},
		"⟲ #%d it overlapped with %s, and %s: it is repeated alone, and that is what counts", m.ID, p.met.names(), why)
	return true
}

// toCheck goes before a command that runs it again: a script does again whatever it does.
func (e *execution) toCheck(p *round) string {
	switch {
	case e.repeatable():
		return "To check it"
	case p.state == "failed":
		return "Read the failure first. If it can run twice, to check it"
	}
	return "If it can run twice, to check it"
}

// again is the command that runs it once more, where it has to be.
func (e *execution) again(options ...string) string {
	options = append([]string{"trun"}, options...)
	if e.o.Host != "" {
		options = append(options, "--host", e.o.Host)
	}
	if e.o.Local {
		if options = append(options, "--local"); e.o.Reason != "" {
			options = append(options, "--reason", e.o.Reason)
		}
	}
	return e.censor.Redact(shell.Join(options) + " " + e.original)
}

// waitsForPort is what comes of two that opened the same one (0016, R-8), unless the project says what
// it shares (R-7).
func (e *execution) waitsForPort() string {
	if e.usage.From == profile.Declared {
		return ""
	}
	return " If both open that port, the next time they wait for each other, unless the other one declares `[uses]`."
}

// notAlone gives back the request to how it was before repeating.
func (e *execution) notAlone() (v *round) {
	if v = e.crowded; v == nil {
		return nil
	}
	e.crowded, e.ped.Alone, e.ped.Again, e.ped.Use = nil, e.o.Alone, false, e.use
	if v.away {
		e.ped.Host = e.hostBefore
	} else {
		e.ped.Here = e.hereBefore
	}
	return v
}

// noGap: it could not be repeated alone, and the last result counts (R-8).
func (e *execution) noGap(c *Connection, why string) int {
	p := e.notAlone()
	e.logBack(p.admission.ID)
	if p.away && !e.putInto(p, true) { // it cannot be run again, and without its files it is no good
		p.code, p.state = max(1, p.code), "failed"
	}
	p.output.show()
	if v := e.earlier; v != nil {
		v.collected.Discard()
		e.compare(v, p, p.sameCode)
	}
	if !p.away {
		e.whyHere(p.admission)
	}
	e.alone = history.Unchecked
	e.remark("Unchecked: it overlapped with %s, and it could not be repeated alone: %s. To check it: %s.", p.met.names(), why, e.again("--alone"))
	return e.finish(c, p)
}

// cancelledAlone: the first run is the only whole one, and it is what is shown.
func (e *execution) cancelledAlone(v, p *round) {
	e.logBack(v.admission.ID)
	if v.output != nil {
		v.output.show()
		p.output = nil
	}
}

// settle learns from having repeated alone, q, what had come out with others around, v (R-9). q always
// counts.
func (e *execution) settle(v, q *round, equal bool) {
	_ = os.Remove(aside(v.admission.ID))
	who, digest := v.met.names(), fmt.Sprintf("together %s and alone %s", v.went(), q.went())
	x := &daemon.Together{ID: v.admission.ID, Before: true}
	better, known, _ := e.betterHere(v, q)
	var gone []string
	if q.met != nil {
		for _, s := range v.met.signs {
			switch {
			case slices.Contains(v.met.muted, s):
			case !slices.Contains(q.met.signs, s):
				gone = append(gone, s)
			case !q.met.others:
				x.Mute = append(x.Mute, s)
			}
		}
	}
	switch {
	case q.state == "cancelled":
		e.remark("It was being repeated alone because it overlapped with %s.", who)
		return
	case q.state == "timeout" || q.met == nil:
		e.remark("Repeated alone because it overlapped with %s: %s.", who, digest)
		return
	case !equal:
		e.alone = history.CodeChanged
		e.remark("Repeated alone because it overlapped with %s: %s. The code changed between the two, so it says nothing about them.", who, digest)
		return
	case better && len(gone) == 0 && e.tooMany(v, q): // it may be because of the cores (0011, R-8)
		e.alone = history.SameAlone
		e.remark("Repeated alone because it overlapped with %s: %s %s, and %s %s. %s", who, v.with(), v.went(), q.with(), q.went(), e.atMost(v, q, ""))
		return
	case len(gone) > 0:
		x.How, x.Sign, e.alone = daemon.Clashed, gone[0], history.Clash
		e.remark("Repeated alone: it clashed with %s (%s): %s.%s", who, gone[0], digest, e.apart(v, gone[0]))
	case better && v.met.inFolder():
		x.How, e.alone = daemon.Flaky, history.Flaky
		e.remark("Repeated alone because it overlapped with %s: %s. It may have read a file half written.", who, digest)
	case better:
		x.How, e.alone = daemon.Flaky, history.Flaky
		e.remark("Repeated alone because it overlapped with %s: %s. Nothing says that it was because of them: it may be a flaky test.", who, digest)
	case known:
		x.How, e.alone = daemon.Same, history.SameAlone
		e.remark("Repeated alone because it overlapped with %s: it comes out the same.", who)
	default:
		e.alone = history.SameAlone
		e.remark("Repeated alone because it overlapped with %s: %s, and it is not known whether it is for the same reason.", who, digest)
	}
	if !e.usage.Types { // a check says nothing of who can run with whom
		e.note(daemon.Learned{Peer: v.admission.Key, Together: x})
	}
}

// apart says what comes of a clash: it keeps the two apart, but not with something trun does not know,
// and a port is learnt (0016, R-4 and R-8). What the project declares rules over both.
func (e *execution) apart(p *round, sign string) string {
	o, says := daemon.Overlap{Unknown: e.usage.Unknown}, func(m daemon.Met) bool { return m.Says }
	declared := " What `[uses]` declares in .trun.toml lets them run at once: if they share something, say it there."
	switch {
	case e.usage.From == profile.Declared:
		return declared
	case slices.ContainsFunc(p.met.with, func(m daemon.Met) bool { return !m.Says && o.KeptApart(m) }):
		return " From now on they do not run at once on " + p.admission.Machine + "."
	case slices.ContainsFunc(p.met.with, says):
		return declared
	case sign == outcome.PortInUse:
		return e.waitsForPort()
	}
	return " trun does not keep them apart: if they share something, say it in `[uses]` of .trun.toml (`trun help agents`)."
}

// wentWell counts in favour of the ones it overlapped with.
func (e *execution) wentWell(p *round) {
	if p.state == "ok" && p.help == nil && !e.usage.Types && p.met != nil && len(p.met.with) > 0 {
		e.note(daemon.Learned{Peer: p.admission.Key, Together: &daemon.Together{ID: p.admission.ID, How: daemon.WentWell}})
	}
}

// changedSince are the files of the project that have changed since a run began.
func (e *execution) changedSince(p *round) ([]string, error) {
	return e.origin.ChangedSince(context.Background(), p.began, slices.Concat(e.reports, e.outputs, profile.Reports(e.argv, e.cwd, e.root)))
}

// sameCode says whether the project was the same in two runs here. before are the files that had
// changed when the second one began: the ones that it writes again are not somebody's changes.
func (e *execution) sameCode(before []string, second *round) bool {
	if len(before) == 0 {
		return true
	}
	written, err := e.changedSince(second)
	return err == nil && !slices.ContainsFunc(before, func(f string) bool { return !slices.Contains(written, f) })
}

// aside is where the output of the first run waits while it is repeated alone: if it cannot be, it
// is the one that counts, and `trun logs` has to show it (R-12).
func aside(id int) string { return config.Path("logs", fmt.Sprintf("%d.first.log", id)) }

func logPath(id int) string { return config.Path("logs", fmt.Sprintf("%d.log", id)) }

func (e *execution) logBack(id int) {
	if _, err := os.Stat(aside(id)); err == nil {
		_ = os.Rename(aside(id), logPath(id))
	}
}

// didNotRun says whether the other machine did not get to give a result.
func (p *round) didNotRun() bool {
	return p.state != "cancelled" && p.state != "timeout" && (p.data || p.err != nil || p.ended.Stage != "")
}

// went says how a run went, in a few words.
func (p *round) went() string {
	switch {
	case p.state == "timeout":
		return "it runs out of time"
	case p.res != nil && p.res.Failed > 0:
		return "it fails " + text.Plural(p.res.Failed, "test", "tests")
	case p.code != 0:
		return fmt.Sprintf("it exits %d", p.code)
	case p.res != nil && p.res.Skipped > 0:
		return fmt.Sprintf("it passes, with %s", text.Plural(p.res.Skipped, "skipped test", "skipped tests"))
	}
	return "it passes"
}
