package daemon

import (
	"encoding/json"
	"os"
	"time"

	"trun/internal/config"
	"trun/internal/historial"
)

// Este fichero lleva a cada equipo lo que los demás han terminado y lo último que se supo
// de los que no están (0004, R-3).

const digestBatch = 200

// Un equipo dice «hay terminados» y los demás le piden desde el último que tienen: así da
// lo mismo cuántos se pierdan por el camino.
type digests struct {
	Jobs []history.Job `json:"trabajos"`
	More bool          `json:"mas,omitempty"`
}

// anunciar avisa a los demás de que hay un trabajo más en el historial. Sin d.mu.
func (d *Daemon) announce() {
	if d.network == nil || d.hist == nil {
		return
	}
	for _, m := range d.network.Doc().Members(d.network.Yo()) {
		if m.Key != d.network.Yo() {
			_ = d.network.Send(m.Key, "terminados", nil)
		}
	}
}

func (d *Daemon) askDigests(key string) {
	if d.hist != nil {
		_ = d.network.Send(key, "dame", d.hist.TurnOf(key))
	}
}

func (d *Daemon) giveDigests(key string, turn int64) {
	if d.hist == nil {
		return
	}
	ts, err := d.hist.ClosedSince(turn, d.keepsSince(), digestBatch)
	if err != nil || len(ts) == 0 {
		return
	}
	_ = d.network.Send(key, "resumenes", digests{ts, len(ts) == digestBatch})
}

// guardaDesde: lo que gasta más CPU se mira en 7 días, aunque la salida se borre antes.
func (d *Daemon) keepsSince() time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	return time.Now().AddDate(0, 0, -max(7, d.days[0]))
}

func (d *Daemon) digestsArrive(key string, r digests) {
	d.mu.Lock()
	skew := time.Duration(0)
	if l := d.remotePeers[key]; l != nil {
		skew = l.skew
	}
	d.mu.Unlock()
	if skew != 0 { // su reloj no va con el de aquí
		for i := range r.Jobs {
			t := &r.Jobs[i]
			t.QueuedAt, t.StartedAt, t.End = t.QueuedAt.Add(skew), t.StartedAt.Add(skew), t.End.Add(skew)
		}
	}
	if err := d.hist.Receive(key, r.Jobs); err != nil {
		d.reg.Printf("no se pudo guardar lo que han terminado los demás: %v", err)
		return
	}
	d.mu.Lock()
	d.finishedJobs++
	d.mu.Unlock()
	if r.More {
		d.askDigests(key)
	}
}

// saleDelGrupo: a este equipo lo han desvinculado, o ha salido él. Los demás conservan sus
// resúmenes, y él borra los de ellos (R-23).
func (d *Daemon) leavesGroup() {
	if d.hist != nil {
		if err := d.hist.ForgetPeers(); err != nil {
			d.reg.Printf("no se pudo borrar el historial de los demás: %v", err)
		}
	}
	d.mu.Lock()
	d.finishedJobs++
	d.mu.Unlock()
}

// Lo último que se supo de cada equipo, por si trund se reinicia con alguno sin conexión.

type seenOne struct {
	State MachineState `json:"estado"`
	Since int64        `json:"desde"`
}

func seenPath() string { return config.Path("equipos.json") }

func (d *Daemon) readSeen() {
	var vs map[string]seenOne
	if b, err := os.ReadFile(seenPath()); err != nil || json.Unmarshal(b, &vs) != nil {
		return
	}
	for k, v := range vs {
		d.remotePeers[k] = &remotePeer{state: v.State, since: time.UnixMilli(v.Since)}
	}
}

// guardarVistos con d.mu tomado.
func (d *Daemon) saveSeen() {
	if d.network == nil {
		return
	}
	vs := map[string]seenOne{}
	for k, l := range d.remotePeers {
		v := seenOne{l.state, l.since.UnixMilli()}
		if l.since.IsZero() {
			v.Since = time.Now().UnixMilli()
		}
		v.State.LaunchedJobs, v.State.RunningJobs = nil, nil
		vs[k] = v
	}
	b, _ := json.Marshal(vs)
	if err := config.WriteAtomic(seenPath(), b, 0o600); err != nil {
		d.reg.Printf("no se pudo guardar lo último que se sabe de los demás: %v", err)
	}
}

// lanzados son los trabajos de este equipo que están en cola o en marcha. Con d.mu tomado.
func (d *Daemon) launched() []Launched {
	r := []Launched{}
	one := func(t *job) Launched {
		x := t.reg
		return Launched{De: d.local.Key, ID: x.ID, Project: x.Project, Loose: x.Loose, Repo: x.Repo, Worktree: x.Worktree, Runner: x.Runner, CommandLine: x.Digest().CmdOriginal,
			Origin: x.Origin, State: x.State, Peer: x.Key, Cores: x.CoresGranted, QueuedAt: x.QueuedAt, StartedAt: x.StartedAt}
	}
	for _, t := range d.jobs {
		if t.plan.Granted > 0 && !t.plan.Reserving {
			r = append(r, one(t))
		}
	}
	for i, p := range d.plan.Queue {
		l := one(d.jobs[p.ID])
		l.State, l.Peer, l.Cores, l.Position, l.Reason, l.StartedAt = "en_cola", "", 0, i+1, p.Reason, time.Time{}
		r = append(r, l)
	}
	return r
}

// apuntarCPU guarda la media de cada minuto de la última hora. Con d.mu tomado.
func (d *Daemon) noteCPU(c float64, now time.Time) {
	const minutes = 60
	h := &d.hour
	if m := now.Unix() / 60; m != h.minute {
		if h.n > 0 {
			h.halves = append(h.halves, int(h.sum/float64(h.n)+0.5))
			for i := h.minute + 1; i < m && len(h.halves) < 2*minutes; i++ { // el equipo estuvo dormido
				h.halves = append(h.halves, -1)
			}
			h.halves = h.halves[max(0, len(h.halves)-minutes):]
		}
		h.minute, h.sum, h.n = m, 0, 0
	}
	h.sum += c
	h.n++
}

type cpuHour struct {
	halves []int
	minute int64
	sum    float64
	n      int
}

// ponerExtras añade lo que solo usa el panel. Con d.mu tomado.
func (d *Daemon) setExtras(e *MachineState) {
	e.LaunchedJobs, e.CPUHour, e.Cleanup, e.Claude, e.Startup, e.NoSession = d.launched(), d.hour.halves, d.cleanup, d.claude, d.starts, d.noSession
	e.RAM, e.RAMUsed = float64(d.ram[0]>>20)/1024, float64(d.ram[1]>>20)/1024
	e.Clock = time.Now().UnixMilli()
}
