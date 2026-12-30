package remote

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"trun/internal/recipe"
	"trun/internal/store"
)

// What an installation left in a copy, when the copy goes on to another branch (0008, R-4 and R-9).

func schemaIn(output, s string) string {
	if output != "" {
		output = "  output = \"" + output + "\"\n"
	}
	return "generator a {\n  provider = \"prisma-client\"\n" + output + "}\n// " + s
}

// prismaIn leaves its code where its schema says.
const prismaIn = `#!/bin/sh
echo prisma >> "$LOG"
o=$(sed -n 's/.*output = "\(.*\)".*/\1/p' schema.prisma)
[ -z "$o" ] && o=node_modules/.prisma/client
mkdir -p "$o"; tail -1 schema.prisma > "$o/client.ts"
`

// What the previous note lists may be of git by now: the job has it.
func TestLeftIsNowOfGit(t *testing.T) {
	t.Run("a folder", func(t *testing.T) {
		b := sharing(t, map[string]string{".gitignore": "node_modules\nsrc/generated\n"})
		b.path(map[string]string{"npm": strings.Replace(installer, "exit 0\n", "mkdir -p src/generated; echo g > src/generated/g.ts\nexit 0\n", 1)})
		b.in("one", nil, "/bin/echo")
		writes(t, b.o.Root, map[string]string{".gitignore": "node_modules\n", "src/generated/hand.test.ts": "of git"})
		if out, ran := b.reads("one", "src/generated/hand.test.ts", map[string]string{"package-lock.json": "2"}); out != "of git" || len(ran) != 1 {
			t.Errorf("%q with %q", out, ran)
		}
	})
	t.Run("the program that installs", func(t *testing.T) {
		b := sharing(t, map[string]string{"yarn.lock": "1", ".gitignore": ".pnp.*\n.yarn/cache\n"})
		b.path(map[string]string{"yarn": "#!/bin/sh\n[ -e .yarnrc.yml ] && [ ! -e .yarn/releases/yarn.cjs ] && exit 1\nmkdir -p .yarn/cache; echo zip > .yarn/cache/a.zip; echo x > .pnp.cjs\n"})
		r := npm(".")
		r.Steps[0].ToolName, r.Steps[0].Install, r.Steps[0].Lockfiles, r.Steps[0].Files = "yarn", []string{"yarn", "install", "--immutable"}, []string{"yarn.lock"}, []string{"package.json"}
		b.o.Recipes = []recipe.Recipe{r}
		b.in("one", nil, "/bin/echo")
		writes(t, b.o.Root, map[string]string{".yarnrc.yml": "yarnPath: .yarn/releases/yarn.cjs\n", ".yarn/releases/yarn.cjs": "yarn"})
		if out, _ := b.reads("one", ".yarn/releases/yarn.cjs", nil); out != "yarn" {
			t.Error(out)
		}
	})
	t.Run("a file where there was a folder", func(t *testing.T) {
		b := sharing(t, map[string]string{"gen/keep": "x", ".gitignore": "node_modules\ngen/out\n"})
		b.path(map[string]string{"npm": strings.Replace(installer, "exit 0\n", "[ -d gen ] && mkdir -p gen/out && echo g > gen/out/g.ts\nexit 0\n", 1)})
		b.in("one", nil, "/bin/echo")
		if err := os.RemoveAll(filepath.Join(b.o.Root, "gen")); err != nil {
			t.Fatal(err)
		}
		if out, _ := b.reads("one", "gen", map[string]string{"gen": "a file", "package-lock.json": "2"}); out != "a file" {
			t.Error(out)
		}
	})
	t.Run("only the schema changes", func(t *testing.T) {
		b := sharing(t, map[string]string{"package.json": `{"scripts":{"postinstall":"prisma generate"}}`, "schema.prisma": schemaIn("src/generated", "s1"), ".gitignore": "node_modules\nsrc/generated/client.ts\n"})
		b.path(map[string]string{"prisma": prismaIn})
		b.in("one", nil, "/bin/echo")
		if out, ran := b.reads("one", "src/generated/client.ts src/generated/index.ts", map[string]string{"schema.prisma": schemaIn("src/generated", "s2"), "src/generated/index.ts": "of git"}); out != "// s2of git" || !slices.Equal(ran, []string{"prisma"}) {
			t.Errorf("%q with %q", out, ran)
		}
	})
}

