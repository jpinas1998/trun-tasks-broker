package profile

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"trun/core/config"
	"trun/core/shell"
)

// 0016, CA-10: each program of R-9, with what only checks, with what rewrites the code, with what
// leaves a file and waiting for changes.
func TestKnownChecks(t *testing.T) {
	const (
		checks, rewrites, leaves, stays, waits = "checks", "rewrites", "leaves a file", "stays", "waits"
		script                                 = "script"
	)
	for _, c := range []struct{ cmd, is string }{
		{"ruff check .", checks},
		{"venv/bin/ruff check --output-format=github .", checks},
		{"uv run ruff check", checks},
		{"python -m ruff --config ruff.toml check .", checks},
		{"ruff check --diff .", checks},
		{"ruff check --fix .", rewrites},
		{"ruff check --fix-only .", rewrites},
		{"ruff check --add-noqa .", rewrites},
		{"ruff check -o out.txt .", leaves},
		{"ruff check --output-file=out.txt .", leaves},
		{"ruff check -oout.txt .", leaves},
		{"ruff check -qoout.txt .", leaves},
		{"ruff check --watch .", waits},
		{"ruff check -w .", waits},
		{"ruff check -qw .", waits},
		{"ruff check -oreview.txt .", leaves},
		{"ruff rule E501", script},
		{"ruff clean", script},
		{"ruff format --check .", checks},
		{"ruff format --diff .", checks},
		{"ruff format .", rewrites},
		{"black --check src", checks},
		{"black --diff src", checks},
		{"black src", rewrites},
		{"isort -c src", checks},
		{"isort --check src", checks},
		{"isort --check-only src", checks},
		{"isort --diff src", checks},
		{"isort src", rewrites},
		{"flake8 src", checks},
		{"flake8 --output-file=x.txt", leaves},
		{"pylint src", checks},
		{"pylint --output-format=json src", checks},
		{"pylint --output=x.txt src", leaves},
		{"pylint --output-format=json:out.json,colorized src", leaves},
		{"pylint -f json:out.json src", leaves},
		{"pylint -fjson:out.json src", leaves},
		{"pylint -f json src", checks},
		{"pylint -fjson src", checks},
		{"isort -cv src", rewrites}, // it is not known if it is a value: it stays, just in case
		{"mypy src", checks},
		{"python -m mypy --strict src", checks},
		{"mypy --junit-xml=types.xml src", leaves},
		{"mypy --html-report types src", leaves},
		{"pyright", checks},
		{"npx pyright src", checks},
		{"pyright -w", waits},
		{"pyright --watch", waits},
		{"pyright --createstub x", rewrites},
		{"pyright --writebaseline", rewrites},
		{"npx prettier --check src", checks},
		{"npx prettier src", checks},
		{"npx prettier -w src", rewrites},
		{"npx prettier -lw src", rewrites},
		{"pnpm prettier --write src", rewrites},
		{"node node_modules/prettier/bin/prettier.cjs --check src", checks},
		{"npx stylelint 'src/**/*.css'", stays},
		{"npx stylelint --fix src", rewrites},
		{"npx stylelint -o x.txt src", leaves},
		{"npx stylelint --cache src", leaves},
		{"npx vue-cli-service lint --no-fix", checks},
		{"npx vue-cli-service lint", rewrites},
		{"npx eslint src", checks},
		{"npx eslint -o x.json src", leaves},
		{"npx eslint --init", script},
	} {
		t.Run(c.cmd, func(t *testing.T) {
			d := homeWith(t, map[string]string{"package.json": "{}", "ruff.toml": "line-length = 100\n"})
			argv := shell.Segments(c.cmd)[0].Words
			class := Classify(Rules(config.Default(), nil), argv, d)
			u, reason := Uses(argv, nil, nil, d, Declares{}), StaysHere(argv, nil, d, d)
			_, knowledge, _ := Leaves(argv, d, d)
			if class.Heavy {
				t.Error("the hook would stop it")
			}
			if waits := class.Name == Interactive; waits != (c.is == "waits") {
				t.Errorf("its profile is %s", class.Name)
			} else if waits {
				return
			}
			if !strings.HasPrefix(c.is, script) && class.Cores != 2 {
				t.Errorf("it asks for %d cores", class.Cores)
			}
			if u.Checks != (c.is == checks || c.is == stays) || u.Unknown != (c.is == script) || u.Writes != (c.is == rewrites) || len(u.Resources) > 0 {
				t.Errorf("it uses %+v", u)
			}
			if fs := Reports(argv, d, d); (len(fs) > 0) != (c.is == leaves) {
				t.Errorf("it leaves %v", fs)
			}
			switch c.is {
			case checks:
				if reason != "" || !knowledge {
					t.Errorf("it does not leave: %q, %v", reason, knowledge)
				}
			case rewrites:
				if !strings.HasPrefix(reason, "it rewrites files of the project (") {
					t.Errorf("it stays because %q", reason)
				}
			case stays:
				if !strings.Contains(reason, "stylelint") {
					t.Errorf("it stays because %q", reason)
				}
			default:
				if reason == "" && knowledge {
					t.Error("it leaves")
				}
			}
		})
	}
}

