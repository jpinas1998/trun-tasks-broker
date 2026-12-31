// Package outcome reads the output of pytest, Django, Vitest and Jest to get the counts and the
// failures (RF-63 to RF-65).
package outcome

import (
	"regexp"
	"strconv"
	"strings"
)

type Failure struct {
	File string `json:"file"`
	Line int    `json:"line,omitempty"`
	Test string `json:"test,omitempty"`
	Msg  string `json:"message,omitempty"`
}

type Digest struct {
	Runner   string    `json:"runner"`
	OK       int       `json:"passed"`
	Failed   int       `json:"failed"`
	Skipped  int       `json:"skipped"`
	Failures []Failure `json:"failures,omitempty"`
}

// Zero says that the runner did not get to run any test.
func (r *Digest) Zero() bool { return r.OK+r.Failed == 0 }

// suiteFailed is what Jest calls a file it could not load.
const suiteFailed = "Test suite failed to run"

// NotLoaded are the failures of test files that did not get to load: they have no test, and the
// runner may not even count them (0007, R-17).
func (r *Digest) NotLoaded() (fs []Failure) {
	if r == nil {
		return nil
	}
	for _, f := range r.Failures {
		if f.Test == "" || f.Test == suiteFailed {
			fs = append(fs, f)
		}
	}
	return fs
}

// LoadsNothing says that not a single test got to load.
func (r *Digest) LoadsNothing() bool {
	return r.OK+r.Skipped == 0 && r.Failed <= len(r.NotLoaded())
}

var ansi = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]|\x1b\\][^\x07]*\x07")

var parsers = map[string]func([]string) *Digest{"pytest": pytest, "vitest": vitest, "jest": jest, "django": django, "unittest": unittest}

// Knows says whether trun can read that runner's summary. If it can and there is no summary, it
// did not get to run.
func Knows(runner string) bool { return parsers[runner] != nil }

// Parse returns nil if the output has no recognisable summary. With an empty or unknown runner
// it tries them all.
func Parse(runner, output string) *Digest {
	output = strings.ReplaceAll(ansi.ReplaceAllString(output, ""), "\r\n", "\n")
	l := strings.Split(output, "\n")
	if f, ok := parsers[runner]; ok {
		return f(l)
	}
	for _, n := range []string{"pytest", "vitest", "jest", "django"} {
		if r := parsers[n](l); r != nil {
			return r
		}
	}
	return nil
}

var (
	pyEnd     = regexp.MustCompile(`^(?:=+ )?((?:\d+ [a-z]+(?:, )?)+|no tests ran|no tests collected.*) in [\d.:]+`)
	pyCount   = regexp.MustCompile(`(\d+) ([a-z]+)`)
	pyFailure = regexp.MustCompile(`^(?:FAILED|ERROR) (\S+?\.py)(?:::(\S+(?:\[.*?\])?))?(?: - (.*))?$`)
	pyHead    = regexp.MustCompile(`^_+ (?:ERROR (?:at \w+ of|collecting) )?(.+?) _+$`)
	pyPlace   = regexp.MustCompile(`^(\S+\.py):(\d+): `)
	vtTests   = regexp.MustCompile(`^\s+Tests\s+(.*\(\d+\)|no tests)\s*$`)
	vtFailure = regexp.MustCompile(`^\s*FAIL\s+(?:\|[^|]+\|\s+)?(\S+)(?:\s+\[.*\])?(?: > (.*))?$`)
	vtPlace   = regexp.MustCompile(`^\s*❯ (?:.*\s)?\(?([^\s()]+):(\d+):\d+\)?$`)
	jsTests   = regexp.MustCompile(`^Tests:\s+(.*\d+ total)`)
	jsFile    = regexp.MustCompile(`^FAIL\s+(?:\S+\s+)?(\S+\.[cm]?[jt]sx?)`)
	jsPlace   = regexp.MustCompile(`^\s+at .*?\(?([^\s()]+):(\d+):\d+\)?$`)
	djCount   = regexp.MustCompile(`^Ran (\d+) tests? in `)
	djEnd     = regexp.MustCompile(`^(?:OK|FAILED|NO TESTS RAN)(?: \((.*)\))?$`)
	djSum     = regexp.MustCompile(`([a-z ]+)=(\d+)`)
	djFailure = regexp.MustCompile(`^(?:FAIL|ERROR|UNEXPECTED SUCCESS): (\S+) \(([^\s()]+)\)(.*)$`)
	djPlace   = regexp.MustCompile(`^  File "([^"]+)", line (\d+)`)
	djObject  = regexp.MustCompile(` \[<object object at 0x[0-9a-f]+>\]`) // a parallel subtest
	countOfJS = regexp.MustCompile(`(\d+) (passed|failed|skipped|todo|pending)`)
)