// With another `output`, nothing is left of what was generated from the schema of another branch.
func TestOtherOutput(t *testing.T) {
	for _, x := range []struct{ name, first, old string }{{"another folder", "src/generated", "src/generated/client.ts"}, {"from node_modules", "", "node_modules/.prisma/client/client.ts"}} {
		t.Run(x.name, func(t *testing.T) {
			b := sharing(t, map[string]string{"package.json": `{"scripts":{"postinstall":"prisma generate"}}`, "schema.prisma": schemaIn(x.first, "s1"), ".gitignore": "node_modules\nsrc/generated\nsrc/db\n"})
			b.path(map[string]string{"prisma": prismaIn})
			b.in("one", nil, "/bin/echo")
			for _, tree := range []string{"two", "one"} {
				if out, _ := b.reads(tree, "src/db/client.ts "+x.old, map[string]string{"schema.prisma": schemaIn("src/db", "s2")}); !strings.Contains(out, "s2") || strings.Contains(out, "s1") {
					t.Errorf("%s: %q", tree, out)
				}
			}
		})
	}
}

// Two recipes in the same folder: neither takes what is of the other, nor gives half of it.
func TestTwoInAFolder(t *testing.T) {
	t.Run("environments", func(t *testing.T) {
		b := sharing(t, map[string]string{"a.txt": "1", "b.txt": "1", ".gitignore": "envs\n"})
		b.python("3.12")
		x, y := pip(".", "envs/a", "3.12", "a.txt"), pip(".", "envs/b", "3.12", "b.txt")
		b.o.Recipes = []recipe.Recipe{x, y}
		b.in("one", nil, "/bin/echo")
		b.o.Recipes = []recipe.Recipe{y, x}
		if out, _ := b.reads("one", "envs/b/pyvenv.cfg", map[string]string{"a.txt": "2"}); !strings.Contains(out, "version") {
			t.Error(out)
		}
	})
	t.Run("what they generate", func(t *testing.T) {
		b := sharing(t, map[string]string{"front/package.json": "{}", "front/package-lock.json": "1", "shared/index.ts": "x", ".gitignore": "node_modules\nshared/generated\n"})
		b.path(map[string]string{"npm": "#!/bin/sh\necho npm >> \"$LOG\"\nmkdir -p node_modules/a\ncase $PWD in */front) d=../shared/generated; n=front;; *) d=shared/generated; n=root;; esac\nmkdir -p $d; echo $n > $d/$n.ts\n"})
		r := npm("front")
		r.Steps[0].Files = []string{"package.json"}
		b.o.Recipes = append(b.o.Recipes, r)
		b.in("one", nil, "/bin/echo")
		if out, ran := b.reads("two", "shared/generated/root.ts shared/generated/front.ts", nil); out != "root\nfront" {
			t.Errorf("%q with %q", out, ran)
		}
	})
}

// The Python that counts for `install` of the configuration is that of the machine, and not the one it leaves
// in the copy (R-1).
func TestPythonInstalledInTheCopy(t *testing.T) {
	yes := true
	b := sharing(t, map[string]string{"uv.lock": "1"})
	b.path(map[string]string{"python3": "#!/bin/sh\necho Python 3.13.1\n",
		"uv": "#!/bin/sh\necho uv >> \"$LOG\"\nmkdir -p .venv/bin\nprintf '#!/bin/sh\\necho Python 3.12.1\\n' > .venv/bin/python3; chmod +x .venv/bin/python3\necho 'home = /usr/bin' > .venv/pyvenv.cfg\n"})
	b.o.Share = &yes
	b.o.Recipes = []recipe.Recipe{{Dir: ".", From: "`install` in the configuration", Steps: []recipe.Step{{Dir: ".", Lockfiles: []string{"uv.lock"}, Install: []string{"/bin/sh", "-c", "uv sync --frozen"}}}}}
	for i, tree := range []string{"one", "one", "two", "two"} {
		if _, ran := b.in(tree, nil, "/bin/echo"); len(ran) != max(0, 1-i) {
			t.Errorf("%d, %s: %q", i, tree, ran)
		}
	}
	if n := len(store.List()); n != 1 {
		t.Errorf("%d environments", n)
	}
}
