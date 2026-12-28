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
func Tree(raiz int) []Proc {
	ps := List()
	dentro := map[int]bool{raiz: true}
	grupos := map[int]bool{}
	if !slices.ContainsFunc(ps, func(p Proc) bool { return p.PID == raiz }) {
		grupos[raiz] = true // la raíz ya murió: quedan los de su grupo, si lo tenía
	}
	for cambio := true; cambio; {
		cambio = false
		for _, p := range ps {
			if p.PID == p.PGID && dentro[p.PID] {
				grupos[p.PGID] = true
			}
			if !dentro[p.PID] && p.PID > 1 && (dentro[p.PPID] || grupos[p.PGID]) {
				dentro[p.PID] = true
				cambio = true
			}
		}
	}
	return slices.DeleteFunc(ps, func(p Proc) bool { return !dentro[p.PID] || p.Zombie })
}

// Senal envía sig a todo el árbol.
func Signal(raiz int, sig syscall.Signal) {
	for _, p := range Tree(raiz) {
		_ = syscall.Kill(p.PID, sig)
	}
}

// Terminar manda SIGTERM al árbol y SIGKILL a lo que siga vivo tras el margen.
// Bloquea hasta que no quede ninguno.
func Terminate(raiz int, margen time.Duration) {
	vistos := map[int]Proc{}
	mirar := func() (vivos []Proc) {
		for _, p := range Tree(raiz) {
			vistos[p.PID] = p
		}
		for _, p := range List() {
			// Un proceso ya visto cuenta aunque su padre haya muerto; si creó un
			// grupo propio, también lo hacen sus miembros.
			if v, ok := vistos[p.PID]; ok && v.StartedAt == p.StartedAt && !p.Zombie {
				vivos = append(vivos, p)
			}
		}
		return vivos
	}
	for _, p := range mirar() {
		_ = syscall.Kill(p.PID, syscall.SIGTERM)
	}
	limite := time.Now().Add(margen)
	pausa := 10 * time.Millisecond
	for time.Now().Before(limite) {
		if len(mirar()) == 0 {
			return
		}
		time.Sleep(pausa)
		pausa = min(pausa*2, 200*time.Millisecond)
	}
	for range 50 {
		vivos := mirar()
		if len(vivos) == 0 {
			return
		}
		for _, p := range vivos {
			_ = syscall.Kill(p.PID, syscall.SIGKILL)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
