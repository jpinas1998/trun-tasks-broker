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
		c, m, err := (*Conexion)(nil), daemon.Mensaje{}, e.sinTrund
		if err == nil {
			c, m, err = Pedir(e.solicitud("run"))
		}
		if err != nil {
			e.s.Aviso("DAEMON_UNAVAILABLE", err.Error())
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
type que int

const (
	turno   que = iota // le ha tocado, o ya no puede correr
	perdido            // se perdió trund
	acabado            // cancelado o abandonado
	averia             // trund contesta con un error
)

// vueltas lleva el trabajo hasta su resultado. acabado es falso si se perdió trund.
func (e *ejecucion) vueltas(c *Conexion, m daemon.Mensaje) (cod int, fin bool) {
	ch := escuchar(c)
	for {
		t0 := time.Now()
		m, q, cod := e.esperar(c, ch, m)
		espera := time.Since(t0)
		e.esperado += espera
		switch q {
		case perdido:
			return 0, false
		case acabado:
			return cod, true
		case averia:
			e.s.Aviso("DAEMON_UNAVAILABLE", m.Error)
			return e.sinDaemon(), true
		}
		e.etapa("espera", daemon.Mensaje{}, espera, "")
		if m.T == "none" {
			return e.sinSitio(c, m), true
		}
		e.noAqui = m.SinAqui != ""
		e.etapa("dado", m, 0, strings.TrimSuffix(m.Motivo+"; "+m.Antes, "; "))
		if m.Aviso != "" {
			e.s.fase("aviso", campos{"id": m.ID, "detalle": m.Aviso}, "⚠ %s", m.Aviso)
		}
		if !m.Fuera {
			return e.aqui(c, ch, m, espera), true
		}
		p := e.correrFuera(c, ch, m, espera)
		if e.trasFuera(p) {
			return e.acabar(c, p), true
		}
		if e.perdido || c.Enviar(daemon.Mensaje{T: "again", Pedido: &e.ped}) != nil {
			return 0, false
		}
	}
}

// esperar atiende la cola hasta que al trabajo le toca, o no va a tocarle.
func (e *ejecucion) esperar(c *Conexion, ch <-chan respuesta, m daemon.Mensaje) (daemon.Mensaje, que, int) {
	var limite <-chan time.Time
	if e.o.MaxEspera >= 0 { // cuenta solo lo que se espera, no lo que se ejecuta
		limite = time.After(max(0, e.o.MaxEspera-e.esperado))
	}
	motivo := m.Motivo
	for {
		if m.ID != 0 {
			e.id = m.ID
			callar()
		}
		switch m.T {
		case "admit", "none":
			return m, turno, 0
		case "queued":
			motivo = m.Motivo
			if m.Posicion == 0 { // solo dice que ha llegado
				break
			}
			enCurso := "nada en ejecución"
			if len(m.EnCurso) > 0 {
				enCurso = "en ejecución: " + strings.Join(m.EnCurso, ", ")
			}
			e.s.fase("cola", campos{"id": m.ID, "posicion": m.Posicion, "motivo": m.Motivo, "en_curso": m.EnCurso, "cpu": int(m.CPU)},
				"⏳ #%d en cola, puesto %d · %s · %s · CPU %.0f %%", m.ID, m.Posicion, m.Motivo, enCurso, m.CPU)
		case "cancel":
			return m, acabado, e.dejar(c, "cancelado", salidaCancelado)
		case "error":
			return m, averia, 0
		}
		m = daemon.Mensaje{}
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
			_ = c.Enviar(daemon.Mensaje{T: "done", Estado: "abandonado", Exit: SalidaReintentar})
			e.s.Error("QUEUE_TIMEOUT", fmt.Sprintf("#%d sigue en cola tras %s: %s", e.id, texto.Duracion(e.o.MaxEspera), motivo))
			return m, acabado, SalidaReintentar
		case s := <-e.senales:
			return m, acabado, e.dejar(c, "cancelado", 128+int(s.(syscall.Signal)))
		}
	}
}

// dejar termina un trabajo que esperaba en la cola. Si esperaba para comprobarse, se
// enseña lo que salió en el otro equipo (R-31).
func (e *ejecucion) dejar(c *Conexion, estado string, cod int) int {
	_ = c.Enviar(daemon.Mensaje{T: "done", Estado: estado, Exit: cod})
	if e.previa != nil {
		e.previa.rec.Tirar()
		e.previa.salida.ver()
		e.s.fase("aviso", campos{"id": e.id, "comprobado": false}, "  lo de arriba es de %s y no se llegó a comprobar aquí", e.previa.adm.Maquina)
	}
	e.s.fase("resultado", campos{"id": e.id, "estado": estado, "exit_code": cod}, "■ #%d %s en la cola", e.id, estado)
	return cod
}

