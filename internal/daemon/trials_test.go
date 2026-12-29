package daemon

import (
	"fmt"
	"testing"
	"time"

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
		"the copy failed: nothing known": {&remote.End{Stage: remote.StageCopy}, "", "", "", 0},
	} {
		s := &knowledge{}
		s.tried(asksFor("pytest"), c.end, c.how, now)
		k := s.says(c.runner)
		if k.State != c.state || c.state != "" && (k.Project != "p" || k.Setting != "s") {
			t.Errorf("%s: %+v", name, k)
		}
		if c.expires == 0 && !k.Expires.IsZero() || c.expires > 0 && !k.Expires.Equal(now.Add(c.expires)) {
			t.Errorf("%s: it expires %s", name, k.Expires)
		}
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
	s.learnRecipes(Learned{Project: "p", Good: true, Needs: needs, Setting: "s"}, now)
	if s.says("pytest").State != plan.Prepared || len(s.Recipes) != 1 {
		t.Errorf("one that passes says more than any check: %+v", s.Recipes)
	}
	loads := func(fingerprint string) string {
		s.learnRecipes(Learned{Project: "p", Fingerprint: fingerprint, Needs: needs, LoadsNothing: "it loads nothing"}, now)
		return s.says("pytest").State
	}
	if loads("one") != plan.Prepared || loads("one") != plan.Prepared {
		t.Error("the same command twice is about that command")
	}
	if loads("two") != plan.Broken {
		t.Error("two different ones in a row leave the runner broken")
	}
	s.learnRecipes(Learned{Project: "p", NotInstalled: &NotInstalled{Ready: plan.Ready{Recipe: "r"}, Code: 7, Output: []byte("x\nno network\n")}}, now)
	if x := s.outputOf("p", needs); x == nil || x.Code != 7 || x.Cause != "no network" || len(s.Recipes) != 1 {
		t.Errorf("%+v", s.Recipes)
	}
	if !s.fromScratch(asksFor("pytest")) || s.fromScratch(&plan.Job{Project: "other", Needs: needs}) {
		t.Error("something broken is installed from scratch")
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
