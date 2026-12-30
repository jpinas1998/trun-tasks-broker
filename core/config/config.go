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
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"

	"trun/core/legacy"
)

type Admission struct {
	Budget          any     `toml:"budget"` // fraction (0.75) or whole number of cores
	CPUHigh         float64 `toml:"cpu_high"`
	CPULow          float64 `toml:"cpu_low"`
	AdmitSpacingS   float64 `toml:"admit_spacing_s"`
	Concurrency     any     `toml:"concurrency"`    // "resource" | "repo" | "worktree" | N
	Reserve         string  `toml:"reserve"`        // what a job takes from the budget: "used", what it is expected to use | "asked"
	TestCoresMax    int     `toml:"test_cores_max"` // for a long test suite that uses up the ones it gets: 2, 4 or 8 (0011, R-9)
	FreeRAMPct      float64 `toml:"free_ram_pct"`   // with less available, no other job gets in; 0, it is not looked at
	ShareSuites     bool    `toml:"share_suites"`   // a second machine with room helps with a long pytest (0015, R-17)
	LocalPreference float64 `toml:"local_preference_s"`
	MachineWaitS    float64 `toml:"machine_wait_s"` // for a machine that is not taking jobs and is the only one that can
}

type OS struct {
	MacPolicy          string  `toml:"mac_policy"`
	MacBackgroundAbove float64 `toml:"mac_background_above"`
	LinuxPolicy        string  `toml:"linux_policy"`
	Nice               int     `toml:"nice"`
	OneBlasThread      bool    `toml:"one_blas_thread"`
}

type Cleanup struct {
	EveryDays   int     `toml:"every_days"` // how often the copies are cleaned (0007, R-19)
	WorkTTLDays int     `toml:"work_ttl_days"`
	DepsMaxGB   float64 `toml:"deps_max_gb"` // what is installed for others takes up no more than this
	LogTTLDays  int     `toml:"log_ttl_days"`
	MinFreeGB   float64 `toml:"min_free_gb"` // with less disk, it takes no jobs from others
}

type Watchdog struct {
	Active       bool     `toml:"active"`
	WatchCPUPct  float64  `toml:"watch_cpu_pct"`
	WatchSeconds float64  `toml:"watch_seconds"`
	AllowList    []string `toml:"allow_list"`
}

type Panel struct {
	Port int `toml:"port"`
}

type Network struct {
	Port int `toml:"port"` // the same on every machine
}

// Profile is a rule that recognises a kind of command (RF-31). Pointers tell "not defined" from
// "zero" when levels are combined.
type Profile struct {
	Patterns      []string `toml:"patterns"`
	Cores         *int     `toml:"cores"`
	Remote        *bool    `toml:"remote"`
	Requires      []string `toml:"requires"`
	LocalFallback string   `toml:"local_fallback"`
	Outputs       []string `toml:"outputs"` // nil: it does not say; empty: none
	Repeat        *bool    `toml:"repeat"`  // a script that can be launched twice
	Share         *bool    `toml:"share"`   // [profile.test]: false, no other machine runs part of its suites; true, not even its own hooks forbid it (0015, R-17)
}

type Task struct {
	Run           string   `toml:"run"`
	Summary       string   `toml:"summary"`
	Requires      []string `toml:"requires"`
	LocalFallback string   `toml:"local_fallback"`
	Profile       string   `toml:"profile"`
	Cores         *int     `toml:"cores"`
	Outputs       []string `toml:"outputs"`
	Repeat        *bool    `toml:"repeat"`
	Uses          []string `toml:"uses"` // what it shares with others of the project; nil: it does not say
}

type Global struct {
	Admission Admission          `toml:"admission"`
	OS        OS                 `toml:"os"`
	Cleanup   Cleanup            `toml:"cleanup"`
	Watchdog  Watchdog           `toml:"watchdog"`
	Panel     Panel              `toml:"panel"`
	Network   Network            `toml:"network"`
	Copy      Variables          `toml:"copy"`
	Profiles  map[string]Profile `toml:"profile"`

	// What a .trun.toml could say, by project: by its short name or by its origin (0006, R-17).
	Projects map[string]map[string]any `toml:"project"`
}

