package recipe

import (
	"path/filepath"
	"strings"
	"testing"

	"trun/core/profile"
)

// R-13: what is run to know whether a recipe is any good, runner by runner.
func TestChecks(t *testing.T) {
	d := project(t, map[string]string{"requirements.txt": "", "package-lock.json": "", "package.json": `{"scripts":{"test":"vitest run --coverage"}}`, "app/pubspec.lock": "", "tsconfig.json": `{"compilerOptions":{"noEmit": true}}`})
	for cmd, q := range map[string]string{
		"pytest -q -x tests/a.py":         "pytest: pytest tests/a.py --collect-only -q",
		".venv/bin/python -m pytest -vv":  "pytest: .venv/bin/python -m pytest --collect-only -q",
		"uv run pytest -k 'a -x' -n auto": "pytest: uv run pytest -k 'a -x' --collect-only -q",
		"pytest -n4 --dist loadfile --cov=app --cov-report xml --junitxml=r.xml -m slow -c a.ini --tb short --durations=5 -rA -p no:cacheprovider": "pytest: pytest -m slow -c a.ini -p no:cacheprovider --collect-only -q",
		"pytest --cov app":  "pytest: pytest --collect-only -q",
		"timeout 60 pytest": "pytest: pytest --collect-only -q",
		"python manage.py test apps.web --parallel 4 --settings=config.tests --pythonpath src": "django: python manage.py check --settings=config.tests --pythonpath src",
		"python manage.py migrate":                 "",
		"venv/bin/python -m unittest -v app.tests": "unittest: venv/bin/python -m unittest --help",
		"npm test":                                        "vitest: vitest --version",
		"npx playwright test a.spec.ts":                   "playwright: npx playwright --version",
		"tsc --noEmit":                                    "tsc: tsc --version",
		"node x.js":                                       "",
		"cd app && fvm flutter test --no-pub":             "flutter: app$ fvm flutter --version",
		"fvm exec sh -c 'cd app && flutter test'":         "flutter: app$ fvm flutter --version",
		"cd app && fvm dart analyze":                      "dart: app$ fvm dart --version",
		"node --no-warnings node_modules/.bin/eslint src": "eslint: node --no-warnings node_modules/.bin/eslint --version",
		"cd app && flutter test && cd .. && jest":         "flutter: app$ flutter --version | jest: jest --version",
	} {
		argv := []string{"bash", "-c", cmd}
		rs := of(d, "", argv...)
		var got []string
		for _, c := range Checks(rs, argv, d, d, nil) {
			x := c.Runner + ": "
			if c.Dir != "." {
				x += c.Dir + "$ "
			}
			got = append(got, x+strings.ReplaceAll(strings.Join(c.Argv, " "), "a -x", "'a -x'"))
			if c.Lists != (c.Runner == "pytest") || c.Recipe == "" {
				t.Errorf("%+v", c)
			}
		}
		if s := strings.Join(got, " | "); s != q {
			t.Errorf("%s: %s", cmd, s)
		}
	}
	argv := []string{"bash", "-c", "pytest a && node x.js && CI=1 pytest b"}
	rs := of(d, "", argv...)
	if ns := Needs(rs, argv, d); len(ns) != 2 || ns[0].Runner != "pytest" || ns[1].Runner != profile.Script || ns[0].Recipe == ns[1].Recipe {
		t.Errorf("%+v", ns)
	}
	if argv := []string{"bash", "-c", "npm ci && vitest run"}; len(Needs(of(d, "", argv...), argv, d)) != 1 {
		t.Error("what installs needs nothing")
	}
	if cs := Checks(rs, argv, d, d, map[string]string{"pytest": "make check-tests", "script": "true"}); len(cs) != 2 || cs[0].Argv[2] != "make check-tests" || cs[1].Argv[2] != "true" {
		t.Errorf("the ones of the project: %+v", cs)
	}
	for cmd, q := range map[string]bool{"pytest": false, "pytest -x -k a": false, "pytest tests/a.py": true, "vitest run src/a": false, "vitest run": false, "manage.py test apps.web": false, "node x.js": false} {
		if NamesFiles(strings.Fields(cmd), d) != q {
			t.Errorf("%s", cmd)
		}
	}
}

// R-9: when a folder has nothing installed, and its command does not put it in place.
func TestBare(t *testing.T) {
	bare := project(t, map[string]string{"requirements.txt": "", "package.json": "{}", "package-lock.json": "", "sub/x": ""})
	full := project(t, map[string]string{"requirements.txt": "", ".venv/pyvenv.cfg": "", "package.json": "{}", "package-lock.json": "", "node_modules/x": "", "sub/x": ""})
	nowhere := func(string, string) bool { return false }
	for cmd, q := range map[string]bool{"pytest": true, "python manage.py test": true, "vitest run": true, "npx vitest run": false, "uv run pytest": false, "npm ci && vitest run": false,
		"poetry run pytest": false, "node x.js": false, "cd sub && vitest run": true, ".venv/bin/python -m pytest": true, "cd sub && ../.venv/bin/python manage.py test": true} {
		argv := []string{"bash", "-c", cmd}
		if got := Bare(of(bare, "", argv...), argv, bare, bare, nowhere); got != q {
			t.Errorf("%s: %v", cmd, got)
		}
		if Bare(of(full, "", argv...), argv, full, full, nowhere) {
			t.Errorf("%s: it is installed", cmd)
		}
		if named := strings.Contains(cmd, ".venv/"); Bare(of(bare, "", argv...), argv, bare, bare, func(string, string) bool { return true }) != named { // that one, and no other
			t.Errorf("%s: the runner is somewhere else", cmd)
		}
	}
	zipped := project(t, map[string]string{"package.json": "{}", "yarn.lock": "", ".pnp.cjs": ""})
	if argv := []string{"vitest", "run"}; Bare(of(zipped, "", argv...), argv, zipped, zipped, nowhere) {
		t.Error("yarn keeps them without node_modules")
	}
	for cmd, q := range map[string]bool{"pytest --cov src/app": false, "pytest -k x": false, "pytest tests/a.py": true, "pytest --cov src tests/a.py::t": true, "vitest run src/a": false,
		"pytest -c a.ini -p a.b --ds config.settings": false, "python manage.py test apps.web --settings config.tests": false} {
		if got := NamesFiles(strings.Fields(cmd), bare); got != q {
			t.Errorf("%s names files: %v", cmd, got)
		}
	}
	f := filepath.Join(project(t, map[string]string{".env": "# x\nA=1\nexport B_2 = 'x=y'\n\nnot this\n  C=\n"}), ".env")
	if ns := strings.Join(NamesIn(f), " "); ns != "A B_2 C" {
		t.Errorf("%q", ns)
	}
}
