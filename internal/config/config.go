// Package config reads the global configuration (~/.trun/config.toml) and that of each repo
// (.trun.toml). The repo's overrides the global one (section 6 of the spec).
package config

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"
)

type Admission struct {
	Budget          any     `toml:"presupuesto"` // fraction (0.75) or whole number of cores
	CPUHigh         float64 `toml:"cpu_high"`
	CPULow          float64 `toml:"cpu_low"`
	AdmitSpacingS   float64 `toml:"admit_spacing_s"`
	Concurrency     any     `toml:"concurrencia"` // "repo" | "worktree" | N
	LocalPreference float64 `toml:"local_preference_s"`
	MachineWaitS    float64 `toml:"espera_equipo_s"` // for a machine that is not taking jobs and is the only one that can
}

type SO struct {
	MacPolicy          string  `toml:"mac_politica"`
	MacBackgroundAbove float64 `toml:"mac_background_above"`
	LinuxPolicy        string  `toml:"linux_politica"`
	Nice               int     `toml:"nice"`
	OneBlasThread      bool    `toml:"hilos_blas_a_uno"`
}

type Cleanup struct {
	WorkTTLDays int     `toml:"work_ttl_days"`
	LogTTLDays  int     `toml:"log_ttl_days"`
	MinFreeGB   float64 `toml:"min_free_gb"` // with less disk, it takes no jobs from others
}

type Watchdog struct {
	Active       bool     `toml:"activo"`
	WatchCPUPct  float64  `toml:"watch_cpu_pct"`
	WatchSeconds float64  `toml:"watch_seconds"`
	AllowList    []string `toml:"lista_blanca"`
}

type Panel struct {
	Port int `toml:"puerto"`
}

type Network struct {
	Port int `toml:"puerto"` // the same on every machine
}

// Profile is a rule that recognises a kind of command (RF-31). Pointers tell "not defined" from
// "zero" when levels are combined.
type Profile struct {
	Patterns      []string `toml:"patrones"`
	Cores         *int     `toml:"nucleos"`
	Remote        *bool    `toml:"remoto"`
	Requires      []string `toml:"requiere"`
	LocalFallback string   `toml:"vuelta_a_local"`
	Outputs       []string `toml:"salidas"` // nil: it does not say; empty: none
	Repeat        *bool    `toml:"repetir"` // a script that can be launched twice
}

type Task struct {
	Run           string   `toml:"run"`
	Summary       string   `toml:"descripcion"`
	Requires      []string `toml:"requiere"`
	LocalFallback string   `toml:"vuelta_a_local"`
	Profile       string   `toml:"perfil"`
	Cores         *int     `toml:"nucleos"`
	Outputs       []string `toml:"salidas"`
	Repeat        *bool    `toml:"repetir"`
}

type Global struct {
	Admission Admission          `toml:"admision"`
	SO        SO                 `toml:"so"`
	Cleanup   Cleanup            `toml:"limpieza"`
	Watchdog  Watchdog           `toml:"vigilante"`
	Panel     Panel              `toml:"panel"`
	Network   Network            `toml:"red"`
	Copy      Variables          `toml:"copia"`
	Profiles  map[string]Profile `toml:"perfil"`
}

// Variables of your terminal, for every project (0003, R-8 and R-13).
type Variables struct {
	Travel   []string `toml:"variables"`
	StayHere []string `toml:"se_quedan"` // with one of these, the job does not leave
}

type Project struct {
	Root    string `toml:"-"` // directory of the .trun.toml
	Project struct {
		Name        string   `toml:"nombre"`
		Concurrency any      `toml:"concurrencia"`
		Requires    []string `toml:"requiere"`
	} `toml:"proyecto"`
	Dependencies struct {
		Lockfiles []string `toml:"lockfiles"`
		Install   string   `toml:"instalar"`
	} `toml:"dependencias"`
	Copy struct {
		Include   []string `toml:"incluir"`   // ignored by git but copied
		Variables []string `toml:"variables"` // of your terminal, and they do travel
	} `toml:"copia"`
	Profiles map[string]Profile `toml:"perfil"`
	Tasks    map[string]Task    `toml:"tarea"`
}

