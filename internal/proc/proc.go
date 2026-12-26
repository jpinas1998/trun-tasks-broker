// Package proc localiza y termina árboles de procesos (RNF-08).
package proc

import (
	"slices"
	"syscall"
	"time"
)

type Proc struct {
	PID, PPID, PGID int
	Inicio          int64 // para no confundir un PID reutilizado
	Zombi           bool
}

// Inicio devuelve la marca de arranque de un proceso, o 0 si no existe.
func Inicio(pid int) int64 {
	for _, p := range Lista() {
		if p.PID == pid {
			return p.Inicio
		}
	}
	return 0
}

// Arbol devuelve el proceso, sus descendientes y los miembros de los grupos que
// estos lideran (así entran los nietos que ya quedaron huérfanos).
func Arbol(raiz int) []Proc {
	ps := Lista()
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
	return slices.DeleteFunc(ps, func(p Proc) bool { return !dentro[p.PID] || p.Zombi })
}

// Senal envía sig a todo el árbol.
func Senal(raiz int, sig syscall.Signal) {
	for _, p := range Arbol(raiz) {
		_ = syscall.Kill(p.PID, sig)
	}
}

// Terminar manda SIGTERM al árbol y SIGKILL a lo que siga vivo tras el margen.
// Bloquea hasta que no quede ninguno.
func Terminar(raiz int, margen time.Duration) {
	vistos := map[int]Proc{}
	mirar := func() (vivos []Proc) {
		for _, p := range Arbol(raiz) {
			vistos[p.PID] = p
		}
		for _, p := range Lista() {
			// Un proceso ya visto cuenta aunque su padre haya muerto; si creó un
			// grupo propio, también lo hacen sus miembros.
			if v, ok := vistos[p.PID]; ok && v.Inicio == p.Inicio && !p.Zombi {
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
