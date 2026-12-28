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
	plazoSitio  = 5 * time.Second // lo que se tarda como mucho en llegar al otro equipo
	esperaSitio = 5 * time.Second // lo que el otro puede retener la petición si solo falta la separación
	sinPedir    = 3 * time.Second // a uno que ha dicho que no
	sinLlamar   = 10 * time.Second
)

// pideSitio y daSitio son la petición de núcleos a otro equipo (R-6). La conexión en la
// que se hace es la reserva: dura lo que dure, y por ella va después el trabajo.
type pideSitio struct {
	Pedido *Pedido `json:"pedido"`
	Corre  Corre   `json:"corre"`
	Vivos  []int   `json:"vivos,omitempty"` // los que ya tiene allí; los demás están terminando
}

type daSitio struct {
	Nucleos int      `json:"nucleos"`
	Motivo  string   `json:"motivo,omitempty"`
	Espera  bool     `json:"espera,omitempty"` // solo falta la pausa entre dos trabajos
	Limite  string   `json:"limite,omitempty"`
	Estreno *Estreno `json:"estreno,omitempty"`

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
func (d *Daemon) reservar(t *trabajo, clave string) {
	d.mu.Lock()
	p, id := *t.pedido, t.reg.ID
	p.Carpeta = d.red.Yo() + ":" + p.Carpeta // la misma ruta en dos equipos son dos carpetas
	x := pideSitio{Pedido: &p, Corre: Corre{ID: id, Proyecto: p.Proyecto, Carpeta: p.Carpeta, Repo: t.reg.Repo, Worktree: t.reg.Worktree,
		Runner: t.reg.Runner, Comando: t.reg.CmdOriginal}}
	for n, o := range d.trabajos {
		if n != id && o.plan.Maquina == clave && (o.vivo != nil || o.plan.Reservando) {
			x.Vivos = append(x.Vivos, n)
		}
	}
	b, _ := json.Marshal(x)
	d.mu.Unlock()

	ctx, fin := context.WithTimeout(context.Background(), plazoSitio)
	defer fin()
	e, err := d.red.Abrir(ctx, clave, vincular.Cabecera{Tipo: "trabajo", Cuerpo: b})
	var r daSitio
	if err == nil {
		err = e.Recibir(&r, plazoSitio+esperaSitio)
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	ahora := time.Now()
	r.Cause = seenFrom(d.local.Clave, clave, r.Cause)
	for i := range r.Held {
		r.Held[i] = seenFrom(d.local.Clave, clave, r.Held[i])
	}
	m := d.plan.Maquina(clave)
	if d.trabajos[id] != t || !t.plan.Reservando || t.plan.Maquina != clave || m == nil || err != nil || r.Nucleos < 1 {
		if e != nil {
			e.Close()
		}
		if d.trabajos[id] != t || !t.plan.Reservando || t.plan.Maquina != clave {
			return // se canceló mientras
		}
		nombre := clave
		if m != nil {
			nombre = m.Nombre
		}
		hasta, motivo := ahora.Add(sinPedir), nombre+" no puede ahora: "+r.Motivo
		switch {
		case err != nil:
			hasta, motivo = ahora.Add(sinLlamar), nombre+" no contesta"
			d.reg.Printf("#%d: %s no contesta: %v", id, nombre, err)
		case r.Espera:
			hasta = ahora // se le espera: el orden no cambia por la pausa entre dos trabajos (R-2)
		}
		d.plan.Rechazar(t.plan, plan.Refusal{Reason: motivo, Cause: r.Cause, Held: r.Held, Until: hasta}, ahora)
		d.evaluar()
		return
	}
	d.plan.Confirmar(t.plan, r.Nucleos, r.Held, ahora)
	t.vivo = e.Vivo()
	d.admitir(t, m, sistema.Limite{Texto: r.Limite}, e.Red, r.Estreno)
	d.evaluar()
}

// admitir se lo dice a quien lo lanzó. Con d.mu tomado.
func (d *Daemon) admitir(t *trabajo, m *plan.Maquina, lim sistema.Limite, red string, est *Estreno) {
	p, ahora := t.plan, time.Now()
	t.reg.Maquina, t.reg.Clave, t.reg.Red, t.reg.NucleosConcedidos, t.reg.LimiteSO = m.Nombre, m.Clave, red, p.Concedidos, lim.Texto
	t.reg.Estado, t.reg.Inicio = "ejecutando", ahora
	d.reg.Printf("#%d admitido en %s con %d de %d núcleos pedidos, %s, tras %s: %s [%s@%s %s]", p.ID, m.Nombre, p.Concedidos, p.Pedidos,
		lim.Texto, ahora.Sub(p.Encolado).Round(time.Millisecond), p.Asignado, t.reg.Repo, t.reg.Worktree, t.reg.Runner)
	t.cx.enviar(Mensaje{T: "admit", ID: p.ID, Maquina: m.Nombre, Clave: m.Clave, Fuera: !m.Yo, Red: red, Nucleos: p.Concedidos, Motivo: p.Asignado,
		CPU: m.CPU, Limite: &lim, Aviso: p.Aviso, Ultimo: p.Ultimo, Antes: p.Antes, Estreno: est, Avisos: d.avisos(), SinAqui: p.Falta(d.local)})
	d.contar()
}

// tunel lleva los bytes entre el cliente y el equipo que ejecuta. No los mira.
func (d *Daemon) tunel(c *conexion, id int) {
	d.mu.Lock()
	t := d.trabajos[id]
	if t == nil || t.vivo == nil {
		d.mu.Unlock()
		c.enviar(Mensaje{T: "error", Codigo: "LEASE_EXPIRED", Error: "la reserva ya no está"})
		return
	}
	v := t.vivo
	d.mu.Unlock()
	c.enviar(Mensaje{T: "ok"})
	_ = c.SetWriteDeadline(time.Time{}) // un cliente parado solo se retrasa a sí mismo
	go func() {
		_, _ = io.Copy(v, c.Conn)
		_ = v.CerrarEscritura()
	}()
	_, err := io.Copy(c.Conn, v)
	d.mu.Lock()
	cortado := err != nil && t.vivo == v // si no, la cerró este equipo al acabar
	d.mu.Unlock()
	if cortado {
		d.reg.Printf("#%d: se cortó con %s: %v", id, t.reg.Maquina, err)
	}
	v.Close()
}

// soltar cierra la reserva que tenga en otro equipo. Con d.mu tomado.
func (t *trabajo) soltar() {
	if t.vivo != nil {
		go t.vivo.Close()
		t.vivo = nil
	}
}

// otraVez devuelve a la cola un trabajo que ya salió: se cortó, allí faltaba algo o hay
// que comprobarlo aquí. Con d.mu tomado.
func (d *Daemon) otraVez(t *trabajo, p *Pedido) {
	t.soltar()
	t.pedido, t.pid = p, 0
	p.poner(t.plan)
	t.reg.Estado, t.posicion = "en_cola", -1
	d.plan.Devolver(t.plan)
	d.reg.Printf("#%d vuelve a la cola: comprobar aquí %v, sin %d equipos", t.reg.ID, p.Comprueba, len(p.Evita))
	d.evaluar()
}

// ponerMaquinas pasa al planificador lo último que se sabe de cada equipo, en el orden
// del grupo. Con d.mu tomado.
func (d *Daemon) ponerMaquinas() {
	d.local.Marcas = d.sabe.Marcas
	d.plan.Espera = time.Duration(d.cfg.Admision.EsperaEquipoS * float64(time.Second))
	if d.red == nil {
		return
	}
	d.plan.AlLibre = d.red.Doc().Modo.V == grupo.AlLibre
	var ms []*plan.Maquina
	for _, e := range d.maquinas() {
		m := d.plan.Maquina(e.Clave)
		if m == nil {
			m = &plan.Maquina{Clave: e.Clave}
			d.plan.Anadir(m)
		}
		m.Nombre, m.SinUsar = e.Nombre, !e.Usar
		ms = append(ms, m)
		if e.Yo {
			continue
		}
		m.Presupuesto, m.CPU, m.Frenada, m.NoRecibe, m.Marcas, m.Capacidades = e.Presupuesto, e.CPU, e.Frenada, e.NoRecibe, e.Marcas, capacidades(e.Capacidades)
		m.Offline = false
		switch e.Estado {
		case Caida:
			m.NoRecibe, m.Offline = "sin conexión", true
		case OtraVersion:
			m.NoRecibe = "lleva otra versión de trun"
		}
		m.Ajenos = nil
		for _, c := range e.Corren {
			if c.Origen != d.local.Clave { // los de aquí ya se cuentan
				m.Ajenos = append(m.Ajenos, &plan.Trabajo{ID: c.ID, Origen: c.Origen, Proyecto: c.Proyecto, Carpeta: c.Carpeta, Concedidos: c.Nucleos})
			}
		}
	}
	d.plan.Maquinas = ms
}

// contar avisa a los demás de que algo ha cambiado aquí, sin esperar al latido.
func (d *Daemon) contar() {
	select {
	case d.cambio <- struct{}{}:
	default:
	}
}

func (d *Daemon) contando(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.cambio:
			time.Sleep(50 * time.Millisecond) // lo que cambia a la vez va junto
			d.red.Latir()
		}
	}
}
