package cliente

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

func (e *ejecucion) encolar() int {
	if cod := e.saludar(); cod != 0 {
		return cod
	}
	for {
		c, m, err := (*Connection)(nil), daemon.Msg{}, e.sinTrund
		if err == nil {
			c, m, err = AskFor(e.solicitud("run"))
		}
		if err != nil {
			e.s.Notice("DAEMON_UNAVAILABLE", err.Error())
			return e.sinDaemon()
		}
		e.perdido = false
		cod, acabado := e.vueltas(c, m)
		c.Close()
		if acabado {
			return cod
		}
		// trund se reinició mientras esperábamos, o con el trabajo en otro equipo: se
		// vuelve a pedir turno.
	}
}

// que dice cómo terminó la espera en la cola.
type what int

const (
	turno   what = iota // le ha tocado, o ya no puede correr
	perdido             // se perdió trund
	acabado             // cancelado o abandonado
	averia              // trund contesta con un error
)

// vueltas lleva el trabajo hasta su resultado. acabado es falso si se perdió trund.
func (e *ejecucion) vueltas(c *Connection, m daemon.Msg) (cod int, end bool) {
	ch := escuchar(c)
	for {
		t0 := time.Now()
		m, q, cod := e.await(c, ch, m)
		waits := time.Since(t0)
		e.esperado += waits
		switch q {
		case perdido:
			return 0, false
		case acabado:
			return cod, true
		case averia:
			e.s.Notice("DAEMON_UNAVAILABLE", m.Error)
			return e.sinDaemon(), true
		}
		e.etapa("espera", daemon.Msg{}, waits, "")
		if m.T == "none" {
			return e.sinSitio(c, m), true
		}
		e.noAqui = m.NotHere != ""
		e.etapa("dado", m, 0, strings.TrimSuffix(m.Reason+"; "+m.Before, "; "))
		if m.Notice != "" {
			e.s.fase("aviso", campos{"id": m.ID, "detalle": m.Notice}, "⚠ %s", m.Notice)
		}
		if !m.Away {
			return e.aqui(c, ch, m, waits), true
		}
		p := e.correrFuera(c, ch, m, waits)
		if e.trasFuera(p) {
			return e.acabar(c, p), true
		}
		if e.perdido || c.Send(daemon.Msg{T: "again", Request: &e.ped}) != nil {
			return 0, false
		}
	}
}

// esperar atiende la cola hasta que al trabajo le toca, o no va a tocarle.
func (e *ejecucion) await(c *Connection, ch <-chan respuesta, m daemon.Msg) (daemon.Msg, what, int) {
	var limite <-chan time.Time
	if e.o.MaxWait >= 0 { // cuenta solo lo que se espera, no lo que se ejecuta
		limite = time.After(max(0, e.o.MaxWait-e.esperado))
	}
	reason := m.Reason
	for {
		if m.ID != 0 {
			e.id = m.ID
			callar()
		}
		switch m.T {
		case "admit", "none":
			return m, turno, 0
		case "queued":
			reason = m.Reason
			if m.Position == 0 { // solo dice que ha llegado
				break
			}
			enCurso := "nada en ejecución"
			if len(m.Running) > 0 {
				enCurso = "en ejecución: " + strings.Join(m.Running, ", ")
			}
			e.s.fase("cola", campos{"id": m.ID, "posicion": m.Position, "motivo": m.Reason, "en_curso": m.Running, "cpu": int(m.CPU)},
				"⏳ #%d en cola, puesto %d · %s · %s · CPU %.0f %%", m.ID, m.Position, m.Reason, enCurso, m.CPU)
		case "cancel":
			return m, acabado, e.dejar(c, "cancelado", salidaCancelado)
		case "error":
			return m, averia, 0
		}
		m = daemon.Msg{}
		select {
		case r := <-ch:
			if r.err != nil {
				return m, perdido, 0
			}
			m = r.m
		case <-limite:
			if p := e.previa; p != nil { // no hay tiempo de comprobarlo: vale lo de allí (R-29)
				return m, acabado, e.sinComprobar(c, "no quedaba espera para repetirlo aquí")
			}
			_ = c.Send(daemon.Msg{T: "done", State: "abandonado", Exit: ExitRetry})
			e.s.Error("QUEUE_TIMEOUT", fmt.Sprintf("#%d sigue en cola tras %s: %s", e.id, texto.Duration(e.o.MaxWait), reason))
			return m, acabado, ExitRetry
		case s := <-e.senales:
			return m, acabado, e.dejar(c, "cancelado", 128+int(s.(syscall.Signal)))
		}
	}
}

