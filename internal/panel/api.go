package panel

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"trun/internal/daemon"
	"trun/internal/historial"
	"trun/internal/instalar"
)

type mapa = map[string]any

// api son las rutas de 7.3. Los nombres de equipo valen también por su clave.
func (p *panel) api() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/session", func(w http.ResponseWriter, r *http.Request) {
		if q := p.l.de(r); q == nadie {
			fallar(w, http.StatusUnauthorized, "sin_sesion", "abre el panel con `trun panel`")
		} else {
			responder(w, mapa{"persona": q == persona})
		}
	})
	m.HandleFunc("POST /api/session", func(w http.ResponseWriter, r *http.Request) {
		var c struct {
			Code string `json:"codigo"`
		}
		if !leer(w, r, &c) {
			return
		}
		llave, vence, ok := p.l.entrar(c.Code)
		if !ok {
			fallar(w, http.StatusUnauthorized, "sin_sesion", "ese código ya no vale: abre el panel con `trun panel`")
			return
		}
		responder(w, mapa{"llave": llave, "vence": vence.UnixMilli()})
	})
	m.HandleFunc("DELETE /api/session", func(w http.ResponseWriter, r *http.Request) {
		if p.l.de(r) != persona {
			fallar(w, http.StatusUnauthorized, "sin_sesion", "no hay ninguna sesión que cerrar")
			return
		}
		contestar(w, nil, p.l.salir(r.Header.Get(HeaderSession)))
	})

	m.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) { responder(w, p.d.Snapshot()) })
	m.HandleFunc("GET /api/machines", func(w http.ResponseWriter, r *http.Request) { responder(w, p.d.Snapshot().Peers) })
	m.HandleFunc("GET /api/events", p.eventos)
	m.HandleFunc("POST /api/events/{conexion}/follow", p.seguir)
	m.HandleFunc("POST /api/events/{conexion}/unfollow", p.dejar)

	m.HandleFunc("GET /api/jobs", p.jobs)
	m.HandleFunc("GET /api/jobs/{equipo}/{id}", p.trabajo)
	m.HandleFunc("GET /api/jobs/{equipo}/{id}/log", p.registro)
	m.HandleFunc("POST /api/jobs/{equipo}/{id}/download", p.pedirDescarga)
	for ruta, what := range map[string]string{"cancel": "cancelar", "bump": "subir", "rerun": "relanzar"} {
		m.HandleFunc("POST /api/jobs/{equipo}/{id}/"+ruta, func(w http.ResponseWriter, r *http.Request) {
			if k, id, ok := p.cual(w, r); ok {
				b, _, err := p.d.Query1(r.Context(), k, daemon.Query{What: what, ID: id})
				if what == "relanzar" && err == nil {
					contestar(w, mapa{"equipo": k, "id": b}, nil)
					return
				}
				contestar(w, nil, err)
			}
		})
	}
	m.HandleFunc("GET /api/stats", p.cuentas)
	m.HandleFunc("GET /api/timeline", p.linea)

	for ruta, si := range map[string]bool{"pause": true, "resume": false} {
		m.HandleFunc("POST /api/queue/"+ruta, func(w http.ResponseWriter, r *http.Request) {
			p.hacer(w, r, "pausa", mapa{"si": si})
		})
	}
	m.HandleFunc("PUT /api/order", func(w http.ResponseWriter, r *http.Request) {
		var c struct {
			Peers []string `json:"equipos"`
			Mode  string   `json:"modo"`
		}
		if leer(w, r, &c) {
			p.hacer(w, r, "orden", mapa{"equipos": c.Peers, "modo": c.Mode})
		}
	})
	m.HandleFunc("PATCH /api/config", func(w http.ResponseWriter, r *http.Request) {
		var c struct {
			Settings map[string]string `json:"ajustes"`
			Days     [2]int            `json:"dias"` // si baja la limpieza: los que ha visto la persona
		}
		if leer(w, r, &c) {
			p.hacer(w, r, "ajustar", mapa{"ajustes": c.Settings, "dias": c.Days})
		}
	})
	m.HandleFunc("GET /api/cleanup", func(w http.ResponseWriter, r *http.Request) {
		s, k := entero(r, "salidas", 0), entero(r, "copias", 0)
		if s < 1 || k < 1 {
			fallar(w, http.StatusBadRequest, "", "faltan los días de salidas y de copias")
			return
		}
		responder(w, p.d.WouldBeSurplus(r.Context(), [2]int{s, k}))
	})
	m.HandleFunc("POST /api/cleanup", func(w http.ResponseWriter, r *http.Request) {
		var c struct {
			Si   bool   `json:"si"`
			Days [2]int `json:"dias"` // los que ha visto la persona: salidas y copias
		}
		if leer(w, r, &c) {
			p.hacer(w, r, "limpieza", mapa{"si": c.Si, "dias": c.Days})
		}
	})
	m.HandleFunc("POST /api/notices/{id}/close", func(w http.ResponseWriter, r *http.Request) {
		if p.l.de(r) != persona {
			falla(w, daemon.ErrPerson)
			return
		}
		p.d.DismissNotice(r.PathValue("id"))
		p.enV.mirar()
		responder(w, nil)
	})
	m.HandleFunc("GET /api/agents", func(w http.ResponseWriter, r *http.Request) { responder(w, mapa{"texto": instalar.Instructions}) })
	m.HandleFunc("POST /api/hook", func(w http.ResponseWriter, r *http.Request) { // en todos los conectados
		var c struct{ Si bool }
		if leer(w, r, &c) {
			p.hacer(w, r, "aviso", mapa{"si": c.Si})
		}
	})
	p.apiEquipos(m)
	p.apiVincular(m)
	m.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { fallar(w, http.StatusNotFound, "", "no existe") })
	return m
}

