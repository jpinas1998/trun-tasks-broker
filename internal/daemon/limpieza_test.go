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

// CA-30: unused copies are deleted on their own; the one that has a job, not.
func TestLimpiarCopias(t *testing.T) {
	t.Setenv("TRUN_HOME", t.TempDir())
	cfg, _ := config.Load()
	d := &Daemon{cfg: cfg, days: [2]int{30, 30}, reg: &registry{path: config.Path("daemon.log")}, guests: map[plan.Key]*guest{}}
	peer := "nuc-" + mirror.Fingerprint("k")
	add := func(root string, days int) string {
		n := "web@principal-" + mirror.Fingerprint(root)
		c := config.Path("work", peer, n)
		for _, x := range []string{c, config.Path("mirrors", peer, n+".git")} {
			if err := os.MkdirAll(filepath.Join(x, "inside"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		// The caches of Go and others leave read-only folders.
		_ = os.WriteFile(filepath.Join(c, "inside", "f"), nil, 0o400)
		_ = os.Chmod(filepath.Join(c, "inside"), 0o500)
		t.Cleanup(func() { _ = os.Chmod(filepath.Join(c, "inside"), 0o700) })
		f := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
		_ = os.Chtimes(c, f, f)
		return c
	}
	oldOne, newer, busyOne := add("/a/old", 31), add("/a/new", 29), add("/a/busy", 40)
	d.guests[plan.Key{Origin: "k", ID: 1}] = &guest{runs: RunningJob{Origin: "k", Folder: "k:/a/busy"}}
	if n := d.cleanCopies(context.Background()); n != 1 {
		t.Errorf("deleted %d", n)
	}
	if isFolder(oldOne) || isFolder(config.Path("mirrors", peer, filepath.Base(oldOne)+".git")) {
		t.Error("the old one is still there")
	}
	if !isFolder(newer) || !isFolder(busyOne) {
		t.Error("it deleted one it should not have")
	}
}
