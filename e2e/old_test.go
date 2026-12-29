package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// RNF-18: a machine that still has a trun that spoke Spanish. It links, it is updated from the
// other one and it keeps its key, its group, its settings and its history. TRUN_OLD_BIN is that
// program (`git archive 03b799b`, compiled); without it, there is nothing to try.
func TestOldVersion(t *testing.T) {
	old := os.Getenv("TRUN_OLD_BIN")
	if old == "" {
		t.Skip("TRUN_OLD_BIN is not set")
	}
	t.Parallel()
	c := freshHome(t, "a", "b")
	a, b := c.eq["a"], c.eq["b"]
	a.version("200")
	p, err := os.ReadFile(old)
	if err != nil {
		t.Fatal(err)
	}
	b.bin = filepath.Join(t.TempDir(), "trun")
	b.write(b.bin, string(p))
	n, _ := json.Marshal(map[string]any{"direcciones": []string{b.wifi.dir}, "rangos": []string{"::1/128"}, "router": "aa:bb"})
	b.write(filepath.Join(b.ts, "red.json"), string(n))
	b.env = append(b.env, "TRUN_RED_PRUEBA="+filepath.Join(b.ts, "red.json"), "TRUN_SIN_SERVICIO=1")
	b.write(filepath.Join(b.home, "config.toml"), fmt.Sprintf("[admision]\ncpu_high = 100\ncpu_low = 100\nadmit_spacing_s = 0\npresupuesto = 2 # mine\n[red]\npuerto = %d\n[panel]\npuerto = %d\n", b.port, freePort(t)))
	if r := b.trun("--cores", "1", "sh", "-c", "exit 3"); r.code != 3 {
		t.Fatalf("%+v", r)
	}

	x := a.terminal("link").waits("Enter to continue", "\r").waits("Link them?", "y\n")
	b.until("the request arrives", 10*time.Second, func() bool { return strings.Contains(b.trun("status").out, "quiere vincular") })
	b.terminal().waits("¿Lo aceptas?", "s\n").waits("Salir", "q").end()
	x.waits("They do not have the same version", "").end()
	a.until("a sees b with its version", 5*time.Second, func() bool { m := a.relaunched("b"); return m.State == "other_version" && m.Network == "local Wi-Fi" })
	a.until("one per repo while b does not understand the new setting", 5*time.Second, func() bool { return a.atOnce() == "repo" }) // 0006, R-16
	status := b.trun("status", "--json").out
	if !strings.Contains(status, `"otra_version"`) || !strings.Contains(status, `"wifi local"`) {
		t.Errorf("b sees a like this: %s", status)
	}
	key := reads(filepath.Join(b.home, "clave"))

	// The one that waits its turn there goes on, and its result is noted down.
	runs := b.en("w", "--cores", "2", "sh", "-c", "sleep 3; exit 5")
	runs.Start()
	b.until("running", 5*time.Second, func() bool { return strings.Contains(b.trun("status", "--json").out, `"ejecutando"`) })
	waits := b.en("w", "--cores", "2", "sh", "-c", "echo it goes on; exit 6")
	var said strings.Builder
	waits.Stdout, waits.Stderr = &said, &said
	waits.Start()
	b.until("waiting", 5*time.Second, func() bool { return strings.Contains(b.trun("status", "--json").out, `"en_cola"`) })

	if code, s := a.terminal("link").waits("Continue?", "y\n").waits("They all have the same version", "").end(); code != 0 {
		t.Errorf("%d\n%s", code, s)
	}
	runs.Wait()
	waits.Wait()
	if n, m := runs.ProcessState.ExitCode(), waits.ProcessState.ExitCode(); n != 5 || m != 6 || !strings.Contains(said.String(), "it goes on") {
		t.Errorf("%d and %d\n%s", n, m, said.String())
	}
	a.until("they work together", 10*time.Second, func() bool { return a.relaunched("b").State == "online" })
	for _, e := range c.eq {
		e.until("the new setting", 10*time.Second, func() bool { return e.atOnce() == "resource" })
	}
	if k := reads(filepath.Join(b.home, "key")); k == "" || k != key {
		t.Error("b has lost its key")
	}
	if s := reads(filepath.Join(b.home, "config.toml")); !strings.Contains(s, "[admission]") || !strings.Contains(s, "budget = 2 # mine") {
		t.Errorf("%s", s)
	}
	var got []string
	for _, r := range b.state().Recent {
		got = append(got, fmt.Sprintf("%s %d", r.State, r.Exit))
	}
	if s := strings.Join(got, ", "); s != "failed 6, failed 5, failed 3" {
		t.Errorf("history: %s", s)
	}
	a.project("p", map[string]string{".trun.toml": "[perfil.script]\nsalidas = []\n", "x.sh": "echo it runs\n"}) // the old names, in a project
	a.trun("drain", "a")
	a.launches("p", "sh", "x.sh").es(t, "a job", 0, "it runs", "b over local Wi-Fi", "!it is repeated")
}

// With the program already changed and the trund of before still running, as in the middle of an
// update: they understand each other, and the job waits its turn like any other.
func TestOldService(t *testing.T) {
	old := os.Getenv("TRUN_OLD_BIN")
	if old == "" {
		t.Skip("TRUN_OLD_BIN is not set")
	}
	t.Parallel()
	a := freshHome(t, "a").eq["a"]
	a.write(filepath.Join(a.home, "config.toml"), fmt.Sprintf("[admision]\ncpu_high = 100\ncpu_low = 100\nadmit_spacing_s = 0\n[red]\npuerto = %d\n[panel]\npuerto = %d\n", a.port, freePort(t)))
	a.env = append(a.env, "TRUN_SIN_SERVICIO=1")
	newer := a.bin
	a.bin = old
	if s := a.trun("status").out; !strings.Contains(s, "EN COLA") {
		t.Fatalf("the earlier one does not start: %s", s)
	}
	a.bin = newer
	r := a.trun("--cores", "1", "sh", "-c", "echo it runs; exit 4")
	if r.code != 4 || !strings.Contains(r.out, "it runs") || strings.Contains(r.err, "DAEMON_UNAVAILABLE") {
		t.Errorf("%+v", r)
	}
	if s := a.trun("status").out; !strings.Contains(s, "RECENT") || !strings.Contains(s, "exit 4") {
		t.Errorf("status: %s", s)
	}
	if s := a.trun("doctor").out; !strings.Contains(s, "trund 0.") {
		t.Errorf("doctor: %s", s)
	}
}
