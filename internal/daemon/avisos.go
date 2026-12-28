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
type PanelNotice struct {
	ID       string `json:"id"`
	Kind     string `json:"tipo"`
	TextLine string `json:"texto"`
	Detail   string `json:"detalle,omitempty"`
	Peer     string `json:"equipo,omitempty"`  // clave
	Job      string `json:"trabajo,omitempty"` // equipo/número
	Order    string `json:"orden,omitempty"`   // para copiarla
	Union    string `json:"union,omitempty"`
}

// caida es un equipo que se perdió con trabajos de otros a medias.
type caida struct {
	desde time.Time
	de    string
	id    int
	mas   int
}

func rutaCerrados() string { return config.Path("avisos.json") }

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
	if err := config.WriteAtomic(rutaCerrados(), b, 0o600); err != nil {
		d.reg.Printf("no se pudieron guardar los avisos cerrados: %v", err)
	}
}

// seCae apunta lo que estaba haciendo un equipo para los demás. Con d.mu tomado.
func (d *Daemon) seCae(key string) {
	delete(d.actuando, key)
	c := caida{desde: time.Now()}
	for _, x := range d.lejos[key].estado.RunningJobs {
		if x.Origin == key {
			continue // lo lanzó él: no se sabe si sigue
		}
		if c.id == 0 || x.Origin == d.local.Key && c.de != d.local.Key {
			c.de, c.id = x.Origin, x.ID
		}
		c.mas++
	}
	if c.mas > 0 {
		d.caidas[key] = c
	}
}

func (d *Daemon) vuelve(key string) { delete(d.caidas, key) }

// avisosPanel son los que no ha cerrado nadie, el más grave primero. Cerrado, uno no vuelve
// por el mismo hecho: si depende de un estado, se olvida al verlo arreglado. Con d.mu tomado.
func (d *Daemon) avisosPanel(ms []MachineState) []PanelNotice {
	r := []PanelNotice{}
	before := len(d.cerrados)
	poner := func(a PanelNotice) {
		if !d.cerrados[a.ID] {
			r = append(r, a)
		}
	}
	segun := func(si bool, a PanelNotice) {
		if si {
			poner(a)
		} else {
			delete(d.cerrados, a.ID)
		}
	}
	for _, tipo := range []string{vincular.NoticeLinked, vincular.NoticeRequest, vincular.NoticeUnlinked} {
		for _, a := range d.avisos() {
			if a.Kind != tipo {
				continue
			}
			x := PanelNotice{ID: a.ID, Kind: tipo, Peer: a.Peer, Union: a.Union}
			switch tipo {
			case vincular.NoticeLinked:
				x.TextLine, x.Detail = "Este equipo se ha vinculado con "+a.Who, "Lo has pedido desde allí, con tu cuenta."
			case vincular.NoticeRequest:
				x.TextLine, x.Detail = a.Who+" quiere vincularse con este equipo", "Es de tu cuenta. Podría ejecutar trabajos aquí."
			case vincular.NoticeUnlinked:
				x.TextLine, x.Detail = "Han desvinculado este equipo", "Fue desde otro de los tuyos. Se queda solo, con sus ajustes."
			}
			poner(x)
		}
	}
	segun(d.errorConfig != "", PanelNotice{ID: "config", Kind: "config", TextLine: "config.toml tiene un error", Detail: "Siguen los ajustes que había. " + d.errorConfig})
	others, responden := 0, 0
	for _, m := range ms {
		if m.Yo {
			continue
		}
		others++
		if m.State != Down {
			responden++
		}
		if c, ok := d.caidas[m.Key]; ok && m.State == Down {
			texto, what, cual := " se desconectó a mitad de un trabajo", "", ""
			if c.mas > 1 {
				texto, what = fmt.Sprintf(" se desconectó a mitad de %d trabajos", c.mas), "trun relanza los tests y los builds. Un script, no."
			} else {
				what, cual = d.queFue(c, ms), fmt.Sprintf("%s/%d", c.de, c.id)
			}
			poner(PanelNotice{ID: fmt.Sprintf("caida:%s:%d", m.Key, c.desde.UnixMilli()), Kind: "caida", Peer: m.Key, TextLine: m.Name + texto,
				Detail: what, Job: cual})
		}
	}
	for _, m := range ms {
		if m.Yo || m.State == Down {
			continue
		}
		v := PanelNotice{ID: "version:" + m.Key, Kind: "version", Peer: m.Key, TextLine: m.Name + " tiene otra versión de trun", Detail: "No recibirá trabajos hasta que esté al día."}
		if f := d.fallosAct[m.Key]; f != "" {
			v.Detail = "No se pudo actualizar: " + f
		} else if d.actuando[m.Key] {
			v.Detail = "Actualizando. Se aplica cuando acabe lo que haya en marcha."
		}
		segun(m.State == OtherVersion, v)
	}
	if time.Since(d.arranque) > 20*time.Second || responden > 0 { // al arrancar aún no ha dado tiempo a conectar
		segun(others > 0 && responden == 0, PanelNotice{ID: "nadie", Kind: "nadie", TextLine: "Ningún otro equipo responde", Detail: "Todo corre en este hasta que vuelvan."})
	}
	for _, m := range ms {
		if !m.Yo && m.State != Down && m.Network != "" {
			segun(m.Network == red.Tailscale && m.Notice != "" && m.State != OtherVersion, PanelNotice{ID: "tailscale:" + m.Key, Kind: "tailscale", Peer: m.Key,
				TextLine: "Con " + m.Name + " se va por Tailscale", Detail: m.Notice})
		}
	}
	for _, m := range ms {
		if m.State != Down {
			quien, donde := m.Name, "ejecuta allí: "
			if m.Yo {
				quien, donde = "trun", "ejecuta aquí: "
			}
			segun(m.NoSession != "", PanelNotice{ID: "sesion:" + m.Key, Kind: "sesion", Peer: m.Key, TextLine: quien + " se para al cerrar la sesión",
				Detail: "Para que siga, " + donde + m.NoSession, Order: m.NoSession})
		}
	}
	if len(d.cerrados) != before {
		d.guardarCerrados()
	}
	return r
}

// queFue cuenta en qué ha quedado el trabajo que se cortó.
func (d *Daemon) queFue(c caida, ms []MachineState) string {
	for _, m := range ms {
		ls := m.LaunchedJobs
		if m.Yo {
			ls = d.lanzados()
		}
		for _, l := range ls {
			if l.De != c.de || l.ID != c.id {
				continue
			}
			for _, o := range ms {
				if o.Key == l.Peer && l.State != "en_cola" {
					return "trun lo ha relanzado en " + o.Name + "."
				}
			}
			return "trun lo relanza en cuanto haya sitio."
		}
	}
	return "Mira cómo acabó."
}

func (d *Daemon) cerrarAviso(id string) {
	if d.red != nil {
		d.red.DismissNotice(id)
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