// seGuarda: mientras no se sepa cuál vale, un agente no ve dos salidas (R-31).
func (e *ejecucion) seGuarda(est *daemon.Estreno) bool {
	return e.seRepite() && (est == nil || !est.Pasado) && (e.agente || !e.terminal.Salida)
}

// seRepite dice si lo que pase en otro equipo se puede comprobar aquí (R-25 y R-29).
func (e *ejecucion) seRepite() bool {
	return e.repite && e.o.Host == "" && !e.ped.Prohibir && !e.noAqui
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
		p.rec.Tirar()
	}
	var aqui remoto.ErrAqui
	switch {
	case p.estado == "cancelado" || p.estado == "timeout":
		if p.salida.ver(); p.rec.Error == nil {
			_ = p.rec.Poner()
		}
		return true
	case p.datos:
		e.ped.Aqui = "recibe datos por la entrada estándar"
		e.s.fase("aviso", campos{"id": m.ID, "detalle": e.ped.Aqui}, "↩ #%d %s: corre aquí", m.ID, e.ped.Aqui)
		return false
	case errors.As(p.err, &aqui):
		return e.sinCopia(p, aqui.Error(), true)
	case p.err != nil:
		return e.cortado(p)
	}
	switch p.rem.Etapa {
	case remoto.EtapaCopia:
		return e.sinCopia(p, p.rem.Detalle, false)
	case remoto.EtapaFalta, remoto.EtapaDeps:
		e.falta(p)
		return false
	}
	if p.rem.DepsMS > 0 {
		e.apuntar(daemon.Apunte{Equipo: m.Clave, Instalo: true})
	}
	p.res, p.huella = e.analizar(p.adm.ID)
	e.etapa("ejecucion", m, p.dura(), fmt.Sprintf("exit %d", p.cod))
	duda := e.duda(p)
	vale := duda == "" || !e.seRepite() // si se va a repetir, en el proyecto no se pone nada
	if !e.poner(p, vale) {
		return false
	}
	if vale {
		if duda != "" {
			e.nota("Primera vez en %s, sin comprobar: %s.", m.Maquina, duda)
		} else if p.estado == "ok" {
			e.apuntar(daemon.Apunte{Equipo: m.Clave, Bueno: true, Omitidos: estreno(p).Omitidos, Usa: e.usa()})
		}
		p.salida.ver()
		return true
	}
	e.previa, e.ped.Comprueba, e.repetido = p, true, m.Maquina
	e.s.fase("aviso", campos{"id": m.ID, "maquina": m.Maquina, "detalle": duda, "repite": true}, "⟲ #%d %s: se repite aquí, y vale lo de aquí", m.ID, duda)
	return false
}

// poner deja en el proyecto lo que ha vuelto. Es falso si no se pudo y hay que repetirlo
// aquí: un build que acaba bien y no deja nada engaña.
func (e *ejecucion) poner(p *pasada, ya bool) bool {
	err := p.rec.Error
	if err == nil && ya {
		err = p.rec.Poner()
	}
	if err == nil {
		return true
	}
	p.rec.Tirar()
	e.s.Aviso("SYNC_FAILED", "no se pudieron escribir aquí los ficheros que deja: "+err.Error())
	if e.previa == nil && e.seRepite() {
		e.ped.Aqui = "aquí no se pudieron escribir los ficheros que dejó en " + p.adm.Maquina
		return false
	}
	p.cod, p.estado = max(1, p.cod), "fallido"
	return true
}

func estreno(p *pasada) daemon.Estreno {
	if p.adm.Estreno == nil {
		return daemon.Estreno{}
	}
	return *p.adm.Estreno
}

