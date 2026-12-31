package client

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"trun/core/config"
	"trun/core/daemon"
	"trun/core/outcome"
	"trun/core/plan"
	"trun/core/profile"
	"trun/core/remote"
	"trun/core/text"
)

func res(ok, bad, om int, failures ...string) *outcome.Digest {
	r := &outcome.Digest{OK: ok, Failed: bad, Skipped: om}
	for _, f := range failures {
		r.Failures = append(r.Failures, outcome.Failure{File: "t.py", Test: f})
	}
	return r
}

func once(state string, r *outcome.Digest) *round {
	p := &round{state: state, res: r, admission: daemon.Msg{Machine: "nuc"}}
	if state == "failed" {
		p.code = 1
	}
	return p
}

// R-20 and R-27: when the result here is better than the one there, and when it cannot be known.
func TestBetterHere(t *testing.T) {
	e := &execution{class: profile.Class{Rule: profile.Rule{Name: profile.Test}}}
	with := func(p *round, code int, fingerprint string) *round {
		p.code, p.fingerprint = code, fingerprint
		return p
	}
	for n, c := range map[string]struct {
		there, here *round
		better      bool
		knowledge   bool
	}{
		"it fails there and passes here":            {once("failed", res(1, 1, 0, "a")), once("ok", res(2, 0, 0)), true, true},
		"the same ones fail":                        {once("failed", res(1, 2, 0, "a", "b")), once("failed", res(1, 2, 0, "b", "a")), false, true},
		"as many, but different ones":               {once("failed", res(1, 1, 0, "a")), once("failed", res(1, 1, 0, "b")), true, true},
		"one more there":                            {once("failed", res(1, 2, 0, "a", "b")), once("failed", res(2, 1, 0, "b")), true, true},
		"one more here":                             {once("failed", res(1, 1, 0, "a")), once("failed", res(1, 2, 0, "a", "b")), false, true},
		"without names, by number":                  {once("failed", res(0, 200, 0)), once("failed", res(199, 1, 0)), true, true},
		"there they do not load and here one fails": {once("failed", nil), once("failed", res(4, 1, 0, "a")), true, true},
		"there one fails and here they do not load": {once("failed", res(4, 1, 0, "a")), once("failed", nil), false, false},
		"without a parser, the same":                {with(once("failed", nil), 1, "x"), with(once("failed", nil), 1, "x"), false, true},
		"without a parser, another output":          {with(once("failed", nil), 1, "x"), with(once("failed", nil), 1, "y"), false, false},
		"without a parser, another exit code":       {with(once("failed", nil), 2, "x"), with(once("failed", nil), 1, "x"), false, false},
		"green on both, same skipped":               {once("ok", res(5, 0, 33)), once("ok", res(5, 0, 33)), false, true},
		"fewer are skipped here":                    {once("ok", res(5, 0, 33)), once("ok", res(38, 0, 0)), true, true},
		"more are skipped here":                     {once("ok", res(5, 0, 3)), once("ok", res(4, 0, 4)), false, true},
		"none there, none here":                     {once("ok", res(0, 0, 0)), once("ok", res(0, 0, 0)), false, true},
		"none there, some here":                     {once("ok", res(0, 0, 0)), once("ok", res(3, 0, 0)), true, true},
		"green there and red here":                  {once("ok", res(5, 0, 1)), once("failed", res(5, 1, 0, "a")), true, true},
	} {
		if m, s, q := e.betterHere(c.there, c.here); m != c.better || s != c.knowledge || q != "" {
			t.Errorf("%s: better %v, known %v, stays %q", n, m, s, q)
		}
	}
}