// Variables of your terminal, for every project (0003, R-8 and R-13).
type Variables struct {
	Travel   []string `toml:"variables"`
	StayHere []string `toml:"stay_here"` // with one of these, the job does not leave
}

type Project struct {
	Root    string `toml:"-"` // directory of the .trun.toml, or of the project if it has none
	File    bool   `toml:"-"` // there is a .trun.toml
	Section string `toml:"-"` // what config.toml says of it, whole
	raw     map[string]any
	Project struct {
		Name        string   `toml:"name"`
		Concurrency any      `toml:"concurrency"`
		Requires    []string `toml:"requires"`
	} `toml:"project"`
	Dependencies struct {
		Lockfiles []string `toml:"lockfiles"`
		Install   string   `toml:"install"` // it replaces everything trun detects
		Steps     []Step   `toml:"steps"`
		// By runner, the command that says whether it works on a machine (0007, R-13).
		Check map[string]string `toml:"check"`
		// What is installed is shared with the other copies of the project or not, whatever trun sees
		// (0012, R-8); and the variables that reach the installation (0012, R-2).
		Share     *bool    `toml:"share"`
		Variables []string `toml:"variables"`
	} `toml:"dependencies"`
	Copy struct {
		Include   []string          `toml:"include"`   // ignored by git but copied
		Variables []string          `toml:"variables"` // of your terminal, and they do travel
		Values    map[string]string `toml:"values"`    // only for the tests on other machines (0007, R-7)
	} `toml:"copy"`
	Uses     map[string][]string `toml:"uses"` // by runner, what it shares with others of the project
	Profiles map[string]Profile  `toml:"profile"`
	Tasks    map[string]Task     `toml:"task"`
}

// Step is an installation the project declares for a language, in a folder (0007, R-2).
type Step struct {
	For       string   `toml:"for"`
	In        string   `toml:"in"`
	Install   string   `toml:"install"`
	DependsOn []string `toml:"depends_on"` // relative to In
}

func (p *Project) validateSteps() error {
	d := p.Dependencies
	if d.Install != "" && len(d.Steps) > 0 {
		return errors.New("dependencies: `install` replaces everything, so it cannot go with `steps`")
	}
	for i, s := range d.Steps {
		switch {
		case !slices.Contains([]string{"python", "node", "dart"}, s.For):
			return fmt.Errorf("dependencies.steps: step %d has to say its language: for = \"python\", \"node\" or \"dart\"", i+1)
		case strings.TrimSpace(s.Install) == "":
			return fmt.Errorf("dependencies.steps: step %d does not say what to run in `install`", i+1)
		case s.In != "" && !filepath.IsLocal(s.In):
			return fmt.Errorf("dependencies.steps: %q is not inside the project", s.In)
		}
	}
	for n := range p.Copy.Values {
		if !reVariable.MatchString(n) {
			return fmt.Errorf("copy.values: %q is not the name of a variable", n)
		}
	}
	for _, n := range d.Variables {
		if !reVariable.MatchString(n) {
			return fmt.Errorf("dependencies.variables: %q is not the name of a variable", n)
		}
	}
	return nil
}

var reVariable = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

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
		Admission: Admission{Budget: 0.75, CPUHigh: 85, CPULow: 70, AdmitSpacingS: 1.5, Concurrency: "resource", Reserve: "used", TestCoresMax: 8, FreeRAMPct: 15, ShareSuites: true, LocalPreference: 20, MachineWaitS: 600},
		OS:        OS{MacPolicy: "auto", MacBackgroundAbove: 60, LinuxPolicy: "auto", Nice: 10, OneBlasThread: true},
		Cleanup:   Cleanup{EveryDays: 1, WorkTTLDays: 30, DepsMaxGB: 10, LogTTLDays: 7, MinFreeGB: 5},
		Watchdog: Watchdog{Active: true, WatchCPUPct: 200, WatchSeconds: 60,
			AllowList: []string{"Google Chrome", "Safari", "Camtasia", "Code", "trund"}},
		Panel:   Panel{Port: 7878},
		Network: Network{Port: 7879},
	}
}

