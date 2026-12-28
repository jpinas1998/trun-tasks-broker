package outcome

import (
	"os"
	"testing"
)

// The outputs in testdata are real: pytest 9.2, Django 5.2, Vitest 5.1 and Jest 30.5.
func TestAnalizar(t *testing.T) {
	py := []Failure{{"test_a.py", 7, "test_falla", "assert -1 == 3"}, {"test_a.py", 10, "TestCosas::test_revienta", "ValueError: valor raro"}}
	dj := []Failure{{"tienda/pruebas/test_precio.py", 45, "Montaje.setUpClass", "RuntimeError: sin tienda"},
		{"tienda/pruebas/test_precio.py", 30, "Precio.test_revienta", "ValueError: precio raro"},
		{"tienda/pruebas/test_precio.py", 16, "Precio.test_falla", "AssertionError: 121 != 100"},
		{"tienda/pruebas/test_precio.py", 19, "Precio.test_lista", "AssertionError: Lists differ: [1, 2] != [1, 3]"},
		{"tienda/pruebas/test_precio.py", 24, "Precio.test_por_pais (pais='FR')", "AssertionError: 'FR' != 'ES'"}}
	cases := []struct {
		cardFile, runner string
		ok, bad, om      int
		failures         []Failure
	}{
		{"pytest_fallos", "pytest", 2, 2, 1, py},
		{"pytest_q_xdist", "pytest", 2, 2, 1, py},
		{"pytest_short", "pytest", 2, 2, 1, py},
		{"pytest_cero", "pytest", 0, 0, 0, nil},
		{"vitest_fallos", "vitest", 1, 1, 1, []Failure{{"a.test.ts", 5, "sumas > mal", "AssertionError: expected 2 to be 3 // Object.is equality"}}},
		{"vitest_cero", "vitest", 0, 0, 0, nil},
		{"vitest_filtrado", "vitest", 0, 0, 3, nil},
		{"jest_fallos", "jest", 2, 1, 1, []Failure{{"a.test.js", 4, "sumas › mal", "expect(received).toBe(expected) // Object.is equality"}}},
		{"jest_cero", "jest", 0, 0, 0, nil},
		{"jest_filtrado", "jest", 0, 0, 4, nil},
		{"django_fallos", "django", 1, 5, 2, dj},
		{"django_paralelo", "django", 2, 5, 2, dj},
		{"django_ok", "django", 1, 0, 0, nil},
		{"django_cero", "django", 0, 0, 0, nil},
		{"django_sin_cargar", "django", 0, 1, 0, []Failure{{"tienda/pruebas/roto_test.py", 1, "", "ModuleNotFoundError: No module named 'no_existe'"}}},
	}
	for _, c := range cases {
		b, err := os.ReadFile("testdata/" + c.cardFile + ".txt")
		if err != nil {
			t.Fatal(err)
		}
		for _, runner := range []string{c.runner, ""} {
			r := Parse(runner, string(b))
			if r == nil {
				t.Errorf("%s (%q): sin resumen", c.cardFile, runner)
				continue
			}
			if r.Runner != c.runner || r.OK != c.ok || r.Failed != c.bad || r.Skipped != c.om {
				t.Errorf("%s (%q): %+v", c.cardFile, runner, *r)
			}
			if r.Zero() != (c.ok+c.bad == 0) || len(r.Failures) != len(c.failures) {
				t.Errorf("%s (%q): cero=%v fallos=%+v", c.cardFile, runner, r.Zero(), r.Failures)
				continue
			}
			for i := range c.failures {
				if r.Failures[i] != c.failures[i] {
					t.Errorf("%s: fallo %d = %+v, esperado %+v", c.cardFile, i, r.Failures[i], c.failures[i])
				}
			}
		}
	}
	b, _ := os.ReadFile("testdata/django_ni_arranca.txt")
	for _, s := range []string{string(b), "Ran 3 tests in 0.1s\n"} {
		if r := Parse("django", s); r != nil {
			t.Errorf("Django no llegó a dar su resumen: %+v", *r)
		}
	}
	// With another version of Python on the other machine, the same test has to have the same
	// name.
	for _, x := range []string{"test_a (app.pruebas.Caso)", "test_a (app.pruebas.Caso.test_a)"} {
		s := "=====\nFAIL: " + x + "\n-----\nTraceback (most recent call last):\n  File \"/x/app/pruebas.py\", line 3, in test_a\nAssertionError: a\n\n-----\nRan 1 test in 0.1s\n\nFAILED (failures=1)\n"
		if r := Parse("django", s); r == nil || len(r.Failures) != 1 || r.Failures[0] != (Failure{"app/pruebas.py", 3, "Caso.test_a", "AssertionError: a"}) {
			t.Errorf("%s: %+v", x, r)
		}
	}
	for _, s := range []string{"", "hola\n", "pytest 9.2.0\n", "test_a.py::test_ok\n\n5 tests collected in 0.01s\n"} {
		if r := Parse("pytest", s); r != nil {
			t.Errorf("%q no debería dar resumen: %+v", s, *r)
		}
	}
}
