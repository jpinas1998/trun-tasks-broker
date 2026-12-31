package client

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"trun/core/commands"
	"trun/core/daemon"
	"trun/core/history"
	"trun/core/outcome"
	"trun/core/plan"
	"trun/core/process"
	"trun/core/profile"
	"trun/core/remote"
	"trun/core/text"
)

// A job can go through more than one round: it is cut off, something was missing there or what
// came out on another machine has to be checked here. This file decides which result counts.

func (e *execution) enqueue() int {
	if code := e.greet(); code != 0 {
		return code
	}
	e.stdin = lookStdin()
	for {
		c, m, err := (*Connection)(nil), daemon.Msg{}, e.noTrund
		if err == nil {
			c, m, err = AskFor(e.petitionMsg("run"))
		}
		if err != nil {
			e.s.Notice(commands.DaemonUnavailable, err.Error())
			return e.noDaemon()
		}
		e.lost = false
		code, finished := e.rounds(c, m)
		e.lostAt = time.Now()
		c.Close()
		if finished {
			return code
		}
		// trund restarted while we were waiting, or with the job on another machine: a turn is
		// asked for again.
	}
}

// what says how the wait in the queue ended.
type what int

const (
	turn     what = iota // its turn has come, or it can no longer run
	lost                 // trund was lost
	finished             // cancelled or abandoned
	broken               // trund answers with an error
)

// rounds takes the job to its result. finished is false if trund was lost.
func (e *execution) rounds(c *Connection, m daemon.Msg) (code int, end bool) {
	ch := e.listen(c)
	first := m
	for {
		t0 := time.Now()
		m, q, code := e.await(c, ch, first)
		first = daemon.Msg{} // in the next round it would be taken for a new turn
		waits := time.Since(t0)
		e.waited += waits
		switch q {
		case lost:
			return 0, false
		case finished:
			return code, true
		case broken:
			e.s.Notice(commands.DaemonUnavailable, m.Error)
			return e.noDaemon(), true
		}
		e.stage("wait", daemon.Msg{}, waits, "")
		if m.T == "none" {
			return e.noRoom(c, m), true
		}
		e.notHere = m.NotHere != ""
		e.stage("given", m, 0, strings.TrimSuffix(m.Reason+"; "+m.Before, "; "))
		for _, b := range m.Broken {
			e.remark("%s. `trun recipe` says how to fix it.", b)
		}
		if m.Notice != "" {
			e.s.phase("notice", fields{"id": m.ID, "detail": m.Notice}, "⚠ %s", m.Notice)
		}
		if !m.Away {
			if code, end := e.here(c, &ch, m, waits); end {
				return code, true
			}
		} else {
			p := e.runAway(c, ch, m, waits)
			if e.crowded != nil && p.didNotRun() { // it was being repeated alone: what there was counts
				p.collected.Discard()
				return e.noGap(c, m.Machine+" could not run it again"), true
			}
			if e.afterAway(p) {
				return e.finish(c, p), true
			}
		}
		if e.lost || c.Send(daemon.Msg{T: "again", Request: &e.ped}) != nil {
			return 0, false
		}
	}
}

// await serves the queue until the job's turn comes, or it is not going to.
func (e *execution) await(c *Connection, ch <-chan response, m daemon.Msg) (daemon.Msg, what, int) {
	var limit <-chan time.Time
	if e.o.MaxWait >= 0 { // it only counts what it waits, not what it runs
		limit = time.After(max(0, e.o.MaxWait-e.waited))
	}
	var alone <-chan time.Time
	if e.crowded != nil {
		alone = time.After(time.Until(e.aloneUntil)) // trund may have restarted meanwhile
	}
	reason := m.Reason
	for {
		if m.ID != 0 {
			e.id = m.ID
			hush()
		}
		switch m.T {
		case "admit", "none":
			return m, turn, 0
		case "queued":
			reason = m.Reason
			if m.Position == 0 { // it only says that it has arrived
				break
			}
			runningJobs := "nothing running"
			if len(m.Running) > 0 {
				runningJobs = "running: " + strings.Join(m.Running, ", ")
			}
			e.s.phase("queue", fields{"id": m.ID, "position": m.Position, "reason": m.Reason, "running": m.Running, "cpu": int(m.CPU)},
				"⏳ #%d queued, position %d · %s · %s · CPU %.0f %%", m.ID, m.Position, m.Reason, runningJobs, m.CPU)
		case "cancel":
			return m, finished, e.giveUp(c, "cancelled", exitCancelled)
		case "error":
			return m, broken, 0
		}
		m = daemon.Msg{}
		select {
		case r := <-ch:
			if r.err != nil {
				return m, lost, 0
			}
			m = r.m
		case <-alone:
			return m, finished, e.noGap(c, "there was no gap in "+text.Duration(plan.AloneWait))
		case <-limit:
			if e.exhausted = true; e.crowded != nil {
				return m, finished, e.noGap(c, "there was no waiting time left")
			}
			if e.earlier != nil { // there is no time to check it: the one there counts (R-29)
				return m, finished, e.unchecked(c, "there was no waiting time left to repeat it here")
			}
			_ = c.Send(daemon.Msg{T: "done", State: "abandoned", Exit: commands.ExitRetry, Job: e.gone()})
			e.s.Error(commands.QueueTimeout, fmt.Sprintf("#%d is still queued after %s: %s", e.id, text.Duration(e.o.MaxWait), reason))
			return m, finished, commands.ExitRetry
		case s := <-e.signalsOf:
			return m, finished, e.giveUp(c, "cancelled", 128+int(s.(syscall.Signal)))
		}
	}
}

