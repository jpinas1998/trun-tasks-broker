package config

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
)

// Ajustes que valen para todos los equipos (0004, R-15). Viajan por el grupo con
// estos nombres; cada equipo los escribe en su config.toml, traducidos a su sistema.
const (
	SettingCPU     = "cpu" // los dos límites juntos: [parar, seguir]
	SettingAtOnce  = "a_la_vez"
	SettingPause   = "pausa_s"
	SettingCede    = "ceder" // auto, discreto o potencia
	SettingOutputs = "dias_salidas"
	SettingCopies  = "dias_copias"
)

const (
	CedeAuto     = "auto"
	CedeDiscreet = "discreto"
	CedePower    = "potencia"
)

func (g *Global) politica() (*string, string) {
	if runtime.GOOS == "darwin" {
		return &g.SO.MacPolicy, "so.mac_politica"
	}
	return &g.SO.LinuxPolicy, "so.linux_politica"
}

var politicas = map[string]string{CedeAuto: "auto", CedeDiscreet: "background", CedePower: "none"}

func number(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// Compartidos saca de la configuración los ajustes comunes.
func (g Global) Shared() map[string]string {
	p, _ := g.politica()
	ceder := CedeAuto // «nice» y «systemd» son variantes de este sistema: no se reparten
	for c, v := range politicas {
		if v == *p {
			ceder = c
		}
	}
	vez, _ := json.Marshal(g.Admission.Concurrency)
	return map[string]string{
		SettingCPU:     fmt.Sprintf("[%s,%s]", number(g.Admission.CPUHigh), number(g.Admission.CPULow)),
		SettingAtOnce:  string(vez),
		SettingPause:   number(g.Admission.AdmitSpacingS),
		SettingCede:    ceder,
		SettingOutputs: strconv.Itoa(g.Cleanup.LogTTLDays),
		SettingCopies:  strconv.Itoa(g.Cleanup.WorkTTLDays),
	}
}

// claves traduce un ajuste común a las líneas de config.toml de este equipo.
func (g Global) claves(ajuste, valor string) ([][2]string, error) {
	switch ajuste {
	case SettingCPU:
		var p []float64
		if json.Unmarshal([]byte(valor), &p) != nil || len(p) != 2 {
			return nil, fmt.Errorf("los límites de CPU son dos números")
		}
		return [][2]string{{"admision.cpu_high", number(p[0])}, {"admision.cpu_low", number(p[1])}}, nil
	case SettingAtOnce:
		return [][2]string{{"admision.concurrencia", valor}}, nil
	case SettingPause:
		return [][2]string{{"admision.admit_spacing_s", valor}}, nil
	case SettingCede:
		v, ok := politicas[valor]
		if !ok {
			return nil, fmt.Errorf("%q no es auto, discreto ni potencia", valor)
		}
		_, k := g.politica()
		return [][2]string{{k, `"` + v + `"`}}, nil
	case SettingOutputs:
		return [][2]string{{"limpieza.log_ttl_days", valor}}, nil
	case SettingCopies:
		return [][2]string{{"limpieza.work_ttl_days", valor}}, nil
	}
	return nil, fmt.Errorf("no existe el ajuste %q", ajuste)
}

// Probar dice cómo queda la configuración en uso con esos ajustes comunes, sin guardar nada.
func (g Global) Try(ajustes map[string]string) (Global, error) {
	n, _, err := g.probar(ajustes)
	return n, err
}

func (g Global) probar(ajustes map[string]string) (n Global, cs [][2]string, err error) {
	now := g.Shared()
	for k, v := range ajustes {
		if now[k] == v {
			continue
		}
		c, err := g.claves(k, v)
		if err != nil {
			return g, nil, err
		}
		cs = append(cs, c...)
	}
	if len(cs) == 0 {
		return g, nil, nil
	}
	texto := ""
	for _, c := range cs {
		sec, k, _ := strings.Cut(c[0], ".")
		texto = fijarEn(texto, sec, k, literal(c[1]))
	}
	if n, err = interpretar(texto, g); err != nil {
		return g, nil, err
	}
	n.Profiles = g.Profiles
	return n, cs, nil
}

// Aplicar pone los ajustes comunes que cambian y los escribe en config.toml. Uno con
// errores, o escrito de una forma que trun no sabe cambiar, se deja como está: los ajustes
// valen igual, y lo que siga diciendo el fichero no cuenta como un cambio (Leida).
func (g Global) Apply(ajustes map[string]string) (Global, error) {
	n, cs, err := g.probar(ajustes)
	if err != nil || len(cs) == 0 {
		return n, err
	}
	if err = SetSeveral(cs); err == nil {
		return n, nil
	}
	if b, e := os.ReadFile(Path(fichero)); e == nil {
		if _, e = interpretar(string(b), g); e == nil {
			err = fmt.Errorf("no se ha podido cambiar %s: hazlo tú en el fichero", cs[0][0])
		}
	}
	return n, err
}

// Leida son los ajustes comunes que decía config.toml la última vez que trun lo leyó o lo
// escribió. Solo lo que ya no diga lo mismo es un cambio de alguien: si no, un fichero que
// no se pudo escribir devolvería a todos los ajustes viejos (0004, R-24).
func Seen() map[string]string {
	var r map[string]string
	if b, err := os.ReadFile(Path(leida)); err == nil {
		_ = json.Unmarshal(b, &r)
	}
	return r
}

func SaveSeen(ajustes map[string]string) error {
	b, _ := json.Marshal(ajustes)
	return WriteAtomic(Path(leida), b, 0o600)
}
