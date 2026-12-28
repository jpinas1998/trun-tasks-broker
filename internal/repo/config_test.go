package repo

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"trun/internal/config"
)

// 0006, CA-19: the section of config.toml is found by the short name or by the origin, and a
// short name that two projects share holds for neither.
func TestLoad(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	d := filepath.Join(t.TempDir(), "shop")
	for _, a := range [][]string{{"init", "-q", d}, {"-C", d, "remote", "add", "origin", "git@github.com:acme/shop.git"}} {
		if b, err := exec.Command("git", a...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v", b, err)
		}
	}
	section := func(name string) config.Global {
		g, err := config.Interpret("[project.\"" + name + "\".uses]\nscript = []\n")
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	k, err := Load(d, config.Default())
	if err != nil || k.Config != nil || k.Notice != "" {
		t.Fatalf("with nothing said: %+v %v", k, err)
	}
	id := k.Project("")
	for _, n := range []string{"shop", id} {
		k, err := Load(d, section(n))
		if err != nil || k.Config == nil || k.Config.Uses["script"] == nil || k.Config.Root != k.Root || k.Notice != "" {
			t.Errorf("%s: %+v %v", n, k, err)
		}
	}
	if err := SaveNames(Names{"shop": {id: time.Now(), "github.com/other/shop": time.Now().Add(-nameLasts)}}); err != nil {
		t.Fatal(err)
	}
	if k, _ := Load(d, section("shop")); k.Config == nil || k.Notice != "" {
		t.Errorf("the other one has not been used for a month: %+v", k)
	}
	ns := ReadNames()
	if !ns.Note("shop", "github.com/other/shop", time.Now()) || ns.Note("shop", "github.com/other/shop", time.Now()) {
		t.Error("once a day is enough")
	}
	if err := SaveNames(ns); err != nil {
		t.Fatal(err)
	}
	if k, _ := Load(d, section("shop")); k.Config != nil || k.Notice == "" {
		t.Errorf("an ambiguous name holds: %+v", k)
	}
	if k, _ := Load(d, section(id)); k.Config == nil || k.Notice != "" {
		t.Errorf("the origin is not ambiguous: %+v", k)
	}
	os.WriteFile(filepath.Join(d, ".trun.toml"), []byte("[uses]\nscript = [\"mail\"]\n"), 0o644)
	if k, _ := Load(d, section(id)); len(k.Config.Uses["script"]) != 1 || !k.Config.File {
		t.Errorf("the one of the repository goes first: %+v", k.Config)
	}
}
