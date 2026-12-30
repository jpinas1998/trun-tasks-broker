// Package suite is the conversation between the two runs of a test suite that two machines share
// (docs/specs/0015-share-a-suite.md). Main goes with the run of always and keeps whose each file is; Helper
// goes with the other one and asks it. Whoever launched the job carries what they say.
package suite

import (
	"context"
	"os"
	"strconv"
	"sync"
	"time"

	"trun/core/runners/pytest"
	"trun/core/share"
)

// What the two runs, and whoever launched them, tell each other.
const (
	Collected = "collected" // helper → main: its files, and why it cannot help
	Claim     = "claim"     // helper → main: may I run this file?
	Answer    = "answer"    // main → helper
	Tested    = "tested"    // helper → main: how a test ended
	Torn      = "torn"      // helper → main
	Over      = "over"      // helper → main: it has ended, with a code
	Wants     = "wants"     // main → whoever launched it: it is worth asking for a helper
	Joins     = "joins"     // whoever launched it → main: there is one
	Void      = "void"      // whoever launched it → main: its code was not the same
	Lost      = "lost"      // whoever launched it → main: it was ended, or its machine does not answer
	Stop      = "stop"      // main → whoever launched it: the helper is not needed any more
	Repeats   = "repeats"   // main → whoever launched it: what comes out from here on is that of the repeat
)

// Message is one of them.
type Message struct {
	T       string                   `json:"t"`
	N       int                      `json:"n,omitempty"` // which question this answers
	File    string                   `json:"file,omitempty"`
	Yes     bool                     `json:"yes,omitempty"`
	Files   map[string]share.File    `json:"files,omitempty"`
	Why     []string                 `json:"why,omitempty"`
	Test    *share.Test              `json:"test,omitempty"`
	Code    int                      `json:"code,omitempty"`
	Workers int                      `json:"workers,omitempty"`
	Times   map[string]time.Duration `json:"times,omitempty"`
	Not     []string                 `json:"not,omitempty"`
}

// Order is what a run of a suite is told when it is launched on another machine.
type Order struct {
	Helper bool         `json:"helper,omitempty"`
	Words  int          `json:"words"`           // how many words of the command launch pytest itself
	Alone  bool         `json:"alone,omitempty"` // it is not shared: it is only looked at
	Hooks  bool         `json:"hooks,omitempty"` // the project says that its own do not matter (R-17)
	Known  share.Known  `json:"known"`
	Limits share.Limits `json:"limits"`
}

const (
	askEvery  = 5 * time.Second  // how often a helper is asked for while it is still worth it
	stopGrace = 15 * time.Second // what whoever launched it is given to say that the helper has been ended
)

// post delivers messages in order without making anybody wait for the network (R-8).
type post struct {
	mu   sync.Mutex
	to   func(Message)
	left []Message
	busy bool
}

func (p *post) say(x Message) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.left = append(p.left, x); p.busy {
		return
	}
	p.busy = true
	go func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		for len(p.left) > 0 {
			x := p.left[0]
			p.left = p.left[1:]
			p.mu.Unlock()
			p.to(x)
			p.mu.Lock()
		}
		p.busy = false
	}()
}

// empty waits for what is left to be delivered.
func (p *post) empty() {
	for limit := time.Now().Add(5 * time.Second); time.Now().Before(limit); time.Sleep(5 * time.Millisecond) {
		p.mu.Lock()
		busy := p.busy
		p.mu.Unlock()
		if !busy {
			return
		}
	}
}

// Main goes with the run of always.
type Main struct {
	post
	plugin *pytest.Suite
	order  Order
	ask    time.Duration

	mine   sync.Mutex // guards the rest
	s      *share.Suite
	side   share.Side
	ended  bool // the main run has: nobody is given anything else
	gone   chan struct{}
	isGone bool
	quit   chan struct{}
}

// NewMain listens to the run of always. say takes what is for the helper and for whoever launched both.
func NewMain(o Order, say func(Message)) (*Main, error) {
	m := &Main{post: post{to: say}, order: o, ask: min(askEvery, max(o.Limits.Worth/4, 50*time.Millisecond)), s: share.New(o.Known, o.Limits, time.Now()), gone: make(chan struct{}), quit: make(chan struct{})}
	var err error
	if m.plugin, err = pytest.Listen(m); err != nil {
		return nil, err
	}
	m.plugin.Hooks = o.Hooks
	if !o.Alone {
		go m.asks()
	}
	return m, nil
}

