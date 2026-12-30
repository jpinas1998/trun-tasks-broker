package remote

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"trun/internal/recipe"
)

func npm(dir string) recipe.Recipe {
	return recipe.Recipe{Language: recipe.Node, Dir: dir, From: recipe.Detected,
		Steps: []recipe.Step{{Dir: dir, ToolName: "npm", Lockfiles: []string{"package-lock.json"}, Install: []string{"npm", "ci"}}}}
}

func with(r recipe.Recipe, change func(*recipe.Recipe)) recipe.Recipe {
	r.Steps = slices.Clone(r.Steps)
	change(&r)
	return r
}

// 0008, CA-6, CA-7 and CA-9: what is shared, and why not.
func TestShareOf(t *testing.T) {
	yes, no := true, false
	requirements := with(recipe.Recipe{Language: recipe.Python3, Dir: ".", Python: &recipe.Python{Path: ".venv"}}, func(r *recipe.Recipe) {
		r.Steps = []recipe.Step{{Dir: ".", ToolName: "python", Lockfiles: []string{"requirements.txt"}, Install: []string{"python", "-m", "pip", "install", "-r", "requirements.txt"}}}
	})
	script := func(s string) map[string]string { return map[string]string{"package.json": `{"scripts":{` + s + `}}`} }
	const linked = `{"packages":{"":{},"packages/ui":{"version":"1"},"node_modules/ui":{"resolved":"packages/ui","link":true},"node_modules/x":{"resolved":"https://r/x.tgz"}}}`
	for name, x := range map[string]struct {
		files     map[string]string
		r         recipe.Recipe
		share     *bool
		loose     bool
		why       string // empty: it is shared
		line      bool
		generates string
	}{
		"nothing of its own":          {r: npm("."), files: script(`"test":"vitest","build":"node x.js"`)},
		"no package.json":             {r: npm(".")},
		"an earlier version of trun":  {r: npm("."), loose: true, why: "earlier version"},
		"the project does not want":   {r: npm("."), share: &no, why: "share = false", line: true},
		"husky":                       {r: npm("."), files: script(`"prepare":"husky"`)},
		"husky, whatever happens":     {r: npm("."), files: script(`"prepare":"husky install || true"`)},
		"git config":                  {r: npm("."), files: script(`"prepare":"git config core.hooksPath .githooks"`)},
		"patches":                     {r: npm("."), files: script(`"postinstall":"patch-package --error-on-fail"`)},
		"patches of another folder":   {r: npm("."), files: script(`"postinstall":"patch-package --patch-dir x"`), why: "postinstall", line: true},
		"prisma":                      {r: npm("."), files: script(`"postinstall":"prisma generate"`), generates: ". prisma generate"},
		"prisma, whatever happens":    {r: npm("."), files: script(`"postinstall":"npx prisma generate --no-hints || true && husky"`), generates: ". prisma generate --no-hints"},
		"prisma with its queries":     {r: npm("."), files: script(`"postinstall":"prisma generate --sql"`), why: "--sql", line: true},
		"prisma, with the official":   {r: npm("."), files: map[string]string{"package.json": `{"scripts":{"postinstall":"prisma generate"}}`, "prisma/schema.prisma": "// generator old {\n//  provider = \"x\"\ngenerator my-client { // {a: b}\n  provider = \"prisma-client\"\n  output   = \"../src/generated\" // here\n}\nmodel A {\n  generator String\n}\n"}, generates: ". prisma generate"},
		"prisma, folder not known":    {r: npm("."), files: map[string]string{"package.json": `{"scripts":{"postinstall":"prisma generate"}}`, "a.prisma": "generator a {\n  provider = \"prisma-client\"\n  output = env(\"OUT\")\n}\n"}, why: `not known (env("OUT"))`, line: true},
		"prisma, its own generator":   {r: npm("."), files: map[string]string{"package.json": `{"scripts":{"postinstall":"prisma generate"}}`, "prisma/schema.prisma": "generator a {\n  provider = \"prisma-client\"\n}\n\ngenerator b {\n  output = \"x\"\n  provider = \"ts-node ./gen.ts\"\n}\n"}, why: "prisma/schema.prisma generates with something that is not of Prisma (ts-node ./gen.ts)", line: true},
		"prisma, a published one":     {r: npm("."), files: map[string]string{"package.json": `{"scripts":{"postinstall":"prisma generate"}}`, "a.prisma": "generator a-b {\n  provider = \"prisma-zod-generator\"\n  config = \"./zod.json\"\n}\n"}, why: "not of Prisma (prisma-zod-generator)", line: true},
		"after changing node_modules": {r: npm("."), files: script(`"dependencies":"tsc -b"`), why: "dependencies: tsc -b", line: true},
		"a copied one, no lockfile":   {r: with(npm("."), func(r *recipe.Recipe) { r.Steps[0].Lockfiles = []string{"package.json"} }), files: map[string]string{"package.json": `{"dependencies":{"x":"1", "lib": "file:./vendor/lib.tgz"}}`}, why: "package.json installs a path of the project: file:./vendor/lib.tgz"},
		"one of a repository":         {r: requirements, files: map[string]string{"requirements.txt": "-e git+https://someone:the-token@host/r.git#egg=x\n"}},
		"wheels of the project":       {r: requirements, files: map[string]string{"requirements.txt": "--find-links https://host/wheels\n--find-links ./wheels\nmine==1.0\n"}, why: "--find-links ./wheels"},
		"uv, an index of the project": {r: with(requirements, func(r *recipe.Recipe) { r.Steps[0].Lockfiles = []string{"uv.lock"} }), files: map[string]string{"uv.lock": "source = { registry = \"https://pypi.org/simple\" }\nsource = { registry = \"wheels\" }\n"}, why: `registry = "wheels"`},
		"and one of the project":      {r: requirements, files: map[string]string{"requirements.txt": "-e git+https://host/r.git\n-e file:///x/y\n"}, why: "-e file:///x/y"},
		"prisma with a path":          {r: npm("."), files: script(`"postinstall":"prisma generate --schema=other"`), why: "--schema=other", line: true},
		"prisma with a variable":      {r: npm("."), files: script(`"postinstall":"A=1 prisma generate"`), why: "A=1", line: true},
		"something after prisma":      {r: npm("."), files: script(`"postinstall":"prisma generate; node x.js"`), why: "node x.js", line: true},
		"one of its own":              {r: npm("."), files: script(`"prepare":"node scripts/prepare.mjs"`), why: "package.json runs a script of its own when it is installed (prepare: node scripts/prepare.mjs)", line: true},
		"one of its own, declared":    {r: npm("."), share: &yes, files: script(`"prepare":"tsc -b","postinstall":"prisma generate"`)},
		"postprepare":                 {r: npm("."), files: script(`"postprepare":"tsc"`), why: "postprepare", line: true},
		"binding.gyp":                 {r: npm("web"), files: map[string]string{"web/package.json": "{}", "web/binding.gyp": "{}"}, why: "web/binding.gyp", line: true},
		"package.json is broken":      {r: npm("."), files: map[string]string{"package.json": "{"}, why: "cannot be read", line: true},
		"a workspace":                 {r: npm("."), files: map[string]string{"package.json": `{"workspaces":["packages/*"]}`, "packages/ui/package.json": `{"scripts":{"prepare":"tsc"}}`, "package-lock.json": linked}, why: "packages/ui/package.json", line: true},
		"a workspace of yarn":         {r: with(npm("."), func(r *recipe.Recipe) { r.Steps[0].Lockfiles = []string{"yarn.lock"} }), files: map[string]string{"package.json": `{"workspaces":["packages/*"]}`, "packages/ui/package.json": `{"scripts":{"prepare":"tsc"}}`, "yarn.lock": ""}, why: "packages/ui/package.json", line: true},
		"one that is not installed":   {r: npm("."), files: map[string]string{"package.json": "{}", "examples/a/package.json": `{"scripts":{"prepare":"tsc"}}`, "package-lock.json": `{"packages":{"":{}}}`}},
		"a linked folder":             {r: npm("."), files: map[string]string{"package.json": "{}", "package-lock.json": linked}},
		"a copied package":            {r: npm("web"), files: map[string]string{"web/package.json": "{}", "web/package-lock.json": `{"packages":{"node_modules/x":{"resolved":"file:../x.tgz"}}}`}, why: "web/package-lock.json installs a path of the project: file:../x.tgz"},
		"a copied one, declared":      {r: npm("."), share: &yes, files: map[string]string{"package-lock.json": `{"packages":{"node_modules/x":{"resolved":"file:x.tgz"}}}`}, why: "file:x.tgz"},
		"a copied one of an old npm":  {r: npm("."), files: map[string]string{"package-lock.json": `{"dependencies":{"x":{"version":"file:x"}}}`}, why: "file:x"},
		"a copied one of yarn":        {r: with(npm("."), func(r *recipe.Recipe) { r.Steps[0].Lockfiles = []string{"yarn.lock"} }), files: map[string]string{"yarn.lock": "\"x@file:./x\":\n  version 1\n"}, why: "x@file:./x"},
		"pnpm":                        {r: with(npm("."), func(r *recipe.Recipe) { r.Steps[0].ToolName = "pnpm" }), why: "pnpm"},
		"Dart":                        {r: recipe.Recipe{Language: recipe.Dart, Dir: ".", Steps: []recipe.Step{{Dir: ".", Install: []string{"flutter", "pub", "get"}}}}, why: "Dart"},
		"a command of the project":    {r: with(npm("."), func(r *recipe.Recipe) { r.From = "`steps` in the configuration" }), why: "the configuration", line: true},
		"a command, declared":         {r: with(npm("."), func(r *recipe.Recipe) { r.From = "`steps` in the configuration" }), share: &yes, files: script(`"postinstall":"prisma generate"`)},
		"requirements":                {r: requirements, files: map[string]string{"requirements.txt": "django==5.2 # -e .\n-r base.txt\nx @ https://r/x.whl\n"}},
		"the project itself":          {r: requirements, files: map[string]string{"requirements.txt": "django==5.2\n-e .\n"}, why: "requirements.txt installs a path of the project: -e ."},
		"a folder of the project":     {r: requirements, files: map[string]string{"requirements.txt": "./libs/a\n"}, why: "./libs/a"},
		"uv, with the project itself": {r: with(requirements, func(r *recipe.Recipe) { r.Steps[0].Lockfiles = []string{"uv.lock"} }), files: map[string]string{"uv.lock": "[[package]]\nname = \"a\"\nsource = { editable = \".\" }\n"}, why: `editable = "."`},
		"uv, without it":              {r: with(requirements, func(r *recipe.Recipe) { r.Steps[0].Lockfiles = []string{"uv.lock"} }), files: map[string]string{"uv.lock": "[[package]]\nname = \"a\"\nsource = { virtual = \".\" }\n"}},
	} {
		root, project := t.TempDir(), "p"
		writes(t, root, x.files)
		if x.loose {
			project = ""
		}
		got := ShareOf(root, sortedKeys(x.files), x.r, project, x.share)
		if (got.Why == "") != (x.why == "") || !strings.Contains(got.Why, x.why) || (got.Line != "") != x.line {
			t.Errorf("%s: %+v", name, got)
		}
		gs := ""
		for _, g := range got.generate {
			gs += strings.TrimSpace(g.dir + " " + strings.Join(g.argv, " "))
		}
		if gs != x.generates {
			t.Errorf("%s: it generates %q", name, gs)
		}
	}
}

