// Package system gathers what depends on the machine: CPU measurement, limits of the operating
// system (RF-24, RF-25) and capabilities.
package system

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"

	"trun/core/config"
)

// Name of this machine, short and in lower case.
func Name() string {
	h, _ := os.Hostname()
	h, _, _ = strings.Cut(strings.ToLower(h), ".")
	if h == "" {
		return "local"
	}
	return h
}

// CPU measures total use as the average of the last window.
type CPU struct {
	samples []sample
	Window  time.Duration
}

type sample struct {
	t               time.Time
	total, freePort float64
}

// Measure returns the total CPU % of the window; -1 if there is no data yet.
func (c *CPU) Measure() float64 {
	// Core by core: the total counter of macOS sometimes repeats for a whole second (measured),
	// and it would look as if there were no load.
	ts, err := cpu.Times(true)
	if err != nil || len(ts) == 0 {
		return -1
	}
	total, freePort := 0.0, 0.0
	for _, x := range ts {
		total += x.User + x.System + x.Idle + x.Nice + x.Iowait + x.Irq + x.Softirq + x.Steal
		freePort += x.Idle + x.Iowait
	}
	c.samples = append(c.samples, sample{time.Now(), total, freePort})
	for len(c.samples) > 2 && time.Since(c.samples[1].t) >= c.Window {
		c.samples = c.samples[1:]
	}
	a, b := c.samples[0], c.samples[len(c.samples)-1]
	if b.total <= a.total {
		return -1
	}
	return max(0, min(100, 100*(1-(b.freePort-a.freePort)/(b.total-a.total))))
}

// Limit describes how a job is launched: the text the user sees and the prefix that applies it.
type Limit struct {
	TextLine string   `json:"text"`
	Prefix   []string `json:"prefix,omitempty"`
	ECores   bool     `json:"-"` // trund keeps it on the efficiency cores while the CPU is high
}

// WhileBusy is what the text of such a limit says until the job leaves them.
const WhileBusy = "E-cores while busy"

// Busy says whether, by itself, a job goes to the efficiency cores with that CPU (RF-24).
func Busy(rules config.OS, cpuNow float64) bool {
	return runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" && rules.MacPolicy == "auto" && cpuNow > rules.MacBackgroundAbove
}

func Limiting(rules config.OS, cpuNow float64, cores, id int) Limit {
	low := Limit{TextLine: fmt.Sprintf("nice %d", rules.Nice), Prefix: []string{"nice", "-n", fmt.Sprint(rules.Nice)}}
	if runtime.GOOS == "darwin" {
		switch rules.MacPolicy {
		case "none":
			return Limit{TextLine: "no limit"}
		case "nice":
			return low
		case "background":
			return Limit{TextLine: "taskpolicy -b", Prefix: []string{"/usr/sbin/taskpolicy", "-b"}} // for good
		}
		if Busy(rules, cpuNow) {
			low.TextLine, low.ECores = low.TextLine+", "+WhileBusy, true
		}
		return low
	}
	switch rules.LinuxPolicy {
	case "none":
		return Limit{TextLine: "no limit"}
	case "nice":
		return low
	}
	if !HasSystemd() {
		return low
	}
	q := fmt.Sprintf("CPUQuota=%d%%", cores*100)
	// Whoever runs it may not have this variable: a session over Tailscale SSH does not bring
	// it.
	p := []string{"env", "XDG_RUNTIME_DIR=" + sessionDir(), "systemd-run", "--user", "--scope", "--quiet", "--collect", fmt.Sprintf("--unit=trun-%d-%d", os.Getpid(), id)}
	if expands() {
		p = append(p, "--expand-environment=no")
	}
	return Limit{TextLine: q, Prefix: append(p, "-p", q, "-p", "CPUWeight=20", "--")}
}

// expands: recent versions of systemd replace the $ of the command on their own, and trun cannot
// change what is run. Old ones do not, nor do they know the option.
var expands = sync.OnceValue(func() bool {
	b, _ := exec.Command("systemd-run", "--help").Output()
	return strings.Contains(string(b), "--expand-environment")
})

// HasSystemd checks that there is a user systemd to ask for a cgroup.
func HasSystemd() bool {
	if _, err := exec.LookPath("systemd-run"); err != nil {
		return false
	}
	_, err := os.Stat(sessionDir() + "/systemd/private")
	return err == nil
}

func sessionDir() string {
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return d
	}
	return fmt.Sprintf("/run/user/%d", os.Getuid())
}

