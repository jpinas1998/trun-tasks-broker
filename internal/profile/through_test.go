package profile

import (
	"path/filepath"
	"strings"
	"testing"

	"trun/internal/shell"
)

// 0008, R-3: the version is that of the closest .fvmrc of the project, from where fvm starts.
func TestPinned(t *testing.T) {
	d := homeWith(t, map[string]string{".fvmrc": `{"flutter": "3.40.0"}`, "repo/.fvmrc": `{"flutter": "3.47.9", "flavors": {}}`, "repo/app/lib/a.dart": "", "repo/pkg/.fvmrc": `{"flutter": "stable"}`,
		"repo/odd/.fvmrc": "not json", "bare/lib/a.dart": ""})
	for in, q := range map[string]string{"repo": "3.47.9 of .fvmrc", "repo/app/lib": "3.47.9 of .fvmrc", "repo/pkg": " of pkg/.fvmrc says stable", "repo/odd": " of odd/.fvmrc says ", "bare/lib": ""} {
		root := filepath.Join(d, strings.Split(in, "/")[0])
		p := Pinned(filepath.Join(d, in), root)
		got := ""
		if p.File != "" {
			rel, _ := filepath.Rel(root, p.File)
			if got = p.Version + " of " + rel; p.Version == "" {
				got += " says " + p.Says
			}
		}
		if got != q {
			t.Errorf("%s: %q", in, got)
		}
	}
}

// 0008, R-1, R-3 and R-5: where fvm starts, which tests need a device and what node reads.
func TestThrough(t *testing.T) {
	d := homeWith(t, map[string]string{"package.json": `{"scripts":{"app":"cd app && fvm flutter test","mod":"node --env-file=.env node_modules/.bin/vitest run"}}`, "here.env": ""})
	for cmd, q := range map[string]string{
		"fvm flutter test": "fvm .",
		"npm run app":      "fvm app",
		"fvm exec sh -c 'cd app && flutter test'":                   "fvm .",
		"sh -c 'cd app && fvm dart run x && flutter test'":          "fvm app",
		"fvm exec melos run x":                                      "fvm .",
		"fvm install":                                               "",
		"flutter test":                                              "",
		"flutter test integration_test":                             "device",
		"fvm flutter test -d linux":                                 "fvm . device",
		"fvm flutter build -d x":                                    "fvm .",
		"npm run mod":                                               "reads .env",
		"node --env-file web/.env node_modules/.bin/vitest run":     "reads web/.env",
		"node --env-file=.env x.js":                                 "",
		"node --env-file-if-exists=here.env node_modules/.bin/jest": "reads here.env",
		"node --env-file-if-exists=.env node_modules/.bin/jest":     "",
		"uv run --env-file .env pytest":                             "reads .env",
		"fvm flutter test -dlinux":                                  "fvm . device",
		"flutter test -x integration_test":                          "",
		"flutter test --tags integration_test":                      "",
		"flutter test app/integration_test/a_test.dart":             "device",
		"flutter test test/integration_test_helper_test.dart":       "",
		"flutter test --plain-name integration_test":                "",
		"dart test test/integration_test.dart":                      "",
	} {
		argv := shell.Segments(cmd)[0].Words
		var got []string
		for _, f := range Fvm(argv, d) {
			rel, _ := filepath.Rel(d, f)
			got = append(got, "fvm "+rel)
		}
		if OnDevice(argv, d) {
			got = append(got, "device")
		}
		for _, f := range EnvFiles(argv, d) {
			rel, _ := filepath.Rel(d, f)
			got = append(got, "reads "+rel)
		}
		if s := strings.Join(got, " "); s != q {
			t.Errorf("%s: %q, expected %q", cmd, s, q)
		}
	}
	// With these, node is not only the way to launch it.
	for _, x := range []string{"--watch", "--watch-path=src", "--inspect", "--inspect-brk=0", "--inspect-wait", "--cpu-prof", "--prof", "--heap-prof"} {
		if u := Uses([]string{"node", x, "node_modules/.bin/jest"}, nil, nil, d, Declares{}); u.Runner() != "node" {
			t.Errorf("node %s: %s", x, u.Runner())
		}
	}
	// The files a package calls its program, and nothing else of it.
	for f, q := range map[string]string{"node_modules/vitest/vitest.mjs": "vitest", "../node_modules/.pnpm/eslint@9/node_modules/eslint/bin/eslint.js": "eslint", "node_modules/.bin/tsc": "tsc",
		"node_modules/.bin/rollup": "", "node_modules/vitest/dist/x.js": "", "vitest.mjs": "", "my_node_modules/vitest/vitest.mjs": ""} {
		if n := ofModules(f); n != q {
			t.Errorf("%s: %q", f, n)
		}
	}
}
