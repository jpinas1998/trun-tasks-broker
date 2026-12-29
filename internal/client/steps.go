package client

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"trun/internal/daemon"
	"trun/internal/history"
	"trun/internal/outcome"
	"trun/internal/plan"
	"trun/internal/text"
)

// A test suite may only fail when it is given more cores. This file says so, and learns with how many it
// passes (0011, R-7 and R-8).

// with is how many cores a run had.
func (p *round) with() string { return "with " + text.Plural(p.admission.Cores, "core", "cores") }

// tooMany says whether a run had more cores than another on top of the ones it asks for, and the command
// has never passed with that many: then the cores may be to blame of what went worse in it.
func (e *execution) tooMany(more, fewer *round) bool {
	n := more.admission.Cores
	if n <= fewer.admission.Cores || n <= e.ped.Cores || more.lacksTests(e.class.Runner) {
		return false
	}
	r, err := e.withCores(n)
	return err == nil && r.Passed < n
}

// lacksTests says whether some test did not even load: the cores have nothing to do with that. If there
// is no summary none did, unless it took long or it was killed, as when the memory runs out; and what
// prepares them and does not end in time may be because of too many workers.
func (p *round) lacksTests(runner string) bool {
	if p.res == nil {
		return outcome.Knows(runner) && p.code < 128 && p.lasts() < time.Minute
	}
	fs := p.res.NotLoaded()
	return len(fs) == 0 && p.res.LoadsNothing() || slices.ContainsFunc(fs, func(f outcome.Failure) bool { return !strings.Contains(f.Msg, "timed out") })
}

// atMost notes that where a run went worse than another with fewer cores it does not get more than
// those, and says it. If it is not that one failed and the other passed, it says nothing of its runner.
func (e *execution) atMost(worse, better *round, there string) string {
	sure := worse.state == "failed" && better.state == "ok"
	e.note(daemon.Learned{Peer: worse.admission.Key, Fits: better.admission.Cores, Unsure: !sure})
	return e.gets(better.admission.Cores, there, sure)
}

func (e *execution) gets(cores int, there string, runner bool) string {
	s := fmt.Sprintf("For %d days it gets %d at most%s", plan.StaysDown, plan.Down(e.class.Most(e.argv), cores), there)
	if runner {
		s += fmt.Sprintf(", and so do the new %s commands of this project", e.class.Runner)
	}
	return s + "."
}

// withCores is what is known of the command with others than some cores.
func (e *execution) withCores(n int) (daemon.Msg, error) {
	r, err := Ask(daemon.Msg{T: "cores", Request: &e.ped, Cores: n})
	if err == nil && r.T == "error" {
		err = errors.New(r.Error)
	}
	return r, err
}

// byCores looks at whether the result may come from the cores it had. With more than it asks for and
// having never passed with that many, it says how to check it, unless it has just failed with fewer too;
// and if it passes with fewer than the last time, when it failed, and nothing has changed since, it is
// learnt. It says whether it has given a command to check it with.
func (e *execution) byCores(p *round) (checks bool) {
	if e.class.Most(e.argv) == 0 || p.didNotRun() || p.code == 126 || p.code == 127 || p.state != "ok" && p.state != "failed" { // 127: something that it runs is not there
		return false
	}
	if p.state == "failed" && (e.alone == history.Unchecked || p.lacksTests(e.class.Runner)) { // it may be because of the ones around it, or of a test that does not load
		return false
	}
	files, n := "", p.admission.Cores
	if p.state == "failed" {
		names := e.names()
		files = digestOf(names)
		if e.files = files; n <= e.ped.Cores {
			return false
		}
		if slices.ContainsFunc(p.names, func(f string) bool { _, is := slices.BinarySearch(names, f); return !is }) {
			e.files = "" // somebody has deleted one in the meantime: it is not known what failed
		}
	}
	r, err := e.withCores(n)
	if err != nil || p.state == "ok" && r.Job == nil {
		return false
	}
	if p.state == "ok" {
		files = digestOf(e.names())
	}
	if v := e.earlier; v != nil && v.state == "failed" { // that has been said already (R-8)
		delete(r.Failing, v.admission.Key)
	}
	same := func(x *history.Job) bool {
		return x != nil && x.Cwd == e.cwd && files != "" && x.Measures != nil && x.Measures.Files == files && e.unchanged(x.StartedAt, p)
	}
	check := fmt.Sprintf("trun --cores %d %s", e.ped.Cores, e.censor.Redact(e.original))
	switch {
	case p.state == "failed" && (r.Passed >= n || same(r.Fewer)):
	case p.state == "failed" && r.Passed > 0:
		e.remark("It has passed with fewer cores, but never %s. To check whether that is why it fails: %s", p.with(), check)
		return true
	case p.state == "failed":
		e.remark("It ran %s, and it has never passed. If the code looks right, check it with %d: %s", p.with(), e.ped.Cores, check)
		return true
	case p.state == "ok" && same(r.Job) && r.Passed < r.Job.CoresGranted && len(r.Failing) > 0:
		var where, there string
		var on []string
		for key, name := range r.Failing {
			e.note(daemon.Learned{Peer: key, Fits: n})
			on = append(on, name)
		}
		if slices.Sort(on); e.others > 0 {
			where, there = " on "+list(on), " there"
		}
		more := text.Plural(r.Job.CoresGranted, "core", "cores")
		e.remark("The same code failed with %s%s. %s To give it more: trun --cores %d %s", more, where, e.gets(n, there, true), r.Job.CoresGranted, e.censor.Redact(e.original))
	}
	return false
}

// names are the files that the project has now: one that is deleted leaves no trace in the others.
// Without git it is not known, and there are none.
func (e *execution) names() []string {
	all, err := e.changedSince(&round{})
	if err != nil {
		return nil
	}
	all = slices.DeleteFunc(all, func(f string) bool { // git still names what was deleted without telling it
		_, err := os.Lstat(filepath.Join(e.origin.Root, f))
		return err != nil
	})
	slices.Sort(all)
	return all
}

// namesBefore are the ones a run that may fail because of its cores starts with.
func (e *execution) namesBefore(m daemon.Msg) []string {
	if m.Cores <= e.ped.Cores || e.class.Most(e.argv) == 0 {
		return nil
	}
	return e.names()
}

func digestOf(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(names, "\x00"))))
}

// failedThere notes in the journey the cores with which the same code failed on another machine, before
// being repeated here, if they may be to blame.
func (e *execution) failedThere(there *round) {
	if there.lacksTests(e.class.Runner) || there.met.sign() != "" {
		return
	}
	for i := range e.journey {
		if s := &e.journey[i]; s.Phase == "run" && s.Key == there.admission.Key {
			s.FailedWith = there.admission.Cores
		}
	}
}

// unchanged says whether nobody has written in the project since a moment: what this run has written
// again does not count.
func (e *execution) unchanged(since time.Time, p *round) bool {
	first := *p
	first.began = since
	before, err := e.changedSince(&first)
	if err != nil {
		return false
	}
	written, err := e.changedSince(p)
	return err == nil && !slices.ContainsFunc(before, func(f string) bool { return !slices.Contains(written, f) })
}
