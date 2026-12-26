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
	AjusteCPU     = "cpu" // los dos límites juntos: [parar, seguir]
	AjusteALaVez  = "a_la_vez"
	AjustePausa   = "pausa_s"
	AjusteCeder   = "ceder" // auto, discreto o potencia
	AjusteSalidas = "dias_salidas"
	AjusteCopias  = "dias_copias"
)

const (
	CederAuto     = "auto"
	CederDiscreto = "discreto"
	CederPotencia = "potencia"
)

func (g *Global) politica() (*string, string) {
	if runtime.GOOS == "darwin" {
		return &g.SO.MacPolitica, "so.mac_politica"
	}
	return &g.SO.LinuxPolitica, "so.linux_politica"
}

var politicas = map[string]string{CederAuto: "auto", CederDiscreto: "background", CederPotencia: "none"}

func numero(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// Compartidos saca de la configuración los ajustes comunes.
func (g Global) Compartidos() map[string]string {
	p, _ := g.politica()
	ceder := CederAuto // «nice» y «systemd» son variantes de este sistema: no se reparten
	for c, v := range politicas {
		if v == *p {
			ceder = c
		}
	}
	vez, _ := json.Marshal(g.Admision.Concurrencia)
	return map[string]string{
		AjusteCPU:     fmt.Sprintf("[%s,%s]", numero(g.Admision.CPUHigh), numero(g.Admision.CPULow)),
		AjusteALaVez:  string(vez),
		AjustePausa:   numero(g.Admision.AdmitSpacingS),
		AjusteCeder:   ceder,
		AjusteSalidas: strconv.Itoa(g.Limpieza.LogTTLDays),
		AjusteCopias:  strconv.Itoa(g.Limpieza.WorkTTLDays),
	}
}

// claves traduce un ajuste común a las líneas de config.toml de este equipo.
func (g Global) claves(ajuste, valor string) ([][2]string, error) {
	switch ajuste {
	case AjusteCPU:
		var p []float64
		if json.Unmarshal([]byte(valor), &p) != nil || len(p) != 2 {
			return nil, fmt.Errorf("los límites de CPU son dos números")
		}
		return [][2]string{{"admision.cpu_high", numero(p[0])}, {"admision.cpu_low", numero(p[1])}}, nil
	case AjusteALaVez:
		return [][2]string{{"admision.concurrencia", valor}}, nil
	case AjustePausa:
		return [][2]string{{"admision.admit_spacing_s", valor}}, nil
	case AjusteCeder:
		v, ok := politicas[valor]
		if !ok {
			return nil, fmt.Errorf("%q no es auto, discreto ni potencia", valor)
		}
		_, k := g.politica()
		return [][2]string{{k, `"` + v + `"`}}, nil
	case AjusteSalidas:
		return [][2]string{{"limpieza.log_ttl_days", valor}}, nil
	case AjusteCopias:
		return [][2]string{{"limpieza.work_ttl_days", valor}}, nil
	}
	return nil, fmt.Errorf("no existe el ajuste %q", ajuste)
}

// Probar dice cómo queda la configuración en uso con esos ajustes comunes, sin guardar nada.
func (g Global) Probar(ajustes map[string]string) (Global, error) {
	n, _, err := g.probar(ajustes)
	return n, err
}

func (g Global) probar(ajustes map[string]string) (n Global, cs [][2]string, err error) {
	ahora := g.Compartidos()
	for k, v := range ajustes {
		if ahora[k] == v {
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
	n.Perfiles = g.Perfiles
	return n, cs, nil
}

// Aplicar pone los ajustes comunes que cambian y los escribe en config.toml. Uno con
// errores, o escrito de una forma que trun no sabe cambiar, se deja como está: los ajustes
// valen igual, y lo que siga diciendo el fichero no cuenta como un cambio (Leida).
func (g Global) Aplicar(ajustes map[string]string) (Global, error) {
	n, cs, err := g.probar(ajustes)
	if err != nil || len(cs) == 0 {
		return n, err
	}
	if err = FijarVarios(cs); err == nil {
		return n, nil
	}
	if b, e := os.ReadFile(Ruta(fichero)); e == nil {
		if _, e = interpretar(string(b), g); e == nil {
			err = fmt.Errorf("no se ha podido cambiar %s: hazlo tú en el fichero", cs[0][0])
		}
	}
	return n, err
}

// Leida son los ajustes comunes que decía config.toml la última vez que trun lo leyó o lo
// escribió. Solo lo que ya no diga lo mismo es un cambio de alguien: si no, un fichero que
// no se pudo escribir devolvería a todos los ajustes viejos (0004, R-24).
func Leida() map[string]string {
	var r map[string]string
	if b, err := os.ReadFile(Ruta(leida)); err == nil {
		_ = json.Unmarshal(b, &r)
	}
	return r
}

func GuardarLeida(ajustes map[string]string) error {
	b, _ := json.Marshal(ajustes)
	return EscribirAtomico(Ruta(leida), b, 0o600)
}
