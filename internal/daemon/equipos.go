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

// Instalador sirve la línea de instalación a los demás equipos. Lo pone quien arranca
// el servicio, para no depender aquí del paquete que instala.
var Installer func(yo string, puerto func() int) http.Handler

// lejano es lo último que se sabe de otro equipo.
type lejano struct {
	estado  MachineState
	desde   time.Time     // sin conexión desde; cero si está conectado
	desfase time.Duration // lo que hay que sumar a su hora para tener la de aquí
}

// iniciarEquipos lee el grupo y empieza a buscar a los vinculados. Se llama antes de
// atender a nadie. Si falla, trun sigue funcionando en este equipo.
func (d *Daemon) iniciarEquipos(ctx context.Context) error {
	g := &vincular.Manager{Dir: config.Dir(), Version: version.Full(), Name: sistema.Name(), Log: d.reg.Printf, Delete: func() { go d.borrarCopias() }, OnLeave: d.saleDelGrupo,
		Factory: group.Factory(config.Default().Shared()), State: func() any { return d.latido() },
		OnHeartbeat: d.llegaLatido, OnDrop: d.caeEquipo, OnMessage: d.llegaMensaje, OnChange: d.cambiaGrupo, Serve: d.atenderEquipo, Taking: sistema.WhoListens}
	if Installer != nil {
		id, err := canal.Identify(config.Path("clave"))
		if err != nil {
			return err
		}
		g.Install = Installer(id.Key, func() int { p, _ := g.Port(); return p })
	}
	// Con una errata no se sabe qué ajustes quiere el fichero: ninguno cuenta como un cambio.
	// Valen los del grupo y, si no los hay, los últimos buenos, que son estos.
	mios, bien := d.cfg.Shared(), d.errorConfig == ""
	d.leida = config.Seen()
	before := d.leida
	if !bien {
		before = mios
	}
	if err := g.Prepare(ctx, d.cfg.Network.Port, mios, before); err != nil {
		return err
	}
	if bien || d.leida == nil {
		d.leido(mios)
	}
	d.red, d.local.Key = g, g.Yo()
	d.cambiaGrupo()
	go g.Start() // pregunta a Tailscale: puede tardar, y aquí ya se puede trabajar
	return nil
}

// cambiaGrupo aplica aquí lo que se decide en el grupo.
func (d *Daemon) cambiaGrupo() {
	d.mu.Lock()
	doc := d.red.Doc() // con el cerrojo: de dos cambios seguidos queda el último
	ajustes := map[string]string{}
	for k, v := range doc.Settings {
		ajustes[k] = v.V
	}
	before := d.cfg.Shared()
	n, err := d.cfg.Apply(ajustes)
	if err != nil {
		d.reg.Printf("los ajustes del grupo no se han escrito en config.toml: %v", err)
	}
	d.usar(n)
	if stays := n.Shared(); !maps.Equal(before, stays) {
		_ = config.SaveValid(n)
		if err == nil {
			maps.DeleteFunc(stays, func(k, v string) bool { return before[k] == v })
			d.leido(stays) // al ver el fichero cambiado se vuelve a leer: nada de esto será nuevo
		}
		d.reg.Printf("ajustes del grupo aplicados")
	}
	if d.plan.Paused != doc.Pause.V {
		d.plan.Paused = doc.Pause.V
		d.reg.Printf("cola %s", map[bool]string{true: "en pausa", false: "reanudada"}[d.plan.Paused])
	}
	if n := doc.Names(d.red.Yo())[d.red.Yo()]; n != "" {
		d.local.Name = n
	}
	for k := range d.lejos {
		if doc.Member(d.red.Yo(), k) == nil {
			if r, ok := doc.Why(d.red.Yo(), k); ok && r.Reason == group.Undone && d.hist != nil {
				go func() { _ = d.hist.Forget(k) }() // «No he sido yo»: nunca debió estar
			}
			delete(d.lejos, k)
			delete(d.fallosAct, k)
			delete(d.actuando, k)
		}
	}
	d.evaluar()
	d.mu.Unlock()
	d.ajustarDias()
}