const (
	file  = "config.toml"
	valid = "config.valid.toml" // the last valid one, whole
	seen  = "config.seen.json"  // the common settings the file had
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
		return before, fmt.Errorf("%s is missing: the previous settings still apply", Path(file))
	case err != nil:
		return before, err
	case strings.TrimSpace(string(b)) == "" && had:
		return before, fmt.Errorf("config.toml is empty: the previous settings still apply")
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
	g.Profiles, g.Projects, g.Copy = nil, nil, Variables{}
	if _, err := toml.Decode(legacy.TOML(text), &g); err != nil {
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
		return fmt.Errorf("line %d cannot be understood", n)
	}
	if r := []rune(what); len(r) > 40 {
		what = string(r[:40]) + "…"
	}
	if value {
		return fmt.Errorf("line %d: the value of %s is not valid", n, what)
	}
	return fmt.Errorf("line %d: %q cannot be understood", n, what)
}

func (g Global) validate() error {
	a := g.Admission
	switch {
	case !validBudget(a.Budget):
		return fmt.Errorf("admission.budget must be a fraction between 0 and 1 (0.75) or a whole number of cores")
	case a.CPUHigh <= 0 || a.CPUHigh > 100 || a.CPULow <= 0 || a.CPULow > a.CPUHigh:
		return fmt.Errorf("admission: it must hold that 0 < cpu_low ≤ cpu_high ≤ 100")
	case a.AdmitSpacingS < 0:
		return fmt.Errorf("admission.admit_spacing_s cannot be negative")
	case a.MachineWaitS < 0 || a.LocalPreference < 0:
		return fmt.Errorf("admission: waiting times cannot be negative")
	case a.FreeRAMPct < 0 || a.FreeRAMPct > 90:
		return fmt.Errorf("admission.free_ram_pct goes from 0 to 90")
	case !one(a.Reserve, "used", "asked"):
		return fmt.Errorf("admission.reserve: %q is not valid: it is \"used\" or \"asked\"", a.Reserve)
	case a.TestCoresMax != 2 && a.TestCoresMax != 4 && a.TestCoresMax != 8:
		return fmt.Errorf("admission.test_cores_max: %d is not valid: it is 2, 4 or 8", a.TestCoresMax)
	case g.Cleanup.MinFreeGB < 0:
		return fmt.Errorf("cleanup.min_free_gb cannot be negative")
	case g.Cleanup.DepsMaxGB <= 0:
		return fmt.Errorf("cleanup.deps_max_gb must be more than 0")
	case g.Cleanup.EveryDays < 1 || g.Cleanup.EveryDays > maxEvery:
		return fmt.Errorf("cleanup.every_days goes from 1 to %d", maxEvery)
	case !validDays(g.Cleanup.LogTTLDays) || !validDays(g.Cleanup.WorkTTLDays):
		return fmt.Errorf("cleanup: days go from 1 to %d", maxDays)
	case !validPort(g.Network.Port) || !validPort(g.Panel.Port) || g.Network.Port == g.Panel.Port:
		return fmt.Errorf("network.port and panel.port must be different and between 1024 and 65535")
	case g.OS.Nice < 0 || g.OS.Nice > 20:
		return fmt.Errorf("os.nice must be between 0 and 20")
	}
	if _, _, err := Concurrency(a.Concurrency); err != nil {
		return err
	}
	if !one(g.OS.MacPolicy, "auto", "background", "nice", "none") {
		return fmt.Errorf("os.mac_policy: %q is not auto, background, nice or none", g.OS.MacPolicy)
	}
	if !one(g.OS.LinuxPolicy, "auto", "background", "systemd", "nice", "none") {
		return fmt.Errorf("os.linux_policy: %q is not auto, background, systemd, nice or none", g.OS.LinuxPolicy)
	}
	for n := range g.Projects {
		if _, err := g.section(n, nil); err != nil {
			return fmt.Errorf("project.%q: %w", n, err)
		}
	}
	return validateProfiles(g.Profiles)
}

