package proc

import (
	"sync"
	"time"
)

// Use is what a process has used so far.
type Use struct {
	CPU time.Duration
	RAM int64 // bytes of memory it takes now
}

// Meter adds up what a tree of processes uses, looking at it every so often (0005, R-6). What
// one used before dying between two looks is lost: whoever asks compares it with what the system
// says at the end.
type Meter struct {
	mu   sync.Mutex
	cpu  map[Proc]time.Duration // the last known of each one, dead ones too
	most int64
}

// Look at the tree of a process.
func (m *Meter) Look(root int) { m.See(Tree(root)) }

// See looks at some processes.
func (m *Meter) See(ps []Proc) {
	var now int64
	seenNow := map[Proc]time.Duration{}
	for _, p := range ps {
		if u, ok := UseOf(p.PID); ok {
			seenNow[Proc{PID: p.PID, StartedAt: p.StartedAt}] = u.CPU
			now += u.RAM
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cpu == nil {
		m.cpu = map[Proc]time.Duration{}
	}
	for p, c := range seenNow {
		m.cpu[p] = max(m.cpu[p], c)
	}
	m.most = max(m.most, now)
}

// Total is the CPU of every process it has seen, and the most memory they took at once; zero if
// it never got to look.
func (m *Meter) Total() (cpu time.Duration, ram int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.cpu {
		cpu += c
	}
	return cpu, m.most
}