// duda dice por qué no basta con lo que salió en otro equipo; vacío si basta (R-20, R-27
// y R-30).
func (e *ejecucion) duda(p *pasada) string {
	if !e.repite {
		return ""
	}
	est, r, donde := estreno(p), p.res, p.adm.Maquina
	switch {
	case p.estado == "fallido" && !est.Pasado:
		return "ha fallado en " + donde + ", donde nunca había pasado"
	case p.estado != "ok":
		return ""
	case e.clase.Nombre == perfil.Test && r == nil:
		e.nota("No se sabe cuántos tests corrieron en %s: trun no entiende la salida de %s.", donde, e.clase.Runner)
	case r != nil && r.Cero():
		return "en " + donde + " no corrió ningún test"
	case r != nil && r.Omitidos > est.Omitidos:
		return fmt.Sprintf("en %s se %s %s", donde, map[bool]string{true: "ha omitido", false: "han omitido"}[r.Omitidos == 1], texto.Plural(r.Omitidos, "test", "tests"))
	case e.conocidas && (len(p.rem.Faltan) > 0 || len(p.quedaron(e, true)) > 0):
		return "en " + donde + " no dejó los ficheros que se esperaban"
	}
	return ""
}

// cortado: se perdió el otro equipo a mitad (R-24 y R-25).
func (e *ejecucion) cortado(p *pasada) bool {
	m := p.adm
	e.relanzado = m.Maquina
	e.etapa("corte", m, time.Since(p.inicio), "")
	corre := p.salida // lo que se llegó a ver ya no vale
	switch {
	case !e.repite && p.arranco:
		p.salida.ver()
		p.cod, p.estado = SalidaCorte, "cortado"
		e.s.Error("LINK_LOST", fmt.Sprintf("se cortó la conexión con %s a mitad de #%d, y no se sabe si acabó: un script no se repite solo", m.Maquina, m.ID))
		return true
	case e.cortes > 0 && (e.o.Host != "" || e.ped.Prohibir):
		p.salida.ver()
		p.cod, p.estado = SalidaCorte, "cortado"
		e.s.Error("LINK_LOST", fmt.Sprintf("se ha cortado dos veces la conexión, la última con %s", m.Maquina))
		return true
	case e.cortes > 0:
		e.ped.Aqui = "se ha cortado dos veces en otros equipos"
	case e.o.Host == "" && !e.perdido:
		e.evitar(m.Clave, "se cortó la conexión")
	}
	e.cortes++
	que := "se relanza"
	if corre == nil {
		que += "; lo de arriba no vale"
	}
	e.s.fase("aviso", campos{"id": m.ID, "maquina": m.Maquina, "detalle": "se cortó la conexión", "relanza": true}, "⟲ #%d se cortó la conexión con %s: %s", m.ID, m.Maquina, que)
	return false
}

// sinCopia: el proyecto no llegó. Si el problema es de aquí, mandarlo a otro daría igual.
func (e *ejecucion) sinCopia(p *pasada, detalle string, aqui bool) bool {
	m := p.adm
	e.s.Aviso("SYNC_FAILED", fmt.Sprintf("no se pudo copiar el proyecto a %s: %s", m.Maquina, detalle))
	e.etapa("copia", m, time.Since(p.inicio), "falló: "+detalle)
	if aqui && (e.o.Host != "" || e.ped.Prohibir) {
		p.cod, p.estado = 1, "fallido"
		return true
	}
	if aqui {
		e.ped.Aqui = "el proyecto no se puede copiar"
		return false
	}
	e.evitar(m.Clave, "falló la copia")
	e.pendiente = p
	return false
}

// falta: allí no está el programa o no se instalan las dependencias. El trabajo va a otro
// equipo, y ese queda marcado (R-21).
func (e *ejecucion) falta(p *pasada) {
	m := p.adm
	p.rem.Falta, p.rem.Detalle = e.censor.Limpiar(p.rem.Falta), e.censor.Limpiar(p.rem.Detalle) // salen de lo que escribió, y se guardan
	cod, motivo := "REMOTE_PATH_MISSING", "no tiene "+p.rem.Falta
	if p.rem.Falta == "" {
		motivo = "le falta algún programa"
	}
	if p.rem.Etapa == remoto.EtapaDeps {
		cod, motivo = "DEPS_INSTALL_FAILED", "no se instalan las dependencias ("+p.rem.Detalle+")"
	}
	dice := ""
	if u := ultimaLinea(p.rem.Salida); u != "" && p.rem.Etapa == remoto.EtapaDeps {
		dice = ": " + e.censor.Limpiar(u)
	}
	e.s.Aviso(cod, m.Maquina+": "+motivo+dice)
	e.etapa("falta", m, time.Since(p.inicio), motivo)
	e.apuntar(daemon.Apunte{Equipo: m.Clave, Marca: &plan.Marca{Proyecto: e.ped.Proyecto, Motivo: motivo, Falta: p.rem.Falta, Lock: e.ped.Lock}})
	e.evitar(m.Clave, motivo)
	e.ped.Falto = true
	e.pendiente = p
}

