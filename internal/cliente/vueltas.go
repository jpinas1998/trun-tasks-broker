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

// A job can go through more than one round: it is cut off, something was missing there or what
// came out on another machine has to be checked here. This file decides which result counts.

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
		// trund restarted while we were waiting, or with the job on another machine: a turn is
		// asked for again.
	}
}

// what says how the wait in the queue ended.
type what int

const (
	turn     what = iota // its turn has come, or it can no longer run
	lost                 // trund was lost
	finished             // cancelled or abandoned
	broken               // trund answers with an error
)

// rounds takes the job to its result. finished is false if trund was lost.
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

// await serves the queue until the job's turn comes, or it is not going to.
func (e *execution) await(c *Connection, ch <-chan response, m daemon.Msg) (daemon.Msg, what, int) {
	var limit <-chan time.Time
	if e.o.MaxWait >= 0 { // it only counts what it waits, not what it runs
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
			if m.Position == 0 { // it only says that it has arrived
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
			if p := e.earlier; p != nil { // there is no time to check it: the one there counts (R-29)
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

// giveUp ends a job that was waiting in the queue. If it was waiting to be checked, what came
// out on the other machine is shown (R-31).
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

// isHeld: while it is not known which one counts, an agent does not see two outputs (R-31).
func (e *execution) isHeld(firstRun *daemon.FirstRun) bool {
	return e.canRepeat() && (firstRun == nil || !firstRun.Past) && (e.agent || !e.terminal.Output)
}

// canRepeat says whether what happens on another machine can be checked here (R-25 and R-29).
func (e *execution) canRepeat() bool {
	return e.repeats && e.o.Host == "" && !e.ped.Forbid && !e.notHere
}

// afterAway looks at how it went on another machine. It is true if that is the result; if not,
// it leaves in e.ped how a turn has to be asked for again.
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
	holds := doubt == "" || !e.canRepeat() // if it is going to be repeated, nothing is put in the project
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

// putInto leaves in the project what has come back. It is false if it could not and it has to be
// repeated here: a build that ends well and leaves nothing is misleading.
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

// doubt says why what came out on another machine is not enough; empty if it is (R-20, R-27 and
// R-30).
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

// cutOff: the other machine was lost halfway (R-24 and R-25).
func (e *execution) cutOff(p *round) bool {
	m := p.adm
	e.relaunchedFrom = m.Machine
	e.stage("corte", m, time.Since(p.began), "")
	runs := p.output // what was seen no longer counts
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

// noCopy: the project did not arrive. If the problem is here, sending it to another would make
// no difference.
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

// missing: the program is not there or the dependencies do not install. The job goes to another
// machine, and that one is marked (R-21).
func (e *execution) missing(p *round) {
	m := p.adm
	p.rem.Missing, p.rem.Detail = e.censor.Redact(p.rem.Missing), e.censor.Redact(p.rem.Detail) // they come from what it wrote, and are stored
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

// noRoom: no machine is going to be able to do the job.
func (e *execution) noRoom(c *Connection, m daemon.Msg) int {
	if e.earlier != nil { // this machine cannot check it (R-29)
		return e.unchecked(c, m.Reason)
	}
	if p := e.pending; p != nil && m.Code == plan.NoOther { // what failed there counts (R-7)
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

// unchecked: what came out on the other machine counts, and it is said.
func (e *execution) unchecked(c *Connection, why string) int {
	p := e.earlier
	e.putInto(p, true)
	e.earlier, e.repeatedFrom = nil, ""
	p.output.show()
	e.remark("Primera vez en %s, sin comprobar: %s.", p.adm.Machine, why)
	return e.finish(c, p)
}

// here runs on this machine: because it is its turn, because nothing else can or to check what
// came out on another.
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
		v.collected.Discard() // what came from there is not mixed with what is here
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

// compare decides, with the two executions, whether the other machine is any good for this job
// (R-20 and R-27). The one here always counts.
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

// onlyThatOne: what failed there is about that command and says nothing of the others of the
// same runner. Each Playwright page fails for its own reasons, such as fonts or the keyboard;
// and when no test was loaded, the most likely thing is a path or a file of that command.
func onlyThatOne(runner string, r *outcome.Digest) bool {
	return runner == "playwright" || notLoaded(runner, r)
}

// notLoaded: the test runner failed without getting to load any. If it does not even start, for
// example because of a path that does not exist there, there is no summary either.
func notLoaded(runner string, r *outcome.Digest) bool {
	if r == nil {
		return outcome.Knows(runner)
	}
	return r.Zero() && r.Skipped == 0
}

// betterHere says whether it went better here than there, if it can be known at all; or, in a
// build that left other files, what would have to be declared.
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
	// Both fail. Without failed tests to compare, as when they could not even be loaded, a code
	// other than zero does not say that it is for the same reason.
	present := func(r *outcome.Digest) bool { return r != nil && r.Failed > 0 }
	switch {
	case !present(a) && !present(b):
		return false, there.code == here.code && there.fingerprint == here.fingerprint, ""
	case !present(a):
		return true, true, "" // here at least they got to run
	case !present(b):
		return false, false, ""
	}
	if len(a.Failures) == a.Failed && len(b.Failures) == b.Failed { // with the names it is known for certain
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

// uses are the programs of the command, to remove the mark that one was missing.
func (e *execution) uses() []string {
	return append(slices.Clone(e.ped.Tools), filepath.Base(e.argv[0]))
}

// note tells trund what was learnt. If it cannot, next time it is learnt again.
func (e *execution) note(a daemon.Learned) {
	a.Project, a.Fingerprint, a.Runner = e.ped.Project, e.ped.Fingerprint, e.class.Runner
	_, _ = Ask(daemon.Msg{T: "mark", Learned: &a})
}

func (e *execution) remark(f string, a ...any) { e.remarks = append(e.remarks, fmt.Sprintf(f, a...)) }

// finish closes the job with the result that counts.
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

// note leaves in the history how a job ended if trund stopped in the meantime: without this it
// would be recorded as cancelled, on the other machines too.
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
		fine := c.Send(*p.joined) == nil && c.Terminate(end) // it has come back
		if c.Close(); fine {
			return
		}
		time.Sleep(100 * time.Millisecond) // it is still stopping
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

// remarksFromAway tells what has to be known about a result that comes from another machine.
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