// Environ is the environment of the command.
func (m *Main) Environ(env []string) []string { return m.plugin.Environ(env, false) }

func (m *Main) asks() {
	for {
		select {
		case <-m.quit:
			return
		case <-time.After(m.ask):
		}
		m.mine.Lock()
		wants := !m.ended && m.s.Wants(time.Now())
		m.mine.Unlock()
		if wants {
			m.say(Message{T: Wants})
		}
	}
}

// What the plugin says.

func (m *Main) Hello(workers int, why []string) {
	m.mine.Lock()
	defer m.mine.Unlock()
	if m.side == share.Main {
		m.s.Hello(workers, why)
	}
}

func (m *Main) Collected(files map[string]share.File, why []string) {
	m.mine.Lock()
	defer m.mine.Unlock()
	if m.side == share.Main {
		m.s.Collected(share.Main, files, why, time.Now())
	}
}

func (m *Main) Claim(file string) bool {
	m.mine.Lock()
	defer m.mine.Unlock()
	return m.s.Claim(m.side, file, time.Now())
}

func (m *Main) Done(t share.Test) {
	m.mine.Lock()
	defer m.mine.Unlock()
	m.s.Done(m.side, t)
}

// Torn: what fails in the main run on being torn down is in its own code.
func (m *Main) Torn()      {}
func (m *Main) Finish(int) {}

// Hear is what the helper says, or whoever launched both.
func (m *Main) Hear(x Message) {
	m.mine.Lock()
	defer m.mine.Unlock()
	switch x.T {
	case Joins:
		if !m.ended && !m.s.Helping() && !m.isGone {
			m.s.Joins(x.Workers, x.Times, x.Not)
		}
	case Collected:
		m.s.Collected(share.Helper, x.Files, x.Why, time.Now())
	case Claim:
		yes := !m.ended && m.s.Claim(share.Helper, x.File, time.Now())
		m.say(Message{T: Answer, N: x.N, Yes: yes})
	case Tested:
		if x.Test != nil && !m.isGone {
			m.s.Done(share.Helper, *x.Test)
		}
	case Torn:
		m.s.Torn()
	case Void:
		m.s.Void()
	case Over:
		m.s.Over(x.Code)
		m.leaves()
	case Lost:
		m.s.Lost()
		m.leaves()
	}
}

// leaves with m.mine held.
func (m *Main) leaves() {
	if !m.isGone {
		m.isGone = true
		close(m.gone)
	}
}

// What was repeated of a suite.
const (
	Pending    = "pending" // the files with no result that counts
	Everything = "all"     // the code had changed
)

// Outcome is what came out of a suite.
type Outcome struct {
	Code     int          `json:"code"`
	Took     bool         `json:"took,omitempty"`   // another machine ran some of its files
	Helped   bool         `json:"helped,omitempty"` // and they count
	Left     int          `json:"left,omitempty"`   // files with no result that counts, not repeated because the code had changed (R-12)
	Result   share.Result `json:"result"`
	Repeats  string       `json:"repeats,omitempty"`
	Unproven bool         `json:"unproven,omitempty"` // a test has no result that counts, and nothing failed (R-13)
	Why      []string     `json:"why,omitempty"`      // it could not be shared
}

// End closes a suite once the main run has ended with a code: it waits for what the helper has in hand
// (R-11) and repeats what has no result that counts (R-12). again launches the command once more, with that
// environment, and gives its code; changed says whether the code is no longer that of the main run. If ctx
// is over, so is everything: the code says nothing then. A main run that was cut off, which is what any
// code but 0 and 1 says, ends the helper and nothing is repeated (R-13).
func (m *Main) End(ctx context.Context, code int, changed func() bool, again func() int) (o Outcome) {
	defer m.Close()
	m.plugin.Settle()
	m.mine.Lock()
	m.ended = true
	helping, helped, grace := m.s.Helping(), m.s.Helped(), m.s.Grace()
	m.mine.Unlock()
	if o.Took = helped; code != 0 && code != 1 {
		m.say(Message{T: Stop})
		o.Code = code
		return o
	}
	if helping && !m.over(ctx, helped, grace) {
		m.say(Message{T: Stop})
		if ok := m.over(ctx, helped, stopGrace); !ok && helped { // nobody says whether its code was still the same
			m.Hear(Message{T: Void})
		}
	}
	m.mine.Lock()
	m.s.Lost() // if it had not ended
	m.leaves()
	o.Code, o.Why = code, m.s.Why()
	if !m.s.Helped() {
		o.Result = m.s.Result()
		m.mine.Unlock()
		return o
	}
	pending := m.s.Pending()
	m.mine.Unlock()
	if len(pending) > 0 && ctx.Err() == nil {
		switch other := changed(); {
		case other && code != 0: // it is red already, and what came out now would be of other code
			o.Left = len(pending)
		case other:
			o.Repeats = Everything
			m.mine.Lock()
			m.s = share.New(m.order.Known, m.order.Limits, time.Now())
			m.mine.Unlock()
			o.Code = again()
		default:
			o.Repeats = Pending
			m.mine.Lock()
			m.side = share.Again
			m.mine.Unlock()
			if c := again(); code == 0 {
				o.Code = c
			}
		}
	}
	m.plugin.Close() // what it has told is in
	m.mine.Lock()
	defer m.mine.Unlock()
	o.Helped, o.Result = m.s.Helped(), m.s.Result()
	o.Unproven = o.Helped && o.Code == 0 && !m.s.Complete()
	return o
}

