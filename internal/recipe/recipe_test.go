package recipe

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"trun/internal/config"
)

// project makes a folder with those files. The name of an environment of Python, "x/.venv 3.14",
// holds what is installed in it, one package per line: `name 1.0: asks; asks`.
func project(t *testing.T, files map[string]string) string {
	t.Helper()
	d, _ := filepath.EvalSymlinks(t.TempDir())
	write := func(n, c string) {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(d, n)), 0o755)
		if err := os.WriteFile(filepath.Join(d, n), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for n, c := range files {
		e, version, ok := strings.Cut(n, " ")
		if !ok {
			write(n, c)
			continue
		}
		write(e+"/pyvenv.cfg", "home = /x/bin\nversion = "+version+".2\n")
		for l := range strings.Lines(c) {
			head, asks, _ := strings.Cut(strings.TrimSpace(l), ":")
			name, v, _ := strings.Cut(head, " ")
			if name == "" {
				continue
			}
			m := "Metadata-Version: 2.1\nName: " + name + "\nVersion: " + v + "\n"
			for a := range strings.SplitSeq(asks, ",") {
				if a = strings.TrimSpace(a); a != "" {
					m += "Requires-Dist: " + a + "\n"
				}
			}
			write(e+"/lib/python"+version+"/site-packages/"+name+"-"+v+".dist-info/METADATA", m+"\nName: not-this-one\n")
		}
	}
	return d
}

func asked(root, cwd string, argv ...string) Asked {
	a := Asked{Argv: argv, Cwd: filepath.Join(root, cwd), Root: root}
	_ = filepath.WalkDir(root, func(f string, e fs.DirEntry, _ error) error {
		rel, _ := filepath.Rel(root, f)
		if rel = filepath.ToSlash(rel); e.IsDir() && strings.HasSuffix(rel, "venv") {
			return fs.SkipDir
		} else if !e.IsDir() && Matters(rel) {
			a.Files = append(a.Files, rel)
		}
		return nil
	})
	return a
}

func of(root, cwd string, argv ...string) []Recipe { return Of(asked(root, cwd, argv...)) }

func installs(rs []Recipe) string {
	var r []string
	for _, x := range rs {
		for _, s := range x.Steps {
			r = append(r, s.Dir+"$ "+strings.TrimPrefix(strings.Join(s.Install, " "), "python -m pip install -q --disable-pip-version-check "))
		}
	}
	return strings.Join(r, " | ")
}