// Dir is trun's state folder; TRUN_HOME isolates it.
func Dir() string {
	if d := os.Getenv("TRUN_HOME"); d != "" {
		return d
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".trun")
}

func Path(parts ...string) string { return filepath.Join(append([]string{Dir()}, parts...)...) }

func Default() Global {
	return Global{
		Admission: Admission{Budget: 0.75, CPUHigh: 85, CPULow: 70, AdmitSpacingS: 1.5, Concurrency: "repo", LocalPreference: 20, MachineWaitS: 600},
		SO:        SO{MacPolicy: "auto", MacBackgroundAbove: 60, LinuxPolicy: "auto", Nice: 10, OneBlasThread: true},
		Cleanup:   Cleanup{WorkTTLDays: 30, LogTTLDays: 7, MinFreeGB: 5},
		Watchdog: Watchdog{Active: true, WatchCPUPct: 200, WatchSeconds: 60,
			AllowList: []string{"Google Chrome", "Safari", "Camtasia", "Code", "trund"}},
		Panel:   Panel{Port: 7878},
		Network: Network{Port: 7879},
	}
}

const (
	file  = "config.toml"
	valid = "config.valida.toml" // the last valid one, whole
	seen  = "config.leida.json"  // the common settings the file had
)

// Load reads the global configuration. If the file has errors, is empty or has been deleted, it
// returns the last valid one together with the error: neither does trun stop running things
// (RNF-06) nor does a typo change anything (0004, R-24).
func Load() (Global, error) {
	before, had := lastValid()
	b, err := os.ReadFile(Path(file))
	switch {
	case os.IsNotExist(err) && !had:
		return before, nil
	case os.IsNotExist(err):
		return before, fmt.Errorf("falta %s: siguen los ajustes que había", Path(file))
	case err != nil:
		return before, err
	case strings.TrimSpace(string(b)) == "" && had:
		return before, fmt.Errorf("config.toml está vacío: siguen los ajustes que había")
	}
	return interpret(string(b), before)
}

func lastValid() (Global, bool) {
	b, err := os.ReadFile(Path(valid))
	if err != nil {
		return Default(), false
	}
	g, err := interpret(string(b), Default())
	return g, err == nil
}

// SaveValid records the configuration in use. Only the service does it.
func SaveValid(g Global) error {
	var b strings.Builder
	if err := toml.NewEncoder(&b).Encode(g); err != nil {
		return err
	}
	if a, err := os.ReadFile(Path(valid)); err == nil && string(a) == b.String() {
		return nil
	}
	return WriteAtomic(Path(valid), []byte(b.String()), 0o600)
}

func Interpret(text string) (Global, error) { return interpret(text, Default()) }

// interpret reads text on top of base: a missing setting stays as it was. Profiles and variables
// are those of the text, so that they can be removed.
func interpret(text string, base Global) (Global, error) {
	g := base
	g.Profiles, g.Copy = nil, Variables{}
	if _, err := toml.Decode(text, &g); err != nil {
		return base, fmt.Errorf("config.toml: %w", plainly(err, text))
	}
	if err := g.validate(); err != nil {
		return base, fmt.Errorf("config.toml: %w", err)
	}
	return g, nil
}

// plainly says on which line the mistake is and which key it is. What comes after the "=" is not
// repeated: it may be a secret.
func plainly(err error, text string) error {
	var p toml.ParseError
	if !errors.As(err, &p) {
		return err
	}
	ls := strings.Split(text, "\n")
	n := p.Position.Line
	if n < 1 || n > len(ls) {
		return err
	}
	for n > 1 && strings.TrimSpace(ls[n-1]) == "" { // the error is on the last line with something
		n--
	}
	what, _, value := strings.Cut(strings.TrimSpace(ls[n-1]), "=")
	if what = strings.TrimSpace(what); what == "" {
		return fmt.Errorf("la línea %d no se entiende", n)
	}
	if r := []rune(what); len(r) > 40 {
		what = string(r[:40]) + "…"
	}
	if value {
		return fmt.Errorf("línea %d: el valor de %s no vale", n, what)
	}
	return fmt.Errorf("línea %d: no se entiende %q", n, what)
}

