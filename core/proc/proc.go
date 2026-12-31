// Package proc finds and terminates process trees (RNF-08).
package proc

import (
	"slices"
	"syscall"
	"time"
)

type Proc struct {
	PID, PPID, PGID int
	StartedAt       int64 // so as not to mistake a reused PID
	Zombie          bool
}

// StartedAt returns the start mark of a process, or 0 if it does not exist.
func StartedAt(pid int) int64 {
	for _, p := range List() {
		if p.PID == pid {
			return p.StartedAt
		}
	}
	return 0
}

// Tree returns the process, its descendants and the members of the groups they lead (that is how
// grandchildren that are already orphans get in).
func Tree(root int) []Proc { return TreeIn(List(), root) }

// TreeIn is the same, in a list that has already been taken.
func TreeIn(ps []Proc, root int) []Proc {
	ps = slices.Clone(ps)
	inside := map[int]bool{root: true}
	groups := map[int]bool{}
	if !slices.ContainsFunc(ps, func(p Proc) bool { return p.PID == root }) {
		groups[root] = true // the root has died: those of its group remain, if it had one
	}
	for changedCh := true; changedCh; {
		changedCh = false
		for _, p := range ps {
			if p.PID == p.PGID && inside[p.PID] {
				groups[p.PGID] = true
			}
			if !inside[p.PID] && p.PID > 1 && (inside[p.PPID] || groups[p.PGID]) {
				inside[p.PID] = true
				changedCh = true
			}
		}
	}
	return slices.DeleteFunc(ps, func(p Proc) bool { return !inside[p.PID] || p.Zombie })
}

// Signal sends sig to the whole tree.
func Signal(root int, sig syscall.Signal) {
	for _, p := range Tree(root) {
		_ = syscall.Kill(p.PID, sig)
	}
}

// Terminate sends SIGTERM to the tree and SIGKILL to whatever is still alive after the grace
// period. It blocks until none is left.
func Terminate(root int, grace time.Duration) {
	seenList := map[int]Proc{}
	look := func() (aliveIDs []Proc) {
		for _, p := range Tree(root) {
			seenList[p.PID] = p
		}
		for _, p := range List() {
			// A process already seen counts even if its parent has died; if it created a group
			// of its own, so do its members.
			if v, ok := seenList[p.PID]; ok && v.StartedAt == p.StartedAt && !p.Zombie {
				aliveIDs = append(aliveIDs, p)
			}
		}
		return aliveIDs
	}
	for _, p := range look() {
		_ = syscall.Kill(p.PID, syscall.SIGTERM)
	}
	limit := time.Now().Add(grace)
	pause := 10 * time.Millisecond
	for time.Now().Before(limit) {
		if len(look()) == 0 {
			return
		}
		time.Sleep(pause)
		pause = min(pause*2, 200*time.Millisecond)
	}
	for range 50 {
		aliveIDs := look()
		if len(aliveIDs) == 0 {
			return
		}
		for _, p := range aliveIDs {
			_ = syscall.Kill(p.PID, syscall.SIGKILL)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
