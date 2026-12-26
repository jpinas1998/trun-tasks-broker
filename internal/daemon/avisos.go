package daemon

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"time"

	"trun/internal/config"
	"trun/internal/red"
	"trun/internal/vincular"
)

// AvisoPanel es lo que sale arriba del panel, de uno en uno (0004, R-18).
type AvisoPanel struct {
	ID      string `json:"id"`
	Tipo    string `json:"tipo"`
	Texto   string `json:"texto"`
	Detalle string `json:"detalle,omitempty"`
	Equipo  string `json:"equipo,omitempty"`  // clave
	Trabajo string `json:"trabajo,omitempty"` // equipo/número
	Orden   string `json:"orden,omitempty"`   // para copiarla
	Union   string `json:"union,omitempty"`
}

// caida es un equipo que se perdió con trabajos de otros a medias.
type caida struct {
	desde time.Time
	de    string
	id    int
	mas   int
}

func rutaCerrados() string { return config.Ruta("avisos.json") }

func (d *Daemon) leerCerrados() {
	d.cerrados = map[string]bool{}
	var ids []string
	if b, err := os.ReadFile(rutaCerrados()); err == nil && json.Unmarshal(b, &ids) == nil {
		for _, i := range ids {
			d.cerrados[i] = true
		}
	}
}

// guardarCerrados con d.mu tomado.
func (d *Daemon) guardarCerrados() {
	b, _ := json.Marshal(slices.Sorted(maps.Keys(d.cerrados)))
	if err := config.EscribirAtomico(rutaCerrados(), b, 0o600); err != nil {
		d.reg.Printf("no se pudieron guardar los avisos cerrados: %v", err)
	}
}

// seCae apunta lo que estaba haciendo un equipo para los demás. Con d.mu tomado.
func (d *Daemon) seCae(clave string) {
	delete(d.actuando, clave)
	c := caida{desde: time.Now()}
	for _, x := range d.lejos[clave].estado.Corren {
		if x.Origen == clave {
			continue // lo lanzó él: no se sabe si sigue
		}
		if c.id == 0 || x.Origen == d.local.Clave && c.de != d.local.Clave {
			c.de, c.id = x.Origen, x.ID
		}
		c.mas++
	}
	if c.mas > 0 {
		d.caidas[clave] = c
	}
}

func (d *Daemon) vuelve(clave string) { delete(d.caidas, clave) }