const maxDays, maxEvery = 365, 30

func validDays(n int) bool { return n >= 1 && n <= maxDays }
func validPort(n int) bool { return n >= 1024 && n <= 65535 }

func validateProfiles(ps map[string]Profile) error {
	for n, p := range ps {
		if p.Cores != nil && *p.Cores < 1 {
			return fmt.Errorf("profile.%s.cores must be at least 1", n)
		}
		if p.LocalFallback != "" && !one(p.LocalFallback, "allow", "forbid", "warn") {
			return fmt.Errorf("profile.%s.local_fallback: %q is not allow, forbid or warn", n, p.LocalFallback)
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

// Concurrency interprets "resource", "repo", "worktree" or a number N of jobs per repo. All but
// the first are a cap on top of what each job uses (0006, R-15). The number of "resource" is for
// an earlier version, which takes it as one per repo.
func Concurrency(v any) (mode string, n int, err error) {
	switch x := v.(type) {
	case nil:
		return "resource", 1, nil
	case string:
		if one(x, "resource", "repo", "worktree") {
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
	return "repo", 1, fmt.Errorf("concurrency: %v is not \"resource\", \"repo\", \"worktree\" or a number ≥ 1", v)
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
			raw := map[string]any{}
			if _, err := toml.Decode(legacy.TOML(string(b)), &raw); err != nil {
				return nil, fmt.Errorf("%s: %w", f, plainly(err, string(b)))
			}
			p, err := projectFrom(raw)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", f, plainly(err, string(b)))
			}
			p.Root, p.File = d, true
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

// projectFrom reads what a .trun.toml says, once it is known to be TOML.
func projectFrom(raw map[string]any) (*Project, error) {
	var b strings.Builder
	if err := toml.NewEncoder(&b).Encode(raw); err != nil {
		return nil, err
	}
	p := &Project{raw: raw}
	if _, err := toml.Decode(b.String(), p); err != nil {
		var x toml.ParseError
		if errors.As(err, &x) { // its line is not that of the file
			return nil, fmt.Errorf("the value of %s is not valid", x.LastKey)
		}
		return nil, err
	}
	if p.Project.Concurrency != nil {
		if _, _, err := Concurrency(p.Project.Concurrency); err != nil {
			return nil, err
		}
	}
	if err := validateProfiles(p.Profiles); err != nil {
		return nil, err
	}
	if err := p.validateSteps(); err != nil {
		return nil, err
	}
	for _, i := range p.Copy.Include { // nothing from outside the project travels
		if !filepath.IsLocal(i) {
			return nil, fmt.Errorf("copy.include: %q is not inside the project", i)
		}
	}
	return p, nil
}

// Of is what is known of a project: what its .trun.toml says (p, nil if it has none) and, key by
// key, what config.toml says under one of its names. Without either, nil.
func (g Global) Of(p *Project, root string, names ...string) (*Project, error) {
	i := slices.IndexFunc(names, func(n string) bool { return n != "" && g.Projects[n] != nil })
	if i < 0 {
		return p, nil
	}
	n, err := g.section(names[i], p)
	if err != nil {
		return p, err
	}
	if n.Root = root; p != nil {
		n.Root, n.File = p.Root, p.File
	}
	return n, nil
}

func (g Global) section(name string, p *Project) (*Project, error) {
	low, own := map[string]any{}, map[string]any{}
	for k, v := range g.Projects[name] {
		if k == "concurrency" || k == "requires" {
			own[k] = v
		} else {
			low[k] = v
		}
	}
	low["project"] = own
	var b strings.Builder
	if err := toml.NewEncoder(&b).Encode(low); err != nil {
		return nil, err
	}
	if p != nil {
		below, _ := low["dependencies"].(map[string]any)
		above, _ := p.raw["dependencies"].(map[string]any)
		for a, b := range map[string]string{"install": "steps", "steps": "install"} { // the project's own way rules
			if above[a] != nil && below[b] != nil {
				below = maps.Clone(below)
				delete(below, b)
				low["dependencies"] = below
			}
		}
		low = over(low, p.raw)
	}
	n, err := projectFrom(low)
	if err == nil {
		n.Section = b.String()
	}
	return n, err
}

// over puts one table on top of another, key by key.
func over(low, high map[string]any) map[string]any {
	r := maps.Clone(low)
	for k, v := range high {
		a, x := low[k].(map[string]any)
		b, y := v.(map[string]any)
		if x && y {
			r[k] = over(a, b)
		} else {
			r[k] = v
		}
	}
	return r
}

// Initial is the config.toml that `trun setup` writes, with the default values in sight.
const Initial = `# Configuration of trun on this machine. It can be changed live with
# ` + "`trun config set <section.key> <value>`" + `.

[admission]
budget = 0.75                 # fraction of cores, or a whole number
cpu_high = 85                 # total CPU %: stops admitting
cpu_low = 70                  # total CPU %: admits again
admit_spacing_s = 1.5
concurrency = "resource"      # resource | repo | worktree | N
reserve = "used"              # used | asked: a job takes what its last runs used, or all it is granted
test_cores_max = 8            # the most for a test of over a minute that uses up its cores: 4, 8, or 2 for never more
free_ram_pct = 15             # with less memory available, no other job gets in
share_suites = true           # another machine with room that nobody wants helps with a long pytest
local_preference_s = 20
machine_wait_s = 600          # for the only machine that can, if it takes no jobs now

[os]
mac_policy = "auto"           # auto | background | nice | none
mac_background_above = 60
linux_policy = "auto"         # auto | background | systemd | nice | none
nice = 10
one_blas_thread = true

[cleanup]
every_days = 1                # the copies from other machines, from 1 to 30
work_ttl_days = 30
deps_max_gb = 10              # their dependencies: above it, the least used are deleted
log_ttl_days = 7
min_free_gb = 5               # with less free disk, it takes no jobs from others

[watchdog]
active = true
watch_cpu_pct = 200
watch_seconds = 60
allow_list = ["Google Chrome", "Safari", "Camtasia", "Code", "trund"]

[panel]
port = 7878

[network]
port = 7879                   # the same on every machine
`

// WriteAtomic replaces a file without ever leaving it half written (RNF-09). If it is a symbolic
// link, it writes to its target.
func WriteAtomic(path string, data []byte, mode os.FileMode) error {
	return WriteAtomicIf(path, data, mode, func() error { return nil })
}

// WriteAtomicIf is the same if, with everything ready and just before replacing the file, last finds
// nothing against it.
func WriteAtomicIf(path string, data []byte, mode os.FileMode, last func() error) error {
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
	if err == nil {
		err = last()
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
			return append([]byte("# trun has rebuilt this file with the previous settings, because it was missing.\n"), b...)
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
	newOne := legacy.TOML(string(b))
	changesList = slices.Clone(changesList)
	for n := range changesList {
		c := &changesList[n]
		c[0] = legacy.TOMLKey(c[0])
		i := strings.LastIndex(c[0], ".")
		if i <= 0 || i == len(c[0])-1 {
			return fmt.Errorf("the key must be section.key, for example admission.cpu_high")
		}
		newOne = setIn(newOne, c[0][:i], c[0][i+1:], literal(c[1]))
	}
	newOne = legacy.TOML(newOne) // the value too: `prohibir`
	g := base
	g.Profiles, g.Projects = nil, nil
	md, err := toml.Decode(newOne, &g)
	if err != nil {
		return plainly(err, newOne)
	}
	for _, u := range md.Undecoded() {
		for _, c := range changesList {
			if u.String() == c[0] {
				return fmt.Errorf("there is no key %s", c[0])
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

// ValueOf returns a key of the effective configuration, for example admission.cpu_high.
func ValueOf(key string) (any, error) {
	key = legacy.TOMLKey(key)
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
			return nil, fmt.Errorf("there is no key %s", key)
		}
		v = t[p]
	}
	return v, nil
}
