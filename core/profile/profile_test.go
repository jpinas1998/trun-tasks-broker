package profile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"trun/core/config"
	"trun/core/shell"
)

func rules() []Rule { return Rules(config.Default(), nil) }

// CA-08: rewriting of flags. N = 4 granted cores.
// 0016, R-9: `-w` among other letters, but not in the value of one nor in a long option with one hyphen.
func TestWatches(t *testing.T) {
	for c, want := range map[string]bool{"tsc -w": true, "tsc -allowJs": false, "tsc -newLine lf": false, "ruff check -qw .": true, "ruff check -onew.json .": false,
		"ruff check -qonew.json .": false, "pyright -w": true, "pyright -pweb": false, "eslint -w": false, "vitest --watch": true} {
		if got := watches(strings.Fields(c)); got != want {
			t.Errorf("%s: %v", c, got)
		}
	}
}

func TestAdjust(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"scripts":{
		"test":"vitest run","test:jest":"NODE_ENV=test jest","test:py":"pytest -n auto",
		"test:app":"fvm flutter test","test:mod":"node node_modules/vitest/vitest.mjs run","test:fixed":"jest --maxWorkers=50%","test:double":"tsc && jest","test:other":"node test.js"}}`), 0o644)
	cases := []struct{ from, a string }{
		{"pytest -n auto", "pytest -n 4"},
		{"pytest -n4", "pytest -n4"},
		{"pytest -n8 tests/", "pytest -n4 tests/"},
		{"pytest -nauto", "pytest -n4"},
		{"pytest -n logical", "pytest -n 4"},
		{"pytest --numprocesses=8", "pytest --numprocesses=4"},
		{"pytest --numprocesses 8 -x", "pytest --numprocesses 4 -x"},
		{"pytest --numprocesses=auto", "pytest --numprocesses=4"},
		{"pytest tests/", "pytest tests/"},
		{"pytest -n 0", "pytest -n 0"},
		{"pytest -n 1 tests/db", "pytest -n 1 tests/db"},
		{"pytest -k name -n 16", "pytest -k name -n 4"},
		{"py.test -n auto", "py.test -n 4"},
		{".venv/bin/pytest -n auto", ".venv/bin/pytest -n 4"},
		{"uv run pytest -n auto", "uv run pytest -n 4"},
		{"uv run --with pytest-xdist pytest -n auto", "uv run --with pytest-xdist pytest -n 4"},
		{"uv run -m pytest -n auto", "uv run -m pytest -n 4"},
		{"poetry run pytest -n 8", "poetry run pytest -n 4"},
		{"python -m pytest -n auto", "python -m pytest -n 4"},
		{"python3.12 -X dev -m pytest -n auto", "python3.12 -X dev -m pytest -n 4"},
		{"FOO=1 pytest -n auto", "FOO=1 pytest -n 4"},
		{"env -u A FOO=1 pytest -n auto", "env -u A FOO=1 pytest -n 4"},
		{"time pytest -n auto", "time pytest -n 4"},
		{"nice -n 5 pytest -n auto", "nice -n 5 pytest -n 4"},
		{"timeout 60 pytest -n auto", "timeout 60 pytest -n 4"},
		{"timeout -k 5 60 uv run python -m pytest -n auto", "timeout -k 5 60 uv run python -m pytest -n 4"},
		{"pytest -n auto -- -n 9", "pytest -n 4 -- -n 9"},
		{"jest", "jest --maxWorkers=4"},
		{"jest -w 8", "jest -w 4"},
		{"jest -w=8", "jest -w=4"},
		{"jest --maxWorkers=50%", "jest --maxWorkers=4"},
		{"jest --maxWorkers 8 src", "jest --maxWorkers 4 src"},
		{"jest --runInBand", "jest --runInBand"},
		{"jest -i", "jest -i"},
		{"pnpm jest -w 8", "pnpm jest -w 4"},
		{"pnpm exec jest", "pnpm exec jest --maxWorkers=4"},
		{"yarn jest src/a", "yarn jest src/a --maxWorkers=4"},
		{"npx vitest run", "npx vitest run --maxWorkers=4"},
		{"npx --yes vitest run --maxWorkers=2", "npx --yes vitest run --maxWorkers=2"},
		{"vitest run src -- --flag", "vitest run src --maxWorkers=4 -- --flag"},
		{"vitest run --no-file-parallelism", "vitest run --no-file-parallelism"},
		{"npx playwright test", "npx playwright test --workers=4"},
		{"playwright test -j 8", "playwright test -j 4"},
		{"playwright test --workers=1", "playwright test --workers=1"},
		{"playwright install", "playwright install"},
		{"flutter test", "flutter test --concurrency=4"},
		{"flutter test -j 6", "flutter test -j 4"},
		{"flutter test --concurrency=12 test/a_test.dart", "flutter test --concurrency=4 test/a_test.dart"},
		{"flutter build apk", "flutter build apk"},
		{"dart test -j8", "dart test -j4"},
		{"pytest --version", "pytest --version"},
		{"tsc --noEmit", "tsc --noEmit"},
		{"npm test", "npm test -- --maxWorkers=4"},
		{"npm run test:jest", "npm run test:jest -- --maxWorkers=4"},
		{"pnpm test", "pnpm test --maxWorkers=4"},
		{"npm test -- src/a", "npm test -- src/a"},
		{"npm run test:fixed", "npm run test:fixed"},
		{"npm run test:double", "npm run test:double -- --maxWorkers=4"},
		{"npm run test:py", "npm run test:py"},
		{"npm run test:other", "npm run test:other"},
		{"python -c pytest", "python -c pytest"},
		{"venv/bin/python manage.py test --noinput --parallel 6 apps", "venv/bin/python manage.py test --noinput --parallel 4 apps"},
		{"python -W ignore manage.py test --parallel=auto", "python -W ignore manage.py test --parallel=4"},
		{"./manage.py test --parallel --noinput", "./manage.py test --parallel --noinput"},
		{"python manage.py test --parallel 1", "python manage.py test --parallel 1"},
		{"python manage.py test apps.web", "python manage.py test apps.web"},
		{"python manage.py migrate --parallel 6", "python manage.py migrate --parallel 6"},
		{"ffmpeg -n auto", "ffmpeg -n auto"},
		// 0008, CA-1 and CA-6.
		{"fvm flutter test", "fvm flutter test --concurrency=4"},
		{"fvm flutter test --concurrency=1", "fvm flutter test --concurrency=1"},
		{"fvm exec flutter test -j 8", "fvm exec flutter test -j 4"},
		{"fvm dart test", "fvm dart test --concurrency=4"},
		{"fvm spawn 3.47.9 test", "fvm spawn 3.47.9 test"},
		{"npm run test:app", "npm run test:app -- --concurrency=4"},
		{"npm run test:mod", "npm run test:mod -- --maxWorkers=4"},
		{"node --max-old-space-size=8192 node_modules/.bin/vitest run", "node --max-old-space-size=8192 node_modules/.bin/vitest run --maxWorkers=4"},
		{"node -r dotenv/config ../node_modules/@playwright/test/cli.js test -j 9", "node -r dotenv/config ../node_modules/@playwright/test/cli.js test -j 4"},
		{"node node_modules/jest/bin/jest.js", "node node_modules/jest/bin/jest.js --maxWorkers=4"},
		{"node node_modules/other/jest.js", "node node_modules/other/jest.js"},
	}
	if len(cases) < 40 {
		t.Fatal("CA-08 asks for at least 40 cases")
	}
	for _, c := range cases {
		argv := strings.Fields(c.from)
		if got := strings.Join(Classify(rules(), argv, dir).Adjust(argv, 4), " "); got != c.a {
			t.Errorf("%-45s → %s\n%48s %s", c.from, got, "expected", c.a)
		}
	}
}

func TestClassify(t *testing.T) {
	n := 8
	g := config.Default()
	g.Profiles = map[string]config.Profile{
		"script": {Patterns: []string{"python scripts/heavy_*.py", "ffmpeg *"}},
		"video":  {Patterns: []string{"HandBrakeCLI"}, Cores: &n},
	}
	p := &config.Project{Profiles: map[string]config.Profile{"test": {Patterns: []string{"make check"}, Cores: &n, LocalFallback: "forbid"}}}
	rs := Rules(g, p)
	cases := []struct {
		cmd, profile string
		heavy        bool
	}{
		{"pytest", "test", true}, {"cargo test", "script", false},
		{"python3 scripts/heavy_a.py --x", "script", true},
		{"uv run python scripts/heavy_b.py", "script", true},
		{"python scripts/light.py", "script", false},
		{"ffmpeg -i a b", "script", true}, {"HandBrakeCLI -i x", "video", true},
		{"make check", "test", true}, {"make", "script", false},
		{"next build", "build", true}, {"npx next build", "build", true},
		{"next dev", "interactive", false}, {"vite", "interactive", false}, {"vite build", "build", true},
		{"vitest --watch", "interactive", false}, {"vitest watch", "interactive", false}, {"vitest run", "test", true},
		{"tsc -w", "interactive", false}, {"tsc -p .", "build", true},
		{"npm run test:watch", "interactive", false}, {"npm run test:unit", "test", true},
		{"npm --prefix web run build", "build", true}, {"pnpm --filter web build", "build", true}, {"pnpm -C web test", "test", true},
		{"npm install", "script", false}, {"npm run dev", "interactive", false}, {"yarn build", "build", true},
		{"flutter run", "interactive", false}, {"flutter test", "test", true}, {"flutter pub get", "script", false},
		{"pytest --help", "script", false}, {"jest --watch=false", "test", true},
		{"venv/bin/python manage.py test apps.web", "test", true}, {"SECRET_KEY=x ENVIRONMENT=local python3 manage.py test", "test", true},
		{"python backend/manage.py test", "test", true}, {"uv run manage.py test", "test", true}, {"django-admin test", "test", true}, {"python -m django test", "test", true},
		{"fvm flutter test", "test", true}, {"fvm exec dart test", "test", true}, {"fvm flutter build apk", "build", true}, {"fvm flutter run", "interactive", false},
		{"fvm flutter --version", "script", false}, {"fvm install", "script", false}, {"fvm flutter analyze", "script", false}, {"fvm spawn 3.47.9 test", "script", false},
		{"node node_modules/typescript/bin/tsc --noEmit", "build", true}, {"node --watch node_modules/.bin/vitest run", "interactive", false}, {"pnpm eslint src", "script", false},
		{"node scripts/task.mjs", "script", false}, {"node node_modules/.bin/other", "script", false},
		{"python manage.py migrate", "script", false}, {"python manage.py runserver", "script", false}, {"python manage.py test --help", "script", false},
	}
	for _, c := range cases {
		k := Classify(rs, strings.Fields(c.cmd), t.TempDir())
		if k.Name != c.profile || k.Heavy != c.heavy {
			t.Errorf("%s → %s heavy=%v; expected %s %v", c.cmd, k.Name, k.Heavy, c.profile, c.heavy)
		}
	}
	if k := Classify(rs, []string{"bash", "-lc", "cd x && pytest -n auto"}, "/"); k.Name != "test" || !k.Heavy {
		t.Errorf("bash -lc: %+v", k)
	}
	if k := Classify(rs, []string{"pytest"}, "/"); k.Cores != 8 || k.LocalFallback != "forbid" {
		t.Errorf("the repo must override the profile: %+v", k.Rule)
	}
}

// 0008, R-2, R-5 and R-6: the cores of what is really going to run, unless the configuration says so.
func TestCores(t *testing.T) {
	d := homeWith(t, map[string]string{"package.json": `{"scripts":{"lint":"eslint .","lint:all":"cd web && eslint --fix . && echo ok","test":"node --test","e2e":"playwright test","test:build":"vite build",
		"verify":"eslint . && vitest run","app":"fvm flutter test","task":"node x.js"}}`})
	six := 6
	own := config.Default()
	own.Profiles = map[string]config.Profile{"test": {Cores: &six}, "script": {Cores: &six}, "mine": {Patterns: []string{"eslint mine*"}}}
	for _, c := range []struct {
		cmd       string
		base, own int
	}{
		{"flutter test", 4, 6}, {"fvm flutter test --no-pub", 4, 6}, {"fvm exec flutter test", 4, 6}, {"dart test", 2, 6}, {"pytest", 2, 6}, {"npm run app", 4, 6},
		{"eslint src", 2, 6}, {"eslint --fix src", 2, 6}, {"fvm flutter analyze", 2, 6}, {"dart analyze", 2, 6}, {"npm run lint", 2, 6}, {"npm run lint:all", 2, 6}, {"eslint mine.js", 2, 4},
		{"npm test", 2, 6}, {"npm run e2e", 2, 6}, {"npm run test:build", 4, 6}, {"npm run verify", 4, 6}, {"npm run task", 4, 6}, {"make", 4, 6}, {"tsc --noEmit", 4, 4},
		{"sh -c 'cd web && eslint src'", 2, 6}, {"sh -c 'flutter pub get && flutter test'", 4, 6}, {"sh -c 'eslint . && node x.js'", 4, 6},
	} {
		argv := shell.Segments(c.cmd)[0].Words
		for i, g := range []config.Global{config.Default(), own} {
			if n := Classify(Rules(g, nil), argv, d).Cores; n != []int{c.base, c.own}[i] {
				t.Errorf("%s asks for %d cores, with own settings: %v", c.cmd, n, i == 1)
			}
		}
	}

	// A profile the person gives the command, by a pattern or in a task, rules over what it launches.
	eight := 8
	for _, c := range []struct {
		profile, pattern, cmd string
		cores                 *int
		is, task              int
	}{
		{"test", "eslint *", "eslint src", &eight, 8, 8}, {"build", "npm run e2e", "npm run e2e", &eight, 8, 8}, {"script", "npm run e2e", "npm run e2e", &eight, 8, 8},
		{"build", "npm run e2e", "npm run e2e", nil, 4, 4}, {"test", "flutter test perf*", "flutter test perf", &eight, 8, 8},
		{"test", "-", "fvm flutter test", nil, 4, 4}, {"script", "-", "eslint src", nil, 2, 2}, {"script", "-", "npm run e2e", nil, 2, 4}, {"test", "-", "eslint src", nil, 2, 2},
	} {
		g := config.Default()
		g.Profiles = map[string]config.Profile{c.profile: {Patterns: []string{c.pattern}, Cores: c.cores}}
		rs, argv := Rules(g, nil), strings.Fields(c.cmd)
		k := Classify(rs, argv, d)
		r, _ := Find(rs, c.profile)
		if n := k.Cores; n != c.is {
			t.Errorf("%s in %s by a pattern: %d cores", c.cmd, c.profile, n)
		}
		if k.As(rs, r, argv, d); k.Cores != c.task || k.Name != c.profile {
			t.Errorf("%s in a task of %s: %d cores", c.cmd, k.Name, k.Cores)
		}
	}
	for _, x := range []string{"fvm exec -- flutter test", "fvm exec --", "fvm exec", "env -- -- x"} { // it does not break
		if k := Classify(rules(), strings.Fields(x), d); k.Heavy {
			t.Errorf("%s: %+v", x, k)
		}
	}
}

// 0011, CA-5: which tests can be given more cores, and up to how many.
func TestMost(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"scripts":{"test":"vitest run","test:fixed":"jest --maxWorkers=50%"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	const all = 1 << 10
	for cmd, most := range map[string]int{
		"pytest -n auto": all, "pytest -nauto tests": all, "uv run pytest -n logical": all, "pytest -n 4": 4, "pytest -n 6": 6, "pytest --numprocesses=6": 6, "pytest -n 2": 2, "pytest -n 0": 0,
		"pytest": 0, "pytest -k name": 0,
		"vitest run": all, "npx vitest run --maxWorkers=2": 2, "vitest run --maxWorkers=50%": 0, "vitest run --no-file-parallelism": 0, "npm test": all, "npm test -- --maxWorkers=3": 0,
		"jest": all, "jest -w 4": 4, "jest --runInBand": 0, "npm run test:fixed": 0,
		"playwright test": 0, "flutter test": 0, "python manage.py test": 0, "tsc": 0, "next build": 0, "sh all.sh": 0,
	} {
		argv := strings.Fields(cmd)
		if n := Classify(rules(), argv, dir).Most(argv); n != most {
			t.Errorf("%s: %d, and it should be %d", cmd, n, most)
		}
	}
	two := 2
	argv := []string{"vitest", "run"}
	if c := Classify(Rules(config.Default(), &config.Project{Profiles: map[string]config.Profile{Test: {Cores: &two}}}), argv, dir); c.Most(argv) != 0 {
		t.Error("its project says how many")
	}
	if c := Classify(rules(), argv, dir); c.Most(argv) != all {
		t.Error("nobody says how many")
	} else if c.Asks(4); c.Most(argv) != 0 || c.Cores != 4 {
		t.Error("its task says how many")
	}
}