func pytest(l []string) *Digest {
	r := &Digest{Runner: "pytest"}
	end := -1
	for i := len(l) - 1; i >= 0; i-- {
		if m := pyEnd.FindStringSubmatch(l[i]); m != nil {
			end = i
			for _, c := range pyCount.FindAllStringSubmatch(m[1], -1) {
				n, _ := strconv.Atoi(c[1])
				switch c[2] {
				case "passed", "xpassed":
					r.OK += n
				case "failed", "error", "errors":
					r.Failed += n
				case "skipped", "xfailed":
					r.Skipped += n
				case "test", "tests", "collected": // --collect-only
					return nil
				}
			}
			break
		}
	}
	if end < 0 {
		return nil
	}
	// Line of each failure: the last mention of its file inside its block.
	places := map[string][][2]string{}
	says := map[string]string{}
	head := ""
	for _, x := range l[:end] {
		if m := pyHead.FindStringSubmatch(x); m != nil {
			head = m[1]
		} else if strings.HasPrefix(x, "=====") {
			head = ""
		} else if m := pyPlace.FindStringSubmatch(x); m != nil && head != "" {
			places[head] = append(places[head], [2]string{m[1], m[2]})
		} else if m, ok := strings.CutPrefix(x, "E   "); ok && head != "" {
			says[head] = strings.TrimSpace(m)
		}
	}
	for _, x := range l[:end] {
		m := pyFailure.FindStringSubmatch(x)
		if m == nil {
			continue
		}
		f := Failure{File: m[1], Test: m[2], Msg: m[3]}
		name := strings.ReplaceAll(m[2], "::", ".")
		if name == "" {
			if name = m[1]; f.Msg == "" { // one that does not load may not say why in the summary
				f.Msg = says[name]
			}
		}
		for _, d := range places[name] {
			if d[0] == m[1] || strings.HasSuffix(m[1], d[0]) {
				f.Line, _ = strconv.Atoi(d[1])
			}
		}
		r.Failures = append(r.Failures, f)
	}
	return r
}

// django reads the summary of `manage.py test`, which is unittest's.
func django(l []string) *Digest {
	r := &Digest{Runner: "django"}
	end, state := -1, []string(nil)
	for i := len(l) - 1; i >= 0 && end < 0; i-- {
		if djCount.MatchString(l[i]) {
			end = i
		} else if m := djEnd.FindStringSubmatch(l[i]); m != nil {
			state = m
		}
	}
	if end < 0 || state == nil { // it was cut off before the end
		return nil
	}
	for _, c := range djSum.FindAllStringSubmatch(state[1], -1) {
		n, _ := strconv.Atoi(c[2])
		switch strings.TrimSpace(c[1]) {
		case "failures", "errors", "unexpected successes":
			r.Failed += n
		case "skipped", "expected failures":
			r.Skipped += n
		}
	}
	badOnes := map[string]bool{} // a test can fail several times, once per subtest
	for i := 1; i < end; i++ {
		m := djFailure.FindStringSubmatch(l[i])
		if m == nil || !strings.HasPrefix(l[i-1], "=====") && !strings.HasPrefix(l[i-1], "UNEXPECTED SUCCESS: ") {
			continue
		}
		f := djangoFailure(m)
		if !strings.HasPrefix(m[1], "setUp") && !strings.HasPrefix(m[1], "tearDown") { // these do not count as a test
			badOnes[m[1]+m[2]] = true
		}
		trace := false
		for _, x := range l[i+1 : end] {
			if strings.HasPrefix(x, "=====") {
				break
			}
			if p := djPlace.FindStringSubmatch(x); p != nil {
				trace, f.Msg = true, "" // the one of the last exception in the chain counts
				if strings.HasSuffix("/"+p[1], "/"+f.File) {
					f.Line, _ = strconv.Atoi(p[2])
				}
			} else if trace && f.Msg == "" && x != "" && x[0] != ' ' {
				f.Msg = x
			}
		}
		r.Failures = append(r.Failures, f)
	}
	n, _ := strconv.Atoi(djCount.FindStringSubmatch(l[end])[1])
	bad := len(badOnes)
	if len(r.Failures) == 0 {
		bad = r.Failed
	}
	r.OK = max(0, n-r.Skipped-bad)
	return r
}