// avisosPanel son los que no ha cerrado nadie, el más grave primero. Cerrado, uno no vuelve
// por el mismo hecho: si depende de un estado, se olvida al verlo arreglado. Con d.mu tomado.
func (d *Daemon) avisosPanel(ms []EstadoMaquina) []AvisoPanel {
	r := []AvisoPanel{}
	antes := len(d.cerrados)
	poner := func(a AvisoPanel) {
		if !d.cerrados[a.ID] {
			r = append(r, a)
		}
	}
	segun := func(si bool, a AvisoPanel) {
		if si {
			poner(a)
		} else {
			delete(d.cerrados, a.ID)
		}
	}
	for _, tipo := range []string{vincular.AvisoVinculado, vincular.AvisoSolicitud, vincular.AvisoDesvinculado} {
		for _, a := range d.avisos() {
			if a.Tipo != tipo {
				continue
			}
			x := AvisoPanel{ID: a.ID, Tipo: tipo, Equipo: a.Equipo, Union: a.Union}
			switch tipo {
			case vincular.AvisoVinculado:
				x.Texto, x.Detalle = "Este equipo se ha vinculado con "+a.Quien, "Lo has pedido desde allí, con tu cuenta."
			case vincular.AvisoSolicitud:
				x.Texto, x.Detalle = a.Quien+" quiere vincularse con este equipo", "Es de tu cuenta. Podría ejecutar trabajos aquí."
			case vincular.AvisoDesvinculado:
				x.Texto, x.Detalle = "Han desvinculado este equipo", "Fue desde otro de los tuyos. Se queda solo, con sus ajustes."
			}
			poner(x)
		}
	}
	segun(d.errorConfig != "", AvisoPanel{ID: "config", Tipo: "config", Texto: "config.toml tiene un error", Detalle: "Siguen los ajustes que había. " + d.errorConfig})
	otros, responden := 0, 0
	for _, m := range ms {
		if m.Yo {
			continue
		}
		otros++
		if m.Estado != Caida {
			responden++
		}
		if c, ok := d.caidas[m.Clave]; ok && m.Estado == Caida {
			texto, que, cual := " se desconectó a mitad de un trabajo", "", ""
			if c.mas > 1 {
				texto, que = fmt.Sprintf(" se desconectó a mitad de %d trabajos", c.mas), "trun relanza los tests y los builds. Un script, no."
			} else {
				que, cual = d.queFue(c, ms), fmt.Sprintf("%s/%d", c.de, c.id)
			}
			poner(AvisoPanel{ID: fmt.Sprintf("caida:%s:%d", m.Clave, c.desde.UnixMilli()), Tipo: "caida", Equipo: m.Clave, Texto: m.Nombre + texto,
				Detalle: que, Trabajo: cual})
		}
	}
	for _, m := range ms {
		if m.Yo || m.Estado == Caida {
			continue
		}
		v := AvisoPanel{ID: "version:" + m.Clave, Tipo: "version", Equipo: m.Clave, Texto: m.Nombre + " tiene otra versión de trun", Detalle: "No recibirá trabajos hasta que esté al día."}
		if f := d.fallosAct[m.Clave]; f != "" {
			v.Detalle = "No se pudo actualizar: " + f
		} else if d.actuando[m.Clave] {
			v.Detalle = "Actualizando. Se aplica cuando acabe lo que haya en marcha."
		}
		segun(m.Estado == OtraVersion, v)
	}
	if time.Since(d.arranque) > 20*time.Second || responden > 0 { // al arrancar aún no ha dado tiempo a conectar
		segun(otros > 0 && responden == 0, AvisoPanel{ID: "nadie", Tipo: "nadie", Texto: "Ningún otro equipo responde", Detalle: "Todo corre en este hasta que vuelvan."})
	}
	for _, m := range ms {
		if !m.Yo && m.Estado != Caida && m.Red != "" {
			segun(m.Red == red.Tailscale && m.Aviso != "" && m.Estado != OtraVersion, AvisoPanel{ID: "tailscale:" + m.Clave, Tipo: "tailscale", Equipo: m.Clave,
				Texto: "Con " + m.Nombre + " se va por Tailscale", Detalle: m.Aviso})
		}
	}
	for _, m := range ms {
		if m.Estado != Caida {
			quien, donde := m.Nombre, "ejecuta allí: "
			if m.Yo {
				quien, donde = "trun", "ejecuta aquí: "
			}
			segun(m.SinSesion != "", AvisoPanel{ID: "sesion:" + m.Clave, Tipo: "sesion", Equipo: m.Clave, Texto: quien + " se para al cerrar la sesión",
				Detalle: "Para que siga, " + donde + m.SinSesion, Orden: m.SinSesion})
		}
	}
	if len(d.cerrados) != antes {
		d.guardarCerrados()
	}
	return r
}

// queFue cuenta en qué ha quedado el trabajo que se cortó.
func (d *Daemon) queFue(c caida, ms []EstadoMaquina) string {
	for _, m := range ms {
		ls := m.Lanzados
		if m.Yo {
			ls = d.lanzados()
		}
		for _, l := range ls {
			if l.De != c.de || l.ID != c.id {
				continue
			}
			for _, o := range ms {
				if o.Clave == l.Equipo && l.Estado != "en_cola" {
					return "trun lo ha relanzado en " + o.Nombre + "."
				}
			}
			return "trun lo relanza en cuanto haya sitio."
		}
	}
	return "Mira cómo acabó."
}

func (d *Daemon) cerrarAviso(id string) {
	if d.red != nil {
		d.red.CerrarAviso(id)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cerrados[id] = true
	d.guardarCerrados()
}

func azar() string { return rand.Text() }

// primeras guarda solo el principio de lo que se escribe.
type primeras struct {
	w interface{ WriteString(string) (int, error) }
}

func (p *primeras) Write(b []byte) (int, error) {
	if x, ok := p.w.(interface{ Len() int }); !ok || x.Len() < 2000 {
		_, _ = p.w.WriteString(string(b))
	}
	return len(b), nil
}
