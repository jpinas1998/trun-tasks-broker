// Package share decides how two runs of the same test suite, on two machines, make up a single one
// (docs/specs/0015-share-a-suite.md): whose each file is, when a helper is worth asking for, which files
// have to be run again and what the result is. It has no I/O and no clock of its own.
package share

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"slices"
	"strings"
	"time"
)

// How a test ended.
type How string

const (
	Passed   How = "passed"
	Skipped  How = "skipped"
	Expected How = "expected" // it failed as it was expected to
	Failed   How = "failed"   // in its own call
	Broken   How = "broken"   // on being prepared or torn down, or its process died
)

func (h How) bad() bool { return h != Passed && h != Skipped && h != Expected }

// File is what a run collected of a test file: how many tests, and a digest of which ones and in
// which order.
type File struct {
	Tests  int    `json:"n"`
	Digest string `json:"d"`
}

type Test struct {
	Name  string        `json:"name"`
	How   How           `json:"how"`
	Lasts time.Duration `json:"lasts"`
}

// file is the one a test is in.
func (t Test) file() string { f, _, _ := strings.Cut(t.Name, "::"); return f }

// Side is each one of the runs of a suite.
type Side int

const (
	Main   Side = iota // the one of always
	Helper             // the one that joins in, on another machine
	Again              // the files whose result does not count, again where the main run was
	sides
)

// Known is what earlier runs say of the files on a machine (R-14).
type Known struct {
	Times map[string]time.Duration `json:"times,omitempty"`
	Ran   bool                     `json:"ran,omitempty"`   // this command has run there
	Skips map[string]string        `json:"skips,omitempty"` // and these files skipped tests: a digest of which
}

// Limits are the figures of R-3 and R-11.
type Limits struct {
	Worth    time.Duration // what has to be left for a helper to be asked for
	Collects float64       // and how many times what the main run took to collect
	Hands    time.Duration // what the helper is given to end files whose time is not known
	Least    time.Duration // and at the least, to say goodbye
}

// Usual are the ones of the rules.
var Usual = Limits{Worth: time.Minute, Collects: 3, Hands: time.Minute, Least: 10 * time.Second}

type file struct {
	File
	claimed bool
	owner   Side
	results [sides]map[string]Test
}

// all says whether a run has told how every test of the file ended.
func (f *file) all(s Side) bool { return f.Tests > 0 && len(f.results[s]) >= f.Tests }

func (f *file) took(s Side) (d time.Duration) {
	for _, t := range f.results[s] {
		d += t.Lasts
	}
	return d
}

// skips is a digest of the tests that a run skipped; empty if none.
func (f *file) skips(s Side) string {
	var ns []string
	for _, t := range f.results[s] {
		if t.How == Skipped {
			ns = append(ns, t.Name)
		}
	}
	if len(ns) == 0 {
		return ""
	}
	slices.Sort(ns)
	h := sha256.Sum256([]byte(strings.Join(ns, "\n")))
	return hex.EncodeToString(h[:8])
}

// Suite is a suite that is running.
type Suite struct {
	limits Limits
	known  Known // where the main run is
	why    []string
	hello  bool

	began, collected, first time.Time // launched, collected and with its first test under way
	workers                 [sides]int
	files                   map[string]*file
	order                   []string
	tests, done             int

	helper struct {
		in, out bool // it has joined in, and it is over
		stopped bool // it was ended from here, or it was lost
		code    int
		torn    bool
		void    bool // nothing it did counts
		files   map[string]File
		times   map[string]time.Duration
		not     map[string]bool // files that are not given to its machine
	}
	pending map[string]bool // what is repeated; nil until it is known
}

// New is a suite that has just been launched.
func New(k Known, l Limits, now time.Time) *Suite {
	return &Suite{limits: l, known: k, began: now, files: map[string]*file{}}
}

// Hello: the main run has started, with these workers, and why it cannot be shared if it cannot (R-1).
func (s *Suite) Hello(workers int, why []string) {
	s.hello, s.workers[Main], s.why = true, workers, append(s.why, why...)
	if workers < 2 && len(why) == 0 {
		s.why = append(s.why, "one worker")
	}
}

// Collected are the files of a run. Each worker of it says the same ones.
func (s *Suite) Collected(side Side, files map[string]File, why []string, now time.Time) {
	switch {
	case side == Helper && s.helper.files == nil:
		if s.helper.files = files; len(why) > 0 {
			s.helper.void = true
		}
	case side == Main && s.collected.IsZero():
		s.collected, s.why = now, append(s.why, why...)
		s.order = slices.Sorted(maps.Keys(files))
		for n, f := range files {
			s.files[n] = &file{File: f}
			s.tests += f.Tests
		}
	}
}

// Why says why the suite is not shared; nil if it can be.
func (s *Suite) Why() []string { return s.why }