func (g Global) validate() error {
	a := g.Admission
	switch {
	case !validBudget(a.Budget):
		return fmt.Errorf("admision.presupuesto debe ser una fracción entre 0 y 1 (0.75) o un número entero de núcleos")
	case a.CPUHigh <= 0 || a.CPUHigh > 100 || a.CPULow <= 0 || a.CPULow > a.CPUHigh:
		return fmt.Errorf("admision: debe cumplirse 0 < cpu_low ≤ cpu_high ≤ 100")
	case a.AdmitSpacingS < 0:
		return fmt.Errorf("admision.admit_spacing_s no puede ser negativo")
	case a.MachineWaitS < 0 || a.LocalPreference < 0:
		return fmt.Errorf("admision: los tiempos de espera no pueden ser negativos")
	case g.Cleanup.MinFreeGB < 0:
		return fmt.Errorf("limpieza.min_free_gb no puede ser negativo")
	case !validDays(g.Cleanup.LogTTLDays) || !validDays(g.Cleanup.WorkTTLDays):
		return fmt.Errorf("limpieza: los días van de 1 a %d", maxDays)
	case !validPort(g.Network.Port) || !validPort(g.Panel.Port) || g.Network.Port == g.Panel.Port:
		return fmt.Errorf("red.puerto y panel.puerto deben ser distintos y estar entre 1024 y 65535")
	case g.SO.Nice < 0 || g.SO.Nice > 20:
		return fmt.Errorf("so.nice debe estar entre 0 y 20")
	}
	if _, _, err := Concurrency(a.Concurrency); err != nil {
		return err
	}
	if !one(g.SO.MacPolicy, "auto", "background", "nice", "none") {
		return fmt.Errorf("so.mac_politica: %q no es auto, background, nice ni none", g.SO.MacPolicy)
	}
	if !one(g.SO.LinuxPolicy, "auto", "background", "systemd", "nice", "none") {
		return fmt.Errorf("so.linux_politica: %q no es auto, background, systemd, nice ni none", g.SO.LinuxPolicy)
	}
	return validateProfiles(g.Profiles)
}

const maxDays = 365

func validDays(n int) bool { return n >= 1 && n <= maxDays }
func validPort(n int) bool { return n >= 1024 && n <= 65535 }

func validateProfiles(ps map[string]Profile) error {
	for n, p := range ps {
		if p.Cores != nil && *p.Cores < 1 {
			return fmt.Errorf("perfil.%s.nucleos debe ser al menos 1", n)
		}
		if p.LocalFallback != "" && !one(p.LocalFallback, "permitir", "prohibir", "avisar") {
			return fmt.Errorf("perfil.%s.vuelta_a_local: %q no es permitir, prohibir ni avisar", n, p.LocalFallback)
		}
	}
	return nil
}

func one(v string, ops ...string) bool {
	for _, o := range ops {
		if v == o {
			return true
		}
	}
	return false
}

// Concurrency interprets "repo", "worktree" or a number N of jobs per repo.
func Concurrency(v any) (mode string, n int, err error) {
	switch x := v.(type) {
	case nil:
		return "repo", 1, nil
	case string:
		if one(x, "repo", "worktree") {
			return x, 1, nil
		}
	case int64:
		if x >= 1 {
			return "repo", int(x), nil
		}
	case int:
		if x >= 1 {
			return "repo", x, nil
		}
	}
	return "repo", 1, fmt.Errorf("concurrencia: %v no es \"repo\", \"worktree\" ni un número ≥ 1", v)
}

// CoresBudget are the cores this machine gives to trun (RF-13). A whole number is cores and a
// decimal, a fraction: `1` is one core and `1.0`, all of them.
func (g Global) CoresBudget(logical int) int {
	n := 1
	switch p := g.Admission.Budget.(type) {
	case int64:
		n = int(p)
	case float64:
		n = int(math.Floor(float64(logical)*p + 1e-9))
	}
	return max(1, min(n, logical))
}