func TestDetect(t *testing.T) {
	d := project(t, map[string]string{"pnpm-lock.yaml": "", "apps/web/package.json": `{"scripts":{"test":"vitest run"}}`, "api/uv.lock": "", "api/a.py": "",
		"old/requirements.txt": "", "old/requirements-dev.txt": "", "app/pubspec.yaml": "", "npm/package.json": `{"scripts":{"test":"jest"}}`})
	both := func(in, to string) string {
		return in + "$ -r " + to + "requirements-dev.txt -r " + to + "requirements.txt"
	}
	for _, c := range []struct{ cmd, dir, installs, environ string }{
		// A package.json without a lockfile of its own uses the one further up.
		{"npm test", "apps/web", ".$ pnpm install --frozen-lockfile", ""},
		{"uv run pytest", "api", "api$ uv sync --frozen", "api/.venv"},
		{"pytest", "old", both("old", ""), "old/.venv"},
		// The environment has the name the command gives it there, and is where the command
		// looks for it.
		{"python manage.py test", "old", both("old", ""), "old/.venv"},
		{"venv/bin/python manage.py test", "old", both("old", ""), "old/venv"},
		{"venv/bin/pytest -n 2", "old", both("old", ""), "old/venv"},
		{"old/venv/bin/python old/manage.py test", "", both("old", ""), "old/venv"},
		{"../venv/bin/python -m pytest", "old/apps", both("old", ""), "old/venv"},
		{"sub/.venv/bin/python -m pytest", "old", both("old/sub", "../"), "old/sub/.venv"},
		{"env/bin/python manage.py test", "old", both("old", ""), "old/.venv"},
		{"flutter test", "app", "app$ flutter pub get", ""}, {"dart test", "app", "app$ dart pub get", ""},
		{"fvm flutter test --no-pub", "app", "app$ fvm flutter pub get", ""}, {"fvm dart test", "app", "app$ fvm dart pub get", ""}, {"fvm flutter analyze", "app", "app$ fvm flutter pub get", ""},
		{"go test ./...", "", "", ""}, {"make check", "", "", ""}, {"bash x.sh", "", "", ""},
	} {
		rs := of(d, c.dir, strings.Fields(c.cmd)...)
		environ := ""
		if len(rs) > 0 && rs[0].Python != nil {
			environ = rs[0].Python.Path
		}
		if installs(rs) != c.installs || environ != c.environ {
			t.Errorf("%s in %s: %q in %q", c.cmd, c.dir, installs(rs), environ)
		}
	}
	for _, line := range []string{"cd old && venv/bin/python manage.py test", "cd old && . venv/bin/activate && python manage.py test"} {
		if rs := of(d, "", "bash", "-c", line); installs(rs) != both("old", "") || rs[0].Python.Path != "old/venv" {
			t.Errorf("%s: %+v", line, rs)
		}
	}
	// A command with two languages needs both, and an earlier version understands them.
	rs := of(d, "", "bash", "-c", "cd old && pytest && cd ../apps/web && npm test")
	if len(rs) != 2 || rs[0].Language != Python3 || rs[1].Language != Node {
		t.Fatalf("%+v", rs)
	}
	if ss := Steps(rs); len(ss) != 2 || strings.Join(ss[0].Install, " ") != "/bin/sh -c python3 -m venv .venv && .venv/bin/python -m pip install -q --disable-pip-version-check -r requirements-dev.txt -r requirements.txt" ||
		!slices.Equal(ss[0].Lockfiles, []string{"requirements-dev.txt", "requirements.txt"}) || ss[1].Install[0] != "pnpm" {
		t.Errorf("%+v", ss)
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
		d := project(t, map[string]string{"package.json": pkg, "package-lock.json": ""})
		rs := of(d, "", "vitest", "run")
		if len(rs) != 1 || strings.Join(rs[0].Steps[0].Install, " ") != q || rs[0].Steps[0].ToolName != "npm" {
			t.Errorf("%s: %+v", pkg, rs)
		}
	}
	d := project(t, map[string]string{"package.json": `{"packageManager":"npm@10.8.2"}`})
	if rs := of(d, "", "vitest"); strings.Join(rs[0].Steps[0].Install, " ") != "npm exec --yes -- npm@10.8.2 install --no-package-lock --no-audit --no-fund" {
		t.Errorf("without a lockfile: %+v", rs)
	}
}

// CA-1: only the file of what is installed here goes, with the ones it includes, and its
// environment is the one here.
func TestTheOneInstalledHere(t *testing.T) {
	d := project(t, map[string]string{"backend/requirements/base.txt": "django==5.2\n", "backend/requirements/dev.txt": "-r base.txt\npytest==8.3  # the tests\n",
		"backend/requirements/prod.txt": "-r base.txt\ngunicorn==23.0\n", "backend/manage.py": "",
		"backend/.venv 3.14": "Django 5.2: asgiref (>=3.8)\nasgiref 3.9\npytest 8.3: iniconfig, colorama; sys_platform == \"win32\"\niniconfig 2.0\npip 25.0"})
	for _, x := range [][2]string{{"backend", "pytest"}, {"backend/apps", "pytest"}, {"", "backend/.venv/bin/pytest backend"}} {
		rs := of(d, x[0], strings.Fields(x[1])...)
		if installs(rs) != "backend$ -r requirements/dev.txt" || *rs[0].Python != (Python{"3.14", "backend/.venv"}) || len(rs[0].ByHand)+len(rs[0].Others) > 0 ||
			!slices.Equal(rs[0].Steps[0].Lockfiles, []string{"requirements/dev.txt", "requirements/base.txt"}) || rs[0].Dir != "backend" {
			t.Errorf("%s: %+v", x[0], rs)
		}
		if !slices.Equal(Tools(rs), []string{"python", "python3.14"}) {
			t.Errorf("%q", Tools(rs))
		}
	}
}