// Claim says whether a run has to run a file. The main run never gets a no for one that nobody has,
// nor for one that trun knows nothing of (R-7 to R-9).
func (s *Suite) Claim(side Side, name string, now time.Time) bool {
	if s.first.IsZero() {
		s.first = now
	}
	if side == Again {
		return s.pending == nil || s.pending[name]
	}
	f := s.files[name]
	switch {
	case side == Main:
		if f != nil && !f.claimed {
			f.claimed, f.owner = true, Main
		}
		return f == nil || f.owner == Main
	case f == nil || s.helper.void || s.helper.out:
		return false
	case f.claimed:
		return f.owner == Helper
	case s.helper.files[name] != f.File || s.helper.not[name] || s.tooLong(name, now):
		return false
	}
	f.claimed, f.owner = true, Helper
	return true
}

// tooLong: by its time, the file would end on the helper after all that is left (R-5).
func (s *Suite) tooLong(name string, now time.Time) bool {
	t := s.helper.times[name]
	left, ok := s.Left(now)
	return t > 0 && ok && t > left
}

// Done is how a test ended in a run.
func (s *Suite) Done(side Side, t Test) {
	f := s.files[t.file()]
	if f == nil {
		return
	}
	if f.results[side] == nil {
		f.results[side] = make(map[string]Test, f.Tests)
	}
	if _, twice := f.results[side][t.Name]; !twice && side != Again {
		s.done++
	}
	f.results[side][t.Name] = t
}

// Left is how long the suite still has, with the workers there are now (R-3): with the times of its
// files if they are known for half of the tests that are left, and if not, at the pace it has had.
func (s *Suite) Left(now time.Time) (time.Duration, bool) {
	if s.collected.IsZero() {
		return 0, false
	}
	var sum time.Duration
	left, of := 0, 0
	for n, f := range s.files {
		todo := f.Tests - max(len(f.results[Main]), len(f.results[Helper]))
		if todo <= 0 {
			continue
		}
		left += todo
		if t, ok := s.known.Times[n]; ok {
			of += todo
			sum += t * time.Duration(todo) / time.Duration(f.Tests)
		}
	}
	switch {
	case left == 0:
		return 0, true
	case 2*of >= left:
		sum = time.Duration(float64(sum) * float64(left) / float64(of)) // the rest, like these ones
		n := s.workers[Main]
		if s.helper.in && !s.helper.out {
			n += s.workers[Helper]
		}
		return sum / time.Duration(max(1, n)), true
	case s.done == 0 || s.first.IsZero():
		return 0, false
	}
	return time.Duration(float64(now.Sub(s.first)) * float64(left) / float64(s.done)), true
}

// Wants says whether it is time to ask for a helper (R-3).
func (s *Suite) Wants(now time.Time) bool {
	if !s.hello || len(s.why) > 0 || s.collected.IsZero() || s.helper.in {
		return false
	}
	left, ok := s.Left(now)
	return ok && left > s.limits.Worth && float64(left) > s.limits.Collects*float64(s.collected.Sub(s.began))
}

// Joins: a machine helps, with these workers. times is how long the files take there, and not, the ones
// it does not get because they failed there and passed where the main run was (R-15).
func (s *Suite) Joins(workers int, times map[string]time.Duration, not []string) {
	s.helper.in, s.workers[Helper], s.helper.times, s.helper.not = true, workers, times, map[string]bool{}
	for _, n := range not {
		s.helper.not[n] = true
	}
}

// Torn: on the helper something failed when a test left to the main run did not need it any more (R-10).
func (s *Suite) Torn() { s.helper.torn = true }

// Void: nothing of what the helper did counts, because its code was not that of the main run (R-9).
func (s *Suite) Void() { s.helper.void = true }

// Over: the helper has ended with a code.
func (s *Suite) Over(code int) {
	if !s.helper.out {
		s.helper.out, s.helper.code = true, code
	}
}

// Lost: the helper was ended from here, or its machine does not answer. Nobody knows what it would have
// said on tearing down, so nothing of what it did counts (R-10).
func (s *Suite) Lost() {
	if !s.helper.out {
		s.helper.out, s.helper.stopped = true, true
	}
}

// Helping says whether there is a helper that has not ended.
func (s *Suite) Helping() bool { return s.helper.in && !s.helper.out }

// Helped says whether the helper took part: with one that ran nothing, the suite ran whole.
func (s *Suite) Helped() bool {
	return slices.ContainsFunc(slices.Collect(maps.Values(s.files)), func(f *file) bool { return f.owner == Helper })
}

