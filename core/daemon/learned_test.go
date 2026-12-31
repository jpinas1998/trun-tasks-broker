package daemon

import (
	"testing"
	"time"

	"trun/core/history"
	"trun/core/plan"
)

func TestKnows(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	now := time.Now()
	s := readKnown()
	p := &Request{Project: "web", Fingerprint: "h1", Runner: "pytest"}
	if s.trial(p).Past {
		t.Error("after the first run nothing has happened")
	}
	s.note(Learned{Project: "web", Fingerprint: "h1", Runner: "pytest", Good: true, Skipped: 3}, now)
	if e := s.trial(p); !e.Past || e.Skipped != 3 {
		t.Errorf("%+v", e)
	}
	other := &Request{Project: "web", Fingerprint: "h2", Runner: "pytest"}
	if s.trial(other).Past {
		t.Error("another command of the same runner has had no first run")
	}
	// Others passing says nothing about this one, nor does the whole suite.
	s.note(Learned{Project: "web", Fingerprint: "h3", Runner: "pytest", Good: true}, now)
	if s.trial(other).Past || s.trial(&Request{Project: "api", Fingerprint: "h1", Runner: "pytest"}).Past {
		t.Error("only that command in that project counts")
	}
	// The one for a single command does not touch what is known about the others, and several
	// fit.
	for _, h := range []string{"x1", "x2", "x1"} {
		s.note(Learned{Project: "web", Fingerprint: h, Runner: "pytest", Mark: &plan.Mark{Project: "web", Fingerprint: h, Only: true, Runner: "pytest"}}, now)
	}
	if !s.trial(p).Past || len(s.Marks) != 2 {
		t.Errorf("%+v", s.Marks)
	}
	// What is missing says nothing of what passed there.
	s.note(Learned{Project: "api", Fingerprint: "y1", Runner: "vite", Good: true}, now)
	s.note(Learned{Project: "api", Runner: "vite", Mark: &plan.Mark{Project: "api", Runner: "vite", Missing: "vite"}}, now)
	if !s.trial(&Request{Project: "api", Fingerprint: "y1"}).Past {
		t.Error("a program that is missing forgets what passed")
	}
	s.tryIt("api")
	// A mark deletes what was known about that runner, expires in a day and is stored on disk.
	s.note(Learned{Project: "web", Runner: "pytest", Mark: &plan.Mark{Project: "web", Runner: "pytest", Reason: "it fails"}}, now)
	s.note(Learned{Project: "web", Mark: &plan.Mark{Project: "web", Missing: "flutter", Reason: "it does not have flutter"}}, now)
	if s.trial(p).Past {
		t.Error("after a mark, the next one counts as the first")
	}
	if err := s.save(now); err != nil {
		t.Fatal(err)
	}
	if s = readKnown(); len(s.Marks) != 2 {
		t.Fatalf("%+v", s.Marks)
	}
	if err := s.save(now.Add(25 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	if len(s.Marks) != 1 || s.Marks[0].Missing != "flutter" {
		t.Errorf("after a day only what is missing remains: %+v", s.Marks)
	}
	s.note(Learned{Project: "web", Mark: &plan.Mark{Project: "web", Reason: "the dependencies do not install"}}, now)
	s.note(Learned{Project: "web", DidInstall: true}, now)
	if len(s.Marks) != 1 || s.Marks[0].Missing != "flutter" {
		t.Errorf("if they install, it is no longer marked for that: %+v", s.Marks)
	}
	s.tryIt("web")
	if len(s.Marks) != 0 {
		t.Error("\"Try again\" removes the marks of the project")
	}
	// Nobody knows when something machines do not announce shows up: the mark lasts a day, or
	// until a command that uses it passes there.
	add := func() {
		s.note(Learned{Project: "web", Mark: &plan.Mark{Project: "web", Missing: "cargo-nextest"}}, now)
	}
	if add(); len(s.marks(now)) != 1 || len(s.marks(now.Add(25*time.Hour))) != 0 {
		t.Errorf("%+v", s.Marks)
	}
	s.note(Learned{Project: "web", Fingerprint: "h9", Good: true, Uses: []string{"cargo"}}, now)
	if len(s.Marks) != 1 {
		t.Error("that command did not use it")
	}
	s.note(Learned{Project: "web", Fingerprint: "h9", Good: true, Uses: []string{"cargo", "cargo-nextest"}}, now)
	if len(s.Marks) != 0 {
		t.Error("if it already works there, the mark is not needed")
	}
	// The one for some tests goes away if that same command passes, even with another lockfile.
	s.note(Learned{Project: "web", Runner: "pytest", Mark: &plan.Mark{Project: "web", Runner: "pytest", Fingerprint: "h1"}}, now)
	if s.note(Learned{Project: "web", Runner: "pytest", Fingerprint: "h2", Good: true}, now); len(s.Marks) != 1 {
		t.Error("another command passing does not remove it")
	}
	if s.note(Learned{Project: "web", Runner: "pytest", Fingerprint: "h1", Good: true}, now); len(s.Marks) != 0 {
		t.Error("that command passes now")
	}
	// Repeating the same mark does not duplicate it.
	for range 3 {
		s.note(Learned{Project: "web", Runner: "pytest", Mark: &plan.Mark{Project: "web", Runner: "pytest"}}, now)
	}
	if len(s.Marks) != 1 {
		t.Errorf("%d equal marks", len(s.Marks))
	}
	// It does not grow for ever.
	for i := range maxPast + 50 {
		s.note(Learned{Project: "p", Runner: "x", Fingerprint: time.Duration(i).String(), Good: true}, now.Add(time.Duration(i)))
	}
	if err := s.save(now); err != nil || len(s.PastOnes) != maxPast {
		t.Errorf("%d remembered, %v", len(s.PastOnes), err)
	}
	if !s.trial(&Request{Project: "p", Runner: "x", Fingerprint: time.Duration(maxPast + 49).String()}).Past {
		t.Error("it has to forget the old ones, not the new ones")
	}
}

// 0015, R-18: who helped is what the client says at the end, but if the job was stopped it does not know.
func TestRecordHelp(t *testing.T) {
	for state, still := range map[string]bool{"ok": false, "failed": false, "cancelled": true, "timeout": true} {
		r := history.Job{Help: &history.Help{Key: "b"}}
		Msg{State: state, Job: &history.Job{Machine: "a"}}.Record(&r)
		if (r.Help != nil) != still {
			t.Errorf("%s: %+v", state, r.Help)
		}
	}
}
