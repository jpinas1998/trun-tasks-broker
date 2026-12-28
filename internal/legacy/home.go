package legacy

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Kept is the folder where Home leaves what it changes as it was.
const Kept = "before-english"

// Home gives the new names to what an earlier version left in ~/.trun. Only trund does it, once
// it is the only one running. It can be repeated: what already has its new name is not touched.
// It says what it could not change; the rest goes on.
func Home(dir string) error {
	var errs []error
	note := func(what string, err error) {
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", what, err))
		}
	}
	for _, f := range files {
		note(f[0], move(dir, f[0], f[1]))
	}
	note("config.toml", settings(dir))
	note("objetos", folder(filepath.Join(dir, "objetos"), filepath.Join(dir, "objects")))
	for _, pattern := range []string{"objects/*.json", "mirrors/*/*.json"} {
		cards, _ := filepath.Glob(filepath.Join(literal(dir), pattern))
		for _, c := range cards {
			note(c, inPlace(c))
		}
	}
	for _, pattern := range []string{"objects/*.git", "mirrors/*/*.git"} {
		stores, _ := filepath.Glob(filepath.Join(literal(dir), pattern))
		for _, s := range stores {
			for _, f := range inStores {
				a, b := filepath.Join(s, f[0]), filepath.Join(s, f[1])
				if _, err := os.Lstat(b); err == nil {
					continue
				}
				if err := os.Rename(a, b); err == nil && strings.HasSuffix(b, ".json") {
					note(b, inPlace(b))
				}
			}
		}
	}
	return errors.Join(errs...)
}

func literal(dir string) string {
	return strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`).Replace(dir)
}

// translated is what a file of trun's says with the new names.
func translated(name string, b []byte) []byte {
	switch filepath.Ext(name) {
	case ".json":
		return Modern(b)
	case ".toml":
		return []byte(TOML(string(b)))
	}
	return b
}

// move writes the new file and puts the old one aside.
func move(dir, old, newer string) error {
	b, err := os.ReadFile(filepath.Join(dir, old))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(dir, newer)); errors.Is(err, os.ErrNotExist) {
		if err := replace(filepath.Join(dir, newer), translated(newer, b)); err != nil {
			return err
		}
	}
	return aside(dir, old)
}

func aside(dir, name string) error {
	to := filepath.Join(dir, Kept, filepath.Base(name))
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	return os.Rename(filepath.Join(dir, name), to)
}

// settings rewrites config.toml, which belongs to a person: its comments stay.
func settings(dir string) error {
	f := filepath.Join(dir, "config.toml")
	b, err := os.ReadFile(f)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	newer := TOML(string(b))
	if newer == string(b) {
		return nil
	}
	if err := os.MkdirAll(filepath.Join(dir, Kept), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, Kept, "config.toml"), b, 0o600); err != nil {
		return err
	}
	return replace(f, []byte(newer))
}

func inPlace(f string) error {
	b, err := os.ReadFile(f)
	if err != nil {
		return err
	}
	if newer := Modern(b); string(newer) != string(untouched.translate(b)) {
		return replace(f, newer)
	}
	return nil
}

// untouched copies a document without translating anything: to compare it without its spaces.
var untouched = &dictionary{modern: true}

// folder renames a folder; if the new one is already there, it moves what it does not have.
func folder(old, newer string) error {
	es, err := os.ReadDir(old)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if _, err := os.Lstat(newer); errors.Is(err, os.ErrNotExist) {
		return os.Rename(old, newer)
	}
	for _, e := range es {
		if _, err := os.Lstat(filepath.Join(newer, e.Name())); errors.Is(err, os.ErrNotExist) {
			if err := os.Rename(filepath.Join(old, e.Name()), filepath.Join(newer, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

func replace(f string, b []byte) error {
	if r, err := filepath.EvalSymlinks(f); err == nil {
		f = r
	}
	if err := os.WriteFile(f+".new", b, 0o600); err != nil {
		return err
	}
	return os.Rename(f+".new", f)
}