// 0007, R-17 and R-18: what is said of a command that goes worse there.
func TestWorseThere(t *testing.T) {
	bad := res(0, 1, 0)
	bad.Failures = []outcome.Failure{{File: "a.py", Msg: "ModuleNotFoundError: x"}}
	some := res(5, 1, 0)
	some.Failures = bad.Failures
	for _, c := range []struct {
		r    *outcome.Digest
		none bool
		says string
	}{{nil, true, "no test loads"}, {res(0, 0, 0), true, "no test loads"}, {bad, true, "ModuleNotFoundError: x"}, {some, false, ""}, {res(5, 1, 0, "a"), false, ""}, {res(0, 1, 0, "a"), false, ""}} {
		if n, s := notLoaded("pytest", c.r), nothingLoads(c.r); n != c.none || s != c.says {
			t.Errorf("%+v: %v %q", c.r, n, s)
		}
	}
	if notLoaded("flutter", nil) {
		t.Error("a runner whose output is not understood says nothing")
	}
	e := &execution{class: profile.Class{Rule: profile.Rule{Name: profile.Test}, Runner: "pytest"}}
	e.ped.Needs = []plan.Need{{Recipe: "a", Runner: "pytest"}, {Recipe: "b", Runner: "vitest"}}
	for n, c := range map[string]struct {
		there *round
		says  int
	}{"all of them ran": {once("ok", res(5, 0, 0)), 2}, "the second one may not have": {once("failed", some), 1}, "it loads nothing in either": {once("failed", bad), 0}} {
		if ns := e.provedBy(c.there); ns == nil || len(ns) != c.says {
			t.Errorf("%s: %+v", n, ns)
		}
	}
	if ns := onlyFailThere(res(1, 2, 0, "a", "b"), res(2, 1, 0, "b")); len(ns) != 1 || !strings.Contains(ns[0], "a") {
		t.Errorf("%q", ns)
	}
}

// R-8: with a variable of `se_quedan`, in the command or in the terminal, it does not leave.
func TestUsesFromHere(t *testing.T) {
	for _, c := range []struct {
		terminal, command string
		uses              bool
	}{
		{"", "manage.py test", false}, {"1", "manage.py test", true}, {"0", "manage.py test", false}, {"False", "manage.py test", false},
		{"", "WITH_DB=1 manage.py test", true}, {"", "env WITH_DB=1 manage.py test", true}, {"1", "WITH_DB=0 manage.py test", false}, {"1", "WITH_DB= manage.py test", false},
		{"", "NOT_WITH_DB=1 manage.py test", false}, {"", "manage.py test with_db WITH_DB", false},
	} {
		t.Setenv("WITH_DB", c.terminal)
		if v := usesFromHere([]string{"OTHER", "WITH_DB"}, strings.Fields(c.command)); (v == "WITH_DB") != c.uses {
			t.Errorf("%+v: %q", c, v)
		}
	}
	t.Setenv("WITH_DB", "")
	if usesFromHere([]string{"WITH_DB"}, []string{"bash", "-c", "cd x; export WITH_DB='1'; manage.py test"}) == "" {
		t.Error("inside a sh -c")
	}
}

// The line proposed can be pasted as it is in .trun.toml, wherever it is.
func TestProposedLine(t *testing.T) {
	root := t.TempDir()
	_ = os.Mkdir(filepath.Join(root, "web"), 0o755)
	e := &execution{root: resolvedDir(root), projConfig: &config.Project{Root: filepath.Join(root, "web")}}
	var v struct {
		Include []string `toml:"include"`
	}
	l := e.toToml([]string{"web/.env.test", `web/with "quotes"`, ".env"})
	if _, err := toml.Decode("include = "+l, &v); err != nil || !slices.Equal(v.Include, []string{".env.test", `with "quotes"`, "../.env"}) {
		t.Errorf("%s: %q %v", l, v.Include, err)
	}
}

