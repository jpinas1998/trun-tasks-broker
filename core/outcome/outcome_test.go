package outcome

import (
	"os"
	"slices"
	"testing"
)

// The outputs in testdata are real: pytest 9.2, Django 5.2, Vitest 5.1, Jest 30.5 and the unittest of Python 3.14.
func TestParse(t *testing.T) {
	py := []Failure{{"test_a.py", 7, "test_fails", "assert -1 == 3"}, {"test_a.py", 10, "TestThings::test_blows_up", "ValueError: odd value"}}
	django := []Failure{{"store/tests/test_price.py", 45, "Setup.setUpClass", "RuntimeError: no store"},
		{"store/tests/test_price.py", 30, "Price.test_blows_up", "ValueError: odd price"},
		{"store/tests/test_price.py", 16, "Price.test_fails", "AssertionError: 121 != 100"},
		{"store/tests/test_price.py", 19, "Price.test_list", "AssertionError: Lists differ: [1, 2] != [1, 3]"},
		{"store/tests/test_price.py", 24, "Price.test_per_country (country='FR')", "AssertionError: 'FR' != 'ES'"}}
	cases := []struct {
		cardFile, runner string
		ok, bad, om      int
		failures         []Failure
	}{
		{"pytest_failures", "pytest", 2, 2, 1, py},
		{"pytest_q_xdist", "pytest", 2, 2, 1, py},
		{"pytest_short", "pytest", 2, 2, 1, py},
		{"pytest_zero", "pytest", 0, 0, 0, nil},
		{"vitest_failures", "vitest", 1, 1, 1, []Failure{{"a.test.ts", 5, "sums > bad", "AssertionError: expected 2 to be 3 // Object.is equality"}}},
		{"vitest_zero", "vitest", 0, 0, 0, nil},
		{"vitest_filtered", "vitest", 0, 0, 3, nil},
		{"jest_failures", "jest", 2, 1, 1, []Failure{{"a.test.js", 4, "sums › bad", "expect(received).toBe(expected) // Object.is equality"}}},
		{"jest_zero", "jest", 0, 0, 0, nil},
		{"jest_filtered", "jest", 0, 0, 4, nil},
		{"django_failures", "django", 1, 5, 2, django},
		{"django_parallel", "django", 2, 5, 2, django},
		{"django_ok", "django", 1, 0, 0, nil},
		{"django_zero", "django", 0, 0, 0, nil},
		{"pytest_not_loaded", "pytest", 0, 1, 0, []Failure{{"test_bad.py", 1, "", "ModuleNotFoundError: No module named 'not_there'"}}},
		{"vitest_not_loaded", "vitest", 1, 0, 0, []Failure{{"bad.test.ts", 1, "", "Error: Cannot find module './not-there' imported from /project/bad.test.ts"}}},
		{"jest_not_loaded", "jest", 1, 0, 0, []Failure{{"jt/bad.test.js", 0, "Test suite failed to run", "Cannot find module './not-there' from 'bad.test.js'"}}},
		{"django_not_loaded", "django", 0, 1, 0, []Failure{{"store/tests/broken_test.py", 1, "", "ModuleNotFoundError: No module named 'not_there'"}}},
	}
	// 0016, CA-9: on its own it is known by its command; without it, it is one more of Django.
	own, err := os.ReadFile("testdata/unittest_failures.txt")
	if err != nil {
		t.Fatal(err)
	}
	want := []Failure{{"tests/test_price.py", 12, "Price.test_broken", "RuntimeError: no store"}, {"tests/test_price.py", 9, "Price.test_bad", "AssertionError: 2 != 3"}}
	for _, runner := range []string{"unittest", ""} {
		r := Parse(runner, string(own))
		if r == nil || r.Runner != map[string]string{"unittest": "unittest", "": "django"}[runner] || r.OK != 1 || r.Failed != 2 || r.Skipped != 1 || !slices.Equal(r.Failures, want) {
			t.Errorf("unittest (%q): %+v", runner, r)
		}
	}
	for _, c := range cases {
		b, err := os.ReadFile("testdata/" + c.cardFile + ".txt")
		if err != nil {
			t.Fatal(err)
		}
		for _, runner := range []string{c.runner, ""} {
			r := Parse(runner, string(b))
			if r == nil {
				t.Errorf("%s (%q): no summary", c.cardFile, runner)
				continue
			}
			if r.Runner != c.runner || r.OK != c.ok || r.Failed != c.bad || r.Skipped != c.om {
				t.Errorf("%s (%q): %+v", c.cardFile, runner, *r)
			}
			if r.Zero() != (c.ok+c.bad == 0) || len(r.Failures) != len(c.failures) {
				t.Errorf("%s (%q): zero=%v failures=%+v", c.cardFile, runner, r.Zero(), r.Failures)
				continue
			}
			for i := range c.failures {
				if r.Failures[i] != c.failures[i] {
					t.Errorf("%s: failure %d = %+v, expected %+v", c.cardFile, i, r.Failures[i], c.failures[i])
				}
			}
		}
	}
	b, _ := os.ReadFile("testdata/django_does_not_start.txt")
	for _, s := range []string{string(b), "Ran 3 tests in 0.1s\n"} {
		if r := Parse("django", s); r != nil {
			t.Errorf("Django never gave its summary: %+v", *r)
		}
	}
	// With another version of Python on the other machine, the same test has to have the same
	// name.
	for _, x := range []string{"test_a (app.tests.Case)", "test_a (app.tests.Case.test_a)"} {
		s := "=====\nFAIL: " + x + "\n-----\nTraceback (most recent call last):\n  File \"/x/app/tests.py\", line 3, in test_a\nAssertionError: a\n\n-----\nRan 1 test in 0.1s\n\nFAILED (failures=1)\n"
		if r := Parse("django", s); r == nil || len(r.Failures) != 1 || r.Failures[0] != (Failure{"app/tests.py", 3, "Case.test_a", "AssertionError: a"}) {
			t.Errorf("%s: %+v", x, r)
		}
	}
	for _, s := range []string{"", "hello\n", "pytest 9.2.0\n", "test_a.py::test_ok\n\n5 tests collected in 0.01s\n"} {
		if r := Parse("pytest", s); r != nil {
			t.Errorf("%q should give no summary: %+v", s, *r)
		}
	}
}

// 0007, R-17: which files did not load, and whether anything did.
func TestNotLoaded(t *testing.T) {
	for file, c := range map[string]struct {
		n       int
		nothing bool
	}{
		"pytest_not_loaded": {1, true}, "vitest_not_loaded": {1, false}, "jest_not_loaded": {1, false}, "django_not_loaded": {1, true},
		"pytest_failures": {0, false}, "vitest_failures": {0, false}, "jest_failures": {0, false}, "django_failures": {0, false},
		"pytest_zero": {0, true}, "vitest_filtered": {0, false},
	} {
		b, err := os.ReadFile("testdata/" + file + ".txt")
		if err != nil {
			t.Fatal(err)
		}
		if r := Parse("", string(b)); len(r.NotLoaded()) != c.n || r.LoadsNothing() != c.nothing {
			t.Errorf("%s: %+v, nothing: %v", file, r.NotLoaded(), r.LoadsNothing())
		}
	}
}
