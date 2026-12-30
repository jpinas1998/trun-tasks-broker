package environ

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "environ" {
		if err := WriteFile(os.Args[2]); err != nil {
			panic(err)
		}
		return
	}
	os.Exit(m.Run())
}

func TestRead(t *testing.T) { // R-17
	self, _ := os.Executable()
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("SHELL", "/bin/bash")
	t.Setenv("GIT_DIR", "/no")
	profile := "echo hello, how are you\nexport FROM_MY_PROFILE='with \"quotes\" and\nnewline'\nexport PATH=/my/programs:$PATH\n"
	if err := os.WriteFile(filepath.Join(h, ".bash_profile"), []byte(profile), 0o600); err != nil {
		t.Fatal(err)
	}
	env, err := Load(context.Background(), self)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(env, "FROM_MY_PROFILE=with \"quotes\" and\nnewline") || !slices.ContainsFunc(env, func(v string) bool { return strings.HasPrefix(v, "PATH=/my/programs:") }) {
		t.Errorf("%q", env)
	}
	if slices.ContainsFunc(env, func(v string) bool { return strings.HasPrefix(v, "GIT_") || strings.HasPrefix(v, "SHLVL=") }) {
		t.Errorf("there is something extra: %q", env)
	}
	// A profile that never ends does not leave the service hanging.
	if err := os.WriteFile(filepath.Join(h, ".bash_profile"), []byte("sleep 60\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	if _, err := Load(context.Background(), self); err == nil || time.Since(t0) > deadline+2*time.Second {
		t.Errorf("%v tras %s", err, time.Since(t0))
	}
}
