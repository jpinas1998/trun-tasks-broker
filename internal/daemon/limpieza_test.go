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
	d := &Daemon{cfg: cfg, dias: [2]int{30, 30}, reg: &registro{ruta: config.Path("daemon.log")}, ajenos: map[plan.Key]*ajeno{}}
	equipo := "nuc-" + copia.Fingerprint("k")
	pon := func(raiz string, dias int) string {
		n := "web@principal-" + copia.Fingerprint(raiz)
		c := config.Path("work", equipo, n)
		for _, x := range []string{c, config.Path("mirrors", equipo, n+".git")} {
			if err := os.MkdirAll(filepath.Join(x, "dentro"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		// Las cachés de Go y de otros dejan carpetas de solo lectura.
		_ = os.WriteFile(filepath.Join(c, "dentro", "f"), nil, 0o400)
		_ = os.Chmod(filepath.Join(c, "dentro"), 0o500)
		t.Cleanup(func() { _ = os.Chmod(filepath.Join(c, "dentro"), 0o700) })
		f := time.Now().Add(-time.Duration(dias) * 24 * time.Hour)
		_ = os.Chtimes(c, f, f)
		return c
	}
	vieja, nueva, ocupada := pon("/a/vieja", 31), pon("/a/nueva", 29), pon("/a/ocupada", 40)
	d.ajenos[plan.Key{Origin: "k", ID: 1}] = &ajeno{corre: RunningJob{Origin: "k", Folder: "k:/a/ocupada"}}
	if n := d.limpiarCopias(context.Background()); n != 1 {
		t.Errorf("borradas %d", n)
	}
	if esCarpeta(vieja) || esCarpeta(config.Path("mirrors", equipo, filepath.Base(vieja)+".git")) {
		t.Error("la vieja sigue")
	}
	if !esCarpeta(nueva) || !esCarpeta(ocupada) {
		t.Error("ha borrado una que no tocaba")
	}
}