func validBudget(v any) bool {
	switch p := v.(type) {
	case int64:
		return p >= 1
	case float64:
		return p > 0 && p <= 1
	}
	return false
}

func Logical() int { return runtime.NumCPU() }

// LoadProject looks for .trun.toml from dir upwards, without leaving the repo.
func LoadProject(dir string) (*Project, error) {
	for d := dir; ; {
		f := filepath.Join(d, ".trun.toml")
		if b, err := os.ReadFile(f); err == nil {
			p := &Project{Root: d}
			if _, err := toml.Decode(string(b), p); err != nil {
				return nil, fmt.Errorf("%s: %w", f, plainly(err, string(b)))
			}
			if p.Project.Concurrency != nil {
				if _, _, err := Concurrency(p.Project.Concurrency); err != nil {
					return nil, fmt.Errorf("%s: %w", f, err)
				}
			}
			if err := validateProfiles(p.Profiles); err != nil {
				return nil, fmt.Errorf("%s: %w", f, err)
			}
			for _, i := range p.Copy.Include { // nothing from outside the project travels
				if !filepath.IsLocal(i) {
					return nil, fmt.Errorf("%s: copia.incluir: %q no está dentro del proyecto", f, i)
				}
			}
			return p, nil
		}
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return nil, nil
		}
		parent := filepath.Dir(d)
		if parent == d {
			return nil, nil
		}
		d = parent
	}
}

// Initial is the config.toml that `trun setup` writes, with the default values in sight.
const Initial = `# Configuración de trun en esta máquina. Se puede cambiar en caliente con
# ` + "`trun config set <sección.clave> <valor>`" + `.

[admision]
presupuesto = 0.75            # fracción de núcleos, o un entero
cpu_high = 85                 # % CPU total: deja de admitir
cpu_low = 70                  # % CPU total: vuelve a admitir
admit_spacing_s = 1.5
concurrencia = "repo"         # repo | worktree | N
local_preference_s = 20
espera_equipo_s = 600         # al único equipo que puede, si ahora no recibe trabajos

[so]
mac_politica = "auto"         # auto | background | nice | none
mac_background_above = 60
linux_politica = "auto"       # auto | background | systemd | nice | none
nice = 10
hilos_blas_a_uno = true

[limpieza]
work_ttl_days = 30
log_ttl_days = 7
min_free_gb = 5               # con menos disco libre, no recibe trabajos de otros

[vigilante]
activo = true
watch_cpu_pct = 200
watch_seconds = 60
lista_blanca = ["Google Chrome", "Safari", "Camtasia", "Code", "trund"]

[panel]
puerto = 7878

[red]
puerto = 7879                 # el mismo en todos los equipos
`

// WriteAtomic replaces a file without ever leaving it half written (RNF-09). If it is a symbolic
// link, it writes to its target.
func WriteAtomic(path string, data []byte, mode os.FileMode) error {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		path = r
	}
	t, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(t.Name())
	if _, err = t.Write(data); err == nil {
		err = t.Chmod(mode)
	}
	if err == nil {
		err = t.Sync()
	}
	if e := t.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(t.Name(), path)
}

// Baseline is what gets written if there is no config.toml: the settings there were, if it was
// deleted, and not the factory ones, which would go to every machine (0004, R-24).
func Baseline() []byte {
	if _, had := lastValid(); had {
		if b, err := os.ReadFile(Path(valid)); err == nil {
			return append([]byte("# trun ha rehecho este fichero con los ajustes que había, porque faltaba.\n"), b...)
		}
	}
	return []byte(Initial)
}

// Set changes a key of config.toml keeping the rest of the file and its comments (RF-23). value
// is a TOML literal or plain text.
func Set(key, value string) error {
	return SetSeveral([][2]string{{key, value}})
}

