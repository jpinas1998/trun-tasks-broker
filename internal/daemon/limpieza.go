package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"trun/internal/config"
	"trun/internal/copia"
)

// limpiarCopias borra lo que ya no hace falta (R-15): las copias de otros equipos sin uso
// en work_ttl_days, y las de carpetas de aquí que ya no existen, donde estén. Devuelve
// cuántas ha quitado en este equipo.
func (d *Daemon) limpiarCopias(ctx context.Context) (n int) {
	d.limpiando.Lock()
	defer d.limpiando.Unlock()
	d.mu.Lock()
	max := time.Duration(d.dias[1]) * 24 * time.Hour
	d.mu.Unlock()

	// Las que otros han dejado aquí.
	for _, c := range copiasAqui() {
		st, err := os.Stat(c)
		almacen := config.Ruta("mirrors", filepath.Base(filepath.Dir(c)), filepath.Base(c)+".git")
		switch {
		case err != nil:
		case time.Since(st.ModTime()) > max:
			if d.quitarCopia(c) {
				n++
			}
		case usadoHoy(almacen):
			d.compactar(ctx, almacen, c)
		}
	}

	// Las de aquí, en este equipo y en los demás.
	for _, f := range copia.Fichas(config.Ruta("objetos")) {
		switch {
		case f.Sobra():
			if d.avisarSobra(f) {
				if err := f.Olvidar(); err != nil {
					d.reg.Printf("limpieza: %v", err)
				}
			}
		case time.Since(f.Usada) > max:
			_ = f.Olvidar() // allí caduca igual; si vuelve a hacer falta, va entera
		case usadoHoy(f.Almacen):
			d.compactar(ctx, f.Almacen, "")
		}
	}
	if n > 0 {
		d.reg.Printf("limpieza: %d copias borradas", n)
	}
	return n
}

func usadoHoy(almacen string) bool {
	st, err := os.Stat(filepath.Join(almacen, "refs", "trun"))
	return err == nil && time.Since(st.ModTime()) < 25*time.Hour
}

func (d *Daemon) compactar(ctx context.Context, almacen, carpeta string) {
	d.mu.Lock()
	ocupada := carpeta != "" && d.enUso(carpeta)
	d.mu.Unlock()
	if ocupada {
		return
	}
	if err := copia.Compactar(ctx, almacen); err != nil && ctx.Err() == nil {
		d.reg.Printf("limpieza de %s: %v", filepath.Base(almacen), err)
	}
}

// quitarCopia borra una copia de otro equipo, si no la usa nadie. Un trabajo que llegue
// entre medias la vuelve a recibir entera.
func (d *Daemon) quitarCopia(carpeta string) bool {
	d.mu.Lock()
	ocupada := d.enUso(carpeta)
	d.mu.Unlock()
	if ocupada {
		return false
	}
	almacen := config.Ruta("mirrors", filepath.Base(filepath.Dir(carpeta)), filepath.Base(carpeta)+".git")
	err := errors.Join(copia.Quitar(almacen), copia.Quitar(carpeta))
	_ = os.Remove(almacen + ".lock")
	if err != nil {
		d.reg.Printf("limpieza: %v", err)
	}
	return err == nil
}

// avisarSobra dice a los equipos que tienen copia de una carpeta borrada que la quiten.
// Es falso si alguno no se ha enterado: se vuelve a intentar mañana.
func (d *Daemon) avisarSobra(f copia.Ficha) bool {
	if d.red == nil {
		return false
	}
	todos := true
	for clave, nombre := range f.Copias {
		if d.red.Doc().Miembro(d.red.Yo(), clave) == nil {
			continue // ya no es del grupo: allí caduca
		}
		if d.red.Enviar(clave, "sobra", nombre) != nil {
			todos = false
		}
	}
	return todos
}

// sobra: otro equipo dice que una de sus copias ya no hace falta.
func (d *Daemon) sobra(clave, nombre string) {
	if nombre == "" || !filepath.IsLocal(nombre) || nombre != filepath.Base(nombre) {
		return
	}
	d.mu.Lock()
	suya := carpetaDe(d.nombre(clave), clave)
	d.mu.Unlock()
	d.limpiando.Lock()
	defer d.limpiando.Unlock()
	if c := config.Ruta("work", suya, nombre); esCarpeta(c) && d.quitarCopia(c) {
		d.reg.Printf("limpieza: %s ya no existe en %s", nombre, suya)
	}
}

func esCarpeta(r string) bool {
	st, err := os.Lstat(r)
	return err == nil && st.IsDir()
}
