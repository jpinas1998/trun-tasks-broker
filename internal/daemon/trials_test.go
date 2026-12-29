package daemon

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"trun/internal/config"
	"trun/internal/plan"
	"trun/internal/remote"
)

func asksFor(runners ...string) *plan.Job {
	t := &plan.Job{Project: "p", Setting: "s", Around: "a"}
	for _, r := range runners {
		t.Needs = append(t.Needs, plan.Need{Recipe: "r", Runner: r})
	}
	return t
}

func (s *knowledge) says(runner string) kept {
	for _, k := range s.Recipes {
		if k.Runner == runner {
			return k
		}
	}
	return kept{}
}

// 0007, R-10 and R-13 to R-15: how a recipe is left after each way a trial can end.
func TestTried(t *testing.T) {
	now := time.Now()
	check := func(loads, missing string) *remote.End {
		return &remote.End{Commit: "c1", Tried: []remote.Tried{{Need: plan.Need{Recipe: "r", Runner: "pytest"}, Loads: loads, Missing: missing, Cause: "why"}}}
	}
	for name, c := range map[string]struct {
		end     *remote.End
		how     string
		runner  string
		state   string
		expires time.Duration
	}{
		"it loads":                       {check(remote.LoadsAll, ""), "", "pytest", plan.Prepared, 0},
		"only some files do not":         {check(remote.LoadsSome, ""), "", "pytest", plan.Prepared, 0},
		"nothing loads":                  {check(remote.LoadsNone, ""), "", "pytest", plan.Unchecked, 0},
		"its time ran out":               {check(remote.NotKnown, ""), "", "pytest", plan.Unchecked, 0},
		"a program nobody announces":     {check(remote.LoadsNone, "make-it"), "", "pytest", plan.Broken, checkAgain},
		"a script has no check":          {&remote.End{Commit: "c1"}, "", "pytest", plan.Prepared, 0},
		"it does not install":            {&remote.End{Stage: remote.StageDeps, Recipe: "r", Code: 3, Output: []byte("no network\n")}, "", "", plan.Broken, installAgain},
		"it lacks its Python":            {&remote.End{Stage: remote.StageMissing, Recipe: "r", Missing: "python3.14"}, "", "", plan.Broken, 0},
		"it takes too long":              {nil, trialLate, "", plan.Broken, installAgain},
		"somebody cancelled it":          {nil, trialCancelled, "", plan.Cancelled, installAgain},
		"cut off: nothing is known":      {nil, "", "", "", 0},
		"the copy failed: the job goes":  {&remote.End{Stage: remote.StageCopy}, "", "pytest", plan.Unchecked, installAgain},
		"it does not find what there is": {&remote.End{Stage: remote.StageDeps, Recipe: "r", Code: 127, Missing: "python", Output: []byte("sh: python: not found\n")}, "", "", plan.Broken, installAgain},
		"nor does the check":             {check(remote.LoadsNone, "python"), "", "pytest", plan.Broken, checkAgain},
	} {
		s := &knowledge{}
		s.tried(asksFor("pytest"), c.end, c.how, now)
		s.notMissing(map[string]string{"python": "3.12"}, now)
		k := s.says(c.runner)
		if k.State != c.state || c.state != "" && (k.Project != "p" || k.Setting != "s") {
			t.Errorf("%s: %+v", name, k)
		}
		if c.expires == 0 && !k.Expires.IsZero() || c.expires > 0 && !k.Expires.Equal(now.Add(c.expires)) {
			t.Errorf("%s: it expires %s", name, k.Expires)
		}
	}
}

// 0007, R-10 and R-14: that no copy can be made does not erase what is known of the other runners,
// nor that what is installed is no good.
func TestTriedWithoutCopy(t *testing.T) {
	now := time.Now()
	s := &knowledge{}
	broken := &remote.End{Commit: "c1", Tried: []remote.Tried{{Need: plan.Need{Recipe: "r", Runner: "django"}, Loads: remote.LoadsNone, Missing: "make-it"}}}
	s.tried(asksFor("django"), broken, "", now)
	s.tried(asksFor("pytest", "django"), &remote.End{Stage: remote.StageCopy}, "", now)
	if a, b := s.says("django"), s.says("pytest"); a.State != plan.Broken || b.State != plan.Unchecked || len(s.Recipes) != 2 {
		t.Errorf("%+v", s.Recipes)
	}
	later := now.Add(checkAgain + time.Minute)
	s.tried(asksFor("django"), &remote.End{Stage: remote.StageCopy}, "", later)
	if k := s.says("django"); k.State != plan.Unchecked || !s.fromScratch(asksFor("django")) {
		t.Errorf("what expired is looked at again, and installed from scratch: %+v", k)
	}
	if s.tried(asksFor("django"), &remote.End{Commit: "c2"}, "", later); s.says("django").State != plan.Prepared || s.fromScratch(asksFor("django")) {
		t.Errorf("%+v", s.Recipes)
	}
}

// 0007, R-11: a trial is stopped once, and what is not a trial is left alone.
func TestStopTrial(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	trial, job := plan.Key{Origin: "a", ID: 1}, plan.Key{Origin: "a", ID: 2}
	d := &Daemon{reg: &logFile{path: config.Path("daemon.log")}, guests: map[plan.Key]*guest{trial: {stop: make(chan struct{})}, job: {}}}
	for range 2 {
		if !d.cancelTrial("a", 1) {
			t.Error("it is there")
		}
	}
	select {
	case <-d.guests[trial].stop:
	default:
		t.Error("it goes on")
	}
	if d.cancelTrial("a", 2) || d.cancelTrial("b", 1) {
		t.Error("that is not a trial of that machine")
	}
}

