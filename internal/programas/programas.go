// Package programs keeps in ~/.trun/bin the trun of each system, to install it on other machines
// and bring them up to date (0002, R-2 and R-13).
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

// Platforms trun works on, named as Go does.
var Platforms = []string{"darwin-arm64", "linux-amd64", "linux-arm64"}

// Maximum is the size from which something cannot be trun.
const Maximum = 200 << 20

func Is() string { return runtime.GOOS + "-" + runtime.GOARCH }

// File is the name of a system's program.
func File(platform string) string { return "trun-" + platform }

func path(platform string) string { return config.Path("bin", File(platform)) }
func versionsPath() string        { return config.Path("bin", "versiones.json") }

func Sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// versions says which version each one is: after updating only this one, the others are old and
// must not be taken as good.
func versions() map[string]string {
	m := map[string]string{}
	if b, err := os.ReadFile(versionsPath()); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// Load gives the program of a system, if it is there and is the same version as this one.
func Load(platform string) ([]byte, error) {
	if !slices.Contains(Platforms, platform) {
		return nil, fmt.Errorf("trun does not work on %s yet", platform)
	}
	if versions()[platform] != version.Full() {
		return nil, fmt.Errorf("this machine does not have the program for %s of its version: compile it with `make install`", platform)
	}
	return os.ReadFile(path(platform))
}

// Save stores the programs of a version.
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

// SaveOwn stores the program that is running.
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

// OfFolder reads the ones already compiled in a folder. The one for this system has to be there.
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
		return nil, fmt.Errorf("%[2]s is not in %[1]s", dir, File(Is()))
	}
	return r, nil
}