// over waits for the helper to end, if it has anything that counts.
func (m *Main) over(ctx context.Context, helped bool, limit time.Duration) bool {
	if !helped {
		limit = 0
	}
	select {
	case <-m.gone:
		return true
	case <-time.After(limit):
	case <-ctx.Done():
	}
	return false
}

// Close leaves nothing behind. It can be called twice.
func (m *Main) Close() {
	m.mine.Lock()
	select {
	case <-m.quit:
	default:
		close(m.quit)
	}
	m.mine.Unlock()
	m.plugin.Close()
}

// Helper goes with the run of the second machine.
type Helper struct {
	post
	plugin *pytest.Suite

	mine  sync.Mutex // guards the rest
	n     int
	told  bool
	waits map[int]chan bool
	quit  chan struct{}
	end   sync.Once
}

// NewHelper listens to the run of the second machine.
func NewHelper(o Order, say func(Message)) (*Helper, error) {
	h := &Helper{post: post{to: say}, waits: map[int]chan bool{}, quit: make(chan struct{})}
	var err error
	if h.plugin, err = pytest.Listen(h); err != nil {
		return nil, err
	}
	h.plugin.Hooks = o.Hooks
	return h, nil
}

func (h *Helper) Environ(env []string) []string { return h.plugin.Environ(env, true) }

func (h *Helper) Hello(_ int, why []string) {
	if len(why) > 0 { // an option of this machine: nothing it does would count
		h.Collected(nil, why)
		h.say(Message{T: Void}) // if a worker had already said what it collected
	}
}

func (h *Helper) Collected(files map[string]share.File, why []string) {
	h.mine.Lock()
	defer h.mine.Unlock()
	if !h.told {
		h.told = true
		h.say(Message{T: Collected, Files: files, Why: why})
	}
}

func (h *Helper) Claim(file string) bool {
	h.mine.Lock()
	h.n++
	n, yes := h.n, make(chan bool, 1)
	h.waits[n] = yes
	h.say(Message{T: Claim, N: n, File: file})
	h.mine.Unlock()
	select {
	case r := <-yes:
		return r
	case <-h.quit:
		return false
	}
}

func (h *Helper) Done(t share.Test) { h.say(Message{T: Tested, Test: &t}) }
func (h *Helper) Torn()             { h.say(Message{T: Torn}) }
func (h *Helper) Finish(int)        {}

// Hear is what the main run answers.
func (h *Helper) Hear(x Message) {
	if x.T != Answer {
		return
	}
	h.mine.Lock()
	defer h.mine.Unlock()
	if c := h.waits[x.N]; c != nil {
		delete(h.waits, x.N)
		c <- x.Yes
	}
}

// Over tells how that run ended, once all it has said is told.
func (h *Helper) Over(code int) {
	h.Close()
	h.say(Message{T: Over, Code: code})
	h.empty()
}

// Close leaves nothing behind. It can be called twice.
func (h *Helper) Close() {
	h.end.Do(func() { close(h.quit) })
	h.plugin.Close()
}

// Limits are the ones of the spec. TRUN_TEST_SUITE, the seconds from which a helper is worth it, makes
// them shorter in the tests.
func Limits() share.Limits {
	l := share.Usual
	if s, err := strconv.ParseFloat(os.Getenv("TRUN_TEST_SUITE"), 64); err == nil {
		l.Worth, l.Collects, l.Hands, l.Least = time.Duration(s*float64(time.Second)), 0, 5*time.Second, time.Second
	}
	return l
}