// dejar termina un trabajo que esperaba en la cola. Si esperaba para comprobarse, se
// enseña lo que salió en el otro equipo (R-31).
func (e *ejecucion) dejar(c *Connection, estado string, cod int) int {
	_ = c.Send(daemon.Msg{T: "done", State: estado, Exit: cod})
	if e.previa != nil {
		e.previa.rec.Discard()
		e.previa.salida.ver()
		e.s.fase("aviso", campos{"id": e.id, "comprobado": false}, "  lo de arriba es de %s y no se llegó a comprobar aquí", e.previa.adm.Machine)
	}
	e.s.fase("resultado", campos{"id": e.id, "estado": estado, "exit_code": cod}, "■ #%d %s en la cola", e.id, estado)
	return cod
}

// seGuarda: mientras no se sepa cuál vale, un agente no ve dos salidas (R-31).
func (e *ejecucion) seGuarda(est *daemon.FirstRun) bool {
	return e.seRepite() && (est == nil || !est.Past) && (e.agente || !e.terminal.Output)
}

// seRepite dice si lo que pase en otro equipo se puede comprobar aquí (R-25 y R-29).
func (e *ejecucion) seRepite() bool {
	return e.repite && e.o.Host == "" && !e.ped.Forbid && !e.noAqui
}

// trasFuera mira cómo fue en otro equipo. Es cierto si ese es el resultado; si no, deja en
// e.ped cómo hay que volver a pedir turno.
func (e *ejecucion) trasFuera(p *pasada) bool {
	m := p.adm
	e.etapa("copia", m, time.Duration(p.rem.SyncMS)*time.Millisecond, "")
	if p.rem.DepsMS > 0 {
		e.etapa("dependencias", m, time.Duration(p.rem.DepsMS)*time.Millisecond, "")
	}
	if p.err != nil || p.datos || p.estado == "cancelado" {
		p.rec.Discard()
	}
	var aqui remoto.ErrHere
	switch {
	case p.estado == "cancelado" || p.estado == "timeout":
		if p.salida.ver(); p.rec.Error == nil {
			_ = p.rec.Put()
		}
		return true
	case p.datos:
		e.ped.Here = "recibe datos por la entrada estándar"
		e.s.fase("aviso", campos{"id": m.ID, "detalle": e.ped.Here}, "↩ #%d %s: corre aquí", m.ID, e.ped.Here)
		return false
	case errors.As(p.err, &aqui):
		return e.sinCopia(p, aqui.Error(), true)
	case p.err != nil:
		return e.cortado(p)
	}
	switch p.rem.Stage {
	case remoto.StageCopy:
		return e.sinCopia(p, p.rem.Detail, false)
	case remoto.StageMissing, remoto.StageDeps:
		e.missing(p)
		return false
	}
	if p.rem.DepsMS > 0 {
		e.apuntar(daemon.Learned{Peer: m.Key, DidInstall: true})
	}
	p.res, p.huella = e.analizar(p.adm.ID)
	e.etapa("ejecucion", m, p.dura(), fmt.Sprintf("exit %d", p.cod))
	duda := e.duda(p)
	holds := duda == "" || !e.seRepite() // si se va a repetir, en el proyecto no se pone nada
	if !e.poner(p, holds) {
		return false
	}
	if holds {
		if duda != "" {
			e.nota("Primera vez en %s, sin comprobar: %s.", m.Machine, duda)
		} else if p.estado == "ok" {
			e.apuntar(daemon.Learned{Peer: m.Key, Good: true, Skipped: estreno(p).Skipped, Uses: e.usa()})
		}
		p.salida.ver()
		return true
	}
	e.previa, e.ped.Recheck, e.repetido = p, true, m.Machine
	e.s.fase("aviso", campos{"id": m.ID, "maquina": m.Machine, "detalle": duda, "repite": true}, "⟲ #%d %s: se repite aquí, y vale lo de aquí", m.ID, duda)
	return false
}