// giveUp ends a job that was waiting in the queue. If it was waiting to be checked, what came
// out on the other machine is shown (R-31).
func (e *execution) giveUp(c *Connection, state string, code int) int {
	_ = c.Send(daemon.Msg{T: "done", State: state, Exit: code, Job: e.gone()})
	if v := e.crowded; v != nil {
		v.collected.Discard()
		v.output.show()
		e.s.phase("notice", fields{"id": e.id, "checked": false}, "  what is above overlapped with %s and was never repeated alone", v.met.names())
	} else if e.earlier != nil {
		e.earlier.collected.Discard()
		e.earlier.output.show()
		e.s.phase("notice", fields{"id": e.id, "checked": false}, "  what is above comes from %s and was never checked here", e.earlier.admission.Machine)
	}
	e.s.phase("result", fields{"id": e.id, "state": state, "exit_code": code}, "■ #%d %s in the queue", e.id, text.State(state))
	return code
}

// ran adds up what an execution used, whether or not it ends up counting.
func (e *execution) ran(p *round) {
	e.latest = p
	e.spent.Add(p.used)
}

// measures is what the daemon does not know of the job. valid is what the execution that counts
// used.
func (e *execution) measures(valid process.Used) *history.Measures {
	m := &history.Measures{Exhausted: e.exhausted, CPUMS: e.spent.CPUMS, InvalidMS: e.spent.CPUMS - valid.CPUMS, RanMS: valid.RanMS, RAMMB: e.spent.RAMMB, RepeatedFor: e.repeatedFor, Alone: e.alone, Files: e.files}
	if e.o.Local {
		m.LocalReason = &e.ped.LocalReason
	}
	return m
}

// gone is what is known of a job that leaves the queue: if it had already run, that was how long
// it took, and not what it has waited since.
func (e *execution) gone() *history.Job {
	t := &history.Job{Measures: e.measures(process.Used{})}
	if p := e.latest; p != nil {
		t.StartedAt, t.End = p.began, p.end
	}
	return t
}

// because notes why the job ends up on another machine than the one it was given to. A fault of
// that machine weighs more than what came after it.
func (e *execution) because(why string) {
	if !history.Fault(e.repeatedFor) {
		e.repeatedFor = why
	}
}

// isHeld: while it is not known which one counts, an agent does not see two outputs (R-31).
func (e *execution) isHeld(firstRun *daemon.FirstRun) bool {
	return e.canRepeat() && (firstRun == nil || !firstRun.Past) && (e.agent || !e.terminal.Output)
}

// canRepeat says whether what happens on another machine can be checked here (R-25 and R-29).
func (e *execution) canRepeat() bool {
	return e.repeats && e.o.Host == "" && !e.ped.Forbid && !e.notHere
}

