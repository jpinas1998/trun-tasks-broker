// Package real gives the tests a pytest with workers, the real one.
package real

import (
	"cmp"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// The ones it is tried with; TRUN_PYTEST_VERSION asks for another pytest.
const (
	version = "9.0.2"
	others  = "pytest-xdist==3.8.0 pytest-socket==0.7.0"
)

// Python is an interpreter with pytest, xdist and pytest-socket: the one TRUN_PYTEST says, or one that is
// installed once, from the internet, in the cache of the person. Without either the test is skipped, but
// not in a CI, where nobody would see it.
func Python(t testing.TB) string {
	t.Helper()
	if p := os.Getenv("TRUN_PYTEST"); p != "" {
		return p
	}
	missing := t.Skipf
	if os.Getenv("CI") != "" {
		missing = t.Fatalf
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		missing("there is no folder to install pytest in: %v", err)
	}
	v := cmp.Or(os.Getenv("TRUN_PYTEST_VERSION"), version)
	dir := filepath.Join(cache, "trun-tests", "pytest-"+v)
	python, ready := filepath.Join(dir, "bin", "python"), filepath.Join(dir, "ready")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		missing("%v", err)
	}
	lock, err := os.OpenFile(dir+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		missing("%v", err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil { // several packages of tests run at once
		missing("%v", err)
	}
	if _, err := os.Stat(ready); err == nil {
		return python
	}
	for _, c := range [][]string{
		{"python3", "-m", "venv", "--clear", dir},
		append([]string{python, "-m", "pip", "install", "-q", "--disable-pip-version-check", "pytest==" + v}, strings.Fields(others)...),
	} {
		if out, err := exec.Command(c[0], c[1:]...).CombinedOutput(); err != nil {
			missing("pytest could not be installed: %v\n%s", err, out)
		}
	}
	if err := os.WriteFile(ready, nil, 0o600); err != nil {
		missing("%v", err)
	}
	return python
}
