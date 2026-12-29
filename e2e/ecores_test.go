package e2e

import (
	"encoding/json"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// RF-24: a job that starts with the CPU high, here or for another machine, is on the efficiency
// cores of the Mac until it goes down, and then on all of them without starting again.
func TestECores(t *testing.T) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skip("only a Mac with Apple Silicon has efficiency cores")
	}
	if b, _ := exec.Command("ps", "-o", "pri=", "-p", strconv.Itoa(os.Getpid())).Output(); strings.TrimSpace(string(b)) == "4" {
		t.Skip("this very test is on the efficiency cores")
	}
	t.Parallel()
	c, a := sharing(t, "a", "b")
	low := func(pid int) bool {
		b, _ := exec.Command("ps", "-o", "pri=", "-p", strconv.Itoa(pid)).Output()
		return strings.TrimSpace(string(b)) == "4"
	}
	notes := t.TempDir() + "/pid-"
	a.project("p", map[string]string{"pytest.sh": "echo $$ > " + notes + "$MACHINE\nfor i in $(seq 200); do sleep 0.1; [ -e " + notes + "$MACHINE.end ] && break; done\n" + passes})
	for _, x := range []struct{ host, says string }{{"a", " on the E-cores"}, {"b", "nice 10, E-cores while busy"}} {
		m := c.eq[x.host]
		m.trun("config", "set", "os.mac_background_above", "0") // any use at all is too much
		out := notes + x.host
		cmd := a.en("p", "--host", x.host, "pytest")
		done := make(chan output, 1)
		go func() { done <- runCmd(cmd) }()
		pid := 0
		a.until("start on "+x.host, 20*time.Second, func() bool {
			pid, _ = strconv.Atoi(strings.TrimSpace(reads(out)))
			return pid > 0
		})
		a.until("the efficiency cores of "+x.host, 5*time.Second, func() bool { return low(pid) })
		m.trun("config", "set", "os.mac_background_above", "100")
		a.until("all the cores of "+x.host, 10*time.Second, func() bool { return !low(pid) })
		a.write(out+".end", "")
		r := <-done
		r.es(t, "on "+x.host, 0, "1 passed", "nice 10, E-cores while busy")
		var s struct {
			Recent []struct {
				Limit string `json:"os_limit"`
			} `json:"recent"`
		}
		if j := a.trun("status", "--json").out; json.Unmarshal([]byte(j), &s) != nil || len(s.Recent) == 0 || !strings.HasSuffix(s.Recent[0].Limit, x.says) {
			t.Errorf("%s: its row does not say %q: %+v", x.host, x.says, s)
		}
	}
}