// poner deja en el proyecto lo que ha vuelto. Es falso si no se pudo y hay que repetirlo
// aquí: un build que acaba bien y no deja nada engaña.
func (e *ejecucion) poner(p *pasada, ya bool) bool {
	err := p.rec.Error
	if err == nil && ya {
		err = p.rec.Put()
	}
	if err == nil {
		return true
	}
	p.rec.Discard()
	e.s.Notice("SYNC_FAILED", "no se pudieron escribir aquí los ficheros que deja: "+err.Error())
	if e.previa == nil && e.seRepite() {
		e.ped.Here = "aquí no se pudieron escribir los ficheros que dejó en " + p.adm.Machine
		return false
	}
	p.cod, p.estado = max(1, p.cod), "fallido"
	return true
}

func estreno(p *pasada) daemon.FirstRun {
	if p.adm.FirstRun == nil {
		return daemon.FirstRun{}
	}
	return *p.adm.FirstRun
}

// duda dice por qué no basta con lo que salió en otro equipo; vacío si basta (R-20, R-27
// y R-30).
func (e *ejecucion) duda(p *pasada) string {
	if !e.repite {
		return ""
	}
	est, r, donde := estreno(p), p.res, p.adm.Machine
	switch {
	case p.estado == "fallido" && !est.Past:
		return "ha fallado en " + donde + ", donde nunca había pasado"
	case p.estado != "ok":
		return ""
	case e.clase.Name == perfil.Test && r == nil:
		e.nota("No se sabe cuántos tests corrieron en %s: trun no entiende la salida de %s.", donde, e.clase.Runner)
	case r != nil && r.Zero():
		return "en " + donde + " no corrió ningún test"
	case r != nil && r.Skipped > est.Skipped:
		return fmt.Sprintf("en %s se %s %s", donde, map[bool]string{true: "ha omitido", false: "han omitido"}[r.Skipped == 1], texto.Plural(r.Skipped, "test", "tests"))
	case e.conocidas && (len(p.rem.StillMissing) > 0 || len(p.quedaron(e, true)) > 0):
		return "en " + donde + " no dejó los ficheros que se esperaban"
	}
	return ""
}

// cortado: se perdió el otro equipo a mitad (R-24 y R-25).
func (e *ejecucion) cortado(p *pasada) bool {
	m := p.adm
	e.relanzado = m.Machine
	e.etapa("corte", m, time.Since(p.inicio), "")
	corre := p.salida // lo que se llegó a ver ya no vale
	switch {
	case !e.repite && p.arranco:
		p.salida.ver()
		p.cod, p.estado = ExitCut, "cortado"
		e.s.Error("LINK_LOST", fmt.Sprintf("se cortó la conexión con %s a mitad de #%d, y no se sabe si acabó: un script no se repite solo", m.Machine, m.ID))
		return true
	case e.cortes > 0 && (e.o.Host != "" || e.ped.Forbid):
		p.salida.ver()
		p.cod, p.estado = ExitCut, "cortado"
		e.s.Error("LINK_LOST", fmt.Sprintf("se ha cortado dos veces la conexión, la última con %s", m.Machine))
		return true
	case e.cortes > 0:
		e.ped.Here = "se ha cortado dos veces en otros equipos"
	case e.o.Host == "" && !e.perdido:
		e.evitar(m.Key, "se cortó la conexión")
	}
	e.cortes++
	what := "se relanza"
	if corre == nil {
		what += "; lo de arriba no vale"
	}
	e.s.fase("aviso", campos{"id": m.ID, "maquina": m.Machine, "detalle": "se cortó la conexión", "relanza": true}, "⟲ #%d se cortó la conexión con %s: %s", m.ID, m.Machine, what)
	return false
}