func ultimaLinea(b []byte) string {
	ls := strings.Split(strings.TrimSpace(string(b)), "\n")
	return strings.TrimSpace(ls[len(ls)-1])
}

func (e *ejecucion) evitar(clave, motivo string) {
	if e.ped.Evita == nil {
		e.ped.Evita = map[string]string{}
	}
	e.ped.Evita[clave] = motivo
}

// sinSitio: ningún equipo va a poder con el trabajo.
func (e *ejecucion) sinSitio(c *Conexion, m daemon.Mensaje) int {
	if e.previa != nil { // este equipo no puede comprobarlo (R-29)
		return e.sinComprobar(c, m.Motivo)
	}
	if p := e.pendiente; p != nil && m.Codigo == plan.SinOtro { // vale lo que falló allí (R-7)
		p.salida.ver()
		os.Stderr.Write(p.rem.Salida)
		p.cod, p.estado = max(1, p.rem.Codigo), "fallido"
		e.nota("Falló en %s, y no queda otro equipo donde probar: %s.", p.adm.Maquina, m.Motivo)
		return e.acabar(c, p)
	}
	cod, codigo := SalidaReintentar, m.Codigo
	if codigo == plan.SinOtro {
		codigo = "LINK_LOST"
		if cod = SalidaCorte; e.ped.Prohibir {
			codigo, cod = plan.SinVuelta, SalidaReintentar
		}
	}
	_ = c.Enviar(daemon.Mensaje{T: "done", Estado: "abandonado", Exit: cod})
	e.s.Error(codigo, fmt.Sprintf("#%d no ha podido correr: %s", e.id, m.Motivo))
	return cod
}

// sinComprobar: vale lo que salió en el otro equipo, y se dice.
func (e *ejecucion) sinComprobar(c *Conexion, porque string) int {
	p := e.previa
	e.poner(p, true)
	e.previa, e.repetido = nil, ""
	p.salida.ver()
	e.nota("Primera vez en %s, sin comprobar: %s.", p.adm.Maquina, porque)
	return e.acabar(c, p)
}