// leido apunta lo que dice config.toml de los ajustes comunes, y devuelve los que ha cambiado
// alguien. Con d.mu tomado, o antes de servir.
func (d *Daemon) leido(dice map[string]string) map[string]string {
	cambian := map[string]string{}
	for k, v := range dice {
		if d.leida[k] != v {
			cambian[k] = v
		}
	}
	if len(cambian) > 0 {
		if d.leida == nil {
			d.leida = map[string]string{}
		}
		maps.Copy(d.leida, cambian)
		if err := config.SaveSeen(d.leida); err != nil {
			d.reg.Printf("no se pudo apuntar lo que dice config.toml: %v", err)
		}
	}
	return cambian
}

// latido es lo que se cuenta a los demás.
func (d *Daemon) latido() MachineState {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.miEstado()
}

// miEstado con d.mu tomado.
func (d *Daemon) miEstado() MachineState {
	e := MachineState{Name: d.local.Name, System: red.System(), CPU: d.local.CPU, InUse: d.local.InUse(), Budget: d.local.Budget,
		Logical: config.Logical(), State: OnlineState, Use: true, Capabilities: d.caps, Version: version.Full()}
	e.Key, e.Marks = d.local.Key, d.sabe.marcas(time.Now())
	if d.local.HeldBack {
		e.State, e.HeldBack = HeldBack, true
	}
	if d.disco >= 0 {
		e.DiskGB = float64(d.disco>>20) / 1024
	}
	if d.pocoDisco() {
		e.NotTaking = "tiene poco disco"
	}
	for _, p := range d.local.Running() {
		if a := d.ajenos[plan.Key{Origin: p.Origin, ID: p.ID}]; a != nil {
			e.RunningJobs = append(e.RunningJobs, a.corre)
		} else if t := d.jobs[p.ID]; t != nil && p.Origin == "" {
			e.RunningJobs = append(e.RunningJobs, RunningJob{Origin: e.Key, Since: e.Name, ID: p.ID, Project: p.Project, Folder: e.Key + ":" + p.Folder, Repo: t.reg.Repo,
				Worktree: t.reg.Worktree, Runner: t.reg.Runner, CommandLine: t.reg.CmdOriginal, Cores: p.Granted, StartedAt: t.reg.StartedAt})
		}
	}
	d.ponerExtras(&e)
	return e
}

// nombre de un equipo del grupo. Con d.mu tomado.
func (d *Daemon) nombre(key string) string {
	if d.red != nil {
		if n := d.red.Doc().Names(d.red.Yo())[key]; n != "" {
			return n
		}
	}
	return "otro equipo"
}

