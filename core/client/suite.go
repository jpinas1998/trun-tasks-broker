package client

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"trun/core/commands"
	"trun/core/config"
	"trun/core/daemon"
	"trun/core/history"
	"trun/core/outcome"
	"trun/core/process"
	"trun/core/remote"
	"trun/core/runners/pytest"
	"trun/core/suite"
	"trun/core/text"
)

// A long pytest with workers is run by two machines at once if a second one has room that nobody wants
// (docs/specs/0015-share-a-suite.md). This file asks for that machine, launches the run there, carries
// what the two say to each other and puts the results together.

// sharing is a suite that another machine may help with. The list of whose each file is stays where the
// main run is: in main if it is here, or on the machine it was sent to.
type sharing struct {
	e     *execution
	id    int
	words int       // of the command, up to pytest
	began time.Time // the code is that of this moment
	main  *suite.Main
	to    func(suite.Message) // to the main run

	mu     sync.Mutex
	busy   bool // a machine is being asked for, or it helps
	had    bool // one has got room: there is no other, whatever comes of it
	ended  bool
	helper daemon.Msg // its admission
	since  time.Time
	until  time.Time
	hears  func(suite.Message) // the helper
	stop   func()
	all    sync.WaitGroup
}

// errChanged: a copy made now would not be that of the main run (R-9).
var errChanged = errors.New("the code has changed since the suite started")

// mayShare says whether a second machine may help with this run (R-1), as far as it is seen from here:
// the plugin looks at the options and at the settings of the project. nil if not.
func (e *execution) mayShare(m daemon.Msg) *suite.Order {
	words, ok := e.class.Workers(e.argv)
	switch {
	case !ok || e.others == 0 || !e.repeats || e.staying.why != "" || e.repo.Name == "" || !e.repo.HasGit():
		return nil
	case !e.cfg.Admission.ShareSuites || e.class.Whole || e.o.Whole:
		return nil
	case e.o.Local || e.o.Host != "" || e.o.Cores > 0 || e.o.Alone || e.ped.Here != "" || e.ped.Recheck || e.crowded != nil || e.earlier != nil:
		return nil
	case len(e.use.Here)+len(e.use.Away)+len(e.outputs)+len(e.reports) > 0:
		return nil
	}
	r, err := Ask(daemon.Msg{T: "suite", Request: &e.ped, Key: m.Key})
	if err != nil || r.Suite == nil {
		return nil
	}
	o := &suite.Order{Words: words, Known: r.Suite.Known, Limits: suite.Limits(), Hooks: e.class.Hooks}
	if n := r.Suite.UsualMS; n > 0 && time.Duration(n)*time.Millisecond < o.Limits.Worth {
		return nil
	}
	o.Alone = m.Away && (m.FirstRun == nil || !m.FirstRun.Past) // what comes out there may have to be checked here
	return o
}

func (e *execution) sharing(m daemon.Msg, o *suite.Order, began time.Time) *sharing {
	return &sharing{e: e, id: m.ID, words: o.Words, began: began}
}

// sharesHere prepares a suite whose main run is on this machine; nil if it is not shared.
func (e *execution) sharesHere(m daemon.Msg, argv, env []string, began time.Time) *sharing {
	o := e.mayShare(m)
	if o == nil || o.Words > len(argv) || !pytest.Loads(context.Background(), argv[:o.Words], env, "") {
		return nil
	}
	s := e.sharing(m, o, began)
	var err error
	if s.main, err = suite.NewMain(*o, s.hear); err != nil {
		return nil
	}
	s.to = s.main.Hear
	return s
}

// changed says whether the code is no longer that of the main run.
func (s *sharing) changed() error {
	fs, err := s.e.origin.ChangedSince(context.Background(), s.began, nil)
	if err == nil && len(fs) > 0 {
		err = errChanged
	}
	return err
}

// hear is what the main run says.
func (s *sharing) hear(x suite.Message) {
	switch x.T {
	case suite.Wants:
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.busy && !s.had && !s.ended {
			s.busy = true
			s.all.Add(1)
			go s.asks()
		}
	case suite.Stop:
		s.ends()
	case suite.Repeats:
		s.repeats()
	case suite.Answer:
		s.mu.Lock()
		hears := s.hears
		s.mu.Unlock()
		if hears != nil {
			hears(x)
		}
	}
}

func (s *sharing) repeats() {
	s.e.s.phase("notice", fields{"id": s.id, "repeats": true}, "⟲ #%d what has no result that counts is run again on the machine it started on", s.id)
}

