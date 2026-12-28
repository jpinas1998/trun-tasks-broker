package daemon

import (
	"context"
	"encoding/json"
	"io"
	"time"

	"trun/internal/grupo"
	"trun/internal/plan"
	"trun/internal/sistema"
	"trun/internal/vincular"
)

const (
	roomDeadline = 5 * time.Second // lo que se tarda como mucho en llegar al otro equipo
	roomWait     = 5 * time.Second // lo que el otro puede retener la petición si solo falta la separación
	noAsk        = 3 * time.Second // a uno que ha dicho que no
	noCall       = 10 * time.Second
)

// pideSitio y daSitio son la petición de núcleos a otro equipo (R-6). La conexión en la
// que se hace es la reserva: dura lo que dure, y por ella va después el trabajo.
type asksRoom struct {
	Request    *Request   `json:"pedido"`
	RunningJob RunningJob `json:"corre"`
	Alive      []int      `json:"vivos,omitempty"` // los que ya tiene allí; los demás están terminando
}

type givesRoom struct {
	Cores    int       `json:"nucleos"`
	Reason   string    `json:"motivo,omitempty"`
	Waits    bool      `json:"espera,omitempty"` // solo falta la pausa entre dos trabajos
	Limit    string    `json:"limite,omitempty"`
	FirstRun *FirstRun `json:"estreno,omitempty"`

	Cause plan.Wait   `json:"cause,omitzero"` // why not (0005, R-4)
	Held  []plan.Wait `json:"held,omitempty"` // how long the request was held, by cause
}

// seenFrom names the jobs in an answer as this machine does: the other one leaves out the
// owner of its own jobs, and here that means the ones launched here.
func seenFrom(yo, other string, w plan.Wait) plan.Wait {
	switch {
	case w.ID == 0:
	case w.From == "":
		w.From = other
	case w.From == yo:
		w.From = ""
	}
	return w
}

