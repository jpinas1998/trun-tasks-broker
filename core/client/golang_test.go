package client

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"trun/core/config"
	"trun/core/text"
)

// CA-8, CA-9 and CA-12 of 0014: what the client asks for because of the module of a command of Go,
// and what changes with --host.
func TestGoModuleOfAJob(t *testing.T) {
	d := t.TempDir()
	for f, s := range map[string]string{"go.mod": "module x\n", "a_" + runtime.GOOS + "_" + runtime.GOARCH + "_test.go": "package x\n\nimport \"C\"\n"} {
		if err := os.WriteFile(filepath.Join(d, f), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GOENV", "off")
	t.Setenv("GOWORK", "")
	system := map[string]string{"darwin": "macos"}[runtime.GOOS]
	if system == "" {
		system = runtime.GOOS
	}
	for _, c := range []struct {
		what, flags   string
		leaves        bool
		argv, travels []string
		requires      []string
		why, remark   string
		vars          []string // on the other machine
	}{
		{what: "alone", argv: []string{"go", "test"}, requires: []string{system, runtime.GOARCH}, vars: []string{"GOFLAGS= ", "GOWORK=auto", "CGO_ENABLED=1"}},
		{what: "it has to leave", leaves: true, argv: []string{"go", "test"}, remark: "only for " + system + " and " + runtime.GOARCH, vars: []string{"GOFLAGS= ", "GOWORK=auto", "CGO_ENABLED=1"}},
		{what: "options of this machine", flags: "-race", argv: []string{"go", "test"}, why: "it uses the GOFLAGS of this machine: -race", vars: []string{"GOFLAGS= ", "GOWORK=auto"}},
		{what: "the same, and it has to leave", flags: "-race", leaves: true, argv: []string{"go", "test"}, why: "it uses the GOFLAGS of this machine: -race", remark: "runs without it", vars: []string{"GOFLAGS= ", "GOWORK=auto", "CGO_ENABLED=1"}},
		{what: "options that travel", flags: "-race", argv: []string{"go", "test"}, travels: []string{"GOFLAGS"}, requires: []string{system, runtime.GOARCH}, vars: []string{"GOFLAGS=-race", "GOWORK=auto", "CGO_ENABLED=1"}},
		{what: "it measures", argv: []string{"go", "test", "-bench=."}, requires: []string{system, runtime.GOARCH}, why: "it measures how long", vars: []string{"GOFLAGS= ", "GOWORK=auto", "CGO_ENABLED=1"}},
		{what: "not Go", flags: "-race", argv: []string{"pytest"}},
	} {
		t.Setenv("GOFLAGS", c.flags)
		e := &execution{root: resolvedDir(d), cwd: resolvedDir(d), argv: c.argv, cfg: config.Default(), projConfig: &config.Project{}, censor: text.NewCensor(nil)}
		e.leaves, e.projConfig.Copy.Variables = c.leaves, c.travels
		s := e.goModule(context.Background())
		if !strings.HasPrefix(s.why, c.why) || (s.why == "") != (c.why == "") || s.hard {
			t.Errorf("%s: it stays because %+v", c.what, s)
		}
		if !slices.Equal(e.ped.Requires, c.requires) {
			t.Errorf("%s: it asks for %v", c.what, e.ped.Requires)
		}
		if r := strings.Join(e.remarks, "\n"); !strings.Contains(r, c.remark) || (r == "") != (c.remark == "") {
			t.Errorf("%s: it says %q", c.what, r)
		}
		if v := e.varsNow(true); !slices.Equal(v, c.vars) {
			t.Errorf("%s: it runs there with %q", c.what, v)
		}
		e.earlier = &round{}
		if v, want := e.varsNow(false), "GOFLAGS="+strings.TrimSpace("-count=1 "+c.flags); c.argv[0] == "go" && !slices.Equal(v, []string{want}) {
			t.Errorf("%s: it is repeated here with %q", c.what, v)
		}
	}
}
