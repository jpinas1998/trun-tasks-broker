package cli

import (
	"testing"

	"trun/internal/commands"
)

// CA-20 of 0013: what is in the table is what can be run.
func TestTableIsWhatRuns(t *testing.T) {
	for _, c := range commands.All {
		if run[c.Name] == nil {
			t.Errorf("`trun %s` is in the table and nothing runs it", c.Name)
		}
	}
	for n := range run {
		if commands.Find(n) == nil {
			t.Errorf("`trun %s` runs and is not in the table", n)
		}
	}
}
