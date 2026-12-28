package client

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"trun/internal/daemon"
	"trun/internal/historial"
	"trun/internal/perfil"
	"trun/internal/plan"
	"trun/internal/remoto"
	"trun/internal/resultado"
	"trun/internal/texto"
)

// Un trabajo puede dar más de una vuelta: se corta, allí faltaba algo o hay que comprobar
// aquí lo que salió en otro equipo. Este fichero decide cuál es el resultado que vale.

func (e *execution) enqueue() int {
	if code := e.greet(); code != 0 {
		return code
	}
	for {
		c, m, err := (*Connection)(nil), daemon.Msg{}, e.noTrund
		if err == nil {
			c, m, err = AskFor(e.petitionMsg("run"))
		}
		if err != nil {
			e.s.Notice("DAEMON_UNAVAILABLE", err.Error())
			return e.noDaemon()
		}
		e.lost = false
		code, finished := e.rounds(c, m)
		c.Close()
		if finished {
			return code
		}
		// trund se reinició mientras esperábamos, o con el trabajo en otro equipo: se
		// vuelve a pedir turno.
	}
}

// que dice cómo terminó la espera en la cola.
type what int

const (
	turn     what = iota // le ha tocado, o ya no puede correr
	lost                 // se perdió trund
	finished             // cancelado o abandonado
	broken               // trund contesta con un error
)

// vueltas lleva el trabajo hasta su resultado. acabado es falso si se perdió trund.
func (e *execution) rounds(c *Connection, m daemon.Msg) (code int, end bool) {
	ch := listen(c)
	for {
		t0 := time.Now()
		m, q, code := e.await(c, ch, m)
		waits := time.Since(t0)
		e.waited += waits
		switch q {
		case lost:
			return 0, false
		case finished:
			return code, true
		case broken:
			e.s.Notice("DAEMON_UNAVAILABLE", m.Error)
			return e.noDaemon(), true
		}
		e.stage("espera", daemon.Msg{}, waits, "")
		if m.T == "none" {
			return e.noRoom(c, m), true
		}
		e.notHere = m.NotHere != ""
		e.stage("dado", m, 0, strings.TrimSuffix(m.Reason+"; "+m.Before, "; "))
		if m.Notice != "" {
			e.s.phase("aviso", fields{"id": m.ID, "detalle": m.Notice}, "⚠ %s", m.Notice)
		}
		if !m.Away {
			return e.here(c, ch, m, waits), true
		}
		p := e.runAway(c, ch, m, waits)
		if e.afterAway(p) {
			return e.finish(c, p), true
		}
		if e.lost || c.Send(daemon.Msg{T: "again", Request: &e.ped}) != nil {
			return 0, false
		}
	}
}

// esperar atiende la cola hasta que al trabajo le toca, o no va a tocarle.
func (e *execution) await(c *Connection, ch <-chan response, m daemon.Msg) (daemon.Msg, what, int) {
	var limit <-chan time.Time
	if e.o.MaxWait >= 0 { // cuenta solo lo que se espera, no lo que se ejecuta
		limit = time.After(max(0, e.o.MaxWait-e.waited))
	}
	reason := m.Reason
	for {
		if m.ID != 0 {
			e.id = m.ID
			hush()
		}
		switch m.T {
		case "admit", "none":
			return m, turn, 0
		case "queued":
			reason = m.Reason
			if m.Position == 0 { // solo dice que ha llegado
				break
			}
			runningJobs := "nada en ejecución"
			if len(m.Running) > 0 {
				runningJobs = "en ejecución: " + strings.Join(m.Running, ", ")
			}
			e.s.phase("cola", fields{"id": m.ID, "posicion": m.Position, "motivo": m.Reason, "en_curso": m.Running, "cpu": int(m.CPU)},
				"⏳ #%d en cola, puesto %d · %s · %s · CPU %.0f %%", m.ID, m.Position, m.Reason, runningJobs, m.CPU)
		case "cancel":
			return m, finished, e.giveUp(c, "cancelado", exitCancelled)
		case "error":
			return m, broken, 0
		}
		m = daemon.Msg{}
		select {
		case r := <-ch:
			if r.err != nil {
				return m, lost, 0
			}
			m = r.m
		case <-limit:
			if p := e.earlier; p != nil { // no hay tiempo de comprobarlo: vale lo de allí (R-29)
				return m, finished, e.unchecked(c, "no quedaba espera para repetirlo aquí")
			}
			_ = c.Send(daemon.Msg{T: "done", State: "abandonado", Exit: ExitRetry})
			e.s.Error("QUEUE_TIMEOUT", fmt.Sprintf("#%d sigue en cola tras %s: %s", e.id, text.Duration(e.o.MaxWait), reason))
			return m, finished, ExitRetry
		case s := <-e.signalsOf:
			return m, finished, e.giveUp(c, "cancelado", 128+int(s.(syscall.Signal)))
		}
	}
}

