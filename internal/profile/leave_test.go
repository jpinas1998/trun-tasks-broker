package profile

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"trun/internal/shell"
)

func homeWith(t *testing.T, fs map[string]string) string {
	d, _ := filepath.EvalSymlinks(t.TempDir())
	for n, c := range fs {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(d, n)), 0o755)
		_ = os.WriteFile(filepath.Join(d, n), []byte(c), 0o644)
	}
	return d
}

// CA-16: what would go wrong on another machine stays, and it says why.
func TestDoesNotLeave(t *testing.T) {
	d := homeWith(t, map[string]string{"package.json": `{"scripts":{"test":"vitest run","test:snap":"vitest run -u","test:branch":"jest --changedSince=main","test:look":"jest --watch","test:see":"vitest watch",
		"pretest:pre":"eslint --fix .","test:pre":"jest","lint":"eslint src"}}`, "web/a.test.ts": ""})
	cases := []struct{ cmd, why string }{
		{"vitest run", ""}, {"npm test", ""}, {"npm test -- src/a", ""}, {"npm run lint", ""},
		{"vitest run -u", "rewrites"}, {"jest --updateSnapshot", "rewrites"}, {"npm test -- -u", "rewrites"}, {"pytest --snapshot-update", "rewrites"},
		{"npx playwright test --update-snapshots=all", "rewrites"}, {"flutter test --update-goldens", "rewrites"},
		{"npm run test:snap", "rewrites"}, {"pnpm test:snap", "rewrites"}, {"npm run test:pre", "rewrites"},
		{"jest -o", "git history"}, {"jest --onlyChanged", "git history"}, {"vitest run --changed", "git history"}, {"vitest run --changed=HEAD~1", "git history"},
		{"npx playwright test --only-changed", "git history"}, {"npm run test:branch", "git history"}, {"nx affected -t test", "git history"},
		{"pytest -o log_cli=true", ""}, {"python -u -m pytest", ""},
		{"pytest /usr/share/x", "outside the project"}, {"pytest --junitxml=/tmp/r.xml", "outside the project"}, {"pytest ../other", "outside the project"},
		{"pytest " + d + "/web", ""}, {"bash -c 'pytest /usr/share/x'", "outside the project"}, {"bash -c 'cd web && jest ../src'", ""},
		{"vitest run -t '/api/users returns 200'", ""}, {"jest --testNamePattern=/does-not-exist/x", ""}, {"/usr/bin/env pytest", ""}, {"/usr/bin/python3 -m pytest", "outside the project"},
		{"npm run test:look", "watch"}, {"npm run test:see", "watch"}, {"npm test -- --watch", "watch"}, {"vitest run --update", "rewrites"}, {"flutter pub upgrade --update", ""},
		{"pytest ./../other", "outside the project"}, {"pytest web/../../other", "outside the project"}, {"pytest -c ./../x.ini", "outside the project"}, {"pytest --rootdir=./../x", "outside the project"},
		{"pytest -c../x.ini", "outside the project"}, {"pytest web/../web/a.py", ""}, {"go test ./...", ""}, {"bash -c 'cd .. && pytest'", "outside the project"}, {"bash -c 'cat ~/x'", "outside the project"},
		{"pytest data/a.csv", "outside the project"}, {"pytest " + d + "/data/a.csv", "outside the project"}, {"pytest inside/a.test.ts", ""}, {".venv/bin/python -m pytest", ""},
		{"venv/bin/python manage.py test --noinput", ""}, {"/usr/x/venv/bin/python manage.py test", "outside the project"},
		{"sh -c 'pytest > /tmp/x.txt'", "outside the project"}, {"sh -c 'pytest > /tmp/x=1.txt'", "outside the project: /tmp/x=1.txt"}, {"sh -c 'pytest $(< /tmp/list)'", "outside the project"},
		{"sh -c '> /tmp/log; pytest'", "outside the project"}, {"sh -c 'pytest > $HOME/res.txt'", "outside the project"}, {"sh -c 'pytest > a,b:c.txt'", ""}, {"sh -c 'pytest > /dev/shm/x'", "outside the project"}, {"sh -c 'cd web && jest &> ../../x'", "outside the project"}, {"sh -c 'pytest < ~/x'", "outside the project"},
		{"sh -c 'pytest > x.txt 2>&1'", ""}, {"sh -c 'cd web && jest > ../x 2> /dev/null'", ""},
		{"CONF=/etc/x pytest", "outside the project"}, {"URL=http://localhost:3000/a pytest", ""},
	}
	away := t.TempDir()
	_ = os.WriteFile(filepath.Join(away, "a.csv"), nil, 0o644)
	_ = os.MkdirAll(filepath.Join(d, ".venv/bin"), 0o755)
	for n, a := range map[string]string{"data": away, "inside": "web", ".venv/bin/python": "/bin/sh"} {
		if err := os.Symlink(a, filepath.Join(d, n)); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range cases {
		s := shell.Segments(c.cmd)
		vars, argv := Assignments(s[0].Words)
		if m := StaysHere(argv, vars, d, d); (m == "") != (c.why == "") || !strings.Contains(m, c.why) {
			t.Errorf("%-45s → %q, expected %q", c.cmd, m, c.why)
		}
	}
	if m := StaysHere([]string{"pytest", "../src"}, nil, d+"/web", d); m != "" {
		t.Errorf("going up without leaving the project: %q", m)
	}
}

// CA-6: the project's paths written another way are recognised.
func TestAlias(t *testing.T) {
	d := homeWith(t, map[string]string{"web/a.py": "", "package.json": `{"scripts":{"test":"jest /not/there"}}`})
	e := filepath.Join(t.TempDir(), "enlace")
	if err := os.Symlink(d, e); err != nil {
		t.Fatal(err)
	}
	if r := Alias([]string{"pytest", e + "/web/a.py", "--rootdir=" + e, d + "/web"}, []string{"X=" + e + "/web/not-there"}, d, d); len(r) != 1 || r[e] != d {
		t.Errorf("%v", r)
	}
	for _, x := range []string{"pytest " + e + "/web", "pytest < " + e + "/web/a.py"} {
		if r := Alias([]string{"bash", "-c", x}, nil, d, d); r[e] != d {
			t.Errorf("inside a sh -c, %s: %v", x, r)
		}
	}
	sub := filepath.Join(filepath.Dir(e), "sub")
	_ = os.Symlink(d+"/web", sub)
	if r := Alias([]string{"pytest", sub + "/a.py", "/etc/hosts", "/not/there"}, nil, d, d); len(r) != 1 || r[sub] != d+"/web" {
		t.Errorf("a link to a folder inside: %v", r)
	}
}

// CA-9 of 0003: what a machine has to have for a command.
func TestToolsAndNeeds(t *testing.T) {
	d := homeWith(t, map[string]string{"package.json": `{"scripts":{"test":"vitest run","app":"fvm dart test"}}`, ".fvmrc": `{"flutter": "3.47.9"}`})
	for cmd, uses := range map[string]string{"npm test": "node npm x", "uv run pytest": "uv x", "python manage.py test": "python x", "flutter test": "flutter x", "dart test": "dart x",
		"fvm flutter test": "fvm flutter3.47.9 x", "fvm exec melos run test": "fvm flutter3.47.9 x", "fvm install": "x", "npm run app": "fvm flutter3.47.9 npm x",
		"node --test": "node x", "node node_modules/.bin/eslint src": "node x",
		"go test ./...": "go x", "make check": "make x", "bash x.sh": "x"} {
		if h := strings.Join(Tools(strings.Fields(cmd), d, d, []string{"", "x"}), " "); h != uses {
			t.Errorf("%s uses %q, not %q", cmd, h, uses)
		}
	}
	for cmd, q := range map[string]string{"xcodebuild -scheme x": "macos", "flutter build ipa --release": "macos", "flutter build apk": "", "flutter test": ""} {
		if r := strings.Join(Needs(strings.Fields(cmd), d), " "); r != q {
			t.Errorf("%s requires %q", cmd, r)
		}
	}
}

// R-9: what a build leaves.
func TestLeaves(t *testing.T) {
	d := homeWith(t, map[string]string{"package.json": `{"scripts":{"build":"tsc && vite build","build:web":"cd apps/web && next build","build:odd":"node gen.js && next build",
		"build:env":"cross-env NODE_ENV=production next build","prebuild:pre":"node before.js","build:pre":"next build","types":"tsc -p web",
		"clean":"rm -rf dist","build:clean":"rimraf dist && rm -rf dist/old && vite build","build:wipe":"rm -rf dist coverage && vite build"}}`,
		"tsconfig.json": `{"compilerOptions":{"noEmit": true}}`, "web/tsconfig.json": "{}"})
	cases := []struct {
		cmd, leaves      string
		knowledge, kinds bool
	}{
		{"next build", ".next", true, false}, {"npx next build", ".next", true, false}, {"vite build", "dist", true, false}, {"vite build --outDir pub", "pub", true, false},
		{"tsc", "", true, true}, {"tsc --noEmit", "", true, true}, {"tsc -p web", "", false, false}, {"tsc -b", "", false, false}, {"tsc -p web --noEmit", "", true, true},
		{"npm run build", "dist", true, false}, {"npm run build:web", "apps/web/.next", true, false}, {"npm run build:odd", "", false, false},
		{"npm run build:env", ".next", true, false}, {"npm run build:pre", "", false, false}, {"npm run types", "", false, false},
		{"rm -rf dist", "", false, false}, {"npm run clean", "", false, false}, {"npm run build:clean", "dist", true, false}, {"npm run build:wipe", "", false, false},
		{"eslint src", "", true, true}, {"fvm flutter analyze", "", true, true}, {"eslint --cache src", "", false, false}, {"fvm flutter test", "", false, false},
		{"make", "", false, false}, {"flutter build apk", "", false, false}, {"python x.py", "", false, false},
		{"sh -c 'eslint . 2>&1 >/dev/null'", "", true, true}, {"sh -c 'next build < in'", ".next", true, false},
	}
	for _, c := range cases {
		s, knowledge, kinds := Leaves(shell.Segments(c.cmd)[0].Words, d, d)
		if strings.Join(s, " ") != c.leaves || knowledge != c.knowledge || kinds != c.kinds {
			t.Errorf("%s: leaves %q, known %v, types %v", c.cmd, s, knowledge, kinds)
		}
	}
}

// 0008, R-8: what a redirection writes in the project, whatever launches it.
func TestWritten(t *testing.T) {
	d := homeWith(t, map[string]string{"package.json": `{"scripts":{"lint":"eslint . > r.json","test":"cd web && vitest run > ../out/t.txt"}}`, "web/a.ts": ""})
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(d, link); err != nil {
		t.Fatal(err)
	}
	for cmd, q := range map[string]string{"npm run lint": "r.json", "npm test": "out/t.txt", "sh -c 'pytest > run.log 2>&1'": "run.log", "sh -c 'next build &> web/build.log'": "web/build.log",
		"sh -c '> a.txt; pytest'": "a.txt", "sh -c '(eslint .; cd web) >> r.txt'": "r.txt", "sh -c 'pytest > " + link + "/x'": "x",
		"sh -c 'pytest > $DIR/x'": "$DIR/x", "sh -c 'pytest < in'": "", "sh -c 'pytest > /dev/null 2>&1'": "", "sh -c 'pytest > /tmp/x'": "", "sh -c 'pytest > ~/x'": "", "pytest": ""} {
		if f := Written(shell.Segments(cmd)[0].Words, d, d); f != q {
			t.Errorf("%s: %q", cmd, f)
		}
	}
}

// CA-26: the files the command names.
func TestReports(t *testing.T) {
	d := homeWith(t, map[string]string{"package.json": `{"scripts":{"test":"vitest run --coverage"}}`})
	for cmd, q := range map[string]string{
		"pytest --junitxml=r.xml": "sub/r.xml", "pytest --junitxml ../r.xml": "r.xml", "pytest --cov=x --cov-report=xml --cov-report html:cob": "sub/.coverage sub/coverage.xml sub/cob/",
		"pytest --cov-report=term": "", "vitest run --outputFile=o.json": "sub/o.json", "vitest run --reporter=junit --outputFile.junit=o.xml": "sub/o.xml",
		"jest --coverage": "sub/coverage/", "jest --coverage=false": "", "vitest run --coverage --coverage.reportsDirectory=c": "sub/c/",
		"npm test": "coverage/", "npm test -- --outputFile x.json": "coverage/ x.json", "flutter test --coverage": "sub/coverage/lcov.info", "pytest --junitxml=../../r.xml": "",
	} {
		cwd := filepath.Join(d, "sub")
		if strings.HasPrefix(cmd, "npm") {
			cwd = d
		}
		got := Reports(strings.Fields(cmd), cwd, d)
		w := strings.Fields(q)
		slices.Sort(w)
		slices.Sort(got)
		if !slices.Equal(got, w) {
			t.Errorf("%s: %q, expected %q", cmd, got, w)
		}
	}
}

// 0007, R-9: the ones that put in place what they need are any good in a folder with nothing
// installed.
func TestInstallsItself(t *testing.T) {
	d := homeWith(t, map[string]string{"package.json": `{"scripts":{"test":"vitest run","all":"npm ci && vitest run"}}`})
	for cmd, q := range map[string]bool{"uv run pytest": true, "npx vitest run": true, "npm run all": true, "uv sync && pytest": true, "pip install -r x && pytest": true, "python -m pip install x && pytest": true,
		"npm test": false, "pytest": false, "poetry run pytest": false, ".venv/bin/pytest": false, "npm exec vitest": true, "fvm exec uv run pytest": true, "fvm exec pytest": false} {
		if InstallsItself([]string{"bash", "-c", cmd}, d) != q {
			t.Errorf("%s", cmd)
		}
	}
	// What is installed is known afterwards only if the command could not end well without it.
	for cmd, q := range map[string]string{"npm ci && npm test": "node true", "npm ci --no-audit && vitest run": "node true", "yarn": "node true", "npm ci; vitest run": "node false", "npm ci || true": "node false",
		"npm ci | tee log": "node false", "npm install x && vitest run": "node false", "npm ci --omit=dev": "node false", "npm run all": "node false", "npm clean-install": "node true", "uv pip install x": "python false",
		"uv sync && pytest": "python false", "npm ci && pip install -r x": "node python false", "flutter pub get && flutter test": "dart false", "vitest run": " false", "uv run pytest": " false"} {
		ls, whole := Installs([]string{"bash", "-c", cmd}, d)
		if got := fmt.Sprintf("%s %v", strings.Join(ls, " "), whole); got != q {
			t.Errorf("%s: %s", cmd, got)
		}
	}
	for cmd, q := range map[string]int{"set -e; . .venv/bin/activate && cd x && pytest": 1, "test -f a && pytest && sleep 1": 1, "python x.py && pytest": 2} {
		if ps := Works(Parts([]string{"bash", "-c", cmd}, d)); len(ps) != q {
			t.Errorf("%s: %+v", cmd, ps)
		}
	}
}

// 0007, R-1: in a monorepo, a script of the root that goes into one of its packages is followed; one
// that goes where trun does not see is still a command of Node, and not nothing at all.
func TestWorkspaces(t *testing.T) {
	npm := homeWith(t, map[string]string{"package.json": `{"workspaces":["apps/*"],"scripts":{"test":"npm test -w web","all":"npm test --workspaces","loop":"npm run loop"}}`,
		"apps/web/package.json": `{"name":"web","scripts":{"test":"vitest run"}}`, "apps/api/package.json": `{"name":"api","scripts":{"test":"jest"}}`})
	pnpm := homeWith(t, map[string]string{"package.json": `{"scripts":{"test":"pnpm --filter @app/web test","rec":"pnpm -r test","up":"playwright test"}}`, "pnpm-workspace.yaml": "packages:\n  - \"apps/*\" # these\n  - 'libs/**'\n",
		"apps/web/package.json": `{"name":"@app/web","scripts":{"test":"vitest run"}}`, "libs/ui/package.json": `{"name":"@lib/ui","scripts":{"test":"jest"}}`})
	yarn := homeWith(t, map[string]string{"package.json": `{"workspaces":{"packages":["apps/*"]}}`, "apps/web/package.json": `{"name":"web","scripts":{"test":"vitest run"}}`})
	for _, c := range []struct{ root, in, cmd, says string }{
		{npm, "", "npm test", "vitest in apps/web: vitest run"},
		{npm, "", "npm test -w web -- a.test.js", "vitest in apps/web: vitest run a.test.js"},
		{npm, "", "npm test --workspace=apps/api", "jest in apps/api: jest"},
		{npm, "", "npm -w api run test --silent", "jest in apps/api: jest --silent"},
		{npm, "apps/web", "npm test", "vitest in apps/web: vitest run"},
		{npm, "", "npm run all", "npm in .: npm test --workspaces"},
		{npm, "", "npm test -w not-there", "npm in .: npm test -w not-there"},
		{npm, "", "npm run loop", "npm in .: npm run loop"},
		{pnpm, "", "pnpm test", "vitest in apps/web: vitest run"},
		{pnpm, "", "pnpm -F ./apps/web test a", "vitest in apps/web: vitest run a"},
		{pnpm, "", "pnpm --filter=ui test", "jest in libs/ui: jest"},
		{pnpm, "", "pnpm rec", "pnpm in .: pnpm -r test"},
		{pnpm, "", "pnpm --filter 'web...' test", "pnpm in .: pnpm --filter web... test"},
		{pnpm, "apps/web", "pnpm -w up", "playwright in .: playwright test"},
		{yarn, "", "yarn workspace web test", "vitest in apps/web: vitest run"},
		{yarn, "", "yarn workspace web run test --x", "vitest in apps/web: vitest run --x"},
	} {
		var got []string
		for _, p := range Parts([]string{"bash", "-c", c.cmd}, filepath.Join(c.root, c.in)) {
			in, _ := filepath.Rel(c.root, p.Dir)
			got = append(got, p.Runner+" in "+in+": "+strings.Join(p.Word, " "))
			if p.Language != "node" {
				t.Errorf("%s: %+v", c.cmd, p)
			}
		}
		if s := strings.Join(got, " | "); s != c.says {
			t.Errorf("%s: %s", c.cmd, s)
		}
	}
}
