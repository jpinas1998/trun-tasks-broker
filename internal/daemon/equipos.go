package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"trun/internal/canal"
	"trun/internal/config"
	"trun/internal/grupo"
	"trun/internal/plan"
	"trun/internal/red"
	"trun/internal/sistema"
	"trun/internal/version"
	"trun/internal/vincular"
)

// Installer serves the installation line to the other machines. Whoever starts the service
// provides it, so as not to depend here on the package that installs.
var Installer func(yo string, port func() int) http.Handler

// remotePeer is the last thing known about another machine.
type remotePeer struct {
	state MachineState
	since time.Time     // offline since; zero if it is connected
	skew  time.Duration // what has to be added to its time to get the one here
}

// startPeers reads the group and starts looking for the linked ones. It is called before serving
// anyone. If it fails, trun goes on working on this machine.
func (d *Daemon) startPeers(ctx context.Context) error {
	g := &link.Manager{Dir: config.Dir(), Version: version.Full(), Name: system.Name(), Log: d.reg.Printf, Delete: func() { go d.deleteCopies() }, OnLeave: d.leavesGroup,
		Factory: group.Factory(config.Default().Shared()), State: func() any { return d.heartbeat() },
		OnHeartbeat: d.heartbeatArrives, OnDrop: d.peerDrops, OnMessage: d.messageArrives, OnChange: d.groupChanges, Serve: d.servePeer, Taking: system.WhoListens}
	if Installer != nil {
		id, err := channel.Identify(config.Path("clave"))
		if err != nil {
			return err
		}
		g.Install = Installer(id.Key, func() int { p, _ := g.Port(); return p })
	}
	// With a typo it is not known which settings the file wants: none counts as a change. The
	// group's hold and, if there are none, the last good ones, which are these.
	myOnes, fine := d.cfg.Shared(), d.configError == ""
	d.seen = config.Seen()
	before := d.seen
	if !fine {
		before = myOnes
	}
	if err := g.Prepare(ctx, d.cfg.Network.Port, myOnes, before); err != nil {
		return err
	}
	if fine || d.seen == nil {
		d.readDone(myOnes)
	}
	d.network, d.local.Key = g, g.Yo()
	d.groupChanges()
	go g.Start() // it asks Tailscale: it may take a while, and work can already go on here
	return nil
}

// groupChanges applies here what is decided in the group.
func (d *Daemon) groupChanges() {
	d.mu.Lock()
	doc := d.network.Doc() // with the lock: of two changes in a row the last one stays
	settings := map[string]string{}
	for k, v := range doc.Settings {
		settings[k] = v.V
	}
	before := d.cfg.Shared()
	n, err := d.cfg.Apply(settings)
	if err != nil {
		d.reg.Printf("los ajustes del grupo no se han escrito en config.toml: %v", err)
	}
	d.use(n)
	if stays := n.Shared(); !maps.Equal(before, stays) {
		_ = config.SaveValid(n)
		if err == nil {
			maps.DeleteFunc(stays, func(k, v string) bool { return before[k] == v })
			d.readDone(stays) // on seeing the file changed it is read again: none of this will be new
		}
		d.reg.Printf("ajustes del grupo aplicados")
	}
	if d.plan.Paused != doc.Pause.V {
		d.plan.Paused = doc.Pause.V
		d.reg.Printf("cola %s", map[bool]string{true: "en pausa", false: "reanudada"}[d.plan.Paused])
	}
	if n := doc.Names(d.network.Yo())[d.network.Yo()]; n != "" {
		d.local.Name = n
	}
	for k := range d.remotePeers {
		if doc.Member(d.network.Yo(), k) == nil {
			if r, ok := doc.Why(d.network.Yo(), k); ok && r.Reason == group.Undone && d.hist != nil {
				go func() { _ = d.hist.Forget(k) }() // "It wasn't me": it should never have been there
			}
			delete(d.remotePeers, k)
			delete(d.updateFailures, k)
			delete(d.updating, k)
		}
	}
	d.evaluate()
	d.mu.Unlock()
	d.adjustDays()
}