// dejar termina un trabajo que esperaba en la cola. Si esperaba para comprobarse, se
// enseña lo que salió en el otro equipo (R-31).
func (e *execution) giveUp(c *Connection, state string, code int) int {
	_ = c.Send(daemon.Msg{T: "done", State: state, Exit: code})
	if e.earlier != nil {
		e.earlier.collected.Discard()
		e.earlier.output.show()
		e.s.phase("aviso", fields{"id": e.id, "comprobado": false}, "  lo de arriba es de %s y no se llegó a comprobar aquí", e.earlier.adm.Machine)
	}
	e.s.phase("resultado", fields{"id": e.id, "estado": state, "exit_code": code}, "■ #%d %s en la cola", e.id, state)
	return code
}

// seGuarda: mientras no se sepa cuál vale, un agente no ve dos salidas (R-31).
func (e *execution) isHeld(firstRun *daemon.FirstRun) bool {
	return e.canRepeat() && (firstRun == nil || !firstRun.Past) && (e.agent || !e.terminal.Output)
}

// seRepite dice si lo que pase en otro equipo se puede comprobar aquí (R-25 y R-29).
func (e *execution) canRepeat() bool {
	return e.repeats && e.o.Host == "" && !e.ped.Forbid && !e.notHere
}

// trasFuera mira cómo fue en otro equipo. Es cierto si ese es el resultado; si no, deja en
// e.ped cómo hay que volver a pedir turno.
func (e *execution) afterAway(p *round) bool {
	m := p.adm
	e.stage("copia", m, time.Duration(p.rem.SyncMS)*time.Millisecond, "")
	if p.rem.DepsMS > 0 {
		e.stage("dependencias", m, time.Duration(p.rem.DepsMS)*time.Millisecond, "")
	}
	if p.err != nil || p.data || p.state == "cancelado" {
		p.collected.Discard()
	}
	var here remote.ErrHere
	switch {
	case p.state == "cancelado" || p.state == "timeout":
		if p.output.show(); p.collected.Error == nil {
			_ = p.collected.Put()
		}
		return true
	case p.data:
		e.ped.Here = "recibe datos por la entrada estándar"
		e.s.phase("aviso", fields{"id": m.ID, "detalle": e.ped.Here}, "↩ #%d %s: corre aquí", m.ID, e.ped.Here)
		return false
	case errors.As(p.err, &here):
		return e.noCopy(p, here.Error(), true)
	case p.err != nil:
		return e.cutOff(p)
	}
	switch p.rem.Stage {
	case remote.StageCopy:
		return e.noCopy(p, p.rem.Detail, false)
	case remote.StageMissing, remote.StageDeps:
		e.missing(p)
		return false
	}
	if p.rem.DepsMS > 0 {
		e.note(daemon.Learned{Peer: m.Key, DidInstall: true})
	}
	p.res, p.fingerprint = e.parse(p.adm.ID)
	e.stage("ejecucion", m, p.lasts(), fmt.Sprintf("exit %d", p.code))
	doubt := e.doubt(p)
	holds := doubt == "" || !e.canRepeat() // si se va a repetir, en el proyecto no se pone nada
	if !e.putInto(p, holds) {
		return false
	}
	if holds {
		if doubt != "" {
			e.remark("Primera vez en %s, sin comprobar: %s.", m.Machine, doubt)
		} else if p.state == "ok" {
			e.note(daemon.Learned{Peer: m.Key, Good: true, Skipped: trial(p).Skipped, Uses: e.uses()})
		}
		p.output.show()
		return true
	}
	e.earlier, e.ped.Recheck, e.repeatedFrom = p, true, m.Machine
	e.s.phase("aviso", fields{"id": m.ID, "maquina": m.Machine, "detalle": doubt, "repite": true}, "⟲ #%d %s: se repite aquí, y vale lo de aquí", m.ID, doubt)
	return false
}

