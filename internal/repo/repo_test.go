package repo

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestDe(t *testing.T) {
	d, _ := filepath.EvalSymlinks(t.TempDir())
	git := func(a ...string) {
		t.Helper()
		if o, err := exec.Command("git", append([]string{"-c", "user.name=x", "-c", "user.email=x@x", "-c", "commit.gpgsign=false"}, a...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", a, o)
		}
	}
	api := filepath.Join(d, "api")
	git("init", "-q", api)
	git("-C", api, "commit", "-q", "--allow-empty", "-m", "x")
	git("-C", api, "worktree", "add", "-q", filepath.Join(d, "api-login"))
	os.MkdirAll(filepath.Join(api, "src", "x"), 0o755)
	os.Mkdir(filepath.Join(d, "loose"), 0o755)

	a, b := De(filepath.Join(api, "src", "x")), De(filepath.Join(d, "api-login"))
	if a != (Repo{filepath.Join(api, ".git"), api, "api", "principal"}) {
		t.Errorf("%+v", a)
	}
	if b != (Repo{a.Common, filepath.Join(d, "api-login"), "api", "api-login"}) {
		t.Errorf("the worktree must share the repo: %+v", b)
	}
	if s := De(filepath.Join(d, "loose")); s.Tree != "no git" || s.Name != "loose" {
		t.Errorf("%+v", s)
	}
}

func TestProject(t *testing.T) { // CA-39 and R-28
	for _, url := range []string{"https://github.com/Acme/API", "https://yo:x@github.com/acme/api.git", "git@github.com:acme/api.git",
		"github-work:acme/api", "ssh://git@github.com:22/acme/api.git/", "/srv/acme/api.git", `C:\repos\acme\api`} {
		d := t.TempDir()
		if o, err := exec.Command("git", "init", "-q", d).CombinedOutput(); err != nil {
			t.Fatal(string(o))
		}
		if o, err := exec.Command("git", "-C", d, "remote", "add", "origin", url).CombinedOutput(); err != nil {
			t.Fatal(string(o))
		}
		if p := De(d).Project(""); p != "acme/api" {
			t.Errorf("%s: %q", url, p)
		}
		if p := De(d).Project("mine"); p != "mine" {
			t.Errorf("the declared name takes precedence: %q", p)
		}
	}
	d := t.TempDir()
	if p := De(d).Project(""); p != filepath.Base(d) {
		t.Error(p)
	}
}
