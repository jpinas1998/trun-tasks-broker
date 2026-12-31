package hook

import (
	"bytes"
	"strings"
	"testing"

	"trun/core/config"
	"trun/core/profile"
)

// RF-58: the message says that trun chooses the machine. 0016, CA-13: and what is no reason to stay here.
func TestMessage(t *testing.T) {
	m := Msg("trun pytest")
	for _, x := range []string{"    trun pytest\n", "Do not add --local or --host", "In your scripts, put `trun`"} {
		if !strings.Contains(m, x) {
			t.Errorf("%q is missing in\n%s", x, m)
		}
	}
	for _, m := range []string{m, LocalMsg} {
		m = strings.Join(strings.Fields(m), " ")
		for _, x := range []string{"already on this machine", "a browser or a temporary folder that the command itself opens or creates", "The git history does not travel with the code. The commands that trun does not know stay here anyway, but a test that reads the history needs --local"} {
			if !strings.Contains(m, x) {
				t.Errorf("%q is missing in\n%s", x, m)
			}
		}
	}
}

// CA-09: "" in `a` means that it must be allowed.
var cases = []struct{ cmd, a string }{
	{"pytest", "trun pytest"},
	{"cd x && npm test", "cd x && trun npm test"},
	{"cd api && pytest -n auto tests/", "cd api && trun pytest -n auto tests/"},
	{"FOO=1 vitest run", "trun FOO=1 vitest run"},
	{"pnpm build", "trun pnpm build"},
	{"npx next build 2>&1 | tail -20", "trun npx next build 2>&1 | tail -20"},
	{"pytest > out.txt 2>&1; echo $?", "trun pytest > out.txt 2>&1; echo $?"},
	{"(cd web; yarn test)", "(cd web; trun yarn test)"},
	{"if pytest; then echo ok; fi", "if trun pytest; then echo ok; fi"},
	{"for d in a b; do (cd $d && pytest); done", "for d in a b; do (cd $d && trun pytest); done"},
	{"! uv run pytest -q", "! trun uv run pytest -q"},
	{"echo \"$(pytest -q | tail -1)\"", "echo \"$(trun pytest -q | tail -1)\""},
	{"X=`pytest -q`", "X=`trun pytest -q`"},
	{"trun pytest && npm run build", "trun pytest && trun npm run build"},
	{"git add -A\npytest\n", "git add -A\ntrun pytest\n"},
	{"cat > t.py <<'EOF'\npytest\nEOF\npytest t.py", "cat > t.py <<'EOF'\npytest\nEOF\ntrun pytest t.py"},
	{"bash -c 'cd a && pytest'", "trun bash -c 'cd a && pytest'"},
	{"pytest &", "trun pytest &"},
	{"timeout 600 python -m pytest", "trun timeout 600 python -m pytest"},
	{"flutter test --coverage || true", "trun flutter test --coverage || true"},
	{"pytest \\\n  -n auto", "trun pytest \\\n  -n auto"},

	// 0008, CA-2.
	{"cd app && fvm flutter test --no-pub", "cd app && trun fvm flutter test --no-pub"},
	{"fvm exec dart test", "trun fvm exec dart test"},
	{"fvm exec sh -c 'cd app && flutter test'", "trun fvm exec sh -c 'cd app && flutter test'"},
	{"fvm flutter build apk", "trun fvm flutter build apk"},
	{"node node_modules/vitest/vitest.mjs run", "trun node node_modules/vitest/vitest.mjs run"},
	{"fvm flutter run", ""},
	{"fvm flutter --version", ""},
	{"fvm install", ""},
	{"fvm flutter analyze", ""},
	{"npx eslint src", ""},

	// 0014, CA-2.
	{"go test ./...", "trun go test ./..."},
	{"cd api && go test ./...", "cd api && trun go test ./..."},
	{"go -C api test ./...", "trun go -C api test ./..."},
	{"go vet ./...", ""},
	{"go build ./...", ""},
	{"go version", ""},
	{"go test -h", ""},

	// 0016, CA-9 and CA-10.
	{"python -m unittest", "trun python -m unittest"},
	{"cd api && venv/bin/python -m unittest discover -s tests", "cd api && trun venv/bin/python -m unittest discover -s tests"},
	{"npx vue-cli-service test:unit", "trun npx vue-cli-service test:unit"},
	{"npx vue-cli-service build --dest out", "trun npx vue-cli-service build --dest out"},
	{"ruff check . && ruff format --check .", ""},
	{"ruff check --fix .", ""},
	{"venv/bin/python -m mypy src", ""},
	{"black --check . && isort -c . && flake8 && pylint src", ""},
	{"npx pyright; npx prettier --check . ; npx stylelint 'src/**/*.css'", ""},
	{"npx vue-cli-service lint --no-fix", ""},

	{"trun pytest", ""},
	{"cd api && trun FOO=1 pytest -n auto", ""},
	{"~/.local/bin/trun pytest", ""},
	{"git status", ""},
	{"ls 2>&1 | grep test", ""},
	{"cat tests.txt", ""},
	{"git commit -m \"pytest && npm test\"", ""},
	{"grep -rn 'npm test' docs; echo pytest", ""},
	{"cat > run.sh <<EOF\npytest\nnpm test\nEOF", ""},
	{"cat <<-EOF\n\tpytest\n\tEOF\nls", ""},
	{"npm install && npm run dev", ""},
	{"vitest --watch", ""},
	{"which pytest; pytest --version", ""},
	{"# pytest\nls", ""},
	{"echo $((1+2)) && ls pytest", ""},
	{"a=(pytest jest); echo ${a[0]}", ""},
	{"rg pytest <<< 'pytest'", ""},
	{"echo hello > pytest", ""},
	{"python - <<'E'\nimport pytest\npytest.main()\nE", ""},
}