// poner deja en el proyecto lo que ha vuelto. Es falso si no se pudo y hay que repetirlo
// aquí: un build que acaba bien y no deja nada engaña.
func (e *execution) putInto(p *round, ya bool) bool {
	err := p.collected.Error
	if err == nil && ya {
		err = p.collected.Put()
	}
	if err == nil {
		return true
	}
	p.collected.Discard()
	e.s.Notice("SYNC_FAILED", "no se pudieron escribir aquí los ficheros que deja: "+err.Error())
	if e.earlier == nil && e.canRepeat() {
		e.ped.Here = "aquí no se pudieron escribir los ficheros que dejó en " + p.adm.Machine
		return false
	}
	p.code, p.state = max(1, p.code), "fallido"
	return true
}

func trial(p *round) daemon.FirstRun {
	if p.adm.FirstRun == nil {
		return daemon.FirstRun{}
	}
	return *p.adm.FirstRun
}

// duda dice por qué no basta con lo que salió en otro equipo; vacío si basta (R-20, R-27
// y R-30).
func (e *execution) doubt(p *round) string {
	if !e.repeats {
		return ""
	}
	firstRun, r, where := trial(p), p.res, p.adm.Machine
	switch {
	case p.state == "fallido" && !firstRun.Past:
		return "ha fallado en " + where + ", donde nunca había pasado"
	case p.state != "ok":
		return ""
	case e.class.Name == profile.Test && r == nil:
		e.remark("No se sabe cuántos tests corrieron en %s: trun no entiende la salida de %s.", where, e.class.Runner)
	case r != nil && r.Zero():
		return "en " + where + " no corrió ningún test"
	case r != nil && r.Skipped > firstRun.Skipped:
		return fmt.Sprintf("en %s se %s %s", where, map[bool]string{true: "ha omitido", false: "han omitido"}[r.Skipped == 1], text.Plural(r.Skipped, "test", "tests"))
	case e.known && (len(p.rem.StillMissing) > 0 || len(p.leftBehind(e, true)) > 0):
		return "en " + where + " no dejó los ficheros que se esperaban"
	}
	return ""
}

// cortado: se perdió el otro equipo a mitad (R-24 y R-25).
func (e *execution) cutOff(p *round) bool {
	m := p.adm
	e.relaunchedFrom = m.Machine
	e.stage("corte", m, time.Since(p.began), "")
	runs := p.output // lo que se llegó a ver ya no vale
	switch {
	case !e.repeats && p.startMark:
		p.output.show()
		p.code, p.state = ExitCut, "cortado"
		e.s.Error("LINK_LOST", fmt.Sprintf("se cortó la conexión con %s a mitad de #%d, y no se sabe si acabó: un script no se repite solo", m.Machine, m.ID))
		return true
	case e.cuttings > 0 && (e.o.Host != "" || e.ped.Forbid):
		p.output.show()
		p.code, p.state = ExitCut, "cortado"
		e.s.Error("LINK_LOST", fmt.Sprintf("se ha cortado dos veces la conexión, la última con %s", m.Machine))
		return true
	case e.cuttings > 0:
		e.ped.Here = "se ha cortado dos veces en otros equipos"
	case e.o.Host == "" && !e.lost:
		e.avoid(m.Key, "se cortó la conexión")
	}
	e.cuttings++
	what := "se relanza"
	if runs == nil {
		what += "; lo de arriba no vale"
	}
	e.s.phase("aviso", fields{"id": m.ID, "maquina": m.Machine, "detalle": "se cortó la conexión", "relanza": true}, "⟲ #%d se cortó la conexión con %s: %s", m.ID, m.Machine, what)
	return false
}

