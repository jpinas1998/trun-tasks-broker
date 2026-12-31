package simulate

import (
	"encoding/json"
	"flag"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"trun/core/plan"
)

var slow bool // with -race, how long it takes says nothing

var store = flag.Bool("store", false, "writes the result of today in stored.json")

// CA-14: with `go test ./core/simulate -store` the new result is taken as good, and the spec
// that causes it says so.
func TestTheWaitDoesNotGetWorse(t *testing.T) {
	h, was, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	is := Run(h)
	if d := time.Since(t0); d > 10*time.Second && !slow {
		t.Errorf("it takes %s", d)
	} else {
		t.Logf("%d jobs in %s: %+v", len(h.Jobs), d, is)
	}
	if *store {
		b, _ := json.Marshal(is)
		if err := os.WriteFile("stored.json", append(b, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if err := Compare(is, was); err != nil {
		t.Error(err)
	}
	if again := games()[byDefault]().Result; again != is {
		t.Errorf("the same history gives %+v and %+v", is, again)
	}
}

func TestCompare(t *testing.T) {
	was := Result{WaitS: 1000, P95S: 100}
	for _, c := range []struct {
		is   Result
		says string
	}{
		{was, ""}, {Result{1040, 100}, ""}, {Result{960, 96}, ""}, {Result{1000, 104}, ""},
		{Result{1060, 100}, "goes from 1000 to 1060"}, {Result{1000, 106}, "95th percentile of the wait goes"},
		{Result{940, 100}, "improves from 1000 to 940"}, {Result{1000, 94}, "improves"},
	} {
		err := Compare(c.is, was)
		if (err == nil) != (c.says == "") || err != nil && !strings.Contains(err.Error(), c.says) {
			t.Errorf("%+v: %v", c.is, err)
		}
	}
}

// CA-15: the history says nothing of whose it is. Load already refuses any other field.
func TestAnonymous(t *testing.T) {
	h, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Jobs) < 1000 || len(h.Cores) < 2 {
		t.Errorf("%d jobs on %d machines", len(h.Jobs), len(h.Cores))
	}
	last := int64(0)
	for i, j := range h.Jobs {
		if !slices.Contains(Runners, j.Runner) {
			t.Errorf("job %d says it is %q", i, j.Runner)
		}
		if j.AtMS < last || j.AtMS > (60*24*time.Hour).Milliseconds() || j.From >= len(h.Cores) {
			t.Errorf("job %d: %+v", i, j)
		}
		if last = j.AtMS; (len(j.MS) == len(h.Cores)) == (j.LeftMS > 0) || len(j.MS) != len(j.Estimated) {
			t.Errorf("job %d neither runs nor leaves: %+v", i, j)
		}
	}
	if err := strict([]byte(`{"cores":[1],"jobs":[{"runner":"go","repo":"x"}]}`), &h); err == nil {
		t.Error("it takes a field that is not in the list")
	}
}

// By hand: what each one waits with two machines, when those of a project use what is common.
func TestRun(t *testing.T) {
	job := func(at int64, project int, leaves bool, ms int64) Job {
		return Job{Uses: []string{plan.Common}, AtMS: at, Project: project, Folder: project, Runner: "go", Cores: 2, Leaves: leaves, MS: []int64{ms, ms}, Estimated: []bool{false, true}}
	}
	for _, c := range []struct {
		name string
		jobs []Job
		want float64
	}{
		{"alone", []Job{job(0, 0, false, 5000)}, 0},
		{"the same project", []Job{job(0, 0, false, 5000), job(1000, 0, false, 5000)}, 4},
		{"it goes to the other one", []Job{job(0, 0, false, 5000), job(2000, 0, true, 5000)}, 0},
		{"another project, with the pause", []Job{job(0, 0, false, 5000), job(1000, 1, false, 5000)}, 0.5},
		{"no cores", []Job{job(0, 0, false, 9000), job(2000, 1, false, 9000), job(4000, 2, false, 1000)}, 5},
		{"it leaves the queue", []Job{job(0, 0, false, 9000), {AtMS: 2000, Uses: []string{plan.Common}, Runner: "go", Cores: 2, LeftMS: 3000}}, 3},
		{"nothing in common", []Job{{Project: 1, Folder: 1, Runner: "vitest", Cores: 2, MS: []int64{9000, 9000}, Estimated: []bool{false, true}}, {AtMS: 2000, Project: 1, Folder: 2, Runner: "vitest", Cores: 2, MS: []int64{9000, 9000}, Estimated: []bool{false, true}}}, 0},
	} {
		if r := Run(History{Cores: []int{4, 4}, Jobs: c.jobs}); r.WaitS != c.want {
			t.Errorf("%s: %.1f s, and it should be %.1f", c.name, r.WaitS, c.want)
		}
	}
	// It failed there and is repeated here, where there is room 3 s later.
	h := History{Cores: []int{2, 4}, Jobs: []Job{
		{From: 1, Runner: "go", Cores: 2, Leaves: true, MS: []int64{5000, 1000}, Estimated: []bool{false, false}},
		{AtMS: 2000, From: 1, Project: 1, Runner: "go", Cores: 4, MS: []int64{9000, 6000}, Estimated: []bool{true, false}},
	}}
	if r := Run(h); r.WaitS != 3 {
		t.Errorf("repeated: %.1f s", r.WaitS)
	}
}
