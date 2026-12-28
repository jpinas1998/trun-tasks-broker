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
	if len(os.Args) == 3 && os.Args[1] == "entorno" {
		if err := WriteFile(os.Args[2]); err != nil {
			panic(err)
		}
		return
	}
	os.Exit(m.Run())
}

func TestLeer(t *testing.T) { // R-17
	yo, _ := os.Executable()
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("SHELL", "/bin/bash")
	t.Setenv("GIT_DIR", "/no")
	profile := "echo hola, qué tal\nexport DE_MI_PERFIL='con \"comillas\" y\nsalto'\nexport PATH=/mis/programas:$PATH\n"
	if err := os.WriteFile(filepath.Join(h, ".bash_profile"), []byte(profile), 0o600); err != nil {
		t.Fatal(err)
	}
	env, err := Load(context.Background(), yo)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(env, "DE_MI_PERFIL=con \"comillas\" y\nsalto") || !slices.ContainsFunc(env, func(v string) bool { return strings.HasPrefix(v, "PATH=/mis/programas:") }) {
		t.Errorf("%q", env)
	}
	if slices.ContainsFunc(env, func(v string) bool { return strings.HasPrefix(v, "GIT_") || strings.HasPrefix(v, "SHLVL=") }) {
		t.Errorf("sobra algo: %q", env)
	}
	// A profile that never ends does not leave the service hanging.
	if err := os.WriteFile(filepath.Join(h, ".bash_profile"), []byte("sleep 60\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	if _, err := Load(context.Background(), yo); err == nil || time.Since(t0) > deadline+2*time.Second {
		t.Errorf("%v tras %s", err, time.Since(t0))
	}
}