// CA-2: the fewest files that bring everything installed here that some file names.
func TestFewestFiles(t *testing.T) {
	is := "pytest 8.3: iniconfig\niniconfig 2.0\nfastapi 0.115: pydantic (>=2), starlette\npydantic 2.9\nstarlette 0.40\nmarkupsafe 3.0\njinja2 3.1: MarkupSafe>=2.0"
	files := map[string]string{"services/requirements-dev.txt": "pytest\njinja2\n", "services/docker/requirements.txt": "fastapi==0.115\n",
		"docs/requirements.txt": "MarkupSafe==3.0 --hash=sha256:aa\nsphinx==8.0 --hash=sha256:bb\n", "services/.venv 3.12": is}
	d := project(t, files)
	if rs := of(d, "services", "pytest"); installs(rs) != "services$ -r docker/requirements.txt -r requirements-dev.txt" {
		t.Errorf("%+v", rs)
	}
	// Two that are worth the same: the one that names fewer packages that are not here, the
	// closest one and, at the end, the alphabet.
	for _, c := range []struct {
		files  map[string]string
		chosen string
	}{
		{map[string]string{"a/requirements.txt": "pytest\nother\n", "b/requirements.txt": "pytest\n"}, "b/requirements.txt"},
		{map[string]string{"a/requirements.txt": "pytest\n", "app/requirements.txt": "pytest\n"}, "app/requirements.txt"},
		{map[string]string{"b/requirements.txt": "pytest\n", "a/requirements.txt": "pytest\n"}, "a/requirements.txt"},
		{map[string]string{"b/requirements.txt": "pytest\n", "a/requirements.txt": "pytest\nwin; sys_platform == 'win32'\n"}, "a/requirements.txt"},
	} {
		c.files[".venv 3.12"] = is
		d := project(t, c.files)
		_ = os.MkdirAll(filepath.Join(d, "app"), 0o755)
		for range 20 {
			if rs := of(d, "app", "pytest"); installs(rs) != ".$ -r "+c.chosen {
				t.Fatalf("%v: %s", c.files, installs(rs))
			}
		}
	}
	// With hashes in one and not in the other, each on its own.
	d = project(t, map[string]string{"requirements.txt": "pytest==8.3 \\\n  --hash=sha256:aa\n", "requirements-api.txt": "fastapi[standard]\n", ".venv 3.12": is})
	if rs := of(d, "", "pytest"); installs(rs) != ".$ -r requirements-api.txt | .$ -r requirements.txt" {
		t.Errorf("%+v", rs)
	}
	// An extra is only what it asks for if the file names it.
	is = "pytest 8.3\nuvicorn 0.32: httptools; extra == \"standard\"\nhttptools 0.6"
	for asks, q := range map[string]string{"uvicorn[standard]": ".$ -r requirements.txt", "uvicorn": ".$ -r requirements.txt -r tools/requirements.txt"} {
		d = project(t, map[string]string{"requirements.txt": "pytest\n" + asks + "\n", "tools/requirements.txt": "httptools\nblack\n", ".venv 3.12": is})
		if rs := of(d, "", "pytest"); installs(rs) != q {
			t.Errorf("%s: %s", asks, installs(rs))
		}
	}
}

// What a file installs from a folder is relative to where pip runs, not to the file.
func TestFolders(t *testing.T) {
	d := project(t, map[string]string{"api/pyproject.toml": "", "api/requirements/dev.txt": "-e .[tests]\npytest\n", ".venv 3.12": "pytest 8.3\nthe-api 0.1"})
	rs := of(d, "api", "pytest")
	if installs(rs) != "api$ -r requirements/dev.txt" || rs[0].Python.Path != ".venv" {
		t.Errorf("%+v", rs)
	}
	if ss := Steps(rs); !strings.HasSuffix(ss[0].Install[2], " && (cd api && ../.venv/bin/python -m pip install -q --disable-pip-version-check -r requirements/dev.txt)") {
		t.Errorf("%+v", ss)
	}
}

// CA-3: what was put by hand is named and not installed; what another package asks for is not named.
func TestByHand(t *testing.T) {
	d := project(t, map[string]string{"requirements.txt": "pytest==8.0\nruff==0.7\n", ".venv 3.12": "pytest 8.3: iniconfig, pluggy; extra == \"dev\"\niniconfig 2.0\npluggy 1.5\nruff 0.7\ncompany-tools 1.4\nsetuptools 75\nwheel 0.44"})
	rs := of(d, "", "pytest")
	if !slices.Equal(rs[0].ByHand, []Package{{Name: "company-tools", Here: "1.4"}}) || !slices.Equal(rs[0].Others, []Package{{"pytest", "8.3", "8.0"}}) || strings.Contains(installs(rs), "company") {
		t.Errorf("%+v", rs)
	}
}