func (d *Daemon) llegaLatido(key string, b json.RawMessage) {
	var e MachineState
	if json.Unmarshal(b, &e) != nil {
		return
	}
	l := &lejano{estado: e}
	if x := time.Since(time.UnixMilli(e.Clock)); e.Clock > 0 && (x > 2*time.Second || x < -2*time.Second) {
		l.desfase = x.Truncate(time.Second)
		for i := range l.estado.LaunchedJobs {
			t := &l.estado.LaunchedJobs[i]
			t.QueuedAt = t.QueuedAt.Add(l.desfase)
			if !t.StartedAt.IsZero() {
				t.StartedAt = t.StartedAt.Add(l.desfase)
			}
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if before := d.lejos[key]; before == nil || !before.desde.IsZero() {
		go d.pedirResumenes(key)
		d.vuelve(key)
	}
	d.lejos[key] = l
	if e.Version == version.Full() {
		delete(d.fallosAct, key)
		delete(d.actuando, key)
	}
	d.evaluar() // puede haber quedado sitio
}

func (d *Daemon) caeEquipo(key string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	l := d.lejos[key]
	if l == nil || !l.desde.IsZero() {
		return
	}
	l.desde = time.Now()
	d.seCae(key)
	d.guardarVistos()
}

func (d *Daemon) llegaMensaje(key, tipo string, cuerpo json.RawMessage) {
	switch tipo {
	case "actualizate":
		go d.ponerseAlDia(key, true)
	case "no_actualizado":
		var why string
		_ = json.Unmarshal(cuerpo, &why)
		d.falloActualizar(key, why)
	case "cancela":
		var id int
		if json.Unmarshal(cuerpo, &id) == nil {
			d.mu.Lock()
			_ = d.cancelar(id, d.nombre(key))
			d.mu.Unlock()
		}
	case "apunte":
		var a Learned
		if json.Unmarshal(cuerpo, &a) == nil && a.Project != "" {
			d.aprender(a)
		}
	case "probar":
		var project string
		_ = json.Unmarshal(cuerpo, &project)
		d.volverAProbar(project)
	case "sobra":
		var nombre string
		_ = json.Unmarshal(cuerpo, &nombre)
		go d.sobra(key, nombre)
	case "limpia":
		go d.limpiarCopias(context.Background())
	case "terminados":
		go d.pedirResumenes(key)
	case "dame":
		var turno int64
		if json.Unmarshal(cuerpo, &turno) == nil {
			go d.darResumenes(key, turno)
		}
	case "resumenes":
		var r resumenes
		if json.Unmarshal(cuerpo, &r) == nil && d.hist != nil {
			go d.lleganResumenes(key, r)
		}
	case "suelta":
		var vivos []int
		if json.Unmarshal(cuerpo, &vivos) == nil {
			d.soltarAtascados(key, vivos)
		}
	}
}

func (d *Daemon) atenderEquipo(e *canal.Conn, c vincular.Header) {
	switch c.Kind {
	case "programa":
		d.darPrograma(e, c)
	case "trabajo":
		d.recibirTrabajo(e, c)
	case "consulta":
		d.recibirConsulta(e, c)
	default:
		e.Close()
	}
}

// maquinas es la lista de equipos en su orden. Con d.mu tomado.
func (d *Daemon) maquinas() []MachineState {
	yo := d.miEstado()
	yo.Yo = true
	if d.red == nil {
		return []MachineState{yo}
	}
	doc := d.red.Doc()
	nombres := doc.Names(d.red.Yo())
	var r []MachineState
	for _, m := range doc.Members(d.red.Yo()) {
		e := yo
		if m.Key != d.red.Yo() {
			s := d.red.Situation(m.Key)
			l := d.lejos[m.Key]
			if l == nil {
				l = &lejano{desde: d.arranque}
			}
			e = l.estado
			e.Logical, e.System = m.Card.V.Cores, m.Card.V.System
			e.Network, e.MS, e.Direct, e.Repeater = s.Network, float64(s.Latency.Microseconds())/1000, s.Direct, s.Repeater
			switch {
			case !s.Connected:
				e.State, e.Cleanup = Down, d.limpiezaDe(doc, m.Key, e.Cleanup)
				if !l.desde.IsZero() {
					e.Since = l.desde.UnixMilli()
				}
			case s.Version != version.Full():
				e.State = OtherVersion
			}
			switch {
			case s.Guest:
				e.Notice = "no conoce a este equipo: vuelve a vincularlo con `trun link`, o desvincúlalo"
			case d.fallosAct[m.Key] != "" && e.State != Down:
				e.Notice = "no se pudo actualizar: " + d.fallosAct[m.Key]
			case d.actuando[m.Key] && e.State == OtherVersion:
				e.Updating = true
			default:
				e.Notice = vincular.TailscaleCause(s)
			}
		}
		e.Key, e.Name, e.Use = m.Key, nombres[m.Key], m.Use.V
		if !e.Use && e.State != Down && e.State != OtherVersion {
			e.State = SwitchedOff
		}
		r = append(r, e)
	}
	return r
}

// marcaDe reconoce que un fichero ha cambiado sin leerlo.
func marcaDe(ruta string) string {
	st, err := os.Stat(ruta)
	if err != nil {
		return "no está"
	}
	return fmt.Sprint(st.ModTime().UnixNano(), st.Size())
}

// recargar lee config.toml. Lo que alguien haya cambiado en los ajustes comunes va a todo el
// grupo; en lo demás vale lo del grupo, aunque el fichero diga otra cosa.
func (d *Daemon) recargar() {
	d.ajustes.Lock()
	defer d.ajustes.Unlock()
	d.mu.Lock() // antes de leer: lo que trun escriba mientras tanto parecería de alguien
	mark := marcaDe(config.Path("config.toml"))
	g, err := config.Load()
	d.marcaConfig = mark
	d.errorConfig = ""
	if err != nil {
		d.errorConfig = err.Error()
		d.reg.Printf("configuración con errores, siguen los ajustes que había: %v", err)
	}
	d.usar(g)
	var cambian map[string]string
	if err == nil && d.red != nil {
		cambian = d.leido(g.Shared())
	}
	d.evaluar()
	d.mu.Unlock()
	if err == nil && mark != "no está" { // si nunca lo hubo, que falte no es un error
		_ = config.SaveValid(g)
	}
	if d.red == nil {
		return // se llama al arrancar, y ahí los días aún no se han leído
	}
	if err == nil {
		d.red.Adjust(cambian)
		d.cambiaGrupo()
	}
	d.red.ChangePort(g.Network.Port)
}

// ErrPersona: lo que abre acceso entre equipos o borra datos no lo hace un agente.
var ErrPerson = errors.New("esto solo puede hacerlo una persona: ejecútalo tú en un terminal, o hazlo en el panel")

var soloPersona = []string{"vincular", "responder", "deshacer", "desvincular", "actualizar", "cerrar_aviso", "limpiar", "limpieza", "aviso", "panel"}

type peticion struct {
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

// accion hace lo que piden la consola o el panel. Sin d.mu.
func (d *Daemon) accion(ctx context.Context, nombre string, cuerpo json.RawMessage, persona bool) (any, error) {
	if slices.Contains(soloPersona, nombre) && !persona {
		return nil, ErrPerson
	}
	if nombre == "panel" {
		if d.abrirPanel == nil {
			return nil, errors.New("el panel no está disponible")
		}
		return d.abrirPanel()
	}
	if d.red == nil {
		return nil, errors.New("la conexión con otros equipos no está disponible: mira `trun doctor`")
	}
	var p peticion
	if len(cuerpo) > 0 {
		if err := json.Unmarshal(cuerpo, &p); err != nil {
			return nil, errors.New("petición no válida")
		}
	}
	quien := func() (string, error) { return d.equipo(p.Peer) }
	switch nombre {
	case "vecinos":
		vs, missing := d.red.Neighbours(ctx)
		d.mu.Lock()
		d.vistos = vs
		d.mu.Unlock()
		return Neighbours{vs, missing}, nil
	case "previo":
		vs, err := d.elegidos(p.IDs)
		if err != nil {
			return nil, err
		}
		return d.red.Previous(vs), nil
	case "responder":
		if !d.red.Answer(p.ID, p.Si) {
			return nil, errors.New("esa petición ya no está: vuelve a vincular desde el otro equipo")
		}
		return nil, nil
	case "deshacer":
		d.red.WasNotMe(p.ID)
		return nil, nil
	case "cerrar_aviso":
		d.red.DismissNotice(p.ID)
		return nil, nil
	case "desvincular":
		k, err := quien()
		if err == nil {
			d.red.Remove(k, p.Delete)
		}
		return nil, err
	case "renombrar":
		k, err := quien()
		if err == nil {
			err = d.red.Rename(k, p.Name)
		}
		return nil, err
	case "usar":
		k, err := quien()
		if err == nil {
			d.red.Use(k, p.Si)
		}
		return nil, err
	case "orden":
		if p.Mode != "" && p.Mode != group.InOrder && p.Mode != group.ToFreest {
			return nil, fmt.Errorf("el modo es %q o %q", group.InOrder, group.ToFreest)
		}
		var ks []string
		for _, n := range p.Peers {
			k, err := d.equipo(n)
			if err != nil {
				return nil, err
			}
			if slices.Contains(ks, k) {
				return nil, fmt.Errorf("%s sale dos veces", n)
			}
			ks = append(ks, k)
		}
		if ks != nil { // los que no se nombran van detrás, como estaban
			for _, m := range d.red.Doc().Members(d.red.Yo()) {
				if !slices.Contains(ks, m.Key) {
					ks = append(ks, m.Key)
				}
			}
		}
		d.red.Sort(ks, p.Mode)
		return nil, nil
	case "pausa":
		d.red.PauseAll(p.Si)
		return nil, nil
	case "actualizar":
		k, err := quien()
		if err != nil {
			return nil, err
		}
		return nil, d.actualizar(k)
	case "probar": // «Volver a probar» (R-20 y R-21)
		k, err := quien()
		if err != nil {
			return nil, err
		}
		if k == d.red.Yo() {
			d.volverAProbar(p.Project)
			return nil, nil
		}
		return nil, conRed(d.red.Send(k, "probar", p.Project))
	case "soltar":
		k, err := quien()
		if err != nil {
			return nil, err
		}
		return d.desatascar(k), nil
	case "limpiar":
		n := d.limpiarCopias(ctx)
		var a []string
		for _, m := range d.red.Doc().Members(d.red.Yo()) {
			if m.Key != d.red.Yo() && d.red.Send(m.Key, "limpia", nil) == nil {
				d.mu.Lock()
				a = append(a, d.nombre(m.Key))
				d.mu.Unlock()
			}
		}
		return Cleaned{n, a}, nil
	case "sobran": // lo que se borraría con los días que se piden ahora
		d.mu.Lock()
		dias := d.pide()
		d.mu.Unlock()
		return d.WouldBeSurplus(ctx, dias), nil
	case "elegidos":
		return d.elegidos(p.IDs)
	case "limpieza":
		return nil, d.confirmarLimpieza(p.Si, p.Days)
	case "aviso":
		k := ""
		if p.Peer != "" {
			var err error
			if k, err = quien(); err != nil {
				return nil, err
			}
		}
		return d.ponerAviso(ctx, k, p.Si), nil
	case "nucleos":
		k, err := quien()
		if err != nil {
			return nil, err
		}
		return nil, d.cambiarNucleos(ctx, k, p.N)
	case "ajustar":
		if p.Days != [2]int{} && !persona {
			return nil, ErrPerson
		}
		return nil, d.ajustar(p.Settings, p.Days)
	}
	return nil, fmt.Errorf("petición desconocida: %s", nombre)
}

// equipo busca por nombre o por clave.
func (d *Daemon) equipo(s string) (string, error) {
	if d.red == nil {
		if strings.EqualFold(s, sistema.Name()) {
			return "", nil
		}
		return "", fmt.Errorf("no hay ningún equipo que se llame %q", s)
	}
	doc, yo := d.red.Doc(), d.red.Yo()
	if doc.Member(yo, s) != nil {
		return s, nil
	}
	if e := doc.ByName(yo, s); e != nil {
		return e.Key, nil
	}
	if strings.EqualFold(s, sistema.Name()) {
		return yo, nil
	}
	var present []string
	ns := doc.Names(yo)
	for _, e := range doc.Members(yo) {
		present = append(present, ns[e.Key])
	}
	return "", fmt.Errorf("no hay ningún equipo que se llame %q; están: %s", s, strings.Join(present, ", "))
}

func (d *Daemon) elegidos(ids []string) ([]vincular.Neighbour, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var r []vincular.Neighbour
	for _, id := range ids {
		i := slices.IndexFunc(d.vistos, func(v vincular.Neighbour) bool { return v.ID == id })
		if i < 0 {
			return nil, errors.New("ese equipo ya no sale en tu cuenta de Tailscale: vuelve a mirar la lista")
		}
		r = append(r, d.vistos[i])
	}
	if len(r) == 0 {
		return nil, errors.New("no hay ningún equipo elegido")
	}
	return r, nil
}

// vincular une los elegidos y va contando el progreso.
func (d *Daemon) vincular(ctx context.Context, ids []string, persona bool, progreso func(vincular.Step)) ([]vincular.Step, error) {
	if !persona {
		return nil, ErrPerson
	}
	if d.red == nil {
		return nil, errors.New("la conexión con otros equipos no está disponible: mira `trun doctor`")
	}
	vs, err := d.elegidos(ids)
	if err != nil {
		return nil, err
	}
	return d.red.Link(ctx, vs, progreso), nil
}
