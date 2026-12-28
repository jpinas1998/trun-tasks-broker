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
type drop struct {
	since time.Time
	de    string
	id    int
	more  int
}

func dismissedPath() string { return config.Path("avisos.json") }

func (d *Daemon) readDismissed() {
	d.dismissed = map[string]bool{}
	var ids []string
	if b, err := os.ReadFile(dismissedPath()); err == nil && json.Unmarshal(b, &ids) == nil {
		for _, i := range ids {
			d.dismissed[i] = true
		}
	}
}

// guardarCerrados con d.mu tomado.
func (d *Daemon) saveDismissed() {
	b, _ := json.Marshal(slices.Sorted(maps.Keys(d.dismissed)))
	if err := config.WriteAtomic(dismissedPath(), b, 0o600); err != nil {
		d.reg.Printf("no se pudieron guardar los avisos cerrados: %v", err)
	}
}

// seCae apunta lo que estaba haciendo un equipo para los demás. Con d.mu tomado.
func (d *Daemon) itDrops(key string) {
	delete(d.updating, key)
	c := drop{since: time.Now()}
	for _, x := range d.remotePeers[key].state.RunningJobs {
		if x.Origin == key {
			continue // lo lanzó él: no se sabe si sigue
		}
		if c.id == 0 || x.Origin == d.local.Key && c.de != d.local.Key {
			c.de, c.id = x.Origin, x.ID
		}
		c.more++
	}
	if c.more > 0 {
		d.downPeers[key] = c
	}
}

func (d *Daemon) comesBack(key string) { delete(d.downPeers, key) }

// avisosPanel son los que no ha cerrado nadie, el más grave primero. Cerrado, uno no vuelve
// por el mismo hecho: si depende de un estado, se olvida al verlo arreglado. Con d.mu tomado.
func (d *Daemon) panelNotices(ms []MachineState) []PanelNotice {
	r := []PanelNotice{}
	before := len(d.dismissed)
	putInto := func(a PanelNotice) {
		if !d.dismissed[a.ID] {
			r = append(r, a)
		}
	}
	dependingOn := func(si bool, a PanelNotice) {
		if si {
			putInto(a)
		} else {
			delete(d.dismissed, a.ID)
		}
	}
	for _, kind := range []string{link.NoticeLinked, link.NoticeRequest, link.NoticeUnlinked} {
		for _, a := range d.notices() {
			if a.Kind != kind {
				continue
			}
			x := PanelNotice{ID: a.ID, Kind: kind, Peer: a.Peer, Union: a.Union}
			switch kind {
			case link.NoticeLinked:
				x.TextLine, x.Detail = "Este equipo se ha vinculado con "+a.Who, "Lo has pedido desde allí, con tu cuenta."
			case link.NoticeRequest:
				x.TextLine, x.Detail = a.Who+" quiere vincularse con este equipo", "Es de tu cuenta. Podría ejecutar trabajos aquí."
			case link.NoticeUnlinked:
				x.TextLine, x.Detail = "Han desvinculado este equipo", "Fue desde otro de los tuyos. Se queda solo, con sus ajustes."
			}
			putInto(x)
		}
	}
	dependingOn(d.configError != "", PanelNotice{ID: "config", Kind: "config", TextLine: "config.toml tiene un error", Detail: "Siguen los ajustes que había. " + d.configError})
	others, respond := 0, 0
	for _, m := range ms {
		if m.Yo {
			continue
		}
		others++
		if m.State != Down {
			respond++
		}
		if c, ok := d.downPeers[m.Key]; ok && m.State == Down {
			text, what, which := " se desconectó a mitad de un trabajo", "", ""
			if c.more > 1 {
				text, what = fmt.Sprintf(" se desconectó a mitad de %d trabajos", c.more), "trun relanza los tests y los builds. Un script, no."
			} else {
				what, which = d.whatWas(c, ms), fmt.Sprintf("%s/%d", c.de, c.id)
			}
			putInto(PanelNotice{ID: fmt.Sprintf("caida:%s:%d", m.Key, c.since.UnixMilli()), Kind: "caida", Peer: m.Key, TextLine: m.Name + text,
				Detail: what, Job: which})
		}
	}
	for _, m := range ms {
		if m.Yo || m.State == Down {
			continue
		}
		v := PanelNotice{ID: "version:" + m.Key, Kind: "version", Peer: m.Key, TextLine: m.Name + " tiene otra versión de trun", Detail: "No recibirá trabajos hasta que esté al día."}
		if f := d.updateFailures[m.Key]; f != "" {
			v.Detail = "No se pudo actualizar: " + f
		} else if d.updating[m.Key] {
			v.Detail = "Actualizando. Se aplica cuando acabe lo que haya en marcha."
		}
		dependingOn(m.State == OtherVersion, v)
	}
	if time.Since(d.startup) > 20*time.Second || respond > 0 { // al arrancar aún no ha dado tiempo a conectar
		dependingOn(others > 0 && respond == 0, PanelNotice{ID: "nadie", Kind: "nadie", TextLine: "Ningún otro equipo responde", Detail: "Todo corre en este hasta que vuelvan."})
	}
	for _, m := range ms {
		if !m.Yo && m.State != Down && m.Network != "" {
			dependingOn(m.Network == network.Tailscale && m.Notice != "" && m.State != OtherVersion, PanelNotice{ID: "tailscale:" + m.Key, Kind: "tailscale", Peer: m.Key,
				TextLine: "Con " + m.Name + " se va por Tailscale", Detail: m.Notice})
		}
	}
	for _, m := range ms {
		if m.State != Down {
			who, where := m.Name, "ejecuta allí: "
			if m.Yo {
				who, where = "trun", "ejecuta aquí: "
			}
			dependingOn(m.NoSession != "", PanelNotice{ID: "sesion:" + m.Key, Kind: "sesion", Peer: m.Key, TextLine: who + " se para al cerrar la sesión",
				Detail: "Para que siga, " + where + m.NoSession, Order: m.NoSession})
		}
	}
	if len(d.dismissed) != before {
		d.saveDismissed()
	}
	return r
}

// queFue cuenta en qué ha quedado el trabajo que se cortó.
func (d *Daemon) whatWas(c drop, ms []MachineState) string {
	for _, m := range ms {
		ls := m.LaunchedJobs
		if m.Yo {
			ls = d.launched()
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

func (d *Daemon) dismissNotice(id string) {
	if d.network != nil {
		d.network.DismissNotice(id)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.dismissed[id] = true
	d.saveDismissed()
}

func random() string { return rand.Text() }

// primeras guarda solo el principio de lo que se escribe.
type firstOnes struct {
	w interface{ WriteString(string) (int, error) }
}

func (p *firstOnes) Write(b []byte) (int, error) {
	if x, ok := p.w.(interface{ Len() int }); !ok || x.Len() < 2000 {
		_, _ = p.w.WriteString(string(b))
	}
	return len(b), nil
}