// Tools that are announced, with the name used in `requires`.
var tools = []struct{ program, name string }{{"python3", "python"}, {"uv", "uv"}, {"poetry", "poetry"}, {"pipenv", "pipenv"},
	{"node", "node"}, {"npm", "npm"}, {"pnpm", "pnpm"}, {"yarn", "yarn"}, {"bun", "bun"}, {"deno", "deno"}, {"fvm", "fvm"}, {"flutter", "flutter"}, {"dart", "dart"},
	{"go", "go"}, {"cargo", "cargo"}, {"docker", "docker"}, {"xcrun", "ios"}, {"make", "make"}, {"java", "java"}, {"gradle", "gradle"}, {"mvn", "mvn"},
	{"php", "php"}, {"composer", "composer"}, {"ruby", "ruby"}, {"bundle", "bundle"}, {"dotnet", "dotnet"}, {"ffmpeg", "ffmpeg"}, {"git", "git"}}

// Announces says whether machines tell each other that they have that tool: when it gets
// installed, the others find out.
func Announces(name string) bool {
	return slices.ContainsFunc(tools, func(h struct{ program, name string }) bool { return h.name == name })
}

// The ones that say their version right away, and how to ask them.
var withVersion = map[string]string{"python": "--version", "node": "--version", "go": "version", "uv": "--version"}

var reVersion = regexp.MustCompile(`\d+(?:\.\d+)+`)

// Capabilities this machine announces with a given environment: the system and the tools, followed by
// their version if known ("python 3.12.4").
func Capabilities(env []string) []string { return capabilities(env, true) }

// PresentOnes is the same without asking for the versions: it is immediate.
func PresentOnes(env []string) []string { return capabilities(env, false) }

func capabilities(env []string, versions bool) []string {
	path := valueOf(env, "PATH")
	so := runtime.GOOS
	if so == "darwin" {
		so = "macos"
	}
	r := []string{so, runtime.GOARCH}
	for _, h := range tools {
		f := ""
		for _, d := range filepath.SplitList(path) {
			if st, err := os.Stat(filepath.Join(d, h.program)); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
				f = filepath.Join(d, h.program)
				break
			}
		}
		if f == "" {
			continue
		}
		n := h.name
		// On a Mac without Apple's tools, these programs are a prompt to install them.
		if o := withVersion[n]; versions && o != "" && !(runtime.GOOS == "darwin" && strings.HasPrefix(f, "/usr/bin/")) {
			if v := ask(f, o, path, 2*time.Second); v != "" {
				n += " " + v
			}
		}
		r = append(r, n)
	}
	for _, v := range slices.Sorted(maps.Keys(pythons(path))) { // each one on its own: a project may need a specific one
		r = append(r, "python"+v)
	}
	for _, v := range Flutters(env) {
		r = append(r, "flutter"+v)
	}
	return r
}

func valueOf(env []string, name string) (v string) {
	for _, x := range env {
		if n, s, _ := strings.Cut(x, "="); n == name {
			v = s
		}
	}
	return v
}

// Flutters are the versions of Flutter that fvm has installed whole: without its Dart, fvm would
// download the rest with the first job (0008, R-3).
func Flutters(env []string) (r []string) {
	d := valueOf(env, "FVM_CACHE_PATH")
	if d == "" {
		h, err := os.UserHomeDir()
		if d = filepath.Join(h, "fvm"); err != nil {
			return nil
		}
	}
	es, _ := os.ReadDir(filepath.Join(d, "versions"))
	for _, x := range es {
		if st, err := os.Stat(filepath.Join(d, "versions", x.Name(), "bin/cache/dart-sdk")); err == nil && st.IsDir() && reFlutter.MatchString(x.Name()) {
			r = append(r, x.Name())
		}
	}
	return r
}

var reFlutter = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// pythons are the programs of a PATH that are a specific version of Python, by it: "3.12" → its
// path. The ones uv installed count: they are Python as any other.
func pythons(path string) map[string]string {
	r := map[string]string{}
	look := func(pattern string) {
		fs, _ := filepath.Glob(pattern)
		for _, f := range fs {
			v := strings.TrimPrefix(filepath.Base(f), "python")
			if st, err := os.Stat(f); r[v] == "" && reMinor.MatchString(v) && err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
				r[v] = f
			}
		}
	}
	for _, d := range filepath.SplitList(path) {
		if filepath.IsAbs(d) {
			look(filepath.Join(d, "python3.*"))
		}
	}
	if h, err := os.UserHomeDir(); err == nil {
		look(filepath.Join(h, ".local/share/uv/python/cpython-3.*/bin/python3.*"))
	}
	return r
}

var reMinor = regexp.MustCompile(`^3\.\d+$`)