// afterAway looks at how it went on another machine. It is true if that is the result; if not,
// it leaves in e.ped how a turn has to be asked for again.
func (e *execution) afterAway(p *round) bool {
	m := p.admission
	e.stage("copy", m, time.Duration(p.ended.SyncMS)*time.Millisecond, "")
	if p.ended.DepsMS > 0 {
		e.stage("dependencies", m, time.Duration(p.ended.DepsMS)*time.Millisecond, "")
	}
	if p.err != nil || p.data || p.state == "cancelled" {
		p.collected.Discard()
	}
	var here remote.ErrHere
	switch {
	case p.state == "cancelled" || p.state == "timeout":
		if v := e.notAlone(); v != nil {
			v.collected.Discard()
			if p.state == "cancelled" {
				e.cancelledAlone(v, p)
			}
			e.settle(v, p, true)
		}
		if p.output.show(); p.collected.Error == nil {
			_ = p.collected.Put()
		}
		return true
	case p.data:
		e.because(history.NotKnown)
		e.ped.Here, e.stdin.data = "it receives data on standard input", true
		e.s.phase("notice", fields{"id": m.ID, "detail": e.ped.Here}, "↩ #%d %s: it runs here", m.ID, e.ped.Here)
		return false
	case errors.As(p.err, &here):
		return e.noCopy(p, here.Error(), true)
	case p.err != nil:
		return e.cutOff(p)
	}
	switch p.ended.Stage {
	case remote.StageCopy:
		return e.noCopy(p, p.ended.Detail, false)
	case remote.StageMissing, remote.StageDeps:
		e.missing(p)
		return false
	}
	if p.ended.DepsMS > 0 {
		e.note(daemon.Learned{Peer: m.Key, DidInstall: true})
	}
	p.res, p.fingerprint = e.parse(p.admission.ID)
	e.joint(p, p.sharing)
	e.stage("run", m, p.lasts(), fmt.Sprintf("exit %d", p.code))
	e.look(p)
	wasAlone := e.crowded != nil
	if v := e.notAlone(); v != nil {
		v.collected.Discard()
		e.settle(v, p, v.commit == p.commit)
	}
	doubt := e.doubt(p)
	holds := doubt == "" || !e.canRepeat() // if it is going to be repeated, nothing is put in the project
	if holds && !wasAlone {
		if why := e.suspicion(p); why == "" {
			e.wentWell(p)
		} else if e.repeatAlone(p, why) {
			return false
		}
	}
	if !e.putInto(p, holds) {
		return false
	}
	if holds {
		if doubt != "" {
			e.remark("First time on %s, unchecked: %s.", m.Machine, doubt)
		} else if p.state == "ok" && p.help == nil { // a shared one only says how its files are (0015, R-13)
			e.remembers()
			e.note(daemon.Learned{Peer: m.Key, Good: true, Skipped: trial(p).Skipped, Uses: e.programs()})
		}
		p.output.show()
		return true
	}
	e.earlier, e.ped.Recheck, e.repeatedFrom, e.ped.Same = p, true, m.Machine, m.Cores
	e.s.phase("notice", fields{"id": m.ID, "machine": m.Machine, "detail": doubt, "repeats": true}, "⟲ #%d %s: it is repeated here, and the result here counts", m.ID, doubt)
	return false
}

// putInto leaves in the project what has come back. It is false if it could not and it has to be
// repeated here: a build that ends well and leaves nothing is misleading.
func (e *execution) putInto(p *round, ya bool) bool {
	err := p.collected.Error
	if err == nil && ya {
		err = p.collected.Put()
	}
	if err == nil {
		return true
	}
	p.collected.Discard()
	e.s.Notice(commands.SyncFailed, "the files it leaves could not be written here: "+err.Error())
	if e.earlier == nil && e.canRepeat() {
		e.because(history.CopyFailed)
		e.ped.Here = "the files it left could not be written here, from " + p.admission.Machine
		return false
	}
	p.code, p.state = max(1, p.code), "failed"
	return true
}

func trial(p *round) daemon.FirstRun {
	if p.admission.FirstRun == nil {
		return daemon.FirstRun{}
	}
	return *p.admission.FirstRun
}

// doubt says why what came out on another machine is not enough; empty if it is (R-20, R-27 and
// R-30).
func (e *execution) doubt(p *round) string {
	if !e.repeats {
		return ""
	}
	firstRun, r, where := trial(p), p.res, p.admission.Machine
	switch {
	case p.state == "failed" && !firstRun.Past:
		return "it failed on " + where + ", where it had never passed"
	case p.state == "failed" && len(r.NotLoaded()) > 0: // a file that is missing there says nothing of the code (0007, R-17)
		return "on " + where + " it did not load " + files(r.NotLoaded())
	case p.state == "failed" && e.class.Name == profile.Test && notLoaded(e.class.Runner, r):
		return "on " + where + " no test loaded"
	case p.state != "ok":
		return ""
	case e.class.Name == profile.Test && r == nil:
		e.remark("It is not known how many tests ran on %s: trun does not understand the output of %s.", where, e.class.Runner)
	case r != nil && r.Zero():
		return "on " + where + " no test ran"
	case r != nil && r.Skipped > firstRun.Skipped:
		return fmt.Sprintf("on %s %s %s skipped", where, text.Plural(r.Skipped, "test", "tests"), map[bool]string{true: "was", false: "were"}[r.Skipped == 1])
	case e.known && (len(p.ended.StillMissing) > 0 || len(p.leftBehind(e, true)) > 0):
		return "on " + where + " it did not leave the expected files"
	}
	return ""
}

