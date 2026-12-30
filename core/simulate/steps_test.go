package simulate

import (
	"math"
	"math/rand"
	"os"
	"slices"
	"strconv"
	"sync"
	"testing"
)

// The history of the day that was measured, on the machine that launched it.
func measured(h History) History {
	first := slices.IndexFunc(h.Jobs, func(x Job) bool { return x.Used > 0 })
	from := h.Jobs[first].From
	day := History{Cores: []int{h.Cores[from]}}
	for _, x := range h.Jobs[first:] {
		if x.From != from {
			continue
		}
		if x.AtMS, x.From, x.Leaves, x.Estimated = x.AtMS-h.Jobs[first].AtMS, 0, false, []bool{false}; len(x.MS) > 0 {
			x.MS = x.MS[from : from+1]
		}
		day.Jobs = append(day.Jobs, x)
	}
	return day
}

// schedules is how many times the day is played: TRUN_SIMULATE says it, for the figures of the specs.
// A single day says little: one that ends sooner may leave its cores to a job that takes them all for
// half an hour, or may not. So in each one the folders, which know nothing of each other, start up to
// half an hour sooner or later.
func schedules(t *testing.T) (day History, n int) {
	if slow {
		t.Skip("the race detector makes it take twenty times longer")
	}
	h, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if n, _ = strconv.Atoi(os.Getenv("TRUN_SIMULATE")); n == 0 {
		n = 12
	}
	return measured(h), n
}

// 0009, CA-8: reserving what is used, the jobs of the day wait less.
func TestUseOfTheDay(t *testing.T) {
	day, n := schedules(t)
	for _, mode := range []string{"resource", "worktree", "repo"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			was, is := play(day, n, stepped, rules{mode: mode}, rules{mode: mode, byUse: true})
			before, after, better := 0.0, 0.0, 0
			for i := range n {
				a, b := was[i][0]+was[i][1]-was[i][2], is[i][0]+is[i][1]-is[i][2]
				if before, after = before+a/float64(n), after+b/float64(n); b <= a {
					better++
				}
			}
			t.Logf("%d days: the wait goes from %.1f to %.1f h (%+.0f %%), and in %d it is not worse", n, before, after, 100*(after/before-1), better)
			if after > before {
				t.Error("it waits more")
			}
		})
	}
}

// 0011, CA-9: the long suites are over sooner, and the rest do not wait for it.
func TestStepsOfTheDay(t *testing.T) {
	day, n := schedules(t)
	for _, mode := range []string{"resource", "worktree"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			was, is := play(day, n, stepped, rules{mode: mode, byUse: true}, rules{mode: mode, byUse: true, climb: true})
			long, sureLong := change(was, is, 0)
			rest, sureRest := change(was, is, 1)
			t.Logf("%d days: the long suites wait and run %.2f h instead of %.2f h (%+.1f %% ± %.1f); the rest wait %.2f h instead of %.2f h (%+.1f %% ± %.1f)",
				n, mean(is, 0), mean(was, 0), 100*long, 100*sureLong, mean(is, 1), mean(was, 1), 100*rest, 100*sureRest)
			if n >= 100 { // with fewer days, only what cannot be chance
				sureLong, sureRest = 0, 0
			}
			if long-sureLong > -0.2 || rest-sureRest > 0.05 {
				t.Error("it is not worth it")
			}
		})
	}
}

// change is how much the mean of something goes up or down, and how far that may be from the one of every
// possible day, 19 times in 20.
func change(was, is [][3]float64, k int) (by, sure float64) {
	by = mean(is, k)/mean(was, k) - 1
	for i := range was {
		sure += math.Pow(is[i][k]-was[i][k]-by*mean(was, k), 2)
	}
	return by, 1.96 * math.Sqrt(sure) / float64(len(was)) / mean(was, k)
}

// stepped says whether a job is one of the suites that trun may give more cores to.
func stepped(x Job, lasts float64) bool { return x.Most > x.Cores && lasts > 60 }

// play plays the day that many times with some rules and with others, two at once.
func play(day History, n int, which func(Job, float64) bool, before, after rules) (was, is [][3]float64) {
	was, is = make([][3]float64, n), make([][3]float64, n)
	seeds := make(chan int)
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			for i := range seeds {
				was[i], is[i] = once(day, int64(i), which, before, after)
			}
		})
	}
	for i := range n {
		seeds <- i
	}
	close(seeds)
	wg.Wait()
	return was, is
}

// once plays one of the days with each rules. In hours: what some suites, of more than a minute, wait and
// run, what the rest wait, and what those suites run.
func once(day History, seed int64, which func(Job, float64) bool, was, is rules) (before, after [3]float64) {
	r, moved := rand.New(rand.NewSource(seed)), map[int]int64{}
	g := History{Cores: day.Cores, Jobs: slices.Clone(day.Jobs)}
	for i := range g.Jobs {
		x := &g.Jobs[i]
		if _, ok := moved[x.Folder]; !ok {
			moved[x.Folder] = r.Int63n(3_600_000) - 1_800_000
		}
		x.AtMS = max(0, x.AtMS+moved[x.Folder])
	}
	slices.SortStableFunc(g.Jobs, func(a, b Job) int { return int(a.AtMS - b.AtMS) })
	a, b := run(g, was), run(g, is)
	for i, x := range g.Jobs {
		long := which(x, a.lasts[i])
		for _, k := range []struct {
			to *[3]float64
			p  played
		}{{&before, a}, {&after, b}} {
			if long {
				k.to[0] += (k.p.waits[i] + k.p.lasts[i]) / 3600
				k.to[2] += k.p.lasts[i] / 3600
			} else {
				k.to[1] += k.p.waits[i] / 3600
			}
		}
	}
	return before, after
}

func mean(rs [][3]float64, k int) (m float64) {
	for _, r := range rs {
		m += r[k] / float64(len(rs))
	}
	return m
}