// sinCopia: el proyecto no llegó. Si el problema es de aquí, mandarlo a otro daría igual.
func (e *ejecucion) sinCopia(p *pasada, detalle string, aqui bool) bool {
	m := p.adm
	e.s.Notice("SYNC_FAILED", fmt.Sprintf("no se pudo copiar el proyecto a %s: %s", m.Machine, detalle))
	e.etapa("copia", m, time.Since(p.inicio), "falló: "+detalle)
	if aqui && (e.o.Host != "" || e.ped.Forbid) {
		p.cod, p.estado = 1, "fallido"
		return true
	}
	if aqui {
		e.ped.Here = "el proyecto no se puede copiar"
		return false
	}
	e.evitar(m.Key, "falló la copia")
	e.pendiente = p
	return false
}

// falta: allí no está el programa o no se instalan las dependencias. El trabajo va a otro
// equipo, y ese queda marcado (R-21).
func (e *ejecucion) missing(p *pasada) {
	m := p.adm
	p.rem.Missing, p.rem.Detail = e.censor.Redact(p.rem.Missing), e.censor.Redact(p.rem.Detail) // salen de lo que escribió, y se guardan
	cod, reason := "REMOTE_PATH_MISSING", "no tiene "+p.rem.Missing
	if p.rem.Missing == "" {
		reason = "le falta algún programa"
	}
	if p.rem.Stage == remoto.StageDeps {
		cod, reason = "DEPS_INSTALL_FAILED", "no se instalan las dependencias ("+p.rem.Detail+")"
	}
	dice := ""
	if u := ultimaLinea(p.rem.Output); u != "" && p.rem.Stage == remoto.StageDeps {
		dice = ": " + e.censor.Redact(u)
	}
	e.s.Notice(cod, m.Machine+": "+reason+dice)
	e.etapa("falta", m, time.Since(p.inicio), reason)
	e.apuntar(daemon.Learned{Peer: m.Key, Mark: &plan.Mark{Project: e.ped.Project, Reason: reason, Missing: p.rem.Missing, Lock: e.ped.Lock}})
	e.evitar(m.Key, reason)
	e.ped.WasMissing = true
	e.pendiente = p
}

func ultimaLinea(b []byte) string {
	ls := strings.Split(strings.TrimSpace(string(b)), "\n")
	return strings.TrimSpace(ls[len(ls)-1])
}

func (e *ejecucion) evitar(key, reason string) {
	if e.ped.Avoid == nil {
		e.ped.Avoid = map[string]string{}
	}
	e.ped.Avoid[key] = reason
}

// sinSitio: ningún equipo va a poder con el trabajo.
func (e *ejecucion) sinSitio(c *Connection, m daemon.Msg) int {
	if e.previa != nil { // este equipo no puede comprobarlo (R-29)
		return e.sinComprobar(c, m.Reason)
	}
	if p := e.pendiente; p != nil && m.Code == plan.NoOther { // vale lo que falló allí (R-7)
		p.salida.ver()
		os.Stderr.Write(p.rem.Output)
		p.cod, p.estado = max(1, p.rem.Code), "fallido"
		e.nota("Falló en %s, y no queda otro equipo donde probar: %s.", p.adm.Machine, m.Reason)
		return e.acabar(c, p)
	}
	cod, codigo := ExitRetry, m.Code
	if codigo == plan.NoOther {
		codigo = "LINK_LOST"
		if cod = ExitCut; e.ped.Forbid {
			codigo, cod = plan.NoFallback, ExitRetry
		}
	}
	_ = c.Send(daemon.Msg{T: "done", State: "abandonado", Exit: cod})
	e.s.Error(codigo, fmt.Sprintf("#%d no ha podido correr: %s", e.id, m.Reason))
	return cod
}