// cutOff: the other machine was lost halfway (R-24 and R-25).
func (e *execution) cutOff(p *round) bool {
	m := p.admission
	e.relaunchedFrom = m.Machine
	e.stage("cut", m, time.Since(p.began), "")
	runs := p.output // what was seen no longer counts
	switch {
	case !e.repeats && p.startMark:
		p.output.show()
		p.code, p.state = commands.ExitCut, "cut_off"
		e.s.Error(commands.LinkLost, fmt.Sprintf("the connection with %s was cut off halfway through #%d, and it is not known whether it finished: a script is not repeated on its own", m.Machine, m.ID))
		return true
	case e.cuttings > 0 && (e.o.Host != "" || e.ped.Forbid):
		p.output.show()
		p.code, p.state = commands.ExitCut, "cut_off"
		e.s.Error(commands.LinkLost, fmt.Sprintf("the connection has been cut off twice, the last time with %s", m.Machine))
		return true
	case e.cuttings > 0:
		e.ped.Here = "it has been cut off twice on other machines"
	case e.o.Host == "" && !e.lost:
		e.avoid(m.Key, "the connection was cut off")
	}
	e.cuttings++
	e.because(history.CutOff)
	what := "it is launched again"
	if runs == nil {
		what += "; what is above no longer counts"
	}
	e.s.phase("notice", fields{"id": m.ID, "machine": m.Machine, "detail": "the connection was cut off", "relaunches": true}, "⟲ #%d the connection with %s was cut off: %s", m.ID, m.Machine, what)
	return false
}

// noCopy: the project did not arrive. If the problem is here, sending it to another would make
// no difference.
func (e *execution) noCopy(p *round, detail string, here bool) bool {
	m := p.admission
	e.s.Notice(commands.SyncFailed, fmt.Sprintf("the project could not be copied to %s: %s", m.Machine, detail))
	e.stage("copy", m, time.Since(p.began), "it failed: "+detail)
	if here && (e.o.Host != "" || e.ped.Forbid) {
		p.code, p.state = 1, "failed"
		return true
	}
	e.because(history.CopyFailed)
	if here {
		e.ped.Here = "the project cannot be copied"
		return false
	}
	e.avoid(m.Key, "the copy failed")
	e.pending = p
	return false
}

// missing: the program is not there or the dependencies do not install. The job goes to another
// machine, and that one is marked (R-21).
func (e *execution) missing(p *round) {
	m := p.admission
	p.ended.Missing, p.ended.Detail = e.censor.Redact(p.ended.Missing), e.censor.Redact(p.ended.Detail) // they come from what it wrote, and are stored
	code, reason := commands.RemotePathMissing, plan.Lacks(p.ended.Missing)
	if p.ended.Missing == "" {
		reason = "it lacks some program"
	}
	if p.ended.Stage == remote.StageDeps {
		code, reason = commands.DepsInstallFailed, "the dependencies do not install ("+p.ended.Detail+")"
	}
	says := ""
	if u := lastLine(p.ended.Output); u != "" && p.ended.Stage == remote.StageDeps {
		says = ": " + e.censor.Redact(u)
	}
	e.s.Notice(code, m.Machine+": "+reason+says)
	e.stage("missing", m, time.Since(p.began), reason)
	if p.ended.Recipe != "" { // of the recipe, and not of the command (0007, R-14)
		e.note(daemon.Learned{Peer: m.Key, NotInstalled: &daemon.NotInstalled{Ready: plan.Ready{Recipe: p.ended.Recipe, Runners: plan.RunnersOf(e.ped.Needs, p.ended.Recipe), Missing: p.ended.Missing}, Code: p.ended.Code,
			Output: []byte(e.censor.Redact(string(p.ended.Output)))}})
	} else {
		e.note(daemon.Learned{Peer: m.Key, Mark: e.lacksThere(p.ended.Missing, reason)})
	}
	e.avoid(m.Key, reason)
	e.ped.WasMissing = true
	e.because(history.LackedThere)
	e.pending = p
}

