// Package programas guarda en ~/.trun/bin el trun de cada sistema, para instalarlo en
// otros equipos y ponerlos al día (0002, R-2 y R-13).
package programas

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"trun/internal/config"
	"trun/internal/version"
)

// Plataformas en las que trun funciona, como las nombra Go.
var Plataformas = []string{"darwin-arm64", "linux-amd64", "linux-arm64"}

// Maximo es el tamaño a partir del que algo no puede ser trun.
const Maximo = 200 << 20

func Esta() string { return runtime.GOOS + "-" + runtime.GOARCH }

// Fichero es el nombre del programa de un sistema.
func Fichero(plataforma string) string { return "trun-" + plataforma }

func ruta(plataforma string) string { return config.Ruta("bin", Fichero(plataforma)) }
func rutaVersiones() string         { return config.Ruta("bin", "versiones.json") }

func Suma(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// versiones dice de qué versión es cada uno: tras actualizar solo este, los demás se
// quedan viejos y no hay que darlos por buenos.
func versiones() map[string]string {
	m := map[string]string{}
	if b, err := os.ReadFile(rutaVersiones()); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// Leer da el programa de un sistema, si está y es de la misma versión que este.
func Leer(plataforma string) ([]byte, error) {
	if !slices.Contains(Plataformas, plataforma) {
		return nil, fmt.Errorf("trun todavía no funciona en %s", plataforma)
	}
	if versiones()[plataforma] != version.Completa() {
		return nil, fmt.Errorf("este equipo no tiene el programa para %s de su versión: compílalo con `make instalar`", plataforma)
	}
	return os.ReadFile(ruta(plataforma))
}

// Guardar deja los programas de una versión.
func Guardar(ps map[string][]byte, v string) error {
	if err := os.MkdirAll(config.Ruta("bin"), 0o700); err != nil {
		return err
	}
	vs := versiones()
	for p, b := range ps {
		if err := config.EscribirAtomico(ruta(p), b, 0o700); err != nil {
			return err
		}
		vs[p] = v
	}
	b, _ := json.MarshalIndent(vs, "", " ")
	return config.EscribirAtomico(rutaVersiones(), b, 0o600)
}

// GuardarPropio guarda el programa que está en marcha.
func GuardarPropio() error {
	if versiones()[Esta()] == version.Completa() {
		if _, err := os.Stat(ruta(Esta())); err == nil {
			return nil
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	b, err := os.ReadFile(exe)
	if err != nil {
		return err
	}
	return Guardar(map[string][]byte{Esta(): b}, version.Completa())
}

// DeCarpeta lee los que haya compilados en una carpeta. El de este sistema tiene que
// estar.
func DeCarpeta(dir string) (map[string][]byte, error) {
	r := map[string][]byte{}
	for _, p := range Plataformas {
		b, err := os.ReadFile(filepath.Join(dir, Fichero(p)))
		if err == nil {
			r[p] = b
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	if r[Esta()] == nil {
		return nil, fmt.Errorf("en %s no está %s", dir, Fichero(Esta()))
	}
	return r, nil
}