// sinComprobar: vale lo que salió en el otro equipo, y se dice.
func (e *ejecucion) sinComprobar(c *Connection, why string) int {
	p := e.previa
	e.poner(p, true)
	e.previa, e.repetido = nil, ""
	p.salida.ver()
	e.nota("Primera vez en %s, sin comprobar: %s.", p.adm.Machine, why)
	return e.acabar(c, p)
}

// aqui ejecuta en este equipo: porque le toca, porque nada más puede o para comprobar lo
// que salió en otro.
func (e *ejecucion) aqui(c *Connection, ch <-chan respuesta, m daemon.Msg, waits time.Duration) int {
	if !existe(e.argv[0], e.vars) {
		_ = c.Send(daemon.Msg{T: "done", State: "fallido", Exit: ExitNotFound})
		if e.previa.ver(); e.previa != nil {
			e.previa.rec.Discard()
		}
		e.s.Error("COMMAND_NOT_FOUND", "no se encuentra el comando "+e.argv[0])
		return ExitNotFound
	}
	igual := true
	if v := e.previa; v != nil {
		v.rec.Discard() // lo que vino de allí no se mezcla con lo de aquí
		if f, err := e.origen.TakeSnapshot(context.Background()); err == nil {
			igual = f.Commit == v.commit
		}
	}
	p := e.correrAqui(c, ch, m, waits)
	e.etapa("ejecucion", m, p.dura(), fmt.Sprintf("exit %d", p.cod))
	if v := e.previa; v != nil {
		e.compare(v, p, igual)
	}
	if m.Last && e.clase.LocalFallback == "avisar" {
		e.nota("No equivalente: corrió aquí porque ningún otro equipo podía (%s).", m.Before)
	}
	if m.Last {
		e.vuelta = m.Before
	}
	if q := e.quieto; q.como != "" && !e.o.Local {
		e.nota("No salió de este equipo: %s. Para que pueda, declara %s.", q.why, q.como)
	} else if q.dilo && !e.o.Local {
		e.nota("No salió de este equipo: %s.", q.why)
	}
	return e.acabar(c, p)
}

func (p *pasada) ver() {
	if p != nil {
		p.salida.ver()
	}
}

// comparar decide, con las dos ejecuciones, si el otro equipo sirve para este trabajo
// (R-20 y R-27). Vale siempre la de aquí.
func (e *ejecucion) compare(alli, aqui *pasada, igual bool) {
	donde := alli.adm.Machine
	if aqui.estado == "cancelado" {
		alli.salida.ver()
		e.nota("Lo de %s no se llegó a comprobar aquí.", donde)
		return
	}
	bueno := daemon.Learned{Peer: alli.adm.Key, Good: true, Uses: e.usa()}
	if alli.res != nil {
		bueno.Skipped = alli.res.Skipped
	}
	what := func(p *pasada) string {
		switch {
		case p.estado == "timeout":
			return "se agota el tiempo"
		case p.res != nil && p.res.Failed > 0:
			return map[bool]string{true: "falla ", false: "fallan "}[p.res.Failed == 1] + texto.Plural(p.res.Failed, "test", "tests")
		case p.cod != 0:
			return fmt.Sprintf("sale %d", p.cod)
		case p.res != nil && p.res.Skipped > 0:
			return fmt.Sprintf("pasa, con %s", texto.Plural(p.res.Skipped, "test omitido", "tests omitidos"))
		}
		return "pasa"
	}
	resumen := fmt.Sprintf("allí %s y aquí %s", what(alli), what(aqui))
	mejor, sabe, stays := e.mejorAqui(alli, aqui)
	switch {
	case stays != "" && aqui.estado == "ok":
		e.apuntar(daemon.Learned{Stays: stays})
		e.nota("Repetido aquí: en %s no dejó los ficheros que trun conoce. Desde ahora se queda aquí; para que salga, declara %s.", donde, stays)
	case !igual:
		e.nota("Repetido aquí: %s. El código cambió entre las dos, así que no dice nada de %s.", resumen, donde)
	case aqui.estado == "timeout":
		e.nota("Repetido aquí: %s.", resumen)
	case !sabe:
		e.nota("Repetido aquí: %s, y no se sabe si es por lo mismo. La próxima vez se vuelve a comprobar.", resumen)
	case mejor:
		only := alli.estado != "ok" && soloEse(e.clase.Runner, alli.res)
		e.apuntar(daemon.Learned{Peer: alli.adm.Key, Mark: &plan.Mark{Project: e.ped.Project, Fingerprint: e.ped.Fingerprint, Only: only, Runner: e.clase.Runner, Lock: e.ped.Lock, Toml: e.ped.Toml, Reason: resumen}})
		what := e.clase.Runner + " de este proyecto"
		if only {
			what = "este comando"
		}
		e.nota("Repetido aquí: %s. %s deja de recibir %s durante un día.", resumen, donde, what)
		if env := e.origen.Secrets(context.Background()); len(env) > 0 {
			e.nota("Puede ser por %s, que no se copia: declara %s.", env[0], e.incluir(env))
		}
	default:
		e.apuntar(bueno)
		e.nota("Repetido aquí: sale lo mismo que en %s, que queda por bueno para este comando.", donde)
	}
}