// Grace is how long the helper is given once the main run has ended: what the files it has in hand
// usually take, and no less than what it would take to run all of its files here, which is what it
// costs to end it (R-11).
func (s *Suite) Grace() time.Duration {
	r, sum, again := s.limits.Least, time.Duration(0), time.Duration(0)
	for _, f := range s.files {
		if f.owner == Helper {
			again += f.took(Helper)
		}
	}
	r = max(r, again/time.Duration(max(1, s.workers[Main])))
	for n, f := range s.files {
		if f.owner != Helper || f.all(Helper) {
			continue
		}
		t, ok := s.helper.times[n]
		if !ok {
			t, ok = s.known.Times[n]
		}
		if !ok {
			return max(r, s.limits.Hands)
		}
		r, sum = max(r, t), sum+t
	}
	return max(r, sum/time.Duration(max(1, s.workers[Helper])))
}

// trusted says whether the helper as a whole can be believed: what fails on being torn down is put by
// pytest on the last test, and not on the one that caused it (R-10).
func (s *Suite) trusted() bool {
	h := &s.helper
	if h.void || h.torn || h.stopped {
		return false
	}
	failed := false
	for _, f := range s.files {
		for _, t := range f.results[Helper] {
			if t.How == Broken {
				return false
			}
			failed = failed || t.How == Failed
		}
	}
	return h.code == 0 || h.code == 1 && failed
}

// good says whether the result of the helper counts for a file: all its tests ended well, and the ones
// that were skipped are those that are skipped where the main run is (R-10).
func (s *Suite) good(n string, f *file) bool {
	if f.owner != Helper || !f.all(Helper) {
		return false
	}
	for _, t := range f.results[Helper] {
		if t.How.bad() {
			return false
		}
	}
	skips := f.skips(Helper)
	return skips == "" && !s.known.Ran || s.known.Ran && skips == s.known.Skips[n]
}

// Pending are the files with no result that counts, once both runs are over (R-10). If anything has been
// asked for with this, it is what the repeat runs.
func (s *Suite) Pending() []string {
	s.pending = map[string]bool{}
	trusted := s.trusted()
	var r []string
	for _, n := range s.order {
		if f := s.files[n]; !f.all(Main) && !(trusted && s.good(n, f)) {
			s.pending[n] = true
			r = append(r, n)
		}
	}
	return r
}

// counts is the run whose result of a file is the good one.
func (s *Suite) counts(n string, f *file) Side {
	switch {
	case s.pending[n]:
		return Again
	case f.all(Main):
		return Main
	}
	return Helper
}

// Complete says whether each test has a result that counts (R-13).
func (s *Suite) Complete() bool {
	for n, f := range s.files {
		if !f.all(s.counts(n, f)) {
			return false
		}
	}
	return true
}

// Tally is how many tests ended in each way.
type Tally struct {
	Passed  int `json:"passed"`
	Failed  int `json:"failed"`
	Skipped int `json:"skipped"` // also the ones that failed as expected, as pytest's summary is read
}

func (t *Tally) add(h How) {
	switch h {
	case Passed:
		t.Passed++
	case Skipped, Expected:
		t.Skipped++
	default:
		t.Failed++
	}
}

func (t Tally) Plus(o Tally) Tally {
	return Tally{t.Passed + o.Passed, t.Failed + o.Failed, t.Skipped + o.Skipped}
}

// Result is what came out of a suite.
type Result struct {
	Main     Tally    `json:"main"`   // what counts of the machine of the main run, the repeat included
	Helper   Tally    `json:"helper"` // and of the other one
	Repeated []string `json:"repeated,omitempty"`
	Better   []string `json:"better,omitempty"` // they failed on the helper and passed in the repeat (R-15)
	Learnt   []Learnt `json:"learnt,omitempty"`
	Skips    bool     `json:"skips,omitempty"` // what each file skipped is known for the machine of the main run
}

// Learnt is what a file says of the machine it ran on (R-14).
type Learnt struct {
	File   string        `json:"file"`
	Helper bool          `json:"helper,omitempty"`
	Took   time.Duration `json:"took"`
	Skips  string        `json:"skips,omitempty"`
}

// Result adds up what counts.
func (s *Suite) Result() (r Result) {
	for _, n := range s.order {
		f := s.files[n]
		side := s.counts(n, f)
		if s.pending[n] {
			r.Repeated = append(r.Repeated, n)
			if s.worse(f) {
				r.Better = append(r.Better, n)
			}
		}
		for _, t := range f.results[side] {
			if side == Helper {
				r.Helper.add(t.How)
			} else {
				r.Main.add(t.How)
			}
		}
		if f.all(side) {
			r.Learnt = append(r.Learnt, Learnt{File: n, Helper: side == Helper, Took: f.took(side), Skips: f.skips(side)})
		}
	}
	r.Skips = len(s.order) > 0 && len(r.Learnt) == len(s.order)
	return r
}

// worse says whether a file failed on the helper by itself and passed in the repeat. With other code, it
// says nothing of its machine.
func (s *Suite) worse(f *file) bool {
	if s.helper.void {
		return false
	}
	bad := func(side Side) bool {
		for _, t := range f.results[side] {
			if t.How.bad() {
				return true
			}
		}
		return false
	}
	return bad(Helper) && f.all(Again) && !bad(Again)
}