// SetSeveral changes several keys at once: all of them hold or none does.
func SetSeveral(changesList [][2]string) error {
	defer exclusively()()
	b, err := os.ReadFile(Path(file))
	if os.IsNotExist(err) || err == nil && strings.TrimSpace(string(b)) == "" {
		b = Baseline()
	} else if err != nil {
		return err
	}
	base, _ := lastValid()
	newOne := string(b)
	for _, c := range changesList {
		i := strings.LastIndex(c[0], ".")
		if i <= 0 || i == len(c[0])-1 {
			return fmt.Errorf("la clave debe ser sección.clave, por ejemplo admision.cpu_high")
		}
		newOne = setIn(newOne, c[0][:i], c[0][i+1:], literal(c[1]))
	}
	g := base
	g.Profiles = nil
	md, err := toml.Decode(newOne, &g)
	if err != nil {
		return plainly(err, newOne)
	}
	for _, u := range md.Undecoded() {
		for _, c := range changesList {
			if u.String() == c[0] {
				return fmt.Errorf("no existe la clave %s", c[0])
			}
		}
	}
	if err := g.validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		return err
	}
	return WriteAtomic(Path(file), []byte(newOne), 0o600)
}

// exclusively makes another trun that is changing config.toml wait: it is read, changed and
// written whole, and at the same time one of the two changes would be lost. If it cannot, it
// goes on.
func exclusively() (release func()) {
	_ = os.MkdirAll(Dir(), 0o700)
	f, err := os.Open(Dir())
	if err != nil {
		return func() {}
	}
	for until := time.Now().Add(2 * time.Second); time.Now().Before(until); time.Sleep(5 * time.Millisecond) {
		if e := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != syscall.EWOULDBLOCK && e != syscall.EINTR {
			break
		}
	}
	return func() { f.Close() }
}

func literal(value string) string {
	var probe map[string]any
	if _, err := toml.Decode("v = "+value, &probe); err != nil {
		return fmt.Sprintf("%q", value)
	}
	return value
}

func setIn(text, secs, k, value string) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	root, inside, end := true, false, -1
	letGo := -1 // the last "section.key" before the sections: that is valid too
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "[") {
			root, inside = false, strings.HasPrefix(t, "["+secs+"]")
			if inside {
				end = i
			}
			continue
		}
		c := k
		switch {
		case root && strings.HasPrefix(t, secs+"."):
			c, letGo = secs+"."+k, i
		case inside && t != "":
			end = i
		default:
			continue
		}
		n, rest, ok := strings.Cut(t, "=")
		if !ok || strings.TrimSpace(n) != c {
			continue
		}
		newer := c + " = " + value
		if j := strings.Index(rest, " #"); j >= 0 && !strings.ContainsAny(rest[:j], "\"[") || strings.Count(rest, `"`) == 2 && j > strings.LastIndex(rest, `"`) {
			newer = fmt.Sprintf("%-29s %s", newer, strings.TrimSpace(rest[j:]))
		}
		lines[i] = newer
		return strings.Join(lines, "\n") + "\n"
	}
	newer := k + " = " + value
	if end < 0 && letGo >= 0 {
		end, newer = letGo, secs+"."+newer
	}
	if end < 0 {
		lines = append(lines, "", "["+secs+"]", newer)
	} else {
		lines = append(lines[:end+1], append([]string{newer}, lines[end+1:]...)...)
	}
	return strings.Join(lines, "\n") + "\n"
}

// ValueOf returns a key of the effective configuration, for example admision.cpu_high.
func ValueOf(key string) (any, error) {
	g, err := Load()
	if err != nil {
		return nil, err
	}
	// Of the common settings, the one in use: the group's, if trun could not write it here.
	if usage, present := lastValid(); present {
		says, seen, valids := g.Shared(), Seen(), usage.Shared()
		maps.DeleteFunc(valids, func(k, _ string) bool { return says[k] != seen[k] }) // just edited
		if n, err := g.Try(valids); err == nil {
			g = n
		}
	}
	var b strings.Builder
	if err := toml.NewEncoder(&b).Encode(g); err != nil {
		return nil, err
	}
	var m map[string]any
	if _, err := toml.Decode(b.String(), &m); err != nil {
		return nil, err
	}
	var v any = m
	for _, p := range strings.Split(key, ".") {
		t, ok := v.(map[string]any)
		if !ok || t[p] == nil {
			return nil, fmt.Errorf("no existe la clave %s", key)
		}
		v = t[p]
	}
	return v, nil
}