func TestReview(t *testing.T) {
	if len(cases) < 30 {
		t.Fatal("CA-09 asks for at least 30 commands")
	}
	rs := profile.Rules(config.Default(), nil)
	for _, c := range cases {
		got, blocked := Review(c.cmd, rs, "/")
		if blocked != (c.a != "") || blocked && got != c.a {
			t.Errorf("%q\n  → block=%v %q\n  expected %q", c.cmd, blocked, got, c.a)
		}
	}
}

func TestExecute(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	for _, c := range []struct {
		in   string
		code int
	}{
		{`{"tool_name":"Bash","cwd":"/","tool_input":{"command":"cd api && pytest"}}`, 2},
		{`{"tool_name":"Bash","tool_input":{"command":"ls"}}`, 0},
		{`{"tool_name":"Read","tool_input":{"file_path":"pytest"}}`, 0},
		{`this is not json`, 0},
		{``, 0},
	} {
		var e bytes.Buffer
		if code := Execute(strings.NewReader(c.in), &e, func() bool { return false }); code != c.code {
			t.Errorf("%s → %d", c.in, code)
		} else if code == 2 && !strings.Contains(e.String(), "\n    cd api && trun pytest\n") {
			t.Errorf("message without the corrected command:\n%s", e.String())
		}
	}
}

// RF-08 and RF-58: an agent says why it uses --local.
func TestWithoutReason(t *testing.T) {
	for cmd, missing := range map[string]bool{
		"trun --local pytest": true,
		"cd api && X=1 ~/.local/bin/trun --cores 4 --local pytest": true,
		"timeout 600 trun --local pytest | tail -3":                true,
		"trun --local --reason '' pytest":                          true,
		"trun --local --reason ' ' pytest":                         true,
		"trun --host --local pytest":                               false, // it is the name of the machine
		"trun --local --reason 'uses localhost:3000' pytest":       false,
		"trun --reason=servidor --local pytest":                    false,
		"trun pytest --local":                                      false, // it belongs to the command
		"trun -- x --local":                                        false,
		"other --local pytest":                                     false,
		"echo 'trun --local pytest'":                               false,
		"cat > x.sh <<'E'\ntrun --local pytest\nE":                 false,
		"trun pytest":                                              false,
	} {
		if NoReason(cmd) != missing {
			t.Errorf("%q: it should be %v", cmd, missing)
		}
	}
}

func TestExecuteLocal(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	probe := func(cmd string, others bool) (int, string) {
		var e bytes.Buffer
		code := Execute(strings.NewReader(`{"tool_name":"Bash","cwd":"/","tool_input":{"command":"`+cmd+`"}}`), &e, func() bool { return others })
		return code, e.String()
	}
	if code, s := probe("trun --local pytest", true); code != 2 || !strings.Contains(s, "--reason") || strings.Contains(s, "with the prefix") {
		t.Errorf("%d\n%s", code, s)
	}
	if code, s := probe("trun --local pytest", false); code != 0 || s != "" {
		t.Errorf("with a single machine there is nothing to say: %d\n%s", code, s)
	}
	if code, s := probe("pytest && trun --local pytest", true); code != 2 || !strings.Contains(s, "with the prefix") || !strings.Contains(s, "--reason") {
		t.Errorf("both notices at once: %d\n%s", code, s)
	}
}
