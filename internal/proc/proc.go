// Package proc localiza y termina árboles de procesos (RNF-08).
package proc

import (
	"slices"
	"syscall"
	"time"
)

type Proc struct {
	PID, PPID, PGID int
	StartedAt       int64 // para no confundir un PID reutilizado
	Zombie          bool
}

// Inicio devuelve la marca de arranque de un proceso, o 0 si no existe.
func StartedAt(pid int) int64 {
	for _, p := range List() {
		if p.PID == pid {
			return p.StartedAt
		}
	}
	return 0
}

// Arbol devuelve el proceso, sus descendientes y los miembros de los grupos que
// estos lideran (así entran los nietos que ya quedaron huérfanos).
func Tree(root int) []Proc {
	ps := List()
	inside := map[int]bool{root: true}
	groups := map[int]bool{}
	if !slices.ContainsFunc(ps, func(p Proc) bool { return p.PID == root }) {
		groups[root] = true // la raíz ya murió: quedan los de su grupo, si lo tenía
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

// Senal envía sig a todo el árbol.
func Signal(root int, sig syscall.Signal) {
	for _, p := range Tree(root) {
		_ = syscall.Kill(p.PID, sig)
	}
}

// Terminar manda SIGTERM al árbol y SIGKILL a lo que siga vivo tras el margen.
// Bloquea hasta que no quede ninguno.
func Terminate(root int, grace time.Duration) {
	seenList := map[int]Proc{}
	look := func() (aliveIDs []Proc) {
		for _, p := range Tree(root) {
			seenList[p.PID] = p
		}
		for _, p := range List() {
			// Un proceso ya visto cuenta aunque su padre haya muerto; si creó un
			// grupo propio, también lo hacen sus miembros.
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
