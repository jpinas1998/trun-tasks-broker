package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"trun/internal/canal"
	"trun/internal/config"
	"trun/internal/copia"
	"trun/internal/entorno"
	"trun/internal/plan"
	"trun/internal/proc"
	"trun/internal/proceso"
	"trun/internal/remoto"
	"trun/internal/sistema"
	"trun/internal/vincular"
)

// ajeno es un trabajo de otro equipo que corre en este.
type ajeno struct {
	corre RunningJob
	e     *canal.Conn
}

// recibirTrabajo decide si hay sitio para un trabajo de otro equipo y, si lo hay, lo
// ejecuta. Vuelve cuando no queda nada suyo.
func (d *Daemon) recibirTrabajo(e *canal.Conn, c vincular.Header) {
	defer e.Close()
	var x pideSitio
	if json.Unmarshal(c.Body, &x) != nil || x.Request == nil {
		return
	}
	k := plan.Key{Origin: e.Key, ID: x.RunningJob.ID}
	p := x.Request.plan(k.ID)
	p.Origin = e.Key
	var r daSitio
	var a remoto.HostInfo
	var held []plan.Wait
	var cause plan.Wait
	last := time.Now()
	for limite := time.Now().Add(esperaSitio); ; time.Sleep(50 * time.Millisecond) {
		d.mu.Lock()
		if n := time.Since(last).Milliseconds(); n > 0 {
			last = last.Add(time.Duration(n) * time.Millisecond)
			if cause.MS = n; cause.Cause != "" {
				held = plan.AddWait(held, cause)
			}
		}
		r = daSitio{}
		switch {
		case d.ajenos[k] != nil:
			r.Reason = "todavía termina ese mismo trabajo"
		case d.entorno == nil:
			r.Reason, r.Waits, r.Cause = "está arrancando", true, plan.Wait{Cause: plan.CauseStopped}
		case d.pocoDisco():
			r.Reason, r.Cause = "tiene poco disco", plan.Wait{Cause: plan.CauseMachine}
		default:
			d.ponerMaquinas()
			if w := d.finishing(k, x); w != nil && time.Now().Before(limite) {
				r.Reason, r.Waits, r.Cause = "termina el trabajo anterior", true, *w
				break
			}
			g := d.plan.Cede(p, time.Now())
			r.Cores, r.Reason, r.Waits, r.Cause = g.Cores, g.Reason, g.Retry, g.Cause
		}
		if r.Cores > 0 {
			d.serie++ // el nombre de la unidad de systemd no puede chocar con el de uno propio
			lim := sistema.Limiting(d.cfg.SO, d.local.CPU, r.Cores, 1_000_000+d.serie)
			r.Limit, r.FirstRun = lim.TextLine, d.sabe.estreno(x.Request)
			x.RunningJob.Origin, x.RunningJob.Since, x.RunningJob.Cores, x.RunningJob.StartedAt = e.Key, d.nombre(e.Key), r.Cores, time.Now()
			d.ajenos[k] = &ajeno{x.RunningJob, e}
			a = remoto.HostInfo{Peer: carpetaDe(x.RunningJob.Since, e.Key), Limit: lim, Threads: d.cfg.SO.OneBlasThread, Environ: d.entorno}
			d.reg.Printf("#%d de %s: %d de %d núcleos, %s: %s [%s@%s %s]", k.ID, x.RunningJob.Since, r.Cores, p.Requested, lim.TextLine, x.RunningJob.CommandLine,
				x.RunningJob.Repo, x.RunningJob.Worktree, x.RunningJob.Runner)
			d.contar()
		}
		d.mu.Unlock()
		// Until the next look, the request is held for this.
		if r.Cores > 0 || !r.Waits || time.Now().After(limite) {
			break
		}
		cause = r.Cause
	}
	r.Held = held
	if r.Cores < 1 {
		_ = e.Send(r)
		return
	}
	t0 := time.Now()
	err := e.Send(r)
	if err == nil {
		err = d.ejecutar(e, a)
	}
	d.mu.Lock()
	delete(d.ajenos, k)
	d.plan.Remove(k)
	d.reg.Printf("#%d de %s: termina tras %s%s", k.ID, x.RunningJob.Since, time.Since(t0).Round(time.Millisecond), siNo(err))
	d.evaluar()
	d.contar()
	d.mu.Unlock()
}

// finishing is what holds back a job when the one that asks already gave another as done:
// between two in a row there is a moment when the first is still closing here. Nil if nothing
// does. Call it with d.mu held.
func (d *Daemon) finishing(k plan.Key, x pideSitio) *plan.Wait {
	for o, a := range d.ajenos {
		if o.Origin != k.Origin || o == k || slices.Contains(x.Alive, o.ID) {
			continue
		}
		w := &plan.Wait{Cause: plan.CauseResource, From: o.Origin, ID: o.ID, Project: a.corre.Project}
		if a.corre.Project == x.RunningJob.Project {
			return w
		}
		if d.local.Budget-d.local.InUse() < min(x.Request.Cores, d.local.Budget) {
			w.Cause = plan.CauseCores
			return w
		}
	}
	return nil
}

