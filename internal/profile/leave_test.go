package profile

import (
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
	if r := Alias([]string{"bash", "-c", "pytest " + e + "/web"}, nil, d, d); r[e] != d {
		t.Errorf("inside a sh -c: %v", r)
	}
	sub := filepath.Join(filepath.Dir(e), "sub")
	_ = os.Symlink(d+"/web", sub)
	if r := Alias([]string{"pytest", sub + "/a.py", "/etc/hosts", "/not/there"}, nil, d, d); len(r) != 1 || r[sub] != d+"/web" {
		t.Errorf("a link to a folder inside: %v", r)
	}
}

func TestDependenciesAndTools(t *testing.T) {
	d := homeWith(t, map[string]string{"pnpm-lock.yaml": "", "apps/web/package.json": `{"scripts":{"test":"vitest run"}}`, "api/uv.lock": "", "api/a.py": "",
		"old/requirements.txt": "", "old/requirements-dev.txt": "", "app/pubspec.yaml": "", "npm/package.json": `{"scripts":{"test":"jest"}}`})
	pip := func(venvDir string) string {
		return "/bin/sh -c python3 -m venv " + venvDir + " && " + venvDir + "/bin/python -m pip install -q --disable-pip-version-check -r requirements-dev.txt -r requirements.txt"
	}
	cases := []struct{ cmd, dir, installs, en, uses string }{
		{"npm test", "apps/web", "pnpm install --frozen-lockfile", ".", "node npm pnpm"},
		{"uv run pytest", "api", "uv sync --frozen", "api", "uv"},
		{"pytest", "old", pip(".venv"), "old", "python"},
		// The environment has the name the command gives it there, and is where the command
		// looks for it.
		{"python manage.py test", "old", pip(".venv"), "old", "python"},
		{"venv/bin/python manage.py test", "old", pip("venv"), "old", "python"},
		{"venv/bin/pytest -n 2", "old", pip("venv"), "old", "python"},
		{"old/venv/bin/python old/manage.py test", "", pip("venv"), "old", "python"},
		{"../venv/bin/python -m pytest", "old/apps", pip("venv"), "old", "python"},
		{"sub/.venv/bin/python -m pytest", "old", pip("sub/.venv"), "old", "python"},
		{"env/bin/python manage.py test", "old", pip(".venv"), "old", "python"},
		{"flutter test", "app", "flutter pub get", "app", "flutter"},
		{"dart test", "app", "dart pub get", "app", "dart"},
		{"npm test", "npm", "npm install --no-package-lock --no-audit --no-fund", "npm", "node npm"},
		{"go test ./...", "", "", "", "go"}, {"make check", "", "", "", "make"}, {"bash x.sh", "", "", "", ""},
	}
	// A package.json without a lockfile of its own uses the one further up.
	os.Remove(filepath.Join(d, "x"))
	for _, c := range cases {
		argv, cwd := strings.Fields(c.cmd), filepath.Join(d, c.dir)
		root := d
		if c.dir == "npm" {
			root = cwd
			c.en = "."
		}
		ds := Dependencies(argv, cwd, root)
		in, en := "", ""
		if len(ds) > 0 {
			in, en = strings.Join(ds[0].Install, " "), ds[0].Dir
		}
		if in != c.installs || en != c.en {
			t.Errorf("%s in %s installs %q in %q", c.cmd, c.dir, in, en)
		}
		if h := strings.Join(Tools(argv, cwd, ds), " "); h != c.uses {
			t.Errorf("%s in %s uses %q, not %q", c.cmd, c.dir, h, c.uses)
		}
	}
	for _, line := range []string{"cd old && venv/bin/python manage.py test", "cd old && . venv/bin/activate && python manage.py test"} {
		if ds := Dependencies([]string{"bash", "-c", line}, d, d); len(ds) != 1 || strings.Join(ds[0].Install, " ") != pip("venv") || ds[0].Dir != "old" {
			t.Errorf("%s installs %+v", line, ds)
		}
	}
	for cmd, q := range map[string]string{"xcodebuild -scheme x": "macos", "flutter build ipa --release": "macos", "flutter build apk": "", "flutter test": ""} {
		if r := strings.Join(Needs(strings.Fields(cmd), d), " "); r != q {
			t.Errorf("%s requires %q", cmd, r)
		}
	}
}

// R-14: npm installs with the version the project pins, if it is one and exact.
func TestNpmVersion(t *testing.T) {
	ci := "ci --no-audit --no-fund"
	for pkg, q := range map[string]string{
		`{"packageManager":"npm@10.8.2"}`:                                  "npm exec --yes -- npm@10.8.2 " + ci,
		`{"packageManager":"npm@10.8.2+sha512.abc"}`:                       "npm exec --yes -- npm@10.8.2 " + ci,
		`{"packageManager":"npm@11.0.0-pre.1","engines":{"npm":"10.8.2"}}`: "npm exec --yes -- npm@11.0.0-pre.1 " + ci,
		`{"engines":{"node":">=22","npm":"10.8.2"}}`:                       "npm exec --yes -- npm@10.8.2 " + ci,
		`{"engines":{"npm":">=10"}}`:                                       "npm " + ci,
		`{"engines":["node"]}`:                                             "npm " + ci,
		`{"packageManager":"npm@file:../other"}`:                           "npm " + ci,
		`{"packageManager":"npm@latest"}`:                                  "npm " + ci,
		`{"packageManager":"pnpm@9.0.0"}`:                                  "npm " + ci,
		`{}`:                                                               "npm " + ci,
		`not json`:                                                         "npm " + ci,
	} {
		d := homeWith(t, map[string]string{"package.json": pkg, "package-lock.json": ""})
		ds := Dependencies([]string{"vitest", "run"}, d, d)
		if len(ds) != 1 || strings.Join(ds[0].Install, " ") != q || ds[0].ToolName != "npm" {
			t.Errorf("%s: %+v", pkg, ds)
		}
	}
	d := homeWith(t, map[string]string{"package.json": `{"packageManager":"npm@10.8.2"}`})
	if ds := Dependencies([]string{"vitest"}, d, d); strings.Join(ds[0].Install, " ") != "npm exec --yes -- npm@10.8.2 install --no-package-lock --no-audit --no-fund" {
		t.Errorf("without a lockfile: %+v", ds)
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
		{"make", "", false, false}, {"flutter build apk", "", false, false}, {"python x.py", "", false, false},
	}
	for _, c := range cases {
		s, knowledge, kinds := Leaves(strings.Fields(c.cmd), d, d)
		if strings.Join(s, " ") != c.leaves || knowledge != c.knowledge || kinds != c.kinds {
			t.Errorf("%s: leaves %q, known %v, types %v", c.cmd, s, knowledge, kinds)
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