// Python looks for a version of Python, without counting its last number; with none, whichever
// comes first. Empty if it is not there: no other is used (0007, R-5).
func Python(version, path string) string {
	first := ""
	for _, d := range filepath.SplitList(path) {
		f := filepath.Join(d, "python3")
		if st, err := os.Stat(f); err == nil && filepath.IsAbs(d) && !st.IsDir() && st.Mode()&0o111 != 0 {
			first = f
			break
		}
	}
	if version == "" {
		return first
	}
	if f := pythons(path)[version]; f != "" {
		return f
	}
	apple := runtime.GOOS == "darwin" && strings.HasPrefix(first, "/usr/bin/") // it may be a prompt to install it
	if first != "" && !apple && strings.HasPrefix(ask(first, "--version", path, 2*time.Second)+".", version+".") {
		return first
	}
	return ""
}

// VersionOf a Python: that of the program, and not that of its name.
func VersionOf(python string) string {
	return ask(python, "--version", os.Getenv("PATH"), 20*time.Second) // on a machine with a lot to do, too
}

// ask runs a program that says its version right away.
func ask(program, option, path string, patience time.Duration) string {
	ctx, end := context.WithTimeout(context.Background(), patience)
	defer end()
	c := exec.CommandContext(ctx, program, option)
	c.Env = append(os.Environ(), "PATH="+path)
	b, _ := c.Output()
	return string(reVersion.Find(b))
}

// FreeDisk of where a path is, in bytes; -1 if unknown.
func FreeDisk(path string) int64 {
	var s syscall.Statfs_t
	if syscall.Statfs(path, &s) != nil {
		return -1
	}
	return int64(s.Bavail) * int64(s.Bsize)
}

// Size is what a folder takes up on the disk, in bytes. A file with other names outside it does not
// count: deleting it here frees nothing.
func Size(dir string) int64 { n, _ := Written(dir, time.Time{}); return n }

// PerFile is what the disk needs to note down each file of a clone, although its content is that of
// another: with the 100,000 files of a node_modules it adds up. Measured with APFS.
const PerFile = 400

// Written is that, and how much of it is a clone's own: what has been written after it was made, and what
// noting down its files takes. It goes by when the system noted the change: uv and tar bring old dates
// with them.
func Written(name string, since time.Time) (all, own int64) {
	names := map[[2]uint64]uint64{} // how many of each file have been seen here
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
			all += i.Size()
			return nil
		}
		if links := uint64(s.Nlink); links > 1 && !d.IsDir() {
			k := [2]uint64{uint64(s.Dev), s.Ino}
			if names[k]++; names[k] < links {
				return nil
			}
		}
		n := int64(s.Blocks) * 512
		if all += n; !d.IsDir() {
			if own += PerFile; changedAt(s).After(since) {
				own += n
			}
		}
		return nil
	})
	return all, own
}

// ChangedSince says whether something in a folder has been written since then.
func ChangedSince(name string, since time.Time) (yes bool) {
	_ = filepath.WalkDir(name, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if i, err := d.Info(); err == nil {
			if s, ok := i.Sys().(*syscall.Stat_t); ok && changedAt(s).After(since) {
				yes = true
				return filepath.SkipAll
			}
		}
		return nil
	})
	return yes
}

// WhoListens says which program has a TCP port open. Empty if unknown: another user's cannot
// always be seen.
func WhoListens(port int) string {
	order, datum := []string{"lsof", "-nP", fmt.Sprintf("-iTCP:%d", port), "-sTCP:LISTEN", "-Fpc"}, reLsof
	if runtime.GOOS == "linux" {
		order, datum = []string{"ss", "-Hltnp", fmt.Sprintf("sport = :%d", port)}, reSs
	}
	b, _ := exec.Command(order[0], order[1:]...).Output()
	m := datum.FindStringSubmatch(string(b))
	if m == nil {
		return ""
	}
	name, pid := m[datum.SubexpIndex("name")], m[datum.SubexpIndex("pid")]
	return fmt.Sprintf("%s (PID %s)", name, pid)
}

var (
	reLsof = regexp.MustCompile(`(?m)^p(?P<pid>\d+)\nc(?P<name>.+)$`)
	reSs   = regexp.MustCompile(`\(\("(?P<name>[^"]+)",pid=(?P<pid>\d+)`)
)

// Again is the prefix of a limit for another command of the same job: two units cannot be called the same.
func Again(prefix []string, suffix string) []string {
	p := slices.Clone(prefix)
	for i, x := range p {
		if strings.HasPrefix(x, "--unit=") {
			p[i] = x + suffix
		}
	}
	return p
}