// sinCopia: el proyecto no llegó. Si el problema es de aquí, mandarlo a otro daría igual.
func (e *execution) noCopy(p *round, detail string, here bool) bool {
	m := p.adm
	e.s.Notice("SYNC_FAILED", fmt.Sprintf("no se pudo copiar el proyecto a %s: %s", m.Machine, detail))
	e.stage("copia", m, time.Since(p.began), "falló: "+detail)
	if here && (e.o.Host != "" || e.ped.Forbid) {
		p.code, p.state = 1, "fallido"
		return true
	}
	if here {
		e.ped.Here = "el proyecto no se puede copiar"
		return false
	}
	e.avoid(m.Key, "falló la copia")
	e.pending = p
	return false
}

// falta: allí no está el programa o no se instalan las dependencias. El trabajo va a otro
// equipo, y ese queda marcado (R-21).
func (e *execution) missing(p *round) {
	m := p.adm
	p.rem.Missing, p.rem.Detail = e.censor.Redact(p.rem.Missing), e.censor.Redact(p.rem.Detail) // salen de lo que escribió, y se guardan
	code, reason := "REMOTE_PATH_MISSING", "no tiene "+p.rem.Missing
	if p.rem.Missing == "" {
		reason = "le falta algún programa"
	}
	if p.rem.Stage == remote.StageDeps {
		code, reason = "DEPS_INSTALL_FAILED", "no se instalan las dependencias ("+p.rem.Detail+")"
	}
	says := ""
	if u := lastLine(p.rem.Output); u != "" && p.rem.Stage == remote.StageDeps {
		says = ": " + e.censor.Redact(u)
	}
	e.s.Notice(code, m.Machine+": "+reason+says)
	e.stage("falta", m, time.Since(p.began), reason)
	e.note(daemon.Learned{Peer: m.Key, Mark: &plan.Mark{Project: e.ped.Project, Reason: reason, Missing: p.rem.Missing, Lock: e.ped.Lock}})
	e.avoid(m.Key, reason)
	e.ped.WasMissing = true
	e.pending = p
}

func lastLine(b []byte) string {
	ls := strings.Split(strings.TrimSpace(string(b)), "\n")
	return strings.TrimSpace(ls[len(ls)-1])
}

func (e *execution) avoid(key, reason string) {
	if e.ped.Avoid == nil {
		e.ped.Avoid = map[string]string{}
	}
	e.ped.Avoid[key] = reason
}

// sinSitio: ningún equipo va a poder con el trabajo.
func (e *execution) noRoom(c *Connection, m daemon.Msg) int {
	if e.earlier != nil { // este equipo no puede comprobarlo (R-29)
		return e.unchecked(c, m.Reason)
	}
	if p := e.pending; p != nil && m.Code == plan.NoOther { // vale lo que falló allí (R-7)
		p.output.show()
		os.Stderr.Write(p.rem.Output)
		p.code, p.state = max(1, p.rem.Code), "fallido"
		e.remark("Falló en %s, y no queda otro equipo donde probar: %s.", p.adm.Machine, m.Reason)
		return e.finish(c, p)
	}
	code, why := ExitRetry, m.Code
	if why == plan.NoOther {
		why = "LINK_LOST"
		if code = ExitCut; e.ped.Forbid {
			why, code = plan.NoFallback, ExitRetry
		}
	}
	_ = c.Send(daemon.Msg{T: "done", State: "abandonado", Exit: code})
	e.s.Error(why, fmt.Sprintf("#%d no ha podido correr: %s", e.id, m.Reason))
	return code
}