// lacksThere is the mark of what is missing on another machine. A program only holds back the ones
// that use it: a front end without its bundler does not keep here the tests of the back end. What
// does not install, everything (R-21).
func (e *execution) lacksThere(program, reason string) *plan.Mark {
	k := &plan.Mark{Project: e.ped.Project, Reason: reason, Missing: program, Lock: e.ped.Lock}
	if program != "" {
		k.Runner = e.class.Runner
	}
	return k
}

func lastLine(b []byte) string {
	ls := strings.Split(strings.TrimSpace(string(b)), "\n")
	return strings.TrimSpace(ls[len(ls)-1])
}

func (e *execution) avoid(key, reason string) {
	if e.ped.Avoid == nil {
		e.ped.Avoid = map[string]string{}
	}
	e.ped.Avoid[key] = reason
}

// noRoom: no machine is going to be able to do the job.
func (e *execution) noRoom(c *Connection, m daemon.Msg) int {
	if e.crowded != nil {
		return e.noGap(c, m.Reason)
	}
	if e.earlier != nil { // this machine cannot check it (R-29)
		return e.unchecked(c, m.Reason)
	}
	if p := e.pending; p != nil && m.Code == plan.NoOther { // what failed there counts (R-7)
		p.output.show()
		os.Stderr.Write(p.ended.Output)
		p.code, p.state = max(1, p.ended.Code), "failed"
		e.remark("It failed on %s, and there is no other machine left to try: %s.", p.admission.Machine, m.Reason)
		return e.finish(c, p)
	}
	switch m.Code {
	case plan.NotInstalled:
		return e.didNotInstall(c, m)
	case plan.NoProgram:
		_ = c.Send(daemon.Msg{T: "done", State: "failed", Exit: commands.ExitNotFound, Job: e.gone()})
		e.s.Error(commands.CommandNotFound, fmt.Sprintf("#%d could not run: %s", e.id, m.Reason))
		return commands.ExitNotFound
	}
	code, why := commands.ExitRetry, commands.CodeOf(m.Code)
	if m.Code == plan.NoOther {
		why = commands.LinkLost
		if code = commands.ExitCut; e.ped.Forbid {
			why, code = commands.FallbackForbidden, commands.ExitRetry
		}
	}
	_ = c.Send(daemon.Msg{T: "done", State: "abandoned", Exit: code, Job: e.gone()})
	e.s.Error(why, fmt.Sprintf("#%d could not run: %s", e.id, m.Reason))
	return code
}

// unchecked: what came out on the other machine counts, and it is said.
func (e *execution) unchecked(c *Connection, why string) int {
	p := e.earlier
	e.putInto(p, true)
	e.earlier, e.repeatedFrom = nil, ""
	p.output.show()
	e.remark("First time on %s, unchecked: %s.", p.admission.Machine, why)
	return e.finish(c, p)
}

// here runs on this machine: because it is its turn, because nothing else can or to check what
// came out on another. end is false if it has to be repeated alone.
func (e *execution) here(c *Connection, ch *<-chan response, m daemon.Msg, waits time.Duration) (code int, end bool) {
	if !exists(e.argv[0], e.vars) {
		if e.crowded != nil {
			return e.noGap(c, e.argv[0]+" is no longer there"), true
		}
		_ = c.Send(daemon.Msg{T: "done", State: "failed", Exit: commands.ExitNotFound, Job: &history.Job{Measures: e.measures(process.Used{})}})
		if e.earlier.show(); e.earlier != nil {
			e.earlier.collected.Discard()
		}
		for _, n := range e.remarks { // why it could not be somewhere else
			e.s.phase("notice", fields{"detail": n}, "⚠ %s", n)
		}
		e.s.Error(commands.CommandNotFound, "command not found: "+e.argv[0])
		return commands.ExitNotFound, true
	}
	equal := true
	var changed []string
	var unknown error
	if v := e.crowded; v != nil {
		if changed, unknown = e.changedSince(v); v.admission.Last {
			m.Last, m.Before = true, v.admission.Before
		}
	}
	if v := e.earlier; v != nil {
		v.collected.Discard() // what came from there is not mixed with what is here
		if f, err := e.origin.TakeSnapshot(context.Background()); err == nil {
			equal = f.Commit == v.commit
		}
	}
	p := e.runHere(c, ch, m, waits)
	p.sameCode = equal
	e.stage("run", m, p.lasts(), fmt.Sprintf("exit %d", p.code))
	e.look(p)
	e.loadedHere(p)
	stopped := e.crowded != nil && p.state == "cancelled"
	if v := e.crowded; v != nil {
		if stopped {
			e.cancelledAlone(v, p)
		}
		e.settle(e.notAlone(), p, unknown == nil && e.sameCode(changed, p))
	} else if why := e.suspicion(p); why == "" {
		e.wentWell(p)
	} else if e.repeatAlone(p, why) {
		return 0, false
	}
	p.output.show()
	if v := e.earlier; v != nil && !stopped {
		e.compare(v, p, equal)
	}
	e.whyHere(m)
	return e.finish(c, p), true
}