// 0016, D-19: the configuration of ruff may ask it to fix, and on another machine that would be lost.
func TestRuffFixes(t *testing.T) {
	for name, c := range map[string]struct {
		files map[string]string
		cmd   string
		want  string
	}{
		"in ruff.toml":                 {map[string]string{"ruff.toml": "fix = true"}, "ruff check .", "ruff.toml"},
		"in pyproject.toml":            {map[string]string{"pyproject.toml": "[tool.ruff]\nfix = true"}, "ruff check .", "pyproject.toml"},
		"--no-fix":                     {map[string]string{"ruff.toml": "fix = true"}, "ruff check --no-fix .", ""},
		"it says false":                {map[string]string{"ruff.toml": "fix = false"}, "ruff check .", ""},
		"one without ruff":             {map[string]string{"pyproject.toml": "[project]\nname = 'x'", "../ruff.toml": "fix = true"}, "ruff check .", "ruff.toml"},
		"the closest one rules":        {map[string]string{"ruff.toml": "", "../ruff.toml": "fix = true"}, "ruff check .", ""},
		".ruff.toml goes first":        {map[string]string{".ruff.toml": "", "ruff.toml": "fix = true"}, "ruff check .", ""},
		"it extends another":           {map[string]string{"ruff.toml": "extend = '../base.toml'", "../base.toml": "fix = true"}, "ruff check .", "base.toml"},
		"it extends and says no":       {map[string]string{"ruff.toml": "extend = '../base.toml'\nfix = false", "../base.toml": "fix = true"}, "ruff check .", ""},
		"it extends itself":            {map[string]string{"ruff.toml": "extend = 'ruff.toml'"}, "ruff check .", ""},
		"--config with a file":         {map[string]string{"ruff.toml": "", "other.toml": "fix = true"}, "ruff check --config other.toml .", "other.toml"},
		"--config with a value":        {map[string]string{"ruff.toml": ""}, "ruff check --config 'fix = true' .", "--config"},
		"--config with something else": {map[string]string{"ruff.toml": "fix = true"}, "ruff check --config 'line-length = 90' .", "ruff.toml"},
		"broken":                       {map[string]string{"ruff.toml": "fix = "}, "ruff check .", ""},
		"after a cd":                   {map[string]string{"api/ruff.toml": "fix = true"}, "sh -c 'cd api && ruff check .'", "ruff.toml"},
		"format does not look at it":   {map[string]string{"ruff.toml": "fix = true"}, "ruff format --check .", ""},
	} {
		t.Run(name, func(t *testing.T) {
			d := filepath.Join(t.TempDir(), "app")
			for f, text := range c.files {
				f = filepath.Join(d, f)
				if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(f, []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			argv, want := shell.Segments(c.cmd)[0].Words, ""
			if c.want == "--config" {
				want = "it rewrites files of the project (`fix = true` in --config)"
			} else if c.want != "" {
				want = "it rewrites files of the project (`fix = true` in " + c.want + ")"
			}
			if got := StaysHere(argv, nil, d, d); got != want {
				t.Errorf("%q, and not %q", got, want)
			}
			if u := Uses(argv, nil, nil, d, Declares{}); u.Writes != (want != "") || u.Checks != (want == "") {
				t.Errorf("it uses %+v", u)
			}
		})
	}
}

// 0016, CA-9: unittest and the tests and builds of vue-cli-service.
func TestNewTests(t *testing.T) {
	d := homeWith(t, map[string]string{"package.json": `{"scripts":{"test":"vue-cli-service test:unit"}}`, "venv/bin/python": ""})
	for cmd, tools := range map[string][]string{
		"python -m unittest":                              nil,
		"python3 -m unittest tests.test_x -v":             nil,
		"venv/bin/python -m unittest discover -s tests":   nil,
		"uv run python -m unittest":                       {"uv"},
		"npx vue-cli-service test:unit":                   {"node"},
		"npm test":                                        {"node"},
		"node_modules/.bin/vue-cli-service test:unit --x": {"node"},
	} {
		argv := shell.Segments(cmd)[0].Words
		c := Classify(Rules(config.Default(), nil), argv, d)
		u := Uses(argv, nil, nil, d, Declares{})
		if !c.Heavy || c.Name != Test || c.Cores != 2 || !u.Repeatable || len(u.Resources) > 0 || u.Unknown || u.Writes || len(u.Folder) > 0 {
			t.Errorf("%s: %+v, and it uses %+v", cmd, c, u)
		}
		if r := StaysHere(argv, nil, d, d); r != "" {
			t.Errorf("%s stays because %s", cmd, r)
		}
		for _, x := range tools {
			if got := Tools(argv, d, d, nil); !slices.Contains(got, x) {
				t.Errorf("%s asks for %v", cmd, got)
			}
		}
	}
	for cmd, want := range map[string]string{"npx vue-cli-service build": "dist", "npx vue-cli-service build --dest out": "out", "npx vue-cli-service build --dest=out --mode x": "out"} {
		argv := shell.Segments(cmd)[0].Words
		fs, knowledge, _ := Leaves(argv, d, d)
		if c := Classify(Rules(config.Default(), nil), argv, d); c.Name != Build || !c.Heavy || !knowledge || !slices.Equal(fs, []string{want}) {
			t.Errorf("%s: %s, and it leaves %v", cmd, c.Name, fs)
		}
	}
	for cmd, l := range map[string]string{"python -m unittest": "python", "ruff check .": "python", "npx pyright": "node", "venv/bin/python -m pyright": "python", "uv run pyright": "python", "npx prettier --check .": "node"} {
		if ps := Parts(shell.Segments(cmd)[0].Words, d); len(ps) != 1 || ps[0].Language != l {
			t.Errorf("%s: %+v", cmd, ps)
		}
	}
}

// 0016, R-2: an environment is the folder it really is, also through a link.
func TestEnvirons(t *testing.T) {
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []string{"a/node_modules", "a/api/venv/bin", "b/api", "c/node_modules", "e"} {
		if err := os.MkdirAll(filepath.Join(d, x), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for link, to := range map[string]string{"b/node_modules": "a/node_modules", "e/node_modules": "b/node_modules", "b/api/venv": "a/api/venv"} {
		if err := os.Symlink(filepath.Join(d, to), filepath.Join(d, link)); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		root, cmd string
		want      []string
	}{
		{"b", "make test", []string{"a/node_modules"}},
		{"b", "sh -c 'cd api && venv/bin/pytest'", []string{"a/node_modules", "a/api/venv"}},
		{"b", "api/venv/bin/pip install x", []string{"a/node_modules", "a/api/venv"}},
		{"a", "npm ci", []string{"a/node_modules"}},
		{"c", "npm ci", []string{"c/node_modules"}},
	} {
		root := filepath.Join(d, c.root)
		got := Environs(shell.Segments(c.cmd)[0].Words, root, root)
		for i := range got {
			got[i], _ = filepath.Rel(d, got[i])
		}
		got = slices.DeleteFunc(got, func(x string) bool { _, err := os.Stat(filepath.Join(d, x)); return err != nil })
		slices.Sort(got)
		slices.Sort(c.want)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s in %s: %v, and not %v", c.cmd, c.root, got, c.want)
		}
	}
	if err := os.RemoveAll(filepath.Join(d, "a/node_modules")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"a", "b", "e"} { // while it is installed again, the link leads nowhere
		if root := filepath.Join(d, c); !slices.Contains(Environs([]string{"npm", "ci"}, root, root), filepath.Join(d, "a/node_modules")) {
			t.Errorf("in %s, one that is not there: %v", c, Environs([]string{"npm", "ci"}, root, root))
		}
	}
}

// 0016, R-6: a command is the same one with other variables and with its program in another place.
func TestCommand(t *testing.T) {
	for cmd, want := range map[string]string{
		"make e2e":                              "make e2e",
		"PORT=3001 make e2e":                    "make e2e",
		"env PORT=3002 make e2e":                "env make e2e",
		"/usr/bin/make e2e":                     "make e2e",
		"venv/bin/python -m app.e2e /x/y":       "python -m app.e2e /x/y",
		"../a/venv/bin/python3 -m app.e2e /x/y": "python -m app.e2e /x/y",
		"npx playwright test":                   "npx playwright test",
	} {
		if got := strings.Join(Command(shell.Segments(cmd)[0].Words), " "); got != want {
			t.Errorf("%s: %q, and not %q", cmd, got, want)
		}
	}
}
