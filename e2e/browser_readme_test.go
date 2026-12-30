package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// The pictures of README.md, from the real panel: when a screen changes,
//
//	TRUN_SCREENSHOTS=$PWD/docs/images go test -count=1 ./e2e -run TestBrowserReadme
//
// takes them again.
func TestBrowserReadme(t *testing.T) {
	if os.Getenv("TRUN_SCREENSHOTS") == "" {
		t.Skip("only to take the pictures of README.md again")
	}
	ch := openChrome(t)
	c, a := sharing(t, "laptop", "mini", "attic")
	for _, e := range c.eq {
		e.trun("config", "set", "admission.budget", "6")
	}
	step := filepath.Join(t.TempDir(), "go")
	waits := "while [ ! -f " + step + " ]; do sleep 0.2; done\n"
	runs := func(n int) string { return fmt.Sprintf("echo '%d passed in 0.0%ds'\n", n, n%10) }
	a.project("last-will", map[string]string{"pytest.sh": `sleep 1.3
echo '=== FAILURES ==='
echo '___ test_heirs_get_nothing ___'
echo 'tests/test_heirs.py:13: in test_heirs_get_nothing'
echo 'E   assert 3 == 0'
echo 'FAILED tests/test_heirs.py::test_heirs_get_nothing - assert 3 == 0'
echo '1 failed, 41 passed in 1.31s'
exit 1
`})
	a.project("cemetery-api", map[string]string{"pytest.sh": waits + runs(212)})
	a.project("haunted-shop", map[string]string{"next.sh": waits, "pytest.sh": runs(66)})
	a.project("crypt", map[string]string{"tsc.sh": waits, "pytest.sh": runs(13)})
	a.agent("haunted-shop", "pytest").es(t, "one that passes", 0)
	a.agent("crypt", "pytest").es(t, "another", 0)
	r := a.agent("last-will", "pytest", "-n", "auto")
	r.es(t, "one that fails", 1)
	t.Logf("what an agent sees:\n%s%s", r.out, r.err)
	n := a.panel()
	running := func(want int) func() bool {
		return func() bool {
			got := 0
			for _, j := range n.snapshot().Jobs {
				if j.State == "running" {
					got++
				}
			}
			return got == want
		}
	}
	var alive []*exec.Cmd
	for _, x := range [][]string{{"cemetery-api", "--host", "mini", "--cores", "6", "pytest", "-n", "auto"}, {"haunted-shop", "--host", "attic", "--cores", "6", "next", "build"},
		{"crypt", "--host", "laptop", "--cores", "6", "tsc", "--noEmit"}, {"last-will", "pytest"}} {
		k := a.en(x[0], x[1:]...)
		k.Env = append(k.Env, "CLAUDECODE=1")
		k.Start()
		alive = append(alive, k)
		a.until("they go in one by one", 20*time.Second, running(min(len(alive), 3))) // the last one waits for any of the three
	}
	defer func() {
		if t.Failed() {
			t.Log(a.trun("status").out)
		}
	}()
	a.until("three running and one queued", 20*time.Second, func() bool { return running(3)() && len(n.snapshot().Jobs) == 4 })
	for _, light := range []bool{false, true} {
		p := ch.opens(n, "/", 1100, light)
		for _, s := range []struct{ name, path, says string }{
			{"now", "/", "3 jobs running."}, {"machines", "/machines", "You choose which one goes first."}, {"job", "/jobs/" + n.key("laptop") + "/3", "1 test fails."},
		} {
			p.ir(s.path)
			p.says(s.says)
			p.sizeOf(1100, 300) // without the empty space under it
			p.capture(s.name + map[bool]string{false: "-dark", true: "-light"}[light])
		}
	}
	os.WriteFile(step, nil, 0o644)
	for _, k := range alive {
		k.Wait()
	}
}