// asks looks for a machine and, if there is one, runs there what it can.
func (s *sharing) asks() {
	defer s.all.Done()
	defer func() {
		s.mu.Lock()
		s.busy = false
		s.mu.Unlock()
	}()
	c, err := dial()
	if err != nil {
		return
	}
	defer c.Close()
	s.mu.Lock()
	if s.stop = func() { c.Close() }; s.ended {
		c.Close()
	}
	s.mu.Unlock()
	_ = c.SetDeadline(time.Now().Add(30 * time.Second)) // trund asks one machine after another
	if c.Send(daemon.Msg{T: "help", ID: s.id}) != nil {
		return
	}
	m, err := c.Receive()
	if err != nil || m.T != "admit" {
		return
	}
	_ = c.SetDeadline(time.Time{})
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	s.mu.Lock()
	s.helper, s.had, s.stop, s.since = m, true, stop, time.Now()
	if s.ended {
		stop()
	}
	s.mu.Unlock()
	go func() { // without trund, nobody would end it if this process died
		for {
			if _, err := c.Receive(); err != nil {
				stop()
				return
			}
		}
	}()
	log, shut := s.e.openLog(helpLog(s.id))
	defer shut()
	if m.Away {
		s.runsAway(ctx, m, log)
	} else {
		s.runsHere(ctx, c, m, log)
	}
	s.mu.Lock()
	s.until = time.Now()
	s.mu.Unlock()
	s.to(suite.Message{T: suite.Lost}) // if it had not said that it was over
}

// ends the helper, if there is one.
func (s *sharing) ends() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stop != nil {
		s.stop()
	}
}

// close leaves nothing of the helper running.
func (s *sharing) close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.ended = true
	s.mu.Unlock()
	s.ends()
	s.all.Wait()
	if s.main != nil {
		s.main.Close()
	}
}

// fromHelper passes on what the helper says. It joins in when it has collected the tests: until then,
// the main run does not count on it.
func (s *sharing) fromHelper(m daemon.Msg) func(suite.Message) {
	joins := suite.Message{T: suite.Joins, Workers: m.Cores}
	if r, err := Ask(daemon.Msg{T: "suite", Request: &s.e.ped, Key: m.Key}); err == nil && r.Suite != nil {
		joins.Times, joins.Not = r.Suite.Times, r.Suite.Not
	}
	return func(x suite.Message) {
		if x.T == suite.Collected {
			s.to(joins)
			s.joined(m)
		}
		s.to(x)
	}
}

func (s *sharing) joined(m daemon.Msg) {
	where := m.Machine
	if m.Network != "" {
		where += " over " + m.Network
	}
	f := fields{"id": s.id, "machine": m.Machine, "cores": m.Cores, "helps": true}
	if t := s.e.terminal; t.Output || t.Error { // it would break the line that pytest is writing
		s.e.s.phase("helper", f, "")
		return
	}
	s.e.s.phase("helper", f, "⇉ #%d %s helps with it · %s", s.id, where, text.Plural(m.Cores, "core", "cores"))
}

// runsAway is the helper on another machine.
func (s *sharing) runsAway(ctx context.Context, m daemon.Msg, log io.Writer) {
	e := s.e
	t, r, err := query(daemon.Msg{T: "tunnel", ID: s.id, Key: daemon.HelpTunnel})
	if err != nil {
		return
	}
	defer t.Close()
	if r.T != "ok" {
		return
	}
	pipe := remote.NewPipe(t, t)
	o := e.order(s.id, m.Cores, e.final(m.Cores))
	o.Repeats, o.WholeOnes, o.Suite = true, true, &suite.Order{Helper: true, Words: s.words, Hooks: e.class.Hooks}
	l := &remote.Launch{T: pipe, Peer: m.Key, Origin: e.origin, Order: o, Output: mute{log}, Error: mute{log}, Secrets: e.censor.AddSecrets, OnSuite: s.fromHelper(m), Good: s.changed}
	s.mu.Lock()
	s.hears = func(x suite.Message) { _ = pipe.SendJSON(remote.TSuite, x) }
	s.mu.Unlock()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-done:
			return
		case <-ctx.Done():
		}
		forced := time.AfterFunc(3*time.Second, func() { t.Close() }) // also if what follows cannot be sent
		defer forced.Stop()
		s.to(suite.Message{T: suite.Lost}) // it is not waited for
		_ = pipe.Send(remote.TTerminate, []byte{1})
		<-done
	}()
	_ = e.origin.Note(ctx, m.Key, o.Copy) // without it, it would only not be deleted there when it is surplus
	end, collected, err := l.Run(ctx)
	collected.Discard()
	if err == nil && end.Stage != "" {
		_, _ = fmt.Fprintf(log, "%s\n%s", end.Detail, end.Output)
	}
}