// whyHere says why it ran on this machine, if it was meant to leave.
func (e *execution) whyHere(m daemon.Msg) {
	if m.Last && e.class.LocalFallback == "warn" {
		e.remark("Not equivalent: it ran here because no other machine could (%s).", m.Before)
	}
	if m.Last {
		e.fallback = m.Before
	}
	if q := e.staying; q.how != "" && !e.o.Local {
		e.remark("It did not leave this machine: %s. To let it, declare %s.", q.why, q.how)
	} else if q.sayIt && !e.o.Local {
		e.remark("It did not leave this machine: %s.", q.why)
	}
}

func (p *round) show() {
	if p != nil {
		p.output.show()
	}
}

// compare decides, with the two executions, whether the other machine is any good for this job
// (R-20 and R-27). The one here always counts.
func (e *execution) compare(there, here *round, equal bool) {
	where, why := there.admission.Machine, history.NotKnown
	defer func() { e.because(why) }()
	if here.state == "cancelled" {
		there.output.show()
		e.remark("What came from %s was never checked here.", where)
		return
	}
	good := daemon.Learned{Peer: there.admission.Key, Good: true, Uses: e.programs(), Needs: e.provedBy(there)}
	if there.res != nil {
		good.Skipped = there.res.Skipped
	}
	digest := fmt.Sprintf("there %s and here %s", there.went(), here.went())
	if there.help != nil { // a part of it ran on another machine: it says nothing of the command there (0015, R-13)
		e.remark("Repeated here whole: %s.", digest)
		return
	}
	better, knowledge, stays := e.betterHere(there, here)
	if equal && there.state == "failed" {
		e.failedThere(there)
	}
	switch {
	case stays != "" && here.state == "ok":
		e.note(daemon.Learned{Stays: stays})
		e.remark("Repeated here: on %s it did not leave the files trun knows. From now on it stays here; to let it leave, declare %s.", where, stays)
	case !equal:
		e.remark("Repeated here: %s. The code changed between the two, so it says nothing about %s.", digest, where)
	case here.state == "timeout":
		e.remark("Repeated here: %s.", digest)
	case !knowledge:
		e.remark("Repeated here: %s, and it is not known whether it is for the same reason. Next time it is checked again.", digest)
	case better && there.met.sign() == "" && e.tooMany(there, here): // it may be because of the cores, and not of the machine (0011, R-8)
		e.remark("Repeated here: %s on %s %s, and here, %s, %s. %s", there.with(), where, there.went(), here.with(), here.went(), e.atMost(there, here, " there"))
	case better && there.met != nil && len(there.met.with) > 0 && there.met.sign() != "": // the overlap is to blame, and not the machine (0006, R-10)
		why, e.alone = history.NotKnown, history.Clash
		e.note(daemon.Learned{Peer: there.admission.Key, Together: &daemon.Together{ID: there.admission.ID, How: daemon.Clashed, Sign: there.met.sign()}})
		e.remark("Repeated here: %s. There it clashed with %s (%s)%s.", digest, there.met.names(), there.met.sign(), e.apart(there, ": from now on they do not run at once on "+where))
	case better:
		test := e.class.Name == profile.Test
		only := there.state != "ok" && (test || e.usage.Checks) // it says nothing of the rest of its runner (0007, R-17, R-18; 0008, R-6)
		a := daemon.Learned{Peer: there.admission.Key, Mark: &plan.Mark{Project: e.ped.Project, Fingerprint: e.ped.Fingerprint, Only: only, Runner: e.class.Runner, Lock: e.ped.Lock, Toml: e.ped.Toml, Reason: digest}}
		if why = history.WorseThere; only && test && (notLoaded(e.class.Runner, there.res) || len(there.res.NotLoaded()) > 0) {
			why = history.NotLoaded
			if a.LoadsNothing = nothingLoads(there.res); a.LoadsNothing == "" {
				a.Mark.Reason = "there it does not load " + files(there.res.NotLoaded())
			} else if len(e.values()) > 0 && len(e.valuesAway()) == 0 {
				a.LoadsNothing = "" // it did not have the values of the tests: it says nothing of the others (R-7)
			}
		} else if ns := onlyFailThere(there.res, here.res); only && len(ns) > 0 {
			a.Mark.Reason, a.Forget = digest+": "+list(ns), true
		}
		e.note(a)
		what := e.class.Runner + " of this project"
		if only {
			what = "this command"
		}
		e.remark("Repeated here: %s. %s stops taking %s for a day.", digest, where, what)
		if env := e.origin.Secrets(context.Background()); len(env) > 0 {
			e.remark("It may be because of %s, which is not copied: declare %s.", env[0], e.include(env))
		}
	default:
		if why = history.SameFailure; here.state == "ok" {
			why = history.Matched
		}
		e.note(good)
		e.remark("Repeated here: the result is the same as on %s, which is taken as good for this command.", where)
	}
}