func siNo(err error) string {
	if err == nil {
		return ""
	}
	return ": " + err.Error()
}

// ejecutar corre `trun ejecutor` con la conexión como entrada y salida (0003, Diseño). Si
// se corta, el ejecutor termina lo que lanzó; si no lo hace en 8 s, se le termina a él.
func (d *Daemon) ejecutar(e *canal.Conn, a remoto.HostInfo) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	v := e.Live()
	defer v.Close()
	c := exec.Command(exe, "ejecutor")
	c.Dir, c.Env, c.Stderr = "/", append(a.Environ[:len(a.Environ):len(a.Environ)], "TRUN_HOME="+config.Dir()), d.reg
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	entra, err := c.StdinPipe()
	if err != nil {
		return err
	}
	sale, err := c.StdoutPipe()
	if err != nil {
		return err
	}
	if err := c.Start(); err != nil {
		return err
	}
	if err := remoto.NewPipe(nil, entra).SendJSON(remoto.THost, a); err != nil {
		entra.Close()
	}
	corte := make(chan error, 1)
	go func() {
		_, err := io.Copy(entra, v)
		entra.Close()
		corte <- err
	}()
	leido := make(chan struct{})
	go func() {
		defer close(leido)
		if _, err := io.Copy(v, sale); err != nil {
			_, _ = io.Copy(io.Discard, sale) // sin quien lo lea, el ejecutor tiene que poder acabar
		}
		_ = v.EndWrite()
	}()
	select {
	case <-leido:
	case err = <-corte:
		select {
		case <-leido:
		case <-time.After(8 * time.Second):
			proc.Terminate(c.Process.Pid, time.Second)
			<-leido
		}
	}
	return joinFin(err, c.Wait())
}

func joinFin(corte, end error) error {
	if corte != nil {
		return corte
	}
	return end
}

var noNombre = regexp.MustCompile(`[^\p{L}\p{N}._-]+`)

// carpetaDe es donde se guardan las copias de un equipo: con su nombre a la vista, pero
// la misma aunque se lo cambien.
func carpetaDe(nombre, key string) string {
	h := "-" + copia.Fingerprint(key)
	es, _ := os.ReadDir(config.Path("work"))
	for _, e := range es {
		if strings.HasSuffix(e.Name(), h) {
			return e.Name()
		}
	}
	return strings.Trim(noNombre.ReplaceAllString(nombre, "-"), ".-") + h
}

// leyendoEntorno tiene al día lo que ve el terminal de la persona (R-17) y, con ello, qué
// herramientas hay.
func (d *Daemon) leyendoEntorno(ctx context.Context) {
	exe, _ := os.Executable()
	for {
		env, err := entorno.Read1(ctx, exe)
		if ctx.Err() != nil {
			return
		}
		d.mu.Lock()
		if err != nil {
			d.reg.Printf("%v", err)
			if env = d.entorno; env == nil {
				env = os.Environ()
			}
		}
		d.mu.Unlock()
		caps := sistema.Capabilities(proceso.ValueOf(env, "PATH"))
		d.mu.Lock()
		d.entorno = env
		d.ponerCapacidades(caps)
		d.evaluar()
		d.contar()
		d.mu.Unlock()
		d.mirarInstalacion()
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Hour):
		case <-d.releer: // se acaba de instalar algo
		}
	}
}

func (d *Daemon) releerEntorno() {
	select {
	case d.releer <- struct{}{}:
	default:
	}
}

func (d *Daemon) ponerCapacidades(caps []string) {
	d.caps, d.local.Capabilities = caps, capacidades(caps)
}

// capacidades separa el nombre de la versión: «python 3.12.4».
func capacidades(caps []string) map[string]string {
	r := make(map[string]string, len(caps))
	for _, c := range caps {
		n, v, _ := strings.Cut(c, " ")
		r[n] = v
	}
	return r
}

// pocoDisco con d.mu tomado (R-15).
func (d *Daemon) pocoDisco() bool {
	return d.disco >= 0 && float64(d.disco) < d.cfg.Cleanup.MinFreeGB*(1<<30)
}

func (d *Daemon) mirarDisco() {
	n := sistema.FreeDisk(config.Dir())
	total, usada := sistema.Memory()
	d.mu.Lock()
	d.ram = [2]int64{total, usada}
	before := d.pocoDisco()
	d.disco = n
	if d.pocoDisco() != before {
		d.reg.Printf("disco: %.1f GB libres", float64(n)/(1<<30))
		d.contar()
	}
	d.mu.Unlock()
}

// borrarCopias quita el código de los demás equipos, cuando ya no lo usa ningún trabajo.
func (d *Daemon) borrarCopias() {
	for limite := time.Now().Add(time.Minute); time.Now().Before(limite); time.Sleep(200 * time.Millisecond) {
		d.mu.Lock()
		n := len(d.ajenos)
		d.mu.Unlock()
		if n == 0 {
			break
		}
	}
	for _, x := range []string{"work", "mirrors"} {
		if err := copia.Remove(config.Path(x)); err != nil {
			d.reg.Printf("no se pudieron borrar todas las copias: %v", err)
			return
		}
	}
	d.reg.Printf("copias de los demás equipos borradas")
}

