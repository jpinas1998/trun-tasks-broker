package profile

import (
	"os"
	"slices"
	"strings"
	"testing"

	"trun/core/config"
	"trun/core/shell"
)

// The map people read says the same as what trun decides (docs/cases.md, table 1).
func TestMapOfCases(t *testing.T) {
	b, err := os.ReadFile("../../docs/cases.md")
	if err != nil {
		t.Fatal(err)
	}
	_, table, _ := strings.Cut(string(b), "## 1. ")
	table, _, _ = strings.Cut(table, "\n## ")
	d := homeWith(t, map[string]string{"package.json": `{"scripts":{"test":"vitest run","dev":"vite"}}`, "tsconfig.json": "{}"})
	n := 0
	for l := range strings.Lines(table) {
		if !strings.HasPrefix(l, "| `") {
			continue
		}
		n++
		c := strings.Split(strings.Trim(strings.TrimSpace(l), "|"), "|")
		for i := range c {
			c[i] = strings.ReplaceAll(strings.TrimSpace(c[i]), "`", "")
		}
		kind, where, comesBack := decide(shell.Segments(c[0])[0].Words, d)
		reason, here := strings.CutPrefix(c[2], "here: ")
		switch {
		case kind != c[1]:
			t.Errorf("%s is %s, and the map says %s", c[0], kind, c[1])
		case kind == Interactive && !here, kind != Interactive && here != (where != ""), kind != Interactive && here && !strings.HasPrefix(where, reason):
			t.Errorf("%s: %q, and the map says %q", c[0], where, c[2])
		case comesBack != c[3]:
			t.Errorf("from %s comes back %s, and the map says %s", c[0], comesBack, c[3])
		}
		argv, uses := shell.Segments(c[0])[0].Words, "nothing in common"
		if kind == Interactive {
			uses = "–"
		} else if len(Uses(argv, nil, nil, d, Declares{}).Resources) > 0 {
			uses = "what is common"
		}
		if uses != c[4] {
			t.Errorf("%s uses %s, and the map says %s", c[0], uses, c[4])
		}
	}
	if n < 20 {
		t.Errorf("only %d cases of the map were read", n)
	}
}

// decide joins what the client looks at before sending a job (core/client/leave.go).
func decide(argv []string, dir string) (kind, reason, comesBack string) {
	vars, argv := Assignments(argv)
	kind = Classify(Rules(config.Default(), nil), argv, dir).Name
	reason = StaysHere(argv, vars, dir, dir)
	var fs []string
	if reason == "" && GoMeasures(argv, vars, dir) {
		reason = "it measures how long this machine takes (-bench)"
	} else if reason == "" && LeavesUnknown(argv, vars, dir) {
		reason = "trun does not know which files it leaves"
	} else if reason == "" && kind != Test {
		knowledge := false
		if fs, knowledge, _ = Leaves(argv, dir, dir); !knowledge {
			reason = "trun does not know which files it leaves"
		}
	}
	if fs = slices.Concat(fs, Reports(argv, dir, dir)); reason != "" || len(fs) == 0 {
		return kind, reason, "none"
	}
	return kind, reason, strings.Join(fs, ", ")
}