// 0007, R-14, R-15 and R-17: what the jobs say afterwards.
func TestLearnsRecipes(t *testing.T) {
	now := time.Now()
	needs := asksFor("pytest").Needs
	nothing := &remote.End{Commit: "c1", Tried: []remote.Tried{{Need: needs[0], Loads: remote.LoadsNone, Cause: "KeyError"}}}
	s := &knowledge{}
	s.tried(asksFor("pytest"), nothing, "", now)
	s.learnRecipes(Learned{Project: "p", Loaded: &Loaded{Needs: needs, Commit: "c2"}}, now)
	if s.says("pytest").State != plan.Unchecked {
		t.Error("with other code it says nothing")
	}
	s.learnRecipes(Learned{Project: "p", Loaded: &Loaded{Needs: needs, Commit: "c1"}}, now)
	if k := s.says("pytest"); k.State != plan.Broken || k.Cause != "KeyError" || !k.Expires.Equal(now.Add(checkAgain)) {
		t.Errorf("%+v", k)
	}
	late := &knowledge{}
	late.tried(asksFor("pytest"), &remote.End{Commit: "c1", Tried: []remote.Tried{{Need: needs[0], Loads: remote.NotKnown}}}, "", now)
	late.learnRecipes(Learned{Project: "p", Loaded: &Loaded{Needs: needs, Commit: "c1"}}, now)
	if k := late.says("pytest"); k.State != plan.Unchecked || k.Cause == "" {
		t.Errorf("without time to check it, it is not known whether it loads there: %+v", k)
	}
	s.learnRecipes(Learned{Project: "p", Good: true, Needs: needs, Setting: "s", Around: "a"}, now)
	if s.says("pytest").State != plan.Prepared || len(s.Recipes) != 1 {
		t.Errorf("one that passes says more than any check: %+v", s.Recipes)
	}
	loads := func(fingerprint string) string {
		s.learnRecipes(Learned{Project: "p", Fingerprint: fingerprint, Needs: needs, Setting: "s", Around: "a", LoadsNothing: "it loads nothing"}, now)
		return s.says("pytest").State
	}
	for range 2 {
		if loads("one") != plan.Prepared {
			t.Error("the same command twice is about that command")
		}
	}
	if loads("two") != plan.Broken {
		t.Error("two different ones in a row leave the runner broken")
	}
	x := asksFor("pytest")
	if state, _ := x.Stage(&plan.Machine{ByRecipe: true, Recipes: []plan.Ready{s.says("pytest").Ready}}, now); state != plan.Broken {
		t.Errorf("and it holds for the next job: %q", state)
	}
	s.learnRecipes(Learned{Project: "p", NotInstalled: &NotInstalled{Ready: plan.Ready{Recipe: "r"}, Code: 7, Output: []byte("x\nno network\n")}}, now)
	if x := s.outputOf("p", needs); x == nil || x.Code != 7 || x.Cause != "no network" || len(s.Recipes) != 1 {
		t.Errorf("%+v", s.Recipes)
	}
	if !s.fromScratch(asksFor("pytest")) || s.fromScratch(&plan.Job{Project: "other", Needs: needs}) {
		t.Error("something broken is installed from scratch")
	}
	// It is told until it is tried again, also once what was missing is there (R-15).
	d := &Daemon{knowledge: s, local: &plan.Machine{Capabilities: map[string]string{"uv": "0.9"}}}
	told := func(at time.Time) plan.Ready {
		if rs := d.recipes(at); len(rs) == 1 {
			return rs[0]
		}
		return plan.Ready{}
	}
	if r := told(now); r.State != plan.Broken || r.Again || strings.Join(r.Runners, " ") != "pytest" {
		t.Errorf("of whom it is: %+v", r)
	}
	r := told(now.Add(2 * installAgain))
	if state, _ := x.Stage(&plan.Machine{ByRecipe: true, Recipes: []plan.Ready{r}}, now); r.State != plan.Broken || !r.Again || state != "" {
		t.Errorf("it is told, and it stops nobody: %+v, %q", r, state)
	}
	d.knowledge.put(notInstalled(kept{Ready: plan.Ready{Project: "p", Recipe: "r", Runners: []string{"tsc"}, When: now}}, &remote.End{Missing: "uv"}, now))
	if r := told(now); !r.Again || strings.Join(r.Runners, " ") != "pytest tsc" {
		t.Errorf("uv is there now: %+v", r)
	}
	s.tryRecipes("p", now)
	if len(s.Recipes) != 1 || !now.After(s.Recipes[0].Expires) || !s.fromScratch(asksFor("pytest")) {
		t.Errorf("\"Try again\" makes it expire, and it is still installed from scratch: %+v", s.Recipes)
	}
	if s.forgetRecipes(now.Add(checkAgain)); len(s.Recipes) != 0 {
		t.Error("what expired long ago is forgotten")
	}
	for i := range maxRecipes + 5 {
		s.put(kept{Ready: plan.Ready{Project: "p", Recipe: fmt.Sprint(i), State: plan.Prepared, When: now.Add(time.Duration(i))}})
	}
	if s.forgetRecipes(now); len(s.Recipes) != maxRecipes || s.Recipes[0].Recipe != "5" {
		t.Errorf("the oldest ones go: %d", len(s.Recipes))
	}
}
