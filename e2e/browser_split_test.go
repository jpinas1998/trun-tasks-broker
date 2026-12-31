package e2e

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"trun/core/history"
	"trun/core/plan"
)

// seed leaves a history of 20 days, as trund would have stored it.
func seed(t *testing.T, home string) {
	t.Helper()
	t.Setenv("TRUN_HOME", home)
	d, err := history.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shut()
	now := time.Now()
	add := func(n int, repo, runner string, end, ran time.Duration, m history.Measures) {
		for i := range n {
			x := history.Job{Repo: repo, Project: repo, Worktree: "main", Runner: runner, CmdOriginal: runner, CoresRequested: 2, Measures: &m}
			x.QueuedAt = now.Add(-end - ran - m.Wait("") - time.Duration(i)*time.Second)
			if err := d.Create(&x); err != nil {
				t.Fatal(err)
			}
			x.State, x.End, x.CoresGranted = "abandoned", now.Add(-end-time.Duration(i)*time.Second), 2
			if ran > 0 {
				x.State, x.StartedAt = "ok", x.End.Add(-ran)
				if repo == "late" { // it was going to be repeated
					x.State = "abandoned"
				}
			}
			if err := d.Save(&x); err != nil {
				t.Fatal(err)
			}
		}
	}
	waits := func(m time.Duration, w plan.Wait, room string) history.Measures {
		w.MS = m.Milliseconds()
		r := history.Measures{Waited: []plan.Wait{w}}
		if room != "" {
			r.WithRoom = []plan.Wait{{Reason: room, MS: w.MS}}
		}
		return r
	}
	add(1, "shop", "pytest", 20*24*time.Hour, time.Minute, history.Measures{}) // #1: measured for long enough to compare
	add(1, "shop", "pytest", 2*time.Hour, 25*time.Minute, history.Measures{})  // #2: the one they wait for
	same := plan.Wait{Cause: plan.CauseResource, ID: 2, Project: "shop"}
	add(24, "shop", "vitest", time.Hour, 30*time.Second, waits(20*time.Minute, same, "can only run where it was launched: uses localhost:3000"))
	add(1, "shop", "playwright", time.Hour, 0, waits(25*time.Minute, same, "uses the same as another job"))
	add(8, "api", "go", 30*time.Minute, 30*time.Second, waits(3*time.Minute, plan.Wait{Cause: plan.CauseCPU}, ""))
	add(70, "api", "go", 3*time.Hour, 30*time.Second, history.Measures{})
	add(1, "late", "go", 5*time.Minute, 30*time.Second, waits(time.Hour, plan.Wait{Cause: plan.CauseStopped}, ""))
	var us []history.Usage
	for n := range 21 {
		us = append(us, history.Usage{Day: now.AddDate(0, 0, -n).Format(history.Day), OnMS: 36e5, BudgetMS: 4 * 36e5, ReservedMS: int64(1+n/7) * 36e5})
	}
	if err := d.AddUsage(us); err != nil {
		t.Fatal(err)
	}
}

