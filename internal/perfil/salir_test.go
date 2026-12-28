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
func TestNoSale(t *testing.T) {
	d := homeWith(t, map[string]string{"package.json": `{"scripts":{"test":"vitest run","test:snap":"vitest run -u","test:rama":"jest --changedSince=main","test:mira":"jest --watch","test:ve":"vitest watch",
		"pretest:pre":"eslint --fix .","test:pre":"jest","lint":"eslint src"}}`, "web/a.test.ts": ""})
	cases := []struct{ cmd, why string }{
		{"vitest run", ""}, {"npm test", ""}, {"npm test -- src/a", ""}, {"npm run lint", ""},
		{"vitest run -u", "reescribe"}, {"jest --updateSnapshot", "reescribe"}, {"npm test -- -u", "reescribe"}, {"pytest --snapshot-update", "reescribe"},
		{"npx playwright test --update-snapshots=all", "reescribe"}, {"flutter test --update-goldens", "reescribe"},
		{"npm run test:snap", "reescribe"}, {"pnpm test:snap", "reescribe"}, {"npm run test:pre", "reescribe"},
		{"jest -o", "historial"}, {"jest --onlyChanged", "historial"}, {"vitest run --changed", "historial"}, {"vitest run --changed=HEAD~1", "historial"},
		{"npx playwright test --only-changed", "historial"}, {"npm run test:rama", "historial"}, {"nx affected -t test", "historial"},
		{"pytest -o log_cli=true", ""}, {"python -u -m pytest", ""},
		{"pytest /usr/share/x", "fuera del proyecto"}, {"pytest --junitxml=/tmp/r.xml", "fuera del proyecto"}, {"pytest ../otro", "fuera del proyecto"},
		{"pytest " + d + "/web", ""}, {"bash -c 'pytest /usr/share/x'", "fuera del proyecto"}, {"bash -c 'cd web && jest ../src'", ""},
		{"vitest run -t '/api/usuarios devuelve 200'", ""}, {"jest --testNamePattern=/no-existe/x", ""}, {"/usr/bin/env pytest", ""}, {"/usr/bin/python3 -m pytest", "fuera del proyecto"},
		{"npm run test:mira", "watch"}, {"npm run test:ve", "watch"}, {"npm test -- --watch", "watch"}, {"vitest run --update", "reescribe"}, {"flutter pub upgrade --update", ""},
		{"pytest ./../otro", "fuera del proyecto"}, {"pytest web/../../otro", "fuera del proyecto"}, {"pytest -c ./../x.ini", "fuera del proyecto"}, {"pytest --rootdir=./../x", "fuera del proyecto"},
		{"pytest -c../x.ini", "fuera del proyecto"}, {"pytest web/../web/a.py", ""}, {"go test ./...", ""}, {"bash -c 'cd .. && pytest'", "fuera del proyecto"}, {"bash -c 'cat ~/x'", "fuera del proyecto"},
		{"pytest datos/a.csv", "fuera del proyecto"}, {"pytest " + d + "/datos/a.csv", "fuera del proyecto"}, {"pytest dentro/a.test.ts", ""}, {".venv/bin/python -m pytest", ""},
		{"venv/bin/python manage.py test --noinput", ""}, {"/usr/x/venv/bin/python manage.py test", "fuera del proyecto"},
		{"CONF=/etc/x pytest", "fuera del proyecto"}, {"URL=http://localhost:3000/a pytest", ""},
	}
	away := t.TempDir()
	_ = os.WriteFile(filepath.Join(away, "a.csv"), nil, 0o644)
	_ = os.MkdirAll(filepath.Join(d, ".venv/bin"), 0o755)
	for n, a := range map[string]string{"datos": away, "dentro": "web", ".venv/bin/python": "/bin/sh"} {
		if err := os.Symlink(a, filepath.Join(d, n)); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range cases {
		s := shell.Segments(c.cmd)
		vars, argv := Assignments(s[0].Words)
		if m := StaysHere(argv, vars, d, d); (m == "") != (c.why == "") || !strings.Contains(m, c.why) {
			t.Errorf("%-45s → %q, se esperaba %q", c.cmd, m, c.why)
		}
	}
	if m := StaysHere([]string{"pytest", "../src"}, nil, d+"/web", d); m != "" {
		t.Errorf("subir sin salir del proyecto: %q", m)
	}
}

// CA-6: the project's paths written another way are recognised.
func TestAlias(t *testing.T) {
	d := homeWith(t, map[string]string{"web/a.py": "", "package.json": `{"scripts":{"test":"jest /no/existe"}}`})
	e := filepath.Join(t.TempDir(), "enlace")
	if err := os.Symlink(d, e); err != nil {
		t.Fatal(err)
	}
	if r := Alias([]string{"pytest", e + "/web/a.py", "--rootdir=" + e, d + "/web"}, []string{"X=" + e + "/web/no-esta"}, d, d); len(r) != 1 || r[e] != d {
		t.Errorf("%v", r)
	}
	if r := Alias([]string{"bash", "-c", "pytest " + e + "/web"}, nil, d, d); r[e] != d {
		t.Errorf("dentro de un sh -c: %v", r)
	}
	sub := filepath.Join(filepath.Dir(e), "sub")
	_ = os.Symlink(d+"/web", sub)
	if r := Alias([]string{"pytest", sub + "/a.py", "/etc/hosts", "/no/existe"}, nil, d, d); len(r) != 1 || r[sub] != d+"/web" {
		t.Errorf("un enlace a una carpeta de dentro: %v", r)
	}
}

func TestDependenciasYHerramientas(t *testing.T) {
	d := homeWith(t, map[string]string{"pnpm-lock.yaml": "", "apps/web/package.json": `{"scripts":{"test":"vitest run"}}`, "api/uv.lock": "", "api/a.py": "",
		"viejo/requirements.txt": "", "viejo/requirements-dev.txt": "", "app/pubspec.yaml": "", "npm/package.json": `{"scripts":{"test":"jest"}}`})
	pip := func(venvDir string) string {
		return "/bin/sh -c python3 -m venv " + venvDir + " && " + venvDir + "/bin/python -m pip install -q --disable-pip-version-check -r requirements-dev.txt -r requirements.txt"
	}
	cases := []struct{ cmd, dir, installs, en, uses string }{
		{"npm test", "apps/web", "pnpm install --frozen-lockfile", ".", "node npm pnpm"},
		{"uv run pytest", "api", "uv sync --frozen", "api", "uv"},
		{"pytest", "viejo", pip(".venv"), "viejo", "python"},
		// The environment has the name the command gives it there, and is where the command
		// looks for it.
		{"python manage.py test", "viejo", pip(".venv"), "viejo", "python"},
		{"venv/bin/python manage.py test", "viejo", pip("venv"), "viejo", "python"},
		{"venv/bin/pytest -n 2", "viejo", pip("venv"), "viejo", "python"},
		{"viejo/venv/bin/python viejo/manage.py test", "", pip("venv"), "viejo", "python"},
		{"../venv/bin/python -m pytest", "viejo/apps", pip("venv"), "viejo", "python"},
		{"sub/.venv/bin/python -m pytest", "viejo", pip("sub/.venv"), "viejo", "python"},
		{"env/bin/python manage.py test", "viejo", pip(".venv"), "viejo", "python"},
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
			t.Errorf("%s en %s instala %q en %q", c.cmd, c.dir, in, en)
		}
		if h := strings.Join(Tools(argv, cwd, ds), " "); h != c.uses {
			t.Errorf("%s en %s usa %q, no %q", c.cmd, c.dir, h, c.uses)
		}
	}
	for _, line := range []string{"cd viejo && venv/bin/python manage.py test", "cd viejo && . venv/bin/activate && python manage.py test"} {
		if ds := Dependencies([]string{"bash", "-c", line}, d, d); len(ds) != 1 || strings.Join(ds[0].Install, " ") != pip("venv") || ds[0].Dir != "viejo" {
			t.Errorf("%s instala %+v", line, ds)
		}
	}
	for cmd, q := range map[string]string{"xcodebuild -scheme x": "macos", "flutter build ipa --release": "macos", "flutter build apk": "", "flutter test": ""} {
		if r := strings.Join(Needs(strings.Fields(cmd), d), " "); r != q {
			t.Errorf("%s exige %q", cmd, r)
		}
	}
}