// soloEse: lo que falló allí es cosa de ese comando y no dice nada de los demás del mismo
// runner. Cada página de Playwright falla por lo suyo, como las letras o el teclado; y sin
// cargar ningún test, lo más probable es que sea una ruta o un fichero de ese comando.
func soloEse(runner string, r *resultado.Digest) bool {
	return runner == "playwright" || sinCargar(runner, r)
}

// sinCargar: el runner de tests falló sin llegar a cargar ninguno. Si ni siquiera arranca,
// por ejemplo por una ruta que allí no existe, tampoco hay resumen.
func sinCargar(runner string, r *resultado.Digest) bool {
	if r == nil {
		return resultado.Knows(runner)
	}
	return r.Zero() && r.Skipped == 0
}

// mejorAqui dice si aquí ha ido mejor que allí, si es que se puede saber; o, en un build
// que dejó otros ficheros, qué habría que declarar.
func (e *ejecucion) mejorAqui(alli, aqui *pasada) (mejor, sabe bool, stays string) {
	a, b := alli.res, aqui.res
	if alli.estado == "ok" {
		if a == nil {
			sal := slices.Clone(e.salidas)
			sal = slices.DeleteFunc(sal, func(s string) bool { return slices.Contains(alli.rem.StillMissing, s) })
			return aqui.estado != "ok", true, e.declarar(e.enToml(append(sal, alli.quedaron(e, true)...)))
		}
		return aqui.estado != "ok" || b != nil && (b.Skipped < a.Skipped || a.Zero() && !b.Zero()), true, ""
	}
	if aqui.estado == "ok" {
		return true, true, ""
	}
	// Los dos fallan. Sin tests fallidos que comparar, como al no poder ni cargarlos, un
	// código distinto de cero no dice que sea por lo mismo.
	present := func(r *resultado.Digest) bool { return r != nil && r.Failed > 0 }
	switch {
	case !present(a) && !present(b):
		return false, alli.cod == aqui.cod && alli.huella == aqui.huella, ""
	case !present(a):
		return true, true, "" // aquí al menos llegaron a correr
	case !present(b):
		return false, false, ""
	}
	if len(a.Failures) == a.Failed && len(b.Failures) == b.Failed { // con los nombres se sabe seguro
		key := func(f resultado.Failure) string { return f.File + "\n" + f.Test }
		for _, f := range a.Failures {
			if !slices.ContainsFunc(b.Failures, func(g resultado.Failure) bool { return key(g) == key(f) }) {
				return true, true, ""
			}
		}
		return false, true, ""
	}
	return b.Failed < a.Failed, true, ""
}

// usa son los programas del comando, para quitar la marca de que alguno faltaba.
func (e *ejecucion) usa() []string {
	return append(slices.Clone(e.ped.Tools), filepath.Base(e.argv[0]))
}