// files are the ones of some failures, without repeating them.
func files(fs []outcome.Failure) string {
	var ns []string
	for _, f := range fs {
		if !slices.Contains(ns, f.File) {
			ns = append(ns, f.File)
		}
	}
	return list(ns)
}

// nothingLoads says why no test at all loaded on the other machine; empty if some did.
func nothingLoads(r *outcome.Digest) string {
	switch {
	case r == nil:
		return "no test loads"
	case !r.LoadsNothing():
		return ""
	}
	for _, f := range r.NotLoaded() {
		if f.Msg != "" {
			return f.Msg
		}
	}
	return "no test loads"
}

// onlyFailThere names the tests that failed on the other machine and did not here (0007, R-18).
func onlyFailThere(there, here *outcome.Digest) (ns []string) {
	if there == nil || here == nil {
		return nil
	}
	key := func(f outcome.Failure) string {
		if f.Test == "" {
			return f.File
		}
		return f.File + " > " + f.Test
	}
	for _, f := range there.Failures {
		if k := key(f); !slices.ContainsFunc(here.Failures, func(g outcome.Failure) bool { return key(g) == k }) && !slices.Contains(ns, k) {
			ns = append(ns, k)
		}
	}
	return ns
}

// notLoaded: the test runner failed without getting to load any. If it does not even start, for
// example because of a path that does not exist there, there is no summary either.
func notLoaded(runner string, r *outcome.Digest) bool {
	if r == nil {
		return outcome.Knows(runner)
	}
	return r.Zero() && r.Skipped == 0 || r.LoadsNothing()
}

// betterHere says whether it went better here than there, if it can be known at all; or, in a
// build that left other files, what would have to be declared.
func (e *execution) betterHere(there, here *round) (better, knowledge bool, stays string) {
	a, b := there.res, here.res
	if there.state == "ok" {
		if a == nil {
			kept := slices.Clone(e.outputs)
			kept = slices.DeleteFunc(kept, func(s string) bool { return slices.Contains(there.ended.StillMissing, s) })
			return here.state != "ok", true, e.declare(e.toToml(append(kept, there.leftBehind(e, true)...)))
		}
		return here.state != "ok" || b != nil && (b.Skipped < a.Skipped || a.Zero() && !b.Zero()), true, ""
	}
	if here.state == "ok" {
		return true, true, ""
	}
	// Both fail. Without failed tests to compare, as when they could not even be loaded, a code
	// other than zero does not say that it is for the same reason.
	present := func(r *outcome.Digest) bool { return r != nil && r.Failed > 0 }
	switch {
	case !present(a) && !present(b):
		return false, there.code == here.code && there.fingerprint == here.fingerprint, ""
	case !present(a):
		return true, true, "" // here at least they got to run
	case !present(b):
		return false, false, ""
	}
	if len(a.Failures) == a.Failed && len(b.Failures) == b.Failed { // with the names it is known for certain
		key := func(f outcome.Failure) string { return f.File + "\n" + f.Test }
		for _, f := range a.Failures {
			if !slices.ContainsFunc(b.Failures, func(g outcome.Failure) bool { return key(g) == key(f) }) {
				return true, true, ""
			}
		}
		return false, true, ""
	}
	return b.Failed < a.Failed, true, ""
}