func leer(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil && !errors.Is(err, io.EOF) {
		fallar(w, http.StatusBadRequest, "", "la petición no se entiende")
		return false
	}
	return true
}

func contestar(w http.ResponseWriter, v any, err error) {
	if err != nil {
		falla(w, err)
		return
	}
	responder(w, v)
}

func entero(r *http.Request, n string, si int) int {
	if v, err := strconv.Atoi(r.URL.Query().Get(n)); err == nil {
		return v
	}
	return si
}

// hacer pide algo al servicio, con la identidad de quien lo pide.
func (p *panel) hacer(w http.ResponseWriter, r *http.Request, what string, c mapa) {
	v, err := p.d.Action(r.Context(), what, c, p.l.de(r) == persona)
	p.enV.mirar()
	contestar(w, v, err)
}

// cual es el trabajo de la dirección: equipo y número (R-3).
func (p *panel) cual(w http.ResponseWriter, r *http.Request) (key string, id int, ok bool) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id < 1 {
		fallar(w, http.StatusNotFound, daemon.NotThere, "ese trabajo no existe")
		return "", 0, false
	}
	k, err := p.d.Peer(r.PathValue("equipo"))
	if err != nil {
		// De un equipo desvinculado se conservan los resúmenes (R-23).
		if t, _ := p.d.Guest(r.PathValue("equipo"), id); t == nil {
			falla(w, err)
			return "", 0, false
		}
		k = r.PathValue("equipo")
	}
	return k, id, true
}

type trabajoLista struct {
	historial.Job
	Bad bool `json:"mal,omitempty"`
}

// trabajos son los terminados, del más nuevo al más viejo, hasta donde se guarda su salida
// (R-10). Con state=active, los que están en cola o en marcha.
func (p *panel) jobs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	repo := q.Get("repo")
	es := func(project, nombre string) bool {
		return repo == "" || project == repo || strings.EqualFold(nombre, repo)
	}
	estado := q.Get("state")
	if estado == "active" {
		ts := slices.DeleteFunc(p.d.Snapshot().Jobs, func(l daemon.Launched) bool { return !es(l.Project, l.Repo) })
		responder(w, mapa{"trabajos": ts})
		return
	}
	if estado != "" && estado != "finished" && estado != "failed" {
		fallar(w, http.StatusBadRequest, "", "state es active, finished o failed")
		return
	}
	desde := time.Now().AddDate(0, 0, -p.d.KeepsDays())
	if s := int64(entero(r, "since", 0)); s > desde.UnixMilli() {
		desde = time.UnixMilli(s)
	}
	n := min(max(entero(r, "n", 50), 1), 500)
	x := historial.Filter{Failures: estado == "failed", Since: desde, N: n + 1}
	if a := int64(entero(r, "before", 0)); a > 0 {
		x.Before = time.UnixMilli(a)
	}
	if repo != "" {
		x.N = 0
	}
	ts, err := p.d.Finished(x)
	if err != nil {
		falla(w, err)
		return
	}
	yo, fila := p.d.Yo(), []trabajoLista{}
	for _, t := range ts {
		if !es(t.Project, t.Repo) {
			continue
		}
		t.De = cmp.Or(t.De, yo)
		fila = append(fila, trabajoLista{t.Digest(), t.Bad()})
	}
	mas := len(fila) > n
	responder(w, mapa{"trabajos": fila[:min(n, len(fila))], "mas": mas})
}

