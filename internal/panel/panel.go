// Package panel es el panel web: la API de 7.3 y las pantallas, que van dentro del programa
// (docs/specs/0004-panel.md). Lo sirve trund, solo en 127.0.0.1.
package panel

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"trun/internal/daemon"
	"trun/internal/sistema"
	"trun/internal/version"
)

//go:embed web
var web embed.FS

func init() { daemon.Panel = Servir }

type panel struct {
	d   *daemon.Daemon
	ctx context.Context
	l   *llaves
	enV *enVivo
	v   vinculo

	mu      sync.Mutex
	puerto  int    // en el que se escucha; 0 si no se puede
	ocupado string // por qué no
	bajadas map[string]bajada
}

// Servir atiende hasta que acaba ctx. Si el puerto está ocupado, sigue intentándolo: trun
// funciona igual sin panel.
func Servir(ctx context.Context, d *daemon.Daemon) func() (string, error) {
	l, err := abrirLlaves()
	if err != nil {
		d.Log("el panel no se puede abrir: %v", err)
		return func() (string, error) { return "", fmt.Errorf("el panel no se puede abrir: %w", err) }
	}
	p := &panel{d: d, ctx: ctx, l: l, bajadas: map[string]bajada{}}
	p.enV = nuevoEnVivo(ctx, d)
	listo := make(chan struct{})
	go p.escuchar(listo)
	return func() (string, error) {
		select {
		case <-listo:
		case <-time.After(5 * time.Second):
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.puerto == 0 {
			return "", errors.New(p.ocupado)
		}
		return fmt.Sprintf("http://127.0.0.1:%d/#c=%s", p.puerto, l.codigo()), nil
	}
}

// escuchar abre el puerto que diga la configuración, y lo cambia si cambia.
func (p *panel) escuchar(listo chan struct{}) {
	s := &http.Server{Handler: p.rutas(), ReadHeaderTimeout: 10 * time.Second, BaseContext: func(net.Listener) context.Context { return p.ctx }}
	defer s.Close()
	var oye net.Listener
	before, dicho := 0, ""
	for {
		if n := p.d.PuertoPanel(); n != before {
			newOne, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", n))
			p.mu.Lock()
			switch {
			case err == nil:
				if oye != nil {
					oye.Close()
				}
				oye, before, p.puerto, p.ocupado = newOne, n, n, ""
				go func() { _ = s.Serve(newOne) }()
				p.d.Log("panel en http://127.0.0.1:%d", n)
			case errors.Is(err, syscall.EADDRINUSE):
				q := ""
				if x := sistema.QuienEscucha(n); x != "" {
					q = " por " + x
				}
				p.ocupado = fmt.Sprintf("el puerto %d, el del panel, está ocupado%s. Cierra ese programa o elige otro con `trun config set panel.puerto %d`", n, q, n+100)
			default:
				p.ocupado = fmt.Sprintf("no se puede abrir el puerto %d, el del panel: %v", n, err)
			}
			if err != nil && before == 0 {
				p.puerto = 0
			}
			if p.ocupado != "" && p.ocupado != dicho {
				p.d.Log("%s", p.ocupado)
			}
			dicho = p.ocupado
			p.mu.Unlock()
		}
		if listo != nil {
			close(listo)
			listo = nil
		}
		select {
		case <-p.ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

const politica = "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self' data:; connect-src 'self'; worker-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// rutas pone delante de todo lo que protege el panel: que la petición venga de este equipo,
// con su dirección, y de una página suya.
func (p *panel) rutas() http.Handler {
	api := p.api()
	quieto := http.NewServeMux()
	p.estaticos(quieto)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", politica)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		if !p.deAqui(r) {
			fallar(w, http.StatusForbidden, "", "esta dirección no es la del panel")
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			quieto.ServeHTTP(w, r)
			return
		}
		h.Set("Cache-Control", "no-store")
		if q := p.l.de(r); q == nadie && r.URL.Path != "/api/session" {
			fallar(w, http.StatusUnauthorized, "sin_sesion", "abre el panel con `trun panel`")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		api.ServeHTTP(w, r)
	})
}

// deAqui descarta las webs que apuntan un nombre suyo a 127.0.0.1 y las peticiones que
// hace otra página, también de otro puerto.
func (p *panel) deAqui(r *http.Request) bool {
	n, puerto, err := net.SplitHostPort(r.Host)
	if err != nil || n != "127.0.0.1" && n != "localhost" {
		return false
	}
	p.mu.Lock()
	bien := puerto == strconv.Itoa(p.puerto)
	p.mu.Unlock()
	o := r.Header.Get("Origin")
	return bien && (o == "" || o == "http://"+r.Host)
}

// estaticos sirve las pantallas. No llevan ningún dato: por eso no piden la sesión.
func (p *panel) estaticos(m *http.ServeMux) {
	raiz, _ := fs.Sub(web, "web")
	mark := `"` + version.Completa() + `"`
	fichero := func(w http.ResponseWriter, r *http.Request, n string) {
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("ETag", mark)
		http.ServeFileFS(w, r, raiz, n)
	}
	html, _ := fs.ReadFile(raiz, "panel.html")
	html = bytes.Replace(html, []byte("VERSION"), []byte(version.Completa()), 1) // para saber si se ha quedado vieja
	inicio := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(html)
	}
	for _, x := range []string{"/{$}", "/historial", "/equipos", "/equipos/{equipo}", "/trabajos/{equipo}/{id}", "/ajustes", "/vincular"} {
		m.HandleFunc("GET "+x, inicio)
	}
	m.HandleFunc("GET /descarga/{codigo}", p.descargar)
	m.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		n := strings.TrimPrefix(r.URL.Path, "/")
		if st, err := fs.Stat(raiz, n); err != nil || st.IsDir() || n == "panel.html" {
			http.NotFound(w, r)
			return
		}
		fichero(w, r, n)
	})
}

func responder(w http.ResponseWriter, v any) {
	if v == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func fallar(w http.ResponseWriter, estado int, codigo, texto string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(estado)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": texto, "codigo": codigo})
}

var estados = map[string]int{daemon.NoEsta: http.StatusNotFound, daemon.Borrada: http.StatusGone, daemon.SinConexion: http.StatusServiceUnavailable}

// falla traduce un error del servicio a HTTP.
func falla(w http.ResponseWriter, err error) {
	var f *daemon.Fallo
	switch {
	case errors.Is(err, daemon.ErrPersona):
		fallar(w, http.StatusForbidden, "persona", "esto solo puede hacerlo una persona, desde el panel o un terminal")
	case errors.As(err, &f) && estados[f.Codigo] != 0:
		fallar(w, estados[f.Codigo], f.Codigo, f.Texto)
	default:
		fallar(w, http.StatusBadRequest, "", err.Error())
	}
}