// programs are the ones of the command, to remove the mark that one was missing.
func (e *execution) programs() []string {
	return append(slices.Clone(e.ped.Tools), filepath.Base(e.argv[0]))
}

// note tells trund what was learnt. If it cannot, next time it is learnt again.
func (e *execution) note(a daemon.Learned) {
	a.Project, a.Fingerprint, a.Runner = e.ped.Project, e.ped.Fingerprint, e.class.Runner
	if e.ped.NoTrial {
		a.Needs = nil
	} else if a.Setting, a.Around = e.ped.Setting, e.ped.Around; a.Needs == nil {
		a.Needs = e.shown(a.LoadsNothing == "")
	}
	_, _ = Ask(daemon.Msg{T: "mark", Learned: &a})
}

func (e *execution) remark(f string, a ...any) { e.remarks = append(e.remarks, fmt.Sprintf(f, a...)) }

// finish closes the job with the result that counts.
func (e *execution) finish(c *Connection, p *round) int {
	if p.help != nil {
		if p.away {
			e.remarksFromAway(p, false)
		}
	} else if checks := e.byCores(p); p.away {
		e.remarksFromAway(p, checks)
	}
	p.withHelp()
	end := daemon.Msg{T: "done", State: p.state, Exit: p.code, Tests: p.res, Job: e.doneCh(p)}
	if c == nil || !c.Terminate(end) {
		defer p.note(end)
	}
	e.digest(p)
	if !e.o.JSON && Person() {
		Warn(p.admission.Notices)
	}
	return p.code
}

// note leaves in the history how a job ended if trund stopped in the meantime: without this it
// would be recorded as cancelled, on the other machines too.
func (p *round) note(end daemon.Msg) {
	if p.joined == nil {
		return
	}
	p.joined.Adopt = true
	for range 3 {
		c, err := dial()
		if err != nil {
			break
		}
		(&execution{}).listen(c)
		fine := c.Send(*p.joined) == nil && c.Terminate(end) // it has come back
		if c.Close(); fine {
			return
		}
		time.Sleep(100 * time.Millisecond) // it is still stopping
	}
	if h, err := history.Open(); err == nil {
		defer h.Shut()
		t := p.joined.Job
		end.Record(t)
		if t.End.IsZero() {
			t.End = p.end
		}
		_ = h.Save(t)
	}
}

func (e *execution) doneCh(p *round) *history.Job {
	m := p.admission
	for _, n := range e.remarks {
		e.stage("note", daemon.Msg{}, 0, n)
	}
	return &history.Job{Key: m.Key, Machine: m.Machine, Network: m.Network, StartedAt: p.began, End: p.end, CoresGranted: m.Cores, Taken: m.Takes,
		OSLimit: m.Limit.TextLine, CmdFinal: p.cmd, SyncMS: p.ended.SyncMS, DepsMS: p.ended.DepsMS, SnapshotID: p.commit, LocalFallback: e.fallback,
		RelaunchedFrom: e.relaunchedFrom, RepeatedFrom: e.repeatedFrom, Journey: e.journey,
		Measures: e.measures(p.used), Help: p.help}
}

// remarksFromAway tells what has to be known about a result that comes from another machine.
func (e *execution) remarksFromAway(p *round, checks bool) {
	where := p.admission.Machine
	if p.ended.Stage != "" || p.state == "cut_off" {
		return
	}
	if n := p.leftBehind(e, e.blindly); len(n) > 0 {
		e.s.Notice(commands.FilesLeft, fmt.Sprintf("the job created or changed files on %s that have not come back: %s", where, list(n)))
	}
	if len(p.collected.LeftAlone) > 0 {
		e.remark("%s has not been overwritten: git tracks it.", list(p.collected.LeftAlone))
	}
	if len(p.collected.Touched) > 0 {
		e.remark("%s has not been overwritten: it changed here in the meantime.", list(p.collected.Touched))
	}
	if p.collected.Guest != "" {
		e.s.Notice(commands.ForeignBinaries, fmt.Sprintf("what came back from %s has programs of another system, such as %s", where, p.collected.Guest))
	}
	if p.state != "failed" {
		return
	}
	if env := e.origin.Secrets(context.Background()); len(env) > 0 {
		e.remark("There is a %s here that is not copied: if it is needed, declare %s.", env[0], e.include(env))
	}
	if checks { // one thing to check at a time
		return
	}
	e.remark("To check it here: trun --local %s", e.censor.Redact(e.original))
}