// CA-9 and R-6: a new worktree uses what the last one that worked did, if its files are there.
func TestLastOneThatWorked(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	files := map[string]string{"app/requirements/dev.txt": "pytest\n", "app/requirements/docs.txt": "sphinx\n", "app/venv 3.14": "pytest 8.3"}
	d := project(t, files)
	rs := of(d, "app", "pytest")
	if err := Remember("web", "app", rs); err != nil {
		t.Fatal(err)
	}
	delete(files, "app/venv 3.14")
	d = project(t, files)
	a := asked(d, "app", "pytest")
	a.Last = Last("web", "app")
	again := Of(a)
	if len(again) != 1 || again[0].ID != rs[0].ID || again[0].From != Remembered || again[0].Python.Path != "app/venv" {
		t.Errorf("%+v\n%+v", rs, again)
	}
	if a.Last = Last("another", "app"); len(Of(a)) != 0 {
		t.Errorf("%+v", Of(a))
	}
	delete(files, "app/requirements/dev.txt")
	files["app/requirements.txt"] = "pytest\n"
	a = asked(project(t, files), "app", "pytest")
	a.Last = Last("web", "app")
	if again = Of(a); installs(again) != "app$ -r requirements.txt" || again[0].Python.Version != "3.14" {
		t.Errorf("without its file, those of the folder: %+v", again)
	}
	// With a lockfile, only the version and the path are needed.
	d = project(t, map[string]string{"uv.lock": "1", ".venv 3.13": ""})
	rs = of(d, "", "uv", "run", "pytest")
	_ = Remember("uv", ".", rs)
	a = asked(project(t, map[string]string{"uv.lock": "1"}), "", "uv", "run", "pytest")
	a.Last = Last("uv", ".")
	if again = Of(a); again[0].ID != rs[0].ID || again[0].Python.Version != "3.13" {
		t.Errorf("%+v", again)
	}
}

// R-1: which changes make it another recipe, and which only install again.
func TestSameRecipe(t *testing.T) {
	files := map[string]string{"package.json": "{}", "package-lock.json": "1", "requirements.txt": "-r base.txt\n-c limits.txt\n", "base.txt": "pytest\n", "limits.txt": "", ".venv 3.12": "pytest 8.3",
		"db/schema.prisma": "1", "apps/a/package.json": "{}", ".npmrc": ""}
	d := project(t, files)
	py, js := of(d, "", "pytest")[0], of(d, "", "vitest")[0]
	if !slices.Equal(js.Steps[0].Files, []string{".npmrc", "apps/a/package.json", "db/schema.prisma", "package.json"}) || len(py.Steps[0].Files) > 0 {
		t.Errorf("%+v %+v", js, py)
	}
	for _, c := range []struct {
		file, content string
		py, js        bool // it is another recipe
	}{
		{"package.json", "{ }", false, false}, {"db/schema.prisma", "2", false, false}, {"src/a.py", "x", false, false}, {"package-lock.json", "2", false, true},
		{"base.txt", "pytest\nx\n", true, false}, {"limits.txt", "x<2", true, false}, {".venv/pyvenv.cfg", "version_info = 3.13.1.final.0", true, false},
	} {
		d := project(t, files)
		_ = os.MkdirAll(filepath.Join(d, path.Dir(c.file)), 0o755)
		_ = os.WriteFile(filepath.Join(d, c.file), []byte(c.content), 0o644)
		_ = os.Rename(filepath.Join(d, ".venv/lib/python3.12"), filepath.Join(d, ".venv/lib/python3.x"))
		if a, b := of(d, "", "pytest")[0].ID != py.ID, of(d, "", "vitest")[0].ID != js.ID; a != c.py || b != c.js {
			t.Errorf("%s: %t %t", c.file, a, b)
		}
	}
}