// What is enough not to trust what came out there.
func TestDoubt(t *testing.T) {
	probe := func(name string, repeats, known bool) *execution {
		return &execution{repeats: repeats, known: known, outputs: []string{".next"}, class: profile.Class{Rule: profile.Rule{Name: name}}}
	}
	with := func(p *round, firstRun daemon.FirstRun, f remote.End) *round {
		p.admission.FirstRun, p.ended = &firstRun, f
		return p
	}
	tried := daemon.FirstRun{Past: true, Skipped: 3}
	for n, c := range map[string]struct {
		e     *execution
		p     *round
		doubt bool
	}{
		"fails without a first run":   {probe("test", true, false), with(once("failed", res(0, 1, 0)), daemon.FirstRun{}, remote.End{}), true},
		"fails after a first run":     {probe("test", true, false), with(once("failed", res(0, 1, 0)), tried, remote.End{}), false},
		"passes without a first run":  {probe("test", true, false), with(once("ok", res(1, 0, 0)), daemon.FirstRun{}, remote.End{}), false},
		"the usual skipped ones":      {probe("test", true, false), with(once("ok", res(1, 0, 3)), tried, remote.End{}), false},
		"one more":                    {probe("test", true, false), with(once("ok", res(1, 0, 4)), tried, remote.End{}), true},
		"none":                        {probe("test", true, false), with(once("ok", res(0, 0, 0)), tried, remote.End{}), true},
		"a script is not repeated":    {probe("script", false, false), with(once("failed", nil), daemon.FirstRun{}, remote.End{}), false},
		"build bien":                  {probe("build", true, true), with(once("ok", nil), daemon.FirstRun{}, remote.End{Ignored: []string{".next/"}}), false},
		"build without its folder":    {probe("build", true, true), with(once("ok", nil), tried, remote.End{StillMissing: []string{".next"}}), true},
		"build with another folder":   {probe("build", true, true), with(once("ok", nil), tried, remote.End{Ignored: []string{"outside/"}}), true},
		"build with what it declares": {probe("build", true, false), with(once("ok", nil), tried, remote.End{Ignored: []string{"outside/"}}), false},
	} {
		c.e.s = NewOutput(false, true)
		if d := c.e.doubt(c.p); (d != "") != c.doubt {
			t.Errorf("%s: %q", n, d)
		}
	}
}

// R-31: the kept output comes out in order and through its stream; if it is huge, live.
func TestStoredOutput(t *testing.T) {
	var everything, o, e bytes.Buffer
	g := &heldRun{}
	stdout, bad := g.channel(&two{&o, &everything}), g.channel(&two{&e, &everything})
	for _, x := range []string{"1", "2", "3"} {
		stdout.Write([]byte("o" + x))
		bad.Write([]byte("e" + x))
	}
	if everything.Len() != 0 {
		t.Fatal("it was shown too early")
	}
	g.show()
	stdout.Write([]byte("fin"))
	if everything.String() != "o1e1o2e2o3e3fin" || o.String() != "o1o2o3fin" || e.String() != "e1e2e3" {
		t.Errorf("%q %q %q", everything.String(), o.String(), e.String())
	}
	g.show()
	(*heldRun)(nil).show()
	everything.Reset()
	g = &heldRun{}
	stdout = g.channel(&everything)
	mega := []byte(strings.Repeat("x", 1<<20))
	notices := 0
	g.onFull = func() { notices++ }
	for range 40 {
		stdout.Write(mega)
	}
	if notices != 1 {
		t.Errorf("it is said once that it is let go: %d", notices)
	}
	if everything.Len() != 40<<20 {
		t.Errorf("over %d MB it has to be let go: %d", maxHeld>>20, everything.Len()>>20)
	}
}

type two struct{ a, b *bytes.Buffer }

func (d *two) Write(b []byte) (int, error) { d.a.Write(b); return d.b.Write(b) }

// R-18: what comes back is not named as missing.
func TestRemained(t *testing.T) {
	e := &execution{outputs: []string{".next", "out/*.js"}, reports: []string{"r.xml", "coverage/"}}
	p := &round{ended: remote.End{Changed: []string{"src/a.ts"}, Added: []string{"r.xml", "snap/", "coverage/x"}, Ignored: []string{".next/", "out/a.js", "outside/"}}}
	if r := p.leftBehind(e, false); !slices.Equal(r, []string{"src/a.ts", "snap"}) {
		t.Error(r)
	}
	if r := p.leftBehind(e, true); !slices.Equal(r, []string{"src/a.ts", "snap", "outside"}) {
		t.Error(r)
	}
}