// 0005, R-11 and CA-12: the panel says how the split is going, and each cause leads to its jobs.
func TestBrowserSplit(t *testing.T) {
	ch := openChrome(t)
	c := freshHome(t, "a")
	a := c.eq["a"]
	seed(t, a.home)
	n := a.panel()
	text := func(p *tab, sel, what string) {
		t.Helper()
		p.until(sel+" says "+what, "[...document.querySelectorAll("+quote(sel)+")].some(e => e.innerText.replace(/\\s+/g, ' ').includes("+quote(what)+"))")
	}
	for _, x := range []struct {
		width int
		light bool
		name  string
	}{{1280, false, "split-1280"}, {390, true, "split-390-light"}} {
		p := ch.opens(n, "/history", x.width, x.light)
		text(p, "[aria-labelledby=split] .note", "Last 7 days, 105 jobs. Half of them start at once, 95 % within 20 m 00 s, and the one that waited the most took 1 h 00 m.")
		text(p, ".targets li", "68.5 % Not met of the jobs wait less than a minute. The target is 95 %. The time the queue was stopped does not count. Above all, another job uses the same.")
		text(p, ".targets li", "95.4 % Not met of the wait is with free cores somewhere. The target is less than 10 %, or less than 10 minutes in all. Above all, it can only run where it was launched: uses localhost:3000.")
		text(p, ".targets li", "– Not enough jobs yet")
		text(p, "[aria-labelledby=why] li", "Another job uses the same 8 h 25 m 25 jobs. Above all, because of shop pytest")
		text(p, "[aria-labelledby=why] li", "The CPU is busy 24 m 00 s 8 jobs.")
		text(p, "[aria-labelledby=used] .pair", "25 %, before 50 %")
		text(p, "[aria-labelledby=went] .pair", "Left without starting 1")
		text(p, "[aria-labelledby=room] li", "It uses the same as another job 25 m 00 s 1 job")
		text(p, ".row", "late@main go a Left the queue")
		p.capture(x.name)
		p.reviews(x.name)
		p.presses("Another job uses the same")
		p.until("its screen", "location.pathname + location.search === '/history/waits?cause=resource'")
		p.focused("H1# They waited because another job uses the same.")
		text(p, "h1", "25 jobs, 8 h 25 m in 7 days.")
		text(p, ".row:first-child", "shop@main playwright waited 25 m 00 s Left without starting")
		p.until("a page", "document.querySelectorAll('.row').length === 20")
		p.capture("waits-" + x.name)
		p.reviews("waits-" + x.name)
		p.presses("See more")
		p.until("all of them", "document.querySelectorAll('.row').length === 25 && ![...document.querySelectorAll('button')].some(b => b.textContent === 'See more')")
		p.js("(history.back(), 0)", nil)
		p.until("it comes back", "location.pathname === '/history' && document.querySelector('.targets')")
		p.presses("shop pytest")
		p.until("the job they waited for", "location.pathname.endsWith('/2')")
		p.js("(history.back(), 0)", nil)
		p.until("it comes back", "location.pathname === '/history' && document.querySelector('.targets')")
		p.presses("late@main")
		text(p, "h1", "It left the queue while it waited to be repeated. The first time it ran for 30 s.")
	}
	var r struct {
		Jobs  []struct{ ID int }
		Total int
		S     float64
	}
	n.fine("GET", "/waits?room=uses+the+same+as+another+job", nil, &r)
	if r.Total != 1 || r.S != 1500 || len(r.Jobs) != 1 {
		t.Errorf("%+v", r)
	}
}

// 0009, R-8 and CA-13: 0.5, 1.2 and 1 cores of 3 leave 0.3 free. The bars are shared, a job says what
// it was granted and what it is expected to use, and what is reserved is not compared with the days
// in which it was counted in another way.
func TestBrowserTaken(t *testing.T) {
	ch := openChrome(t)
	a := freshHome(t, "a").eq["a"]
	a.project("busy", map[string]string{"a.txt": ""}) // each one in its colour
	a.project("light", map[string]string{"a.txt": ""})
	a.known("busy", "--cores", "2")
	a.uses(1.15)
	a.known("light", "--cores", "2")
	a.shutDown()
	t.Setenv("TRUN_HOME", a.home)
	d, err := history.Open()
	if err != nil {
		t.Fatal(err)
	}
	var us []history.Usage
	for n := 1; n < 15; n++ {
		us = append(us, history.Usage{Day: time.Now().AddDate(0, 0, -n).Format(history.Day), OnMS: 36e5, BudgetMS: 3 * 36e5, ReservedMS: 36e5})
	}
	err = d.AddUsage(us)
	if d.Shut(); err != nil {
		t.Fatal(err)
	}
	_, light := a.waits("light", "--cores", "2")
	a.untilTaken("light", 0.5)
	_, busy := a.waits("busy", "--cores", "2")
	a.untilTaken("light and busy", 1.7)
	fresh := a.holds("new", "--cores", "1")
	a.untilTaken("the three of them", 2.7)
	n := a.panel()
	id := 0
	for _, x := range n.snapshot().Jobs {
		if x.Repo == "busy" {
			id = x.ID
		}
	}
	for _, x := range []struct {
		width int
		light bool
		name  string
	}{{1280, false, "taken-1280"}, {390, true, "taken-390-light"}} {
		p := ch.opens(n, "/", x.width, x.light)
		p.says("3 jobs running.")
		p.says("0.3 cores free.")
		var bars struct {
			Says    string
			Shared  int
			Colours int // the most in one
		}
		p.js(`(() => { const c = document.querySelector('.machines .cores'); const cs = [...c.querySelectorAll('i')].map(i => i.style.getPropertyValue('--c')); return { Says: c.ariaLabel, Shared: cs.filter(x => /gradient/.test(x)).length, Colours: Math.max(...cs.map(x => new Set(x.match(/--(p\d|grey)/g)).size)) }; })()`, &bars)
		contains(t, bars.Says, "0.5 with light, 1.2 with busy, 1 with new", "0.3 free")
		if bars.Shared != 3 || bars.Colours != 2 {
			t.Errorf("%d bars are shared, by %d: %s", bars.Shared, bars.Colours, bars.Says)
		}
		p.says("This machine. 2.7 of 3 cores")
		p.says("a, with 2 cores, about 1.2")
		p.capture(x.name)
		p.reviews(x.name)
		p.ir(fmt.Sprintf("/jobs/%s/%d", n.key("a"), id))
		p.says("With 2 cores, expected to use about 1.2")
		p.capture("job-" + x.name)
		p.reviews("job-" + x.name)
		p.ir("/machines/" + n.key("a"))
		p.says("2.7 of 3 cores: ")
		p.says("1.2 with busy")
		p.capture("machine-" + x.name)
		p.reviews("machine-" + x.name)
		p.ir("/history")
		p.says("a job reserves what it is expected to use; before, all it was granted. The two are not compared.")
		p.capture("history-" + x.name)
		p.reviews("history-" + x.name)
	}
	light()
	busy()
	fresh()
}