// R-2: what the project declares rules over what is detected, language by language and folder by
// folder.
func TestDeclared(t *testing.T) {
	d := project(t, map[string]string{"services/requirements.txt": "pytest\n", "services/docker/requirements.txt": "-r more.txt\n", "services/docker/more.txt": "", "services/venv 3.12": "pytest 8.3",
		"package-lock.json": "", "package.json": "{}", "codegen.yml": ""})
	a := asked(d, "services", "bash", "-c", "pytest && vitest run")
	a.Config = &config.Project{Root: d}
	a.Config.Dependencies.Steps = []config.Step{{For: "python", In: "services", Install: "pip install -r docker/requirements.txt", DependsOn: []string{"docker/requirements.txt", "../codegen.yml"}},
		{For: "python", In: "services", Install: "python gen.py"}, {For: "python", In: "other", Install: "no"}}
	rs := Of(a)
	if installs(rs) != "services$ /bin/sh -c pip install -r docker/requirements.txt | services$ /bin/sh -c python gen.py | .$ npm ci --no-audit --no-fund" || *rs[0].Python != (Python{"3.12", "services/venv"}) {
		t.Errorf("%+v", rs)
	}
	if s := rs[0].Steps[0]; !slices.Equal(s.Lockfiles, []string{"docker/requirements.txt", "docker/more.txt"}) || !slices.Equal(s.Files, []string{"../codegen.yml"}) {
		t.Errorf("%+v", s)
	}
	// It is worth for the folders inside, and there they are the ones of the nearest one.
	inner := project(t, map[string]string{"app/requirements.txt": "", "app/api/x.py": "", "app/tools/x.py": ""})
	b := asked(inner, "app/api", "pytest")
	b.Config = &config.Project{Root: inner}
	b.Config.Dependencies.Steps = []config.Step{{For: "python", In: ".", Install: "outer"}, {For: "python", In: "app", Install: "near"}, {For: "python", In: "app/tools", Install: "beside"}}
	if rs := Of(b); installs(rs) != "app$ /bin/sh -c near" {
		t.Errorf("%+v", rs)
	}
	// Nothing is detected, and the environment the command names is not here: the version is that of the
	// last one that worked (R-6).
	b.Config.Dependencies.Steps = b.Config.Dependencies.Steps[1:2]
	b.Root, b.Cwd, b.Files = project(t, map[string]string{"app/x.py": ""}), "", nil
	b.Config.Root, b.Cwd = b.Root, filepath.Join(b.Root, "app")
	b.Argv, b.Last = []string{".venv/bin/pytest"}, func(string) *Saved { return &Saved{Python: &Python{Version: "3.14", Path: "app/.venv"}} }
	if rs := Of(b); len(rs) != 1 || rs[0].Python == nil || *rs[0].Python != (Python{"3.14", "app/.venv"}) {
		t.Errorf("%+v", rs)
	}
	// The only one there is, from a folder that has nothing.
	a.Config.Dependencies.Steps = a.Config.Dependencies.Steps[2:]
	a.Cwd, a.Argv = d, []string{"pytest"}
	a.Files = nil
	if rs = Of(a); installs(rs) != "other$ /bin/sh -c no" || rs[0].Python.Path != "other/.venv" {
		t.Errorf("%+v", rs)
	}
	// `install` replaces everything.
	a.Config.Dependencies.Steps, a.Config.Dependencies.Install = nil, "make deps"
	if rs = Of(a); installs(rs) != ".$ /bin/sh -c make deps" || rs[0].Language != "" || !slices.Equal(rs[0].Steps[0].Lockfiles, []string{"package-lock.json"}) {
		t.Errorf("%+v", rs)
	}
}

// With more files than can be tried in every way, it still ends and brings everything.
func TestManyFiles(t *testing.T) {
	files, is := map[string]string{}, ""
	for i := range 60 {
		files[fmt.Sprintf("p%02d/requirements.txt", i)] = fmt.Sprintf("a%d\nb%d\n", i, i/2)
		is += fmt.Sprintf("a%d 1\nb%d 1\n", i, i)
	}
	files[".venv 3.12"] = is
	if rs := of(project(t, files), "", "pytest"); strings.Count(installs(rs), "-r ") != 60 {
		t.Errorf("%s", installs(rs))
	}
}

// 0008, R-4 and CA-5: the version of Flutter is part of the recipe if the command goes through fvm.
func TestFlutterVersion(t *testing.T) {
	d := project(t, map[string]string{".fvmrc": `{"flutter": "3.47.9"}`, "app/pubspec.lock": "x"})
	through := of(d, "app", "fvm", "flutter", "test", "--no-pub")
	if len(through) != 1 || through[0].Flutter != "3.47.9" || !slices.Equal(Tools(through), []string{"fvm", "flutter3.47.9"}) {
		t.Fatalf("%+v", through)
	}
	if rs := of(d, "", "fvm", "exec", "sh", "-c", "cd app && flutter test"); rs[0].ID != through[0].ID {
		t.Errorf("inside an exec it is the same: %+v", rs)
	}
	if rs := of(d, "app", "flutter", "test"); rs[0].Flutter != "" || rs[0].ID == through[0].ID || !slices.Equal(Tools(rs), []string{"flutter"}) {
		t.Errorf("without fvm it is the one of the PATH: %+v", rs)
	}
	if err := os.WriteFile(filepath.Join(d, ".fvmrc"), []byte(`{"flutter": "3.48.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if rs := of(d, "app", "fvm", "flutter", "test", "--no-pub"); rs[0].ID == through[0].ID || rs[0].Flutter != "3.48.0" {
		t.Errorf("with another version it is another recipe: %+v", rs)
	}
}