// reservar pide sitio al equipo que ha elegido el planificador. Sin d.mu.
func (d *Daemon) reserve(t *job, key string) {
	d.mu.Lock()
	p, id := *t.request, t.reg.ID
	p.Folder = d.network.Yo() + ":" + p.Folder // la misma ruta en dos equipos son dos carpetas
	x := asksRoom{Request: &p, RunningJob: RunningJob{ID: id, Project: p.Project, Folder: p.Folder, Repo: t.reg.Repo, Worktree: t.reg.Worktree,
		Runner: t.reg.Runner, CommandLine: t.reg.CmdOriginal}}
	for n, o := range d.jobs {
		if n != id && o.plan.Machine == key && (o.alive != nil || o.plan.Reserving) {
			x.Alive = append(x.Alive, n)
		}
	}
	b, _ := json.Marshal(x)
	d.mu.Unlock()

	ctx, end := context.WithTimeout(context.Background(), roomDeadline)
	defer end()
	e, err := d.network.Open(ctx, key, link.Header{Kind: "trabajo", Body: b})
	var r givesRoom
	if err == nil {
		err = e.Receive(&r, roomDeadline+roomWait)
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	r.Cause = seenFrom(d.local.Key, key, r.Cause)
	for i := range r.Held {
		r.Held[i] = seenFrom(d.local.Key, key, r.Held[i])
	}
	m := d.plan.Machine(key)
	if d.jobs[id] != t || !t.plan.Reserving || t.plan.Machine != key || m == nil || err != nil || r.Cores < 1 {
		if e != nil {
			e.Close()
		}
		if d.jobs[id] != t || !t.plan.Reserving || t.plan.Machine != key {
			return // se canceló mientras
		}
		name := key
		if m != nil {
			name = m.Name
		}
		until, reason := now.Add(noAsk), name+" no puede ahora: "+r.Reason
		switch {
		case err != nil:
			until, reason = now.Add(noCall), name+" no contesta"
			d.reg.Printf("#%d: %s no contesta: %v", id, name, err)
		case r.Waits:
			until = now // se le espera: el orden no cambia por la pausa entre dos trabajos (R-2)
		}
		d.plan.Refuse(t.plan, plan.Refusal{Reason: reason, Cause: r.Cause, Held: r.Held, Until: until}, now)
		d.evaluate()
		return
	}
	d.plan.Confirm(t.plan, r.Cores, r.Held, now)
	t.alive = e.Live()
	d.admit(t, m, system.Limit{TextLine: r.Limit}, e.Network, r.FirstRun)
	d.evaluate()
}

// admitir se lo dice a quien lo lanzó. Con d.mu tomado.
func (d *Daemon) admit(t *job, m *plan.Machine, lim system.Limit, network string, firstRun *FirstRun) {
	p, now := t.plan, time.Now()
	t.reg.Machine, t.reg.Key, t.reg.Network, t.reg.CoresGranted, t.reg.OSLimit = m.Name, m.Key, network, p.Granted, lim.TextLine
	t.reg.State, t.reg.StartedAt = "ejecutando", now
	d.reg.Printf("#%d admitido en %s con %d de %d núcleos pedidos, %s, tras %s: %s [%s@%s %s]", p.ID, m.Name, p.Granted, p.Requested,
		lim.TextLine, now.Sub(p.QueuedAt).Round(time.Millisecond), p.Assigned, t.reg.Repo, t.reg.Worktree, t.reg.Runner)
	t.cx.send(Msg{T: "admit", ID: p.ID, Machine: m.Name, Key: m.Key, Away: !m.Yo, Network: network, Cores: p.Granted, Reason: p.Assigned,
		CPU: m.CPU, Limit: &lim, Notice: p.Notice, Last: p.Last, Before: p.Before, FirstRun: firstRun, Notices: d.notices(), NotHere: p.Missing(d.local)})
	d.tellOthers()
}

// tunel lleva los bytes entre el cliente y el equipo que ejecuta. No los mira.
func (d *Daemon) tunnel(c *connection, id int) {
	d.mu.Lock()
	t := d.jobs[id]
	if t == nil || t.alive == nil {
		d.mu.Unlock()
		c.send(Msg{T: "error", Code: "LEASE_EXPIRED", Error: "la reserva ya no está"})
		return
	}
	v := t.alive
	d.mu.Unlock()
	c.send(Msg{T: "ok"})
	_ = c.SetWriteDeadline(time.Time{}) // un cliente parado solo se retrasa a sí mismo
	go func() {
		_, _ = io.Copy(v, c.Conn)
		_ = v.EndWrite()
	}()
	_, err := io.Copy(c.Conn, v)
	d.mu.Lock()
	cutOff := err != nil && t.alive == v // si no, la cerró este equipo al acabar
	d.mu.Unlock()
	if cutOff {
		d.reg.Printf("#%d: se cortó con %s: %v", id, t.reg.Machine, err)
	}
	v.Close()
}

// soltar cierra la reserva que tenga en otro equipo. Con d.mu tomado.
func (t *job) release() {
	if t.alive != nil {
		go t.alive.Close()
		t.alive = nil
	}
}

// otraVez devuelve a la cola un trabajo que ya salió: se cortó, allí faltaba algo o hay
// que comprobarlo aquí. Con d.mu tomado.
func (d *Daemon) again(t *job, p *Request) {
	t.release()
	t.request, t.pid = p, 0
	p.putInto(t.plan)
	t.reg.State, t.position = "en_cola", -1
	d.plan.Requeue(t.plan)
	d.reg.Printf("#%d vuelve a la cola: comprobar aquí %v, sin %d equipos", t.reg.ID, p.Recheck, len(p.Avoid))
	d.evaluate()
}

// ponerMaquinas pasa al planificador lo último que se sabe de cada equipo, en el orden
// del grupo. Con d.mu tomado.
func (d *Daemon) setMachines() {
	d.local.Marks = d.knowledge.Marks
	d.plan.Waits = time.Duration(d.cfg.Admission.MachineWaitS * float64(time.Second))
	if d.network == nil {
		return
	}
	d.plan.ToFreest = d.network.Doc().Mode.V == group.ToFreest
	var ms []*plan.Machine
	for _, e := range d.machines() {
		m := d.plan.Machine(e.Key)
		if m == nil {
			m = &plan.Machine{Key: e.Key}
			d.plan.Add(m)
		}
		m.Name, m.SwitchedOff = e.Name, !e.Use
		ms = append(ms, m)
		if e.Yo {
			continue
		}
		m.Budget, m.CPU, m.HeldBack, m.NotTaking, m.Marks, m.Capabilities = e.Budget, e.CPU, e.HeldBack, e.NotTaking, e.Marks, capabilities(e.Capabilities)
		m.Offline = false
		switch e.State {
		case Down:
			m.NotTaking, m.Offline = "sin conexión", true
		case OtherVersion:
			m.NotTaking = "lleva otra versión de trun"
		}
		m.Guests = nil
		for _, c := range e.RunningJobs {
			if c.Origin != d.local.Key { // los de aquí ya se cuentan
				m.Guests = append(m.Guests, &plan.Job{ID: c.ID, Origin: c.Origin, Project: c.Project, Folder: c.Folder, Granted: c.Cores})
			}
		}
	}
	d.plan.Machines = ms
}

// contar avisa a los demás de que algo ha cambiado aquí, sin esperar al latido.
func (d *Daemon) tellOthers() {
	select {
	case d.changedCh <- struct{}{}:
	default:
	}
}

func (d *Daemon) counting(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.changedCh:
			time.Sleep(50 * time.Millisecond) // lo que cambia a la vez va junto
			d.network.Beat()
		}
	}
}