// runsHere is the helper in the folder itself, when the main run is on another machine.
func (s *sharing) runsHere(ctx context.Context, c *Connection, m daemon.Msg, log io.Writer) {
	e := s.e
	argv, env := e.final(m.Cores), e.environ(s.id, m.Cores)
	if s.words > len(argv) || !pytest.Loads(ctx, argv[:s.words], env, "") || s.changed() != nil {
		return
	}
	h, err := suite.NewHelper(suite.Order{Hooks: e.class.Hooks}, s.fromHelper(m))
	if err != nil {
		return
	}
	defer h.Close()
	s.mu.Lock()
	s.hears = h.Hear
	s.mu.Unlock()
	p, err := process.Spawn(process.Options{Argv: append(slices.Clone(m.Limit.Prefix), argv...), Env: h.Environ(env), Output: mute{log}, Error: mute{log}})
	if err != nil {
		return
	}
	_ = c.Send(daemon.Msg{T: "phase", PID: p.Cmd.Process.Pid})
	select {
	case <-p.End:
	case <-ctx.Done():
		p.Terminate(time.Second)
		<-p.End
	}
	if s.changed() != nil {
		s.to(suite.Message{T: suite.Void})
	}
	if ctx.Err() == nil {
		h.Over(p.Code())
	}
}

// finish waits for the helper and repeats what has no result that counts, attending to signals, timeout
// and cancellation. again launches the command once more, with the time it has left.
func (s *sharing) finish(p *round, cancelJob <-chan struct{}, again func(left time.Duration) (int, string)) {
	e := s.e
	ctx, cut := context.WithCancel(context.Background())
	defer cut()
	turns, codes, over := make(chan struct{}), make(chan int), make(chan suite.Outcome, 1)
	go func() {
		over <- s.main.End(ctx, p.code, func() bool { return s.changed() != nil }, func() int {
			turns <- struct{}{}
			return <-codes
		})
	}()
	var deadline <-chan time.Time
	left := func() time.Duration {
		if e.o.Timeout <= 0 {
			return 0 // no limit
		}
		return max(e.o.Timeout-time.Since(p.began), time.Millisecond)
	}
	if e.o.Timeout > 0 {
		deadline = time.After(left())
	}
	stops := func(state string, code int) {
		p.state, p.code = state, code
		cut()
	}
	for {
		select {
		case o := <-over:
			if p.state == "ok" || p.state == "failed" {
				if p.code, p.state = o.Code, "failed"; p.code == 0 {
					p.state = "ok"
				}
			}
			p.suite = &o
			return
		case <-turns:
			if ctx.Err() != nil {
				codes <- p.code
				continue
			}
			s.repeats()
			code, state := again(left())
			if state == "cancelled" || state == "timeout" {
				stops(state, code)
			}
			codes <- code
		case n := <-e.signalsOf:
			stops("cancelled", 128+int(n.(syscall.Signal)))
		case <-cancelJob:
			cancelJob = nil
			stops("cancelled", exitCancelled)
		case <-deadline:
			deadline = nil
			stops("timeout", commands.ExitTimeout)
		}
	}
}