// sinComprobar: vale lo que salió en el otro equipo, y se dice.
func (e *execution) unchecked(c *Connection, why string) int {
	p := e.earlier
	e.putInto(p, true)
	e.earlier, e.repeatedFrom = nil, ""
	p.output.show()
	e.remark("Primera vez en %s, sin comprobar: %s.", p.adm.Machine, why)
	return e.finish(c, p)
}

// aqui ejecuta en este equipo: porque le toca, porque nada más puede o para comprobar lo
// que salió en otro.
func (e *execution) here(c *Connection, ch <-chan response, m daemon.Msg, waits time.Duration) int {
	if !exists(e.argv[0], e.vars) {
		_ = c.Send(daemon.Msg{T: "done", State: "fallido", Exit: ExitNotFound})
		if e.earlier.show(); e.earlier != nil {
			e.earlier.collected.Discard()
		}
		e.s.Error("COMMAND_NOT_FOUND", "no se encuentra el comando "+e.argv[0])
		return ExitNotFound
	}
	equal := true
	if v := e.earlier; v != nil {
		v.collected.Discard() // lo que vino de allí no se mezcla con lo de aquí
		if f, err := e.origin.TakeSnapshot(context.Background()); err == nil {
			equal = f.Commit == v.commit
		}
	}
	p := e.runHere(c, ch, m, waits)
	e.stage("ejecucion", m, p.lasts(), fmt.Sprintf("exit %d", p.code))
	if v := e.earlier; v != nil {
		e.compare(v, p, equal)
	}
	if m.Last && e.class.LocalFallback == "avisar" {
		e.remark("No equivalente: corrió aquí porque ningún otro equipo podía (%s).", m.Before)
	}
	if m.Last {
		e.fallback = m.Before
	}
	if q := e.staying; q.how != "" && !e.o.Local {
		e.remark("No salió de este equipo: %s. Para que pueda, declara %s.", q.why, q.how)
	} else if q.sayIt && !e.o.Local {
		e.remark("No salió de este equipo: %s.", q.why)
	}
	return e.finish(c, p)
}

func (p *round) show() {
	if p != nil {
		p.output.show()
	}
}

// comparar decide, con las dos ejecuciones, si el otro equipo sirve para este trabajo
// (R-20 y R-27). Vale siempre la de aquí.
func (e *execution) compare(there, here *round, equal bool) {
	where := there.adm.Machine
	if here.state == "cancelado" {
		there.output.show()
		e.remark("Lo de %s no se llegó a comprobar aquí.", where)
		return
	}
	good := daemon.Learned{Peer: there.adm.Key, Good: true, Uses: e.uses()}
	if there.res != nil {
		good.Skipped = there.res.Skipped
	}
	what := func(p *round) string {
		switch {
		case p.state == "timeout":
			return "se agota el tiempo"
		case p.res != nil && p.res.Failed > 0:
			return map[bool]string{true: "falla ", false: "fallan "}[p.res.Failed == 1] + text.Plural(p.res.Failed, "test", "tests")
		case p.code != 0:
			return fmt.Sprintf("sale %d", p.code)
		case p.res != nil && p.res.Skipped > 0:
			return fmt.Sprintf("pasa, con %s", text.Plural(p.res.Skipped, "test omitido", "tests omitidos"))
		}
		return "pasa"
	}
	digest := fmt.Sprintf("allí %s y aquí %s", what(there), what(here))
	better, knowledge, stays := e.betterHere(there, here)
	switch {
	case stays != "" && here.state == "ok":
		e.note(daemon.Learned{Stays: stays})
		e.remark("Repetido aquí: en %s no dejó los ficheros que trun conoce. Desde ahora se queda aquí; para que salga, declara %s.", where, stays)
	case !equal:
		e.remark("Repetido aquí: %s. El código cambió entre las dos, así que no dice nada de %s.", digest, where)
	case here.state == "timeout":
		e.remark("Repetido aquí: %s.", digest)
	case !knowledge:
		e.remark("Repetido aquí: %s, y no se sabe si es por lo mismo. La próxima vez se vuelve a comprobar.", digest)
	case better:
		only := there.state != "ok" && onlyThatOne(e.class.Runner, there.res)
		e.note(daemon.Learned{Peer: there.adm.Key, Mark: &plan.Mark{Project: e.ped.Project, Fingerprint: e.ped.Fingerprint, Only: only, Runner: e.class.Runner, Lock: e.ped.Lock, Toml: e.ped.Toml, Reason: digest}})
		what := e.class.Runner + " de este proyecto"
		if only {
			what = "este comando"
		}
		e.remark("Repetido aquí: %s. %s deja de recibir %s durante un día.", digest, where, what)
		if env := e.origin.Secrets(context.Background()); len(env) > 0 {
			e.remark("Puede ser por %s, que no se copia: declara %s.", env[0], e.include(env))
		}
	default:
		e.note(good)
		e.remark("Repetido aquí: sale lo mismo que en %s, que queda por bueno para este comando.", where)
	}
}

