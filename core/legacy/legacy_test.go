package legacy

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Each name has one translation, and none is another one's old name: if not, a message could not
// be read back.
func TestOneToOne(t *testing.T) {
	check := func(what string, m map[string]string) {
		seen := map[string]string{}
		for a, b := range m {
			if o, ok := seen[b]; ok {
				t.Errorf("%s: %s and %s become %s", what, a, o, b)
			}
			if _, ok := m[b]; ok {
				t.Errorf("%s: %s becomes %s, which is an old name too", what, a, b)
			}
			seen[b] = a
		}
	}
	check("keys", keys)
	for k, m := range values {
		check(k, m)
		if _, ok := keys[k]; ok {
			t.Errorf("the values of %s are kept under its old name", k)
		}
	}
	for k := range anyKeys {
		if _, ok := keys[k]; ok || !slices.Contains(slices.Collect(maps.Values(keys)), k) {
			t.Errorf("%s is not a new name", k)
		}
	}
	check("toml", tomlKeys)
}

func TestTranslate(t *testing.T) {
	for old, newer := range map[string]string{
		`{"t":"latido","n":3,"cuerpo":{"estado":"en_linea","corren":[{"origen":"k","inicio":"x"}],"red":"wifi local"}}`: `{"t":"heartbeat","n":3,"body":{"state":"online","running_jobs":[{"origin":"k","started_at":"x"}],"network":"local Wi-Fi"}}`,
		// The names of projects and machines are not trun's.
		`{"doc":{"colores":{"equipo":{"v":{"c":1,"uso":9},"m":{"n":1,"de":"k"}}},"modo":{"v":"libre","m":{"n":0}}}}`: `{"doc":{"colours":{"equipo":{"v":{"c":1,"usage":9},"m":{"n":1,"from":"k"}}},"mode":{"v":"freest","m":{"n":0}}}}`,
		`{"cambios":{"salida":"salida 2"}}`: `{"changes":{"salida":"salida 2"}}`,
		// The common settings: their names, and the values of one of them.
		`{"ajustes":{"ceder":{"v":"discreto","m":{"n":1}},"a_la_vez":{"v":"\"repo\"","m":{"n":0}}},"confirmado":{"v":{"dias_salidas":{"dato":{"v":"3","m":{"n":2}},"estaban":{"k":[1,2]}}},"m":{"n":1}}}`: `{"settings":{"cede":{"v":"discreet","m":{"n":1}},"at_once":{"v":"\"repo\"","m":{"n":0}}},"confirmed":{"v":{"log_days":{"datum":{"v":"3","m":{"n":2}},"were":{"k":[1,2]}}},"m":{"n":1}}}`,
		`{"origen":"agente: claude","motivo":"salida","nombre":"salida"}`: `{"origin":"agent: claude","reason":"left","name":"salida"}`,
		`{"t":"none","codigo":"SIN_OTRO"}`:                                `{"t":"none","code":"NO_OTHER"}`,
		`[{"fase":"espera","ms":1.50,"si":true,"baja":null},[]]`:          `[{"phase":"wait","ms":1.50,"yes":true,"removal":null},[]]`,
	} {
		if s := string(Modern([]byte(old))); s != newer {
			t.Errorf("Modern:\n%s\n%s", s, newer)
		}
		if s := string(Old([]byte(newer))); s != old {
			t.Errorf("Old:\n%s\n%s", s, old)
		}
		if s := string(Modern([]byte(newer))); s != newer {
			t.Errorf("twice:\n%s\n%s", s, newer)
		}
	}
	for _, bad := range []string{"", "{", `{"equipo":1} x`, `{"equipo"}`} {
		if s := string(Modern([]byte(bad))); s != bad {
			t.Errorf("%q → %q", bad, s)
		}
	}
}

