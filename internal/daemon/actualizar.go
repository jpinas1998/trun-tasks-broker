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
type offer struct {
	Platform string `json:"plataforma"`
	Version  string `json:"version,omitempty"`
	Bytes    int64  `json:"bytes,omitempty"`
	Sum      string `json:"suma,omitempty"`
	Error    string `json:"error,omitempty"`
}

// darPrograma manda a otro equipo del grupo el programa de un sistema.
func (d *Daemon) giveProgram(e *channel.Conn, c link.Header) {
	defer e.Close()
	var o offer
	if json.Unmarshal(c.Body, &o) != nil {
		return
	}
	b, err := programs.Load(o.Platform)
	if err != nil {
		_ = e.Send(offer{Error: err.Error()})
		return
	}
	o.Version, o.Bytes, o.Sum = version.Full(), int64(len(b)), programs.Sum(b)
	if e.Send(o) != nil {
		return
	}
	v := e.Live()
	if _, err := v.Write(b); err == nil {
		_ = v.EndWrite()
		_, _ = io.Copy(io.Discard, v) // espera a que el otro lo tenga
	}
}

func (d *Daemon) askProgram(key, platform string) (b []byte, show string, err error) {
	ctx, end := context.WithTimeout(context.Background(), 10*time.Minute)
	defer end()
	c, _ := json.Marshal(offer{Platform: platform})
	e, err := d.network.Open(ctx, key, link.Header{Kind: "programa", Body: c})
	if err != nil {
		return nil, "", err
	}
	defer e.Close()
	var o offer
	if err := e.Receive(&o, channel.Silence); err != nil {
		return nil, "", err
	}
	if o.Error != "" {
		return nil, "", errors.New(o.Error)
	}
	if o.Bytes <= 0 || o.Bytes > programs.Maximum {
		return nil, "", errors.New("el programa no tiene un tamaño creíble")
	}
	b = make([]byte, o.Bytes)
	if _, err := io.ReadFull(e.Live(), b); err != nil {
		return nil, "", err
	}
	if programs.Sum(b) != o.Sum {
		return nil, "", errors.New("el programa llegó dañado")
	}
	return b, o.Version, nil
}

// actualizar pone de acuerdo a este equipo y a otro: el más viejo toma el programa del
// más nuevo, nunca al revés (R-13).
func (d *Daemon) update(key string) error {
	s := d.network.Situation(key)
	switch {
	case key == d.network.Yo():
		return errors.New("elige otro equipo: este se actualiza desde uno más nuevo")
	case !s.Connected:
		return errors.New("no está conectado")
	}
	switch version.Compare(version.Full(), s.Version) {
	case 0:
		return nil
	case 1:
		d.beginsUpdate(key)
		if err := d.network.Send(key, "actualizate", nil); err != nil {
			d.updateFailed(key, err.Error())
			return err
		}
		return nil
	}
	d.beginsUpdate(key)
	go d.catchUp(key, false)
	return nil
}

func (d *Daemon) beginsUpdate(key string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.updateFailures, key)
	d.updating[key] = true
}

// falloActualizar recuerda por qué no se pudo poner de acuerdo con un equipo.
func (d *Daemon) updateFailed(key, why string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.updating, key)
	d.updateFailures[key] = why
	d.reg.Printf("no se pudo actualizar con %s: %s", d.name(key), why)
}

// ponerseAlDia toma el programa de un equipo más nuevo y se reinicia con él cuando
// termina lo que haya en marcha. Si se lo pidió él y no sale, se lo cuenta.
func (d *Daemon) catchUp(key string, request bool) {
	d.mu.Lock()
	con := d.renewing
	if con == "" {
		d.renewing = key
	}
	d.mu.Unlock()
	if con == key {
		return // ya está en ello, y contestará quien empezó
	}
	err := errors.New("ya se está actualizando con otro equipo")
	if con == "" {
		err = d.renew(key)
		d.mu.Lock()
		d.renewing, d.plan.Closed = "", false
		d.evaluate()
		d.mu.Unlock()
	}
	if err != nil {
		d.updateFailed(key, err.Error())
		if request {
			_ = d.network.Send(key, "no_actualizado", err.Error())
		}
	}
}

func (d *Daemon) renew(key string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	newOnes, newer := map[string][]byte{}, ""
	for _, p := range programs.Platforms {
		b, v, err := d.askProgram(key, p)
		if err != nil {
			if p == programs.Is() {
				return err
			}
			continue // el otro no lo tiene: se queda el que haya
		}
		if version.Compare(v, version.Full()) <= 0 {
			return fmt.Errorf("su versión (%s) no es más nueva que esta (%s)", v, version.Full())
		}
		newOnes[p], newer = b, v
	}
	ownBinary := newOnes[programs.Is()]
	if ownBinary == nil {
		return errors.New("no tiene el programa para este sistema")
	}
	// Desde ya no arranca nada nuevo: lo que espera en la cola sigue después.
	d.reg.Printf("actualización lista: se aplicará cuando termine lo que está en marcha")
	d.mu.Lock()
	d.plan.Closed = true
	d.mu.Unlock()
	// Lo que mandó un equipo que ya no está vinculado no se instala.
	expelled := func() error {
		if d.network.Doc().Member(d.network.Yo(), key) == nil {
			return errors.New("ya no está vinculado")
		}
		return nil
	}
	for {
		if err := expelled(); err != nil {
			return err
		}
		d.mu.Lock()
		// También lo que se lanzó aquí y corre en otro: sus conexiones pasan por este trund.
		freePort := !slices.ContainsFunc(d.plan.Machines, func(m *plan.Machine) bool { return len(m.Running()) > 0 })
		d.mu.Unlock()
		if freePort {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if err := expelled(); err != nil {
		return err
	}
	if err := config.WriteAtomic(exe, ownBinary, 0o755); err != nil {
		return err
	}
	_ = programs.Save(newOnes, newer)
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
