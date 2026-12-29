// make takes the history of the simulation out of a trun.db, leaving behind everything that says
// whose it is (0005, R-15):
//
//	go run ./internal/simulate/make copy/trun.db 6,12 > internal/simulate/history.json
//
// The file is copied before it is opened. The numbers are the cores of each machine, starting
// with the one that goes first in the order.
package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"trun/internal/history"
	"trun/internal/simulate"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: make trun.db cores,cores")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(db, cores string) error {
	home, err := os.MkdirTemp("", "simulate")
	if err != nil {
		return err
	}
	defer os.RemoveAll(home)
	b, err := os.ReadFile(db)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(home, "trun.db"), b, 0o600); err != nil {
		return err
	}
	os.Setenv("TRUN_HOME", home)
	d, err := history.Open()
	if err != nil {
		return err
	}
	defer d.Shut()
	ts, err := d.Finished(history.Filter{})
	if err != nil {
		return err
	}
	own, err := d.Recent(1 << 20)
	if err != nil {
		return err
	}
	for _, t := range own {
		if t.StartedAt.IsZero() {
			ts = append(ts, t)
		}
	}
	h := simulate.History{}
	for _, c := range strings.Split(cores, ",") {
		n, err := strconv.Atoi(c)
		if err != nil {
			return err
		}
		h.Cores = append(h.Cores, n)
	}
	if h.Jobs, err = anonymous(ts, len(h.Cores)); err != nil {
		return err
	}
	return write(os.Stdout, h)
}

// numbers gives each name its number, in order of appearance.
type numbers map[string]int

func (n numbers) of(s string) int {
	if _, ok := n[s]; !ok {
		n[s] = len(n)
	}
	return n[s]
}

// spent is how long a job took on each machine, without what it waited.
func spent(t *history.Job, self string) map[string]int64 {
	r := map[string]int64{}
	for _, s := range t.Journey {
		if s.Key != "" && s.Phase != "wait" {
			r[s.Key] += s.MS
		}
	}
	if !t.StartedAt.IsZero() {
		r[cmp.Or(t.Key, t.From, self)] = t.End.Sub(t.StartedAt).Milliseconds()
	}
	return r
}

func anonymous(ts []history.Job, machines int) ([]simulate.Job, error) {
	slices.SortStableFunc(ts, func(a, b history.Job) int {
		return cmp.Or(a.QueuedAt.Compare(b.QueuedAt), cmp.Compare(a.From, b.From), a.ID-b.ID)
	})
	self := ""
	for _, t := range ts {
		if t.From == "" && t.Key != "" && t.Network == "" {
			self = t.Key
		}
	}
	// The first machine is the one that is sent the most: the first of the order.
	sent := map[string]int{}
	for _, t := range ts {
		for k := range spent(&t, self) {
			if sent[k]++; k != cmp.Or(t.From, self) {
				sent[k] += len(ts)
			}
		}
	}
	keys := make([]string, 0, len(sent))
	for k := range sent {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b string) int { return cmp.Or(sent[b]-sent[a], cmp.Compare(a, b)) })
	if len(keys) != machines {
		return nil, fmt.Errorf("there are jobs of %d machines", len(keys))
	}
	command := func(t *history.Job) string { return t.Project + "\x00" + t.Fingerprint }
	// How much longer each machine takes than the one before, with what ran on both.
	ratio := make([][]float64, machines)
	left := map[string]bool{}
	for i := range ts {
		by := spent(&ts[i], self)
		for k := range by {
			left[command(&ts[i])] = left[command(&ts[i])] || k != cmp.Or(ts[i].From, self)
		}
		for m, k := range keys {
			if a, b := by[keys[0]], by[k]; a > 1000 && b > 1000 {
				ratio[m] = append(ratio[m], float64(b)/float64(a))
			}
		}
	}
	speed := make([]float64, machines)
	for m := range speed {
		if speed[m] = 1; len(ratio[m]) > 0 {
			slices.Sort(ratio[m])
			speed[m] = ratio[m][len(ratio[m])/2]
		}
	}
	projects, folders, commands := numbers{}, numbers{}, numbers{}
	var r []simulate.Job
	var first time.Time
	for i := range ts {
		t := &ts[i]
		if i == 0 {
			first = t.QueuedAt
		}
		from := cmp.Or(t.From, self)
		folder := from + "\x00" + t.Cwd
		if t.Cwd == "" { // of another machine: it only tells the project and the worktree
			folder = from + "\x00" + cmp.Or(t.Project, t.Repo) + "\x00" + t.Worktree
		}
		j := simulate.Job{AtMS: t.QueuedAt.Sub(first).Milliseconds(), From: slices.Index(keys, from), Project: projects.of(cmp.Or(t.Project, from+t.Cwd)), Folder: folders.of(folder),
			Command: commands.of(command(t)), Runner: kind(t.Runner), Cores: max(1, t.CoresRequested)}
		if j.From < 0 {
			return nil, fmt.Errorf("job %d was launched by a machine that ran nothing", t.ID)
		}
		j.Shares, j.Writes = uses(j.Runner)
		by := spent(t, self)
		if len(by) == 0 {
			j.LeftMS = max(1, t.End.Sub(t.QueuedAt).Milliseconds())
			r = append(r, j)
			continue
		}
		j.Leaves = left[command(t)] && t.LocalFallback == "" || len(by) > 1 || by[from] == 0
		known := slices.IndexFunc(keys, func(k string) bool { return by[k] > 0 })
		for m, k := range keys {
			ms := by[k]
			if j.Estimated = append(j.Estimated, ms == 0); ms == 0 && known >= 0 {
				ms = int64(float64(by[keys[known]]) / speed[known] * speed[m])
			}
			j.MS = append(j.MS, max(1, ms))
		}
		r = append(r, j)
	}
	return r, nil
}

func kind(runner string) string {
	switch runner {
	case "sh", "bash", "zsh":
		return "script"
	case "python3":
		return "python"
	}
	if slices.Contains(simulate.Runners, runner) {
		return runner
	}
	return "other" // its name could say whose it is
}

// uses is the table of 0006, R-2 and R-4, by runner.
func uses(runner string) (shares, writes bool) {
	switch runner {
	case "flutter":
		return false, true
	case "vitest", "jest", "pytest", "dart", "tsc", "vue-tsc", "eslint":
		return false, false
	case "django", "playwright":
		return true, false
	}
	return true, true
}

// write leaves one job per line, so that a change can be read.
func write(w io.Writer, h simulate.History) error {
	c, err := json.Marshal(h.Cores)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "{\"cores\": %s, \"jobs\": [\n", c)
	for i, j := range h.Jobs {
		b, err := json.Marshal(j)
		if err != nil {
			return err
		}
		end := ",\n"
		if i == len(h.Jobs)-1 {
			end = "\n"
		}
		fmt.Fprintf(w, "%s%s", b, end)
	}
	_, err = fmt.Fprintln(w, "]}")
	return err
}