// trabajo da todo lo que se sabe de uno. Si su equipo no está, lo que queda aquí es un
// resumen, sin la salida (R-3).
func (p *panel) trabajo(w http.ResponseWriter, r *http.Request) {
	k, id, ok := p.cual(w, r)
	if !ok {
		return
	}
	b, _, err := p.d.Query1(r.Context(), k, daemon.Query{What: "detalle", ID: id})
	var f *daemon.Failure
	if errors.As(err, &f) && (f.Code == daemon.SinConexion || f.Code == daemon.NotThere) {
		if t, _ := p.d.Guest(k, id); t != nil {
			x := daemon.Detail{Job: *t, NoOutput: daemon.SinConexion, NoRelaunch: mayuscula(f.TextLine) + "."}
			if f.Code == daemon.NotThere {
				x.NoOutput = daemon.NotThere
			}
			x.De = k
			responder(w, detalle{&x, t.Bad()})
			return
		}
	}
	if err != nil {
		falla(w, err)
		return
	}
	var x daemon.Detail
	if err := json.Unmarshal(b, &x); err != nil {
		falla(w, err)
		return
	}
	responder(w, detalle{&x, x.Bad()})
}

type detalle struct {
	*daemon.Detail
	Bad bool `json:"mal,omitempty"`
}

func mayuscula(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return strings.ToUpper(string(r[0])) + string(r[1:])
}

// registro da el final de la salida; con q, las líneas donde sale un texto; con follow=1,
// lo que se vaya escribiendo.
func (p *panel) registro(w http.ResponseWriter, r *http.Request) {
	k, id, ok := p.cual(w, r)
	if !ok {
		return
	}
	c := daemon.Query{What: "salida", ID: id, N: entero(r, "n", 0)}
	if q := r.URL.Query().Get("q"); q != "" {
		c = daemon.Query{What: "buscar", ID: id, TextLine: q}
	}
	if r.URL.Query().Get("follow") == "1" {
		c = daemon.Query{What: "seguir", ID: id, Since: int64(entero(r, "from", 0))}
	}
	b, f, err := p.d.Query1(r.Context(), k, c)
	switch {
	case err != nil:
		falla(w, err)
	case f == nil:
		responder(w, b)
	default:
		defer f.Close()
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if _, err := io.Copy(alMomento{w, http.NewResponseController(w)}, f); err != nil {
			panic(http.ErrAbortHandler) // cortada a mitad: que quien la lee lo sepa
		}
	}
}

// alMomento manda cada trozo en cuanto llega.
type alMomento struct {
	w io.Writer
	c *http.ResponseController
}

func (a alMomento) Write(b []byte) (int, error) {
	n, err := a.w.Write(b)
	_ = a.c.Flush()
	return n, err
}

// bajada es una descarga pedida: el navegador la abre con un código de un solo uso, porque
// un enlace no puede llevar la llave.
type bajada struct {
	key   string
	id    int
	until time.Time
}

func (p *panel) pedirDescarga(w http.ResponseWriter, r *http.Request) {
	k, id, ok := p.cual(w, r)
	if !ok {
		return
	}
	c := rand.Text()
	p.mu.Lock()
	for h, b := range p.bajadas {
		if time.Now().After(b.until) {
			delete(p.bajadas, h)
		}
	}
	p.bajadas[huella(c)] = bajada{k, id, time.Now().Add(duraCodigo)}
	p.mu.Unlock()
	responder(w, mapa{"ruta": "/descarga/" + c})
}