// R-14: npm installs with the version the project pins, if it is one and exact.
func TestVersionDeNpm(t *testing.T) {
	ci := "ci --no-audit --no-fund"
	for pkg, q := range map[string]string{
		`{"packageManager":"npm@10.8.2"}`:                                  "npm exec --yes -- npm@10.8.2 " + ci,
		`{"packageManager":"npm@10.8.2+sha512.abc"}`:                       "npm exec --yes -- npm@10.8.2 " + ci,
		`{"packageManager":"npm@11.0.0-pre.1","engines":{"npm":"10.8.2"}}`: "npm exec --yes -- npm@11.0.0-pre.1 " + ci,
		`{"engines":{"node":">=22","npm":"10.8.2"}}`:                       "npm exec --yes -- npm@10.8.2 " + ci,
		`{"engines":{"npm":">=10"}}`:                                       "npm " + ci,
		`{"engines":["node"]}`:                                             "npm " + ci,
		`{"packageManager":"npm@file:../otro"}`:                            "npm " + ci,
		`{"packageManager":"npm@latest"}`:                                  "npm " + ci,
		`{"packageManager":"pnpm@9.0.0"}`:                                  "npm " + ci,
		`{}`:                                                               "npm " + ci,
		`no es json`:                                                       "npm " + ci,
	} {
		d := homeWith(t, map[string]string{"package.json": pkg, "package-lock.json": ""})
		ds := Dependencies([]string{"vitest", "run"}, d, d)
		if len(ds) != 1 || strings.Join(ds[0].Install, " ") != q || ds[0].ToolName != "npm" {
			t.Errorf("%s: %+v", pkg, ds)
		}
	}
	d := homeWith(t, map[string]string{"package.json": `{"packageManager":"npm@10.8.2"}`})
	if ds := Dependencies([]string{"vitest"}, d, d); strings.Join(ds[0].Install, " ") != "npm exec --yes -- npm@10.8.2 install --no-package-lock --no-audit --no-fund" {
		t.Errorf("sin lockfile: %+v", ds)
	}
}

