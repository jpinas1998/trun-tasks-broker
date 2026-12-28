package proc

import (
	"os"
	"os/exec"
	"runtime"
	"testing"
	"time"
)

// R-6: what the tree used, with a grandchild that was already dead when it ended.
func TestMeter(t *testing.T) {
	c := exec.Command("/bin/sh", "-c", `sh -c 'i=0; while [ $i -lt 100000000 ]; do i=$((i+1)); done' & sleep 60`)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { Terminate(c.Process.Pid, 0); _ = c.Wait() }()
	var m Meter
	if cpu, ram := m.Total(); cpu != 0 || ram != 0 {
		t.Errorf("without looking: %s %d", cpu, ram)
	}
	limit := time.Now().Add(20 * time.Second)
	for cpu := time.Duration(0); cpu < time.Second; cpu, _ = m.Total() {
		if time.Now().After(limit) {
			t.Fatalf("it has only seen %s", cpu)
		}
		time.Sleep(100 * time.Millisecond)
		m.Look(c.Process.Pid)
	}
	for _, p := range Tree(c.Process.Pid) {
		if p.PID != c.Process.Pid {
			Terminate(p.PID, 0)
		}
	}
	before, ram := m.Total()
	m.Look(c.Process.Pid)
	if cpu, _ := m.Total(); cpu < before || cpu > before+5*time.Second {
		t.Errorf("after they died: %s, and it was %s", cpu, before)
	}
	if ram < 1<<20 || ram > 200<<20 {
		t.Errorf("%d bytes for three small processes", ram)
	}
}

func TestUseOf(t *testing.T) {
	big := make([]byte, 100<<20)
	for i := range big {
		big[i] = 1
	}
	u, ok := UseOf(os.Getpid())
	if !ok || u.RAM < 100<<20 || u.RAM > 2<<30 || u.CPU <= 0 || u.CPU > 10*time.Minute {
		t.Errorf("%+v %v", u, ok)
	}
	runtime.KeepAlive(big)
	if _, ok := UseOf(1 << 30); ok {
		t.Error("one that does not exist")
	}
}