// joint puts together what the two machines did (R-13 to R-15), once the output has been read.
func (e *execution) joint(p *round, s *sharing) {
	o := p.suite
	if o == nil || s == nil || p.state != "ok" && p.state != "failed" {
		return
	}
	s.mu.Lock()
	m, since, until := s.helper, s.since, s.until
	s.mu.Unlock()
	learnt := history.Learnt{Of: history.Of{Project: e.ped.Project, Fingerprint: e.ped.Fingerprint, Runner: e.class.Runner}, Main: p.admission.Key, Helper: m.Key, Result: o.Result}
	learnt.Result.Better, learnt.Result.Learnt = e.censored(o.Result.Better), slices.Clone(o.Result.Learnt)
	for i := range learnt.Result.Learnt {
		learnt.Result.Learnt[i].File = e.censor.Redact(learnt.Result.Learnt[i].File)
	}
	_, _ = Ask(daemon.Msg{T: "mark", Learned: &daemon.Learned{Project: e.ped.Project, Suite: &learnt}}) // if it cannot, it is learnt again next time
	if hooks := e.censored(ownHooks(o.Why)); len(hooks) > 0 && p.lasts() > suite.Limits().Worth {
		e.remark("It ran on a single machine, because of %s. If it does not matter that each machine sees only its part of the tests, `share = true` in [profile.test] of .trun.toml lets two run it.", list(hooks))
	}
	if o.Repeats == suite.Everything {
		e.remark("The code changed while two machines ran the suite: it has been repeated whole.")
	}
	if !o.Took {
		return
	}
	r := o.Result
	p.help = &history.Help{Key: m.Key, Machine: m.Machine, Cores: m.Cores, Began: since, End: until, Main: r.Main, Tests: r.Helper}
	if !o.Helped { // cut off, or repeated whole: what the runner wrote says it all
		return
	}
	both := r.Main.Plus(r.Helper)
	if p.res == nil {
		p.res = &outcome.Digest{Runner: e.class.Runner}
	}
	p.res.OK, p.res.Failed, p.res.Skipped = both.Passed, both.Failed, both.Skipped
	if len(r.Better) > 0 {
		e.remark("On %s it failed %s, and it passed on %s: for a day %s does not get %s.", m.Machine, list(e.censored(r.Better)), p.admission.Machine, m.Machine, map[bool]string{true: "that file", false: "those files"}[len(r.Better) == 1])
	}
	if o.Repeats == suite.Pending && len(r.Repeated) > len(r.Better) {
		n := len(r.Repeated) - len(r.Better)
		e.remark("%s without a result that counts on %s: run again on %s.", text.Plural(n, "file", "files"), m.Machine, p.admission.Machine)
	}
	if o.Left > 0 {
		e.remark("%s without a result that counts on %s: not run again, because the code has changed.", text.Plural(o.Left, "file", "files"), m.Machine)
	}
	if o.Unproven {
		p.code, p.state = commands.ExitCut, "cut_off"
		e.s.Error(commands.LinkLost, fmt.Sprintf("some tests of #%d have no result, neither on %s nor on %s", p.admission.ID, m.Machine, p.admission.Machine))
	}
}

// ownHooks are the hooks of the project that do not let its suite be shared, if they are all there is.
func ownHooks(why []string) (hs []string) {
	for _, w := range why {
		h, ok := strings.CutPrefix(w, pytest.OfHook)
		if !ok {
			return nil
		}
		if !slices.Contains(hs, h) {
			hs = append(hs, h)
		}
	}
	return hs
}

func (e *execution) censored(ns []string) (r []string) {
	for _, n := range ns {
		r = append(r, e.censor.Redact(n))
	}
	return r
}

// onBoth is the part of the summary that says what each machine did.
func (p *round) onBoth() string {
	h := p.help
	return fmt.Sprintf("%s passed on 2 machines: %s on %s, %s on %s", text.Thousands(h.Main.Passed+h.Tests.Passed), text.Thousands(h.Main.Passed), p.admission.Machine, text.Thousands(h.Tests.Passed), h.Machine)
}

// helpLog is where the output of the helper waits until that of the job has been read.
func helpLog(id int) string { return config.Path("logs", fmt.Sprintf("%d.help.log", id)) }

// withHelp puts what the helper wrote after the output of the job, for `trun logs` (R-15).
func (p *round) withHelp() {
	id := p.admission.ID
	f, err := os.Open(helpLog(id))
	if err != nil {
		return
	}
	defer os.Remove(helpLog(id))
	defer f.Close()
	if p.help == nil {
		return
	}
	w, err := os.OpenFile(logPath(id), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer w.Close()
	b := bufio.NewWriter(w)
	_, _ = fmt.Fprintf(b, "\n%s what %s ran, which is not in the output of the job %s\n", strings.Repeat("─", 8), p.help.Machine, strings.Repeat("─", 8))
	_, _ = io.Copy(b, f)
	_ = b.Flush()
}

// machines is what each one did, in JSON.
func (p *round) machines() json.RawMessage {
	h := p.help
	type one struct {
		Machine string `json:"machine"`
		Cores   int    `json:"cores"`
		Passed  int    `json:"passed"`
		Failed  int    `json:"failed"`
		Skipped int    `json:"skipped"`
	}
	b, _ := json.Marshal([]one{{p.admission.Machine, p.admission.Cores, h.Main.Passed, h.Main.Failed, h.Main.Skipped}, {h.Machine, h.Cores, h.Tests.Passed, h.Tests.Failed, h.Tests.Skipped}})
	return b
}