func (p *panel) descargar(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	h := huella(r.PathValue("codigo"))
	p.mu.Lock()
	b, ok := p.bajadas[h]
	delete(p.bajadas, h)
	p.mu.Unlock()
	if !ok || time.Now().After(b.until) {
		http.Error(w, "Esta descarga ha caducado: pídela otra vez desde el panel.", http.StatusGone)
		return
	}
	_, f, err := p.d.Query1(r.Context(), b.key, daemon.Query{What: "bajar", ID: b.id})
	if err != nil {
		http.Error(w, mayuscula(err.Error())+".", http.StatusNotFound)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="trun-%d.log"`, b.id))
	if _, err := io.Copy(w, f); err != nil {
		panic(http.ErrAbortHandler) // cortada a mitad: que el navegador no la dé por buena
	}
}

// hoy empieza a las 00:00 de este equipo.
func hoy() time.Time {
	a, m, d := time.Now().Date()
	return time.Date(a, m, d, 0, 0, 0, 0, time.Local)
}

// cuentas son las de Historial: lo que gasta más en unos días y cómo va hoy (R-10).
func (p *panel) cuentas(w http.ResponseWriter, r *http.Request) {
	filas, err := p.d.Stats(time.Now().AddDate(0, 0, -min(max(entero(r, "days", 7), 1), 365)))
	if err != nil {
		falla(w, err)
		return
	}
	ts, err := p.d.Finished(historial.Filter{Since: hoy()})
	if err != nil {
		falla(w, err)
		return
	}
	type hecho struct {
		Key  string `json:"clave"`
		Name string `json:"nombre"`
		N    int    `json:"n"`
	}
	nombres := map[string]string{}
	var ks []hecho
	for _, m := range p.d.Snapshot().Peers {
		nombres[m.Key] = m.Name
		ks = append(ks, hecho{m.Key, m.Name, 0})
	}
	mal, waits := 0, 0.0
	for _, t := range ts {
		if t.Bad() {
			mal++
		}
		waits += max(0, t.StartedAt.Sub(t.QueuedAt).Seconds())
		k := cmp.Or(t.Key, t.De, p.d.Yo())
		i := slices.IndexFunc(ks, func(h hecho) bool { return h.Key == k })
		if i < 0 {
			i = len(ks)
			ks = append(ks, hecho{k, cmp.Or(nombres[k], t.Machine, "Otro equipo"), 0})
		}
		ks[i].N++
	}
	slices.SortStableFunc(ks, func(a, b hecho) int { return b.N - a.N })
	if len(ts) > 0 {
		waits /= float64(len(ts))
	}
	responder(w, mapa{"filas": filas, "hoy": mapa{"trabajos": len(ts), "fallos": mal, "espera_s": waits, "equipos": ks}})
}

// Barra es un trabajo en un equipo, en la línea de tiempo.
type Slash struct {
	De        string `json:"de"`
	ID        int    `json:"id"`
	Project   string `json:"proyecto"`
	Loose     bool   `json:"suelto,omitempty"`
	Repo      string `json:"repo"`
	Worktree  string `json:"worktree,omitempty"`
	Runner    string `json:"runner"`
	StartedAt int64  `json:"inicio"`
	End       int64  `json:"fin,omitempty"` // cero: sigue
	State     string `json:"estado"`
	Bad       bool   `json:"mal,omitempty"`
	After     string `json:"despues,omitempty"` // el equipo donde siguió tras cortarse aquí
}

const maxBarras = 3000

// linea da las barras de cada equipo, por su clave.
func (p *panel) linea(w http.ResponseWriter, r *http.Request) {
	until := time.Now()
	desde := until.Add(-time.Duration(min(max(entero(r, "minutes", 60), 1), 24*60)) * time.Minute)
	ts, err := p.d.Finished(historial.Filter{Since: desde, N: maxBarras})
	if err != nil {
		falla(w, err)
		return
	}
	f := p.d.Snapshot()
	claves, nombres := map[string]string{}, map[string]string{}
	for _, m := range f.Peers {
		claves[m.Name], nombres[m.Key] = m.Key, m.Name
	}
	r1 := map[string][]Slash{}
	for _, t := range ts {
		b := Slash{De: cmp.Or(t.De, f.Yo), ID: t.ID, Project: t.Project, Loose: t.Loose, Repo: t.Repo, Worktree: t.Worktree, Runner: t.Runner}
		for _, c := range cortes(t) {
			if k := cmp.Or(c.key, claves[c.equipo]); k != "" && c.end.After(desde) {
				x := b
				x.StartedAt, x.End, x.State, x.After = c.inicio.UnixMilli(), c.end.UnixMilli(), "cortado", cmp.Or(nombres[t.Key], t.Machine)
				r1[k] = append(r1[k], x)
			}
		}
		b.StartedAt, b.End, b.State, b.Bad = t.StartedAt.UnixMilli(), t.End.UnixMilli(), t.State, t.Bad()
		k := cmp.Or(t.Key, b.De)
		r1[k] = append(r1[k], b)
	}
	for _, l := range f.Jobs {
		if l.Peer != "" && l.State != "en_cola" {
			b := Slash{De: l.De, ID: l.ID, Project: l.Project, Loose: l.Loose, Repo: l.Repo, Worktree: l.Worktree, Runner: l.Runner, StartedAt: l.StartedAt.UnixMilli(), State: l.State}
			if l.StartedAt.IsZero() {
				b.StartedAt = until.UnixMilli()
			}
			r1[l.Peer] = append(r1[l.Peer], b)
		}
	}
	responder(w, mapa{"desde": desde.UnixMilli(), "hasta": until.UnixMilli(), "equipos": r1})
}

type corte struct {
	key         string // la del equipo; en lo antiguo no estaba, y se busca por su nombre
	equipo      string
	inicio, end time.Time
}

// cortes saca del recorrido los equipos en los que un trabajo se cortó antes del último.
func cortes(t historial.Job) (r []corte) {
	if t.RelaunchedFrom == "" {
		return nil
	}
	now := t.QueuedAt
	for _, e := range t.Journey {
		d := time.Duration(e.MS) * time.Millisecond
		if e.Phase == "corte" { // su tiempo es el de toda la pasada, con la copia
			r = append(r, corte{e.Key, e.Peer, now, now.Add(d)})
		}
		if e.Phase == "espera" || e.Phase == "corte" || e.Phase == "falta" {
			now = now.Add(d)
		}
	}
	return r
}

func plazo(r *http.Request, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), d)
}