// R-9: what a build leaves.
func TestDeja(t *testing.T) {
	d := homeWith(t, map[string]string{"package.json": `{"scripts":{"build":"tsc && vite build","build:web":"cd apps/web && next build","build:raro":"node gen.js && next build",
		"build:env":"cross-env NODE_ENV=production next build","prebuild:pre":"node antes.js","build:pre":"next build","types":"tsc -p web",
		"limpia":"rm -rf dist","build:limpio":"rimraf dist && rm -rf dist/viejo && vite build","build:borra":"rm -rf dist coverage && vite build"}}`,
		"tsconfig.json": `{"compilerOptions":{"noEmit": true}}`, "web/tsconfig.json": "{}"})
	cases := []struct {
		cmd, leaves      string
		knowledge, kinds bool
	}{
		{"next build", ".next", true, false}, {"npx next build", ".next", true, false}, {"vite build", "dist", true, false}, {"vite build --outDir pub", "pub", true, false},
		{"tsc", "", true, true}, {"tsc --noEmit", "", true, true}, {"tsc -p web", "", false, false}, {"tsc -b", "", false, false}, {"tsc -p web --noEmit", "", true, true},
		{"npm run build", "dist", true, false}, {"npm run build:web", "apps/web/.next", true, false}, {"npm run build:raro", "", false, false},
		{"npm run build:env", ".next", true, false}, {"npm run build:pre", "", false, false}, {"npm run types", "", false, false},
		{"rm -rf dist", "", false, false}, {"npm run limpia", "", false, false}, {"npm run build:limpio", "dist", true, false}, {"npm run build:borra", "", false, false},
		{"make", "", false, false}, {"flutter build apk", "", false, false}, {"python x.py", "", false, false},
	}
	for _, c := range cases {
		s, knowledge, kinds := Leaves(strings.Fields(c.cmd), d, d)
		if strings.Join(s, " ") != c.leaves || knowledge != c.knowledge || kinds != c.kinds {
			t.Errorf("%s: deja %q, sabe %v, tipos %v", c.cmd, s, knowledge, kinds)
		}
	}
}

// CA-26: the files the command names.
func TestInformes(t *testing.T) {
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
			t.Errorf("%s: %q, se esperaba %q", cmd, got, w)
		}
	}
}