// unittest is what Django runs, and it ends the same way (0016, R-10).
func unittest(l []string) *Digest {
	r := django(l)
	if r != nil {
		r.Runner = "unittest"
	}
	return r
}

// djangoFailure gets the file and the name from "test_x (app.tests.test_a.Class.test_x)". Before
// Python 3.11 the name was not repeated: this way it comes out the same on two machines with
// different versions.
func djangoFailure(m []string) Failure {
	name, path := m[1], strings.TrimSuffix(m[2], "."+m[1])
	if strings.HasPrefix(path, "unittest.loader._FailedTest") { // it could not be loaded
		return Failure{File: strings.ReplaceAll(name, ".", "/") + ".py"}
	}
	if i := strings.LastIndex(path, "."); i >= 0 && !strings.HasSuffix(name, "Module") {
		name, path = path[i+1:]+"."+name, path[:i]
	}
	return Failure{File: strings.ReplaceAll(path, ".", "/") + ".py", Test: name + djObject.ReplaceAllString(m[3], "")}
}

func (r *Digest) countJS(s string) {
	for _, c := range countOfJS.FindAllStringSubmatch(s, -1) {
		n, _ := strconv.Atoi(c[1])
		switch c[2] {
		case "passed":
			r.OK += n
		case "failed":
			r.Failed += n
		default:
			r.Skipped += n
		}
	}
}

func vitest(l []string) *Digest {
	r := &Digest{Runner: "vitest"}
	seenOne := false
	for _, x := range l {
		if m := vtTests.FindStringSubmatch(x); m != nil {
			*r = Digest{Runner: "vitest"}
			r.countJS(m[1])
			seenOne = true
		} else if strings.HasPrefix(x, "No test files found") {
			seenOne = true
		}
	}
	if !seenOne {
		return nil
	}
	seenList := map[string]bool{}
	for i, x := range l {
		m := vtFailure.FindStringSubmatch(x)
		if m == nil || seenList[m[1]+m[2]] {
			continue
		}
		seenList[m[1]+m[2]] = true
		f := Failure{File: m[1], Test: m[2]}
		for _, y := range l[i+1:] {
			if vtFailure.MatchString(y) || strings.HasPrefix(strings.TrimSpace(y), "⎯⎯⎯") {
				if f.Msg != "" {
					break
				}
				continue
			}
			if f.Msg == "" {
				f.Msg = strings.TrimSpace(y)
			}
			if p := vtPlace.FindStringSubmatch(y); p != nil && strings.HasSuffix(p[1], f.File) {
				f.Line, _ = strconv.Atoi(p[2])
				break
			}
		}
		r.Failures = append(r.Failures, f)
	}
	return r
}

func jest(l []string) *Digest {
	r := &Digest{Runner: "jest"}
	seenOne := false
	for _, x := range l {
		if m := jsTests.FindStringSubmatch(x); m != nil {
			*r = Digest{Runner: "jest"}
			r.countJS(m[1])
			seenOne = true
		} else if strings.HasPrefix(x, "No tests found, exiting") {
			seenOne = true
		}
	}
	if !seenOne {
		return nil
	}
	file := ""
	seenList := map[string]bool{}
	for i, x := range l {
		if m := jsFile.FindStringSubmatch(x); m != nil {
			file = strings.TrimPrefix(m[1], "./")
			continue
		}
		n, ok := strings.CutPrefix(x, "  ● ")
		if !ok || file == "" || strings.HasPrefix(n, "Console") || seenList[file+n] {
			continue
		}
		seenList[file+n] = true
		f := Failure{File: file, Test: n}
		for _, y := range l[i+1:] {
			if strings.HasPrefix(y, "  ● ") || jsFile.MatchString(y) || strings.HasPrefix(y, "Test Suites:") {
				break
			}
			if f.Msg == "" {
				f.Msg = strings.TrimSpace(y)
			}
			if p := jsPlace.FindStringSubmatch(y); p != nil && strings.HasSuffix(p[1], file) {
				f.Line, _ = strconv.Atoi(p[2])
				break
			}
		}
		r.Failures = append(r.Failures, f)
	}
	return r
}
