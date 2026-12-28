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
	SettingAtOnce  = "a_la_vez"
	SettingPause   = "pausa_s"
	SettingCede    = "ceder" // auto, discreet or power
	SettingOutputs = "dias_salidas"
	SettingCopies  = "dias_copias"
)

const (
	CedeAuto     = "auto"
	CedeDiscreet = "discreto"
	CedePower    = "potencia"
)

func (g *Global) policy() (*string, string) {
	if runtime.GOOS == "darwin" {
		return &g.SO.MacPolicy, "so.mac_politica"
	}
	return &g.SO.LinuxPolicy, "so.linux_politica"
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
	}
}

// keys translates a common setting to the config.toml lines of this machine.
func (g Global) keys(setting, value string) ([][2]string, error) {
	switch setting {
	case SettingCPU:
		var p []float64
		if json.Unmarshal([]byte(value), &p) != nil || len(p) != 2 {
			return nil, fmt.Errorf("los límites de CPU son dos números")
		}
		return [][2]string{{"admision.cpu_high", number(p[0])}, {"admision.cpu_low", number(p[1])}}, nil
	case SettingAtOnce:
		return [][2]string{{"admision.concurrencia", value}}, nil
	case SettingPause:
		return [][2]string{{"admision.admit_spacing_s", value}}, nil
	case SettingCede:
		v, ok := policies[value]
		if !ok {
			return nil, fmt.Errorf("%q no es auto, discreto ni potencia", value)
		}
		_, k := g.policy()
		return [][2]string{{k, `"` + v + `"`}}, nil
	case SettingOutputs:
		return [][2]string{{"limpieza.log_ttl_days", value}}, nil
	case SettingCopies:
		return [][2]string{{"limpieza.work_ttl_days", value}}, nil
	}
	return nil, fmt.Errorf("no existe el ajuste %q", setting)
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
	n.Profiles = g.Profiles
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
			err = fmt.Errorf("no se ha podido cambiar %s: hazlo tú en el fichero", cs[0][0])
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