// readDone records what config.toml says of the common settings, and returns the ones somebody
// has changed. With d.mu held, or before serving.
func (d *Daemon) readDone(says map[string]string) map[string]string {
	changing := map[string]string{}
	for k, v := range says {
		if d.seen[k] != v {
			changing[k] = v
		}
	}
	if len(changing) > 0 {
		if d.seen == nil {
			d.seen = map[string]string{}
		}
		maps.Copy(d.seen, changing)
		if err := config.SaveSeen(d.seen); err != nil {
			d.reg.Printf("no se pudo apuntar lo que dice config.toml: %v", err)
		}
	}
	return changing
}

// heartbeat is what the others are told.
func (d *Daemon) heartbeat() MachineState {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.myState()
}

// myState with d.mu held.
func (d *Daemon) myState() MachineState {
	e := MachineState{Name: d.local.Name, System: network.System(), CPU: d.local.CPU, InUse: d.local.InUse(), Budget: d.local.Budget,
		Logical: config.Logical(), State: OnlineState, Use: true, Capabilities: d.caps, Version: version.Full()}
	e.Key, e.Marks = d.local.Key, d.knowledge.marks(time.Now())
	if d.local.HeldBack {
		e.State, e.HeldBack = HeldBack, true
	}
	if d.disk >= 0 {
		e.DiskGB = float64(d.disk>>20) / 1024
	}
	if d.lowDisk() {
		e.NotTaking = "tiene poco disco"
	}
	for _, p := range d.local.Running() {
		if a := d.guests[plan.Key{Origin: p.Origin, ID: p.ID}]; a != nil {
			e.RunningJobs = append(e.RunningJobs, a.runs)
		} else if t := d.jobs[p.ID]; t != nil && p.Origin == "" {
			e.RunningJobs = append(e.RunningJobs, RunningJob{Origin: e.Key, Since: e.Name, ID: p.ID, Project: p.Project, Folder: e.Key + ":" + p.Folder, Repo: t.reg.Repo,
				Worktree: t.reg.Worktree, Runner: t.reg.Runner, CommandLine: t.reg.CmdOriginal, Cores: p.Granted, StartedAt: t.reg.StartedAt})
		}
	}
	d.setExtras(&e)
	return e
}

// name of a machine of the group. With d.mu held.
func (d *Daemon) name(key string) string {
	if d.network != nil {
		if n := d.network.Doc().Names(d.network.Yo())[key]; n != "" {
			return n
		}
	}
	return "otro equipo"
}

