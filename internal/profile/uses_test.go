package profile

import (
	"fmt"
	"strings"
	"testing"

	"trun/internal/shell"
)

// CA-3, CA-4 and CA-6: what a command uses is what it has inside.
func TestUses(t *testing.T) {
	d := homeWith(t, map[string]string{"tsconfig.json": `{}`, "package.json": `{"scripts":{"test":"playwright test && vitest run","unit":"vitest run","typecheck":"tsc --noEmit",
		"pg":"TEST_USE_POSTGRES=1 vitest run","both":"tsc --noEmit && vitest run","build:release":"vite build && node publish.mjs","build":"tsc --noEmit && vite build","pg:env":"cross-env DATABASE_URL=postgres://x jest"}}`})
	declared := Declares{Runners: map[string][]string{"django": {}, "playwright": {"web"}, "script": {"db"}, "docker": {"docker"}}}
	redis := Declares{Vars: []string{"USE_REDIS"}}
	for _, c := range []struct {
		cmd  string
		env  string
		d    Declares
		want string // resources | runners | what else holds
	}{
		// R-2: the first row, the second one and what is inside.
		{cmd: "vitest run", want: "|vitest|open repeatable"},
		{cmd: "npx jest a.test.ts", want: "|jest|open repeatable"},
		{cmd: "venv/bin/python -m pytest -n 4", want: "|pytest|open repeatable"},
		{cmd: "flutter test", want: "|flutter|open writes repeatable"},
		{cmd: "flutter test integration_test", want: "common|flutter|writes repeatable"},
		{cmd: "flutter -d macos test", want: "common|flutter|writes repeatable"},
		{cmd: "flutter test --device-id=x", want: "common|flutter|writes repeatable"},
		{cmd: "dart test", want: "|dart|open repeatable"},
		{cmd: "python manage.py test apps.web", want: "common|django|repeatable"},
		{cmd: "python manage.py migrate", want: "common|django|writes"},
		{cmd: "npx playwright test", want: "common|playwright|repeatable"},
		{cmd: "next build", want: "common|next|writes repeatable"},
		{cmd: "tsc", want: "common|tsc|writes repeatable"},
		{cmd: "tsc -b --noEmit", want: "common|tsc|writes repeatable"},
		{cmd: "tsc --noEmit", want: "|tsc|repeatable types"},
		{cmd: "npm run typecheck", want: "|tsc|repeatable types"},
		{cmd: "npm run both", want: "|tsc+vitest|open repeatable"},
		{cmd: "sh -c 'vitest run && playwright test'", want: "common|playwright+vitest|repeatable"},
		{cmd: "npm test", want: "common|playwright+vitest|repeatable"},
		{cmd: "npm run build:release", want: "common|node+vite|writes"},
		{cmd: "npm run build", want: "common|tsc+vite|writes repeatable"},
		{cmd: "python3 scripts/gate.py", want: "common|python|writes"},
		{cmd: "sh x.sh", want: "common|sh|writes"},
		{cmd: "sh -c 'cd web && rm -rf coverage && vitest run && echo ok || true'", want: "|vitest|open writes repeatable"},
		{cmd: "sh -c '. venv/bin/activate && pytest'", want: "|pytest|open repeatable"},
		{cmd: "sh -c '. ./other.sh && pytest'", want: "common|.+pytest|writes"},
		{cmd: "true", want: "|script|"},
		{cmd: "sh -c ''", want: "common|script|writes"},
		{cmd: "sleep 5", want: "common|script|writes"},
		{cmd: "sh -c 'while [ ! -e x ]; do sleep 1; done; vitest run'", want: "common|vitest|writes"},
		// 0008: through fvm and node, and the checks.
		{cmd: "fvm flutter test", want: "|flutter|open writes repeatable"},
		{cmd: "fvm exec sh -c 'cd app && dart test'", want: "|dart|open repeatable"},
		{cmd: "fvm flutter test integration_test", want: "common|flutter|writes repeatable"},
		{cmd: "fvm flutter build apk", want: "common|flutter|writes repeatable"},
		{cmd: "fvm spawn 3.47.9 test", want: "common|fvm|writes"},
		{cmd: "fvm install", want: "common|fvm|writes"},
		{cmd: "fvm flutter test", d: Declares{Runners: map[string][]string{"flutter": {"phone"}}}, want: "phone|flutter|writes repeatable"},
		{cmd: "node node_modules/typescript/bin/tsc --noEmit", want: "|tsc|repeatable types"},
		{cmd: "node -r dotenv/config node_modules/@playwright/test/cli.js test", want: "common|playwright|repeatable"},
		{cmd: "eslint src", want: "|eslint|repeatable types checks"},
		{cmd: "eslint src", env: "DATABASE_URL=postgres://x", want: "|eslint|repeatable types checks"},
		{cmd: "eslint src", d: Declares{Runners: map[string][]string{"script": {"db"}}}, want: "|eslint|repeatable types checks"}, // 0008, D-14
		{cmd: "eslint src", d: Declares{Runners: map[string][]string{"eslint": {"cache"}}}, want: "cache|eslint|repeatable types checks"},
		{cmd: "sh -c 'eslint src > report.txt'", want: "|eslint|repeatable types checks"},
		{cmd: "fvm flutter analyze --no-pub", want: "|flutter|repeatable types checks"},
		{cmd: "dart analyze", want: "|dart|repeatable types checks"},
		{cmd: "sh -c 'tsc --noEmit && pnpm eslint src'", want: "|eslint+tsc|repeatable types checks"},
		{cmd: "sh -c 'eslint src && vitest run'", want: "|eslint+vitest|open repeatable"},
		{cmd: "eslint --fix src", want: "common|eslint|writes"},
		{cmd: "eslint --fix-dry-run src", want: "common|eslint|writes"},
		{cmd: "eslint --cache src", want: "common|eslint|writes"},
		{cmd: "eslint -o out.json src", want: "common|eslint|writes"},
		{cmd: "eslint --suppress-rule=x src", want: "common|eslint|writes"},
		{cmd: "flutter analyze --write=out.txt", want: "common|flutter|writes"},
		// R-3: a database.
		{cmd: "pytest", env: "DATABASE_URL=postgres://x", want: "common|pytest|repeatable"},
		{cmd: "pytest", env: "DATABASE_URL=sqlite://", want: "|pytest|open repeatable"},
		{cmd: "pytest", env: "MY_MONGO_HOST=x", want: "common|pytest|repeatable"},
		{cmd: "TEST_USE_POSTGRES=1 pytest", want: "common|pytest|repeatable"},
		{cmd: "TEST_USE_POSTGRES=0 pytest", env: "TEST_USE_POSTGRES=1", want: "|pytest|open repeatable"},
		{cmd: "env TEST_USE_POSTGRES=1 pytest", want: "common|pytest|repeatable"},
		{cmd: "sh -c 'export TEST_USE_POSTGRES=1; pytest'", want: "common|pytest|repeatable"},
		{cmd: "sh -c 'TEST_USE_POSTGRES=on pytest'", want: "common|pytest|repeatable"},
		{cmd: "sh -c 'DATABASE_URL=postgres://x; export DATABASE_URL; pytest'", want: "common|pytest|repeatable"},
		{cmd: "npm run pg", want: "common|vitest|repeatable"},
		{cmd: "npm run pg:env", want: "common|jest|repeatable"},
		{cmd: "tsc --noEmit", env: "DATABASE_URL=postgres://x", want: "|tsc|repeatable types"},
		{cmd: "USE_REDIS=1 pytest", d: redis, want: "common|pytest|repeatable"},
		{cmd: "USE_REDIS=1 pytest", want: "|pytest|open repeatable"},
		{cmd: "pytest", env: "USE_REDIS=no", d: redis, want: "|pytest|open repeatable"},
		// R-5: what the project says.
		{cmd: "python manage.py test", env: "DATABASE_URL=postgres://x", d: declared, want: "|django|repeatable"},
		{cmd: "python manage.py migrate", d: declared, want: "db|django|writes"},
		{cmd: "npx playwright test", d: declared, want: "web|playwright|repeatable"},
		{cmd: "node x.js", d: declared, want: "db|node|writes"},
		{cmd: "docker compose run api", d: declared, want: "docker|docker|writes"},
		{cmd: "sh -c 'node x.js && playwright test'", d: declared, want: "db web|node+playwright|writes"},
		{cmd: "sh -c 'next build && playwright test'", d: declared, want: "common web|next+playwright|writes repeatable"},
		{cmd: "node x.js", d: Declares{Task: []string{}}, want: "|node|writes"},
		{cmd: "pytest", d: Declares{Task: []string{"db"}}, env: "DATABASE_URL=postgres://x", want: "db|pytest|repeatable"},
	} {
		s := shell.Segments(c.cmd)
		vars, argv := Assignments(s[0].Words)
		u := Uses(argv, vars, strings.Fields(c.env), d, c.d)
		var also []string
		for _, x := range []struct {
			is   bool
			name string
		}{{u.Open, "open"}, {u.Writes, "writes"}, {u.Repeatable, "repeatable"}, {u.Types, "types"}, {u.Checks, "checks"}} {
			if x.is {
				also = append(also, x.name)
			}
		}
		if is := fmt.Sprintf("%s|%s|%s", strings.Join(u.Resources, " "), u.Runner(), strings.Join(also, " ")); is != c.want {
			t.Errorf("%-60s %s → %s, expected %s", c.cmd, c.env, is, c.want)
		}
	}
}