// cancelarAjeno pide a quien lanzó un trabajo que lo cancele.
func (d *Daemon) cancelarAjeno(equipo string, id int) error {
	k, err := d.equipo(equipo)
	if err != nil {
		return err
	}
	if d.red == nil || k == d.red.Yo() {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.cancelar(id, d.local.Name)
	}
	if err := d.red.Send(k, "cancela", id); err != nil {
		return fmt.Errorf("no hay conexión con %s", equipo)
	}
	return nil
}

// cancelar con d.mu tomado. desde es el equipo donde se pide.
func (d *Daemon) cancelar(id int, desde string) error {
	t := d.jobs[id]
	if t == nil {
		return fmt.Errorf("#%d no está en cola ni en ejecución", id)
	}
	d.reg.Printf("#%d: cancelación pedida", id)
	t.reg.CancelledFrom = desde
	t.cx.enviar(Msg{T: "cancel"})
	return nil
}

// enUso son las copias que está usando un trabajo ahora. Con d.mu tomado.
func (d *Daemon) enUso(carpeta string) bool {
	for _, a := range d.ajenos {
		_, raiz, _ := strings.Cut(a.corre.Folder, ":")
		if strings.HasSuffix(carpeta, "-"+copia.Fingerprint(raiz)) && strings.HasSuffix(filepath.Dir(carpeta), "-"+copia.Fingerprint(a.corre.Origin)) {
			return true
		}
	}
	return false
}

// apuntar guarda lo aprendido de un trabajo, aquí o en el equipo que lo ejecutó.
func (d *Daemon) apuntar(a Learned) {
	d.mu.Lock()
	if a.Stays != "" {
		d.sabe.Stay[delComando(a.Project, a.Fingerprint)] = a.Stays
	}
	if a.Stays != "" || a.Peer == d.local.Key {
		d.guardarSabe()
	}
	if l := d.lejos[a.Peer]; l != nil && a.Mark != nil { // sin esperar a su próximo latido
		m := *a.Mark
		m.When = time.Now()
		l.estado.Marks = append(l.estado.Marks, m)
	}
	d.mu.Unlock()
	if d.red == nil || a.Peer == "" || a.Peer == d.red.Yo() || a.Mark == nil && !a.Good && !a.DidInstall {
		return
	}
	if err := d.red.Send(a.Peer, "apunte", a); err != nil {
		d.reg.Printf("no se pudo apuntar en otro equipo lo que se ha comprobado: %v", err)
	}
}

// aprender: otro equipo cuenta cómo fue un trabajo suyo que corrió aquí.
func (d *Daemon) aprender(a Learned) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sabe.apuntar(a, time.Now())
	if a.Mark != nil {
		d.reg.Printf("este equipo queda marcado para %s: %s", a.Project, a.Mark.Reason)
	}
	d.guardarSabe()
	d.contar()
}

func (d *Daemon) volverAProbar(project string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sabe.probar(project)
	d.guardarSabe()
	d.releerEntorno()
	d.contar()
}

func (d *Daemon) guardarSabe() {
	if err := d.sabe.guardar(time.Now()); err != nil {
		d.reg.Printf("no se pudo guardar proyectos.json: %v", err)
	}
}

// desatascar suelta las reservas con un equipo que no tienen ya un trabajo detrás (las que
// se están pidiendo ahora sí lo tienen), y le
// dice cuáles siguen vivas (RF-56). Devuelve cuántas había aquí.
func (d *Daemon) desatascar(key string) (n int) {
	d.mu.Lock()
	vivos := []int{}
	if m := d.plan.Machine(key); m != nil {
		for _, p := range m.Running() {
			if t := d.jobs[p.ID]; p.Origin == "" && t != nil && (t.vivo != nil || p.Reserving || m.Yo) {
				vivos = append(vivos, p.ID)
			} else if d.ajenos[plan.Key{Origin: p.Origin, ID: p.ID}] == nil {
				d.plan.Remove(plan.Key{Origin: p.Origin, ID: p.ID})
				n++
			}
		}
	}
	d.evaluar()
	d.mu.Unlock()
	if d.red != nil && key != d.red.Yo() {
		_ = d.red.Send(key, "suelta", vivos)
	}
	return n
}

// soltarAtascados corta los trabajos de un equipo que él ya no reconoce.
func (d *Daemon) soltarAtascados(key string, vivos []int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for k, a := range d.ajenos {
		if k.Origin == key && !slices.Contains(vivos, k.ID) {
			d.reg.Printf("#%d de %s: reserva atascada, se suelta", k.ID, a.corre.Since)
			go a.e.Close()
		}
	}
}

func conRed(err error) error {
	if err != nil {
		return errors.New("no está conectado")
	}
	return nil
}