func (d *Daemon) heartbeatArrives(key string, b json.RawMessage) {
	var e MachineState
	if json.Unmarshal(b, &e) != nil {
		return
	}
	l := &remotePeer{state: e}
	if x := time.Since(time.UnixMilli(e.Clock)); e.Clock > 0 && (x > 2*time.Second || x < -2*time.Second) {
		l.skew = x.Truncate(time.Second)
		for i := range l.state.LaunchedJobs {
			t := &l.state.LaunchedJobs[i]
			t.QueuedAt = t.QueuedAt.Add(l.skew)
			if !t.StartedAt.IsZero() {
				t.StartedAt = t.StartedAt.Add(l.skew)
			}
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if before := d.remotePeers[key]; before == nil || !before.since.IsZero() {
		go d.askDigests(key)
		d.comesBack(key)
	}
	d.remotePeers[key] = l
	if e.Version == version.Full() {
		delete(d.updateFailures, key)
		delete(d.updating, key)
	}
	d.evaluate() // puede haber quedado sitio
}

func (d *Daemon) peerDrops(key string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	l := d.remotePeers[key]
	if l == nil || !l.since.IsZero() {
		return
	}
	l.since = time.Now()
	d.itDrops(key)
	d.saveSeen()
}

func (d *Daemon) messageArrives(key, kind string, body json.RawMessage) {
	switch kind {
	case "actualizate":
		go d.catchUp(key, true)
	case "no_actualizado":
		var why string
		_ = json.Unmarshal(body, &why)
		d.updateFailed(key, why)
	case "cancela":
		var id int
		if json.Unmarshal(body, &id) == nil {
			d.mu.Lock()
			_ = d.cancelJob(id, d.name(key))
			d.mu.Unlock()
		}
	case "apunte":
		var a Learned
		if json.Unmarshal(body, &a) == nil && a.Project != "" {
			d.learn(a)
		}
	case "probar":
		var project string
		_ = json.Unmarshal(body, &project)
		d.tryAgain(project)
	case "sobra":
		var name string
		_ = json.Unmarshal(body, &name)
		go d.surplus(key, name)
	case "limpia":
		go d.cleanCopies(context.Background())
	case "terminados":
		go d.askDigests(key)
	case "dame":
		var turn int64
		if json.Unmarshal(body, &turn) == nil {
			go d.giveDigests(key, turn)
		}
	case "resumenes":
		var r digests
		if json.Unmarshal(body, &r) == nil && d.hist != nil {
			go d.digestsArrive(key, r)
		}
	case "suelta":
		var aliveIDs []int
		if json.Unmarshal(body, &aliveIDs) == nil {
			d.releaseStuck(key, aliveIDs)
		}
	}
}

func (d *Daemon) servePeer(e *channel.Conn, c link.Header) {
	switch c.Kind {
	case "programa":
		d.giveProgram(e, c)
	case "trabajo":
		d.receiveJob(e, c)
	case "consulta":
		d.receiveQuery(e, c)
	default:
		e.Close()
	}
}

// machines is the list of machines in its order. With d.mu held.
func (d *Daemon) machines() []MachineState {
	yo := d.myState()
	yo.Yo = true
	if d.network == nil {
		return []MachineState{yo}
	}
	doc := d.network.Doc()
	names := doc.Names(d.network.Yo())
	var r []MachineState
	for _, m := range doc.Members(d.network.Yo()) {
		e := yo
		if m.Key != d.network.Yo() {
			s := d.network.Situation(m.Key)
			l := d.remotePeers[m.Key]
			if l == nil {
				l = &remotePeer{since: d.startup}
			}
			e = l.state
			e.Logical, e.System = m.Card.V.Cores, m.Card.V.System
			e.Network, e.MS, e.Direct, e.Repeater = s.Network, float64(s.Latency.Microseconds())/1000, s.Direct, s.Repeater
			switch {
			case !s.Connected:
				e.State, e.Cleanup = Down, d.cleanupOf(doc, m.Key, e.Cleanup)
				if !l.since.IsZero() {
					e.Since = l.since.UnixMilli()
				}
			case s.Version != version.Full():
				e.State = OtherVersion
			}
			switch {
			case s.Guest:
				e.Notice = "no conoce a este equipo: vuelve a vincularlo con `trun link`, o desvincúlalo"
			case d.updateFailures[m.Key] != "" && e.State != Down:
				e.Notice = "no se pudo actualizar: " + d.updateFailures[m.Key]
			case d.updating[m.Key] && e.State == OtherVersion:
				e.Updating = true
			default:
				e.Notice = link.TailscaleCause(s)
			}
		}
		e.Key, e.Name, e.Use = m.Key, names[m.Key], m.Use.V
		if !e.Use && e.State != Down && e.State != OtherVersion {
			e.State = SwitchedOff
		}
		r = append(r, e)
	}
	return r
}

// markOf recognises that a file has changed without reading it.
func markOf(path string) string {
	st, err := os.Stat(path)
	if err != nil {
		return "no está"
	}
	return fmt.Sprint(st.ModTime().UnixNano(), st.Size())
}

// reload reads config.toml. What somebody has changed in the common settings goes to the whole
// group; for the rest the group's hold, even if the file says otherwise.
func (d *Daemon) reload() {
	d.settings.Lock()
	defer d.settings.Unlock()
	d.mu.Lock() // before reading: what trun writes in the meantime would look like somebody's
	mark := markOf(config.Path("config.toml"))
	g, err := config.Load()
	d.configMark = mark
	d.configError = ""
	if err != nil {
		d.configError = err.Error()
		d.reg.Printf("configuración con errores, siguen los ajustes que había: %v", err)
	}
	d.use(g)
	var changing map[string]string
	if err == nil && d.network != nil {
		changing = d.readDone(g.Shared())
	}
	d.evaluate()
	d.mu.Unlock()
	if err == nil && mark != "no está" { // if there never was one, its absence is not an error
		_ = config.SaveValid(g)
	}
	if d.network == nil {
		return // it is called on starting, and there the days have not been read yet
	}
	if err == nil {
		d.network.Adjust(changing)
		d.groupChanges()
	}
	d.network.ChangePort(g.Network.Port)
}

// ErrPerson: an agent does not do what opens access between machines or deletes data.
var ErrPerson = errors.New("esto solo puede hacerlo una persona: ejecútalo tú en un terminal, o hazlo en el panel")

var onlyPerson = []string{"vincular", "responder", "deshacer", "desvincular", "actualizar", "cerrar_aviso", "limpiar", "limpieza", "aviso", "panel"}

type petition struct {
	Peer    string   `json:"equipo"`
	Peers   []string `json:"equipos"`
	ID      string   `json:"id"`
	IDs     []string `json:"ids"`
	Name    string   `json:"nombre"`
	Project string   `json:"proyecto"`
	Mode    string   `json:"modo"`
	Si      bool     `json:"si"`
	Delete  bool     `json:"borrar"`

	N        int               `json:"n"`
	Days     [2]int            `json:"dias"`
	Settings map[string]string `json:"ajustes"`
}

// action does what the console or the panel ask for. Without d.mu.
func (d *Daemon) action(ctx context.Context, name string, body json.RawMessage, person bool) (any, error) {
	if slices.Contains(onlyPerson, name) && !person {
		return nil, ErrPerson
	}
	if name == "panel" {
		if d.openPanel == nil {
			return nil, errors.New("el panel no está disponible")
		}
		return d.openPanel()
	}
	if d.network == nil {
		return nil, errors.New("la conexión con otros equipos no está disponible: mira `trun doctor`")
	}
	var p petition
	if len(body) > 0 {
		if err := json.Unmarshal(body, &p); err != nil {
			return nil, errors.New("petición no válida")
		}
	}
	who := func() (string, error) { return d.peer(p.Peer) }
	switch name {
	case "vecinos":
		vs, missing := d.network.Neighbours(ctx)
		d.mu.Lock()
		d.seenList = vs
		d.mu.Unlock()
		return Neighbours{vs, missing}, nil
	case "previo":
		vs, err := d.chosenOnes(p.IDs)
		if err != nil {
			return nil, err
		}
		return d.network.Previous(vs), nil
	case "responder":
		if !d.network.Answer(p.ID, p.Si) {
			return nil, errors.New("esa petición ya no está: vuelve a vincular desde el otro equipo")
		}
		return nil, nil
	case "deshacer":
		d.network.WasNotMe(p.ID)
		return nil, nil
	case "cerrar_aviso":
		d.network.DismissNotice(p.ID)
		return nil, nil
	case "desvincular":
		k, err := who()
		if err == nil {
			d.network.Remove(k, p.Delete)
		}
		return nil, err
	case "renombrar":
		k, err := who()
		if err == nil {
			err = d.network.Rename(k, p.Name)
		}
		return nil, err
	case "usar":
		k, err := who()
		if err == nil {
			d.network.Use(k, p.Si)
		}
		return nil, err
	case "orden":
		if p.Mode != "" && p.Mode != group.InOrder && p.Mode != group.ToFreest {
			return nil, fmt.Errorf("el modo es %q o %q", group.InOrder, group.ToFreest)
		}
		var ks []string
		for _, n := range p.Peers {
			k, err := d.peer(n)
			if err != nil {
				return nil, err
			}
			if slices.Contains(ks, k) {
				return nil, fmt.Errorf("%s sale dos veces", n)
			}
			ks = append(ks, k)
		}
		if ks != nil { // the ones that are not named go behind, as they were
			for _, m := range d.network.Doc().Members(d.network.Yo()) {
				if !slices.Contains(ks, m.Key) {
					ks = append(ks, m.Key)
				}
			}
		}
		d.network.Sort(ks, p.Mode)
		return nil, nil
	case "pausa":
		d.network.PauseAll(p.Si)
		return nil, nil
	case "actualizar":
		k, err := who()
		if err != nil {
			return nil, err
		}
		return nil, d.update(k)
	case "probar": // "Try again" (R-20 and R-21)
		k, err := who()
		if err != nil {
			return nil, err
		}
		if k == d.network.Yo() {
			d.tryAgain(p.Project)
			return nil, nil
		}
		return nil, withNetwork(d.network.Send(k, "probar", p.Project))
	case "soltar":
		k, err := who()
		if err != nil {
			return nil, err
		}
		return d.unstick(k), nil
	case "limpiar":
		n := d.cleanCopies(ctx)
		var a []string
		for _, m := range d.network.Doc().Members(d.network.Yo()) {
			if m.Key != d.network.Yo() && d.network.Send(m.Key, "limpia", nil) == nil {
				d.mu.Lock()
				a = append(a, d.name(m.Key))
				d.mu.Unlock()
			}
		}
		return Cleaned{n, a}, nil
	case "sobran": // what would be deleted with the days asked for now
		d.mu.Lock()
		days := d.asks()
		d.mu.Unlock()
		return d.WouldBeSurplus(ctx, days), nil
	case "elegidos":
		return d.chosenOnes(p.IDs)
	case "limpieza":
		return nil, d.confirmCleanup(p.Si, p.Days)
	case "aviso":
		k := ""
		if p.Peer != "" {
			var err error
			if k, err = who(); err != nil {
				return nil, err
			}
		}
		return d.putNotice(ctx, k, p.Si), nil
	case "nucleos":
		k, err := who()
		if err != nil {
			return nil, err
		}
		return nil, d.changeCores(ctx, k, p.N)
	case "ajustar":
		if p.Days != [2]int{} && !person {
			return nil, ErrPerson
		}
		return nil, d.adjust(p.Settings, p.Days)
	}
	return nil, fmt.Errorf("petición desconocida: %s", name)
}

// peer looks up by name or by key.
func (d *Daemon) peer(s string) (string, error) {
	if d.network == nil {
		if strings.EqualFold(s, system.Name()) {
			return "", nil
		}
		return "", fmt.Errorf("no hay ningún equipo que se llame %q", s)
	}
	doc, yo := d.network.Doc(), d.network.Yo()
	if doc.Member(yo, s) != nil {
		return s, nil
	}
	if e := doc.ByName(yo, s); e != nil {
		return e.Key, nil
	}
	if strings.EqualFold(s, system.Name()) {
		return yo, nil
	}
	var present []string
	ns := doc.Names(yo)
	for _, e := range doc.Members(yo) {
		present = append(present, ns[e.Key])
	}
	return "", fmt.Errorf("no hay ningún equipo que se llame %q; están: %s", s, strings.Join(present, ", "))
}

func (d *Daemon) chosenOnes(ids []string) ([]link.Neighbour, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var r []link.Neighbour
	for _, id := range ids {
		i := slices.IndexFunc(d.seenList, func(v link.Neighbour) bool { return v.ID == id })
		if i < 0 {
			return nil, errors.New("ese equipo ya no sale en tu cuenta de Tailscale: vuelve a mirar la lista")
		}
		r = append(r, d.seenList[i])
	}
	if len(r) == 0 {
		return nil, errors.New("no hay ningún equipo elegido")
	}
	return r, nil
}

// link links the chosen ones and tells the progress as it goes.
func (d *Daemon) link(ctx context.Context, ids []string, person bool, progress func(link.Step)) ([]link.Step, error) {
	if !person {
		return nil, ErrPerson
	}
	if d.network == nil {
		return nil, errors.New("la conexión con otros equipos no está disponible: mira `trun doctor`")
	}
	vs, err := d.chosenOnes(ids)
	if err != nil {
		return nil, err
	}
	return d.network.Link(ctx, vs, progress), nil
}
