package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"trun/internal/config"
	"trun/internal/copia"
	"trun/internal/plan"
)

// CA-30: las copias sin uso se borran solas; la que tiene un trabajo, no.
func TestLimpiarCopias(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	cfg, _ := config.Load()
	d := &Daemon{cfg: cfg, days: [2]int{30, 30}, reg: &registry{path: config.Path("daemon.log")}, guests: map[plan.Key]*guest{}}
	peer := "nuc-" + mirror.Fingerprint("k")
	add := func(root string, days int) string {
		n := "web@principal-" + mirror.Fingerprint(root)
		c := config.Path("work", peer, n)
		for _, x := range []string{c, config.Path("mirrors", peer, n+".git")} {
			if err := os.MkdirAll(filepath.Join(x, "dentro"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		// Las cachés de Go y de otros dejan carpetas de solo lectura.
		_ = os.WriteFile(filepath.Join(c, "dentro", "f"), nil, 0o400)
		_ = os.Chmod(filepath.Join(c, "dentro"), 0o500)
		t.Cleanup(func() { _ = os.Chmod(filepath.Join(c, "dentro"), 0o700) })
		f := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
		_ = os.Chtimes(c, f, f)
		return c
	}
	oldOne, newer, busyOne := add("/a/vieja", 31), add("/a/nueva", 29), add("/a/ocupada", 40)
	d.guests[plan.Key{Origin: "k", ID: 1}] = &guest{runs: RunningJob{Origin: "k", Folder: "k:/a/ocupada"}}
	if n := d.cleanCopies(context.Background()); n != 1 {
		t.Errorf("borradas %d", n)
	}
	if isFolder(oldOne) || isFolder(config.Path("mirrors", peer, filepath.Base(oldOne)+".git")) {
		t.Error("la vieja sigue")
	}
	if !isFolder(newer) || !isFolder(busyOne) {
		t.Error("ha borrado una que no tocaba")
	}
}