// 0016, R-12 and CA-13: Now says what a job shares with the one it waits for.
func TestBrowserWaits(t *testing.T) {
	t.Parallel()
	ch := openChrome(t)
	e, q := overlapping(t), t.TempDir()
	files := map[string]string{"manage.py": ""}
	for _, p := range []string{"python", "playwright", "make", "vitest", "npm"} {
		e.program(p, "exec sh ./"+p+`.sh "$@"`)
		files[p+".sh"] = stays(q)
	}
	e.clones(files, "one", "two")
	p := ch.opens(e.panel(), "/", 400, false)
	for _, c := range []struct {
		says          string
		first, second []string
	}{
		{"both use the database of shop", []string{"one", "python", "manage.py", "test"}, []string{"two", "python", "manage.py", "test"}},
		{"both use the browser of shop", []string{"one", "playwright", "test"}, []string{"two", "playwright", "test"}},
		{"both write coverage/", []string{"one", "vitest", "run", "--coverage"}, []string{"one", "vitest", "run", "--coverage"}},
		{"the same command is already running in this folder", []string{"one", "make", "test"}, []string{"one", "make", "test"}},
		{"one of the two needs the whole folder", []string{"one", "make", "test"}, []string{"one", "npm", "ci"}},
	} {
		os.Remove(q + "/in")
		os.Remove(q + "/go")
		a := e.starts(e.en(c.first[0], append([]string{"--cores", "1"}, c.first[1:]...)...))
		e.runs("the first one", q+"/in")
		b := e.starts(e.en(c.second[0], append([]string{"--cores", "1"}, c.second[1:]...)...))
		p.says("Waiting for one@main: " + c.says)
		p.reviews(c.says)
		e.launches(c.second[0], append([]string{"--dry-run", "--cores", "1"}, c.second[1:]...)...).es(t, "--dry-run", 0, c.says)
		if o := e.trun("status").out; !strings.Contains(o, c.says) {
			t.Errorf("status does not say %q:\n%s", c.says, o)
		}
		e.write(q+"/go", "")
		a.ends(t).es(t, "the first one", 0)
		b.ends(t).es(t, "the second one", 0)
	}
	// What cannot be seen with one machine: a port of another project, and what another machine says
	// of its own jobs, whose numbers are not the ones here.
	for reason, want := range map[string]string{
		"waits for #99 (make) of api on here: both open port 9099":                             "Waiting for another job: both open port 9099",
		"mini cannot now: waits for mini/1 (make) of api on mini: both open port 9099":         "Waiting for another job of api on mini: both open port 9099",
		"mini cannot now: waits for another job (pytest) on mini: its copy on mini is for one": "Waiting for another job on mini: its copy on mini is for one",
		"mini cannot now: not enough cores free on mini (4 of 4 taken)":                        "Not enough free cores on mini",
		"mini cannot now: it waits behind mini/7 (pytest)":                                     "Waiting for its turn on mini",
		"mini cannot now: it waits behind mini/7 (pytest) of api":                              "Waiting for its turn on mini, behind a job of api",
		"mini cannot now: it is being updated":                                                 "mini cannot now: it is being updated",
	} {
		var got string
		if p.js("(await import('/job.js')).waits("+quote(reason)+", '')", &got); got != want {
			t.Errorf("%s: %q", reason, got)
		}
	}
}