// aqui ejecuta en este equipo: porque le toca, porque nada más puede o para comprobar lo
// que salió en otro.
func (e *ejecucion) aqui(c *Conexion, ch <-chan respuesta, m daemon.Mensaje, espera time.Duration) int {
	if !existe(e.argv[0], e.vars) {
		_ = c.Enviar(daemon.Mensaje{T: "done", Estado: "fallido", Exit: SalidaNoExiste})
		if e.previa.ver(); e.previa != nil {
			e.previa.rec.Tirar()
		}
		e.s.Error("COMMAND_NOT_FOUND", "no se encuentra el comando "+e.argv[0])
		return SalidaNoExiste
	}
	igual := true
	if v := e.previa; v != nil {
		v.rec.Tirar() // lo que vino de allí no se mezcla con lo de aquí
		if f, err := e.origen.Fotografiar(context.Background()); err == nil {
			igual = f.Commit == v.commit
		}
	}
	p := e.correrAqui(c, ch, m, espera)
	e.etapa("ejecucion", m, p.dura(), fmt.Sprintf("exit %d", p.cod))
	if v := e.previa; v != nil {
		e.comparar(v, p, igual)
	}
	if m.Ultimo && e.clase.VueltaLocal == "avisar" {
		e.nota("No equivalente: corrió aquí porque ningún otro equipo podía (%s).", m.Antes)
	}
	if m.Ultimo {
		e.vuelta = m.Antes
	}
	if q := e.quieto; q.como != "" && !e.o.Local {
		e.nota("No salió de este equipo: %s. Para que pueda, declara %s.", q.porque, q.como)
	} else if q.dilo && !e.o.Local {
		e.nota("No salió de este equipo: %s.", q.porque)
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
func (e *ejecucion) comparar(alli, aqui *pasada, igual bool) {
	donde := alli.adm.Maquina
	if aqui.estado == "cancelado" {
		alli.salida.ver()
		e.nota("Lo de %s no se llegó a comprobar aquí.", donde)
		return
	}
	bueno := daemon.Apunte{Equipo: alli.adm.Clave, Bueno: true, Usa: e.usa()}
	if alli.res != nil {
		bueno.Omitidos = alli.res.Omitidos
	}
	que := func(p *pasada) string {
		switch {
		case p.estado == "timeout":
			return "se agota el tiempo"
		case p.res != nil && p.res.Fallidos > 0:
			return map[bool]string{true: "falla ", false: "fallan "}[p.res.Fallidos == 1] + texto.Plural(p.res.Fallidos, "test", "tests")
		case p.cod != 0:
			return fmt.Sprintf("sale %d", p.cod)
		case p.res != nil && p.res.Omitidos > 0:
			return fmt.Sprintf("pasa, con %s", texto.Plural(p.res.Omitidos, "test omitido", "tests omitidos"))
		}
		return "pasa"
	}
	resumen := fmt.Sprintf("allí %s y aquí %s", que(alli), que(aqui))
	mejor, sabe, queda := e.mejorAqui(alli, aqui)
	switch {
	case queda != "" && aqui.estado == "ok":
		e.apuntar(daemon.Apunte{Queda: queda})
		e.nota("Repetido aquí: en %s no dejó los ficheros que trun conoce. Desde ahora se queda aquí; para que salga, declara %s.", donde, queda)
	case !igual:
		e.nota("Repetido aquí: %s. El código cambió entre las dos, así que no dice nada de %s.", resumen, donde)
	case aqui.estado == "timeout":
		e.nota("Repetido aquí: %s.", resumen)
	case !sabe:
		e.nota("Repetido aquí: %s, y no se sabe si es por lo mismo. La próxima vez se vuelve a comprobar.", resumen)
	case mejor:
		solo := alli.estado != "ok" && soloEse(e.clase.Runner, alli.res)
		e.apuntar(daemon.Apunte{Equipo: alli.adm.Clave, Marca: &plan.Marca{Proyecto: e.ped.Proyecto, Huella: e.ped.Huella, Solo: solo, Runner: e.clase.Runner, Lock: e.ped.Lock, Toml: e.ped.Toml, Motivo: resumen}})
		que := e.clase.Runner + " de este proyecto"
		if solo {
			que = "este comando"
		}
		e.nota("Repetido aquí: %s. %s deja de recibir %s durante un día.", resumen, donde, que)
		if env := e.origen.Secretos(context.Background()); len(env) > 0 {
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
func soloEse(runner string, r *resultado.Resumen) bool {
	return runner == "playwright" || sinCargar(runner, r)
}

// sinCargar: el runner de tests falló sin llegar a cargar ninguno. Si ni siquiera arranca,
// por ejemplo por una ruta que allí no existe, tampoco hay resumen.
func sinCargar(runner string, r *resultado.Resumen) bool {
	if r == nil {
		return resultado.Conoce(runner)
	}
	return r.Cero() && r.Omitidos == 0
}

// mejorAqui dice si aquí ha ido mejor que allí, si es que se puede saber; o, en un build
// que dejó otros ficheros, qué habría que declarar.
func (e *ejecucion) mejorAqui(alli, aqui *pasada) (mejor, sabe bool, queda string) {
	a, b := alli.res, aqui.res
	if alli.estado == "ok" {
		if a == nil {
			sal := slices.Clone(e.salidas)
			sal = slices.DeleteFunc(sal, func(s string) bool { return slices.Contains(alli.rem.Faltan, s) })
			return aqui.estado != "ok", true, e.declarar(e.enToml(append(sal, alli.quedaron(e, true)...)))
		}
		return aqui.estado != "ok" || b != nil && (b.Omitidos < a.Omitidos || a.Cero() && !b.Cero()), true, ""
	}
	if aqui.estado == "ok" {
		return true, true, ""
	}
	// Los dos fallan. Sin tests fallidos que comparar, como al no poder ni cargarlos, un
	// código distinto de cero no dice que sea por lo mismo.
	hay := func(r *resultado.Resumen) bool { return r != nil && r.Fallidos > 0 }
	switch {
	case !hay(a) && !hay(b):
		return false, alli.cod == aqui.cod && alli.huella == aqui.huella, ""
	case !hay(a):
		return true, true, "" // aquí al menos llegaron a correr
	case !hay(b):
		return false, false, ""
	}
	if len(a.Fallos) == a.Fallidos && len(b.Fallos) == b.Fallidos { // con los nombres se sabe seguro
		clave := func(f resultado.Fallo) string { return f.Fichero + "\n" + f.Test }
		for _, f := range a.Fallos {
			if !slices.ContainsFunc(b.Fallos, func(g resultado.Fallo) bool { return clave(g) == clave(f) }) {
				return true, true, ""
			}
		}
		return false, true, ""
	}
	return b.Fallidos < a.Fallidos, true, ""
}

// usa son los programas del comando, para quitar la marca de que alguno faltaba.
func (e *ejecucion) usa() []string {
	return append(slices.Clone(e.ped.Herramientas), filepath.Base(e.argv[0]))
}

// apuntar cuenta a trund lo aprendido. Si no se puede, la próxima vez se aprende otra vez.
func (e *ejecucion) apuntar(a daemon.Apunte) {
	a.Proyecto, a.Huella, a.Runner = e.ped.Proyecto, e.ped.Huella, e.clase.Runner
	_, _ = Consultar(daemon.Mensaje{T: "mark", Apunte: &a})
}

func (e *ejecucion) nota(f string, a ...any) { e.notas = append(e.notas, fmt.Sprintf(f, a...)) }

// acabar cierra el trabajo con el resultado que vale.
func (e *ejecucion) acabar(c *Conexion, p *pasada) int {
	if p.fuera {
		e.notasDeFuera(p)
	}
	fin := daemon.Mensaje{T: "done", Estado: p.estado, Exit: p.cod, Tests: p.res, Trabajo: e.hecho(p)}
	if !c.Terminar(fin) {
		defer p.apuntar(fin)
	}
	e.resumen(p)
	if !e.o.JSON && Persona() {
		Avisar(p.adm.Avisos)
	}
	return p.cod
}

// apuntar deja en el historial cómo acabó un trabajo si trund se paró mientras: sin esto
// constaría como cancelado, también en los demás equipos.
func (p *pasada) apuntar(fin daemon.Mensaje) {
	if p.alta == nil {
		return
	}
	p.alta.Adoptar = true
	for range 3 {
		c, err := marcar()
		if err != nil {
			break
		}
		escuchar(c)
		bien := c.Enviar(*p.alta) == nil && c.Terminar(fin) // ya ha vuelto
		if c.Close(); bien {
			return
		}
		time.Sleep(100 * time.Millisecond) // aún se está parando
	}
	if h, err := historial.Abrir(); err == nil {
		defer h.Cerrar()
		t := p.alta.Trabajo
		fin.Anotar(t)
		if t.Fin.IsZero() {
			t.Fin = p.fin
		}
		_ = h.Guardar(t)
	}
}

func (e *ejecucion) hecho(p *pasada) *historial.Trabajo {
	m := p.adm
	for _, n := range e.notas {
		e.etapa("nota", daemon.Mensaje{}, 0, n)
	}
	return &historial.Trabajo{Clave: m.Clave, Maquina: m.Maquina, Red: m.Red, Inicio: p.inicio, Fin: p.fin, NucleosConcedidos: m.Nucleos,
		LimiteSO: m.Limite.Texto, CmdFinal: p.cmd, SyncMS: p.rem.SyncMS, DepsMS: p.rem.DepsMS, Instantanea: p.commit, VueltaLocal: e.vuelta,
		Relanzado: e.relanzado, Repetido: e.repetido, Recorrido: e.recorrido}
}

// notasDeFuera cuenta lo que hay que saber de un resultado que viene de otro equipo.
func (e *ejecucion) notasDeFuera(p *pasada) {
	donde := p.adm.Maquina
	if p.rem.Etapa != "" || p.estado == "cortado" {
		return
	}
	if n := p.quedaron(e, e.aCiegas); len(n) > 0 {
		e.s.Aviso("FILES_LEFT", fmt.Sprintf("el trabajo creó o cambió ficheros en %s que no han vuelto: %s", donde, lista(n)))
	}
	if len(p.rec.Dejadas) > 0 {
		e.nota("No se ha sobrescrito %s: git lo sigue.", lista(p.rec.Dejadas))
	}
	if len(p.rec.Tocadas) > 0 {
		e.nota("No se ha sobrescrito %s: ha cambiado aquí mientras tanto.", lista(p.rec.Tocadas))
	}
	if p.rec.Ajeno != "" {
		e.s.Aviso("FOREIGN_BINARIES", fmt.Sprintf("lo que ha vuelto de %s lleva programas de otro sistema, como %s", donde, p.rec.Ajeno))
	}
	if p.estado != "fallido" {
		return
	}
	if env := e.origen.Secretos(context.Background()); len(env) > 0 {
		e.nota("Aquí hay un %s que no se copia: si hace falta, declara %s.", env[0], e.incluir(env))
	}
	e.nota("Para comprobarlo aquí: trun --local %s", e.censor.Limpiar(e.original))
}