// CA-6: what only shows once it is installed.
func TestTied(t *testing.T) {
	py := recipe.Recipe{Language: recipe.Python3, Dir: ".", Python: &recipe.Python{Path: ".venv"}}
	const site = ".venv/lib/python3.13/site-packages/"
	for name, x := range map[string]struct {
		r     recipe.Recipe
		files map[string]string
		links map[string]string
		left  string
		why   string
	}{
		"relative links":     {r: npm("."), links: map[string]string{"node_modules/ui": "../packages/ui"}, left: "node_modules/"},
		"a link outside":     {r: py, links: map[string]string{".venv/bin/python": "/usr/bin/python3"}, left: ".venv/"},
		"a whole path":       {r: npm("."), links: map[string]string{"node_modules/ui": "COPY/packages/ui"}, left: "node_modules/", why: "node_modules/ui is a link"},
		"copied, not linked": {r: npm("."), files: map[string]string{"node_modules/ui/a": "", "package-lock.json": `{"packages":{"node_modules/ui":{"link":true}}}`}, left: "node_modules/", why: "node_modules/ui is a copy"},
		"editable":           {r: py, files: map[string]string{site + "mine-1.dist-info/direct_url.json": `{"url":"file:///x","dir_info":{"editable":true}}`}, left: ".venv/", why: "mine is installed from a path"},
		"from a repository":  {r: py, files: map[string]string{site + "other-1.dist-info/direct_url.json": `{"url":"https://github.com/x"}`}, left: ".venv/"},
		"a .pth":             {r: py, files: map[string]string{site + "__editable__.pth": "COPY/src\n"}, left: ".venv/", why: "__editable__.pth"},
		"a binary":           {r: py, files: map[string]string{".venv/bin/tool": "\x00COPY\x00"}, left: ".venv/", why: ".venv/bin/tool"},
		"conda":              {r: npm("."), files: map[string]string{"env/conda-meta/history": ""}, left: "env/", why: "env is an environment of conda"},
		"one nobody named":   {r: npm("."), files: map[string]string{"tools/.venv/pyvenv.cfg": "", "tools/.venv/lib/python3.13/site-packages/mine.pth": "COPY/src\n"}, left: "tools/", why: "mine.pth"},
		"a program":          {r: py, files: map[string]string{".venv/bin/pytest": "#!COPY/.venv/bin/python\n"}, left: ".venv/"},
	} {
		copy, _ := filepath.EvalSymlinks(t.TempDir())
		fs := map[string]string{}
		for n, c := range x.files {
			fs[n] = strings.ReplaceAll(c, "COPY", copy)
		}
		writes(t, copy, fs)
		for n, to := range x.links {
			_ = os.MkdirAll(filepath.Dir(filepath.Join(copy, n)), 0o755)
			if err := os.Symlink(strings.ReplaceAll(to, "COPY", copy), filepath.Join(copy, n)); err != nil {
				t.Fatal(err)
			}
		}
		if _, got := tied(copy, x.r, []string{x.left}); (got == "") != (x.why == "") || !strings.Contains(got, x.why) {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// CA-5: a Python environment that comes from another copy only names its own.
func TestRehome(t *testing.T) {
	d := t.TempDir()
	from, to := "/work/mac/one two", "/work/mac/the other"
	writes(t, d, map[string]string{"pyvenv.cfg": "home = /usr/bin\ncommand = python -m venv " + from + "/.venv\n", "bin/pytest": "#!/bin/sh\n'''exec' \"" + from + "/.venv/bin/python\" \"$0\" \"$@\"\n",
		"bin/activate": "VIRTUAL_ENV='" + from + "/.venv'\n", "bin/tool": "\x00" + from, "bin/own": "#!/bin/sh\n"})
	if err := os.Chmod(filepath.Join(d, "bin/pytest"), 0o555); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/usr/bin/python3", filepath.Join(d, "bin/python")); err != nil {
		t.Fatal(err)
	}
	if err := rehome(d, ".venv/", []string{".venv"}, from, to); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"pyvenv.cfg", "bin/pytest", "bin/activate"} {
		if b, _ := os.ReadFile(filepath.Join(d, n)); strings.Contains(string(b), from) || !strings.Contains(string(b), to+"/.venv") {
			t.Errorf("%s: %q", n, b)
		}
	}
	if st, _ := os.Stat(filepath.Join(d, "bin/pytest")); st.Mode() != 0o555 {
		t.Errorf("%v", st.Mode())
	}
	if b, _ := os.ReadFile(filepath.Join(d, "bin/tool")); string(b) != "\x00"+from {
		t.Error("a binary has been changed")
	}
}
