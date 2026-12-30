package config

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
)

// Settings that hold for every machine (0004, R-15). They travel through the group with these
// names; each machine writes them in its config.toml, translated to its system.
const (
	SettingCPU     = "cpu" // the two limits together: [stop, resume]
	SettingAtOnce  = "at_once"
	SettingPause   = "pause_s"
	SettingCede    = "cede" // auto, discreet or power
	SettingOutputs = "log_days"
	SettingCopies  = "copy_days"
	SettingEvery   = "every_days"
)

const (
	CedeAuto     = "auto"
	CedeDiscreet = "discreet"
	CedePower    = "power"
)

func (g *Global) policy() (*string, string) {
	if runtime.GOOS == "darwin" {
		return &g.OS.MacPolicy, "os.mac_policy"
	}
	return &g.OS.LinuxPolicy, "os.linux_policy"
}

var policies = map[string]string{CedeAuto: "auto", CedeDiscreet: "background", CedePower: "none"}

func number(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// Shared gets the common settings out of the configuration.
func (g Global) Shared() map[string]string {
	p, _ := g.policy()
	cede := CedeAuto // "nice" and "systemd" are variants of this system: they are not shared out
	for c, v := range policies {
		if v == *p {
			cede = c
		}
	}
	turnN, _ := json.Marshal(g.Admission.Concurrency)
	return map[string]string{
		SettingCPU:     fmt.Sprintf("[%s,%s]", number(g.Admission.CPUHigh), number(g.Admission.CPULow)),
		SettingAtOnce:  string(turnN),
		SettingPause:   number(g.Admission.AdmitSpacingS),
		SettingCede:    cede,
		SettingOutputs: strconv.Itoa(g.Cleanup.LogTTLDays),
		SettingCopies:  strconv.Itoa(g.Cleanup.WorkTTLDays),
		SettingEvery:   strconv.Itoa(g.Cleanup.EveryDays),
	}
}

// keys translates a common setting to the config.toml lines of this machine.
func (g Global) keys(setting, value string) ([][2]string, error) {
	switch setting {
	case SettingCPU:
		var p []float64
		if json.Unmarshal([]byte(value), &p) != nil || len(p) != 2 {
			return nil, fmt.Errorf("the CPU limits are two numbers")
		}
		return [][2]string{{"admission.cpu_high", number(p[0])}, {"admission.cpu_low", number(p[1])}}, nil
	case SettingAtOnce:
		return [][2]string{{"admission.concurrency", value}}, nil
	case SettingPause:
		return [][2]string{{"admission.admit_spacing_s", value}}, nil
	case SettingCede:
		v, ok := policies[value]
		if !ok {
			return nil, fmt.Errorf("%q is not auto, discreet or power", value)
		}
		_, k := g.policy()
		return [][2]string{{k, `"` + v + `"`}}, nil
	case SettingOutputs:
		return [][2]string{{"cleanup.log_ttl_days", value}}, nil
	case SettingCopies:
		return [][2]string{{"cleanup.work_ttl_days", value}}, nil
	case SettingEvery:
		return [][2]string{{"cleanup.every_days", value}}, nil
	}
	return nil, fmt.Errorf("there is no setting %q", setting)
}

// Try says what the configuration in use looks like with those common settings, without storing
// anything.
func (g Global) Try(settings map[string]string) (Global, error) {
	n, _, err := g.tryIt(settings)
	return n, err
}

func (g Global) tryIt(settings map[string]string) (n Global, cs [][2]string, err error) {
	now := g.Shared()
	for k, v := range settings {
		if now[k] == v {
			continue
		}
		c, err := g.keys(k, v)
		if err != nil {
			return g, nil, err
		}
		cs = append(cs, c...)
	}
	if len(cs) == 0 {
		return g, nil, nil
	}
	text := ""
	for _, c := range cs {
		secs, k, _ := strings.Cut(c[0], ".")
		text = setIn(text, secs, k, literal(c[1]))
	}
	if n, err = interpret(text, g); err != nil {
		return g, nil, err
	}
	n.Profiles, n.Projects = g.Profiles, g.Projects
	return n, cs, nil
}

// Apply sets the common settings that change and writes them in config.toml. A file with errors,
// or written in a way trun cannot change, stays as it is: the settings hold all the same, and
// whatever the file still says does not count as a change (Seen).
func (g Global) Apply(settings map[string]string) (Global, error) {
	n, cs, err := g.tryIt(settings)
	if err != nil || len(cs) == 0 {
		return n, err
	}
	if err = SetSeveral(cs); err == nil {
		return n, nil
	}
	if b, e := os.ReadFile(Path(file)); e == nil {
		if _, e = interpret(string(b), g); e == nil {
			err = fmt.Errorf("%s could not be changed: do it yourself in the file", cs[0][0])
		}
	}
	return n, err
}

// Seen are the common settings config.toml had the last time trun read it or wrote it. Only what
// no longer says the same is somebody's change: otherwise, a file that could not be written
// would give the old settings back to everyone (0004, R-24).
func Seen() map[string]string {
	var r map[string]string
	if b, err := os.ReadFile(Path(seen)); err == nil {
		_ = json.Unmarshal(b, &r)
	}
	return r
}

func SaveSeen(settings map[string]string) error {
	b, _ := json.Marshal(settings)
	return WriteAtomic(Path(seen), b, 0o600)
}
