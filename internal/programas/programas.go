// Package programas guarda en ~/.trun/bin el trun de cada sistema, para instalarlo en
// otros equipos y ponerlos al día (0002, R-2 y R-13).
package programs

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
var Platforms = []string{"darwin-arm64", "linux-amd64", "linux-arm64"}

// Maximo es el tamaño a partir del que algo no puede ser trun.
const Maximum = 200 << 20

func Is() string { return runtime.GOOS + "-" + runtime.GOARCH }

// Fichero es el nombre del programa de un sistema.
func File(platform string) string { return "trun-" + platform }

func path(platform string) string { return config.Path("bin", File(platform)) }
func versionsPath() string        { return config.Path("bin", "versiones.json") }

func Sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// versiones dice de qué versión es cada uno: tras actualizar solo este, los demás se
// quedan viejos y no hay que darlos por buenos.
func versions() map[string]string {
	m := map[string]string{}
	if b, err := os.ReadFile(versionsPath()); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// Leer da el programa de un sistema, si está y es de la misma versión que este.
func Load(platform string) ([]byte, error) {
	if !slices.Contains(Platforms, platform) {
		return nil, fmt.Errorf("trun todavía no funciona en %s", platform)
	}
	if versions()[platform] != version.Full() {
		return nil, fmt.Errorf("este equipo no tiene el programa para %s de su versión: compílalo con `make instalar`", platform)
	}
	return os.ReadFile(path(platform))
}

// Guardar deja los programas de una versión.
func Save(ps map[string][]byte, v string) error {
	if err := os.MkdirAll(config.Path("bin"), 0o700); err != nil {
		return err
	}
	vs := versions()
	for p, b := range ps {
		if err := config.WriteAtomic(path(p), b, 0o700); err != nil {
			return err
		}
		vs[p] = v
	}
	b, _ := json.MarshalIndent(vs, "", " ")
	return config.WriteAtomic(versionsPath(), b, 0o600)
}

// GuardarPropio guarda el programa que está en marcha.
func SaveOwn() error {
	if versions()[Is()] == version.Full() {
		if _, err := os.Stat(path(Is())); err == nil {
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
	return Save(map[string][]byte{Is(): b}, version.Full())
}

// DeCarpeta lee los que haya compilados en una carpeta. El de este sistema tiene que
// estar.
func OfFolder(dir string) (map[string][]byte, error) {
	r := map[string][]byte{}
	for _, p := range Platforms {
		b, err := os.ReadFile(filepath.Join(dir, File(p)))
		if err == nil {
			r[p] = b
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	if r[Is()] == nil {
		return nil, fmt.Errorf("en %s no está %s", dir, File(Is()))
	}
	return r, nil
}