func TestTOML(t *testing.T) {
	for old, newer := range map[string]string{
		"# admision\n[admision] # red\npresupuesto = 3   # nucleos\ncpu_high = 85\n\n[so]\nmac_politica = 'auto'\n":                              "# admision\n[admission] # red\nbudget = 3   # nucleos\ncpu_high = 85\n\n[os]\nmac_policy = 'auto'\n",
		"[perfil.salidas]\nsalidas = [\n  \"salidas\", # red\n  'a]b',\n]\nvuelta_a_local = \"prohibir\"\nnucleos = 2":                           "[profile.salidas]\noutputs = [\n  \"salidas\", # red\n  'a]b',\n]\nlocal_fallback = \"forbid\"\ncores = 2",
		"admision.presupuesto = 0.5\nperfil = { interactivo = { nucleos = 1 }, red = {remoto = false} }\n":                                       "admission.budget = 0.5\nprofile = { interactive = { cores = 1 }, red = {remote = false} }\n",
		"[tarea.red]\nrun = \"echo salidas = 1\"\ndescripcion = \"\"\"\nred = 1\n\"\"\"\nperfil = \"interactivo\"\n[\"proyecto\"]\nnombre='red'": "[task.red]\nrun = \"echo salidas = 1\"\nsummary = \"\"\"\nred = 1\n\"\"\"\nprofile = \"interactive\"\n[\"project\"]\nname='red'",
		"": "",
		// With a mistake it is left alone: whoever reads it will say where it is.
		"[admision\npresupuesto = 1\n": "[admision\npresupuesto = 1\n",
		"[admision]\ncpu_high = = 1\n": "[admission]\ncpu_high = = 1\n",
		"red\n":                        "red\n",
	} {
		if s := TOML(old); s != newer {
			t.Errorf("%q\n got %q\nwant %q", old, s, newer)
		}
		if s := TOML(newer); s != newer {
			t.Errorf("twice: %q → %q", newer, s)
		}
	}
	for a, b := range map[string]string{"admision.presupuesto": "admission.budget", "perfil.red.nucleos": "profile.red.cores", "admission.budget": "admission.budget", "x": "x"} {
		if s := TOMLKey(a); s != b {
			t.Errorf("%s → %s", a, s)
		}
	}
}

func TestHome(t *testing.T) {
	d := filepath.Join(t.TempDir(), "with [brackets]")
	write := func(f, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(d, f)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, f), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	has := func(f, s string) {
		t.Helper()
		if b, err := os.ReadFile(filepath.Join(d, f)); err != nil || string(b) != s {
			t.Errorf("%s: %q %v", f, b, err)
		}
	}
	write("clave", "secret")
	write("grupo.json", "{\n \"doc\": {\"equipos\": {}}\n}")
	write("config.toml", "[red]\npuerto = 1 # mine\n")
	write("objetos/a.json", `{"raiz":"/x","copias":{"red":"n"}}`)
	write("objetos/a.git/HEAD", "h")
	write("mirrors/k/c.git/instalado", "x")
	write("mirrors/k/c.git/dependencias.json", `{". npm ci":{"huella":"h","deja":["node_modules"]}}`)
	write("mirrors/k/c.git/refs/trun/ultimo", "c")
	write("logs/1.log", "salida")
	for range 2 { // the second time there is nothing left to do
		if err := Home(d); err != nil {
			t.Fatal(err)
		}
		has("key", "secret")
		has("group.json", `{"doc":{"peers":{}}}`)
		has("config.toml", "[network]\nport = 1 # mine\n")
		has("objects/a.json", `{"root":"/x","copies":{"red":"n"}}`)
		has("objects/a.git/HEAD", "h")
		has("mirrors/k/c.git/installed", "x")
		has("mirrors/k/c.git/dependencies.json", `{". npm ci":{"fingerprint":"h","leaves":["node_modules"]}}`)
		has("mirrors/k/c.git/refs/trun/last", "c")
		has("logs/1.log", "salida")
		has(Kept+"/config.toml", "[red]\npuerto = 1 # mine\n")
		has(Kept+"/clave", "secret")
	}
	// Something newer is not overwritten.
	write("grupo.json", `{"doc":null}`)
	write("objetos/a.git/HEAD", "old")
	write("objetos/b.git/HEAD", "b")
	if err := Home(d); err != nil {
		t.Fatal(err)
	}
	has("group.json", `{"doc":{"peers":{}}}`)
	has("objects/a.git/HEAD", "h")
	has("objects/b.git/HEAD", "b")
}