// apuntar cuenta a trund lo aprendido. Si no se puede, la próxima vez se aprende otra vez.
func (e *ejecucion) apuntar(a daemon.Learned) {
	a.Project, a.Fingerprint, a.Runner = e.ped.Project, e.ped.Fingerprint, e.clase.Runner
	_, _ = Ask(daemon.Msg{T: "mark", Learned: &a})
}

func (e *ejecucion) nota(f string, a ...any) { e.notas = append(e.notas, fmt.Sprintf(f, a...)) }

// acabar cierra el trabajo con el resultado que vale.
func (e *ejecucion) acabar(c *Connection, p *pasada) int {
	if p.fuera {
		e.notasDeFuera(p)
	}
	end := daemon.Msg{T: "done", State: p.estado, Exit: p.cod, Tests: p.res, Job: e.hecho(p)}
	if !c.Terminate(end) {
		defer p.apuntar(end)
	}
	e.resumen(p)
	if !e.o.JSON && Person() {
		Warn(p.adm.Notices)
	}
	return p.cod
}

// apuntar deja en el historial cómo acabó un trabajo si trund se paró mientras: sin esto
// constaría como cancelado, también en los demás equipos.
func (p *pasada) apuntar(end daemon.Msg) {
	if p.alta == nil {
		return
	}
	p.alta.Adopt = true
	for range 3 {
		c, err := marcar()
		if err != nil {
			break
		}
		escuchar(c)
		bien := c.Send(*p.alta) == nil && c.Terminate(end) // ya ha vuelto
		if c.Close(); bien {
			return
		}
		time.Sleep(100 * time.Millisecond) // aún se está parando
	}
	if h, err := historial.Open(); err == nil {
		defer h.Shut()
		t := p.alta.Job
		end.Record(t)
		if t.End.IsZero() {
			t.End = p.end
		}
		_ = h.Save(t)
	}
}

func (e *ejecucion) hecho(p *pasada) *historial.Job {
	m := p.adm
	for _, n := range e.notas {
		e.etapa("nota", daemon.Msg{}, 0, n)
	}
	return &historial.Job{Key: m.Key, Machine: m.Machine, Network: m.Network, StartedAt: p.inicio, End: p.end, CoresGranted: m.Cores,
		OSLimit: m.Limit.TextLine, CmdFinal: p.cmd, SyncMS: p.rem.SyncMS, DepsMS: p.rem.DepsMS, SnapshotID: p.commit, LocalFallback: e.vuelta,
		RelaunchedFrom: e.relanzado, RepeatedFrom: e.repetido, Journey: e.recorrido}
}

// notasDeFuera cuenta lo que hay que saber de un resultado que viene de otro equipo.
func (e *ejecucion) notasDeFuera(p *pasada) {
	donde := p.adm.Machine
	if p.rem.Stage != "" || p.estado == "cortado" {
		return
	}
	if n := p.quedaron(e, e.aCiegas); len(n) > 0 {
		e.s.Notice("FILES_LEFT", fmt.Sprintf("el trabajo creó o cambió ficheros en %s que no han vuelto: %s", donde, lista(n)))
	}
	if len(p.rec.LeftAlone) > 0 {
		e.nota("No se ha sobrescrito %s: git lo sigue.", lista(p.rec.LeftAlone))
	}
	if len(p.rec.Touched) > 0 {
		e.nota("No se ha sobrescrito %s: ha cambiado aquí mientras tanto.", lista(p.rec.Touched))
	}
	if p.rec.Guest != "" {
		e.s.Notice("FOREIGN_BINARIES", fmt.Sprintf("lo que ha vuelto de %s lleva programas de otro sistema, como %s", donde, p.rec.Guest))
	}
	if p.estado != "fallido" {
		return
	}
	if env := e.origen.Secrets(context.Background()); len(env) > 0 {
		e.nota("Aquí hay un %s que no se copia: si hace falta, declara %s.", env[0], e.incluir(env))
	}
	e.nota("Para comprobarlo aquí: trun --local %s", e.censor.Redact(e.original))
}