// 0016, CA-6: what fails next to something unknown of its folder is repeated even if the two are
// proven, and what is said of it.
func TestSuspicion(t *testing.T) {
	proven := daemon.Met{ID: 1, Name: "#1 (make)", Proven: true, Unknown: true}
	inFolder, new := proven, proven
	inFolder.Here, new.Proven = true, false
	for _, c := range []struct {
		what         string
		state        string
		met          daemon.Met
		signs        []string
		types, twice bool
		want         string
	}{
		{"proven, in another folder", "failed", proven, nil, false, true, ""},
		{"proven, in its folder", "failed", inFolder, nil, false, true, "half written"},
		{"a check", "failed", inFolder, []string{outcome.PortInUse}, true, true, "half written"},
		{"a script", "failed", inFolder, nil, false, false, ""},
		{"it goes well", "ok", inFolder, nil, false, true, ""},
		{"not proven", "failed", new, nil, false, true, "not known whether they can run at once"},
		{"a sign goes first", "failed", inFolder, []string{outcome.PortInUse}, false, true, "its output speaks of " + outcome.PortInUse},
	} {
		e := &execution{usage: profile.Usage{Types: c.types, Repeatable: c.twice}}
		got := e.suspicion(&round{state: c.state, met: &around{with: []daemon.Met{c.met}, signs: c.signs}})
		if got != c.want && (c.want == "" || !strings.Contains(got, c.want)) {
			t.Errorf("%s: %q, and not %q", c.what, got, c.want)
		}
	}
}

// 0016, D-36: after a clash it only says that they are kept apart if they are.
func TestApart(t *testing.T) {
	const declared, keeps, ports, nothing = "What `[uses]` declares", "From now on they do not run at once on mini.", "the next time they wait for each other", "trun does not keep them apart"
	known := daemon.Met{ID: 1, Name: "#1 (django)"}
	says, unknown := known, known
	says.Says, unknown.Unknown = true, true
	mine := profile.Usage{From: profile.BuiltIn}
	for _, c := range []struct {
		what string
		mine profile.Usage
		with []daemon.Met
		sign string
		want string
	}{
		{"both known", mine, []daemon.Met{known}, "", keeps},
		{"it declares", profile.Usage{From: profile.Declared}, []daemon.Met{known}, outcome.PortInUse, declared},
		{"the other one declares", mine, []daemon.Met{says}, "", declared},
		{"the other one declares, and it is a port", mine, []daemon.Met{says}, outcome.PortInUse, declared},
		{"one of the two around it declares", mine, []daemon.Met{says, known}, "", keeps},
		{"the other one is unknown", mine, []daemon.Met{unknown}, "a database", nothing},
		{"it is unknown", profile.Usage{From: profile.BuiltIn, Unknown: true}, []daemon.Met{known}, "a database", nothing},
		{"unknown, and it is a port", mine, []daemon.Met{unknown}, outcome.PortInUse, ports},
	} {
		e := &execution{usage: c.mine}
		if got := e.apart(&round{admission: daemon.Msg{Machine: "mini"}, met: &around{with: c.with}}, c.sign); !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, and not %q", c.what, got, c.want)
		}
	}
}

// What is offered to check it goes to the same place, and warns if running it twice may do harm.
func TestAgain(t *testing.T) {
	e := &execution{original: "make e2e", censor: text.NewCensor(nil), o: Options{Local: true, Reason: "uses localhost:3000"}}
	if got := e.again("--alone"); got != "trun --alone --local --reason 'uses localhost:3000' make e2e" {
		t.Error(got)
	}
	e.o = Options{Host: "mini"}
	if got := e.again(); got != "trun --host mini make e2e" {
		t.Error(got)
	}
	for state, want := range map[string]string{"failed": "Read the failure first. If it can run twice, to check it", "ok": "If it can run twice, to check it"} {
		if got := e.toCheck(&round{state: state}); got != want {
			t.Errorf("%s: %q", state, got)
		}
	}
	e.usage.Repeatable = true
	if got := e.toCheck(&round{state: "failed"}); got != "To check it" {
		t.Error(got)
	}
}
