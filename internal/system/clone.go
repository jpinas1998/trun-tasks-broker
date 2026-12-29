package system

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

// TestClone, with "copy", puts an ordinary copy in the place of a clone: the tests, on a disk that
// cannot clone. With "no", the disk cannot.
const TestClone = "TRUN_TEST_CLONE"

// Clone copies a file or a folder without taking up disk until one of the two changes. The target
// must not be there. It is an error if this disk cannot do it.
func Clone(from, to string) error {
	switch os.Getenv(TestClone) {
	case "copy":
		if _, err := os.Lstat(to); err == nil {
			return os.ErrExist
		}
		return exec.Command("cp", "-Rp", from, to).Run()
	case "no":
		return errors.ErrUnsupported
	}
	return clone(from, to)
}

// Clones says whether what is in one folder can be cloned into another: they have to be on the same
// disk, and the disk has to know how.
func Clones(from, to string) bool {
	f, err := os.CreateTemp(from, ".clone")
	if err != nil {
		return false
	}
	f.Close()
	defer os.Remove(f.Name())
	other := filepath.Join(to, filepath.Base(f.Name())+".to")
	defer os.Remove(other)
	return Clone(f.Name(), other) == nil
}

// Written is what a folder or a file takes up, and how much of it has been written after a clone was
// made. It goes by when the system noted the change: uv and tar bring old dates with them.
func Written(name string, since time.Time) (all, own int64) {
	_ = filepath.WalkDir(name, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		i, err := d.Info()
		if err != nil {
			return nil
		}
		s, ok := i.Sys().(*syscall.Stat_t)
		if !ok {
			return nil
		}
		n := int64(s.Blocks) * 512
		if all += n; !d.IsDir() && changedAt(s).After(since) {
			own += n
		}
		return nil
	})
	return all, own
}
