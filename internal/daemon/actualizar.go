package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"trun/internal/canal"
	"trun/internal/config"
	"trun/internal/plan"
	"trun/internal/programas"
	"trun/internal/version"
	"trun/internal/vincular"
)

// oferta describe un programa que se va a mandar.
type oferta struct {
	Plataforma string `json:"plataforma"`
	Version    string `json:"version,omitempty"`
	Bytes      int64  `json:"bytes,omitempty"`
	Suma       string `json:"suma,omitempty"`
	Error      string `json:"error,omitempty"`
}

// darPrograma manda a otro equipo del grupo el programa de un sistema.
func (d *Daemon) darPrograma(e *canal.Enlace, c vincular.Cabecera) {
	defer e.Close()
	var o oferta
	if json.Unmarshal(c.Cuerpo, &o) != nil {
		return
	}
	b, err := programas.Leer(o.Plataforma)
	if err != nil {
		_ = e.Enviar(oferta{Error: err.Error()})
		return
	}
	o.Version, o.Bytes, o.Suma = version.Completa(), int64(len(b)), programas.Suma(b)
	if e.Enviar(o) != nil {
		return
	}
	v := e.Vivo()
	if _, err := v.Write(b); err == nil {
		_ = v.CerrarEscritura()
		_, _ = io.Copy(io.Discard, v) // espera a que el otro lo tenga
	}
}

func (d *Daemon) pedirPrograma(key, plataforma string) (b []byte, ver string, err error) {
	ctx, end := context.WithTimeout(context.Background(), 10*time.Minute)
	defer end()
	c, _ := json.Marshal(oferta{Plataforma: plataforma})
	e, err := d.red.Abrir(ctx, key, vincular.Cabecera{Tipo: "programa", Cuerpo: c})
	if err != nil {
		return nil, "", err
	}
	defer e.Close()
	var o oferta
	if err := e.Recibir(&o, canal.Silencio); err != nil {
		return nil, "", err
	}
	if o.Error != "" {
		return nil, "", errors.New(o.Error)
	}
	if o.Bytes <= 0 || o.Bytes > programas.Maximo {
		return nil, "", errors.New("el programa no tiene un tamaño creíble")
	}
	b = make([]byte, o.Bytes)
	if _, err := io.ReadFull(e.Vivo(), b); err != nil {
		return nil, "", err
	}
	if programas.Suma(b) != o.Suma {
		return nil, "", errors.New("el programa llegó dañado")
	}
	return b, o.Version, nil
}

// actualizar pone de acuerdo a este equipo y a otro: el más viejo toma el programa del
// más nuevo, nunca al revés (R-13).
func (d *Daemon) actualizar(key string) error {
	s := d.red.Situacion(key)
	switch {
	case key == d.red.Yo():
		return errors.New("elige otro equipo: este se actualiza desde uno más nuevo")
	case !s.Conectado:
		return errors.New("no está conectado")
	}
	switch version.Comparar(version.Completa(), s.Version) {
	case 0:
		return nil
	case 1:
		d.empiezaActualizar(key)
		if err := d.red.Enviar(key, "actualizate", nil); err != nil {
			d.falloActualizar(key, err.Error())
			return err
		}
		return nil
	}
	d.empiezaActualizar(key)
	go d.ponerseAlDia(key, false)
	return nil
}

func (d *Daemon) empiezaActualizar(key string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.fallosAct, key)
	d.actuando[key] = true
}

// falloActualizar recuerda por qué no se pudo poner de acuerdo con un equipo.
func (d *Daemon) falloActualizar(key, why string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.actuando, key)
	d.fallosAct[key] = why
	d.reg.Printf("no se pudo actualizar con %s: %s", d.nombre(key), why)
}

// ponerseAlDia toma el programa de un equipo más nuevo y se reinicia con él cuando
// termina lo que haya en marcha. Si se lo pidió él y no sale, se lo cuenta.
func (d *Daemon) ponerseAlDia(key string, pedido bool) {
	d.mu.Lock()
	con := d.renovando
	if con == "" {
		d.renovando = key
	}
	d.mu.Unlock()
	if con == key {
		return // ya está en ello, y contestará quien empezó
	}
	err := errors.New("ya se está actualizando con otro equipo")
	if con == "" {
		err = d.renovar(key)
		d.mu.Lock()
		d.renovando, d.plan.Closed = "", false
		d.evaluar()
		d.mu.Unlock()
	}
	if err != nil {
		d.falloActualizar(key, err.Error())
		if pedido {
			_ = d.red.Enviar(key, "no_actualizado", err.Error())
		}
	}
}

func (d *Daemon) renovar(key string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	nuevos, nueva := map[string][]byte{}, ""
	for _, p := range programas.Plataformas {
		b, v, err := d.pedirPrograma(key, p)
		if err != nil {
			if p == programas.Esta() {
				return err
			}
			continue // el otro no lo tiene: se queda el que haya
		}
		if version.Comparar(v, version.Completa()) <= 0 {
			return fmt.Errorf("su versión (%s) no es más nueva que esta (%s)", v, version.Completa())
		}
		nuevos[p], nueva = b, v
	}
	propio := nuevos[programas.Esta()]
	if propio == nil {
		return errors.New("no tiene el programa para este sistema")
	}
	// Desde ya no arranca nada nuevo: lo que espera en la cola sigue después.
	d.reg.Printf("actualización lista: se aplicará cuando termine lo que está en marcha")
	d.mu.Lock()
	d.plan.Closed = true
	d.mu.Unlock()
	// Lo que mandó un equipo que ya no está vinculado no se instala.
	echado := func() error {
		if d.red.Doc().Miembro(d.red.Yo(), key) == nil {
			return errors.New("ya no está vinculado")
		}
		return nil
	}
	for {
		if err := echado(); err != nil {
			return err
		}
		d.mu.Lock()
		// También lo que se lanzó aquí y corre en otro: sus conexiones pasan por este trund.
		libre := !slices.ContainsFunc(d.plan.Machines, func(m *plan.Machine) bool { return len(m.Running()) > 0 })
		d.mu.Unlock()
		if libre {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if err := echado(); err != nil {
		return err
	}
	if err := config.EscribirAtomico(exe, propio, 0o755); err != nil {
		return err
	}
	_ = programas.Guardar(nuevos, nueva)
	d.reg.Printf("programa actualizado: trund se reinicia con él")
	// Se sustituye a sí mismo: sirve igual como servicio o suelto, y los clientes que
	// esperan vuelven a pedir turno.
	var env []string
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "TRUN_JOB=") {
			env = append(env, v)
		}
	}
	return syscall.Exec(exe, []string{exe, "daemon"}, env)
}