// soloEse: lo que falló allí es cosa de ese comando y no dice nada de los demás del mismo
// runner. Cada página de Playwright falla por lo suyo, como las letras o el teclado; y sin
// cargar ningún test, lo más probable es que sea una ruta o un fichero de ese comando.
func onlyThatOne(runner string, r *outcome.Digest) bool {
	return runner == "playwright" || notLoaded(runner, r)
}

// sinCargar: el runner de tests falló sin llegar a cargar ninguno. Si ni siquiera arranca,
// por ejemplo por una ruta que allí no existe, tampoco hay resumen.
func notLoaded(runner string, r *outcome.Digest) bool {
	if r == nil {
		return outcome.Knows(runner)
	}
	return r.Zero() && r.Skipped == 0
}

// mejorAqui dice si aquí ha ido mejor que allí, si es que se puede saber; o, en un build
// que dejó otros ficheros, qué habría que declarar.
func (e *execution) betterHere(there, here *round) (better, knowledge bool, stays string) {
	a, b := there.res, here.res
	if there.state == "ok" {
		if a == nil {
			kept := slices.Clone(e.outputs)
			kept = slices.DeleteFunc(kept, func(s string) bool { return slices.Contains(there.rem.StillMissing, s) })
			return here.state != "ok", true, e.declare(e.toToml(append(kept, there.leftBehind(e, true)...)))
		}
		return here.state != "ok" || b != nil && (b.Skipped < a.Skipped || a.Zero() && !b.Zero()), true, ""
	}
	if here.state == "ok" {
		return true, true, ""
	}
	// Los dos fallan. Sin tests fallidos que comparar, como al no poder ni cargarlos, un
	// código distinto de cero no dice que sea por lo mismo.
	present := func(r *outcome.Digest) bool { return r != nil && r.Failed > 0 }
	switch {
	case !present(a) && !present(b):
		return false, there.code == here.code && there.fingerprint == here.fingerprint, ""
	case !present(a):
		return true, true, "" // aquí al menos llegaron a correr
	case !present(b):
		return false, false, ""
	}
	if len(a.Failures) == a.Failed && len(b.Failures) == b.Failed { // con los nombres se sabe seguro
		key := func(f outcome.Failure) string { return f.File + "\n" + f.Test }
		for _, f := range a.Failures {
			if !slices.ContainsFunc(b.Failures, func(g outcome.Failure) bool { return key(g) == key(f) }) {
				return true, true, ""
			}
		}
		return false, true, ""
	}
	return b.Failed < a.Failed, true, ""
}

// usa son los programas del comando, para quitar la marca de que alguno faltaba.
func (e *execution) uses() []string {
	return append(slices.Clone(e.ped.Tools), filepath.Base(e.argv[0]))
}