// R-18: it says where what it uses comes from.
func TestWhereItsUseComesFrom(t *testing.T) {
	for want, u := range map[string]Usage{
		BuiltIn:                          Uses([]string{"pytest"}, nil, nil, "/", Declares{}),
		"the variable TEST_USE_POSTGRES": Uses([]string{"pytest"}, []string{"TEST_USE_POSTGRES=1"}, nil, "/", Declares{}),
		Declared:                         Uses([]string{"pytest"}, nil, nil, "/", Declares{Runners: map[string][]string{"pytest": {"db"}}}),
	} {
		if u.From != want {
			t.Errorf("%q instead of %q", u.From, want)
		}
	}
}

// R-3: the machine that receives a job looks at its own variables, and the ones the job brings
// hold over them.
func TestOfMachine(t *testing.T) {
	here := []string{"PATH=/bin", "TEST_USE_POSTGRES=1", "USE_REDIS=1"}
	if v := OfMachine(here, nil, nil); v != "TEST_USE_POSTGRES" {
		t.Error(v)
	}
	brings := NamesOf([]string{"TEST_USE_POSTGRES=0", "CI=1"}, nil)
	if v := OfMachine(here, nil, brings); v != "" || len(brings) != 1 {
		t.Error(v, brings)
	}
	if v := OfMachine(here, []string{"USE_REDIS"}, brings); v != "USE_REDIS" {
		t.Error(v)
	}
}
