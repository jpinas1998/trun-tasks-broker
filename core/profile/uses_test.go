package profile

import (
	"fmt"
	"strings"
	"testing"

	"trun/core/shell"
)

// 0006, CA-3, CA-4 and CA-6, and 0016, CA-2 to CA-4: what a command uses is what it has inside.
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
		// 0016, R-1 and R-2: what it shares in its project and in its folder, and what is inside.
		{cmd: "vitest run", want: "|vitest|open repeatable"},
		{cmd: "npx jest a.test.ts", want: "|jest|open repeatable"},
		{cmd: "venv/bin/python -m pytest -n 4", want: "|pytest|open repeatable"},
		{cmd: "flutter test", want: "|flutter|open +build/unit_test_assets repeatable"},
		{cmd: "flutter test integration_test", want: "device|flutter|open +build/unit_test_assets repeatable"},
		{cmd: "flutter -d macos test", want: "device|flutter|open +build/unit_test_assets repeatable"},
		{cmd: "flutter test --device-id=x", want: "device|flutter|open +build/unit_test_assets repeatable"},
		{cmd: "dart test", want: "|dart|open repeatable"},
		{cmd: "python manage.py test apps.web", want: "database|django|repeatable"},
		{cmd: "python manage.py migrate", want: "database|django|unknown"},
		{cmd: "npx playwright test", want: "browser|playwright|open repeatable"},
		{cmd: "next build", want: "|next|whole repeatable"},
		{cmd: "tsc", want: "|tsc|+what tsc leaves repeatable"},
		{cmd: "tsc -b --noEmit", want: "|tsc|+what tsc leaves repeatable"},
		{cmd: "tsc --noEmit", want: "|tsc|repeatable types"},
		{cmd: "npm run typecheck", want: "|tsc|repeatable types"},
		{cmd: "npm run both", want: "|tsc+vitest|open repeatable"},
		{cmd: "sh -c 'vitest run && playwright test'", want: "browser|playwright+vitest|open repeatable"},
		{cmd: "npm test", want: "browser|playwright+vitest|open repeatable"},
		{cmd: "npm run build:release", want: "|node+vite|whole unknown"},
		{cmd: "npm run build", want: "|tsc+vite|whole repeatable"},
		{cmd: "python3 scripts/gate.py", want: "|python|unknown"},
		{cmd: "sh x.sh", want: "|sh|unknown"},
		{cmd: "sh -c 'cd web && rm -rf coverage && vitest run && echo ok || true'", want: "|vitest|open whole repeatable"},
		{cmd: "sh -c '. venv/bin/activate && pytest'", want: "|pytest|open repeatable"},
		{cmd: "sh -c '. ./other.sh && pytest'", want: "|.+pytest|open unknown"},
		{cmd: "true", want: "|script|"},
		{cmd: "sh -c ''", want: "|script|unknown"},
		{cmd: "sleep 5", want: "|script|unknown"},
		{cmd: "sh -c 'while [ ! -e x ]; do sleep 1; done; vitest run'", want: "|vitest|open unknown"},
		// 0008: through fvm and node, and the checks.
		{cmd: "npx rimraf dist", want: "|script|whole"},
		{cmd: "sh -c 'cd packages/ui && flutter test'", want: "|flutter|open +packages/ui/build/unit_test_assets repeatable"}, // not what the ones of another package write
		{cmd: "fvm flutter test", want: "|flutter|open +build/unit_test_assets repeatable"},
		{cmd: "fvm exec sh -c 'cd app && dart test'", want: "|dart|open repeatable"},
		{cmd: "fvm flutter test integration_test", want: "device|flutter|open +build/unit_test_assets repeatable"},
		{cmd: "fvm flutter build apk", want: "|flutter|whole repeatable"},
		{cmd: "fvm spawn 3.47.9 test", want: "|fvm|unknown"},
		{cmd: "fvm install", want: "|fvm|unknown"},
		{cmd: "fvm flutter test", d: Declares{Runners: map[string][]string{"flutter": {"phone"}}}, want: "phone|flutter|+build/unit_test_assets repeatable"},
		{cmd: "node node_modules/typescript/bin/tsc --noEmit", want: "|tsc|repeatable types"},
		{cmd: "node -r dotenv/config node_modules/@playwright/test/cli.js test", want: "browser|playwright|open repeatable"},
		{cmd: "eslint src", want: "|eslint|repeatable types checks"},
		{cmd: "eslint src", env: "DATABASE_URL=postgres://x", want: "|eslint|repeatable types checks"},
		{cmd: "eslint src", d: Declares{Runners: map[string][]string{"script": {"db"}}}, want: "|eslint|repeatable types checks"}, // 0008, D-14
		{cmd: "eslint src", d: Declares{Runners: map[string][]string{"eslint": {"cache"}}}, want: "cache|eslint|repeatable types checks"},
		{cmd: "sh -c 'eslint src > report.txt'", want: "|eslint|repeatable types checks"},
		{cmd: "fvm flutter analyze --no-pub", want: "|flutter|repeatable types checks"},
		{cmd: "dart analyze", want: "|dart|repeatable types checks"},
		{cmd: "sh -c 'tsc --noEmit && pnpm eslint src'", want: "|eslint+tsc|repeatable types checks"},
		{cmd: "sh -c 'eslint src && vitest run'", want: "|eslint+vitest|open repeatable"},
		{cmd: "eslint --fix src", want: "|eslint|whole"},
		{cmd: "eslint --fix-dry-run src", want: "|eslint|whole"},
		{cmd: "eslint --cache src", want: "|eslint|"},
		{cmd: "eslint -o out.json src", want: "|eslint|"},
		{cmd: "eslint --suppress-rule=x src", want: "|eslint|"},
		{cmd: "flutter analyze --write=out.txt", want: "|flutter|"},
		// 0016, R-1: migrations and installations, and what trun does not know.
		{cmd: "alembic upgrade head", want: "database|alembic|unknown"},
		{cmd: "venv/bin/python -m alembic upgrade head", want: "database|alembic|unknown"},
		{cmd: "flask --app web db upgrade", want: "database|flask|unknown"},
		{cmd: "flask run", want: "|flask|unknown"},
		{cmd: "npx prisma migrate dev", want: "database|prisma|unknown"},
		{cmd: "pnpm prisma db push", want: "database|prisma|unknown"},
		{cmd: "npx prisma generate", want: "|prisma|unknown"},
		{cmd: "npx knex migrate:latest", want: "database|knex|unknown"},
		{cmd: "npm ci", want: "dependencies|npm|whole installs"},
		{cmd: "venv/bin/pip install -r requirements.txt", want: "dependencies|pip|whole installs"},
		{cmd: "uv sync", want: "dependencies|uv|whole installs"},
		{cmd: "fvm flutter pub get", want: "dependencies|flutter|whole installs"},
		{cmd: "sh -c 'npm ci && npm run unit'", want: "dependencies|npm+vitest|open whole installs"},
		{cmd: "mypy --install-types --non-interactive .", want: "dependencies|mypy|whole installs"},
		{cmd: "make test", want: "|make|unknown"},
		{cmd: "rm -rf dist", want: "|script|whole"},
		{cmd: "sh -c 'npx rimraf dist && vite build'", want: "|vite|whole repeatable"},
		{cmd: "xcodebuild -scheme app", want: "|xcodebuild|whole"},
		{cmd: "npx vue-cli-service build --dest out", want: "|vue-cli-service|whole repeatable"},
		{cmd: "npx vue-cli-service test:unit", want: "|vue-cli-service|open repeatable"},
		{cmd: "npx vue-cli-service serve", want: "|vue-cli-service|unknown"},
		{cmd: "python -m unittest", want: "|unittest|open repeatable"},
		// R-3: a database.
		{cmd: "pytest", env: "DATABASE_URL=postgres://x", want: "database|pytest|repeatable"},
		{cmd: "pytest", env: "DATABASE_URL=sqlite://", want: "|pytest|open repeatable"},
		{cmd: "pytest", env: "MY_MONGO_HOST=x", want: "database|pytest|repeatable"},
		{cmd: "TEST_USE_POSTGRES=1 pytest", want: "database|pytest|repeatable"},
		{cmd: "TEST_USE_POSTGRES=0 pytest", env: "TEST_USE_POSTGRES=1", want: "|pytest|open repeatable"},
		{cmd: "env TEST_USE_POSTGRES=1 pytest", want: "database|pytest|repeatable"},
		{cmd: "sh -c 'export TEST_USE_POSTGRES=1; pytest'", want: "database|pytest|repeatable"},
		{cmd: "sh -c 'TEST_USE_POSTGRES=on pytest'", want: "database|pytest|repeatable"},
		{cmd: "sh -c 'DATABASE_URL=postgres://x; export DATABASE_URL; pytest'", want: "database|pytest|repeatable"},
		{cmd: "npm run pg", want: "database|vitest|repeatable"},
		{cmd: "npm run pg:env", want: "database|jest|repeatable"},
		{cmd: "tsc --noEmit", env: "DATABASE_URL=postgres://x", want: "|tsc|repeatable types"},
		{cmd: "USE_REDIS=1 pytest", d: redis, want: "database|pytest|repeatable"},
		{cmd: "USE_REDIS=1 pytest", want: "|pytest|open repeatable"},
		{cmd: "pytest", env: "USE_REDIS=no", d: redis, want: "|pytest|open repeatable"},
		// R-5: what the project says.
		{cmd: "python manage.py test", env: "DATABASE_URL=postgres://x", d: declared, want: "|django|repeatable"},
		{cmd: "python manage.py migrate", d: declared, want: "db|django|unknown"},
		{cmd: "npx playwright test", d: declared, want: "web|playwright|repeatable"},
		{cmd: "node x.js", d: declared, want: "db|node|unknown"},
		{cmd: "docker compose run api", d: declared, want: "docker|docker|unknown"},
		{cmd: "sh -c 'node x.js && playwright test'", d: declared, want: "db web|node+playwright|unknown"},
		{cmd: "sh -c 'next build && playwright test'", d: declared, want: "web|next+playwright|whole repeatable"},
		{cmd: "node x.js", d: Declares{Task: []string{}}, want: "|node|unknown"},
		{cmd: "make e2e", d: Declares{Runners: map[string][]string{"script": {"common"}}}, want: "common|make|unknown"},
		{cmd: "python manage.py test", d: Declares{Runners: map[string][]string{"django": {}}}, want: "|django|repeatable"},
		{cmd: "python manage.py migrate", d: Declares{Runners: map[string][]string{"django": {}}}, want: "database|django|unknown"},
		{cmd: "sh -c ''", d: declared, want: "db|script|unknown"}, // nothing that can be understood
		{cmd: "python -m unittest", d: declared, want: "|unittest|open repeatable"},
		{cmd: "ruff check .", d: declared, want: "|ruff|repeatable types checks"},
		{cmd: "ruff format .", d: declared, want: "db|ruff|whole"},
		{cmd: "npx playwright test", env: "DATABASE_URL=postgres://x", want: "browser database|playwright|repeatable"},
		{cmd: "node x.js", env: "DATABASE_URL=postgres://x", want: "|node|unknown"},
		{cmd: "pytest", d: Declares{Task: []string{"db"}}, env: "DATABASE_URL=postgres://x", want: "db|pytest|repeatable"},
	} {
		s := shell.Segments(c.cmd)
		vars, argv := Assignments(s[0].Words)
		u := Uses(argv, vars, strings.Fields(c.env), d, c.d)
		var also []string
		for _, x := range []struct {
			is   bool
			name string
		}{{u.Open, "open"}, {u.Writes, "whole"}, {len(u.Folder) > 0, "+" + strings.ReplaceAll(strings.Join(u.Folder, "+"), d+"/", "")}, {u.Installs, "installs"}, {u.Unknown, "unknown"},
			{u.Repeatable, "repeatable"}, {u.Types, "types"}, {u.Checks, "checks"}} {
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