// apuntar cuenta a trund lo aprendido. Si no se puede, la próxima vez se aprende otra vez.
func (e *execution) note(a daemon.Learned) {
	a.Project, a.Fingerprint, a.Runner = e.ped.Project, e.ped.Fingerprint, e.class.Runner
	_, _ = Ask(daemon.Msg{T: "mark", Learned: &a})
}

func (e *execution) remark(f string, a ...any) { e.remarks = append(e.remarks, fmt.Sprintf(f, a...)) }

// acabar cierra el trabajo con el resultado que vale.
func (e *execution) finish(c *Connection, p *round) int {
	if p.away {
		e.remarksFromAway(p)
	}
	end := daemon.Msg{T: "done", State: p.state, Exit: p.code, Tests: p.res, Job: e.doneCh(p)}
	if !c.Terminate(end) {
		defer p.note(end)
	}
	e.digest(p)
	if !e.o.JSON && Person() {
		Warn(p.adm.Notices)
	}
	return p.code
}

// apuntar deja en el historial cómo acabó un trabajo si trund se paró mientras: sin esto
// constaría como cancelado, también en los demás equipos.
func (p *round) note(end daemon.Msg) {
	if p.joined == nil {
		return
	}
	p.joined.Adopt = true
	for range 3 {
		c, err := dial()
		if err != nil {
			break
		}
		listen(c)
		fine := c.Send(*p.joined) == nil && c.Terminate(end) // ya ha vuelto
		if c.Close(); fine {
			return
		}
		time.Sleep(100 * time.Millisecond) // aún se está parando
	}
	if h, err := history.Open(); err == nil {
		defer h.Shut()
		t := p.joined.Job
		end.Record(t)
		if t.End.IsZero() {
			t.End = p.end
		}
		_ = h.Save(t)
	}
}

func (e *execution) doneCh(p *round) *history.Job {
	m := p.adm
	for _, n := range e.remarks {
		e.stage("nota", daemon.Msg{}, 0, n)
	}
	return &history.Job{Key: m.Key, Machine: m.Machine, Network: m.Network, StartedAt: p.began, End: p.end, CoresGranted: m.Cores,
		OSLimit: m.Limit.TextLine, CmdFinal: p.cmd, SyncMS: p.rem.SyncMS, DepsMS: p.rem.DepsMS, SnapshotID: p.commit, LocalFallback: e.fallback,
		RelaunchedFrom: e.relaunchedFrom, RepeatedFrom: e.repeatedFrom, Journey: e.journey}
}

// notasDeFuera cuenta lo que hay que saber de un resultado que viene de otro equipo.
func (e *execution) remarksFromAway(p *round) {
	where := p.adm.Machine
	if p.rem.Stage != "" || p.state == "cortado" {
		return
	}
	if n := p.leftBehind(e, e.blindly); len(n) > 0 {
		e.s.Notice("FILES_LEFT", fmt.Sprintf("el trabajo creó o cambió ficheros en %s que no han vuelto: %s", where, list(n)))
	}
	if len(p.collected.LeftAlone) > 0 {
		e.remark("No se ha sobrescrito %s: git lo sigue.", list(p.collected.LeftAlone))
	}
	if len(p.collected.Touched) > 0 {
		e.remark("No se ha sobrescrito %s: ha cambiado aquí mientras tanto.", list(p.collected.Touched))
	}
	if p.collected.Guest != "" {
		e.s.Notice("FOREIGN_BINARIES", fmt.Sprintf("lo que ha vuelto de %s lleva programas de otro sistema, como %s", where, p.collected.Guest))
	}
	if p.state != "fallido" {
		return
	}
	if env := e.origin.Secrets(context.Background()); len(env) > 0 {
		e.remark("Aquí hay un %s que no se copia: si hace falta, declara %s.", env[0], e.include(env))
	}
	e.remark("Para comprobarlo aquí: trun --local %s", e.censor.Redact(e.original))
}
